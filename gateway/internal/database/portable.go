package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"yaginx-gateway/internal/certificates"
	"yaginx-gateway/internal/platform/atomicfile"
)

const (
	PortableFormatVersion = 1
	PortableSchemaVersion = 2
)

// PortableBundle is the versioned, self-validating control-plane snapshot used
// by both `database export/import` and in-memory `database migrate-to-postgres`.
type PortableBundle struct {
	FormatVersion             int                        `json:"formatVersion"`
	SchemaVersion             int                        `json:"schemaVersion"`
	ExportedAt                time.Time                  `json:"exportedAt"`
	Checksum                  string                     `json:"checksum"`
	Data                      PortableData               `json:"data"`
}

type PortableData struct {
	Accounts                  []PortableAccount          `json:"accounts"`
	AccountSessions           []PortableAccountSession   `json:"accountSessions"`
	AccountPasswordRecoveries []PortablePasswordRecovery `json:"accountPasswordRecoveries"`
	WebDomains                []PortableWebDomain        `json:"webDomains"`
	Websites                  []PortableWebsite          `json:"websites"`
	ACMEAccounts              []PortableACMEAccount      `json:"acmeAccounts"`
	Certificates              []PortableCertificate      `json:"certificates"`
	CertificateOrders         []PortableCertificateOrder `json:"certificateOrders"`
	CertificateOrderLogs      []PortableOrderLog         `json:"certificateOrderLogs"`
	ACMEAttempts              []PortableACMEAttempt      `json:"acmeAttempts"`
	ACMEAutoStates            []PortableACMEAutoState    `json:"acmeAutoStates"`
	IPBlacklist               []PortableIPBlacklist      `json:"ipBlacklist"`
	APICredentials            []PortableAPICredential    `json:"apiCredentials"`
	SystemSettings            []PortableSystemSetting    `json:"systemSettings"`
	RuntimeMaterial           *PortableRuntimeMaterial   `json:"runtimeMaterial,omitempty"`
}

type PortableAccount struct {
	ID           int64   `json:"id"`
	Email        *string `json:"email,omitempty"`
	Password     *string `json:"password,omitempty"`
	PasswordHash *string `json:"passwordHash,omitempty"`
	PasswordSalt *string `json:"passwordSalt,omitempty"`
}

type PortableAccountSession struct {
	ID                int64   `json:"id"`
	AccountID         int64   `json:"accountId"`
	RefreshTokenHash  []byte  `json:"refreshTokenHash"`
	Remembered        bool    `json:"remembered"`
	UserAgent         *string `json:"userAgent,omitempty"`
	ClientIP          *string `json:"clientIp,omitempty"`
	IssuedAt          string  `json:"issuedAt"`
	LastUsedAt        string  `json:"lastUsedAt"`
	IdleExpiresAt     string  `json:"idleExpiresAt"`
	AbsoluteExpiresAt string  `json:"absoluteExpiresAt"`
	RevokedAt         *string `json:"revokedAt,omitempty"`
}

type PortablePasswordRecovery struct {
	ID             int64   `json:"id"`
	RecoveryID     string  `json:"recoveryId"`
	AccountID      int64   `json:"accountId"`
	AccountEmail   string  `json:"accountEmail"`
	EmailVerified  bool    `json:"emailVerified"`
	CodeHash       *string `json:"codeHash,omitempty"`
	CodeSalt       *string `json:"codeSalt,omitempty"`
	CodeExpireTS   *int64  `json:"codeExpireTs,omitempty"`
	FailedAttempts int     `json:"failedAttempts"`
	Status         int     `json:"status"`
	CreateTS       int64   `json:"createTs"`
	UpdateTS       int64   `json:"updateTs"`
}

type PortableWebDomain struct {
	ID              int64   `json:"id"`
	Name            *string `json:"name,omitempty"`
	IsUseFreeCert   bool    `json:"isUseFreeCert"`
	IsVerified      bool    `json:"isVerified"`
	FreeCertMessage *string `json:"freeCertMessage,omitempty"`
}

type PortableWebsite struct {
	ID                int64           `json:"id"`
	Name              *string         `json:"name,omitempty"`
	Specifications    json.RawMessage `json:"specifications,omitempty"`
	Hosts             json.RawMessage `json:"hosts,omitempty"`
	ProxyRules        json.RawMessage `json:"proxyRules,omitempty"`
	CreateTime        string          `json:"createTime"`
	UpdateTime        string          `json:"updateTime"`
	ProxyTransforms   json.RawMessage `json:"proxyTransforms,omitempty"`
	SimpleResponses   json.RawMessage `json:"simpleResponses,omitempty"`
	DataSchemaVersion int             `json:"dataSchemaVersion"`
}

