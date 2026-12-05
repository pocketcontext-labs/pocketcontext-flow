package flow

import "context"

// SecretSpec declares an API key, token, or signing secret that the user
// configures inside the Flow app Setup UI after deployment.
type SecretSpec struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	Required    bool   `json:"required"`
	HelpURL     string `json:"help_url,omitempty"`
	// TestFunc is invoked when the user clicks "Test Connection" in Setup.
	TestFunc func(ctx context.Context, value string) error `json:"-"`
}

// SettingKind identifies the input control rendered in the Setup UI.
type SettingKind string

const (
	SettingText     SettingKind = "text"
	SettingTextarea SettingKind = "textarea"
	SettingNumber   SettingKind = "number"
	SettingBool     SettingKind = "bool"
	SettingSelect   SettingKind = "select"
)

// SettingSpec declares an operator-editable setting (e.g. prompt, threshold,
// channel name) stored in SQLite and changeable live without recompiling.
type SettingSpec struct {
	Name        string      `json:"name"`
	Label       string      `json:"label"`
	Description string      `json:"description,omitempty"`
	Kind        SettingKind `json:"kind"`
	Default     any         `json:"default"`
	Options     []string    `json:"options,omitempty"`
}

// OAuth2Spec declares an SDK-managed OAuth2 provider connection.
// PKCE, CSRF state, encrypted SQLite tokens, and single-flight refresh locking
// are handled completely by PocketContext Flow.
type OAuth2Spec struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	Description string   `json:"description,omitempty"`
	AuthURL     string   `json:"auth_url"`
	TokenURL    string   `json:"token_url"`
	Scopes      []string `json:"scopes"`
	// Optional static client ID/secret names stored in the in-app secret vault.
	ClientIDSecret     string `json:"client_id_secret,omitempty"`
	ClientSecretSecret string `json:"client_secret_secret,omitempty"`
}
