// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/scopecursor"
	"github.com/eshu-hq/eshu-sdk/collector/transport"
	"github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract"
)

// Closed-set allowlist functions for every metric label, span attribute, and
// canonical log token. Unknown values fold to a fixed sentinel so no
// untrusted or high-cardinality input can ever enter telemetry.

func allowResultState(state sdk.ResultState) string {
	switch state {
	case sdk.ResultComplete:
		return "complete"
	case sdk.ResultPartial:
		return "partial"
	case sdk.ResultUnchanged:
		return "unchanged"
	case sdk.ResultRetryable:
		return "retryable"
	case sdk.ResultTerminal:
		return "terminal"
	default:
		return "unknown"
	}
}

func allowFailureClass(class string) string {
	switch class {
	case "", "none":
		return "none"
	case FailureInvalidConfig:
		return FailureInvalidConfig
	case FailureUnsupportedOption:
		return FailureUnsupportedOption
	case FailureInvalidEvidence:
		return FailureInvalidEvidence
	case FailureClaimDeadline:
		return FailureClaimDeadline
	case FailureRecordBudget:
		return FailureRecordBudget
	case FailurePayloadBudget:
		return FailurePayloadBudget
	case FailureResultBudget:
		return FailureResultBudget
	case FailurePermissionHidden:
		return FailurePermissionHidden
	case FailureDeleted:
		return FailureDeleted
	case FailureArchived:
		return FailureArchived
	case FailureRateLimited:
		return FailureRateLimited
	case FailureRetryable:
		return FailureRetryable
	case FailureTerminal:
		return FailureTerminal
	default:
		return "other"
	}
}

func allowFactKind(kind string) string {
	switch kind {
	case FactKindRecord,
		FactKindTransition,
		FactKindExternalLink,
		FactKindProjectMetadata,
		FactKindIssueTypeMetadata,
		FactKindStatusMetadata,
		FactKindWorkflowMetadata,
		FactKindFieldMetadata,
		FactKindMetadataWarning:
		return kind
	default:
		return "other"
	}
}

func allowPageSurface(surface string) string {
	switch surface {
	case "search", "changelog", "remote_links", "dev_status", "metadata":
		return surface
	default:
		return "other"
	}
}

func allowOperation(operation string) string {
	switch operation {
	case "search_issues",
		"read_myself",
		"list_projects",
		"list_issue_types",
		"list_statuses",
		"list_fields",
		"list_workflows",
		"read_dev_status",
		"read_changelog",
		"read_remote_links",
		"probe_updated":
		return operation
	default:
		return "other"
	}
}

func allowRequestOutcome(err error) string {
	if err == nil {
		return "ok"
	}
	if errors.Is(err, ErrArchivedIssue) {
		return "archived"
	}
	var httpErr transport.HTTPError
	if errors.As(err, &httpErr) {
		switch {
		case httpErr.StatusCode == 401 || httpErr.StatusCode == 403:
			return "auth_denied"
		case httpErr.StatusCode == 404:
			return "not_found"
		case httpErr.StatusCode == 410:
			return "archived"
		case httpErr.StatusCode == 408 || httpErr.StatusCode == 409 || httpErr.StatusCode == 425 || httpErr.StatusCode == 429:
			return "rate_limited"
		case httpErr.StatusCode >= 400 && httpErr.StatusCode <= 499:
			return "client_error"
		case httpErr.StatusCode >= 500 && httpErr.StatusCode <= 599:
			return "server_error"
		}
	}
	return "transport_error"
}

func allowWarningReason(reason string) string {
	switch reason {
	case "permission_hidden", "unsupported", "archived", "truncated", "stale":
		return reason
	default:
		return "other"
	}
}

func allowCursorDecision(decision scopecursor.Decision) string {
	switch decision {
	case scopecursor.DecisionMiss:
		return string(scopecursor.DecisionMiss)
	case scopecursor.DecisionUnchanged:
		return string(scopecursor.DecisionUnchanged)
	case scopecursor.DecisionAdvanced:
		return string(scopecursor.DecisionAdvanced)
	case scopecursor.DecisionHeld:
		return string(scopecursor.DecisionHeld)
	case scopecursor.DecisionIgnoredInvalid:
		return string(scopecursor.DecisionIgnoredInvalid)
	case scopecursor.DecisionBackstopForced:
		return string(scopecursor.DecisionBackstopForced)
	default:
		return "other"
	}
}

