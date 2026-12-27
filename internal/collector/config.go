// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-collector-jira/internal/scopecursor"
)

const defaultUpdatedLookback = 24 * time.Hour

// ConfigError reports an invalid activation config. Its text names config keys
// only. It never carries a resolved secret, and it never quotes a configured
// value (an environment variable name included), because a credential pasted
// into a *_env key would otherwise reach the diagnostic log line.
type ConfigError struct {
	msg   string
	class string
	err   error
}

// Unwrap returns the underlying cause, when the rejection has one. The cause
// stays reachable for errors.Is and errors.As; it never reaches Error.
func (e ConfigError) Unwrap() error { return e.err }

// Error returns the bounded configuration failure text.
func (e ConfigError) Error() string { return e.msg }

// FailureClass returns the bounded status class for this rejection:
// unsupported_option for a recognized option this build cannot honor,
// invalid_config for everything else.
func (e ConfigError) FailureClass() string {
	if e.class != "" {
		return e.class
	}
	return FailureInvalidConfig
}

// configErrorf builds a ConfigError from a format that may use one %w; the
// wrapped cause stays on the chain for errors.Is and errors.As.
func configErrorf(format string, args ...any) error {
	wrapped := fmt.Errorf(format, args...)
	return ConfigError{msg: wrapped.Error(), err: errors.Unwrap(wrapped)}
}

// decodeFailure reports a JSON decode failure by its redacted reason while
// keeping the decoder error on the chain, so errors.As still reaches
// *json.SyntaxError or *json.UnmarshalTypeError without the message quoting
// input.
func decodeFailure(prefix string, err error) error {
	return redactedError{msg: prefix + ": " + decodeReason(err), err: err}
}

// redactedError carries a message that never quotes untrusted input and keeps
// the underlying cause for errors.Is and errors.As.
type redactedError struct {
	msg string
	err error
}

// Error returns the redacted message.
func (e redactedError) Error() string { return e.msg }

// Unwrap returns the underlying cause.
func (e redactedError) Unwrap() error { return e.err }

// TargetConfig describes one Jira Cloud site target.
type TargetConfig struct {
	Provider                 string
	ScopeID                  string
	SiteID                   string
	BaseURL                  string
	Email                    string
	Token                    string
	JQL                      string
	IssueLimit               int
	UpdatedLookback          time.Duration
	ChangelogLimit           int
	RemoteLinkLimit          int
	MetadataLimit            int
	DisableDevStatus         bool
	DevStatusApplicationType string
}

// String returns a redacted summary so a stray %v or %s never prints the
// credential.
func (t TargetConfig) String() string {
	return fmt.Sprintf("jira target scope=%s site=%s", t.ScopeID, t.SiteID)
}

// GoString keeps %#v from printing the credential too.
func (t TargetConfig) GoString() string { return t.String() }

// Settings is the validated per-claim configuration.
type Settings struct {
	Target TargetConfig
	Limits ResourceUse
}

// activationConfig is the activation `config` map for one Jira target. The
// field names mirror the in-tree collector's per-target JSON.
type activationConfig struct {
	Provider                 string `json:"provider"`
	ScopeID                  string `json:"scope_id"`
	SiteID                   string `json:"site_id"`
	BaseURL                  string `json:"base_url"`
	EmailEnv                 string `json:"email_env"`
	TokenEnv                 string `json:"token_env"`
	JQL                      string `json:"jql"`
	JQLEnv                   string `json:"jql_env"`
	IssueLimit               int    `json:"issue_limit"`
	UpdatedLookback          string `json:"updated_lookback"`
	ChangelogLimit           int    `json:"changelog_limit"`
	RemoteLinkLimit          int    `json:"remote_link_limit"`
	MetadataLimit            int    `json:"metadata_limit"`
	IncludeDevStatus         *bool  `json:"include_dev_status"`
	DevStatusApplicationType string `json:"dev_status_application_type"`
	// AllowEmptySuccessor is accepted only as false: the published SDK
	// result type cannot carry the trusted-deletion attestation yet.
	AllowEmptySuccessor bool          `json:"allow_empty_successor"`
	Limits              *limitsConfig `json:"limits"`
}

type limitsConfig struct {
	MaxRecordsPerClaim  *int `json:"maxRecordsPerClaim"`
	MaxPayloadBytes     *int `json:"maxPayloadBytes"`
	MaxResultBytes      *int `json:"maxResultBytes"`
	ClaimTimeoutSeconds *int `json:"claimTimeoutSeconds"`
}

