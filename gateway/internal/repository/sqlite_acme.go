package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"yaginx-gateway/internal/certificates"
	"yaginx-gateway/internal/management"
	"yaginx-gateway/internal/platform/hostnorm"
)

func (s *SQLite) GetACMEDomainByName(ctx context.Context, name string) (ACMEDomain, bool, bool, error) {
	norm := strings.ToLower(strings.TrimRight(strings.TrimSpace(name), "."))
	var d ACMEDomain
	var freeInt int
	err := s.db.QueryRowContext(ctx, `SELECT id, COALESCE(name, ''), is_use_free_cert FROM web_domain WHERE lower(rtrim(trim(name), '.')) = ? LIMIT 1`, norm).
		Scan(&d.ID, &d.Name, &freeInt)
	if errors.Is(err, sql.ErrNoRows) {
		return ACMEDomain{}, false, false, nil
	}
	if err != nil {
		return ACMEDomain{}, false, false, err
	}
	return d, intToBool(freeInt), true, nil
}

func (s *SQLite) ListDomainsDueForRenewal(ctx context.Context) ([]ACMEDomain, error) {
	certs, err := s.loadCertMetaByDomain(ctx)
	if err != nil {
		return nil, err
	}
	nowText := formatSQLiteTime(time.Now().UTC())
	// Load domains that have due retry_wait orders.
	retryDue := make(map[string]bool)
	rRows, err := s.db.QueryContext(ctx, `
SELECT DISTINCT domain_name FROM gateway_certificate_order
WHERE status = 'retry_wait' AND (next_attempt_at IS NULL OR next_attempt_at <= ?)`, nowText)
	if err != nil {
		return nil, err
	}
	for rRows.Next() {
		var dn string
		if err := rRows.Scan(&dn); err == nil {
			retryDue[strings.ToLower(strings.TrimSpace(dn))] = true
		}
	}
	rRows.Close()

	// Load auto-stopped domains.
	stopped := make(map[string]bool)
	sRows, err := s.db.QueryContext(ctx, `SELECT domain_name FROM gateway_acme_auto_state WHERE stopped_at IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	for sRows.Next() {
		var dn string
		if err := sRows.Scan(&dn); err == nil {
			stopped[strings.ToLower(strings.TrimSpace(dn))] = true
		}
	}
	sRows.Close()

	rows, err := s.db.QueryContext(ctx, `SELECT id, COALESCE(name, '') FROM web_domain WHERE is_use_free_cert = 1 ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ACMEDomain, 0)
	for rows.Next() {
		var d ACMEDomain
		if err := rows.Scan(&d.ID, &d.Name); err != nil {
			return nil, err
		}
		norm, ok := hostnorm.Domain(d.Name)
		if !ok {
			norm = strings.ToLower(strings.TrimSpace(d.Name))
		}
		if stopped[norm] {
			continue
		}
		if matchCertMeta(norm, certs) != nil || retryDue[norm] {
			out = append(out, d)
		}
	}
	return out, rows.Err()
}

func (s *SQLite) CertificateDue(ctx context.Context, domain string, renewBefore time.Time) (bool, error) {
	certs, err := s.loadCertMetaByDomain(ctx)
	if err != nil {
		return true, err
	}
	meta := matchCertMeta(domain, certs)
	if meta == nil {
		return true, nil
	}
	return !meta.notAfter.After(renewBefore.UTC()), nil
}