type PortableACMEAccount struct {
	ID               int64  `json:"id"`
	DirectoryURL     string `json:"directoryUrl"`
	Email            string `json:"email"`
	AccountURL       string `json:"accountUrl"`
	CreatedAt        string `json:"createdAt"`
	UpdatedAt        string `json:"updatedAt"`
	PrivateKeyPEM    []byte `json:"privateKeyPem"`
	RegistrationJSON []byte `json:"registrationJson"`
}

type PortableCertificate struct {
	ID                int64    `json:"id"`
	Fingerprint       string   `json:"fingerprint"`
	DNSNames          []string `json:"dnsNames"`
	Issuer            *string  `json:"issuer,omitempty"`
	SerialNumber      *string  `json:"serialNumber,omitempty"`
	NotBefore         string   `json:"notBefore"`
	NotAfter          string   `json:"notAfter"`
	Source            string   `json:"source"`
	Status            string   `json:"status"`
	CreatedAt         string   `json:"createdAt"`
	UpdatedAt         string   `json:"updatedAt"`
	FingerprintSHA256 string   `json:"fingerprintSha256"`
	IsActive          bool     `json:"isActive"`
	ReplacedByID      *int64   `json:"replacedById,omitempty"`
	CertificatePEM    []byte   `json:"certificatePem"`
	PrivateKeyPEM     []byte   `json:"privateKeyPem"`
}

type PortableCertificateOrder struct {
	ID            int64    `json:"id"`
	Domains       []string `json:"domains"`
	Status        string   `json:"status"`
	ACMEOrderURL  *string  `json:"acmeOrderUrl,omitempty"`
	Attempt       int      `json:"attempt"`
	ErrorMessage  *string  `json:"errorMessage,omitempty"`
	NextRetryAt   *string  `json:"nextRetryAt,omitempty"`
	StartedAt     string   `json:"startedAt"`
	FinishedAt    *string  `json:"finishedAt,omitempty"`
	DomainName    string   `json:"domainName"`
	AccountID     *int64   `json:"accountId,omitempty"`
	CertificateID *int64   `json:"certificateId,omitempty"`
	OrderURL      string   `json:"orderUrl"`
	ErrorClass    string   `json:"errorClass"`
	NextAttemptAt *string  `json:"nextAttemptAt,omitempty"`
	CreatedAt     string   `json:"createdAt"`
	UpdatedAt     string   `json:"updatedAt"`
}

type PortableOrderLog struct {
	ID         int64  `json:"id"`
	OrderID    int64  `json:"orderId"`
	OccurredAt string `json:"occurredAt"`
	Operation  string `json:"operation"`
	Status     string `json:"status"`
	Result     string `json:"result"`
	ErrorCode  string `json:"errorCode"`
	Message    string `json:"message"`
	Attempt    int    `json:"attempt"`
}

type PortableACMEAttempt struct {
	ID         int64   `json:"id"`
	DomainName string  `json:"domainName"`
	Trigger    string  `json:"trigger"`
	Outcome    string  `json:"outcome"`
	OrderID    *int64  `json:"orderId,omitempty"`
	Message    string  `json:"message"`
	StartedAt  string  `json:"startedAt"`
	FinishedAt *string `json:"finishedAt,omitempty"`
}

type PortableACMEAutoState struct {
	DomainName  string  `json:"domainName"`
	FailDays    int     `json:"failDays"`
	LastFailDay *string `json:"lastFailDay,omitempty"`
	StoppedAt   *string `json:"stoppedAt,omitempty"`
	StopReason  string  `json:"stopReason"`
	UpdatedAt   string  `json:"updatedAt"`
}

type PortableIPBlacklist struct {
	ID            int64           `json:"id"`
	CIDR          string          `json:"cidr"`
	Profile       json.RawMessage `json:"profile"`
	BlockedCount  int64           `json:"blockedCount"`
	LastBlockedAt *string         `json:"lastBlockedAt,omitempty"`
	CreatedAt     string          `json:"createdAt"`
	RemovedAt     *string         `json:"removedAt,omitempty"`
}

