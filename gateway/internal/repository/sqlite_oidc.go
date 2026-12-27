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
	"yaginx-gateway/internal/oidc"
)

// GetOIDCSettings reads the persisted multi-provider OIDC configuration from
// gateway_system_setting. When absent, it returns oidc.DefaultSettings().
func (s *SQLite) GetOIDCSettings(ctx context.Context) (oidc.Settings, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM gateway_system_setting WHERE setting_key = ?`, oidc.SettingKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return oidc.DefaultSettings(), nil
	}
	if err != nil {
		return oidc.Settings{}, err
	}
	var out oidc.Settings
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return oidc.Settings{}, fmt.Errorf("decode %s: %w", oidc.SettingKey, err)
	}
	if out.Providers == nil {
		out.Providers = []oidc.ProviderConfig{}
	}
	return out, nil
}

// SetOIDCSettings persists the multi-provider OIDC configuration in SQLite.
func (s *SQLite) SetOIDCSettings(ctx context.Context, settings oidc.Settings) error {
	payload, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	now := formatSQLiteTime(time.Now().UTC())
	_, err = s.db.ExecContext(ctx, `
INSERT INTO gateway_system_setting (setting_key, updated_at, content_type, updated_by_account_id, value)
VALUES (?, ?, 'application/json', NULL, ?)
ON CONFLICT (setting_key) DO UPDATE SET updated_at = excluded.updated_at, value = excluded.value`,
		oidc.SettingKey, now, string(payload))
	return err
}

// EnsureOIDCAccount resolves an account by case-insensitive email and
// optionally creates an OIDC-managed account inside a serialized transaction.
func (s *SQLite) EnsureOIDCAccount(ctx context.Context, email string, autoCreate bool) (management.Account, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return management.Account{}, fmt.Errorf("%w: email is required", management.ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return management.Account{}, err
	}
	defer tx.Rollback()

	var acct management.Account
	err = tx.QueryRowContext(ctx, `SELECT id, COALESCE(email, '') FROM account WHERE lower(email) = lower(?) ORDER BY id ASC LIMIT 1`, email).
		Scan(&acct.ID, &acct.Email)
	if err == nil {
		if err := tx.Commit(); err != nil {
			return management.Account{}, err
		}
		return acct, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return management.Account{}, err
	}
	if !autoCreate {
		return management.Account{}, fmt.Errorf("%w: account not found", management.ErrNotFound)
	}

	res, err := tx.ExecContext(ctx,
		`INSERT INTO account (email, password, password_hash, password_salt) VALUES (?, NULL, ?, NULL)`,
		email, oidc.ManagedPasswordHashSentinel)
	if err != nil {
		return management.Account{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return management.Account{}, err
	}
	if err := tx.Commit(); err != nil {
		return management.Account{}, err
	}
	return management.Account{ID: id, Email: email}, nil
}
