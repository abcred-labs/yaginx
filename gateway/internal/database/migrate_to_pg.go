package database

import (
	"context"
	"fmt"
	"io"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresImportOptions controls SQLite -> PostgreSQL migration behavior.
type PostgresImportOptions struct {
	DryRun bool
	Output io.Writer
}

// ImportBundleToPostgres atomically imports a validated PortableBundle into a
// PostgreSQL v2 database. Empty target databases are initialized automatically;
// non-empty databases are refused fail-closed.
func ImportBundleToPostgres(ctx context.Context, targetDSN string, bundle PortableBundle, opts PostgresImportOptions) error {
	if err := ValidatePortableBundle(bundle); err != nil {
		return err
	}
	if err := Check(ctx, targetDSN, 15); err != nil {
		return fmt.Errorf("target postgres check: %w", err)
	}
	state, err := DatabaseState(ctx, targetDSN)
	if err != nil {
		return fmt.Errorf("inspect target postgres state: %w", err)
	}
	if state == StateUnsupported {
		return fmt.Errorf("target postgres schema is unsupported")
	}

	if opts.DryRun {
		if state != StateUninitialized {
			pool, err := pgxpool.New(ctx, targetDSN)
			if err != nil {
				return err
			}
			defer pool.Close()
			if err := ensureTargetPostgresEmpty(ctx, pool); err != nil {
				return err
			}
		}
		if opts.Output != nil {
			_, _ = fmt.Fprintf(opts.Output,
				"dry-run ok: target=%s accounts=%d websites=%d domains=%d certificates=%d orders=%d blacklist=%d credentials=%d settings=%d\n",
				state, len(bundle.Data.Accounts), len(bundle.Data.Websites), len(bundle.Data.WebDomains),
				len(bundle.Data.Certificates), len(bundle.Data.CertificateOrders), len(bundle.Data.IPBlacklist),
				len(bundle.Data.APICredentials), len(bundle.Data.SystemSettings),
			)
		}
		return nil
	}

	if state == StateUninitialized {
		if err := InitializeV2(ctx, targetDSN, io.Discard); err != nil {
			return fmt.Errorf("initialize target postgres: %w", err)
		}
	} else if state == StateCurrentV2Pending {
		if err := MigrateV2(ctx, targetDSN, io.Discard); err != nil {
			return fmt.Errorf("migrate target postgres: %w", err)
		}
	}

	pool, err := pgxpool.New(ctx, targetDSN)
	if err != nil {
		return fmt.Errorf("connect target postgres: %w", err)
	}
	defer pool.Close()

	if err := ensureTargetPostgresEmpty(ctx, pool); err != nil {
		return err
	}

	tx, err := pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	if err := writePortableDataToPostgresTx(ctx, tx, bundle.Data); err != nil {
		return err
	}
	if err := resetPostgresIdentitySequencesTx(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit postgres migration transaction: %w", err)
	}

	if opts.Output != nil {
		_, _ = fmt.Fprintf(opts.Output,
			"migrated to postgres: accounts=%d websites=%d domains=%d certificates=%d orders=%d blacklist=%d credentials=%d settings=%d\n",
			len(bundle.Data.Accounts), len(bundle.Data.Websites), len(bundle.Data.WebDomains),
			len(bundle.Data.Certificates), len(bundle.Data.CertificateOrders), len(bundle.Data.IPBlacklist),
			len(bundle.Data.APICredentials), len(bundle.Data.SystemSettings),
		)
	}
	return nil
}

func ensureTargetPostgresEmpty(ctx context.Context, pool *pgxpool.Pool) error {
	for _, table := range []string{"account", "website", "web_domain", "gateway_certificate", "gateway_ip_blacklist", "gateway_api_credential"} {
		var count int64
		if err := pool.QueryRow(ctx, "SELECT COUNT(*) FROM public."+table).Scan(&count); err != nil {
			return fmt.Errorf("check target table %s: %w", table, err)
		}
		if count > 0 {
			return fmt.Errorf("refusing migration: target postgres table %q is not empty (%d rows)", table, count)
		}
	}
	return nil
}

func writePortableDataToPostgresTx(ctx context.Context, tx pgx.Tx, data PortableData) error {
	for _, a := range data.Accounts {
		if _, err := tx.Exec(ctx, `
INSERT INTO public.account (id, email, password, password_hash, password_salt)
VALUES ($1, $2, $3, $4, $5)`, a.ID, a.Email, a.Password, a.PasswordHash, a.PasswordSalt); err != nil {
			return fmt.Errorf("import account id=%d: %w", a.ID, err)
		}
	}

	for _, s := range data.AccountSessions {
		if _, err := tx.Exec(ctx, `
INSERT INTO public.account_session (
    id, account_id, refresh_token_hash, remembered, user_agent, client_ip,
    issued_at, last_used_at, idle_expires_at, absolute_expires_at, revoked_at
) VALUES ($1, $2, $3, $4, $5, $6, $7::timestamptz, $8::timestamptz, $9::timestamptz, $10::timestamptz, $11::timestamptz)`,
			s.ID, s.AccountID, s.RefreshTokenHash, s.Remembered, s.UserAgent, s.ClientIP,
			s.IssuedAt, s.LastUsedAt, s.IdleExpiresAt, s.AbsoluteExpiresAt, s.RevokedAt); err != nil {
			return fmt.Errorf("import account_session id=%d: %w", s.ID, err)
		}
	}

	for _, r := range data.AccountPasswordRecoveries {
		if _, err := tx.Exec(ctx, `
INSERT INTO public.account_password_recovery (
    id, recovery_id, account_id, account_email, email_verified, code_hash, code_salt,
    code_expire_ts, failed_attempts, status, create_ts, update_ts
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
			r.ID, r.RecoveryID, r.AccountID, r.AccountEmail, r.EmailVerified, r.CodeHash, r.CodeSalt,
			r.CodeExpireTS, r.FailedAttempts, r.Status, r.CreateTS, r.UpdateTS); err != nil {
			return fmt.Errorf("import account_password_recovery id=%d: %w", r.ID, err)
		}
	}

	if rm := data.RuntimeMaterial; rm != nil {
		if _, err := tx.Exec(ctx, `
INSERT INTO public.gateway_runtime_material (singleton_id, jwt_current, jwt_previous, created_at, updated_at)
VALUES (1, $1, $2, $3::timestamptz, $4::timestamptz)
ON CONFLICT (singleton_id) DO UPDATE SET
    jwt_current = excluded.jwt_current,
    jwt_previous = excluded.jwt_previous,
    updated_at = excluded.updated_at`,
			rm.JWTCurrent, rm.JWTPrevious, rm.CreatedAt, rm.UpdatedAt); err != nil {
			return fmt.Errorf("import gateway_runtime_material: %w", err)
		}
	}

	for _, st := range data.SystemSettings {
		if _, err := tx.Exec(ctx, `
INSERT INTO public.gateway_system_setting (setting_key, updated_at, content_type, updated_by_account_id, value)
VALUES ($1, $2::timestamptz, $3, $4, $5::jsonb)
ON CONFLICT (setting_key) DO UPDATE SET
    updated_at = excluded.updated_at,
    content_type = excluded.content_type,
    updated_by_account_id = excluded.updated_by_account_id,
    value = excluded.value`,
			st.SettingKey, st.UpdatedAt, st.ContentType, st.UpdatedByAccountID, string(st.Value)); err != nil {
			return fmt.Errorf("import gateway_system_setting %s: %w", st.SettingKey, err)
		}
	}

	for _, d := range data.WebDomains {
		if _, err := tx.Exec(ctx, `
INSERT INTO public.web_domain (id, name, is_use_free_cert, is_verified, free_cert_message)
VALUES ($1, $2, $3, $4, $5)`,
			d.ID, d.Name, d.IsUseFreeCert, d.IsVerified, d.FreeCertMessage); err != nil {
			return fmt.Errorf("import web_domain id=%d: %w", d.ID, err)
		}
	}

	for _, acc := range data.ACMEAccounts {
		if _, err := tx.Exec(ctx, `
INSERT INTO public.gateway_acme_account (
    id, directory_url, email, account_url, created_at, updated_at, private_key_pem, registration_json
) VALUES ($1, $2, $3, $4, $5::timestamptz, $6::timestamptz, $7, $8)`,
			acc.ID, acc.DirectoryURL, acc.Email, acc.AccountURL, acc.CreatedAt, acc.UpdatedAt, acc.PrivateKeyPEM, acc.RegistrationJSON); err != nil {
			return fmt.Errorf("import gateway_acme_account id=%d: %w", acc.ID, err)
		}
	}

	// Two-pass certificate insert to respect self-referencing replaced_by_id FK.
	for _, c := range data.Certificates {
		if _, err := tx.Exec(ctx, `
INSERT INTO public.gateway_certificate (
    id, fingerprint, dns_names, issuer, serial_number, not_before, not_after, source, status,
    created_at, updated_at, fingerprint_sha256, is_active, replaced_by_id, certificate_pem, private_key_pem
) VALUES ($1, $2, $3, $4, $5, $6::timestamptz, $7::timestamptz, $8, $9, $10::timestamptz, $11::timestamptz, $12, $13, NULL, $14, $15)`,
			c.ID, c.Fingerprint, c.DNSNames, c.Issuer, c.SerialNumber, c.NotBefore, c.NotAfter, c.Source, c.Status,
			c.CreatedAt, c.UpdatedAt, c.FingerprintSHA256, c.IsActive, c.CertificatePEM, c.PrivateKeyPEM); err != nil {
			return fmt.Errorf("import gateway_certificate id=%d: %w", c.ID, err)
		}
	}
	for _, c := range data.Certificates {
		if c.ReplacedByID != nil {
			if _, err := tx.Exec(ctx, `UPDATE public.gateway_certificate SET replaced_by_id = $1 WHERE id = $2`, *c.ReplacedByID, c.ID); err != nil {
				return fmt.Errorf("link gateway_certificate replaced_by_id id=%d: %w", c.ID, err)
			}
		}
	}

	for _, w := range data.Websites {
		if _, err := tx.Exec(ctx, `
INSERT INTO public.website (
    id, name, specifications, hosts, proxy_rules, create_time, update_time, proxy_transforms, simple_responses, data_schema_version
) VALUES ($1, $2, $3::jsonb, $4::jsonb, $5::jsonb, $6::timestamptz, $7::timestamptz, $8::jsonb, $9::jsonb, $10)`,
			w.ID, w.Name, rawJSONArg(w.Specifications), rawJSONArg(w.Hosts), rawJSONArg(w.ProxyRules),
			w.CreateTime, w.UpdateTime, rawJSONArg(w.ProxyTransforms), rawJSONArg(w.SimpleResponses), w.DataSchemaVersion); err != nil {
			return fmt.Errorf("import website id=%d: %w", w.ID, err)
		}
	}

	for _, o := range data.CertificateOrders {
		if _, err := tx.Exec(ctx, `
INSERT INTO public.gateway_certificate_order (
    id, domains, status, node_id, acme_order_url, attempt, error_message, next_retry_at,
    started_at, finished_at, domain_name, account_id, certificate_id, order_url, error_class,
    next_attempt_at, created_at, updated_at
) VALUES ($1, $2, $3, NULL, $4, $5, $6, $7::timestamptz, $8::timestamptz, $9::timestamptz, $10, $11, $12, $13, $14, $15::timestamptz, $16::timestamptz, $17::timestamptz)`,
			o.ID, o.Domains, o.Status, o.ACMEOrderURL, o.Attempt, o.ErrorMessage, o.NextRetryAt,
			o.StartedAt, o.FinishedAt, o.DomainName, o.AccountID, o.CertificateID, o.OrderURL, o.ErrorClass,
			o.NextAttemptAt, o.CreatedAt, o.UpdatedAt); err != nil {
			return fmt.Errorf("import gateway_certificate_order id=%d: %w", o.ID, err)
		}
	}

	for _, l := range data.CertificateOrderLogs {
		if _, err := tx.Exec(ctx, `
INSERT INTO public.gateway_certificate_order_log (
    id, order_id, occurred_at, operation, status, result, error_code, message, node_id, attempt
) VALUES ($1, $2, $3::timestamptz, $4, $5, $6, $7, $8, NULL, $9)`,
			l.ID, l.OrderID, l.OccurredAt, l.Operation, l.Status, l.Result, l.ErrorCode, l.Message, l.Attempt); err != nil {
			return fmt.Errorf("import gateway_certificate_order_log id=%d: %w", l.ID, err)
		}
	}

	for _, at := range data.ACMEAttempts {
		if _, err := tx.Exec(ctx, `
INSERT INTO public.gateway_acme_attempt (
    id, domain_name, trigger, outcome, order_id, message, started_at, finished_at
) VALUES ($1, $2, $3, $4, $5, $6, $7::timestamptz, $8::timestamptz)`,
			at.ID, at.DomainName, at.Trigger, at.Outcome, at.OrderID, at.Message, at.StartedAt, at.FinishedAt); err != nil {
			return fmt.Errorf("import gateway_acme_attempt id=%d: %w", at.ID, err)
		}
	}

	for _, st := range data.ACMEAutoStates {
		if _, err := tx.Exec(ctx, `
INSERT INTO public.gateway_acme_auto_state (
    domain_name, fail_days, last_fail_day, stopped_at, stop_reason, updated_at
) VALUES ($1, $2, $3::date, $4::timestamptz, $5, $6::timestamptz)`,
			st.DomainName, st.FailDays, st.LastFailDay, st.StoppedAt, st.StopReason, st.UpdatedAt); err != nil {
			return fmt.Errorf("import gateway_acme_auto_state %s: %w", st.DomainName, err)
		}
	}

	for _, b := range data.IPBlacklist {
		if _, err := tx.Exec(ctx, `
INSERT INTO public.gateway_ip_blacklist (
    id, cidr, profile, blocked_count, last_blocked_at, created_at, removed_at
) VALUES ($1, $2::cidr, $3::jsonb, $4, $5::timestamptz, $6::timestamptz, $7::timestamptz)`,
			b.ID, b.CIDR, string(b.Profile), b.BlockedCount, b.LastBlockedAt, b.CreatedAt, b.RemovedAt); err != nil {
			return fmt.Errorf("import gateway_ip_blacklist id=%d: %w", b.ID, err)
		}
	}

	for _, cred := range data.APICredentials {
		if _, err := tx.Exec(ctx, `
INSERT INTO public.gateway_api_credential (
    id, name, purpose, token_prefix, token_hash, status, created_at, updated_at, revoked_at
) VALUES ($1, $2, $3, $4, $5, $6, $7::timestamptz, $8::timestamptz, $9::timestamptz)`,
			cred.ID, cred.Name, cred.Purpose, cred.TokenPrefix, cred.TokenHash, cred.Status,
			cred.CreatedAt, cred.UpdatedAt, cred.RevokedAt); err != nil {
			return fmt.Errorf("import gateway_api_credential id=%d: %w", cred.ID, err)
		}
	}

	return nil
}

// resetPostgresIdentitySequencesTx aligns every IDENTITY sequence so subsequent
// inserts never collide with migrated IDs, while empty tables start at id=1.
func resetPostgresIdentitySequencesTx(ctx context.Context, tx pgx.Tx) error {
	tables := []string{
		"account",
		"account_session",
		"account_password_recovery",
		"web_domain",
		"website",
		"gateway_acme_account",
		"gateway_certificate",
		"gateway_certificate_order",
		"gateway_certificate_order_log",
		"gateway_acme_attempt",
		"gateway_ip_blacklist",
		"gateway_api_credential",
	}
	for _, table := range tables {
		query := fmt.Sprintf(
			`SELECT setval(pg_get_serial_sequence('public.%s', 'id'), COALESCE(MAX(id), 1), MAX(id) IS NOT NULL) FROM public.%s`,
			table, table,
		)
		if _, err := tx.Exec(ctx, query); err != nil {
			return fmt.Errorf("reset sequence for %s: %w", table, err)
		}
	}
	return nil
}

func rawJSONArg(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}
