package repository

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"yaginx-gateway/internal/certificates"
	"yaginx-gateway/internal/management"
	"yaginx-gateway/internal/platform/hostnorm"
)

func (s *SQLite) UpsertDomain(ctx context.Context, value management.DomainUpsertRequest) (management.Domain, error) {
	name, ok := hostnorm.Domain(stringPointerValue(value.Name))
	if !ok {
		return management.Domain{}, fmt.Errorf("invalid domain name")
	}
	msg := stringPointerValue(value.FreeCertMessage)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return management.Domain{}, err
	}
	defer tx.Rollback()
	var id int64
	if value.ID != nil {
		id = int64(*value.ID)
	}
	if id > 0 {
		res, err := tx.ExecContext(ctx, `
UPDATE web_domain SET name = ?, is_use_free_cert = ?, is_verified = ?, free_cert_message = ? WHERE id = ?`,
			name, boolToInt(value.AutoRequestCertificate), boolToInt(value.IsVerified), msg, id)
		if err != nil {
			if isSQLiteUniqueError(err) {
				return management.Domain{}, management.ErrConflict
			}
			return management.Domain{}, err
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return management.Domain{}, management.ErrNotFound
		}
	} else {
		var existingID int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM web_domain WHERE lower(name) = lower(?) LIMIT 1`, name).Scan(&existingID)
		if err == nil {
			id = existingID
			if _, err := tx.ExecContext(ctx, `UPDATE web_domain SET is_use_free_cert = ?, is_verified = ?, free_cert_message = ? WHERE id = ?`,
				boolToInt(value.AutoRequestCertificate), boolToInt(value.IsVerified), msg, id); err != nil {
				return management.Domain{}, err
			}
		} else if errors.Is(err, sql.ErrNoRows) {
			res, err := tx.ExecContext(ctx, `
INSERT INTO web_domain (name, is_use_free_cert, is_verified, free_cert_message)
VALUES (?, ?, ?, ?)`, name, boolToInt(value.AutoRequestCertificate), boolToInt(value.IsVerified), msg)
			if err != nil {
				return management.Domain{}, err
			}
			id, _ = res.LastInsertId()
		} else {
			return management.Domain{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return management.Domain{}, err
	}
	s.notifyMutate()
	mid := management.ID(id)
	req := value
	req.ID = &mid
	req.Name = &name
	return management.Domain{
		ID:                  mid,
		DomainUpsertRequest: req,
	}, nil
}

func (s *SQLite) ListDomains(ctx context.Context) ([]management.DomainListItem, error) {
	certs, err := s.loadCertMetaByDomain(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, COALESCE(name, ''), is_use_free_cert, is_verified, COALESCE(free_cert_message, '') FROM web_domain ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]management.DomainListItem, 0)
	for rows.Next() {
		var id int64
		var name, msg string
		var freeInt, verifiedInt int
		if err := rows.Scan(&id, &name, &freeInt, &verifiedInt, &msg); err != nil {
			return nil, err
		}
		meta := matchCertMeta(name, certs)
		var fp *string
		var nb, na *time.Time
		if meta != nil {
			fp = &meta.fingerprint
			nb = &meta.notBefore
			na = &meta.notAfter
		}
		out = append(out, domainListItem(id, name, intToBool(freeInt), intToBool(verifiedInt), msg, fp, nb, na))
	}
	return out, rows.Err()
}

func (s *SQLite) SearchDomains(ctx context.Context, input management.WebDomainSearchRequest) (management.Page[management.DomainListItem], error) {
	all, err := s.ListDomains(ctx)
	if err != nil {
		return management.Page[management.DomainListItem]{}, err
	}
	page, err := management.NormalizePageRequest(input.PageRequest)
	if err != nil {
		return management.Page[management.DomainListItem]{}, err
	}
	paging, offset, err := management.PageWindow(page, int64(len(all)))
	if err != nil {
		return management.Page[management.DomainListItem]{}, err
	}
	start := int(offset)
	if start > len(all) {
		start = len(all)
	}
	end := start + paging.PageSize
	if end > len(all) {
		end = len(all)
	}
	return management.Page[management.DomainListItem]{
		Records: all[start:end],
		Paging:  paging,
	}, nil
}

func (s *SQLite) GetDomain(ctx context.Context, key string) (management.DomainListItem, error) {
	certs, err := s.loadCertMetaByDomain(ctx)
	if err != nil {
		return management.DomainListItem{}, err
	}
	var query string
	var arg any
	if id, err := parseID(key); err == nil {
		query = `SELECT id, COALESCE(name, ''), is_use_free_cert, is_verified, COALESCE(free_cert_message, '') FROM web_domain WHERE id = ?`
		arg = id
	} else {
		query = `SELECT id, COALESCE(name, ''), is_use_free_cert, is_verified, COALESCE(free_cert_message, '') FROM web_domain WHERE lower(name) = lower(?) LIMIT 1`
		arg = strings.TrimSpace(key)
	}
	var id int64
	var name, msg string
	var freeInt, verifiedInt int
	err = s.db.QueryRowContext(ctx, query, arg).Scan(&id, &name, &freeInt, &verifiedInt, &msg)
	if errors.Is(err, sql.ErrNoRows) {
		return management.DomainListItem{}, management.ErrNotFound
	}
	if err != nil {
		return management.DomainListItem{}, err
	}
	meta := matchCertMeta(name, certs)
	var fp *string
	var nb, na *time.Time
	if meta != nil {
		fp = &meta.fingerprint
		nb = &meta.notBefore
		na = &meta.notAfter
	}
	return domainListItem(id, name, intToBool(freeInt), intToBool(verifiedInt), msg, fp, nb, na), nil
}

func (s *SQLite) DeleteDomain(ctx context.Context, key string) error {
	if id, err := parseID(key); err == nil {
		res, err := s.db.ExecContext(ctx, `DELETE FROM web_domain WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return management.ErrNotFound
		}
		s.notifyMutate()
		return nil
	}
	host := normalizeResourceHost(key)
	if host == "" {
		return management.ErrNotFound
	}
	websites, err := s.ListWebsites(ctx)
	if err != nil {
		return err
	}
	for _, website := range websites {
		for _, bound := range normalizedWebsiteHosts(website) {
			if bound == host {
				return fmt.Errorf("%w: host %s is bound to website %s", management.ErrConflict, host, stringPointerValue(website.Name))
			}
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := formatSQLiteTime(time.Now().UTC())
	if _, err := tx.ExecContext(ctx, `
UPDATE gateway_certificate_order
SET status = 'canceled', error_class = 'operator_canceled', error_message = ?,
    next_attempt_at = NULL, finished_at = ?, updated_at = ?
WHERE domain_name = ? AND status IN ('pending','locked','authorizing','finalizing','retry_wait')`,
		"host deleted", now, now, host); err != nil {
		return err
	}
	for _, stmt := range []string{
		`DELETE FROM web_domain WHERE lower(rtrim(name, '.')) = ?`,
		`DELETE FROM gateway_acme_auto_state WHERE domain_name = ?`,
		`DELETE FROM gateway_acme_attempt WHERE domain_name = ?`,
	} {
		if _, err := tx.ExecContext(ctx, stmt, host); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.notifyMutate()
	return nil
}

func (s *SQLite) StoreACMECertificate(ctx context.Context, chainPEM, keyPEM []byte) (string, error) {
	entry, err := certificates.ParsePEM(chainPEM, keyPEM, nil)
	if err != nil {
		return "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err := upsertSQLiteCertificateTx(ctx, tx, entry, chainPEM, keyPEM, "acme"); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	s.notifyMutate()
	return certificateFingerprint(entry), nil
}

func (s *SQLite) LoadCertificates(ctx context.Context) ([]certificates.Entry, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT certificate_pem, private_key_pem
FROM gateway_certificate
WHERE is_active = 1
ORDER BY not_after DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]certificates.Entry, 0)
	for rows.Next() {
		var chainPEM, keyPEM []byte
		if err := rows.Scan(&chainPEM, &keyPEM); err != nil {
			return nil, err
		}
		entry, err := certificates.ParsePEM(chainPEM, keyPEM, nil)
		if err != nil {
			continue
		}
		out = append(out, entry)
	}
	return out, rows.Err()
}

func certificateFingerprint(entry certificates.Entry) string {
	return fmt.Sprintf("%x", sha256.Sum256(entry.Certificate.Certificate[0]))
}

func upsertSQLiteCertificateTx(ctx context.Context, tx *sql.Tx, entry certificates.Entry, chainPEM, keyPEM []byte, source string) (int64, error) {
	fingerprint := certificateFingerprint(entry)
	dnsRaw, err := json.Marshal(entry.Names)
	if err != nil {
		return 0, err
	}
	now := formatSQLiteTime(time.Now().UTC())
	var existingID int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM gateway_certificate WHERE fingerprint = ?`, fingerprint).Scan(&existingID)
	if err == nil {
		if _, err := tx.ExecContext(ctx, `
UPDATE gateway_certificate
SET dns_names = ?, issuer = ?, serial_number = ?, not_before = ?, not_after = ?, source = ?, status = 'active',
    updated_at = ?, is_active = 1, certificate_pem = ?, private_key_pem = ?
WHERE id = ?`,
			string(dnsRaw), entry.Issuer, entry.SerialNumber, formatSQLiteTime(entry.NotBefore), formatSQLiteTime(entry.NotAfter),
			source, now, chainPEM, keyPEM, existingID); err != nil {
			return 0, err
		}
		return existingID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `
INSERT INTO gateway_certificate (
    fingerprint, dns_names, issuer, serial_number, not_before, not_after, source, status,
    created_at, updated_at, fingerprint_sha256, is_active, certificate_pem, private_key_pem
) VALUES (?, ?, ?, ?, ?, ?, ?, 'active', ?, ?, ?, 1, ?, ?)`,
		fingerprint, string(dnsRaw), entry.Issuer, entry.SerialNumber,
		formatSQLiteTime(entry.NotBefore), formatSQLiteTime(entry.NotAfter), source,
		now, now, fingerprint, chainPEM, keyPEM)
	if err != nil {
		return 0, err
	}
	newID, _ := res.LastInsertId()

	// Mark older active certificates covering the exact same primary DNS names as replaced.
	if len(entry.Names) > 0 {
		rows, err := tx.QueryContext(ctx, `SELECT id, dns_names FROM gateway_certificate WHERE is_active = 1 AND id <> ?`, newID)
		if err != nil {
			return 0, err
		}
		var toReplace []int64
		for rows.Next() {
			var oldID int64
			var oldNamesRaw string
			if err := rows.Scan(&oldID, &oldNamesRaw); err != nil {
				rows.Close()
				return 0, err
			}
			var oldNames []string
			if json.Unmarshal([]byte(oldNamesRaw), &oldNames) == nil && stringSliceSubset(oldNames, entry.Names) {
				toReplace = append(toReplace, oldID)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return 0, err
		}
		rows.Close()
		for _, oldID := range toReplace {
			if _, err := tx.ExecContext(ctx, `UPDATE gateway_certificate SET is_active = 0, status = 'replaced', replaced_by_id = ?, updated_at = ? WHERE id = ?`, newID, now, oldID); err != nil {
				return 0, err
			}
		}
	}
	return newID, nil
}

func stringSliceSubset(sub, sup []string) bool {
	if len(sub) == 0 {
		return false
	}
	set := make(map[string]bool, len(sup))
	for _, s := range sup {
		set[strings.ToLower(strings.TrimSpace(s))] = true
	}
	for _, s := range sub {
		if !set[strings.ToLower(strings.TrimSpace(s))] {
			return false
		}
	}
	return true
}

type sqliteCertMeta struct {
	id          int64
	fingerprint string
	issuer      string
	serial      string
	source      string
	dnsNames    []string
	notBefore   time.Time
	notAfter    time.Time
	isActive    bool
}

func (s *SQLite) loadCertMetaByDomain(ctx context.Context) (map[string]*sqliteCertMeta, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, fingerprint, dns_names, COALESCE(issuer, ''), COALESCE(serial_number, ''), not_before, not_after, source, is_active
FROM gateway_certificate
WHERE is_active = 1
ORDER BY not_after DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]*sqliteCertMeta)
	for rows.Next() {
		var m sqliteCertMeta
		var namesRaw, nbRaw, naRaw string
		var activeInt int
		if err := rows.Scan(&m.id, &m.fingerprint, &namesRaw, &m.issuer, &m.serial, &nbRaw, &naRaw, &m.source, &activeInt); err != nil {
			return nil, err
		}
		m.notBefore = parseSQLiteTime(nbRaw)
		m.notAfter = parseSQLiteTime(naRaw)
		m.isActive = intToBool(activeInt)
		_ = json.Unmarshal([]byte(namesRaw), &m.dnsNames)
		for _, n := range m.dnsNames {
			key := strings.ToLower(strings.TrimSpace(n))
			if _, exists := out[key]; !exists {
				cp := m
				out[key] = &cp
			}
		}
	}
	return out, rows.Err()
}

func matchCertMeta(hostname string, byDomain map[string]*sqliteCertMeta) *sqliteCertMeta {
	norm, ok := hostnorm.Domain(hostname)
	if !ok {
		norm = strings.ToLower(strings.TrimSpace(hostname))
	}
	if m, exists := byDomain[norm]; exists {
		return m
	}
	if idx := strings.IndexByte(norm, '.'); idx > 0 {
		if m, exists := byDomain["*"+norm[idx:]]; exists {
			return m
		}
	}
	return nil
}

func formatInt64(v int64) string { return strconv.FormatInt(v, 10) }
