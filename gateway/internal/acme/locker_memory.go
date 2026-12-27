package acme

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"yaginx-gateway/internal/platform/hostnorm"
)

// MemoryLocker serializes ACME domain and account operations within a single
// process for Lite Mode (SQLite). It mirrors PostgreSQL's non-blocking
// pg_try_advisory_lock semantics.
type MemoryLocker struct {
	mu   sync.Mutex
	held map[string]struct{}
}

func NewMemoryLocker() *MemoryLocker {
	return &MemoryLocker{held: make(map[string]struct{})}
}

func (l *MemoryLocker) AcquireDomainLock(_ context.Context, domain string) (LockLease, bool, error) {
	normalized, ok := hostnorm.Domain(domain)
	if !ok {
		return nil, false, fmt.Errorf("invalid ACME domain")
	}
	lease := l.acquire("yaginx:acme:" + normalized)
	if lease == nil {
		return nil, false, nil
	}
	return lease, true, nil
}

func (l *MemoryLocker) AcquireAccountLock(_ context.Context, directoryURL string) (LockLease, bool, error) {
	directoryURL = strings.TrimSpace(directoryURL)
	if directoryURL == "" {
		return nil, false, fmt.Errorf("invalid ACME directory URL")
	}
	lease := l.acquire("yaginx:acme-account:" + directoryURL)
	if lease == nil {
		return nil, false, nil
	}
	return lease, true, nil
}

func (l *MemoryLocker) acquire(key string) LockLease {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held == nil {
		l.held = make(map[string]struct{})
	}
	if _, exists := l.held[key]; exists {
		return nil
	}
	l.held[key] = struct{}{}
	return &memoryLockLease{locker: l, key: key}
}

type memoryLockLease struct {
	locker *MemoryLocker
	key    string
	once   sync.Once
}

func (m *memoryLockLease) Release(context.Context) {
	if m == nil || m.locker == nil {
		return
	}
	m.once.Do(func() {
		m.locker.mu.Lock()
		delete(m.locker.held, m.key)
		m.locker.mu.Unlock()
	})
}
