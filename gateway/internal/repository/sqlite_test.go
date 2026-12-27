package repository_test

import (
	"context"
	"crypto/sha256"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"yaginx-gateway/internal/acme"
	"yaginx-gateway/internal/database"
	"yaginx-gateway/internal/management"
	"yaginx-gateway/internal/management/acmeadmin"
	"yaginx-gateway/internal/management/analytics"
	managementserver "yaginx-gateway/internal/management/server"
	"yaginx-gateway/internal/repository"
	"yaginx-gateway/internal/retention"
	"yaginx-gateway/internal/telemetry"
)

// Compile-time interface assertions for SQLite Lite Mode.
var (
	_ managementserver.Store         = (*repository.SQLite)(nil)
	_ acmeadmin.Store                = (*repository.SQLite)(nil)
	_ analytics.CatalogStore         = (*repository.SQLite)(nil)
	_ acme.Store                     = (*repository.SQLite)(nil)
	_ retention.AccountSessionPruner = (*repository.SQLite)(nil)
)

func openTestSQLiteRepo(t *testing.T) *repository.SQLite {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "yaginx.db")
	if err := database.InitializeSQLite(ctx, dbPath, nil); err != nil {
		t.Fatalf("InitializeSQLite: %v", err)
	}
	db, err := database.OpenSQLite(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return repository.NewSQLite(db)
}

func TestSQLiteControlPlaneEndToEnd(t *testing.T) {
	ctx := context.Background()
	store := openTestSQLiteRepo(t)

	var mutations atomic.Int64
	store.SetOnMutate(func(rev int64) { mutations.Store(rev) })

	// 1. Runtime material (idempotent).
	m1, err := store.LoadOrCreateRuntimeMaterial(ctx)
	if err != nil || len(m1.JWTCurrent) < 32 {
		t.Fatalf("LoadOrCreateRuntimeMaterial: %v", err)
	}
	m2, err := store.LoadOrCreateRuntimeMaterial(ctx)
	if err != nil || string(m1.JWTCurrent) != string(m2.JWTCurrent) {
		t.Fatalf("runtime material not idempotent: %v", err)
	}

	// 2. Account registration, login, session create/rotate/revoke.
	if err := store.RegisterAccount(ctx, "admin@example.com", "strong-pass-123"); err != nil {
		t.Fatalf("RegisterAccount: %v", err)
	}
	if err := store.RegisterAccount(ctx, "second@example.com", "strong-pass-123"); err != management.ErrConflict {
		t.Fatalf("second RegisterAccount err=%v want ErrConflict", err)
	}
	acc, err := store.Login(ctx, "admin@example.com", "strong-pass-123")
	if err != nil || acc.ID == 0 {
		t.Fatalf("Login: %v", err)
	}
	h1 := sha256.Sum256([]byte("secret-1"))
	h2 := sha256.Sum256([]byte("secret-2"))
	sid, err := store.CreateAccountSession(ctx, acc.ID, h1[:], true, "ua", "127.0.0.1", time.Hour, 24*time.Hour)
	if err != nil || sid == 0 {
		t.Fatalf("CreateAccountSession: %v", err)
	}
	rotAccID, email, rem, err := store.RotateAccountSession(ctx, sid, h1[:], h2[:], time.Hour, 2*time.Hour)
	if err != nil || rotAccID != acc.ID || email != "admin@example.com" || !rem {
		t.Fatalf("RotateAccountSession got=%d %q %v err=%v", rotAccID, email, rem, err)
	}
	sessions, err := store.ListAccountSessions(ctx, acc.ID)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("ListAccountSessions got=%d err=%v", len(sessions), err)
	}

	// 3. API credential create + validate + revoke.
	cred, err := store.CreateAPICredential(ctx, management.APICredentialCreateRequest{Name: "ci", Purpose: "automation"})
	if err != nil || !store.ValidateAPIToken(ctx, cred.Token) {
		t.Fatalf("CreateAPICredential/ValidateAPIToken failed: %v", err)
	}
	if _, err := store.RevokeAPICredential(ctx, cred.ID.String()); err != nil {
		t.Fatalf("RevokeAPICredential: %v", err)
	}
	if store.ValidateAPIToken(ctx, cred.Token) {
		t.Fatal("revoked API token still validated")
	}

	// 4. Website upsert -> syncs web_domain -> LoadProxySnapshot -> ResourceCatalog.
	name := "Blog"
	host := "blog.example.com"
	dest := "http://127.0.0.1:3000"
	site, err := store.UpsertWebsite(ctx, management.WebsiteUpsertRequest{
		Name:               &name,
		DefaultHost:        &host,
		DefaultDestination: &dest,
		Hosts:              []string{host},
		HostBindings: []management.WebsiteHost{
			{Hostname: host, Enabled: true, Role: "primary", AccessMode: "proxy"},
		},
	})
	if err != nil || site.ID == 0 {
		t.Fatalf("UpsertWebsite: %v", err)
	}
	if mutations.Load() == 0 {
		t.Fatal("expected UpsertWebsite to trigger onMutate")
	}

	snap, err := store.LoadProxySnapshot(ctx)
	if err != nil || len(snap.Sites) != 1 {
		t.Fatalf("LoadProxySnapshot sites=%d err=%v", len(snap.Sites), err)
	}

	catalog, err := store.ResourceCatalog(ctx, management.ResourceCatalogQuery{})
	if err != nil || len(catalog.Records) != 1 || catalog.Records[0].Host != host {
		t.Fatalf("ResourceCatalog=%+v err=%v", catalog, err)
	}

	// 5. IP blacklist upsert + FlushBlacklistHits MUST NOT increment revision.
	rule, err := store.UpsertIPBlacklist(ctx, management.IPBlacklistUpsertRequest{CIDR: "203.0.113.42"})
	if err != nil {
		t.Fatalf("UpsertIPBlacklist: %v", err)
	}
	revBeforeFlush := mutations.Load()
	var ruleID int64
	if parsed, err := management.ParseID(rule.ID); err == nil {
		ruleID = int64(parsed)
	}
	if err := store.FlushBlacklistHits(ctx, []telemetry.Event{{BlacklistRuleID: ruleID, At: time.Now().UTC()}}); err != nil {
		t.Fatalf("FlushBlacklistHits: %v", err)
	}
	if mutations.Load() != revBeforeFlush {
		t.Fatalf("FlushBlacklistHits unexpectedly incremented revision: before=%d after=%d", revBeforeFlush, mutations.Load())
	}
	summary, err := store.SummarizeIPBlacklist(ctx)
	if err != nil || summary.ActiveRules != 1 || summary.BlockedTotal != 1 {
		t.Fatalf("SummarizeIPBlacklist=%+v err=%v", summary, err)
	}

	// 6. SaveACMEAccount with nil registrationJSON must succeed (stored as empty BLOB, not NULL).
	acmeAcc, err := store.SaveACMEAccount(ctx, "https://acme-v02.api.letsencrypt.org/directory", "ops@example.com", "", []byte("FAKE-PEM"), nil)
	if err != nil {
		t.Fatalf("SaveACMEAccount(nil registrationJSON): %v", err)
	}
	if acmeAcc.ID == 0 || acmeAcc.Email != "ops@example.com" {
		t.Fatalf("unexpected ACME account: %+v", acmeAcc)
	}
}
