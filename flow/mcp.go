package flow

import (
	"encoding/json"
	"net/http"
)

// handleMCP implements a minimal, read-only Streamable HTTP MCP (JSON-RPC 2.0) endpoint
// so coding agents (Claude Code, Codex, Antigravity) can inspect failing runs and pull
// sanitized fixtures without ever accessing raw secrets.
func (s *httpServer) handleMCP(w http.ResponseWriter, r *http.Request) {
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
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&rpc); err != nil {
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
			"tools": []map[string]any{
				{
					"name":        "flow_overview",
					"description": "Return workflow graph topology, setup readiness (never secret values), and current settings.",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
				},
				{
					"name":        "flow_list_runs",
					"description": "List recent workflow runs, optionally filtered by status (failed, needs_attention, completed, waiting_approval, waiting_timer).",
					"inputSchema": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"status": map[string]any{"type": "string"},
							"limit":  map[string]any{"type": "integer"},
						},
					},
				},
				{
					"name":        "flow_error_bundle",
					"description": "Export a secret-redacted debugging bundle (failing step input fixture, error, logs, graph version) to write a local regression test.",
					"inputSchema": map[string]any{
						"type":       "object",
						"properties": map[string]any{"run_id": map[string]any{"type": "string"}},
						"required":   []string{"run_id"},
					},
				},
			},
		})
	case "tools/call":
		var call struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(rpc.Params, &call); err != nil {
			fail(-32602, "invalid tool call params")
			return
		}
		var out any
		var err error
		switch call.Name {
		case "flow_overview":
			out = map[string]any{
				"app":           s.app.Slug,
				"version":       s.app.Version,
				"graph_version": s.app.Workflow.GraphVersion(),
				"workflow":      s.app.Workflow,
				"secrets":       s.buildSecretsView(),
				"settings":      s.buildSettingsView(),
			}
		case "flow_list_runs":
			status, _ := call.Arguments["status"].(string)
			limit := 20
			if f, ok := call.Arguments["limit"].(float64); ok && f > 0 {
				limit = int(f)
			}
			runs, rerr := s.eng.store.ListRuns(limit, status)
			if rerr != nil {
				err = rerr
			} else {
				out = map[string]any{"runs": runs}
			}
		case "flow_error_bundle":
			runID, _ := call.Arguments["run_id"].(string)
			out, err = s.buildAIBundle(runID)
		default:
			fail(-32601, "unknown tool: "+call.Name)
			return
		}
		if err != nil {
			reply(map[string]any{
				"isError": true,
				"content": []map[string]any{{"type": "text", "text": err.Error()}},
			})
			return
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		reply(map[string]any{
			"content": []map[string]any{{"type": "text", "text": string(b)}},
		})
	default:
		fail(-32601, "method not found: "+rpc.Method)
	}
}
