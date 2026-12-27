-- +goose Up
-- Clean SQLite Lite Mode baseline containing only the 16 low-frequency
-- control-plane tables aligned 1:1 with PostgreSQL v2 for lossless migration.

CREATE TABLE account (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    email TEXT,
    password TEXT,
    password_hash TEXT,
    password_salt TEXT
);

CREATE TABLE account_session (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    account_id INTEGER NOT NULL REFERENCES account(id) ON DELETE CASCADE,
    refresh_token_hash BLOB NOT NULL,
    remembered INTEGER NOT NULL DEFAULT 0,
    user_agent TEXT,
    client_ip TEXT,
    issued_at TEXT NOT NULL,
    last_used_at TEXT NOT NULL,
    idle_expires_at TEXT NOT NULL,
    absolute_expires_at TEXT NOT NULL,
    revoked_at TEXT,
    CONSTRAINT ck_account_session_hash CHECK (length(refresh_token_hash) = 32)
);
CREATE UNIQUE INDEX ux_account_session_hash ON account_session (refresh_token_hash);
CREATE INDEX ix_account_session_account ON account_session (account_id, revoked_at);
CREATE INDEX ix_account_session_expiry ON account_session (idle_expires_at);

CREATE TABLE account_password_recovery (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    recovery_id TEXT NOT NULL,
    account_id INTEGER NOT NULL,
    account_email TEXT NOT NULL,
    email_verified INTEGER NOT NULL DEFAULT 0,
    code_hash TEXT,
    code_salt TEXT,
    code_expire_ts INTEGER,
    failed_attempts INTEGER NOT NULL DEFAULT 0,
    status INTEGER NOT NULL,
    create_ts INTEGER NOT NULL,
    update_ts INTEGER NOT NULL
);
CREATE UNIQUE INDEX ix_account_password_recovery_recovery_id
    ON account_password_recovery (recovery_id);

CREATE TABLE web_domain (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT,
    is_use_free_cert INTEGER NOT NULL DEFAULT 0,
    is_verified INTEGER NOT NULL DEFAULT 0,
    free_cert_message TEXT
);
CREATE UNIQUE INDEX ux_web_domain_name ON web_domain (name) WHERE name IS NOT NULL;

CREATE TABLE website (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT,
    specifications TEXT,
    hosts TEXT,
    proxy_rules TEXT,
    create_time TEXT NOT NULL,
    update_time TEXT NOT NULL,
    proxy_transforms TEXT,
    simple_responses TEXT,
    data_schema_version INTEGER NOT NULL DEFAULT 2,
    CONSTRAINT ck_website_data_schema_version CHECK (data_schema_version > 0)
);

CREATE TABLE gateway_acme_account (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    directory_url TEXT NOT NULL UNIQUE,
    email TEXT NOT NULL,
    account_url TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    private_key_pem BLOB NOT NULL,
    registration_json BLOB NOT NULL DEFAULT X''
);

CREATE TABLE gateway_certificate (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    fingerprint TEXT NOT NULL UNIQUE,
    dns_names TEXT NOT NULL,
    issuer TEXT,
    serial_number TEXT,
    not_before TEXT NOT NULL,
    not_after TEXT NOT NULL,
    source TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'active',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    fingerprint_sha256 TEXT NOT NULL,
    is_active INTEGER NOT NULL DEFAULT 1,
    replaced_by_id INTEGER REFERENCES gateway_certificate(id) ON DELETE RESTRICT,
    certificate_pem BLOB NOT NULL,
    private_key_pem BLOB NOT NULL,
    CONSTRAINT ck_gateway_certificate_fingerprint_len CHECK (length(fingerprint_sha256) = 64),
    CONSTRAINT ck_gateway_certificate_source CHECK (source IN ('imported_pfx', 'acme'))
);
CREATE INDEX ix_gateway_certificate_active ON gateway_certificate (is_active, not_after);

CREATE TABLE gateway_certificate_order (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    domains TEXT NOT NULL,
    status TEXT NOT NULL,
    node_id TEXT NULL,
    acme_order_url TEXT,
    attempt INTEGER NOT NULL DEFAULT 1,
    error_message TEXT,
    next_retry_at TEXT,
    started_at TEXT NOT NULL,
    finished_at TEXT,
    domain_name TEXT NOT NULL,
    account_id INTEGER REFERENCES gateway_acme_account(id) ON DELETE RESTRICT,
    certificate_id INTEGER REFERENCES gateway_certificate(id) ON DELETE RESTRICT,
    order_url TEXT NOT NULL DEFAULT '',
    error_class TEXT NOT NULL DEFAULT '',
    next_attempt_at TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    CONSTRAINT ck_gateway_certificate_order_status CHECK (
        status IN ('pending', 'locked', 'authorizing', 'finalizing', 'valid', 'retry_wait', 'failed', 'canceled')
    ),
    CONSTRAINT ck_gateway_certificate_order_error_class CHECK (
        error_class IN ('', 'lock_conflict', 'temporary', 'permanent', 'operator_canceled')
    ),
    CONSTRAINT ck_gateway_certificate_order_attempt CHECK (attempt >= 0)
);
CREATE UNIQUE INDEX ux_gateway_certificate_order_active_domain
    ON gateway_certificate_order (domain_name)
    WHERE status IN ('locked', 'authorizing', 'finalizing');
