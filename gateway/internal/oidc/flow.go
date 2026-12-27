package oidc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"sync"
	"time"
)

const (
	FlowKindAuthCode = "auth_code"
	FlowKindDevice   = "device"

	AuthCodeFlowTTL    = 5 * time.Minute
	MaxDeviceFlowTTL   = 10 * time.Minute
	MaxDevicePollCount = 180
	MaxMemoryFlows     = 1024
)

// FlowRecord persists a short-lived pending OIDC authorization or device flow.
// TokenHash is the hex-encoded SHA-256 of the opaque state (auth_code) or
// pollId (device). The plaintext token is never stored in the database.
type FlowRecord struct {
	TokenHash       string
	Kind            string
	ProviderID      string
	Nonce           string
	CodeVerifier    string
	DeviceCode      string
	RedirectPath    string
	Remember        bool
	IntervalSeconds int
	PollCount       int
	LastPolledAt    *time.Time
	CreatedAt       time.Time
	ExpiresAt       time.Time
}

// FlowStore abstracts pending OIDC flow persistence. PostgreSQL deployments use
// the gateway_oidc_flow table so multi-node clusters work without LB stickiness;
// SQLite Lite Mode uses MemoryFlowStore.
type FlowStore interface {
	SaveFlow(ctx context.Context, rec FlowRecord) error
	ConsumeFlow(ctx context.Context, kind, tokenHash string, now time.Time) (FlowRecord, bool, error)
	GetFlow(ctx context.Context, kind, tokenHash string, now time.Time) (FlowRecord, bool, error)
	UpdateDevicePoll(ctx context.Context, tokenHash string, intervalSeconds int, polledAt time.Time) error
	DeleteFlow(ctx context.Context, kind, tokenHash string) error
}

// HashFlowToken returns the hex SHA-256 digest of a flow token (state/pollId).
func HashFlowToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// RandomURLToken generates n bytes of CSPRNG entropy encoded as raw base64url.
func RandomURLToken(byteLen int) (string, error) {
	if byteLen < 32 {
		byteLen = 32
	}
	buf := make([]byte, byteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// PKCEChallengeS256 derives the RFC 7636 S256 code_challenge from code_verifier.
func PKCEChallengeS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// MemoryFlowStore is a bounded, concurrency-safe in-memory FlowStore for single
// node deployments (SQLite Lite Mode) and unit tests.
type MemoryFlowStore struct {
	mu      sync.Mutex
	records map[string]FlowRecord
	maxSize int
}

// NewMemoryFlowStore constructs a MemoryFlowStore capped at MaxMemoryFlows.
func NewMemoryFlowStore() *MemoryFlowStore {
	return &MemoryFlowStore{
		records: make(map[string]FlowRecord),
		maxSize: MaxMemoryFlows,
	}
}

func flowMapKey(kind, tokenHash string) string {
	return kind + ":" + tokenHash
}

func (m *MemoryFlowStore) pruneLocked(now time.Time) {
	for k, rec := range m.records {
		if !now.Before(rec.ExpiresAt) {
			delete(m.records, k)
		}
	}
}

func (m *MemoryFlowStore) SaveFlow(_ context.Context, rec FlowRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	m.pruneLocked(now)
	if len(m.records) >= m.maxSize {
		return fmt.Errorf("too many pending OIDC login sessions, please retry later")
	}
	m.records[flowMapKey(rec.Kind, rec.TokenHash)] = rec
	return nil
}

func (m *MemoryFlowStore) ConsumeFlow(_ context.Context, kind, tokenHash string, now time.Time) (FlowRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	key := flowMapKey(kind, tokenHash)
	rec, ok := m.records[key]
	if !ok {
		return FlowRecord{}, false, nil
	}
	delete(m.records, key)
	if !now.Before(rec.ExpiresAt) {
		return FlowRecord{}, false, nil
	}
	return rec, true, nil
}

func (m *MemoryFlowStore) GetFlow(_ context.Context, kind, tokenHash string, now time.Time) (FlowRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	rec, ok := m.records[flowMapKey(kind, tokenHash)]
	if !ok || !now.Before(rec.ExpiresAt) {
		return FlowRecord{}, false, nil
	}
	return rec, true, nil
}

func (m *MemoryFlowStore) UpdateDevicePoll(_ context.Context, tokenHash string, intervalSeconds int, polledAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := flowMapKey(FlowKindDevice, tokenHash)
	rec, ok := m.records[key]
	if !ok {
		return nil
	}
	rec.PollCount++
	if intervalSeconds > 0 {
		rec.IntervalSeconds = intervalSeconds
	}
	t := polledAt.UTC()
	rec.LastPolledAt = &t
	m.records[key] = rec
	return nil
}

func (m *MemoryFlowStore) DeleteFlow(_ context.Context, kind, tokenHash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.records, flowMapKey(kind, tokenHash))
	return nil
}
