# PocketContext Flow

Single-binary, local-first Go + SQLite workflow SDK and runtime ("Workflow-as-a-Binary") built for non-technical users and PocketContext Drop (`pocketcontext-nibrunner`).

## Architecture invariants

- **Zero CGO (`CGO_ENABLED=0`)**: Always use pure-Go SQLite (`modernc.org/sqlite`) so workflows cross-compile cleanly to static `linux/amd64` ELF binaries (< 90 MiB) from any OS.
- **1 Binary = 1 Workflow**: Keep the product model simple for non-technical users. Compiled code owns topology; editable settings (`flow.SettingSpec`) and connections/secrets (`flow.SecretSpec`, `flow.OAuth2Spec`) live inside the app UI and encrypted SQLite volume.
- **Strict trust-zone split**: Public unauthenticated routes are strictly limited to `/up`, `/hooks/*`, `/auth/*`, `/api/drop/sign-in` (only when Drop SSO is configured), MCP OAuth 2.1 endpoints (`/.well-known/oauth-*`, `/oauth/register`, `/oauth/authorize`, `/oauth/token`, `/oauth/revoke`), and the static UI shell (`/`). Every `/api/v1/*`, `/mcp`, and OAuth connect initiation route requires authenticated owner session or valid MCP OAuth 2.1 access token in remote (Drop) mode.
- **Write-only secrets**: Secret values are encrypted with AES-256-GCM using a volume-local `.vault.key` (mode `0600`) and are NEVER returned to the browser, API, logs, MCP, or `platform_backup_v1` exports.
- **Drop contract**: Every Flow binary implements `--drop-manifest` (`drop.manifest/v1`, `drop/v2`), `--validate`, `--local`, `/hooks/suspend|resume|terminate`, `/control/cron` (`cron_webhook_v1`), `/control/backup-peer`, `/control/backup`, `/control/restore`, `/control/restore-status` (`platform_backup_v1`), Drop federated SSO (`identity_login_v1` via `/api/drop/sign-in`), and Drop sign-in email fallback over vsock `51006`.
- **v1 → v2 safety**: Never crash-loop on incompatible sleeping runs; quarantine them as `needs_attention` with a human-readable schema mismatch diff. Never blindly auto-retry interrupted `SideEffect` steps.

## Validation

```sh
make ui
make test
make build-example
```
