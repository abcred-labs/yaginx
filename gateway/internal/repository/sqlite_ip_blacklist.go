package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"yaginx-gateway/internal/management"
	"yaginx-gateway/internal/telemetry"
)

func (s *SQLite) SearchIPBlacklist(ctx context.Context, input management.IPBlacklistSearchRequest) (management.Page[management.IPBlacklistRule], error) {
	includeRemoved := input.IncludeRemoved != nil && *input.IncludeRemoved
	keyword := strings.ToLower(strings.TrimSpace(input.Keyword))
	query := `SELECT id, cidr, profile, blocked_count, last_blocked_at, created_at, removed_at FROM gateway_ip_blacklist`
	if !includeRemoved {
		query += ` WHERE removed_at IS NULL`
	}
	query += ` ORDER BY CASE WHEN removed_at IS NULL THEN 0 ELSE 1 END, id DESC`
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return management.Page[management.IPBlacklistRule]{}, err
	}
	defer rows.Close()
	filtered := make([]management.IPBlacklistRule, 0)
	for rows.Next() {
		rule, err := scanSQLiteBlacklist(rows)
		if err != nil {
			return management.Page[management.IPBlacklistRule]{}, err
		}
		if keyword != "" && !matchesBlacklistKeyword(rule, keyword) {
			continue
		}
		filtered = append(filtered, rule)
	}
	if err := rows.Err(); err != nil {
		return management.Page[management.IPBlacklistRule]{}, err
	}
	page, err := management.NormalizePageRequest(input.PageRequest)
	if err != nil {
		return management.Page[management.IPBlacklistRule]{}, err
	}
	paging, offset, err := management.PageWindow(page, int64(len(filtered)))
	if err != nil {
		return management.Page[management.IPBlacklistRule]{}, err
	}
	start := int(offset)
	if start > len(filtered) {
		start = len(filtered)
	}
	end := start + paging.PageSize
	if end > len(filtered) {
		end = len(filtered)
	}
	return management.Page[management.IPBlacklistRule]{
		Records: filtered[start:end],
		Paging:  paging,
	}, nil
}

func matchesBlacklistKeyword(rule management.IPBlacklistRule, keyword string) bool {
	if strings.Contains(strings.ToLower(rule.CIDR), keyword) {
		return true
	}
	if rule.Profile.Country != nil && (strings.Contains(strings.ToLower(rule.Profile.Country.Name), keyword) || strings.Contains(strings.ToLower(rule.Profile.Country.ISOCode), keyword)) {
		return true
	}
	if rule.Profile.City != nil && strings.Contains(strings.ToLower(rule.Profile.City.Name), keyword) {
		return true
	}
	if rule.Profile.ASN != nil && strings.Contains(strings.ToLower(rule.Profile.ASN.Organization), keyword) {
		return true
	}
	return false
}

func (s *SQLite) GetIPBlacklist(ctx context.Context, key string) (management.IPBlacklistRule, error) {
	id, err := parseID(key)
	if err != nil {
		return management.IPBlacklistRule{}, management.ErrNotFound
	}
	row := s.db.QueryRowContext(ctx, `SELECT id, cidr, profile, blocked_count, last_blocked_at, created_at, removed_at FROM gateway_ip_blacklist WHERE id = ?`, id)
	rule, err := scanSQLiteBlacklist(row)
	if errors.Is(err, sql.ErrNoRows) {
		return management.IPBlacklistRule{}, management.ErrNotFound
	}
	return rule, err
}

