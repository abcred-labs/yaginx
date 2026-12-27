package repository

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"yaginx-gateway/internal/management"
	"yaginx-gateway/internal/oidc"
)

func (s *SQLite) Login(ctx context.Context, email, password string) (management.Account, error) {
	email = strings.TrimSpace(email)
	if email == "" || password == "" {
		return management.Account{}, fmt.Errorf("%w: invalid credentials", management.ErrNotFound)
	}
	var id int64
	var storedEmail, legacyPassword, hash, salt sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT id, email, password, password_hash, password_salt FROM account WHERE lower(email) = lower(?) LIMIT 1`, email).
		Scan(&id, &storedEmail, &legacyPassword, &hash, &salt)
	if errors.Is(err, sql.ErrNoRows) {
		return management.Account{}, fmt.Errorf("%w: account not found", management.ErrNotFound)
	}
	if err != nil {
		return management.Account{}, err
	}
	if hash.Valid && strings.HasPrefix(hash.String, oidc.ManagedPasswordHashSentinel) {
		return management.Account{}, fmt.Errorf("%w: password verification failed", management.ErrNotFound)
	}
	if hash.Valid && hash.String != "" && salt.Valid && salt.String != "" {
		expected := passwordHash(password, salt.String)
		if subtle.ConstantTimeCompare([]byte(expected), []byte(hash.String)) != 1 {
			return management.Account{}, fmt.Errorf("%w: password verification failed", management.ErrNotFound)
		}
		return management.Account{ID: id, Email: storedEmail.String}, nil
	}
	if legacyPassword.Valid && legacyPassword.String != "" && subtle.ConstantTimeCompare([]byte(legacyPassword.String), []byte(password)) == 1 {
		nextSalt, err := randomSalt()
		if err == nil {
			_, _ = s.db.ExecContext(ctx, `UPDATE account SET password = NULL, password_hash = ?, password_salt = ? WHERE id = ?`, passwordHash(password, nextSalt), nextSalt, id)
		}
		return management.Account{ID: id, Email: storedEmail.String}, nil
	}
	return management.Account{}, fmt.Errorf("%w: password verification failed", management.ErrNotFound)
}

func (s *SQLite) RegisterAccount(ctx context.Context, email, password string) error {
	email = strings.TrimSpace(email)
	if email == "" || len(password) < 8 {
		return fmt.Errorf("email and a password of at least 8 characters are required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM account`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return management.ErrConflict
	}
	if err := insertSQLiteAccountTx(ctx, tx, email, password); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLite) CountAccounts(ctx context.Context) (int, error) {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM account`).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (s *SQLite) CreateInitialAccount(ctx context.Context, email, password string) error {
	return s.RegisterAccount(ctx, email, password)
}

func insertSQLiteAccountTx(ctx context.Context, tx *sql.Tx, email, password string) error {
	salt, err := randomSalt()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO account (email, password, password_hash, password_salt) VALUES (?, NULL, ?, ?)`, email, passwordHash(password, salt), salt)
	return err
}

func (s *SQLite) ListAccounts(ctx context.Context) ([]management.Account, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, COALESCE(email, '') FROM account ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]management.Account, 0)
	for rows.Next() {
		var item management.Account
		if err := rows.Scan(&item.ID, &item.Email); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *SQLite) GetAccountByID(ctx context.Context, id int64) (management.Account, error) {
	var item management.Account
	err := s.db.QueryRowContext(ctx, `SELECT id, COALESCE(email, '') FROM account WHERE id = ?`, id).Scan(&item.ID, &item.Email)
	if errors.Is(err, sql.ErrNoRows) {
		return management.Account{}, management.ErrNotFound
	}
	return item, err
}

