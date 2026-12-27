package repository

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"strings"
	"time"

	"yaginx-gateway/internal/management"
)

func (s *SQLite) ValidateAPIToken(ctx context.Context, token string) bool {
	token = strings.TrimSpace(token)
	if token == "" {
		return false
	}
	sum := sha256.Sum256([]byte(token))
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM gateway_api_credential WHERE token_hash = ? AND status = 'active' LIMIT 1`, sum[:]).Scan(&id)
	return err == nil && id > 0
}

func (s *SQLite) ListAPICredentials(ctx context.Context) ([]management.APICredential, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, name, purpose, token_prefix, status, created_at, updated_at, revoked_at
FROM gateway_api_credential
ORDER BY CASE WHEN status = 'active' THEN 0 ELSE 1 END, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]management.APICredential, 0)
	for rows.Next() {
		item, err := scanSQLiteAPICredential(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *SQLite) CreateAPICredential(ctx context.Context, input management.APICredentialCreateRequest) (management.APICredentialSecret, error) {
	name := strings.TrimSpace(input.Name)
	purpose := strings.TrimSpace(input.Purpose)
	token, hash, prefix, err := newAPIToken()
	if err != nil {
		return management.APICredentialSecret{}, err
	}
	now := formatSQLiteTime(time.Now().UTC())
	res, err := s.db.ExecContext(ctx, `
INSERT INTO gateway_api_credential (name, purpose, token_prefix, token_hash, status, created_at, updated_at)
VALUES (?, ?, ?, ?, 'active', ?, ?)`, name, purpose, prefix, hash, now, now)
	if err != nil {
		if isSQLiteUniqueError(err) {
			return management.APICredentialSecret{}, management.ErrConflict
		}
		return management.APICredentialSecret{}, err
	}
	id, _ := res.LastInsertId()
	cred, err := s.getAPICredentialByID(ctx, id)
	if err != nil {
		return management.APICredentialSecret{}, err
	}
	return management.APICredentialSecret{APICredential: cred, Token: token}, nil
}

func (s *SQLite) ResetAPICredential(ctx context.Context, key string) (management.APICredentialSecret, error) {
	id, err := parseID(key)
	if err != nil {
		return management.APICredentialSecret{}, management.ErrNotFound
	}
	token, hash, prefix, err := newAPIToken()
	if err != nil {
		return management.APICredentialSecret{}, err
	}
	now := formatSQLiteTime(time.Now().UTC())
	res, err := s.db.ExecContext(ctx, `
UPDATE gateway_api_credential SET token_prefix = ?, token_hash = ?, updated_at = ?
WHERE id = ? AND status = 'active'`, prefix, hash, now, id)
	if err != nil {
		return management.APICredentialSecret{}, err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return management.APICredentialSecret{}, s.sqliteCredentialMutationError(ctx, id)
	}
	cred, err := s.getAPICredentialByID(ctx, id)
	if err != nil {
		return management.APICredentialSecret{}, err
	}
	return management.APICredentialSecret{APICredential: cred, Token: token}, nil
}

func (s *SQLite) RevokeAPICredential(ctx context.Context, key string) (management.APICredential, error) {
	id, err := parseID(key)
	if err != nil {
		return management.APICredential{}, management.ErrNotFound
	}
	now := formatSQLiteTime(time.Now().UTC())
	res, err := s.db.ExecContext(ctx, `
UPDATE gateway_api_credential SET status = 'revoked', revoked_at = ?, updated_at = ?
WHERE id = ? AND status = 'active'`, now, now, id)
	if err != nil {
		return management.APICredential{}, err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return management.APICredential{}, s.sqliteCredentialMutationError(ctx, id)
	}
	return s.getAPICredentialByID(ctx, id)
}

func (s *SQLite) getAPICredentialByID(ctx context.Context, id int64) (management.APICredential, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT id, name, purpose, token_prefix, status, created_at, updated_at, revoked_at
FROM gateway_api_credential WHERE id = ?`, id)
	item, err := scanSQLiteAPICredential(row)
	if errors.Is(err, sql.ErrNoRows) {
		return management.APICredential{}, management.ErrNotFound
	}
	return item, err
}

func (s *SQLite) sqliteCredentialMutationError(ctx context.Context, id int64) error {
	var status string
	err := s.db.QueryRowContext(ctx, `SELECT status FROM gateway_api_credential WHERE id = ?`, id).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return management.ErrNotFound
	}
	if err != nil {
		return err
	}
	return management.ErrConflict
}

func scanSQLiteAPICredential(row interface{ Scan(dest ...any) error }) (management.APICredential, error) {
	var id int64
	var name, purpose, prefix, status, createdRaw, updatedRaw string
	var revokedRaw sql.NullString
	if err := row.Scan(&id, &name, &purpose, &prefix, &status, &createdRaw, &updatedRaw, &revokedRaw); err != nil {
		return management.APICredential{}, err
	}
	return management.APICredential{
		ID:          management.ID(id),
		Name:        name,
		Purpose:     purpose,
		TokenPrefix: prefix,
		Status:      status,
		CreatedAt:   parseSQLiteTime(createdRaw).Unix(),
		UpdatedAt:   parseSQLiteTime(updatedRaw).Unix(),
		RevokedAt:   optionalEpochSeconds(parseNullableSQLiteTime(revokedRaw)),
	}, nil
}
