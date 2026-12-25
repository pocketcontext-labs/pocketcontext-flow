package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/pocketcontext-labs/pocketcontext-flow/flow"
)

type ScoredLead struct {
	Source      string `json:"source"`
	FormSlug    string `json:"form_slug,omitempty"`
	RecordID    string `json:"record_id,omitempty"`
	Name        string `json:"name"`
	Email       string `json:"email"`
	Company     string `json:"company"`
	SeatCount   int    `json:"seat_count"`
	Message     string `json:"message,omitempty"`
	IsTest      bool   `json:"is_test,omitempty"`
	Score       int    `json:"score"`
	Tier        string `json:"tier"`
	SummaryBlob string `json:"summary_blob,omitempty"`
	DraftReply  string `json:"draft_reply"`
}

type SyncResult struct {
	Source      string `json:"source"`
	Email       string `json:"email"`
	Company     string `json:"company"`
	Action      string `json:"action"`
	Destination string `json:"destination,omitempty"`
	Approved    bool   `json:"approved"`
	Comment     string `json:"comment,omitempty"`
	CRMRecord   string `json:"crm_record,omitempty"`
	IdempKey    string `json:"idempotency_key,omitempty"`
	FinishedAt  string `json:"finished_at"`
}

func buildApp() *flow.App {
	wf := flow.NewWorkflow(
		"sites-to-hubspot",
		"Sites & Forms → HubSpot Lead Router",
		"Receives signed webhooks from PocketContext Sites or PocketContext Forms, scores inbound leads, pauses high-value deals for human approval, and syncs approved contacts to HubSpot or a custom CRM.",
	)

	scoreStep := flow.AddStep(wf, "extract_and_score", "Extract & Score Lead", func(ctx flow.StepContext, raw json.RawMessage) (ScoredLead, error) {
		in, err := flow.ParseInboundFormPayload(raw)
		if err != nil {
			return ScoredLead{}, err
		}
		email := firstString(in.SenderEmail, in.String("email", "work_email", "email_address"))
		name := firstString(in.SenderName, in.String("name", "full_name", "first_name"))
		company := firstString(in.String("company", "company_name", "organization", "org"), "Unknown Company")
		seats := in.Int("seat_count", "seats", "team_size", "employees")
		msg := firstString(in.Summary, in.String("message", "notes", "inquiry", "details"))

		if !in.IsTest && !strings.Contains(email, "@") {
			return ScoredLead{}, fmt.Errorf("missing or invalid lead email %q (source=%s)", email, in.Source)
		}

		ctx.Log("info", "Received inbound form lead", "source", in.Source, "form", in.FormSlug, "company", company, "seats", seats, "test", in.IsTest)

		score, err := flow.SubStep(ctx, "compute_score", func() (int, error) {
			s := 20
			if seats >= 50 {
				s += 50
			} else if seats >= 10 {
				s += 30
			}
			lowMsg := strings.ToLower(msg)
			if strings.Contains(lowMsg, "enterprise") || strings.Contains(lowMsg, "rollout") || strings.Contains(lowMsg, "hubspot") {
				s += 25
			}
			lowEmail := strings.ToLower(email)
			if lowEmail != "" && !strings.HasSuffix(lowEmail, "@gmail.com") && !strings.HasSuffix(lowEmail, "@yahoo.com") && !strings.HasSuffix(lowEmail, "@hotmail.com") {
				s += 15
			}
			return s, nil
		})
		if err != nil {
			return ScoredLead{}, err
		}

		minScore := ctx.SettingInt("min_score")
		if minScore <= 0 {
			minScore = 60
		}
		tier := "standard"
		if in.IsTest {
			tier = "test"
		} else if score >= minScore {
			tier = "high_value"
		}

		tone := ctx.SettingString("reply_tone")
		if tone == "" {
			tone = "warm, concise, executive-friendly"
		}
		greeting := name
		if greeting == "" {
			greeting = company + " team"
		}
		draft := fmt.Sprintf("Hi %s, thanks for reaching out from %s! We saw your %d-seat request and would love to schedule a quick walkthrough. [Tone: %s]",
			greeting, company, seats, tone)

		dossier := fmt.Sprintf("Inbound Lead Dossier\nSource: %s (%s)\nName: %s\nEmail: %s\nCompany: %s\nSeats: %d\nScore: %d (%s)\nMessage: %s\n",
			in.Source, in.FormSlug, name, email, company, seats, score, tier, msg)
		blobRef, err := ctx.BlobPut("text/plain", []byte(dossier))
		if err != nil {
			return ScoredLead{}, err
		}

		return ScoredLead{
			Source:      in.Source,
			FormSlug:    in.FormSlug,
			RecordID:    in.RecordID,
			Name:        name,
			Email:       email,
			Company:     company,
			SeatCount:   seats,
			Message:     msg,
			IsTest:      in.IsTest,
			Score:       score,
			Tier:        tier,
			SummaryBlob: blobRef,
			DraftReply:  draft,
		}, nil
	}, flow.WithDescription("Parses PocketContext Sites or Forms payloads, scores the lead, and drafts a tailored outreach message."))

	testStep := flow.AddStep(wf, "verify_test_ping", "Confirm Webhook Test", func(ctx flow.StepContext, in ScoredLead) (SyncResult, error) {
		ctx.Log("info", "Verified signed webhook test ping", "source", in.Source, "form", in.FormSlug)
		return SyncResult{
			Source:      in.Source,
			Email:       in.Email,
			Company:     in.Company,
			Action:      "test_verified",
			Destination: "none (test ping)",
			Approved:    true,
			FinishedAt:  ctx.Now().Format(time.RFC3339),
		}, nil
	}, flow.WithDescription("Completes signed test alerts cleanly without creating test contacts in your CRM."))

	syncStep := flow.AddStep(wf, "approve_and_sync", "Approve & Sync to CRM", func(ctx flow.StepContext, in ScoredLead) (SyncResult, error) {
		requireApproval := ctx.SettingBool("require_approval")
		approved := true
		comment := "Auto-approved by settings"

		if requireApproval {
			dec, err := ctx.WaitForApproval("approve_lead", flow.ApprovalRequest{
				Title:       fmt.Sprintf("Sync %s (%s) to CRM — score %d", firstString(in.Name, in.Email), in.Company, in.Score),
				Description: "Review lead details before creating the contact in HubSpot / CRM.",
				Summary: map[string]any{
					"source":      in.Source,
					"form":        in.FormSlug,
					"name":        in.Name,
					"email":       in.Email,
					"company":     in.Company,
					"seat_count":  in.SeatCount,
					"score":       in.Score,
					"message":     in.Message,
					"draft_reply": in.DraftReply,
				},
				ApproveText: "Approve & Sync",
				RejectText:  "Skip Lead",
			})
			if err != nil {
				return SyncResult{}, err
			}
			approved = dec.Approved
			comment = dec.Comment
		}

		if !approved {
			ctx.Log("info", "Lead rejected by owner", "comment", comment)
			return SyncResult{
				Source:     in.Source,
				Email:      in.Email,
				Company:    in.Company,
				Action:     "rejected_by_owner",
				Approved:   false,
				Comment:    comment,
				FinishedAt: ctx.Now().Format(time.RFC3339),
			}, nil
		}

		// Destination 1: HubSpot CRM Contacts API when HUBSPOT_TOKEN is configured in Setup.
		if hsToken, err := ctx.Secret("HUBSPOT_TOKEN"); err == nil && strings.TrimSpace(hsToken) != "" {
			recID, err := syncToHubSpot(ctx, strings.TrimSpace(hsToken), in)
			if err != nil {
				return SyncResult{}, err
			}
			ctx.Log("info", "Synced contact to HubSpot", "hubspot_contact_id", recID)
			return SyncResult{
				Source:      in.Source,
				Email:       in.Email,
				Company:     in.Company,
				Action:      "synced_to_hubspot",
				Destination: "hubspot",
				Approved:    true,
				Comment:     comment,
				CRMRecord:   recID,
				IdempKey:    ctx.IdempotencyKey(),
				FinishedAt:  ctx.Now().Format(time.RFC3339),
			}, nil
		}

		// Destination 2: Custom CRM webhook URL when configured in Settings.
		if crmURL := strings.TrimSpace(ctx.SettingString("crm_webhook_url")); crmURL != "" {
			payload, _ := json.Marshal(map[string]any{
				"idempotency_key": ctx.IdempotencyKey(),
				"source":          in.Source,
				"form":            in.FormSlug,
				"name":            in.Name,
				"email":           in.Email,
				"company":         in.Company,
				"seat_count":      in.SeatCount,
				"score":           in.Score,
				"message":         in.Message,
				"draft_reply":     in.DraftReply,
			})
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, crmURL, bytes.NewReader(payload))
			if err != nil {
				return SyncResult{}, err
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", ctx.IdempotencyKey())
			if apiKey, err := ctx.Secret("CRM_API_KEY"); err == nil && strings.TrimSpace(apiKey) != "" {
				req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
			}
			res, err := ctx.HTTPClient().Do(req)
			if err != nil {
				return SyncResult{}, err
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
			res.Body.Close()
			if res.StatusCode >= 300 {
				return SyncResult{}, fmt.Errorf("CRM webhook returned HTTP %d", res.StatusCode)
			}
			crmRecord := "crm_synced_" + shortIdempSuffix(ctx.IdempotencyKey())
			ctx.Log("info", "Synced lead to custom CRM webhook", "crm_record", crmRecord)
			return SyncResult{
				Source:      in.Source,
				Email:       in.Email,
				Company:     in.Company,
				Action:      "synced_to_crm",
				Destination: "custom_webhook",
				Approved:    true,
				Comment:     comment,
				CRMRecord:   crmRecord,
				IdempKey:    ctx.IdempotencyKey(),
				FinishedAt:  ctx.Now().Format(time.RFC3339),
			}, nil
		}

		// Destination 3: Safe simulation mode when neither HubSpot nor CRM URL is configured yet.
		crmRecord := "crm_sim_" + shortIdempSuffix(ctx.IdempotencyKey())
		ctx.Log("info", "Simulated CRM sync (configure HUBSPOT_TOKEN in Setup or CRM URL in Settings for live sync)", "crm_record", crmRecord)
		return SyncResult{
			Source:      in.Source,
			Email:       in.Email,
			Company:     in.Company,
			Action:      "synced_simulated",
			Destination: "simulated",
			Approved:    true,
			Comment:     comment,
			CRMRecord:   crmRecord,
			IdempKey:    ctx.IdempotencyKey(),
			FinishedAt:  ctx.Now().Format(time.RFC3339),
		}, nil
	}, flow.WithSideEffect(), flow.WithRetry(2, time.Second), flow.WithDescription("Pauses for human approval, then creates or updates the contact in HubSpot or your CRM."))

	archiveStep := flow.AddStep(wf, "archive_lead", "Archive Standard Lead", func(ctx flow.StepContext, in ScoredLead) (SyncResult, error) {
		ctx.Log("info", "Lead below threshold; archived for nurture", "score", in.Score, "email", in.Email)
		return SyncResult{
			Source:     in.Source,
			Email:      in.Email,
			Company:    in.Company,
			Action:     "archived_standard",
			Approved:   false,
			FinishedAt: ctx.Now().Format(time.RFC3339),
		}, nil
	}, flow.WithDescription("Archives leads below the high-value score threshold."))

	flow.ConnectWhen(wf, scoreStep, testStep, "Test Ping", func(out ScoredLead) bool {
		return out.Tier == "test"
	})
	flow.ConnectWhen(wf, scoreStep, syncStep, "High Value", func(out ScoredLead) bool {
		return out.Tier == "high_value"
	})
	flow.ConnectWhen(wf, scoreStep, archiveStep, "Standard", func(out ScoredLead) bool {
		return out.Tier == "standard"
	})

	app := flow.NewApp(flow.AppConfig{
		Slug:        "sites-to-hubspot",
		Name:        "Sites & Forms → HubSpot",
		Version:     "0.1.0",
		Description: "Score leads from PocketContext Sites or Forms, approve high-value deals, and sync to HubSpot or any CRM.",
	}, wf)

	app.AddManualTrigger(flow.ManualTrigger{
		Label:       "Test with a Sample Lead",
		Description: "Run a simulated Sites submission, Forms response, or direct lead payload immediately.",
		ExampleJSON: `{
  "event": "form.submission",
  "site": "launch.pocketcontext.com",
  "form": "leads",
  "submission": {
    "id": "sub_demo_1",
    "form_slug": "leads",
    "sender_name": "Elena Rossi",
    "sender_email": "elena@northstar.io",
    "summary": "Looking for an enterprise rollout next month.",
    "payload": {
      "company": "Northstar Labs",
      "seat_count": 80,
      "message": "Looking for an enterprise rollout next month."
    }
  }
}`,
		Examples: []flow.ManualExample{
			{
				Label:       "Sites High-Value Lead",
				Description: "PocketContext Sites form.submission envelope (scores 110 → pauses for approval → syncs to CRM).",
				InputJSON: `{
  "event": "form.submission",
  "site": "launch.pocketcontext.com",
  "form": "leads",
  "submission": {
    "id": "sub_demo_1",
    "form_slug": "leads",
    "sender_name": "Elena Rossi",
    "sender_email": "elena@northstar.io",
    "summary": "Looking for an enterprise rollout next month.",
    "payload": {
      "company": "Northstar Labs",
      "seat_count": 80,
      "message": "Looking for an enterprise rollout next month."
    }
  }
}`,
			},
			{
				Label:       "Forms High-Value Response",
				Description: "PocketContext Forms form.response envelope (scores 90 → pauses for approval → syncs to CRM).",
				InputJSON: `{
  "event": "form.response",
  "form": {"id": "frm_demo", "slug": "demo-request", "title": "Demo Request"},
  "response": {
    "id": "resp_demo_1",
    "status": "completed",
    "payload": {
      "full_name": "Marco Bianchi",
      "work_email": "marco@acme.io",
      "company": "Acme Srl",
      "seat_count": 40,
      "message": "Interested in HubSpot sync"
    }
  }
}`,
			},
			{
				Label:       "Standard Lead",
				Description: "Scores 20 (< 60 threshold) → skips approval and routes to Archive Standard Lead.",
				InputJSON: `{
  "name": "Mario",
  "email": "mario@gmail.com",
  "company": "Small Studio",
  "seat_count": 3,
  "message": "Just browsing pricing"
}`,
			},
		},
	})

	app.AddWebhook(flow.WebhookTrigger{
		ID:          "pocketcontext-lead",
		Path:        "lead",
		Label:       "Sites & Forms Webhook",
		Description: "Paste this URL into PocketContext Sites (Connect → Notifications) or PocketContext Forms (Settings → Webhook notifications). Signed with X-PocketContext-Signature: sha256=…",
		SecretName:  "WEBHOOK_SECRET",
		Verifier:    flow.VerifyPocketContextWebhook(),
		ExampleJSON: `{"event":"form.submission","site":"demo.example.com","form":"leads","submission":{"id":"sub_1","sender_name":"Elena Rossi","sender_email":"elena@northstar.io","summary":"Enterprise rollout","payload":{"company":"Northstar Labs","seat_count":80}}}`,
	})

	app.DefineSecret(flow.SecretSpec{
		Name:        "WEBHOOK_SECRET",
		Label:       "Webhook Signing Secret",
		Description: "Shared HMAC-SHA256 secret configured on your PocketContext Sites or Forms webhook. Click Generate to create, save, and copy it without showing plaintext.",
		Placeholder: "whsec_…",
		Required:    false,
		TestFunc: func(_ context.Context, value string) error {
			if len(value) < 8 {
				return errors.New("signing secret should be at least 8 characters")
			}
			return nil
		},
	})

	app.DefineSecret(flow.SecretSpec{
		Name:        "HUBSPOT_TOKEN",
		Label:       "HubSpot Private App Token (optional)",
		Description: "When configured, approved leads are created/updated in HubSpot CRM (requires crm.objects.contacts.write scope).",
		Placeholder: "pat-eu1-… or pat-na1-…",
		HelpURL:     "https://developers.hubspot.com/docs/guides/apps/private-apps/overview",
		Required:    false,
		TestFunc: func(ctx context.Context, value string) error {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.hubapi.com/crm/v3/objects/contacts?limit=1", nil)
			if err != nil {
				return err
			}
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(value))
			res, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
			if err != nil {
				return err
			}
			defer res.Body.Close()
			if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
				return fmt.Errorf("HubSpot rejected token (HTTP %d) — check crm.objects.contacts scopes", res.StatusCode)
			}
			if res.StatusCode >= 300 {
				return fmt.Errorf("HubSpot returned HTTP %d", res.StatusCode)
			}
			return nil
		},
	})

	app.DefineSecret(flow.SecretSpec{
		Name:        "CRM_API_KEY",
		Label:       "Custom CRM Bearer Token (optional)",
		Description: "Optional Bearer token sent when using a Custom CRM Destination URL instead of HubSpot.",
		Placeholder: "sk_live_…",
		Required:    false,
	})

	app.DefineSetting(flow.SettingSpec{
		Name:        "min_score",
		Label:       "High-Value Score Threshold",
		Description: "Leads scoring at or above this threshold route to Approval & CRM Sync.",
		Kind:        flow.SettingNumber,
		Default:     60,
	})
	app.DefineSetting(flow.SettingSpec{
		Name:        "require_approval",
		Label:       "Require Human Approval",
		Description: "Pause high-value leads in Approvals before pushing to HubSpot / CRM.",
		Kind:        flow.SettingBool,
		Default:     true,
	})
	app.DefineSetting(flow.SettingSpec{
		Name:        "reply_tone",
		Label:       "Outreach Draft Tone",
		Description: "Editable live without redeploying.",
		Kind:        flow.SettingTextarea,
		Default:     "warm, concise, executive-friendly",
	})
	app.DefineSetting(flow.SettingSpec{
		Name:        "crm_webhook_url",
		Label:       "Custom CRM Destination URL (optional)",
		Description: "Used when HUBSPOT_TOKEN is not set. Leave both empty to run in safe simulation mode.",
		Kind:        flow.SettingText,
		Default:     "",
	})

	return app
}

