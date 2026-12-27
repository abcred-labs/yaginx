package repository

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

func parseID(raw string) (int64, error) {
	return strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
}

// SQLite owns single-node Lite Mode persistence for the 16 control-plane tables.
// Every mutating operation increments the in-process revision counter and
// notifies the reload callback only AFTER the SQLite transaction commits.
type SQLite struct {
	db                *sql.DB
	mu                sync.Mutex
	revision          atomic.Int64
	onMutate          func(int64)
	onRestart         func()
	ipProfileEndpoint string
	ipProfileClient   *http.Client
	nodeID            string
	softwareVersion   string
	gitSHA            string
}

func NewSQLite(db *sql.DB) *SQLite {
	return &SQLite{
		db:                db,
		ipProfileEndpoint: "https://tools.abc.red",
		ipProfileClient:   &http.Client{Timeout: 3 * time.Second},
	}
}

func (s *SQLite) DB() *sql.DB { return s.db }

func (s *SQLite) SetOnMutate(fn func(int64)) {
	s.mu.Lock()
	s.onMutate = fn
	s.mu.Unlock()
}

func (s *SQLite) SetOnRestart(fn func()) {
	s.mu.Lock()
	s.onRestart = fn
	s.mu.Unlock()
}

func (s *SQLite) SetRuntimeIdentity(nodeID, version, gitSHA string) {
	s.mu.Lock()
	s.nodeID = strings.TrimSpace(nodeID)
	s.softwareVersion = strings.TrimSpace(version)
	s.gitSHA = strings.TrimSpace(gitSHA)
	s.mu.Unlock()
}

func (s *SQLite) SetIPProfileTimeout(timeout time.Duration) {
	if timeout > 0 {
		s.ipProfileClient = &http.Client{Timeout: timeout}
	}
}

// Revision satisfies configsync.RevisionSource in single-node Lite Mode.
func (s *SQLite) Revision(context.Context) (int64, error) {
	return s.revision.Load(), nil
}

func (s *SQLite) notifyMutate() {
	rev := s.revision.Add(1)
	s.mu.Lock()
	cb := s.onMutate
	s.mu.Unlock()
	if cb != nil {
		cb(rev)
	}
}

func formatSQLiteTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func formatNullableSQLiteTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseSQLiteTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02"} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed.UTC()
		}
	}
	return time.Time{}
}

func parseNullableSQLiteTime(raw sql.NullString) *time.Time {
	if !raw.Valid || strings.TrimSpace(raw.String) == "" {
		return nil
	}
	parsed := parseSQLiteTime(raw.String)
	if parsed.IsZero() {
		return nil
	}
	return &parsed
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func intToBool(v int) bool { return v != 0 }

func isSQLiteUniqueError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "constraint failed: UNIQUE")
}
