package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"yaginx-gateway/internal/management"
	"yaginx-gateway/internal/oidc"
)

// GetOIDCSettings reads the persisted multi-provider OIDC configuration from
// gateway_system_setting. When absent, it returns oidc.DefaultSettings() which
// pre-populates the disabled Feinian IDS preset.
func (p *Postgres) GetOIDCSettings(ctx context.Context) (oidc.Settings, error) {
	var raw string
	err := p.pool.QueryRow(ctx, "SELECT value::text FROM gateway_system_setting WHERE setting_key=$1", oidc.SettingKey).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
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

// SetOIDCSettings atomically persists the multi-provider OIDC settings.
func (p *Postgres) SetOIDCSettings(ctx context.Context, settings oidc.Settings) error {
	payload, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	_, err = p.pool.Exec(ctx,
		`INSERT INTO gateway_system_setting(setting_key,value,content_type,updated_at)
		 VALUES($1,$2::jsonb,'application/json',clock_timestamp())
		 ON CONFLICT(setting_key) DO UPDATE SET value=excluded.value,updated_at=clock_timestamp()`,
		oidc.SettingKey, string(payload))
	return err
}

// EnsureOIDCAccount resolves an account by case-insensitive email. When
// autoCreate is true and no account exists, it creates an OIDC-managed account
// with password=NULL, password_salt=NULL, password_hash='!oidc-managed!' under
// a per-email advisory lock so concurrent logins cannot create duplicate rows.
func (p *Postgres) EnsureOIDCAccount(ctx context.Context, email string, autoCreate bool) (management.Account, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return management.Account{}, fmt.Errorf("%w: email is required", management.ErrInvalid)
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return management.Account{}, err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('yaginx:account:' || lower($1),0))", email); err != nil {
		return management.Account{}, err
	}

	var acct management.Account
	err = tx.QueryRow(ctx, "SELECT id, email FROM account WHERE lower(email)=lower($1) ORDER BY id ASC LIMIT 1", email).Scan(&acct.ID, &acct.Email)
	if err == nil {
		if err := tx.Commit(ctx); err != nil {
			return management.Account{}, err
		}
		return acct, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return management.Account{}, err
	}
	if !autoCreate {
		return management.Account{}, fmt.Errorf("%w: account not found", management.ErrNotFound)
	}

	if err := tx.QueryRow(ctx,
		"INSERT INTO account(email,password,password_hash,password_salt) VALUES($1,NULL,$2,NULL) RETURNING id, email",
		email, oidc.ManagedPasswordHashSentinel).Scan(&acct.ID, &acct.Email); err != nil {
		return management.Account{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return management.Account{}, err
	}
	return acct, nil
}

// --- oidc.FlowStore implementation backed by gateway_oidc_flow ---

func (p *Postgres) SaveFlow(ctx context.Context, rec oidc.FlowRecord) error {
	// Opportunistically prune expired rows so the table stays tiny.
	_, _ = p.pool.Exec(ctx, "DELETE FROM gateway_oidc_flow WHERE expires_at <= clock_timestamp()")
	_, err := p.pool.Exec(ctx, `
INSERT INTO gateway_oidc_flow (
	kind, token_hash, provider_id, nonce, code_verifier, device_code,
	redirect_path, remember, interval_seconds, poll_count, last_polled_at, created_at, expires_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
ON CONFLICT (kind, token_hash) DO UPDATE SET
	provider_id=excluded.provider_id,
	nonce=excluded.nonce,
	code_verifier=excluded.code_verifier,
	device_code=excluded.device_code,
	redirect_path=excluded.redirect_path,
	remember=excluded.remember,
	interval_seconds=excluded.interval_seconds,
	poll_count=excluded.poll_count,
	last_polled_at=excluded.last_polled_at,
	expires_at=excluded.expires_at`,
		rec.Kind, rec.TokenHash, rec.ProviderID, rec.Nonce, rec.CodeVerifier, rec.DeviceCode,
		rec.RedirectPath, rec.Remember, rec.IntervalSeconds, rec.PollCount, rec.LastPolledAt, rec.CreatedAt, rec.ExpiresAt)
	return err
}

func (p *Postgres) ConsumeFlow(ctx context.Context, kind, tokenHash string, now time.Time) (oidc.FlowRecord, bool, error) {
	var rec oidc.FlowRecord
	err := p.pool.QueryRow(ctx, `
DELETE FROM gateway_oidc_flow
WHERE kind=$1 AND token_hash=$2 AND expires_at > $3
RETURNING kind, token_hash, provider_id, nonce, code_verifier, device_code,
          redirect_path, remember, interval_seconds, poll_count, last_polled_at, created_at, expires_at`,
		kind, tokenHash, now.UTC()).Scan(
		&rec.Kind, &rec.TokenHash, &rec.ProviderID, &rec.Nonce, &rec.CodeVerifier, &rec.DeviceCode,
		&rec.RedirectPath, &rec.Remember, &rec.IntervalSeconds, &rec.PollCount, &rec.LastPolledAt, &rec.CreatedAt, &rec.ExpiresAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return oidc.FlowRecord{}, false, nil
	}
	if err != nil {
		return oidc.FlowRecord{}, false, err
	}
	return rec, true, nil
}

func (p *Postgres) GetFlow(ctx context.Context, kind, tokenHash string, now time.Time) (oidc.FlowRecord, bool, error) {
	var rec oidc.FlowRecord
	err := p.pool.QueryRow(ctx, `
SELECT kind, token_hash, provider_id, nonce, code_verifier, device_code,
       redirect_path, remember, interval_seconds, poll_count, last_polled_at, created_at, expires_at
FROM gateway_oidc_flow
WHERE kind=$1 AND token_hash=$2 AND expires_at > $3`,
		kind, tokenHash, now.UTC()).Scan(
		&rec.Kind, &rec.TokenHash, &rec.ProviderID, &rec.Nonce, &rec.CodeVerifier, &rec.DeviceCode,
		&rec.RedirectPath, &rec.Remember, &rec.IntervalSeconds, &rec.PollCount, &rec.LastPolledAt, &rec.CreatedAt, &rec.ExpiresAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return oidc.FlowRecord{}, false, nil
	}
	if err != nil {
		return oidc.FlowRecord{}, false, err
	}
	return rec, true, nil
}

func (p *Postgres) UpdateDevicePoll(ctx context.Context, tokenHash string, intervalSeconds int, polledAt time.Time) error {
	_, err := p.pool.Exec(ctx, `
UPDATE gateway_oidc_flow
SET poll_count = poll_count + 1,
    interval_seconds = CASE WHEN $2 > 0 THEN $2 ELSE interval_seconds END,
    last_polled_at = $3
WHERE kind = $1 AND token_hash = $4`,
		oidc.FlowKindDevice, intervalSeconds, polledAt.UTC(), tokenHash)
	return err
}

func (p *Postgres) DeleteFlow(ctx context.Context, kind, tokenHash string) error {
	_, err := p.pool.Exec(ctx, "DELETE FROM gateway_oidc_flow WHERE kind=$1 AND token_hash=$2", kind, tokenHash)
	return err
}
