package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/pocketcontext-labs/pocketcontext-flow/flow"
)

type LeadInput struct {
	Email      string `json:"email" desc:"Lead email address"`
	Company    string `json:"company" desc:"Company name"`
	SeatCount  int    `json:"seat_count" desc:"Estimated team size"`
	Message    string `json:"message,omitempty" desc:"Inbound inquiry note"`
	BudgetHint string `json:"budget_hint,omitempty"`
}

type ScoredLead struct {
	Email       string `json:"email"`
	Company     string `json:"company"`
	SeatCount   int    `json:"seat_count"`
	Score       int    `json:"score"`
	Tier        string `json:"tier"`
	SummaryBlob string `json:"summary_blob,omitempty"`
	DraftReply  string `json:"draft_reply"`
}

type TriageResult struct {
	Email      string `json:"email"`
	Company    string `json:"company"`
	Action     string `json:"action"`
	Approved   bool   `json:"approved"`
	Comment    string `json:"comment,omitempty"`
	CRMRecord  string `json:"crm_record,omitempty"`
	IdempKey   string `json:"idempotency_key,omitempty"`
	FinishedAt string `json:"finished_at"`
}

func buildApp() *flow.App {
	wf := flow.NewWorkflow(
		"lead-triage",
		"Inbound Lead Triage & Approval",
		"Scores inbound leads, requests human approval for high-value deals, and syncs approved leads to your CRM.",
	)

	scoreStep := flow.AddStep(wf, "score_lead", "Score & Draft Reply", func(ctx flow.StepContext, in LeadInput) (ScoredLead, error) {
		if !strings.Contains(in.Email, "@") {
			return ScoredLead{}, fmt.Errorf("invalid lead email %q", in.Email)
		}
		ctx.Log("info", "Scoring incoming lead", "company", in.Company, "seats", in.SeatCount)

		// Checkpointed sub-step: deterministic score calculation.
		score, err := flow.SubStep(ctx, "compute_score", func() (int, error) {
			s := 20
			if in.SeatCount >= 50 {
				s += 50
			} else if in.SeatCount >= 10 {
				s += 30
			}
			if strings.Contains(strings.ToLower(in.Message), "enterprise") || strings.Contains(strings.ToLower(in.BudgetHint), "high") {
				s += 25
			}
			if !strings.HasSuffix(strings.ToLower(in.Email), "@gmail.com") {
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
		if score >= minScore {
			tier = "high_value"
		}

		tone := ctx.SettingString("reply_tone")
		if tone == "" {
			tone = "friendly and concise"
		}
		draft := fmt.Sprintf("Hi %s team (%s), thanks for reaching out! Based on your %d-seat inquiry, we'd love to schedule a quick walkthrough. [Tone: %s]",
			in.Company, in.Email, in.SeatCount, tone)

		// Demonstrate blob offload for full lead dossier.
		dossier := fmt.Sprintf("Lead Dossier\nEmail: %s\nCompany: %s\nScore: %d (%s)\nNote: %s\n", in.Email, in.Company, score, tier, in.Message)
		blobRef, err := ctx.BlobPut("text/plain", []byte(dossier))
		if err != nil {
			return ScoredLead{}, err
		}

		return ScoredLead{
			Email:       in.Email,
			Company:     in.Company,
			SeatCount:   in.SeatCount,
			Score:       score,
			Tier:        tier,
			SummaryBlob: blobRef,
			DraftReply:  draft,
		}, nil
	}, flow.WithDescription("Calculates lead fit score and prepares a tailored outreach draft."))

	highValueStep := flow.AddStep(wf, "approve_and_sync", "Approve & Sync to CRM", func(ctx flow.StepContext, in ScoredLead) (TriageResult, error) {
		requireApproval := ctx.SettingBool("require_approval")
		approved := true
		comment := "Auto-approved by settings"

		if requireApproval {
			dec, err := ctx.WaitForApproval("approve_lead", flow.ApprovalRequest{
				Title:       fmt.Sprintf("Approve outreach to %s (score %d)", in.Company, in.Score),
				Description: "Review the drafted message before syncing to CRM and notifying sales.",
				Summary: map[string]any{
					"email":       in.Email,
					"company":     in.Company,
					"seat_count":  in.SeatCount,
					"score":       in.Score,
					"draft_reply": in.DraftReply,
				},
				ApproveText: "Approve & Sync",
				RejectText:  "Skip Lead",
			})
			if err != nil {
				return TriageResult{}, err
			}
			approved = dec.Approved
			comment = dec.Comment
		}

		if !approved {
			ctx.Log("info", "Lead rejected by owner", "comment", comment)
			return TriageResult{
				Email:      in.Email,
				Company:    in.Company,
				Action:     "rejected_by_owner",
				Approved:   false,
				Comment:    comment,
				FinishedAt: ctx.Now().Format(time.RFC3339),
			}, nil
		}

		// Optional durable delay before follow-up sync (e.g. 0s by default for fast demos, configurable live!).
		if delaySec := ctx.SettingInt("sync_delay_sec"); delaySec > 0 {
			if err := ctx.Sleep("pre_sync_wait", time.Duration(delaySec)*time.Second); err != nil {
				return TriageResult{}, err
			}
		}

		// External CRM sync (optional live HTTP target configured in Settings + CRM_API_KEY in Setup).
		crmURL := strings.TrimSpace(ctx.SettingString("crm_webhook_url"))
		crmRecord := "crm_sim_" + shortIdempSuffix(ctx.IdempotencyKey())
		if crmURL != "" {
			apiKey, err := ctx.Secret("CRM_API_KEY")
			if err != nil {
				return TriageResult{}, err
			}
			payload, _ := json.Marshal(map[string]any{
				"idempotency_key": ctx.IdempotencyKey(),
				"email":           in.Email,
				"company":         in.Company,
				"score":           in.Score,
				"draft_reply":     in.DraftReply,
			})
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, crmURL, bytes.NewReader(payload))
			if err != nil {
				return TriageResult{}, err
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+apiKey)
			req.Header.Set("Idempotency-Key", ctx.IdempotencyKey())
			res, err := ctx.HTTPClient().Do(req)
			if err != nil {
				return TriageResult{}, err
			}
			res.Body.Close()
			if res.StatusCode >= 300 {
				return TriageResult{}, fmt.Errorf("CRM returned HTTP %d", res.StatusCode)
			}
			crmRecord = "crm_synced_" + shortIdempSuffix(ctx.IdempotencyKey())
		}

		ctx.Log("info", "Synced high-value lead to CRM", "crm_record", crmRecord)
		return TriageResult{
			Email:      in.Email,
			Company:    in.Company,
			Action:     "synced_to_crm",
			Approved:   true,
			Comment:    comment,
			CRMRecord:  crmRecord,
			IdempKey:   ctx.IdempotencyKey(),
			FinishedAt: ctx.Now().Format(time.RFC3339),
		}, nil
	}, flow.WithSideEffect(), flow.WithRetry(2, time.Second), flow.WithDescription("Pauses for human approval, then syncs the lead to your CRM."))

	archiveStep := flow.AddStep(wf, "archive_lead", "Archive Standard Lead", func(ctx flow.StepContext, in ScoredLead) (TriageResult, error) {
		ctx.Log("info", "Lead below threshold; archived for newsletter nurture", "score", in.Score)
		return TriageResult{
			Email:      in.Email,
			Company:    in.Company,
			Action:     "archived_standard",
			Approved:   false,
			FinishedAt: ctx.Now().Format(time.RFC3339),
		}, nil
	}, flow.WithDescription("Archives leads below the high-value score threshold."))

	flow.ConnectWhen(wf, scoreStep, highValueStep, "High Value", func(out ScoredLead) bool {
		return out.Tier == "high_value"
	})
	flow.ConnectWhen(wf, scoreStep, archiveStep, "Standard", func(out ScoredLead) bool {
		return out.Tier != "high_value"
	})

	app := flow.NewApp(flow.AppConfig{
		Slug:        "lead-triage",
		Name:        "Lead Triage",
		Version:     "0.3.1",
		Description: "Score incoming sales leads, approve high-value outreach, and sync to your CRM.",
	}, wf)

	app.AddManualTrigger(flow.ManualTrigger{
		Label:       "Test with a Sample Lead",
		Description: "Pick a sample lead preset or edit the JSON below to run this automation immediately.",
		ExampleJSON: `{
  "email": "cto@acme.io",
  "company": "Acme Corp",
  "seat_count": 75,
  "message": "Interested in enterprise rollout next quarter"
}`,
		Examples: []flow.ManualExample{
			{
				Label:       "High-Value Lead",
				Description: "Scores 110 (≥ 60 threshold) → pauses for human approval, then syncs to CRM.",
				InputJSON: `{
  "email": "cto@acme.io",
  "company": "Acme Corp",
  "seat_count": 75,
  "message": "Interested in enterprise rollout next quarter"
}`,
			},
			{
				Label:       "Standard Lead",
				Description: "Scores 20 (< 60 threshold) → skips approval and routes to Archive Standard Lead.",
				InputJSON: `{
  "email": "mario@gmail.com",
  "company": "Small Studio",
  "seat_count": 3,
  "message": "Just exploring pricing and features"
}`,
			},
		},
	})

	app.AddWebhook(flow.WebhookTrigger{
		ID:          "inbound-lead",
		Path:        "lead",
		Label:       "Inbound Lead Webhook",
		Description: "Point your website form or Typeform webhook here (signed with X-Flow-Signature: sha256=...).",
		SecretName:  "WEBHOOK_SECRET",
		Verifier:    flow.VerifyHMACSHA256("X-Flow-Signature", "sha256="),
		ExampleJSON: `{"email":"jane@globex.com","company":"Globex","seat_count":40,"message":"Enterprise demo"}`,
	})

	app.AddCron(flow.CronTrigger{
		ID:          "daily-check",
		Expr:        "0 9 * * 1-5",
		Timezone:    "UTC",
		Label:       "Scheduled Wake-Up (Demo Pull Trigger)",
		Description: "Demonstrates Drop’s scheduled wake-up capability so this app can wake periodically and pull leads from an external source (API, inbox, or CRM). Connect a real pull source — along with any settings and API secrets — in code with your AI agent once your data sources are known.",
		InputJSON:   `{"email":"digest@acme.io","company":"Daily Digest Check","seat_count":5}`,
	})

	app.DefineSecret(flow.SecretSpec{
		Name:        "WEBHOOK_SECRET",
		Label:       "Webhook Signing Secret",
		Description: "Shared secret used to verify incoming POST /hooks/lead requests.",
		Placeholder: "whsec_...",
		Required:    false,
		TestFunc: func(_ context.Context, value string) error {
			if len(value) < 8 {
				return errors.New("signing secret should be at least 8 characters")
			}
			return nil
		},
	})

	app.DefineSecret(flow.SecretSpec{
		Name:        "CRM_API_KEY",
		Label:       "CRM API Key",
		Description: "Bearer token used when CRM Webhook URL is configured in Settings.",
		Placeholder: "sk_live_...",
		Required:    false,
		TestFunc: func(_ context.Context, value string) error {
			if !strings.HasPrefix(value, "sk_") && len(value) < 10 {
				return errors.New("API key should start with sk_ or be at least 10 characters")
			}
			return nil
		},
	})

	app.DefineSetting(flow.SettingSpec{
		Name:        "min_score",
		Label:       "High-Value Score Threshold",
		Description: "Leads scoring at or above this number go to High-Value Approval.",
		Kind:        flow.SettingNumber,
		Default:     60,
	})
	app.DefineSetting(flow.SettingSpec{
		Name:        "require_approval",
		Label:       "Require Human Approval",
		Description: "Pause high-value leads for your review in Approvals before syncing to CRM.",
		Kind:        flow.SettingBool,
		Default:     true,
	})
	app.DefineSetting(flow.SettingSpec{
		Name:        "reply_tone",
		Label:       "Outreach Tone & Instructions",
		Description: "Editable live without redeploying.",
		Kind:        flow.SettingTextarea,
		Default:     "warm, concise, executive-friendly",
	})
	app.DefineSetting(flow.SettingSpec{
		Name:        "sync_delay_sec",
		Label:       "Follow-up Delay (seconds)",
		Description: "Optional durable pause after approval before syncing (0 = immediate).",
		Kind:        flow.SettingNumber,
		Default:     0,
	})
	app.DefineSetting(flow.SettingSpec{
		Name:        "crm_webhook_url",
		Label:       "CRM Destination URL (optional)",
		Description: "Leave empty to simulate CRM sync safely; set a URL to POST real approved leads.",
		Kind:        flow.SettingText,
		Default:     "",
	})

	return app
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