// ParseSettings validates the activation config for the claimed scope. getenv
// resolves the credential environment variables the config names. Unknown
// keys fail closed so a misspelled limit cannot be silently ignored.
//
// The host-owned host_scope_cursor key is tolerated, never honored: it is
// stripped before strict decoding so a host that injects it cannot make the
// claim fail, and a malformed or oversized value is ignored the same way.
func ParseSettings(raw map[string]any, claimScopeID string, getenv func(string) string) (Settings, error) {
	var cfg activationConfig
	raw, _ = stripHostScopeCursor(raw)
	encoded, err := json.Marshal(raw)
	if err != nil {
		return Settings{}, configErrorf("jira collector config is not JSON serializable")
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return Settings{}, ConfigError{msg: "decode jira collector config: " + decodeReason(err), err: err}
	}
	if cfg.AllowEmptySuccessor {
		// Fail closed. Sending the attestation needs Generation.TrustedDeletion,
		// which landed in eshu-hq/eshu after sdk/go/collector v0.2.0; this
		// repository does not hand-marshal unpublished wire fields. Remove
		// this branch when a collector SDK release carrying TrustedDeletion
		// is the pinned version.
		return Settings{}, ConfigError{
			msg:   "allow_empty_successor is not supported: the pinned collector SDK cannot carry the trusted-deletion attestation",
			class: FailureUnsupportedOption,
		}
	}
	target, err := buildTarget(cfg, claimScopeID, getenv)
	if err != nil {
		return Settings{}, err
	}
	limits, err := buildLimits(cfg.Limits)
	if err != nil {
		return Settings{}, err
	}
	return Settings{Target: target, Limits: limits}, nil
}

// stripHostScopeCursor removes the host-owned host_scope_cursor key from the
// activation config without mutating the caller's map. This release only
// tolerates the key: the cursor state is discarded and the claim runs a normal
// full collection. It returns a closed invalid reason (empty when the key was
// absent, null, or well formed) so the caller can log one bounded diagnostic;
// a malformed or oversized value never becomes an error.
func stripHostScopeCursor(raw map[string]any) (map[string]any, string) {
	_, _, stripped, reason := scopecursor.ExtractFromConfig(raw)
	return stripped, reason
}

// decodeReason keeps a JSON decode failure to its reason without echoing
// decoded values. An unknown key is reported without its name: the key comes
// from the operator or the host and can be a pasted credential, and the
// standard library's message would quote it.
func decodeReason(err error) string {
	var typeErr *json.UnmarshalTypeError
	switch {
	case errors.As(err, &typeErr):
		return "field " + typeErr.Field + " has the wrong type"
	case strings.HasPrefix(err.Error(), "json: unknown field"):
		return "unknown field"
	default:
		return "malformed JSON"
	}
}

func buildTarget(cfg activationConfig, claimScopeID string, getenv func(string) string) (TargetConfig, error) {
	provider := strings.TrimSpace(cfg.Provider)
	if provider == "" {
		provider = ProviderJiraCloud
	}
	if provider != ProviderJiraCloud {
		// The provider text is operator input; it is never echoed.
		return TargetConfig{}, configErrorf("unsupported jira provider")
	}
	scopeID := strings.TrimSpace(claimScopeID)
	if scopeID == "" {
		return TargetConfig{}, configErrorf("claim scope id is required")
	}
	if configured := strings.TrimSpace(cfg.ScopeID); configured != "" && configured != scopeID {
		return TargetConfig{}, configErrorf("jira target scope_id is not configured for this claim scope")
	}
	siteID := strings.TrimSpace(cfg.SiteID)
	if siteID == "" {
		return TargetConfig{}, configErrorf("site_id is required")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		baseURL = "https://" + siteID
	}
	token, err := resolveEnv("token_env", cfg.TokenEnv, getenv)
	if err != nil {
		return TargetConfig{}, err
	}
	if token == "" {
		return TargetConfig{}, configErrorf("token_env did not resolve a credential")
	}
	email, err := resolveEnv("email_env", cfg.EmailEnv, getenv)
	if err != nil {
		return TargetConfig{}, err
	}
	lookback, err := parseLookback(cfg.UpdatedLookback)
	if err != nil {
		return TargetConfig{}, err
	}
	jql, err := resolveJQL(cfg, getenv)
	if err != nil {
		return TargetConfig{}, err
	}
	if err := validateTargetLimits(cfg); err != nil {
		return TargetConfig{}, err
	}
	disableDevStatus := cfg.IncludeDevStatus != nil && !*cfg.IncludeDevStatus
	return TargetConfig{
		Provider:                 provider,
		ScopeID:                  scopeID,
		SiteID:                   siteID,
		BaseURL:                  baseURL,
		Email:                    email,
		Token:                    token,
		JQL:                      jql,
		IssueLimit:               cfg.IssueLimit,
		UpdatedLookback:          lookback,
		ChangelogLimit:           cfg.ChangelogLimit,
		RemoteLinkLimit:          cfg.RemoteLinkLimit,
		MetadataLimit:            cfg.MetadataLimit,
		DisableDevStatus:         disableDevStatus,
		DevStatusApplicationType: strings.TrimSpace(cfg.DevStatusApplicationType),
	}, nil
}

