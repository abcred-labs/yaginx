# Repository Harness: Yaginx

> Complements `AGENTS.md` (tag version bump rules) and `docs/release-packaging.md`. Focuses on deterministic build/test gates, migration safety, and public-repository hygiene.

## Deterministic Verification Gates (Required Before Declaring Done)
1. **Gateway (`gateway/`)**:
   - Unit checks: `go mod verify`, `go build ./cmd/yaginx`, `go test -count=1 ./...`, and `go vet ./...`.
   - PostgreSQL integration / migration checks (plain `go test` skips `-tags integration` tests): `YAGINX_TEST_DATABASE_URL=... go test -p 1 -count=1 -tags integration ./internal/database ./internal/configsync ./internal/repository ./internal/management ./internal/app ./internal/acme` (see `docs/migrations.md`).
2. **Admin UI (`adminui/`)**:
   - When modifying frontend code or OpenAPI contracts, run `pnpm run api:check`, `pnpm test` (`vitest run`), and `pnpm run build` (`tsc && vite build`).
   - UI stack is standardized on `@modra/react` + Tailwind CSS v4 (do not introduce competing component libraries).
3. **OpenAPI Contract Sync**:
   - Keep `planning/go-rewrite/contracts/management-api.openapi.yaml` and `adminui/src/api/generated/management.ts` synchronized (`pnpm run api:generate` / `pnpm run api:check`).
4. **PostgreSQL Migrations (`gateway/migrations/`)**:
   - Migrations are strictly **forward-only**. Never modify or delete an already-published migration file; add a new forward migration and verify empty-DB, current-DB, and interrupted-retry behavior via `-tags integration` tests.
5. **Docs & Links Gate (`docs/`, `yaginx-docs-site/`)**:
   - When modifying docs or site pages, run `node scripts/check-doc-content.mjs` and `node scripts/check-doc-links.mjs` (and build `yaginx-docs-site/` if touched).
6. **Public Repository Privacy & Security Gate (CRITICAL)**:
   - This repository is public open-source (`GPL-3.0-only`) protected by `.gitleaks.toml` (enforced by the `security` job in `.github/workflows/ci.yml`) and release checks in `.github/workflows/release.yml`.
   - NEVER commit credentials, TLS private keys, production data, private/internal hostnames, private LAN IPs, or private internal package/infrastructure references.

## Release & CI Anchors
- **Default Branch**: `main`
- **CI / Release Pipeline**: GitHub Actions (`.github/workflows/release.yml`), triggered by pushing an annotated `vMAJOR.MINOR.PATCH` tag created from the latest green `main`.
- **Version Bump Rules**: Strictly follow `AGENTS.md` and `docs/release-packaging.md` (**default bump PATCH only**; bump MINOR/MAJOR only on explicit maintainer request; never move, delete, or reuse a published tag).
- Complete deterministic checks and self-review before proposing commits, tags, or releases.