func (s *SQLite) ForceRetryNow(ctx context.Context, domain string) error {
	now := formatSQLiteTime(time.Now().UTC())
	_, err := s.db.ExecContext(ctx, `
UPDATE gateway_certificate_order
SET next_attempt_at = ?, updated_at = ?
WHERE domain_name = ? AND status = 'retry_wait'`, now, now, strings.ToLower(strings.TrimSpace(domain)))
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
UPDATE gateway_acme_auto_state
SET fail_days = 0, last_fail_day = NULL, stopped_at = NULL, stop_reason = '', updated_at = ?
WHERE domain_name = ?`, now, strings.ToLower(strings.TrimSpace(domain)))
	return err
}

func (s *SQLite) FailInvalidACMEDomain(ctx context.Context, domainID int64, domainName, _ string, message string) error {
	now := formatSQLiteTime(time.Now().UTC())
	if domainID > 0 {
		_, _ = s.db.ExecContext(ctx, `UPDATE web_domain SET is_verified = 0, free_cert_message = ? WHERE id = ?`, sanitizeACMEError(message), domainID)
	}
	norm := strings.ToLower(strings.TrimRight(strings.TrimSpace(domainName), "."))
	if norm == "" {
		return nil
	}
	domainsRaw, _ := json.Marshal([]string{norm})
	_, err := s.db.ExecContext(ctx, `
INSERT INTO gateway_certificate_order (
    domains, status, node_id, attempt, error_message, started_at, finished_at,
    domain_name, order_url, error_class, created_at, updated_at
) VALUES (?, 'failed', NULL, 1, ?, ?, ?, ?, '', 'permanent', ?, ?)`,
		string(domainsRaw), sanitizeACMEError(message), now, now, norm, now, now)
	return err
}

func (s *SQLite) RecordACMELockConflict(ctx context.Context, domain, _ string, nextAttempt time.Time) error {
	now := formatSQLiteTime(time.Now().UTC())
	_, err := s.db.ExecContext(ctx, `
UPDATE gateway_certificate_order
SET status = 'retry_wait', error_class = 'lock_conflict', next_attempt_at = ?, updated_at = ?
WHERE domain_name = ? AND status IN ('locked', 'authorizing', 'finalizing')`,
		formatSQLiteTime(nextAttempt), now, strings.ToLower(strings.TrimSpace(domain)))
	return err
}

func (s *SQLite) BeginACMEAttempt(ctx context.Context, domain, trigger string) (int64, bool, string, error) {
	domain = strings.ToLower(strings.TrimSpace(domain))
	now := time.Now().UTC()
	if trigger == ACMETriggerAuto {
		var stoppedAt sql.NullString
		var stopReason string
		err := s.db.QueryRowContext(ctx, `SELECT stopped_at, stop_reason FROM gateway_acme_auto_state WHERE domain_name = ?`, domain).Scan(&stoppedAt, &stopReason)
		if err == nil && stoppedAt.Valid {
			return 0, false, stopReason, nil
		}
		dayStart := formatSQLiteTime(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC))
		var attemptsToday int
		if err := s.db.QueryRowContext(ctx, `
SELECT COUNT(*) FROM gateway_acme_attempt
WHERE domain_name = ? AND trigger = 'auto' AND started_at >= ? AND outcome <> 'skipped'`, domain, dayStart).Scan(&attemptsToday); err != nil {
			return 0, false, "", err
		}
		if attemptsToday >= ACMEAutoMaxAttemptsPerDay {
			return 0, false, fmt.Sprintf("daily automatic renewal attempt limit (%d) reached", ACMEAutoMaxAttemptsPerDay), nil
		}
	}
	res, err := s.db.ExecContext(ctx, `
INSERT INTO gateway_acme_attempt (domain_name, trigger, outcome, started_at)
VALUES (?, ?, 'started', ?)`, domain, trigger, formatSQLiteTime(now))
	if err != nil {
		return 0, false, "", err
	}
	id, _ := res.LastInsertId()
	return id, true, "", nil
}

func (s *SQLite) FinishACMEAttempt(ctx context.Context, attemptID int64, domain, trigger, outcome string, orderID int64, message string) (bool, error) {
	now := time.Now().UTC()
	nowText := formatSQLiteTime(now)
	var orderArg any
	if orderID > 0 {
		orderArg = orderID
	}
	if _, err := s.db.ExecContext(ctx, `
UPDATE gateway_acme_attempt
SET outcome = ?, order_id = ?, message = ?, finished_at = ?
WHERE id = ?`, outcome, orderArg, sanitizeACMEError(message), nowText, attemptID); err != nil {
		return false, err
	}
	domain = strings.ToLower(strings.TrimSpace(domain))
	if outcome == ACMEAttemptSuccess {
		_, err := s.db.ExecContext(ctx, `
INSERT INTO gateway_acme_auto_state (domain_name, fail_days, last_fail_day, stopped_at, stop_reason, updated_at)
VALUES (?, 0, NULL, NULL, '', ?)
ON CONFLICT (domain_name) DO UPDATE SET fail_days = 0, last_fail_day = NULL, stopped_at = NULL, stop_reason = '', updated_at = excluded.updated_at`, domain, nowText)
		return false, err
	}
	if trigger != ACMETriggerAuto || outcome != ACMEAttemptFailure {
		return false, nil
	}
	today := now.Format("2006-01-02")
	var failDays int
	var lastFailDay sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT fail_days, last_fail_day FROM gateway_acme_auto_state WHERE domain_name = ?`, domain).Scan(&failDays, &lastFailDay)
	if errors.Is(err, sql.ErrNoRows) {
		failDays = 1
	} else if err != nil {
		return false, err
	} else if !lastFailDay.Valid || lastFailDay.String != today {
		failDays++
	}
	stopped := failDays >= ACMEAutoMaxFailureDays
	var stoppedAt any
	stopReason := ""
	if stopped {
		stoppedAt = nowText
		stopReason = fmt.Sprintf("automatic renewal stopped after %d consecutive failed days", ACMEAutoMaxFailureDays)
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO gateway_acme_auto_state (domain_name, fail_days, last_fail_day, stopped_at, stop_reason, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (domain_name) DO UPDATE SET
    fail_days = excluded.fail_days,
    last_fail_day = excluded.last_fail_day,
    stopped_at = excluded.stopped_at,
    stop_reason = excluded.stop_reason,
    updated_at = excluded.updated_at`, domain, failDays, today, stoppedAt, stopReason, nowText)
	return stopped, err
}

func (s *SQLite) PruneACMEAttempts(ctx context.Context) error {
	cutoff := formatSQLiteTime(time.Now().UTC().Add(-30 * 24 * time.Hour))
	_, err := s.db.ExecContext(ctx, `DELETE FROM gateway_acme_attempt WHERE started_at < ?`, cutoff)
	return err
}

func (s *SQLite) StartACMEOrder(ctx context.Context, domain, _ string) (int64, bool, error) {
	domain = strings.ToLower(strings.TrimSpace(domain))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	now := formatSQLiteTime(time.Now().UTC())
	// Reuse existing retry_wait order if due.
	var existingID int64
	var nextAttempt sql.NullString
	err = tx.QueryRowContext(ctx, `
SELECT id, next_attempt_at FROM gateway_certificate_order
WHERE domain_name = ? AND status = 'retry_wait'
ORDER BY id DESC LIMIT 1`, domain).Scan(&existingID, &nextAttempt)
	if err == nil {
		if nextAttempt.Valid && parseSQLiteTime(nextAttempt.String).After(time.Now().UTC()) {
			return 0, false, nil
		}
		if _, err := tx.ExecContext(ctx, `
UPDATE gateway_certificate_order
SET status = 'locked', attempt = attempt + 1, updated_at = ?
WHERE id = ?`, now, existingID); err != nil {
			if isSQLiteUniqueError(err) {
				return 0, false, nil
			}
			return 0, false, err
		}
		if err := tx.Commit(); err != nil {
			return 0, false, err
		}
		return existingID, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	domainsRaw, _ := json.Marshal([]string{domain})
	res, err := tx.ExecContext(ctx, `
INSERT INTO gateway_certificate_order (
    domains, status, node_id, attempt, started_at, domain_name, order_url, error_class, created_at, updated_at
) VALUES (?, 'locked', NULL, 1, ?, ?, '', '', ?, ?)`, string(domainsRaw), now, domain, now, now)
	if err != nil {
		if isSQLiteUniqueError(err) {
			return 0, false, nil
		}
		return 0, false, err
	}
	id, _ := res.LastInsertId()
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return id, true, nil
}

func (s *SQLite) ACMEOrderAttempt(ctx context.Context, orderID int64) (int, error) {
	var attempt int
	err := s.db.QueryRowContext(ctx, `SELECT attempt FROM gateway_certificate_order WHERE id = ?`, orderID).Scan(&attempt)
	return attempt, err
}

func (s *SQLite) MarkACMEAuthorizing(ctx context.Context, orderID int64, orderURL string) error {
	now := formatSQLiteTime(time.Now().UTC())
	_, err := s.db.ExecContext(ctx, `
UPDATE gateway_certificate_order SET status = 'authorizing', order_url = ?, acme_order_url = ?, updated_at = ? WHERE id = ?`,
		orderURL, orderURL, now, orderID)
	return err
}

func (s *SQLite) MarkACMEFinalizing(ctx context.Context, orderID int64, orderURL string) error {
	now := formatSQLiteTime(time.Now().UTC())
	_, err := s.db.ExecContext(ctx, `
UPDATE gateway_certificate_order SET status = 'finalizing', order_url = ?, acme_order_url = ?, updated_at = ? WHERE id = ?`,
		orderURL, orderURL, now, orderID)
	return err
}

func (s *SQLite) CompleteACMEOrder(ctx context.Context, domainID, orderID int64, _ string, chainPEM, keyPEM []byte) error {
	entry, err := certificates.ParsePEM(chainPEM, keyPEM, nil)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	certID, err := upsertSQLiteCertificateTx(ctx, tx, entry, chainPEM, keyPEM, "acme")
	if err != nil {
		return err
	}
	now := formatSQLiteTime(time.Now().UTC())
	if _, err := tx.ExecContext(ctx, `
UPDATE gateway_certificate_order
SET status = 'valid', certificate_id = ?, error_class = '', error_message = NULL, finished_at = ?, updated_at = ?
WHERE id = ?`, certID, now, now, orderID); err != nil {
		return err
	}
	if domainID > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE web_domain SET is_verified = 1, free_cert_message = '' WHERE id = ?`, domainID); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.notifyMutate()
	return nil
}

