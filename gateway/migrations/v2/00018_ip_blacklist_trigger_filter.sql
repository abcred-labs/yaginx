-- +goose Up
DROP TRIGGER IF EXISTS trg_gateway_ip_blacklist_config_event ON gateway_ip_blacklist;

CREATE TRIGGER trg_gateway_ip_blacklist_config_event
AFTER INSERT OR DELETE OR UPDATE OF cidr, profile, removed_at ON gateway_ip_blacklist
FOR EACH ROW EXECUTE FUNCTION gateway_emit_config_event('id', 'gateway_ip_blacklist');

-- +goose Down
DROP TRIGGER IF EXISTS trg_gateway_ip_blacklist_config_event ON gateway_ip_blacklist;

CREATE TRIGGER trg_gateway_ip_blacklist_config_event
AFTER INSERT OR UPDATE OR DELETE ON gateway_ip_blacklist
FOR EACH ROW EXECUTE FUNCTION gateway_emit_config_event('id', 'gateway_ip_blacklist');