func (s *SQLite) ResetAccountPassword(ctx context.Context, id int64, password string) error {
	if len(password) < 8 {
		return fmt.Errorf("password must be at least 8 characters")
	}
	salt, err := randomSalt()
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE account SET password = NULL, password_hash = ?, password_salt = ? WHERE id = ?`, passwordHash(password, salt), salt, id)
	if err != nil {
		return err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return management.ErrNotFound
	}
	return nil
}

func (s *SQLite) StartPasswordRecovery(ctx context.Context, email string) (management.PasswordRecoveryStartResponse, error) {
	email = strings.TrimSpace(email)
	var accountID int64
	var storedEmail string
	var hash sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT id, COALESCE(email, ''), password_hash FROM account WHERE lower(email) = lower(?) ORDER BY id ASC LIMIT 1`, email).Scan(&accountID, &storedEmail, &hash)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && hash.Valid && strings.HasPrefix(hash.String, oidc.ManagedPasswordHashSentinel)) {
		return management.PasswordRecoveryStartResponse{}, management.ErrNotFound
	}
	if err != nil {
		return management.PasswordRecoveryStartResponse{}, err
	}
	recoveryID := uuid.NewString()
	now := time.Now().UTC().Unix()
	_, err = s.db.ExecContext(ctx, `
INSERT INTO account_password_recovery (recovery_id, account_id, account_email, email_verified, failed_attempts, status, create_ts, update_ts)
VALUES (?, ?, ?, 0, 0, 1, ?, ?)`, recoveryID, accountID, storedEmail, now, now)
	if err != nil {
		return management.PasswordRecoveryStartResponse{}, err
	}
	return management.PasswordRecoveryStartResponse{RecoveryID: recoveryID, MaskedEmail: maskEmail(storedEmail)}, nil
}

func (s *SQLite) VerifyPasswordRecovery(ctx context.Context, recoveryID, email string) error {
	var accountEmail string
	var status int
	err := s.db.QueryRowContext(ctx, `SELECT account_email, status FROM account_password_recovery WHERE recovery_id = ?`, strings.TrimSpace(recoveryID)).Scan(&accountEmail, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return management.ErrNotFound
	}
	if err != nil {
		return err
	}
	if status != 1 || !strings.EqualFold(strings.TrimSpace(email), strings.TrimSpace(accountEmail)) {
		return management.ErrNotFound
	}
	code, err := randomCode()
	if err != nil {
		return err
	}
	salt, err := randomSalt()
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if _, err := s.db.ExecContext(ctx, `
UPDATE account_password_recovery
SET email_verified = 1, code_hash = ?, code_salt = ?, code_expire_ts = ?, status = 2, update_ts = ?
WHERE recovery_id = ?`, passwordHash(code, salt), salt, now.Add(15*time.Minute).Unix(), now.Unix(), strings.TrimSpace(recoveryID)); err != nil {
		return err
	}
	return s.sendSMTP(ctx, accountEmail, "Yaginx password recovery code", fmt.Sprintf("Your Yaginx recovery code is: %s\r\n", code))
}

