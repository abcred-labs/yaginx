package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"

	sqlitemigrations "yaginx-gateway/migrations/sqlite"
)

// OpenSQLite opens (and safely initializes with 0700 dir / 0600 file perms) a
// Lite Mode SQLite database. Connection-level PRAGMAs are embedded in the DSN
// so they survive pool reconnects.
func OpenSQLite(ctx context.Context, path string) (*sql.DB, error) {
	cleaned, err := prepareSQLitePath(path)
	if err != nil {
		return nil, err
	}
	dsn := sqliteDSN(cleaned)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", cleaned, err)
	}
	// Single writer connection eliminates intra-process SQLITE_BUSY races.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping sqlite %s: %w", cleaned, err)
	}
	tightenSQLitePermissions(cleaned)
	return db, nil
}

// EnsureSQLiteMigrated initializes or upgrades a Lite Mode SQLite database
// using an isolated goose provider (never mutating goose global state).
func EnsureSQLiteMigrated(ctx context.Context, db *sql.DB, output io.Writer) error {
	provider, err := newSQLiteGooseProvider(db)
	if err != nil {
		return err
	}
	results, err := provider.Up(ctx)
	if err != nil {
		return fmt.Errorf("apply sqlite migrations: %w", err)
	}
	if output != nil {
		for _, res := range results {
			if res != nil && res.Source != nil {
				_, _ = fmt.Fprintf(output, "sqlite migration applied: version=%d (%s)\n", res.Source.Version, res.Source.Path)
			}
		}
	}
	return nil
}

// InitializeSQLite creates and migrates an empty Lite Mode SQLite database.
func InitializeSQLite(ctx context.Context, path string, output io.Writer) error {
	db, err := OpenSQLite(ctx, path)
	if err != nil {
		return err
	}
	defer db.Close()
	state, err := detectSQLiteState(ctx, db)
	if err != nil {
		return err
	}
	if state != StateUninitialized {
		return fmt.Errorf("sqlite initialization requires an empty database; found %s", state)
	}
	if err := EnsureSQLiteMigrated(ctx, db, output); err != nil {
		return err
	}
	tightenSQLitePermissions(filepath.Clean(path))
	if output != nil {
		_, _ = fmt.Fprintf(output, "sqlite database initialized: current-v2 (%s)\n", filepath.Clean(path))
	}
	return nil
}

// MigrateSQLite applies any pending forward migrations to a Lite Mode SQLite DB.
func MigrateSQLite(ctx context.Context, path string, output io.Writer) error {
	db, err := OpenSQLite(ctx, path)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := EnsureSQLiteMigrated(ctx, db, output); err != nil {
		return err
	}
	tightenSQLitePermissions(filepath.Clean(path))
	return nil
}

// SQLiteStatus reports the migration state of a Lite Mode SQLite database.
func SQLiteStatus(ctx context.Context, path string) (State, error) {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	if cleaned == "" || cleaned == "." {
		return StateUnsupported, fmt.Errorf("sqlite path is required")
	}
	if _, err := os.Lstat(cleaned); errors.Is(err, os.ErrNotExist) {
		return StateUninitialized, nil
	} else if err != nil {
		return StateUnsupported, err
	}
	db, err := OpenSQLite(ctx, cleaned)
	if err != nil {
		return StateUnsupported, err
	}
	defer db.Close()
	return detectSQLiteState(ctx, db)
}

// SQLiteNeedsMigration returns true when the SQLite file has pending migrations
// or has not been initialized yet.
func SQLiteNeedsMigration(ctx context.Context, path string) (bool, error) {
	state, err := SQLiteStatus(ctx, path)
	if err != nil {
		return false, err
	}
	return state == StateUninitialized || state == StateCurrentV2Pending, nil
}

func detectSQLiteState(ctx context.Context, db *sql.DB) (State, error) {
	var tableCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`).Scan(&tableCount); err != nil {
		return StateUnsupported, err
	}
	if tableCount == 0 {
		return StateUninitialized, nil
	}
	var version int
	err := db.QueryRowContext(ctx, `SELECT schema_version FROM yaginx_schema_version WHERE singleton_id = 1`).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) || (err != nil && strings.Contains(err.Error(), "no such table")) {
		return StateUnsupported, nil
	}
	if err != nil {
		return StateUnsupported, err
	}
	if version != 2 {
		return StateUnsupported, nil
	}
	provider, err := newSQLiteGooseProvider(db)
	if err != nil {
		return StateUnsupported, err
	}
	pending, err := provider.HasPending(ctx)
	if err != nil {
		return StateUnsupported, err
	}
	if pending {
		return StateCurrentV2Pending, nil
	}
	return StateCurrentV2, nil
}

func newSQLiteGooseProvider(db *sql.DB) (*goose.Provider, error) {
	return goose.NewProvider(
		goose.DialectSQLite3,
		db,
		sqlitemigrations.Files,
		goose.WithTableName("yaginx_schema_migration"),
	)
}

func sqliteDSN(cleanedPath string) string {
	slashed := filepath.ToSlash(cleanedPath)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	u := url.URL{
		Scheme: "file",
		Path:   slashed,
	}
	q := url.Values{}
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(NORMAL)")
	u.RawQuery = q.Encode()
	return u.String()
}

func prepareSQLitePath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("sqlite path is required")
	}
	cleaned := filepath.Clean(path)
	dir := filepath.Dir(cleaned)
	if err := rejectSymlink(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create sqlite directory %s: %w", dir, err)
	}
	if err := rejectSymlink(cleaned); err != nil {
		return "", err
	}
	file, err := os.OpenFile(cleaned, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", fmt.Errorf("prepare sqlite file %s: %w", cleaned, err)
	}
	_ = file.Chmod(0o600)
	_ = file.Close()
	return cleaned, nil
}

func rejectSymlink(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlink sqlite path %s", path)
	}
	return nil
}

func tightenSQLitePermissions(cleanedPath string) {
	for _, candidate := range []string{cleanedPath, cleanedPath + "-wal", cleanedPath + "-shm"} {
		if info, err := os.Lstat(candidate); err == nil && info.Mode()&os.ModeSymlink == 0 {
			_ = os.Chmod(candidate, 0o600)
		}
	}
}