func (s *SQLite) FailACMEOrder(ctx context.Context, domainID, orderID int64, message string) error {
	now := formatSQLiteTime(time.Now().UTC())
	sanitized := sanitizeACMEError(message)
	if _, err := s.db.ExecContext(ctx, `
UPDATE gateway_certificate_order
SET status = 'failed', error_class = 'permanent', error_message = ?, finished_at = ?, updated_at = ?
WHERE id = ?`, sanitized, now, now, orderID); err != nil {
		return err
	}
	if domainID > 0 {
		_, _ = s.db.ExecContext(ctx, `UPDATE web_domain SET is_verified = 0, free_cert_message = ? WHERE id = ?`, sanitized, domainID)
	}
	return nil
}

func (s *SQLite) RetryACMEOrder(ctx context.Context, orderID int64, errorClass, message string, nextAttempt time.Time) error {
	now := formatSQLiteTime(time.Now().UTC())
	nextText := formatSQLiteTime(nextAttempt)
	_, err := s.db.ExecContext(ctx, `
UPDATE gateway_certificate_order
SET status = 'retry_wait', error_class = ?, error_message = ?, next_attempt_at = ?, next_retry_at = ?, updated_at = ?
WHERE id = ?`, errorClass, sanitizeACMEError(message), nextText, nextText, now, orderID)
	return err
}

