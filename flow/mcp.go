package flow

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// handleMCP implements a Streamable HTTP MCP (JSON-RPC 2.0) endpoint with full
// UI / HTTP API / MCP parity for the authenticated owner.
// Write-only credentials (secrets) remain strictly unreadable in all reads,
// logs, and error bundles while still configurable, testable, and removable
// via dedicated write tools.
func (s *httpServer) handleMCP(w http.ResponseWriter, r *http.Request, email string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "MCP accepts POST")
		return
	}
	var rpc struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      any             `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&rpc); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32700, "message": "parse error"},
		})
		return
	}

	reply := func(result any) {
		writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": rpc.ID, "result": result})
	}
	fail := func(code int, msg string) {
		writeJSON(w, http.StatusOK, map[string]any{
			"jsonrpc": "2.0", "id": rpc.ID, "error": map[string]any{"code": code, "message": msg},
		})
	}

	switch rpc.Method {
	case "initialize":
		reply(map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "pocketcontext-flow-" + s.app.Slug, "version": s.app.Version},
		})
	case "notifications/initialized":
		w.WriteHeader(http.StatusAccepted)
	case "tools/list":
		reply(map[string]any{
			"tools": mcpToolDefinitions(),
		})
	case "tools/call":
		var call struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(rpc.Params, &call); err != nil {
			fail(-32602, "invalid tool call params")
			return
		}
		out, unknown, err := s.dispatchMCPTool(r.Context(), r, email, call.Name, call.Arguments)
		if unknown {
			fail(-32601, "unknown tool: "+call.Name)
			return
		}
		if err != nil {
			reply(map[string]any{
				"isError": true,
				"content": []map[string]any{{"type": "text", "text": s.eng.RedactText(err.Error())}},
			})
			return
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		reply(map[string]any{
			"content": []map[string]any{{"type": "text", "text": s.eng.RedactText(string(b))}},
		})
	default:
		fail(-32601, "method not found: "+rpc.Method)
	}
}

func mcpToolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "flow_overview",
			"description": "Return full app overview: workflow graph topology, manual presets, webhooks, schedules, OAuth2 status, setup readiness (write-only secret status, never values), and current settings.",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			"name":        "flow_list_runs",
			"description": "List recent workflow runs, optionally filtered by status (completed, running, queued, waiting_approval, waiting_timer, failed, needs_attention, cancelled).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"status": map[string]any{"type": "string"},
					"limit":  map[string]any{"type": "integer"},
				},
			},
		},
		{
			"name":        "flow_get_run",
			"description": "Inspect a single run in full detail: run metadata, step runs, checkpointed sub-steps, logs (secrets redacted), and approvals.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"run_id": map[string]any{"type": "string"}},
				"required":   []string{"run_id"},
			},
		},
		{
			"name":        "flow_error_bundle",
			"description": "Export a secret-redacted debugging bundle (failing step input fixture, error, logs, graph version) to reproduce locally and write a regression test.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"run_id": map[string]any{"type": "string"}},
				"required":   []string{"run_id"},
			},
		},
		{
			"name":        "flow_start_run",
			"description": "Trigger a new workflow run immediately (equivalent to Run Now in the UI) with optional JSON input.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"input": map[string]any{"description": "JSON object passed to the workflow entry step (defaults to {})."},
				},
			},
		},
		{
			"name":        "flow_replay_run",
			"description": "Partial replay: start a new run from a specific step while reusing earlier completed steps without duplicating side effects.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"run_id":         map[string]any{"type": "string"},
					"step_id":        map[string]any{"type": "string", "description": "Step to resume from (defaults to entry step)."},
					"override_input": map[string]any{"description": "Optional replacement JSON input for the replayed step."},
				},
				"required": []string{"run_id"},
			},
		},
		{
			"name":        "flow_cancel_run",
			"description": "Cancel an in-progress or waiting workflow run.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"run_id": map[string]any{"type": "string"}},
				"required":   []string{"run_id"},
			},
		},
		{
			"name":        "flow_list_approvals",
			"description": "List human-in-the-loop approval items, optionally filtered by status (pending, approved, rejected).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"status": map[string]any{"type": "string"},
				},
			},
		},
		{
			"name":        "flow_decide_approval",
			"description": "Approve or reject a pending human-in-the-loop approval item and resume the waiting workflow run.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"approval_id": map[string]any{"type": "string"},
					"approved":    map[string]any{"type": "boolean"},
					"comment":     map[string]any{"type": "string"},
					"edited":      map[string]any{"description": "Optional edited payload passed back to the waiting step."},
				},
				"required": []string{"approval_id", "approved"},
			},
		},
		{
			"name":        "flow_update_settings",
			"description": "Update one or more declared workflow settings live without redeploying.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"settings": map[string]any{
						"type":        "object",
						"description": "Map of setting name to new value.",
					},
				},
				"required": []string{"settings"},
			},
		},
		{
			"name":        "flow_set_secret",
			"description": "Set or rotate a declared write-only secret (encrypted in the private volume; never returned in reads).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":  map[string]any{"type": "string"},
					"value": map[string]any{"type": "string"},
				},
				"required": []string{"name", "value"},
			},
		},
		{
			"name":        "flow_test_secret",
			"description": "Run the connection/validation test for a configured write-only secret without exposing its value.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"name": map[string]any{"type": "string"}},
				"required":   []string{"name"},
			},
		},
		{
			"name":        "flow_delete_secret",
			"description": "Delete a stored write-only secret.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"name": map[string]any{"type": "string"}},
				"required":   []string{"name"},
			},
		},
		{
			"name":        "flow_disconnect_oauth",
			"description": "Disconnect a configured OAuth2 account by provider ID.",
			"inputSchema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"provider_id": map[string]any{"type": "string"}},
				"required":   []string{"provider_id"},
			},
		},
	}
}

func (s *httpServer) dispatchMCPTool(ctx context.Context, r *http.Request, email, name string, rawArgs json.RawMessage) (any, bool, error) {
	if len(rawArgs) == 0 {
		rawArgs = json.RawMessage("{}")
	}

	switch name {
	case "flow_overview":
		origin := s.auth.origin
		if s.local {
			origin = "http://" + r.Host
		}
		secretsStatus := s.buildSecretsView()
		requiredTotal, requiredReady := 0, 0
		for _, sc := range secretsStatus {
			if sc["required"].(bool) {
				requiredTotal++
				if sc["configured"].(bool) {
					requiredReady++
				}
			}
		}
		oauthViews := make([]map[string]any, 0, len(s.app.OAuth2Providers))
		for _, op := range s.app.OAuth2Providers {
			connected, exp := s.eng.oauth.Status(op.ID)
			oauthViews = append(oauthViews, map[string]any{
				"id":          op.ID,
				"label":       op.Label,
				"description": op.Description,
				"scopes":      op.Scopes,
				"connected":   connected,
				"expires_at":  exp,
			})
		}
		webhooks := make([]map[string]any, 0, len(s.app.Webhooks))
		for _, wh := range s.app.Webhooks {
			webhooks = append(webhooks, map[string]any{
				"id":           wh.ID,
				"path":         wh.Path,
				"url":          origin + "/hooks/" + strings.TrimPrefix(wh.Path, "/"),
				"label":        wh.Label,
				"description":  wh.Description,
				"secret_name":  wh.SecretName,
				"example_json": wh.ExampleJSON,
			})
		}
		crons := make([]map[string]any, 0, len(s.app.Crons))
		for _, c := range s.app.Crons {
			crons = append(crons, map[string]any{
				"id":          c.ID,
				"expr":        c.Expr,
				"timezone":    c.Timezone,
				"label":       c.Label,
				"description": c.Description,
			})
		}
		return map[string]any{
			"app":           s.app.Slug,
			"name":          s.app.Name,
			"version":       s.app.Version,
			"description":   s.app.Description,
			"graph_version": s.app.Workflow.GraphVersion(),
			"workflow":      s.app.Workflow,
			"manual":        s.app.Manual,
			"webhooks":      webhooks,
			"crons":         crons,
			"oauth2":        oauthViews,
			"secrets":       secretsStatus,
			"settings":      s.buildSettingsView(),
			"setup_summary": map[string]any{
				"required_total": requiredTotal,
				"required_ready": requiredReady,
				"complete":       requiredReady >= requiredTotal,
			},
		}, false, nil

	case "flow_list_runs":
		var args struct {
			Status string `json:"status"`
			Limit  int    `json:"limit"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, false, fmt.Errorf("invalid arguments: %w", err)
		}
		limit := args.Limit
		if limit <= 0 {
			limit = 20
		}
		if limit > 200 {
			limit = 200
		}
		runs, err := s.eng.store.ListRuns(limit, args.Status)
		if err != nil {
			return nil, false, err
		}
		return map[string]any{"runs": runs}, false, nil

	case "flow_get_run":
		var args struct {
			RunID string `json:"run_id"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.RunID) == "" {
			return nil, false, fmt.Errorf("run_id is required")
		}
		run, err := s.eng.store.GetRun(args.RunID)
		if err != nil || run == nil {
			return nil, false, fmt.Errorf("run %q not found", args.RunID)
		}
		steps, _ := s.eng.store.ListStepRuns(args.RunID)
		substeps, _ := s.eng.store.ListSubSteps(args.RunID)
		logs, _ := s.eng.store.ListLogs(args.RunID)
		allAppr, _ := s.eng.store.ListApprovals("")
		var runAppr []any
		for _, a := range allAppr {
			if a.RunID == args.RunID {
				runAppr = append(runAppr, a)
			}
		}
		redactedLogs := make([]map[string]any, 0, len(logs))
		for _, l := range logs {
			redactedLogs = append(redactedLogs, map[string]any{
				"id":         l.ID,
				"step_id":    l.StepID,
				"level":      l.Level,
				"message":    s.eng.RedactText(l.Message),
				"created_at": l.CreatedAt,
			})
		}
		redactedSteps := make([]map[string]any, 0, len(steps))
		for _, sr := range steps {
			entry := map[string]any{
				"step_id":     sr.StepID,
				"status":      sr.Status,
				"attempt":     sr.Attempt,
				"error":       s.eng.RedactText(sr.Error),
				"started_at":  sr.StartedAt,
				"finished_at": sr.FinishedAt,
			}
			if len(sr.Input) > 0 {
				entry["input"] = json.RawMessage(s.eng.RedactText(string(sr.Input)))
			}
			if len(sr.Output) > 0 {
				entry["output"] = json.RawMessage(s.eng.RedactText(string(sr.Output)))
			}
			redactedSteps = append(redactedSteps, entry)
		}
		runCopy := *run
		runCopy.Error = s.eng.RedactText(runCopy.Error)
		if len(runCopy.Input) > 0 {
			runCopy.Input = json.RawMessage(s.eng.RedactText(string(runCopy.Input)))
		}
		if len(runCopy.Output) > 0 {
			runCopy.Output = json.RawMessage(s.eng.RedactText(string(runCopy.Output)))
		}
		return map[string]any{
			"run":       runCopy,
			"steps":     redactedSteps,
			"substeps":  substeps,
			"logs":      redactedLogs,
			"approvals": runAppr,
		}, false, nil

	case "flow_error_bundle":
		var args struct {
			RunID string `json:"run_id"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.RunID) == "" {
			return nil, false, fmt.Errorf("run_id is required")
		}
		out, err := s.buildAIBundle(args.RunID)
		return out, false, err

	case "flow_start_run":
		var args struct {
			Input json.RawMessage `json:"input"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, false, fmt.Errorf("invalid arguments: %w", err)
		}
		in := args.Input
		if len(strings.TrimSpace(string(in))) == 0 {
			in = json.RawMessage("{}")
		}
		run, err := s.eng.StartRun("manual", "mcp", in)
		if err != nil {
			return nil, false, err
		}
		return map[string]any{"run": run}, false, nil

	case "flow_replay_run":
		var args struct {
			RunID         string          `json:"run_id"`
			StepID        string          `json:"step_id"`
			OverrideInput json.RawMessage `json:"override_input"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.RunID) == "" {
			return nil, false, fmt.Errorf("run_id is required")
		}
		stepID := strings.TrimSpace(args.StepID)
		if stepID == "" {
			stepID = s.app.Workflow.EntryStepID
		}
		fork, err := s.eng.ReplayFromStep(args.RunID, stepID, args.OverrideInput, false)
		if err != nil {
			return nil, false, err
		}
		return map[string]any{"run": fork}, false, nil

	case "flow_cancel_run":
		var args struct {
			RunID string `json:"run_id"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.RunID) == "" {
			return nil, false, fmt.Errorf("run_id is required")
		}
		run, err := s.eng.store.GetRun(args.RunID)
		if err != nil || run == nil {
			return nil, false, fmt.Errorf("run %q not found", args.RunID)
		}
		if err := s.eng.store.UpdateRun(args.RunID, "cancelled", "", "cancelled via mcp", nil, s.eng.clock.Now(), true); err != nil {
			return nil, false, err
		}
		s.eng.broadcast("run.updated", args.RunID)
		return map[string]any{"ok": true, "run_id": args.RunID}, false, nil

	case "flow_list_approvals":
		var args struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, false, fmt.Errorf("invalid arguments: %w", err)
		}
		list, err := s.eng.store.ListApprovals(args.Status)
		if err != nil {
			return nil, false, err
		}
		return map[string]any{"approvals": list}, false, nil

	case "flow_decide_approval":
		var args struct {
			ApprovalID string          `json:"approval_id"`
			Approved   *bool           `json:"approved"`
			Comment    string          `json:"comment"`
			Edited     json.RawMessage `json:"edited"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, false, fmt.Errorf("invalid arguments: %w", err)
		}
		if strings.TrimSpace(args.ApprovalID) == "" || args.Approved == nil {
			return nil, false, fmt.Errorf("approval_id and approved are required")
		}
		actor := email
		if actor == "" {
			actor = "mcp"
		}
		ap, err := s.eng.ResolveApproval(args.ApprovalID, *args.Approved, args.Comment, actor, args.Edited, false)
		if err != nil {
			return nil, false, err
		}
		return map[string]any{"approval": ap}, false, nil

	case "flow_update_settings":
		var args struct {
			Settings map[string]json.RawMessage `json:"settings"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || len(args.Settings) == 0 {
			return nil, false, fmt.Errorf("settings object is required")
		}
		allowed := make(map[string]bool, len(s.app.Settings))
		for _, spec := range s.app.Settings {
			allowed[spec.Name] = true
		}
		now := s.eng.clock.Now()
		updated := make([]string, 0, len(args.Settings))
		for k, v := range args.Settings {
			if !allowed[k] {
				return nil, false, fmt.Errorf("unknown setting %q", k)
			}
			if err := s.eng.store.PutSetting(k, v, now); err != nil {
				return nil, false, err
			}
			updated = append(updated, k)
		}
		return map[string]any{
			"ok":       true,
			"updated":  updated,
			"settings": s.buildSettingsView(),
		}, false, nil

	case "flow_set_secret":
		var args struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.Name) == "" {
			return nil, false, fmt.Errorf("name and value are required")
		}
		if s.findSecretSpec(args.Name) == nil {
			return nil, false, fmt.Errorf("unknown secret %q", args.Name)
		}
		hint, err := s.eng.vault.SetSecret(args.Name, args.Value, s.eng.clock.Now())
		if err != nil {
			return nil, false, err
		}
		return map[string]any{"ok": true, "name": args.Name, "hint": hint}, false, nil

	case "flow_test_secret":
		var args struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.Name) == "" {
			return nil, false, fmt.Errorf("name is required")
		}
		spec := s.findSecretSpec(args.Name)
		if spec == nil {
			return nil, false, fmt.Errorf("unknown secret %q", args.Name)
		}
		if spec.TestFunc == nil {
			return nil, false, fmt.Errorf("no connection test defined for secret %q", args.Name)
		}
		val, err := s.eng.vault.GetSecret(args.Name)
		if err != nil {
			return nil, false, err
		}
		tctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		if err := spec.TestFunc(tctx, val); err != nil {
			return map[string]any{"ok": false, "error": s.eng.RedactText(err.Error())}, false, nil
		}
		return map[string]any{"ok": true, "message": "Connection succeeded!"}, false, nil

	case "flow_delete_secret":
		var args struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.Name) == "" {
			return nil, false, fmt.Errorf("name is required")
		}
		if s.findSecretSpec(args.Name) == nil {
			return nil, false, fmt.Errorf("unknown secret %q", args.Name)
		}
		if err := s.eng.vault.DeleteSecret(args.Name); err != nil {
			return nil, false, err
		}
		return map[string]any{"ok": true, "name": args.Name}, false, nil

	case "flow_disconnect_oauth":
		var args struct {
			ProviderID string `json:"provider_id"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.ProviderID) == "" {
			return nil, false, fmt.Errorf("provider_id is required")
		}
		if err := s.eng.oauth.Disconnect(args.ProviderID); err != nil {
			return nil, false, err
		}
		return map[string]any{"ok": true, "provider_id": args.ProviderID}, false, nil

	default:
		return nil, true, nil
	}
}

func (s *httpServer) findSecretSpec(name string) *SecretSpec {
	for i := range s.app.Secrets {
		if s.app.Secrets[i].Name == name {
			return &s.app.Secrets[i]
		}
	}
	return nil
}
