package repository

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"yaginx-gateway/internal/database"
	"yaginx-gateway/internal/management"
)

func TestSQLiteDeleteDomainByHostnameAndConflict(t *testing.T) {
	ctx := context.Background()
	db, err := database.OpenSQLite(ctx, filepath.Join(t.TempDir(), "delete-domain.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	if err := database.EnsureSQLiteMigrated(ctx, db, nil); err != nil {
		t.Fatalf("migrate sqlite: %v", err)
	}
	store := NewSQLite(db)

	orphanName := "orphan.example.com"
	if _, err := store.UpsertDomain(ctx, management.DomainUpsertRequest{Name: &orphanName}); err != nil {
		t.Fatalf("upsert orphan domain: %v", err)
	}
	// Delete by uppercase + trailing dot hostname should succeed and remove the domain.
	if err := store.DeleteDomain(ctx, "ORPHAN.example.com."); err != nil {
		t.Fatalf("delete orphan domain by name: %v", err)
	}
	if _, err := store.GetDomain(ctx, orphanName); !errors.Is(err, management.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}

	// Deleting a host bound to a website must fail with ErrConflict.
	siteName := "BoundSite"
	boundHost := "bound.example.com"
	if _, err := store.UpsertWebsite(ctx, management.WebsiteUpsertRequest{
		Name:        &siteName,
		DefaultHost: &boundHost,
	}); err != nil {
		t.Fatalf("upsert website: %v", err)
	}
	if err := store.DeleteDomain(ctx, boundHost); !errors.Is(err, management.ErrConflict) {
		t.Fatalf("expected ErrConflict for bound host, got %v", err)
	}
}
