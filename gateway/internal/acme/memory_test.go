package acme

import (
	"context"
	"testing"
	"time"
)

func TestMemoryLockerExclusivityAndNormalization(t *testing.T) {
	ctx := context.Background()
	locker := NewMemoryLocker()

	first, acquired, err := locker.AcquireDomainLock(ctx, "BÜCHER.example.")
	if err != nil || !acquired || first == nil {
		t.Fatalf("first AcquireDomainLock got acquired=%v err=%v", acquired, err)
	}
	second, acquired, err := locker.AcquireDomainLock(ctx, "xn--bcher-kva.example")
	if err != nil || acquired || second != nil {
		t.Fatalf("duplicate AcquireDomainLock got acquired=%v err=%v", acquired, err)
	}
	other, acquired, err := locker.AcquireDomainLock(ctx, "other.example")
	if err != nil || !acquired || other == nil {
		t.Fatalf("other AcquireDomainLock got acquired=%v err=%v", acquired, err)
	}
	first.Release(ctx)
	first.Release(ctx) // idempotent

	retry, acquired, err := locker.AcquireDomainLock(ctx, "xn--bcher-kva.example")
	if err != nil || !acquired || retry == nil {
		t.Fatalf("retry AcquireDomainLock after release got acquired=%v err=%v", acquired, err)
	}
	retry.Release(ctx)
	other.Release(ctx)

	acc1, acquired, err := locker.AcquireAccountLock(ctx, "https://acme.example/directory")
	if err != nil || !acquired || acc1 == nil {
		t.Fatalf("first AcquireAccountLock got acquired=%v err=%v", acquired, err)
	}
	if acc2, ok, err := locker.AcquireAccountLock(ctx, "https://acme.example/directory"); err != nil || ok || acc2 != nil {
		t.Fatalf("duplicate AcquireAccountLock got acquired=%v err=%v", ok, err)
	}
	acc1.Release(ctx)
}

func TestMemoryKVStoreTTLAndPruning(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	store := NewMemoryKVStore()
	store.now = func() time.Time { return now }

	if err := store.SetACMEKeyValue(ctx, "token-1", "keyauth-1", now.Add(5*time.Minute)); err != nil {
		t.Fatalf("SetACMEKeyValue: %v", err)
	}
	got, ok, err := store.GetACMEKeyValue(ctx, "token-1")
	if err != nil || !ok || got != "keyauth-1" {
		t.Fatalf("GetACMEKeyValue got=%q ok=%v err=%v", got, ok, err)
	}

	now = now.Add(6 * time.Minute)
	if got, ok, err := store.GetACMEKeyValue(ctx, "token-1"); err != nil || ok || got != "" {
		t.Fatalf("expired GetACMEKeyValue got=%q ok=%v err=%v", got, ok, err)
	}
}