func syncToHubSpot(ctx flow.StepContext, token string, in ScoredLead) (string, error) {
	firstName, lastName := splitName(in.Name)
	props := map[string]any{
		"email":     in.Email,
		"company":   in.Company,
		"firstname": firstName,
		"lastname":  lastName,
	}
	body, _ := json.Marshal(map[string]any{"properties": props})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.hubapi.com/crm/v3/objects/contacts", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	res, err := ctx.HTTPClient().Do(req)
	if err != nil {
		return "", err
	}
	rawResp, _ := io.ReadAll(io.LimitReader(res.Body, 16<<10))
	res.Body.Close()

	if res.StatusCode == http.StatusConflict {
		// Contact already exists — treat as idempotent success and return existing ID if present.
		return "hubspot_existing:" + in.Email, nil
	}
	if res.StatusCode >= 300 {
		return "", fmt.Errorf("HubSpot create contact failed (HTTP %d): %s", res.StatusCode, strings.TrimSpace(string(rawResp)))
	}
	var created struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rawResp, &created)
	if created.ID != "" {
		return "hubspot_" + created.ID, nil
	}
	return "hubspot_synced_" + shortIdempSuffix(ctx.IdempotencyKey()), nil
}

func splitName(full string) (string, string) {
	parts := strings.Fields(strings.TrimSpace(full))
	if len(parts) == 0 {
		return "", ""
	}
	if len(parts) == 1 {
		return parts[0], ""
	}
	return parts[0], strings.Join(parts[1:], " ")
}

func firstString(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func shortIdempSuffix(key string) string {
	s := strings.TrimPrefix(strings.TrimSpace(key), "flow_")
	if len(s) > 8 {
		return s[:8]
	}
	if s == "" {
		return "unknown"
	}
	return s
}

func main() {
	if err := buildApp().RunCLI(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}