func (s *SQLite) LoadACMEAccount(ctx context.Context, directoryURL string) (ACMEAccount, bool, error) {
	var acc ACMEAccount
	err := s.db.QueryRowContext(ctx, `
SELECT id, directory_url, email, account_url, private_key_pem, registration_json
FROM gateway_acme_account WHERE directory_url = ?`, strings.TrimSpace(directoryURL)).
		Scan(&acc.ID, &acc.DirectoryURL, &acc.Email, &acc.AccountURL, &acc.PrivateKeyPEM, &acc.RegistrationJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return ACMEAccount{}, false, nil
	}
	if err != nil {
		return ACMEAccount{}, false, err
	}
	return acc, true, nil
}

func (s *SQLite) SaveACMEAccount(ctx context.Context, directoryURL, email, accountURL string, privateKeyPEM, registrationJSON []byte) (ACMEAccount, error) {
	if strings.TrimSpace(directoryURL) == "" || strings.TrimSpace(email) == "" || len(privateKeyPEM) == 0 {
		return ACMEAccount{}, fmt.Errorf("ACME account directory, email and private key are required")
	}
	// database/sql encodes a nil []byte as SQL NULL, while an unregistered
	// account is represented by an empty registration payload.
	if registrationJSON == nil {
		registrationJSON = []byte{}
	}
	now := formatSQLiteTime(time.Now().UTC())
	_, err := s.db.ExecContext(ctx, `
INSERT INTO gateway_acme_account (directory_url, email, account_url, created_at, updated_at, private_key_pem, registration_json)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (directory_url) DO UPDATE SET
    email = excluded.email,
    account_url = excluded.account_url,
    updated_at = excluded.updated_at,
    private_key_pem = excluded.private_key_pem,
    registration_json = excluded.registration_json`,
		strings.TrimSpace(directoryURL), strings.TrimSpace(email), strings.TrimSpace(accountURL), now, now, privateKeyPEM, registrationJSON)
	if err != nil {
		return ACMEAccount{}, err
	}
	acc, _, err := s.LoadACMEAccount(ctx, directoryURL)
	return acc, err
}

