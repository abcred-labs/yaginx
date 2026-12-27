-- +goose Up
-- Stores short-lived OIDC pending authorization and device flows for multi-node
-- PostgreSQL deployments so callbacks and polls work without LB stickiness.
-- Only SHA-256 hashes of opaque state/poll tokens are stored as primary keys.
CREATE TABLE gateway_oidc_flow (
    kind text NOT NULL,
    token_hash text NOT NULL,
    provider_id text NOT NULL,
    nonce text NOT NULL DEFAULT '',
    code_verifier text NOT NULL DEFAULT '',
    device_code text NOT NULL DEFAULT '',
    redirect_path text NOT NULL DEFAULT '',
    remember boolean NOT NULL DEFAULT false,
    interval_seconds integer NOT NULL DEFAULT 5,
    poll_count integer NOT NULL DEFAULT 0,
    last_polled_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (kind, token_hash)
);

CREATE INDEX idx_gateway_oidc_flow_expires_at ON gateway_oidc_flow (expires_at);

-- +goose Down
DROP TABLE IF EXISTS gateway_oidc_flow;
