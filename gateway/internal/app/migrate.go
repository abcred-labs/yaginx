package app

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"yaginx-gateway/internal/config"
	"yaginx-gateway/internal/database"
	"yaginx-gateway/internal/platform/atomicfile"
	"yaginx-gateway/internal/platform/identity"
	"yaginx-gateway/internal/repository"
)

const databaseUsage = "usage: yaginx database <init|migrate|status|export|import|migrate-to-postgres> [options]"

func runDatabase(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, databaseUsage)
		return 2
	}
	action := args[0]
	switch action {
	case "export":
		return runDatabaseExport(ctx, args[1:], stdout, stderr)
	case "import":
		return runDatabaseImport(ctx, args[1:], stdout, stderr)
	case "migrate-to-postgres":
		return runDatabaseMigrateToPostgres(ctx, args[1:], stdout, stderr)
	}

	fs := flag.NewFlagSet("database", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := configPath(fs)
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, databaseUsage)
		return 2
	}

	cfg, err := config.LoadRuntime(*path)
	if err != nil {
		fmt.Fprintf(stderr, "load configuration: %v\n", err)
		return 1
	}
	switch action {
	case "init":
		if cfg.IsSQLite() {
			if err := database.InitializeSQLite(ctx, cfg.SQLitePath(), stdout); err != nil {
				fmt.Fprintf(stderr, "sqlite initialization: %v\n", err)
				return 1
			}
			return 0
		}
		if err := database.InitializeV2(ctx, cfg.DatabaseDSN(), stdout); err != nil {
			recordDatabaseCommandError(cfg, "init", "DATABASE_INITIALIZATION_FAILED", err)
			fmt.Fprintf(stderr, "database initialization: %v\n", err)
			return 1
		}
	case "migrate":
		if cfg.IsSQLite() {
			if err := database.MigrateSQLite(ctx, cfg.SQLitePath(), stdout); err != nil {
				fmt.Fprintf(stderr, "sqlite migration: %v\n", err)
				return 1
			}
			return 0
		}
		if err := database.MigrateV2(ctx, cfg.DatabaseDSN(), stdout); err != nil {
			recordDatabaseCommandError(cfg, "migrate", "DATABASE_MIGRATION_FAILED", err)
			fmt.Fprintf(stderr, "database migration: %v\n", err)
			return 1
		}
	case "status":
		if cfg.IsSQLite() {
			state, err := database.SQLiteStatus(ctx, cfg.SQLitePath())
			if err != nil {
				fmt.Fprintf(stderr, "sqlite status: %v\n", err)
				return 1
			}
			_, _ = fmt.Fprintln(stdout, state)
			return 0
		}
		state, err := database.DatabaseState(ctx, cfg.DatabaseDSN())
		if err != nil {
			fmt.Fprintf(stderr, "database status: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintln(stdout, state)
	default:
		fmt.Fprintln(stderr, databaseUsage)
		return 2
	}
	return 0
}

func runDatabaseExport(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("database export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := configPath(fs)
	outputPath := fs.String("output", "", "destination file path for the 0600 portable bundle")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 || strings.TrimSpace(*outputPath) == "" {
		fmt.Fprintln(stderr, "usage: yaginx database export --config <path> --output <file>")
		return 2
	}
	cfg, err := config.LoadRuntime(*path)
	if err != nil {
		fmt.Fprintf(stderr, "load configuration: %v\n", err)
		return 1
	}
	if !cfg.IsSQLite() {
		fmt.Fprintln(stderr, "database export currently supports SQLite Lite Mode configurations only")
		return 1
	}
	bundle, err := database.ExportSQLiteBundle(ctx, cfg.SQLitePath())
	if err != nil {
		fmt.Fprintf(stderr, "export sqlite bundle: %v\n", err)
		return 1
	}
	if err := database.WritePortableBundleFile(*outputPath, bundle); err != nil {
		fmt.Fprintf(stderr, "write portable bundle: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "exported portable bundle to %s (mode 0600, checksum=%s)\n", *outputPath, bundle.Checksum)
	fmt.Fprintln(stderr, "WARNING: this bundle contains plaintext TLS private keys, ACME account keys, JWT secrets, and SMTP credentials; handle and delete it securely.")
	return 0
}

func runDatabaseImport(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("database import", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := configPath(fs)
	inputPath := fs.String("input", "", "source portable bundle file path")
	dryRun := fs.Bool("dry-run", false, "validate bundle and target PostgreSQL without writing")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 || strings.TrimSpace(*inputPath) == "" {
		fmt.Fprintln(stderr, "usage: yaginx database import --config <path> --input <file> [--dry-run]")
		return 2
	}
	cfg, err := config.LoadRuntime(*path)
	if err != nil {
		fmt.Fprintf(stderr, "load configuration: %v\n", err)
		return 1
	}
	if cfg.IsSQLite() {
		fmt.Fprintln(stderr, "database import requires a PostgreSQL target configuration")
		return 1
	}
	bundle, err := database.ReadPortableBundleFile(*inputPath)
	if err != nil {
		fmt.Fprintf(stderr, "read portable bundle: %v\n", err)
		return 1
	}
	if err := database.ImportBundleToPostgres(ctx, cfg.DatabaseDSN(), bundle, database.PostgresImportOptions{
		DryRun: *dryRun,
		Output: stdout,
	}); err != nil {
		fmt.Fprintf(stderr, "import to postgres: %v\n", err)
		return 1
	}
	if !*dryRun {
		if err := smokeVerifyPostgresMigration(ctx, cfg.DatabaseDSN()); err != nil {
			fmt.Fprintf(stderr, "post-import smoke verification failed: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "post-import verification: ok (proxy snapshot and TLS certificates loaded)")
	}
	return 0
}

func runDatabaseMigrateToPostgres(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("database migrate-to-postgres", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := configPath(fs)
	targetDSN := fs.String("target-dsn", "", "destination PostgreSQL connection URI/DSN")
	dryRun := fs.Bool("dry-run", false, "validate SQLite state and target PostgreSQL without writing")
	switchConfig := fs.Bool("switch-config", false, "back up config.json to config.json.sqlite.bak and switch to PostgreSQL after verification")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 || strings.TrimSpace(*targetDSN) == "" {
		fmt.Fprintln(stderr, "usage: yaginx database migrate-to-postgres --config <path> --target-dsn <dsn> [--dry-run] [--switch-config]")
		return 2
	}
	cfg, err := config.LoadRuntime(*path)
	if err != nil {
		fmt.Fprintf(stderr, "load configuration: %v\n", err)
		return 1
	}
	if !cfg.IsSQLite() {
		fmt.Fprintln(stderr, "source configuration is already using PostgreSQL; migrate-to-postgres only applies to SQLite Lite Mode")
		return 1
	}
	bundle, err := database.ExportSQLiteBundle(ctx, cfg.SQLitePath())
	if err != nil {
		fmt.Fprintf(stderr, "read sqlite state: %v\n", err)
		return 1
	}
	if err := database.ImportBundleToPostgres(ctx, *targetDSN, bundle, database.PostgresImportOptions{
		DryRun: *dryRun,
		Output: stdout,
	}); err != nil {
		fmt.Fprintf(stderr, "migrate to postgres: %v\n", err)
		return 1
	}
	if *dryRun {
		return 0
	}
	if err := smokeVerifyPostgresMigration(ctx, *targetDSN); err != nil {
		fmt.Fprintf(stderr, "post-migration smoke verification failed (config was NOT switched): %v\n", err)
		return 1
	}
	fmt.Fprintln(stdout, "post-migration verification: ok (proxy snapshot and TLS certificates loaded)")
	if *switchConfig {
		if err := switchConfigToPostgres(*path, cfg.Values, *targetDSN); err != nil {
			fmt.Fprintf(stderr, "switch configuration to postgres: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "configuration switched to PostgreSQL (previous SQLite config backed up to %s.sqlite.bak; SQLite file retained read-only at %s)\n", *path, cfg.SQLitePath())
	}
	return 0
}

func smokeVerifyPostgresMigration(ctx context.Context, dsn string) error {
	pool, err := database.NewRuntimePool(ctx, dsn, database.PoolOptions{})
	if err != nil {
		return err
	}
	defer pool.Close()
	store := repository.New(pool)
	if _, err := store.LoadProxySnapshot(ctx); err != nil {
		return fmt.Errorf("load proxy snapshot: %w", err)
	}
	if _, err := store.LoadCertificates(ctx); err != nil {
		return fmt.Errorf("load certificates: %w", err)
	}
	return nil
}

func switchConfigToPostgres(configPath string, existing map[string]any, targetDSN string) error {
	original, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("read original config: %w", err)
	}
	backupPath := configPath + ".sqlite.bak"
	if err := atomicfile.Write(backupPath, original, 0o600); err != nil {
		return fmt.Errorf("write config backup %s: %w", backupPath, err)
	}
	next, err := config.RuntimeValuesForSetup(configPath, targetDSN)
	if err != nil {
		return err
	}
	next["storage"] = map[string]any{"driver": config.StorageDriverPostgres}
	if existingPorts, ok := existing["ports"]; ok {
		next["ports"] = existingPorts
	}
	return config.SaveRuntime(configPath, next)
}

func recordDatabaseCommandError(cfg config.RuntimeDocument, operation, code string, original error) {
	if original == nil {
		return
	}
	options, err := runtimePoolOptions(cfg)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	pool, err := database.NewRuntimePool(ctx, cfg.DatabaseDSN(), options)
	if err != nil {
		return
	}
	defer pool.Close()
	store := repository.New(pool)
	if node, err := identity.Load(cfg.String("node", "identityFile")); err == nil {
		store.SetRuntimeIdentity(node.NodeID, Version, Commit)
	}
	if err := store.EnsureSystemErrorSchema(ctx); err != nil {
		return
	}
	_, _ = store.RecordSystemError(ctx, repository.SystemError{Component: "database", Operation: operation, Severity: "critical", ErrorCode: code, Message: original.Error()})
}