func validateTargetLimits(cfg activationConfig) error {
	for _, field := range []struct {
		name    string
		value   int
		ceiling int
	}{
		{"issue_limit", cfg.IssueLimit, maxIssueLimit},
		{"changelog_limit", cfg.ChangelogLimit, maxChangelogLimit},
		{"remote_link_limit", cfg.RemoteLinkLimit, maxRemoteLinkLimit},
		{"metadata_limit", cfg.MetadataLimit, maxMetadataLimit},
	} {
		if field.value < 0 || field.value > field.ceiling {
			return configErrorf("%s must be between 0 and %d", field.name, field.ceiling)
		}
	}
	return nil
}

// maxEnvNameLength bounds an environment variable name. Real names are short;
// a longer value is far more likely a pasted secret than a name.
const maxEnvNameLength = 128

// envNamePattern is the POSIX portable environment variable name shape.
var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// validEnvName reports whether name can be an environment variable name.
func validEnvName(name string) bool {
	return len(name) <= maxEnvNameLength && envNamePattern.MatchString(name)
}

// resolveEnv returns the trimmed value of the environment variable that the
// config key names, or "" when the key is unset or the variable is empty. A
// name that is not a valid environment variable name is rejected before the
// environment is read, with a fixed message: a credential pasted into
// token_env instead of the name of the variable that holds it must not reach
// an error, a log line, or a status. No message in this package ever quotes
// the configured name for the same reason, so it names the config key only.
func resolveEnv(key, name string, getenv func(string) string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil
	}
	if !validEnvName(name) {
		return "", configErrorf("%s is not a valid environment variable name", key)
	}
	return strings.TrimSpace(getenv(name)), nil
}

func resolveJQL(cfg activationConfig, getenv func(string) string) (string, error) {
	direct := strings.TrimSpace(cfg.JQL)
	jqlEnv := strings.TrimSpace(cfg.JQLEnv)
	switch {
	case direct != "" && jqlEnv != "":
		return "", configErrorf("only one of jql or jql_env may be set")
	case direct != "":
		return direct, nil
	case jqlEnv != "":
		jql, err := resolveEnv("jql_env", jqlEnv, getenv)
		if err != nil {
			return "", err
		}
		if jql == "" {
			return "", configErrorf("jql_env did not resolve a JQL query")
		}
		return jql, nil
	default:
		return "", configErrorf("jql or jql_env is required")
	}
}

func parseLookback(raw string) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultUpdatedLookback, nil
	}
	value, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, configErrorf("parse updated_lookback: not a valid duration")
	}
	if value < 0 {
		return 0, configErrorf("updated lookback must be positive")
	}
	if value == 0 {
		return defaultUpdatedLookback, nil
	}
	return value, nil
}

func buildLimits(cfg *limitsConfig) (ResourceUse, error) {
	limits := DefaultResourceUse()
	if cfg == nil {
		return limits, nil
	}
	for _, field := range []struct {
		name    string
		value   *int
		ceiling int
		target  *int
	}{
		{"maxRecordsPerClaim", cfg.MaxRecordsPerClaim, maxRecordsCeiling, &limits.MaxRecordsPerClaim},
		{"maxPayloadBytes", cfg.MaxPayloadBytes, maxPayloadCeiling, &limits.MaxPayloadBytes},
		{"maxResultBytes", cfg.MaxResultBytes, maxResultCeiling, &limits.MaxResultBytes},
		{"claimTimeoutSeconds", cfg.ClaimTimeoutSeconds, maxTimeoutCeiling, &limits.ClaimTimeoutSeconds},
	} {
		if field.value == nil {
			continue
		}
		if *field.value <= 0 || *field.value > field.ceiling {
			return ResourceUse{}, configErrorf("limits.%s must be a positive integer no greater than %d", field.name, field.ceiling)
		}
		*field.target = *field.value
	}
	return limits, nil
}
