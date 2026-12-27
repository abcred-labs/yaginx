# SQLite Lite Mode & Lossless Migration to PostgreSQL

Yaginx supports two primary runtime storage modes using the same `yaginx` binary and React management console:

- **SQLite Lite Mode (`storage.driver = "sqlite"`)**: Single-node embedded control plane with zero external database dependency. Recommended for small-to-medium single-node deployments (typically 1–20 websites).
- **PostgreSQL Full Mode (`storage.driver = "postgres"`, default)**: Full multi-node control plane with request history, materialized traffic analytics, system error journaling, and PostgreSQL engine diagnostics.

## Feature Matrix in SQLite Lite Mode

- **Preserved (100% parity)**:
  - HTTP/1.1, HTTP/2, HTTP/3, WebSocket, SSE, host/path routing, upstream pools, transforms, simple responses, maintenance mode, and PROXY protocol.
  - Websites, Host catalog, domains, ACME HTTP-01 automatic issuance/renewal (in-process lock + TTL memory KV), IP blacklist rules (batched 30s hit flushing), accounts & refresh sessions, API credentials, runtime settings, SMTP notifications, LKG snapshots, and `yaginx-core` rescue snapshots.
- **Trimmed / Degraded**:
  - Multi-node registration, approval, and cluster config sync (`LISTEN/NOTIFY`) are disabled.
  - High-frequency telemetry tables (`request_history`, `resource_monitor_info`, `resource_report`, `host_traffic`, `gateway_traffic_contribution`, `yaginx_system_error*`) are omitted to prevent SQLite write-lock contention. Use Prometheus `/metrics` and stdout/journald logs instead.

## Minimal SQLite Configuration

```json
{
  "configVersion": 1,
  "storage": {
    "driver": "sqlite",
    "sqlitePath": "/var/lib/yaginx/yaginx.db"
  }
}
```

Initialize and verify:

```bash
sudo yaginx database init --config /etc/yaginx/config.json
sudo yaginx doctor --check-db --config /etc/yaginx/config.json
sudo yaginx serve --validate --config /etc/yaginx/config.json
```

> **Systemd Note**: Keep `storage.sqlitePath` inside `ReadWritePaths` (`/var/lib/yaginx` by default) when running under `yaginx.service`.

## Online Backup (WAL Mode)

SQLite Lite Mode runs in WAL mode (`journal_mode=WAL`). Do **not** copy the live `.db` file with plain `cp`. Use either SQLite's online `VACUUM INTO` or Yaginx's portable bundle export:

```bash
sqlite3 /var/lib/yaginx/yaginx.db "VACUUM INTO '/tmp/yaginx-backup.db';"
```

Or export a self-validating control-plane bundle (written with `0600` permissions; contains plaintext TLS/ACME private keys and JWT secrets):

```bash
sudo systemctl stop yaginx
sudo yaginx database export --config /etc/yaginx/config.json --output /tmp/yaginx-state.json
sudo systemctl start yaginx
```

## Lossless Migration from SQLite to PostgreSQL

### Option A: In-Place Direct Migration (Recommended)

1. Provision an empty PostgreSQL 15+ database and application role.
2. Run a read-only dry run first:

```bash
sudo yaginx database migrate-to-postgres \
  --config /etc/yaginx/config.json \
  --target-dsn "postgres://yaginx:<password>@127.0.0.1:5432/yaginx?sslmode=disable" \
  --dry-run
```

3. Stop Yaginx, execute the atomic migration, switch `config.json`, and restart:

```bash
sudo systemctl stop yaginx
sudo yaginx database migrate-to-postgres \
  --config /etc/yaginx/config.json \
  --target-dsn "postgres://yaginx:<password>@127.0.0.1:5432/yaginx?sslmode=disable" \
  --switch-config
sudo systemctl start yaginx
```

What is guaranteed during migration:
- Empty target PostgreSQL databases are initialized automatically; non-empty databases are refused fail-closed.
- All websites, domains, active/replaced TLS certificates & private keys, ACME account keys, admin accounts, refresh sessions, API credentials, IP blacklist rules, and runtime settings are migrated in one PostgreSQL transaction.
- All PostgreSQL `IDENTITY` sequences are aligned after import so subsequent inserts never collide.
- Before switching `config.json`, Yaginx verifies that the PostgreSQL target loads a valid proxy snapshot and all active TLS certificates.
- The previous SQLite config is automatically backed up to `/etc/yaginx/config.json.sqlite.bak` (`0600`), and `/var/lib/yaginx/yaginx.db` is preserved read-only.

### Option B: Cross-Host Export & Import

```bash
# On the source SQLite host (service stopped):
sudo yaginx database export --config /etc/yaginx/config.json --output yaginx-state.json

# Transfer yaginx-state.json securely (0600), then on the PostgreSQL host:
sudo yaginx database import --config /etc/yaginx/config.json --input yaginx-state.json
```

## 10-Second Rollback

If you need to revert to SQLite Lite Mode after switching:

```bash
sudo systemctl stop yaginx
sudo cp /etc/yaginx/config.json.sqlite.bak /etc/yaginx/config.json
sudo chmod 0600 /etc/yaginx/config.json
sudo systemctl start yaginx
```
