package flow

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// WebhookVerifier authenticates an incoming public webhook request using the
// secret value loaded from the in-app vault (when SecretName is set).
type WebhookVerifier func(r *http.Request, body []byte, secret string) error

// WebhookTrigger exposes a public HTTP endpoint at /hooks/<Path>.
type WebhookTrigger struct {
	ID          string          `json:"id"`
	Path        string          `json:"path"`
	Label       string          `json:"label"`
	Description string          `json:"description,omitempty"`
	SecretName  string          `json:"secret_name,omitempty"`
	Verifier    WebhookVerifier `json:"-"`
	ExampleJSON string          `json:"example_json,omitempty"`
}

// CronTrigger registers a recurring schedule handled locally in --local mode
// and via Drop's cron_webhook_v1 (/control/cron over vsock 51008) on Drop.
type CronTrigger struct {
	ID          string `json:"id"`
	Expr        string `json:"expr"`
	Timezone    string `json:"timezone"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	InputJSON   string `json:"input_json,omitempty"`
}

// ManualExample provides a named sample JSON input shown as a preset in the Run Now dialog.
type ManualExample struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	InputJSON   string `json:"input_json"`
}

// ManualTrigger allows the owner to start a run from the Activity UI.
type ManualTrigger struct {
	Label       string          `json:"label"`
	Description string          `json:"description,omitempty"`
	ExampleJSON string          `json:"example_json,omitempty"`
	Examples    []ManualExample `json:"examples,omitempty"`
}

// VerifyHMACSHA256 returns a standard WebhookVerifier checking hex-encoded
// HMAC-SHA256 in the given header (with an optional prefix like "sha256=").
func VerifyHMACSHA256(header, prefix string) WebhookVerifier {
	return func(r *http.Request, body []byte, secret string) error {
		if secret == "" {
			return errors.New("webhook signing secret is not configured in Setup")
		}
		got := strings.TrimSpace(r.Header.Get(header))
		if prefix != "" {
			var ok bool
			got, ok = strings.CutPrefix(got, prefix)
			if !ok {
				return fmt.Errorf("missing %s signature prefix", prefix)
			}
		}
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		want := hex.EncodeToString(mac.Sum(nil))
		if subtle.ConstantTimeCompare([]byte(strings.ToLower(got)), []byte(want)) != 1 {
			return errors.New("invalid webhook signature")
		}
		return nil
	}
}

// VerifyBearerToken returns a WebhookVerifier checking Authorization: Bearer <secret>
// or X-Webhook-Token: <secret>.
func VerifyBearerToken() WebhookVerifier {
	return func(r *http.Request, _ []byte, secret string) error {
		if secret == "" {
			return errors.New("webhook token is not configured in Setup")
		}
		got, ok := strings.CutPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ")
		if !ok {
			got = strings.TrimSpace(r.Header.Get("X-Webhook-Token"))
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(secret)) != 1 {
			return errors.New("invalid webhook bearer token")
		}
		return nil
	}
}