CREATE INDEX ix_gateway_certificate_order_domain_created
    ON gateway_certificate_order (domain_name, created_at DESC, id DESC);

CREATE TABLE gateway_certificate_order_log (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    order_id INTEGER NOT NULL REFERENCES gateway_certificate_order(id) ON DELETE CASCADE,
    occurred_at TEXT NOT NULL,
    operation TEXT NOT NULL,
    status TEXT NOT NULL,
    result TEXT NOT NULL DEFAULT '',
    error_code TEXT NOT NULL DEFAULT '',
    message TEXT NOT NULL DEFAULT '',
    node_id TEXT NULL,
    attempt INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX ix_gateway_certificate_order_log_order_time
    ON gateway_certificate_order_log (order_id, occurred_at DESC, id DESC);

CREATE TABLE gateway_acme_attempt (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    domain_name TEXT NOT NULL,
    trigger TEXT NOT NULL,
    outcome TEXT NOT NULL DEFAULT 'started',
    order_id INTEGER NULL REFERENCES gateway_certificate_order(id) ON DELETE SET NULL,
    message TEXT NOT NULL DEFAULT '',
    started_at TEXT NOT NULL,
    finished_at TEXT NULL,
    CONSTRAINT ck_gateway_acme_attempt_trigger CHECK (trigger IN ('auto', 'manual')),
    CONSTRAINT ck_gateway_acme_attempt_outcome CHECK (outcome IN ('started', 'success', 'failure', 'skipped'))
);
CREATE INDEX ix_gateway_acme_attempt_domain_started
    ON gateway_acme_attempt (domain_name, started_at DESC);

CREATE TABLE gateway_acme_auto_state (
    domain_name TEXT PRIMARY KEY,
    fail_days INTEGER NOT NULL DEFAULT 0,
    last_fail_day TEXT NULL,
    stopped_at TEXT NULL,
    stop_reason TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL
);

CREATE TABLE gateway_ip_blacklist (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    cidr TEXT NOT NULL,
    profile TEXT NOT NULL DEFAULT '{}',
    blocked_count INTEGER NOT NULL DEFAULT 0,
    last_blocked_at TEXT,
    created_at TEXT NOT NULL,
    removed_at TEXT
);
CREATE UNIQUE INDEX ux_gateway_ip_blacklist_active_cidr
    ON gateway_ip_blacklist (cidr)
    WHERE removed_at IS NULL;

CREATE TABLE gateway_api_credential (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    purpose TEXT NOT NULL,
    token_prefix TEXT NOT NULL,
    token_hash BLOB NOT NULL UNIQUE,
    status TEXT NOT NULL DEFAULT 'active',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    revoked_at TEXT,
    CONSTRAINT ck_gateway_api_credential_status CHECK (status IN ('active', 'revoked')),
    CONSTRAINT ck_gateway_api_credential_hash CHECK (length(token_hash) = 32)
);
CREATE INDEX ix_gateway_api_credential_status
    ON gateway_api_credential (status, id);
CREATE UNIQUE INDEX ux_gateway_api_credential_name
    ON gateway_api_credential (name)
    WHERE status = 'active';

CREATE TABLE gateway_system_setting (
    setting_key TEXT PRIMARY KEY,
    updated_at TEXT NOT NULL,
    content_type TEXT NOT NULL DEFAULT 'application/json',
    updated_by_account_id INTEGER,
    value TEXT NOT NULL
);

CREATE TABLE gateway_runtime_material (
    singleton_id INTEGER PRIMARY KEY DEFAULT 1,
    jwt_current TEXT NOT NULL,
    jwt_previous TEXT,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    CONSTRAINT ck_gateway_runtime_material_singleton CHECK (singleton_id = 1),
    CONSTRAINT ck_gateway_runtime_material_current CHECK (length(jwt_current) >= 32),
    CONSTRAINT ck_gateway_runtime_material_previous CHECK (
        jwt_previous IS NULL OR length(jwt_previous) >= 32
    )
);

CREATE TABLE yaginx_schema_version (
    singleton_id INTEGER PRIMARY KEY DEFAULT 1,
    schema_version INTEGER NOT NULL,
    updated_at TEXT NOT NULL,
    CONSTRAINT ck_yaginx_schema_version_singleton CHECK (singleton_id = 1)
);
INSERT INTO yaginx_schema_version (singleton_id, schema_version, updated_at)
VALUES (1, 2, '2026-01-01T00:00:00Z');

-- +goose Down
DROP TABLE IF EXISTS yaginx_schema_version;
DROP TABLE IF EXISTS gateway_runtime_material;
DROP TABLE IF EXISTS gateway_system_setting;
DROP TABLE IF EXISTS gateway_api_credential;
DROP TABLE IF EXISTS gateway_ip_blacklist;
DROP TABLE IF EXISTS gateway_acme_auto_state;
DROP TABLE IF EXISTS gateway_acme_attempt;
DROP TABLE IF EXISTS gateway_certificate_order_log;
DROP TABLE IF EXISTS gateway_certificate_order;
DROP TABLE IF EXISTS gateway_certificate;
DROP TABLE IF EXISTS gateway_acme_account;
DROP TABLE IF EXISTS website;
DROP TABLE IF EXISTS web_domain;
DROP TABLE IF EXISTS account_password_recovery;
DROP TABLE IF EXISTS account_session;
DROP TABLE IF EXISTS account;