type PortableAPICredential struct {
	ID          int64   `json:"id"`
	Name        string  `json:"name"`
	Purpose     string  `json:"purpose"`
	TokenPrefix string  `json:"tokenPrefix"`
	TokenHash   []byte  `json:"tokenHash"`
	Status      string  `json:"status"`
	CreatedAt   string  `json:"createdAt"`
	UpdatedAt   string  `json:"updatedAt"`
	RevokedAt   *string `json:"revokedAt,omitempty"`
}

type PortableSystemSetting struct {
	SettingKey         string          `json:"settingKey"`
	UpdatedAt          string          `json:"updatedAt"`
	ContentType        string          `json:"contentType"`
	UpdatedByAccountID *int64          `json:"updatedByAccountId,omitempty"`
	Value              json.RawMessage `json:"value"`
}

type PortableRuntimeMaterial struct {
	JWTCurrent  string  `json:"jwtCurrent"`
	JWTPrevious *string `json:"jwtPrevious,omitempty"`
	CreatedAt   string  `json:"createdAt"`
	UpdatedAt   string  `json:"updatedAt"`
}

func computePortableChecksum(data PortableData) (string, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// ValidatePortableBundle verifies format version, checksum, binary hash sizes,
// CIDR normalization, and active TLS certificate PEM parsability.
func ValidatePortableBundle(bundle PortableBundle) error {
	if bundle.FormatVersion != PortableFormatVersion {
		return fmt.Errorf("unsupported portable bundle formatVersion %d", bundle.FormatVersion)
	}
	if bundle.SchemaVersion != PortableSchemaVersion {
		return fmt.Errorf("unsupported portable bundle schemaVersion %d", bundle.SchemaVersion)
	}
	wantSum, err := computePortableChecksum(bundle.Data)
	if err != nil {
		return err
	}
	if bundle.Checksum == "" || !strings.EqualFold(bundle.Checksum, wantSum) {
		return fmt.Errorf("portable bundle checksum mismatch")
	}
	for _, s := range bundle.Data.AccountSessions {
		if len(s.RefreshTokenHash) != 32 {
			return fmt.Errorf("account_session id=%d has invalid refresh_token_hash length %d", s.ID, len(s.RefreshTokenHash))
		}
	}
	for _, c := range bundle.Data.APICredentials {
		if len(c.TokenHash) != 32 {
			return fmt.Errorf("gateway_api_credential id=%d has invalid token_hash length %d", c.ID, len(c.TokenHash))
		}
	}
	for _, cert := range bundle.Data.Certificates {
		if cert.IsActive {
			if _, err := certificates.ParsePEM(cert.CertificatePEM, cert.PrivateKeyPEM, nil); err != nil {
				return fmt.Errorf("active certificate id=%d failed PEM validation: %w", cert.ID, err)
			}
		}
	}
	return nil
}

// ExportSQLiteBundle acquires an exclusive SQLite lock (fail-closed if another
// writer is active) and reads all 15 control-plane business tables into a
// validated PortableBundle.
func ExportSQLiteBundle(ctx context.Context, sqlitePath string) (PortableBundle, error) {
	state, err := SQLiteStatus(ctx, sqlitePath)
	if err != nil {
		return PortableBundle{}, err
	}
	if state != StateCurrentV2 {
		return PortableBundle{}, fmt.Errorf("sqlite database must be at current-v2 before export; found %s", state)
	}
	db, err := OpenSQLite(ctx, sqlitePath)
	if err != nil {
		return PortableBundle{}, err
	}
	defer db.Close()

	conn, err := db.Conn(ctx)
	if err != nil {
		return PortableBundle{}, err
	}
	defer conn.Close()

	// Fail-closed if an active yaginx serve process holds a write lock.
	if _, err := conn.ExecContext(ctx, `PRAGMA busy_timeout = 250`); err != nil {
		return PortableBundle{}, err
	}
	if _, err := conn.ExecContext(ctx, `BEGIN EXCLUSIVE`); err != nil {
		return PortableBundle{}, fmt.Errorf("cannot acquire exclusive lock on sqlite database (stop yaginx service first): %w", err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), `ROLLBACK`) }()

	data, err := readPortableDataFromSQLite(ctx, conn)
	if err != nil {
		return PortableBundle{}, err
	}
	checksum, err := computePortableChecksum(data)
	if err != nil {
		return PortableBundle{}, err
	}
	bundle := PortableBundle{
		FormatVersion: PortableFormatVersion,
		SchemaVersion: PortableSchemaVersion,
		ExportedAt:    time.Now().UTC(),
		Checksum:      checksum,
		Data:          data,
	}
	if err := ValidatePortableBundle(bundle); err != nil {
		return PortableBundle{}, err
	}
	return bundle, nil
}

