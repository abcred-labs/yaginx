package database

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSQLiteInitializeMigrateAndForeignKeys(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "lite", "yaginx.db")

	state, err := SQLiteStatus(ctx, dbPath)
	if err != nil || state != StateUninitialized {
		t.Fatalf("initial status=%q err=%v want uninitialized", state, err)
	}

	var out bytes.Buffer
	if err := InitializeSQLite(ctx, dbPath, &out); err != nil {
		t.Fatalf("InitializeSQLite: %v", err)
	}
	if err := InitializeSQLite(ctx, dbPath, &out); err == nil {
		t.Fatal("second InitializeSQLite unexpectedly succeeded on non-empty DB")
	}

	state, err = SQLiteStatus(ctx, dbPath)
	if err != nil || state != StateCurrentV2 {
		t.Fatalf("post-init status=%q err=%v want current-v2", state, err)
	}
	if err := MigrateSQLite(ctx, dbPath, &out); err != nil {
		t.Fatalf("idempotent MigrateSQLite: %v", err)
	}

	// Re-open to verify connection-level PRAGMAs survive reconnects and CASCADE works.
	db, err := OpenSQLite(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer db.Close()

	var fk int
	if err := db.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("PRAGMA foreign_keys=%d err=%v want 1", fk, err)
	}
	var journalMode string
	if err := db.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&journalMode); err != nil || journalMode != "wal" {
		t.Fatalf("PRAGMA journal_mode=%q err=%v want wal", journalMode, err)
	}

	// Verify ON DELETE CASCADE: deleting account cascades to account_session.
	res, err := db.ExecContext(ctx, `INSERT INTO account (email, password_hash, password_salt) VALUES ('a@example.com', 'h', 's')`)
	if err != nil {
		t.Fatalf("insert account: %v", err)
	}
	accountID, _ := res.LastInsertId()
	hash32 := bytes.Repeat([]byte{0xab}, 32)
	if _, err := db.ExecContext(ctx, `INSERT INTO account_session (account_id, refresh_token_hash, issued_at, last_used_at, idle_expires_at, absolute_expires_at) VALUES (?, ?, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z', '2026-01-02T00:00:00Z', '2026-01-03T00:00:00Z')`, accountID, hash32); err != nil {
		t.Fatalf("insert account_session: %v", err)
	}
	if _, err := db.ExecContext(ctx, `DELETE FROM account WHERE id = ?`, accountID); err != nil {
		t.Fatalf("delete account: %v", err)
	}
	var remaining int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM account_session`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("expected cascade delete to remove account_session, remaining=%d err=%v", remaining, err)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(dbPath)
		if err != nil {
			t.Fatalf("stat db: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("db perm=%o want 0600", info.Mode().Perm())
		}
	}
}