func allowCursorReason(reason string) string {
	switch reason {
	case "":
		return ""
	case reasonNoCursor,
		reasonUnconfirmedCursor,
		reasonGuardMismatch,
		reasonNoWatermark,
		reasonFutureWatermark,
		reasonFutureFullAt,
		reasonNoProber,
		reasonProbeFailed,
		reasonUpdated,
		reasonDigestChanged,
		reasonProbeUnchanged,
		reasonDigestUnchanged,
		reasonBackstop,
		reasonDegraded,
		reasonNoDigest,
		scopecursor.InvalidReasonNotObject,
		scopecursor.InvalidReasonDecodeFailed,
		scopecursor.InvalidReasonBoundsExceeded,
		scopecursor.InvalidReasonInvalidTime,
		scopecursor.InvalidReasonInvalidMetadata:
		return reason
	default:
		return "other"
	}
}

func allowFetchMode(mode string) string {
	switch mode {
	case "full", "probe":
		return mode
	default:
		return "other"
	}
}

func allowTelemetryReason(reason string) string {
	switch reason {
	case "otel_bootstrap_failed",
		"collect_failed",
		"result_budget_exceeded",
		"shutdown_failed":
		return reason
	default:
		return "other"
	}
}

func isSDKCursorReason(reason string) bool {
	switch reason {
	case "",
		scopecursor.InvalidReasonNotObject,
		scopecursor.InvalidReasonDecodeFailed,
		scopecursor.InvalidReasonBoundsExceeded,
		scopecursor.InvalidReasonInvalidTime,
		scopecursor.InvalidReasonInvalidMetadata:
		return true
	default:
		return false
	}
}

const (
	telemetryServiceName   = "eshu-collector-jira"
	telemetryComponentName = "collector"
	telemetryRuntimeRole   = "collector"
)

func fallbackCursorLogger(w io.Writer) *slog.Logger {
	b, err := telemetrycontract.NewBootstrap(telemetryServiceName)
	if err != nil {
		return nil
	}
	return telemetrycontract.NewLoggerWithWriter(b, telemetryComponentName, telemetryRuntimeRole, w)
}

