// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	redactionPolicyVersion   = "jira_work_item_v1"
	redactedEmailPlaceholder = "[redacted-email]"
)

var emailAddressPattern = regexp.MustCompile(`(?i)\b[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}\b`)

// scrubEmails replaces personal email addresses embedded in free-text fields
// with a fixed placeholder so raw email addresses never reach emitted facts.
func scrubEmails(value string) string {
	if !strings.Contains(value, "@") {
		return value
	}
	return emailAddressPattern.ReplaceAllString(value, redactedEmailPlaceholder)
}

func scrubEmailsSlice(values []string) []string {
	cleaned := cleanStrings(values)
	if len(cleaned) == 0 {
		return cleaned
	}
	out := make([]string, len(cleaned))
	for i, value := range cleaned {
		out[i] = scrubEmails(value)
	}
	return out
}

func externalLinkAnchorClass(link ExternalLink) string {
	targetURL := firstNonBlank(link.PullRequestURL, link.Object.URL)
	value := strings.ToLower(firstNonBlank(link.Application.Type, link.Application.Name, targetURL))
	switch {
	case strings.Contains(value, "github") && strings.Contains(strings.ToLower(targetURL), "/pull/"):
		return "github_pull_request"
	case strings.Contains(value, "gitlab") && strings.Contains(strings.ToLower(targetURL), "/merge_requests/"):
		return "gitlab_merge_request"
	case strings.TrimSpace(link.LinkSource) == "dev_status":
		return "dev_status"
	default:
		return "remote_link"
	}
}

func externalLinkSupportState(link ExternalLink) string {
	if strings.TrimSpace(link.ProviderSupportState) != "" {
		return strings.TrimSpace(link.ProviderSupportState)
	}
	switch externalLinkAnchorClass(link) {
	case "github_pull_request", "gitlab_merge_request":
		return "supported_provider"
	default:
		return "unsupported_provider"
	}
}

func transitionValues(transition Transition) (string, string) {
	if transition.ValueRedacted {
		return "", ""
	}
	return scrubEmails(strings.TrimSpace(transition.From)), scrubEmails(strings.TrimSpace(transition.To))
}

func referencePresent(ref Reference) bool {
	return strings.TrimSpace(ref.ID) != "" ||
		strings.TrimSpace(ref.Key) != "" ||
		strings.TrimSpace(ref.Name) != "" ||
		strings.TrimSpace(ref.AccountID) != "" ||
		strings.TrimSpace(ref.DisplayName) != ""
}

// sanitizeURL drops credentials, all query parameters, fragments, and
// matrix/path parameters (";..."). A value that is not an absolute URL
// sanitizes to the empty string.
func sanitizeURL(raw string) string {
	sanitized, _ := sanitizeURLWithRedaction(raw)
	return sanitized
}

// sanitizeURLWithRedaction sanitizes raw and reports whether any credential,
// query parameter, fragment, matrix/path parameter, or invalid URL value was
// removed or changed.
func sanitizeURLWithRedaction(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", true
	}
	changed := parsed.User != nil ||
		parsed.RawQuery != "" ||
		parsed.ForceQuery ||
		parsed.Fragment != "" ||
		parsed.RawFragment != ""
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	parsed.RawFragment = ""
	if strippedPath, pathChanged := stripMatrixParams(parsed.Path); pathChanged {
		parsed.Path = strippedPath
		parsed.RawPath = ""
		changed = true
	}
	return parsed.String(), changed
}

func stripMatrixParams(urlPath string) (string, bool) {
	if !strings.Contains(urlPath, ";") {
		return urlPath, false
	}
	segments := strings.Split(urlPath, "/")
	changed := false
	for i, seg := range segments {
		if idx := strings.IndexByte(seg, ';'); idx >= 0 {
			segments[i] = seg[:idx]
			changed = true
		}
	}
	if !changed {
		return urlPath, false
	}
	return strings.Join(segments, "/"), true
}

func urlFingerprint(sanitized string) string {
	trimmed := strings.TrimSpace(sanitized)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(trimmed))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func textFingerprint(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(trimmed))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func firstNonBlank(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func formatTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func anyString(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case float64:
		return strconv.FormatInt(int64(typed), 10)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	default:
		return ""
	}
}