func (s *SQLite) UpsertIPBlacklist(ctx context.Context, input management.IPBlacklistUpsertRequest) (management.IPBlacklistRule, error) {
	cidr, sampleIP, err := normalizeBlacklistCIDR(input.CIDR)
	if err != nil {
		return management.IPBlacklistRule{}, err
	}
	profile := management.IPProfile{IP: sampleIP.String(), Network: &management.IPProfileNetwork{Type: "unknown"}}
	if lookedUp, lookupErr := s.LookupIP(ctx, sampleIP.String()); lookupErr == nil {
		profile = lookedUp
	}
	profileRaw, err := json.Marshal(profile)
	if err != nil {
		return management.IPBlacklistRule{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return management.IPBlacklistRule{}, err
	}
	defer tx.Rollback()
	var existingID int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM gateway_ip_blacklist WHERE cidr = ? AND removed_at IS NULL LIMIT 1`, cidr).Scan(&existingID)
	now := formatSQLiteTime(time.Now().UTC())
	if err == nil {
		if _, err := tx.ExecContext(ctx, `UPDATE gateway_ip_blacklist SET profile = ? WHERE id = ?`, string(profileRaw), existingID); err != nil {
			return management.IPBlacklistRule{}, err
		}
	} else if errors.Is(err, sql.ErrNoRows) {
		res, err := tx.ExecContext(ctx, `INSERT INTO gateway_ip_blacklist (cidr, profile, blocked_count, created_at) VALUES (?, ?, 0, ?)`, cidr, string(profileRaw), now)
		if err != nil {
			return management.IPBlacklistRule{}, err
		}
		existingID, _ = res.LastInsertId()
	} else {
		return management.IPBlacklistRule{}, err
	}
	if err := tx.Commit(); err != nil {
		return management.IPBlacklistRule{}, err
	}
	s.notifyMutate()
	return s.GetIPBlacklist(ctx, fmt.Sprintf("%d", existingID))
}

func (s *SQLite) RemoveIPBlacklist(ctx context.Context, key string) (management.IPBlacklistRule, error) {
	id, err := parseID(key)
	if err != nil {
		return management.IPBlacklistRule{}, management.ErrNotFound
	}
	now := formatSQLiteTime(time.Now().UTC())
	res, err := s.db.ExecContext(ctx, `UPDATE gateway_ip_blacklist SET removed_at = COALESCE(removed_at, ?) WHERE id = ?`, now, id)
	if err != nil {
		return management.IPBlacklistRule{}, err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return management.IPBlacklistRule{}, management.ErrNotFound
	}
	s.notifyMutate()
	return s.GetIPBlacklist(ctx, key)
}

func (s *SQLite) SummarizeIPBlacklist(ctx context.Context) (management.IPBlacklistSummary, error) {
	var out management.IPBlacklistSummary
	err := s.db.QueryRowContext(ctx, `
SELECT COALESCE(SUM(CASE WHEN removed_at IS NULL THEN 1 ELSE 0 END), 0), COALESCE(SUM(blocked_count), 0)
FROM gateway_ip_blacklist`).Scan(&out.ActiveRules, &out.BlockedTotal)
	return out, err
}

func (s *SQLite) LookupIP(ctx context.Context, raw string) (management.IPProfile, error) {
	helper := &Postgres{ipProfileEndpoint: s.ipProfileEndpoint, ipProfileClient: s.ipProfileClient}
	return helper.LookupIP(ctx, raw)
}

// FlushBlacklistHits batches blocked-IP counters into SQLite without
// incrementing config revision or triggering proxy snapshot reloads.
func (s *SQLite) FlushBlacklistHits(ctx context.Context, events []telemetry.Event) error {
	if len(events) == 0 {
		return nil
	}
	type hit struct {
		count int64
		at    time.Time
	}
	hits := make(map[int64]hit)
	for _, ev := range events {
		if ev.BlacklistRuleID == 0 {
			continue
		}
		current := hits[ev.BlacklistRuleID]
		current.count++
		if ev.At.After(current.at) {
			current.at = ev.At.UTC()
		}
		hits[ev.BlacklistRuleID] = current
	}
	if len(hits) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, item := range hits {
		lastText := formatSQLiteTime(item.at)
		if _, err := tx.ExecContext(ctx, `
UPDATE gateway_ip_blacklist
SET blocked_count = blocked_count + ?,
    last_blocked_at = CASE WHEN last_blocked_at IS NULL OR last_blocked_at < ? THEN ? ELSE last_blocked_at END
WHERE id = ?`, item.count, lastText, lastText, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLite) activeBlacklistCIDRs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT cidr FROM gateway_ip_blacklist WHERE removed_at IS NULL ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var cidr string
		if err := rows.Scan(&cidr); err != nil {
			return nil, err
		}
		out = append(out, cidr)
	}
	return out, rows.Err()
}

func scanSQLiteBlacklist(row interface{ Scan(dest ...any) error }) (management.IPBlacklistRule, error) {
	var id int64
	var cidr, profileRaw, createdRaw string
	var blocked int64
	var lastBlockedRaw, removedRaw sql.NullString
	if err := row.Scan(&id, &cidr, &profileRaw, &blocked, &lastBlockedRaw, &createdRaw, &removedRaw); err != nil {
		return management.IPBlacklistRule{}, err
	}
	var profile management.IPProfile
	_ = json.Unmarshal([]byte(profileRaw), &profile)
	scope := "ip"
	if strings.Contains(cidr, "/") && !strings.HasSuffix(cidr, "/32") && !strings.HasSuffix(cidr, "/128") {
		scope = "cidr"
	}
	removedAt := optionalEpochSeconds(parseNullableSQLiteTime(removedRaw))
	return management.IPBlacklistRule{
		ID:            fmt.Sprintf("%d", id),
		CIDR:          cidr,
		Scope:         scope,
		Profile:       profile,
		BlockedCount:  blocked,
		LastBlockedAt: optionalEpochSeconds(parseNullableSQLiteTime(lastBlockedRaw)),
		CreatedAt:     parseSQLiteTime(createdRaw).Unix(),
		RemovedAt:     removedAt,
		IsActive:      removedAt == nil,
	}, nil
}
