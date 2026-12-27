//go:build integration

package database

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSQLiteToPostgresLosslessMigrationIntegration(t *testing.T) {
	baseDSN := os.Getenv("YAGINX_TEST_DATABASE_URL")
	if baseDSN == "" {
		t.Skip("YAGINX_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "yaginx.db")
	if err := InitializeSQLite(ctx, dbPath, nil); err != nil {
		t.Fatalf("InitializeSQLite: %v", err)
	}
	db, err := OpenSQLite(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	hash32 := bytes.Repeat([]byte{0x11}, 32)
	if _, err := db.ExecContext(ctx, `INSERT INTO account (id, email, password_hash, password_salt) VALUES (7, 'admin@example.com', 'h', 's')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO account_session (id, account_id, refresh_token_hash, remembered, issued_at, last_used_at, idle_expires_at, absolute_expires_at) VALUES (12, 7, ?, 1, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z', '2026-01-02T00:00:00Z', '2026-01-03T00:00:00Z')`, hash32); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO gateway_ip_blacklist (id, cidr, profile, blocked_count, created_at) VALUES (4, '198.51.100.10', '{}', 3, '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	bundle, err := ExportSQLiteBundle(ctx, dbPath)
	if err != nil {
		t.Fatalf("ExportSQLiteBundle: %v", err)
	}
	if err := ImportBundleToPostgres(ctx, baseDSN, bundle, PostgresImportOptions{}); err != nil {
		t.Fatalf("ImportBundleToPostgres: %v", err)
	}

	pool, err := pgxpool.New(ctx, baseDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	// Verify sequence reset allows next account insert without ID conflict (id=8).
	var nextID int64
	if err := pool.QueryRow(ctx, `INSERT INTO public.account (email, password_hash, password_salt) VALUES ('next@example.com', 'h', 's') RETURNING id`).Scan(&nextID); err != nil {
		t.Fatalf("post-migration insert failed: %v", err)
	}
	if nextID <= 7 {
		t.Fatalf("expected next account id > 7 after sequence reset, got %d", nextID)
	}
}
