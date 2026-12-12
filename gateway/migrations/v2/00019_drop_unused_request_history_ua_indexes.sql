-- +goose Up
DROP INDEX IF EXISTS ix_request_history_ua_bot_ts;
DROP INDEX IF EXISTS ix_request_history_ua_device_type_ts;
DROP INDEX IF EXISTS ix_request_history_ua_os_ts;
DROP INDEX IF EXISTS ix_request_history_ua_browser_ts;

-- +goose Down
CREATE INDEX IF NOT EXISTS ix_request_history_ua_browser_ts ON request_history (user_agent_browser, request_ts DESC);
CREATE INDEX IF NOT EXISTS ix_request_history_ua_os_ts ON request_history (user_agent_os, request_ts DESC);
CREATE INDEX IF NOT EXISTS ix_request_history_ua_device_type_ts ON request_history (user_agent_device_type, request_ts DESC);
CREATE INDEX IF NOT EXISTS ix_request_history_ua_bot_ts ON request_history (user_agent_is_bot, request_ts DESC);
