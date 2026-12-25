---
name: pocketcontext-flow
description: Build, test locally, and deploy single-binary Go + SQLite automations ("Workflow-as-a-Binary") with PocketContext Flow and PocketContext Drop.
---

# PocketContext Flow — Agent Skill

Build clean, deterministic, single-binary workflows in Go that non-technical users can run locally (`--local`) and deploy to **PocketContext Drop** with built-in auth, in-app secret setup, Human-in-the-Loop approvals, and visual inspection.

## 1. Architecture Rules (Non-Negotiable)

- **1 binary = 1 workflow.** Keep the product dead-simple for non-technical users.
- **Zero CGO (`CGO_ENABLED=0`).** Always cross-compile with `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w"`. Never import CGO libraries.
- **Secrets belong inside the app UI (`app.DefineSecret`), never in env vars or hardcoded.** Provide a clear `Label`, `Description`, and `TestFunc` whenever possible.
- **Editable copy/prompts/thresholds belong in `app.DefineSetting`.** Users should never need to recompile just to tweak a prompt, email template, or threshold.
- **External API calls & Connectors:**
  - Always use `ctx.HTTPClient()` (timeout-safe + secret-redacted logging) or `ctx.OAuthClient(id)`.
  - Always pass `ctx.IdempotencyKey()` on external mutations (`POST`/`PUT`/`PATCH`) and mark mutating steps with `flow.WithSideEffect()`.
  - Wrap loops, LLM calls, or multi-API fetches inside `flow.SubStep(ctx, "key", fn)` so retries/resumes after `ctx.Sleep` or `ctx.WaitForApproval` never duplicate work.
  - Never hand-roll OAuth2 flows; declare `app.DefineOAuth2(...)` and use `ctx.OAuthClient(...)`.

## 2. Standard Project Layout

```text
my-workflow/
├── go.mod
├── main.go               # Workflow DAG, steps, triggers, secrets, settings, main() -> app.RunCLI(os.Args[1:])
├── main_test.go          # Deterministic flowtest unit + upgrade tests
└── testdata/fixtures/    # Real sanitized JSON fixtures captured from failing runs
```

## 3. Mandatory Pre-Deploy Verification Gate

Before delivering or uploading to Drop, ALWAYS run:

1. **Deterministic tests (zero-CGO + race detector):**
   ```sh
   CGO_ENABLED=0 go test -v ./...
   go test -race ./...
   ```
2. **Manifest & DAG validation (host-native):**
   ```sh
   CGO_ENABLED=0 go run . --validate
   CGO_ENABLED=0 go run . --drop-manifest
   ```
3. **Static Linux/amd64 build (< 90 MiB):**
   ```sh
   CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/workflow-linux-amd64 .
   ls -lh bin/workflow-linux-amd64
   file bin/workflow-linux-amd64
   ```
4. **Local smoke run (host-native — works on macOS, Linux, and Windows):**
   ```sh
   CGO_ENABLED=0 go run . --local --addr 127.0.0.1:8080
   ```
   Do not execute `bin/workflow-linux-amd64` directly on macOS, Windows, or ARM hosts — that artifact is cross-compiled for PocketContext Drop's `linux/amd64` microVMs.
   Open `http://127.0.0.1:8080`, configure any keys in **Setup**, and click **Run Now**.

## 4. Deploy to PocketContext Drop

Using Drop MCP (`drop_write`) or CLI:
1. Request a one-time upload link (`builder.build_upload` for a new app, or `builder.upload_link` for an update).
2. Upload the static binary: `curl -fT bin/workflow-linux-amd64 '<upload_url>'`.
3. Create or deploy the app (`builder.build_create` / `builder.deploy`).
4. Tell the user to open their Drop HTTPS URL, sign in with their 6-digit email code, and complete the **Setup** checklist inside the app.
5. If the workflow uses `AddCron(...)` or long `ctx.Sleep(...)` waits, optionally create a Drop `schedule.create` pointing to the cron job ID (or `job: "tick"` every 5 minutes to wake sleeping timers).

## 5. Closed-Loop Debugging ("Fix with AI")

When a user pastes an Error Bundle from the **Fix with AI** tab (or connects you to `POST <origin>/mcp` via `flow_error_bundle`):
1. Save the bundle's `failed_step.input` JSON into `testdata/fixtures/<run_id>.json`.
2. Add a reproducing `flowtest` test in `main_test.go` that fails before the fix.
3. Fix the Go step handler, verify `go test -race ./...` passes, rebuild the static binary, and redeploy.
