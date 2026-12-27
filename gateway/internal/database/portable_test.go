package database

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPortableBundleExportRoundTripAndIntegrity(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "yaginx.db")
	if err := InitializeSQLite(ctx, dbPath, nil); err != nil {
		t.Fatalf("InitializeSQLite: %v", err)
	}
	db, err := OpenSQLite(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	hash32 := bytes.Repeat([]byte{0x42}, 32)
	if _, err := db.ExecContext(ctx, `INSERT INTO account (id, email, password_hash, password_salt) VALUES (1, 'admin@example.com', 'h', 's')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO account_session (id, account_id, refresh_token_hash, remembered, issued_at, last_used_at, idle_expires_at, absolute_expires_at) VALUES (10, 1, ?, 1, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z', '2026-01-02T00:00:00Z', '2026-01-03T00:00:00Z')`, hash32); err != nil {
		t.Fatal(err)
	}
	// Insert a residual 'locked' order to verify normalization to retry_wait.
	if _, err := db.ExecContext(ctx, `INSERT INTO gateway_certificate_order (id, domains, status, node_id, attempt, started_at, domain_name, order_url, error_class, created_at, updated_at) VALUES (5, '["a.example.com"]', 'locked', 'deadbeef-0000-0000-0000-000000000000', 1, '2026-01-01T00:00:00Z', 'a.example.com', '', '', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO gateway_ip_blacklist (id, cidr, profile, blocked_count, created_at) VALUES (3, '203.0.113.42', '{}', 7, '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	bundle, err := ExportSQLiteBundle(ctx, dbPath)
	if err != nil {
		t.Fatalf("ExportSQLiteBundle: %v", err)
	}
	if len(bundle.Data.Accounts) != 1 || len(bundle.Data.AccountSessions) != 1 {
		t.Fatalf("unexpected accounts/sessions counts: %d/%d", len(bundle.Data.Accounts), len(bundle.Data.AccountSessions))
	}
	if len(bundle.Data.CertificateOrders) != 1 || bundle.Data.CertificateOrders[0].Status != "retry_wait" {
		t.Fatalf("expected locked order normalized to retry_wait, got %+v", bundle.Data.CertificateOrders)
	}
	if len(bundle.Data.IPBlacklist) != 1 || bundle.Data.IPBlacklist[0].CIDR != "203.0.113.42/32" {
		t.Fatalf("expected canonical CIDR 203.0.113.42/32, got %+v", bundle.Data.IPBlacklist)
	}

	outPath := filepath.Join(tmp, "yaginx-state.json")
	if err := WritePortableBundleFile(outPath, bundle); err != nil {
		t.Fatalf("WritePortableBundleFile: %v", err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(outPath)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 bundle file, got %v %v", info.Mode().Perm(), err)
		}
	}

	readBack, err := ReadPortableBundleFile(outPath)
	if err != nil {
		t.Fatalf("ReadPortableBundleFile: %v", err)
	}
	if readBack.Checksum != bundle.Checksum {
		t.Fatalf("checksum mismatch after round-trip")
	}

	// Tampering with bundle file must fail checksum verification.
	raw, _ := os.ReadFile(outPath)
	tampered := strings.Replace(string(raw), "admin@example.com", "evil@example.com", 1)
	if err := os.WriteFile(outPath, []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPortableBundleFile(outPath); err == nil {
		t.Fatal("ReadPortableBundleFile accepted tampered bundle")
	}
}
