# PocketContext Flow

**Local-first, single-binary automations ("Workflow-as-a-Binary") for non-technical users and PocketContext Drop.**

Instead of maintaining a 400-connector runtime and wrestling with brittle visual expression editors, AI coding agents write type-safe Go workflows with tests, compile them into one static binary (`CGO_ENABLED=0`), let you run them locally (`--local`), and deploy them to **PocketContext Drop** (`pocketcontext-nibrunner`) with built-in owner auth, in-app secret setup, scheduled wakeups, and portable backups.

## Features

- **Zero CGO, Single Static Binary:** Pure-Go SQLite (`modernc.org/sqlite`) + embedded React Inspector UI (`embed.FS`). Cross-compiles cleanly to `linux/amd64` (< 90 MiB) from macOS, Linux, or Windows.
- **Local-First → Drop Remote:** Run `./my-flow --local` with zero login friction on `http://127.0.0.1:8080`. Deploy the exact same binary to PocketContext Drop where Drop provides owner email sign-in (`verified_owner_email` + `sign_in_email` over vsock `51006`).
- **In-App Secrets & Live Settings:** Non-technical users paste API keys or connect OAuth2 accounts right inside the **Setup** tab (AES-256-GCM encrypted with a volume-local `.vault.key`, write-only, with *"Test Connection"* buttons). Editable prompts/thresholds update live without recompiling.
- **Durable Execution & v1 → v2 Upgrade Safety:** Checkpointed steps, `flow.SubStep`, durable `ctx.Sleep`, Human-in-the-Loop `ctx.WaitForApproval`, automatic payload blob spill (`> 16 KiB`), partial replay (*"Retry from this step"*), `SideEffect` crash protection, and safe `needs_attention` quarantine on incompatible v2 schema changes.
- **Native Drop Capabilities:** Implements `drop.manifest/v1`, `/hooks/suspend|resume|terminate`, `cron_webhook_v1` (`/control/cron`), `platform_backup_v1` (`/control/backup`, `/control/restore`, `/control/restore-status`), `identity_login_v1`, and `action_inbox_v1` (`/control/inbox`, `/control/inbox/action`, plus event-driven real-time push over Drop host services).
- **Fix with AI Loop:** 1-click secret-redacted **Copy prompt** (with Flow & Drop MCP tool hints and embedded error bundle) + built-in OAuth 2.1 MCP endpoint (`POST /mcp`).

## Quick Start

Run the included Lead Triage demo locally on macOS, Linux, or Windows (no CGO or Node.js required — the embedded UI is pre-built in `ui/dist`):

```sh
CGO_ENABLED=0 go run ./examples/lead-triage --local
# Or: make run-example
# Open http://127.0.0.1:8080
```

To compile and run a host-native binary locally:

```sh
make build-example-local
./bin/lead-triage --local
```

### Build for PocketContext Drop (`linux/amd64`)

When preparing a static `linux/amd64` ELF binary (< 90 MiB) to upload to PocketContext Drop:

```sh
make build-example
# Rebuilds ui/dist, runs --validate and --drop-manifest natively, and outputs bin/lead-triage-linux-amd64
```

See [skills/pocketcontext-flow/SKILL.md](skills/pocketcontext-flow/SKILL.md) for the companion Agent Skill.
