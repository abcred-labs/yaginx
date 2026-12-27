package acme

import (
	"context"
	"sync"
	"time"
)

type memoryKVEntry struct {
	value     string
	expiresAt time.Time
}

// MemoryKVStore is an in-process TTL key-value store for HTTP-01 ACME
// challenges in single-node Lite Mode, eliminating the need for a
// gateway_acme_key_value SQLite table.
type MemoryKVStore struct {
	mu      sync.RWMutex
	entries map[string]memoryKVEntry
	now     func() time.Time
}

func NewMemoryKVStore() *MemoryKVStore {
	return &MemoryKVStore{
		entries: make(map[string]memoryKVEntry),
		now:     func() time.Time { return time.Now().UTC() },
	}
}

func (s *MemoryKVStore) SetACMEKeyValue(_ context.Context, key, value string, expiresAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries == nil {
		s.entries = make(map[string]memoryKVEntry)
	}
	s.pruneLocked(s.currentTime())
	s.entries[key] = memoryKVEntry{value: value, expiresAt: expiresAt.UTC()}
	return nil
}

func (s *MemoryKVStore) GetACMEKeyValue(_ context.Context, key string) (string, bool, error) {
	now := s.currentTime()
	s.mu.RLock()
	entry, ok := s.entries[key]
	s.mu.RUnlock()
	if !ok {
		return "", false, nil
	}
	if !entry.expiresAt.After(now) {
		s.mu.Lock()
		if current, exists := s.entries[key]; exists && !current.expiresAt.After(now) {
			delete(s.entries, key)
		}
		s.mu.Unlock()
		return "", false, nil
	}
	return entry.value, true, nil
}

func (s *MemoryKVStore) PruneACMEKeyValues(_ context.Context, now time.Time) error {
	s.mu.Lock()
	s.pruneLocked(now.UTC())
	s.mu.Unlock()
	return nil
}

func (s *MemoryKVStore) pruneLocked(now time.Time) {
	for k, entry := range s.entries {
		if !entry.expiresAt.After(now) {
			delete(s.entries, k)
		}
	}
}

func (s *MemoryKVStore) currentTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now().UTC()
}