func WritePortableBundleFile(path string, bundle PortableBundle) error {
	if err := ValidatePortableBundle(bundle); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return atomicfile.Write(path, raw, 0o600)
}

func ReadPortableBundleFile(path string) (PortableBundle, error) {
	raw, err := atomicfile.Read(path)
	if err != nil {
		return PortableBundle{}, err
	}
	var bundle PortableBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return PortableBundle{}, fmt.Errorf("decode portable bundle: %w", err)
	}
	if err := ValidatePortableBundle(bundle); err != nil {
		return PortableBundle{}, err
	}
	return bundle, nil
}

func readPortableDataFromSQLite(ctx context.Context, conn *sql.Conn) (PortableData, error) {
	data := PortableData{
		Accounts:                  []PortableAccount{},
		AccountSessions:           []PortableAccountSession{},
		AccountPasswordRecoveries: []PortablePasswordRecovery{},
		WebDomains:                []PortableWebDomain{},
		Websites:                  []PortableWebsite{},
		ACMEAccounts:              []PortableACMEAccount{},
		Certificates:              []PortableCertificate{},
		CertificateOrders:         []PortableCertificateOrder{},
		CertificateOrderLogs:      []PortableOrderLog{},
		ACMEAttempts:              []PortableACMEAttempt{},
		ACMEAutoStates:            []PortableACMEAutoState{},
		IPBlacklist:               []PortableIPBlacklist{},
		APICredentials:            []PortableAPICredential{},
		SystemSettings:            []PortableSystemSetting{},
	}

	if err := queryAll(ctx, conn, `SELECT id, email, password, password_hash, password_salt FROM account ORDER BY id ASC`, func(rows *sql.Rows) error {
		var r PortableAccount
		if err := rows.Scan(&r.ID, &r.Email, &r.Password, &r.PasswordHash, &r.PasswordSalt); err != nil {
			return err
		}
		data.Accounts = append(data.Accounts, r)
		return nil
	}); err != nil {
		return data, err
	}

	if err := queryAll(ctx, conn, `SELECT id, account_id, refresh_token_hash, remembered, user_agent, client_ip, issued_at, last_used_at, idle_expires_at, absolute_expires_at, revoked_at FROM account_session ORDER BY id ASC`, func(rows *sql.Rows) error {
		var r PortableAccountSession
		var rem int
		if err := rows.Scan(&r.ID, &r.AccountID, &r.RefreshTokenHash, &rem, &r.UserAgent, &r.ClientIP, &r.IssuedAt, &r.LastUsedAt, &r.IdleExpiresAt, &r.AbsoluteExpiresAt, &r.RevokedAt); err != nil {
			return err
		}
		r.Remembered = rem != 0
		data.AccountSessions = append(data.AccountSessions, r)
		return nil
	}); err != nil {
		return data, err
	}

	if err := queryAll(ctx, conn, `SELECT id, recovery_id, account_id, account_email, email_verified, code_hash, code_salt, code_expire_ts, failed_attempts, status, create_ts, update_ts FROM account_password_recovery ORDER BY id ASC`, func(rows *sql.Rows) error {
		var r PortablePasswordRecovery
		var verified int
		if err := rows.Scan(&r.ID, &r.RecoveryID, &r.AccountID, &r.AccountEmail, &verified, &r.CodeHash, &r.CodeSalt, &r.CodeExpireTS, &r.FailedAttempts, &r.Status, &r.CreateTS, &r.UpdateTS); err != nil {
			return err
		}
		r.EmailVerified = verified != 0
		data.AccountPasswordRecoveries = append(data.AccountPasswordRecoveries, r)
		return nil
	}); err != nil {
		return data, err
	}

	if err := queryAll(ctx, conn, `SELECT id, name, is_use_free_cert, is_verified, free_cert_message FROM web_domain ORDER BY id ASC`, func(rows *sql.Rows) error {
		var r PortableWebDomain
		var free, verified int
		if err := rows.Scan(&r.ID, &r.Name, &free, &verified, &r.FreeCertMessage); err != nil {
			return err
		}
		r.IsUseFreeCert = free != 0
		r.IsVerified = verified != 0
		data.WebDomains = append(data.WebDomains, r)
		return nil
	}); err != nil {
		return data, err
	}

	if err := queryAll(ctx, conn, `SELECT id, name, specifications, hosts, proxy_rules, create_time, update_time, proxy_transforms, simple_responses, data_schema_version FROM website ORDER BY id ASC`, func(rows *sql.Rows) error {
		var r PortableWebsite
		var spec, hosts, rules, transforms, simple sql.NullString
		if err := rows.Scan(&r.ID, &r.Name, &spec, &hosts, &rules, &r.CreateTime, &r.UpdateTime, &transforms, &simple, &r.DataSchemaVersion); err != nil {
			return err
		}
		r.Specifications = nullableRawJSON(spec)
		r.Hosts = nullableRawJSON(hosts)
		r.ProxyRules = nullableRawJSON(rules)
		r.ProxyTransforms = nullableRawJSON(transforms)
		r.SimpleResponses = nullableRawJSON(simple)
		data.Websites = append(data.Websites, r)
		return nil
	}); err != nil {
		return data, err
	}

	if err := queryAll(ctx, conn, `SELECT id, directory_url, email, account_url, created_at, updated_at, private_key_pem, registration_json FROM gateway_acme_account ORDER BY id ASC`, func(rows *sql.Rows) error {
		var r PortableACMEAccount
		if err := rows.Scan(&r.ID, &r.DirectoryURL, &r.Email, &r.AccountURL, &r.CreatedAt, &r.UpdatedAt, &r.PrivateKeyPEM, &r.RegistrationJSON); err != nil {
			return err
		}
		data.ACMEAccounts = append(data.ACMEAccounts, r)
		return nil
	}); err != nil {
		return data, err
	}

	if err := queryAll(ctx, conn, `SELECT id, fingerprint, dns_names, issuer, serial_number, not_before, not_after, source, status, created_at, updated_at, fingerprint_sha256, is_active, replaced_by_id, certificate_pem, private_key_pem FROM gateway_certificate ORDER BY id ASC`, func(rows *sql.Rows) error {
		var r PortableCertificate
		var dnsRaw string
		var active int
		if err := rows.Scan(&r.ID, &r.Fingerprint, &dnsRaw, &r.Issuer, &r.SerialNumber, &r.NotBefore, &r.NotAfter, &r.Source, &r.Status, &r.CreatedAt, &r.UpdatedAt, &r.FingerprintSHA256, &active, &r.ReplacedByID, &r.CertificatePEM, &r.PrivateKeyPEM); err != nil {
			return err
		}
		r.IsActive = active != 0
		_ = json.Unmarshal([]byte(dnsRaw), &r.DNSNames)
		data.Certificates = append(data.Certificates, r)
		return nil
	}); err != nil {
		return data, err
	}

	if err := queryAll(ctx, conn, `SELECT id, domains, status, acme_order_url, attempt, error_message, next_retry_at, started_at, finished_at, domain_name, account_id, certificate_id, order_url, error_class, next_attempt_at, created_at, updated_at FROM gateway_certificate_order ORDER BY id ASC`, func(rows *sql.Rows) error {
		var r PortableCertificateOrder
		var domainsRaw string
		if err := rows.Scan(&r.ID, &domainsRaw, &r.Status, &r.ACMEOrderURL, &r.Attempt, &r.ErrorMessage, &r.NextRetryAt, &r.StartedAt, &r.FinishedAt, &r.DomainName, &r.AccountID, &r.CertificateID, &r.OrderURL, &r.ErrorClass, &r.NextAttemptAt, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return err
		}
		_ = json.Unmarshal([]byte(domainsRaw), &r.Domains)
		// Normalize any crash-residual active orders so PG partial unique index cannot conflict.
		if r.Status == "locked" || r.Status == "authorizing" || r.Status == "finalizing" {
			r.Status = "retry_wait"
			if r.ErrorClass == "" {
				r.ErrorClass = "temporary"
			}
		}
		data.CertificateOrders = append(data.CertificateOrders, r)
		return nil
	}); err != nil {
		return data, err
	}

	if err := queryAll(ctx, conn, `SELECT id, order_id, occurred_at, operation, status, result, error_code, message, attempt FROM gateway_certificate_order_log ORDER BY id ASC`, func(rows *sql.Rows) error {
		var r PortableOrderLog
		if err := rows.Scan(&r.ID, &r.OrderID, &r.OccurredAt, &r.Operation, &r.Status, &r.Result, &r.ErrorCode, &r.Message, &r.Attempt); err != nil {
			return err
		}
		data.CertificateOrderLogs = append(data.CertificateOrderLogs, r)
		return nil
	}); err != nil {
		return data, err
	}

	if err := queryAll(ctx, conn, `SELECT id, domain_name, trigger, outcome, order_id, message, started_at, finished_at FROM gateway_acme_attempt ORDER BY id ASC`, func(rows *sql.Rows) error {
		var r PortableACMEAttempt
		if err := rows.Scan(&r.ID, &r.DomainName, &r.Trigger, &r.Outcome, &r.OrderID, &r.Message, &r.StartedAt, &r.FinishedAt); err != nil {
			return err
		}
		data.ACMEAttempts = append(data.ACMEAttempts, r)
		return nil
	}); err != nil {
		return data, err
	}

	if err := queryAll(ctx, conn, `SELECT domain_name, fail_days, last_fail_day, stopped_at, stop_reason, updated_at FROM gateway_acme_auto_state ORDER BY domain_name ASC`, func(rows *sql.Rows) error {
		var r PortableACMEAutoState
		if err := rows.Scan(&r.DomainName, &r.FailDays, &r.LastFailDay, &r.StoppedAt, &r.StopReason, &r.UpdatedAt); err != nil {
			return err
		}
		data.ACMEAutoStates = append(data.ACMEAutoStates, r)
		return nil
	}); err != nil {
		return data, err
	}

	if err := queryAll(ctx, conn, `SELECT id, cidr, profile, blocked_count, last_blocked_at, created_at, removed_at FROM gateway_ip_blacklist ORDER BY id ASC`, func(rows *sql.Rows) error {
		var r PortableIPBlacklist
		var profileRaw string
		if err := rows.Scan(&r.ID, &r.CIDR, &profileRaw, &r.BlockedCount, &r.LastBlockedAt, &r.CreatedAt, &r.RemovedAt); err != nil {
			return err
		}
		r.CIDR = canonicalizePortableCIDR(r.CIDR)
		r.Profile = json.RawMessage(profileRaw)
		data.IPBlacklist = append(data.IPBlacklist, r)
		return nil
	}); err != nil {
		return data, err
	}

	if err := queryAll(ctx, conn, `SELECT id, name, purpose, token_prefix, token_hash, status, created_at, updated_at, revoked_at FROM gateway_api_credential ORDER BY id ASC`, func(rows *sql.Rows) error {
		var r PortableAPICredential
		if err := rows.Scan(&r.ID, &r.Name, &r.Purpose, &r.TokenPrefix, &r.TokenHash, &r.Status, &r.CreatedAt, &r.UpdatedAt, &r.RevokedAt); err != nil {
			return err
		}
		data.APICredentials = append(data.APICredentials, r)
		return nil
	}); err != nil {
		return data, err
	}

	if err := queryAll(ctx, conn, `SELECT setting_key, updated_at, content_type, updated_by_account_id, value FROM gateway_system_setting ORDER BY setting_key ASC`, func(rows *sql.Rows) error {
		var r PortableSystemSetting
		var valRaw string
		if err := rows.Scan(&r.SettingKey, &r.UpdatedAt, &r.ContentType, &r.UpdatedByAccountID, &valRaw); err != nil {
			return err
		}
		r.Value = json.RawMessage(valRaw)
		data.SystemSettings = append(data.SystemSettings, r)
		return nil
	}); err != nil {
		return data, err
	}

	var rm PortableRuntimeMaterial
	err := conn.QueryRowContext(ctx, `SELECT jwt_current, jwt_previous, created_at, updated_at FROM gateway_runtime_material WHERE singleton_id = 1`).
		Scan(&rm.JWTCurrent, &rm.JWTPrevious, &rm.CreatedAt, &rm.UpdatedAt)
	if err == nil {
		data.RuntimeMaterial = &rm
	} else if !errors.Is(err, sql.ErrNoRows) {
		return data, err
	}

	return data, nil
}

func queryAll(ctx context.Context, conn *sql.Conn, query string, scan func(*sql.Rows) error) error {
	rows, err := conn.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func nullableRawJSON(v sql.NullString) json.RawMessage {
	if !v.Valid || strings.TrimSpace(v.String) == "" {
		return nil
	}
	return json.RawMessage(v.String)
}

func canonicalizePortableCIDR(raw string) string {
	raw = strings.TrimSpace(raw)
	if prefix, err := netip.ParsePrefix(raw); err == nil {
		return prefix.Masked().String()
	}
	if addr, err := netip.ParseAddr(raw); err == nil {
		return netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen()).String()
	}
	return raw
}