func (s *SQLite) PurgeCompletedACMEOrders(ctx context.Context, retention time.Duration) (int64, error) {
	cutoff := formatSQLiteTime(time.Now().UTC().Add(-retention))
	res, err := s.db.ExecContext(ctx, `
DELETE FROM gateway_certificate_order
WHERE status IN ('valid', 'canceled', 'failed') AND COALESCE(finished_at, updated_at) < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *SQLite) RecordACMEOrderEvent(ctx context.Context, orderID int64, operation, status, result, errorCode, message string) error {
	now := formatSQLiteTime(time.Now().UTC())
	_, err := s.db.ExecContext(ctx, `
INSERT INTO gateway_certificate_order_log (order_id, occurred_at, operation, status, result, error_code, message, node_id, attempt)
SELECT id, ?, ?, ?, ?, ?, ?, NULL, attempt FROM gateway_certificate_order WHERE id = ?`,
		now, operation, status, result, errorCode, sanitizeACMEError(message), orderID)
	return err
}

func (s *SQLite) SearchACMEOrderLogs(ctx context.Context, orderID management.ID, request management.PageRequest) (management.ACMEOrderLogPage, error) {
	page, err := management.NormalizePageRequest(request)
	if err != nil {
		return management.ACMEOrderLogPage{}, err
	}
	var total int64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM gateway_certificate_order_log WHERE order_id = ?`, int64(orderID)).Scan(&total); err != nil {
		return management.ACMEOrderLogPage{}, err
	}
	paging, offset, err := management.PageWindow(page, total)
	if err != nil {
		return management.ACMEOrderLogPage{}, err
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, order_id, occurred_at, operation, status, result, error_code, message, COALESCE(node_id, ''), attempt
FROM gateway_certificate_order_log WHERE order_id = ?
ORDER BY occurred_at DESC, id DESC LIMIT ? OFFSET ?`, int64(orderID), paging.PageSize, offset)
	if err != nil {
		return management.ACMEOrderLogPage{}, err
	}
	defer rows.Close()
	out := management.ACMEOrderLogPage{Paging: paging, Records: make([]management.ACMEOrderLog, 0)}
	for rows.Next() {
		var item management.ACMEOrderLog
		var occurredRaw string
		if err := rows.Scan(&item.ID, &item.OrderID, &occurredRaw, &item.Operation, &item.Status, &item.Result, &item.ErrorCode, &item.Message, &item.NodeID, &item.Attempt); err != nil {
			return management.ACMEOrderLogPage{}, err
		}
		item.OccurredAt = parseSQLiteTime(occurredRaw)
		out.Records = append(out.Records, item)
	}
	return out, rows.Err()
}

func (s *SQLite) SearchACMEOrders(ctx context.Context, page, size int, domain, status string, exact bool) (management.ACMEOrderPage, error) {
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 200 {
		size = 50
	}
	domain = strings.ToLower(strings.TrimRight(strings.TrimSpace(domain), "."))
	status = strings.ToLower(strings.TrimSpace(status))
	where := make([]string, 0, 2)
	args := make([]any, 0, 2)
	if domain != "" {
		if exact {
			where = append(where, "domain_name = ?")
			args = append(args, domain)
		} else {
			where = append(where, "domain_name LIKE ?")
			args = append(args, "%"+domain+"%")
		}
	}
	if status != "" {
		where = append(where, "status = ?")
		args = append(args, status)
	}
	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM gateway_certificate_order"+clause, args...).Scan(&total); err != nil {
		return management.ACMEOrderPage{}, err
	}
	queryArgs := append(append([]any{}, args...), size, (page-1)*size)
	rows, err := s.db.QueryContext(ctx, `
SELECT id, domain_name, status, attempt, error_class, COALESCE(error_message, ''), created_at, updated_at, next_attempt_at, finished_at
FROM gateway_certificate_order`+clause+` ORDER BY id DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return management.ACMEOrderPage{}, err
	}
	defer rows.Close()
	out := management.ACMEOrderPage{PageIndex: page, PageSize: size, Total: total, Records: make([]management.ACMEOrder, 0)}
	for rows.Next() {
		var item management.ACMEOrder
		var createdRaw, updatedRaw string
		var nextRaw, finishedRaw sql.NullString
		if err := rows.Scan(&item.ID, &item.Domain, &item.Status, &item.Attempt, &item.ErrorClass, &item.ErrorMessage, &createdRaw, &updatedRaw, &nextRaw, &finishedRaw); err != nil {
			return management.ACMEOrderPage{}, err
		}
		item.CreatedAt = parseSQLiteTime(createdRaw)
		item.UpdatedAt = parseSQLiteTime(updatedRaw)
		item.NextAttemptAt = parseNullableSQLiteTime(nextRaw)
		item.FinishedAt = parseNullableSQLiteTime(finishedRaw)
		out.Records = append(out.Records, item)
	}
	return out, rows.Err()
}