func (s *SQLite) ResetPasswordRecovery(ctx context.Context, recoveryID, code, nextPassword, confirm string) error {
	if nextPassword == "" || nextPassword != confirm || len(nextPassword) < 8 {
		return fmt.Errorf("invalid new password")
	}
	var accountID int64
	var codeHash, codeSalt sql.NullString
	var expireTS sql.NullInt64
	var status, failed int
	err := s.db.QueryRowContext(ctx, `
SELECT account_id, code_hash, code_salt, code_expire_ts, status, failed_attempts
FROM account_password_recovery WHERE recovery_id = ?`, strings.TrimSpace(recoveryID)).
		Scan(&accountID, &codeHash, &codeSalt, &expireTS, &status, &failed)
	if errors.Is(err, sql.ErrNoRows) {
		return management.ErrNotFound
	}
	if err != nil {
		return err
	}
	now := time.Now().UTC().Unix()
	if status != 2 || !codeHash.Valid || !codeSalt.Valid || !expireTS.Valid || expireTS.Int64 < now || failed >= 5 {
		return management.ErrNotFound
	}
	if subtle.ConstantTimeCompare([]byte(passwordHash(strings.TrimSpace(code), codeSalt.String)), []byte(codeHash.String)) != 1 {
		_, _ = s.db.ExecContext(ctx, `UPDATE account_password_recovery SET failed_attempts = failed_attempts + 1, update_ts = ? WHERE recovery_id = ?`, now, strings.TrimSpace(recoveryID))
		return management.ErrNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	salt, err := randomSalt()
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE account SET password = NULL, password_hash = ?, password_salt = ? WHERE id = ?`, passwordHash(nextPassword, salt), salt, accountID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE account_password_recovery SET status = 3, update_ts = ? WHERE recovery_id = ?`, now, strings.TrimSpace(recoveryID)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLite) GetProfile(ctx context.Context, email string) (management.Profile, error) {
	var storedEmail string
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(email, '') FROM account WHERE lower(email) = lower(?) LIMIT 1`, strings.TrimSpace(email)).Scan(&storedEmail)
	if errors.Is(err, sql.ErrNoRows) {
		return management.Profile{}, management.ErrNotFound
	}
	return management.Profile{Email: storedEmail}, err
}

func (s *SQLite) UpdateProfile(ctx context.Context, email string, input management.ProfileUpdateRequest) error {
	if input.NewPassword != "" && input.NewPassword != input.ConfirmPassword {
		return fmt.Errorf("new password confirmation does not match")
	}
	var id int64
	var storedEmail, hash, salt sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT id, email, password_hash, password_salt FROM account WHERE lower(email) = lower(?) LIMIT 1`, strings.TrimSpace(email)).
		Scan(&id, &storedEmail, &hash, &salt)
	if errors.Is(err, sql.ErrNoRows) {
		return management.ErrNotFound
	}
	if err != nil {
		return err
	}
	nextEmail := strings.TrimSpace(input.Email)
	if nextEmail == "" {
		nextEmail = storedEmail.String
	}
	if input.NewPassword != "" {
		if !hash.Valid || !salt.Valid || subtle.ConstantTimeCompare([]byte(passwordHash(input.OldPassword, salt.String)), []byte(hash.String)) != 1 {
			return fmt.Errorf("%w: old password is incorrect", management.ErrNotFound)
		}
		if len(input.NewPassword) < 8 {
			return fmt.Errorf("password must be at least 8 characters")
		}
		nextSalt, err := randomSalt()
		if err != nil {
			return err
		}
		_, err = s.db.ExecContext(ctx, `UPDATE account SET email = ?, password = NULL, password_hash = ?, password_salt = ? WHERE id = ?`, nextEmail, passwordHash(input.NewPassword, nextSalt), nextSalt, id)
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE account SET email = ? WHERE id = ?`, nextEmail, id)
	return err
}

func (s *SQLite) CreateAccountSession(ctx context.Context, accountID int64, tokenHash []byte, remembered bool, userAgent, clientIP string, idleTTL, absoluteTTL time.Duration) (int64, error) {
	now := time.Now().UTC()
	res, err := s.db.ExecContext(ctx, `
INSERT INTO account_session (
    account_id, refresh_token_hash, remembered, user_agent, client_ip,
    issued_at, last_used_at, idle_expires_at, absolute_expires_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		accountID, tokenHash, boolToInt(remembered), nullableText(userAgent), nullableText(clientIP),
		formatSQLiteTime(now), formatSQLiteTime(now), formatSQLiteTime(now.Add(idleTTL)), formatSQLiteTime(now.Add(absoluteTTL)))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *SQLite) RotateAccountSession(ctx context.Context, sessionID int64, oldHash, newHash []byte, idleTTL, rememberedIdleTTL time.Duration) (int64, string, bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, "", false, err
	}
	defer tx.Rollback()
	var accountID int64
	var email string
	var storedHash []byte
	var rememberedInt int
	var idleRaw, absRaw string
	var revokedRaw sql.NullString
	err = tx.QueryRowContext(ctx, `
SELECT s.account_id, COALESCE(a.email, ''), s.refresh_token_hash, s.remembered, s.idle_expires_at, s.absolute_expires_at, s.revoked_at
FROM account_session s
JOIN account a ON a.id = s.account_id
WHERE s.id = ?`, sessionID).Scan(&accountID, &email, &storedHash, &rememberedInt, &idleRaw, &absRaw, &revokedRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", false, management.ErrNotFound
	}
	if err != nil {
		return 0, "", false, err
	}
	now := time.Now().UTC()
	if revokedRaw.Valid || !parseSQLiteTime(idleRaw).After(now) || !parseSQLiteTime(absRaw).After(now) || subtle.ConstantTimeCompare(storedHash, oldHash) != 1 {
		return 0, "", false, management.ErrNotFound
	}
	remembered := intToBool(rememberedInt)
	ttl := idleTTL
	if remembered {
		ttl = rememberedIdleTTL
	}
	nextIdle := now.Add(ttl)
	absTime := parseSQLiteTime(absRaw)
	if nextIdle.After(absTime) {
		nextIdle = absTime
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE account_session SET refresh_token_hash = ?, last_used_at = ?, idle_expires_at = ? WHERE id = ?`,
		newHash, formatSQLiteTime(now), formatSQLiteTime(nextIdle), sessionID); err != nil {
		return 0, "", false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, "", false, err
	}
	return accountID, email, remembered, nil
}

func (s *SQLite) RevokeAccountSessionByToken(ctx context.Context, sessionID int64, tokenHash []byte) error {
	now := formatSQLiteTime(time.Now().UTC())
	_, err := s.db.ExecContext(ctx, `UPDATE account_session SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ? AND refresh_token_hash = ?`, now, sessionID, tokenHash)
	return err
}

func (s *SQLite) RevokeAccountSession(ctx context.Context, accountID, sessionID int64) error {
	now := formatSQLiteTime(time.Now().UTC())
	res, err := s.db.ExecContext(ctx, `UPDATE account_session SET revoked_at = COALESCE(revoked_at, ?) WHERE id = ? AND account_id = ?`, now, sessionID, accountID)
	if err != nil {
		return err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return management.ErrNotFound
	}
	return nil
}

func (s *SQLite) RevokeOtherAccountSessions(ctx context.Context, accountID, keepSessionID int64) error {
	now := formatSQLiteTime(time.Now().UTC())
	_, err := s.db.ExecContext(ctx, `UPDATE account_session SET revoked_at = ? WHERE account_id = ? AND id <> ? AND revoked_at IS NULL`, now, accountID, keepSessionID)
	return err
}

func (s *SQLite) ListAccountSessions(ctx context.Context, accountID int64) ([]management.SessionSummary, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, remembered, COALESCE(user_agent, ''), COALESCE(client_ip, ''), issued_at, last_used_at, idle_expires_at, absolute_expires_at
FROM account_session
WHERE account_id = ? AND revoked_at IS NULL
ORDER BY last_used_at DESC, id DESC`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now().UTC()
	out := make([]management.SessionSummary, 0)
	for rows.Next() {
		var id int64
		var rememberedInt int
		var ua, ip, issued, lastUsed, idle, abs string
		if err := rows.Scan(&id, &rememberedInt, &ua, &ip, &issued, &lastUsed, &idle, &abs); err != nil {
			return nil, err
		}
		idleT, absT := parseSQLiteTime(idle), parseSQLiteTime(abs)
		if !idleT.After(now) || !absT.After(now) {
			continue
		}
		out = append(out, management.SessionSummary{
			ID:                management.ID(id),
			Remembered:        intToBool(rememberedInt),
			UserAgent:         ua,
			ClientIP:          ip,
			IssuedAt:          parseSQLiteTime(issued),
			LastUsedAt:        parseSQLiteTime(lastUsed),
			IdleExpiresAt:     idleT,
			AbsoluteExpiresAt: absT,
		})
	}
	return out, rows.Err()
}

func (s *SQLite) PruneExpiredAccountSessions(ctx context.Context, now time.Time) error {
	nowText := formatSQLiteTime(now)
	revokedCutoff := formatSQLiteTime(now.Add(-24 * time.Hour))
	_, err := s.db.ExecContext(ctx, `
DELETE FROM account_session
WHERE idle_expires_at <= ? OR absolute_expires_at <= ? OR (revoked_at IS NOT NULL AND revoked_at <= ?)`,
		nowText, nowText, revokedCutoff)
	return err
}