// LogCursorDecision emits one bounded cursor decision line via logger when
// present (canonical trace-correlated JSON on stderr), falling back to a
// canonical telemetrycontract JSON slog.Logger over fallback when logger is
// nil. SDK-vocabulary cursor reasons delegate directly to
// scopecursor.LogDecisionContext; Jira-specific closed reasons emit the same
// bounded attributes through the logger.
func LogCursorDecision(
	ctx context.Context,
	logger *slog.Logger,
	fallback io.Writer,
	decision scopecursor.Decision,
	reason string,
) {
	if logger == nil {
		if fallback == nil {
			return
		}
		logger = fallbackCursorLogger(fallback)
		if logger == nil {
			return
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	bounded := allowCursorReason(reason)
	if isSDKCursorReason(bounded) {
		scopecursor.LogDecisionContext(ctx, logger, decision, bounded)
		return
	}
	attrs := []slog.Attr{
		slog.String("event", "scope_cursor"),
		telemetrycontract.EventAttr("scope_cursor"),
		slog.String("cursor_decision", allowCursorDecision(decision)),
		slog.String("reason", bounded),
	}
	logger.LogAttrs(ctx, slog.LevelInfo, "scope_cursor", attrs...)
}

// LogTelemetryWarn emits a bounded canonical WARN record for collector
// telemetry lifecycle degradation using closed reason codes only.
func LogTelemetryWarn(ctx context.Context, logger *slog.Logger, reason string, maxBytes int, encodedBytes int) {
	if logger == nil {
		return
	}
	attrs := []slog.Attr{
		telemetrycontract.EventAttr("jira.telemetry"),
		slog.String("reason", allowTelemetryReason(reason)),
	}
	if maxBytes > 0 {
		attrs = append(attrs, slog.Int("max_result_bytes", maxBytes))
	}
	if encodedBytes > 0 {
		attrs = append(attrs, slog.Int("encoded_bytes", encodedBytes))
	}
	logger.LogAttrs(ctx, slog.LevelWarn, "jira collector telemetry warning", attrs...)
}

// logLine is the legacy bounded diagnostic record written when Handler.Log is
// set without a canonical slog Logger.
type logLine struct {
	Event        string          `json:"event"`
	Outcome      string          `json:"outcome"`
	ScopeID      string          `json:"scope_id"`
	GenerationID string          `json:"generation_id"`
	WorkItemID   string          `json:"work_item_id"`
	Attempt      int             `json:"attempt"`
	FailureClass string          `json:"failure_class,omitempty"`
	Detail       string          `json:"detail,omitempty"`
	Operation    string          `json:"operation,omitempty"`
	HTTPStatus   int             `json:"http_status,omitempty"`
	Facts        int             `json:"facts,omitempty"`
	Stats        CollectionStats `json:"stats"`
}

func (h Handler) logFailure(ctx context.Context, claim sdk.Claim, class string, operation string, status int, stats CollectionStats) {
	if h.Logger != nil {
		attrs := []slog.Attr{
			telemetrycontract.EventAttr("jira.claim"),
			slog.String("outcome", "failure"),
			slog.String("generation_id", claim.GenerationID),
			slog.String("work_item_id", claim.WorkItemID),
			slog.Int("attempt", claim.Attempt),
			telemetrycontract.FailureClassAttr(allowFailureClass(class)),
		}
		if operation != "" {
			attrs = append(attrs, slog.String("operation", allowOperation(operation)))
		}
		if status >= 100 && status <= 599 {
			attrs = append(attrs, slog.Int("http_status", status))
		}
		attrs = append(attrs, statsLogAttrs(stats)...)
		h.Logger.LogAttrs(ctx, slog.LevelWarn, "jira claim failed", attrs...)
		return
	}
	h.emit(logLine{
		Event: "jira.claim", Outcome: "failure", ScopeID: claim.Scope.ID, GenerationID: claim.GenerationID,
		WorkItemID: claim.WorkItemID, Attempt: claim.Attempt, FailureClass: class, Operation: operation,
		HTTPStatus: status, Stats: stats,
	})
}

func (h Handler) logConfigFailure(ctx context.Context, claim sdk.Claim, err error) {
	class := FailureInvalidConfig
	detail := ""
	var configErr ConfigError
	if errors.As(err, &configErr) {
		detail = configErr.Error()
		class = configErr.FailureClass()
	}
	if h.Logger != nil {
		attrs := []slog.Attr{
			telemetrycontract.EventAttr("jira.claim"),
			slog.String("outcome", "failure"),
			slog.String("generation_id", claim.GenerationID),
			slog.String("work_item_id", claim.WorkItemID),
			slog.Int("attempt", claim.Attempt),
			telemetrycontract.FailureClassAttr(allowFailureClass(class)),
		}
		if detail != "" {
			attrs = append(attrs, slog.String("detail", detail))
		}
		h.Logger.LogAttrs(ctx, slog.LevelWarn, "jira claim rejected config", attrs...)
		return
	}
	h.emit(logLine{
		Event: "jira.claim", Outcome: "failure", ScopeID: claim.Scope.ID, GenerationID: claim.GenerationID,
		WorkItemID: claim.WorkItemID, Attempt: claim.Attempt, FailureClass: class, Detail: detail,
	})
}

func (h Handler) logSuccess(ctx context.Context, claim sdk.Claim, result sdk.Result, stats CollectionStats) {
	if h.Logger != nil {
		attrs := []slog.Attr{
			telemetrycontract.EventAttr("jira.claim"),
			slog.String("outcome", allowResultState(result.State)),
			slog.String("generation_id", claim.GenerationID),
			slog.String("work_item_id", claim.WorkItemID),
			slog.Int("attempt", claim.Attempt),
			slog.Int("facts", len(result.Facts)),
		}
		attrs = append(attrs, statsLogAttrs(stats)...)
		h.Logger.LogAttrs(ctx, slog.LevelInfo, "jira claim completed", attrs...)
		return
	}
	h.emit(logLine{
		Event: "jira.claim", Outcome: string(result.State), ScopeID: claim.Scope.ID, GenerationID: claim.GenerationID,
		WorkItemID: claim.WorkItemID, Attempt: claim.Attempt, Facts: len(result.Facts), Stats: stats,
	})
}

func statsLogAttrs(stats CollectionStats) []slog.Attr {
	return []slog.Attr{
		slog.Int("search_pages", stats.SearchPages),
		slog.Int("changelog_pages", stats.ChangelogPages),
		slog.Int("remote_link_pages", stats.RemoteLinkPages),
		slog.Int("dev_status_pages", stats.DevStatusPages),
		slog.Int("metadata_pages", stats.MetadataPages),
		slog.Int("issues_emitted", stats.IssuesEmitted),
		slog.Int("changelog_events_emitted", stats.ChangelogEventsEmitted),
		slog.Int("remote_links_emitted", stats.RemoteLinksEmitted),
		slog.Int("dev_status_links_emitted", stats.DevStatusLinksEmitted),
		slog.Int("partial_failures", stats.PartialFailures),
		slog.Int("rate_limits", stats.RateLimits),
		slog.Int("stale_windows", stats.StaleWindows),
	}
}

func (h Handler) emit(line logLine) {
	if h.Log == nil {
		return
	}
	encoded, err := json.Marshal(line)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(h.Log, "%s\n", strings.TrimSpace(string(encoded)))
}