func (s *SQLite) CancelACMEOrder(ctx context.Context, orderID management.ID) error {
	now := formatSQLiteTime(time.Now().UTC())
	res, err := s.db.ExecContext(ctx, `
UPDATE gateway_certificate_order
SET status = 'canceled', error_class = 'operator_canceled', finished_at = ?, updated_at = ?
WHERE id = ? AND status IN ('pending', 'locked', 'authorizing', 'finalizing', 'retry_wait')`, now, now, int64(orderID))
	if err != nil {
		return err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return management.ErrNotFound
	}
	return nil
}

func (s *SQLite) RetryACMEOrderForOperator(ctx context.Context, orderID management.ID) (string, error) {
	var domain string
	err := s.db.QueryRowContext(ctx, `SELECT domain_name FROM gateway_certificate_order WHERE id = ?`, int64(orderID)).Scan(&domain)
	if errors.Is(err, sql.ErrNoRows) {
		return "", management.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if err := s.ForceRetryNow(ctx, domain); err != nil {
		return "", err
	}
	return domain, nil
}

func (s *SQLite) GetACMEDomainStatus(ctx context.Context, domain string) (ACMEDomainStatus, error) {
	norm := strings.ToLower(strings.TrimRight(strings.TrimSpace(domain), "."))
	now := time.Now().UTC()
	out := ACMEDomainStatus{Hostname: norm, CheckedAt: now}
	certs, err := s.loadCertMetaByDomain(ctx)
	if err != nil {
		return out, err
	}
	if meta := matchCertMeta(norm, certs); meta != nil {
		rem := int64(meta.notAfter.Sub(now).Seconds())
		validity := "valid"
		if rem <= 0 {
			validity = "expired"
		} else if rem < int64((15*24*time.Hour).Seconds()) {
			validity = "expiring"
		}
		out.CertificateNotAfter = &meta.notAfter
		out.Certificate = &ACMECertificateStatus{
			Exists: true, Validity: validity, IsActive: meta.isActive,
			NotBefore: meta.notBefore, NotAfter: meta.notAfter,
			RemainingSeconds: rem, RemainingDays: rem / 86400,
			Fingerprint: meta.fingerprint, Issuer: meta.issuer, SerialNumber: meta.serial,
			DNSNames: meta.dnsNames, Source: meta.source,
		}
	}
	var orderID int64
	var status, errorClass, errorMsg, createdRaw, updatedRaw string
	var attempt int
	var nextRaw, finishedRaw sql.NullString
	err = s.db.QueryRowContext(ctx, `
SELECT id, status, attempt, error_class, COALESCE(error_message, ''), created_at, updated_at, next_attempt_at, finished_at
FROM gateway_certificate_order WHERE domain_name = ? ORDER BY id DESC LIMIT 1`, norm).
		Scan(&orderID, &status, &attempt, &errorClass, &errorMsg, &createdRaw, &updatedRaw, &nextRaw, &finishedRaw)
	if err == nil {
		out.HasOrder = true
		out.OrderStatus = status
		out.ErrorMessage = errorMsg
		out.Attempt = attempt
		out.NextAttemptAt = parseNullableSQLiteTime(nextRaw)
		out.Order = &ACMEOrderStatus{
			Exists:       true,
			IsInProgress: status == "pending" || status == "locked" || status == "authorizing" || status == "finalizing",
			ID:           management.ID(orderID), Status: status, Attempt: attempt,
			CreatedAt: parseSQLiteTime(createdRaw), UpdatedAt: parseSQLiteTime(updatedRaw),
			NextAttemptAt: out.NextAttemptAt, FinishedAt: parseNullableSQLiteTime(finishedRaw),
			ErrorClass: errorClass, ErrorMessage: errorMsg,
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	return out, nil
}

func (s *SQLite) loadACMEAutoSummaries(ctx context.Context) (map[string]*ACMEAutoSummary, error) {
	out := make(map[string]*ACMEAutoSummary)
	ensure := func(dn string) *ACMEAutoSummary {
		key := strings.ToLower(strings.TrimSpace(dn))
		if out[key] == nil {
			out[key] = &ACMEAutoSummary{}
		}
		return out[key]
	}
	rows, err := s.db.QueryContext(ctx, `SELECT domain_name, fail_days, stopped_at, stop_reason FROM gateway_acme_auto_state`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var dn, reason string
		var failDays int
		var stoppedRaw sql.NullString
		if err := rows.Scan(&dn, &failDays, &stoppedRaw, &reason); err != nil {
			rows.Close()
			return nil, err
		}
		sum := ensure(dn)
		sum.FailDays = failDays
		sum.StoppedAt = parseNullableSQLiteTime(stoppedRaw)
		sum.StopReason = reason
	}
	rows.Close()

	now := time.Now().UTC()
	dayStart := formatSQLiteTime(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC))
	aRows, err := s.db.QueryContext(ctx, `
SELECT domain_name, COUNT(*) FROM gateway_acme_attempt
WHERE trigger = 'auto' AND started_at >= ? AND outcome <> 'skipped'
GROUP BY domain_name`, dayStart)
	if err != nil {
		return nil, err
	}
	for aRows.Next() {
		var dn string
		var count int
		if err := aRows.Scan(&dn, &count); err == nil {
			ensure(dn).AttemptsToday = count
		}
	}
	aRows.Close()

	oRows, err := s.db.QueryContext(ctx, `
SELECT id, domain_name, status, updated_at FROM gateway_certificate_order ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	for oRows.Next() {
		var id int64
		var dn, status, updatedRaw string
		if err := oRows.Scan(&id, &dn, &status, &updatedRaw); err == nil {
			sum := ensure(dn)
			if sum.LastOrder == nil {
				sum.LastOrder = &ACMELatestOrder{ID: id, Status: status, UpdatedAt: parseSQLiteTime(updatedRaw)}
			}
		}
	}
	oRows.Close()
	return out, nil
}
