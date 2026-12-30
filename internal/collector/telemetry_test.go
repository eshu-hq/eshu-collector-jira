// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/scopecursor"
	"github.com/eshu-hq/eshu-sdk/collector/transport"
	sdkotel "github.com/eshu-hq/eshu-sdk/otel"
	"github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract"
	"github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract/thirdparty"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestTelemetryAllowlistsFoldUnknownValues(t *testing.T) {
	t.Parallel()

	for _, state := range []sdk.ResultState{
		sdk.ResultComplete, sdk.ResultPartial, sdk.ResultUnchanged, sdk.ResultRetryable, sdk.ResultTerminal,
	} {
		if got := allowResultState(state); got != string(state) {
			t.Errorf("allowResultState(%q) = %q", state, got)
		}
	}
	if got := allowResultState(sdk.ResultState("HOSTILE_STATE")); got != "unknown" {
		t.Errorf("allowResultState(hostile) = %q, want unknown", got)
	}

	if got := allowFailureClass(""); got != "none" {
		t.Errorf("allowFailureClass(empty) = %q, want none", got)
	}
	for _, class := range []string{
		FailureInvalidConfig, FailureUnsupportedOption, FailureInvalidEvidence,
		FailureClaimDeadline, FailureRecordBudget, FailurePayloadBudget, FailureResultBudget,
		FailurePermissionHidden, FailureDeleted, FailureArchived, FailureRateLimited,
		FailureRetryable, FailureTerminal,
	} {
		if got := allowFailureClass(class); got != class {
			t.Errorf("allowFailureClass(%q) = %q", class, got)
		}
	}
	if got := allowFailureClass("SECRET-123"); got != "other" {
		t.Errorf("allowFailureClass(hostile) = %q, want other", got)
	}

	for _, kind := range FactKinds() {
		if got := allowFactKind(kind); got != kind {
			t.Errorf("allowFactKind(%q) = %q", kind, got)
		}
	}
	if got := allowFactKind("SECRET_KIND"); got != "other" {
		t.Errorf("allowFactKind(hostile) = %q, want other", got)
	}

	for _, surface := range []string{"search", "changelog", "remote_links", "dev_status", "metadata"} {
		if got := allowPageSurface(surface); got != surface {
			t.Errorf("allowPageSurface(%q) = %q", surface, got)
		}
	}
	if got := allowPageSurface("PROJ-1"); got != "other" {
		t.Errorf("allowPageSurface(hostile) = %q, want other", got)
	}

	for _, op := range []string{
		"search_issues", "read_myself", "list_projects", "list_issue_types",
		"list_statuses", "list_fields", "list_workflows", "read_dev_status",
		"read_changelog", "read_remote_links", "probe_updated",
	} {
		if got := allowOperation(op); got != op {
			t.Errorf("allowOperation(%q) = %q", op, got)
		}
	}
	if got := allowOperation("/rest/api/3/issue/SEC-99"); got != "other" {
		t.Errorf("allowOperation(hostile) = %q, want other", got)
	}

	outcomeCases := []struct {
		err  error
		want string
	}{
		{nil, "ok"},
		{ErrArchivedIssue, "archived"},
		{transport.HTTPError{StatusCode: 401}, "auth_denied"},
		{transport.HTTPError{StatusCode: 403}, "auth_denied"},
		{transport.HTTPError{StatusCode: 404}, "not_found"},
		{transport.HTTPError{StatusCode: 410}, "archived"},
		{transport.HTTPError{StatusCode: 429}, "rate_limited"},
		{transport.HTTPError{StatusCode: 400}, "client_error"},
		{transport.HTTPError{StatusCode: 503}, "server_error"},
		{errors.New("dial tcp timeout"), "transport_error"},
	}
	for _, tc := range outcomeCases {
		if got := allowRequestOutcome(tc.err); got != tc.want {
			t.Errorf("allowRequestOutcome(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}

	for _, reason := range []string{"permission_hidden", "unsupported", "archived", "truncated", "stale"} {
		if got := allowWarningReason(reason); got != reason {
			t.Errorf("allowWarningReason(%q) = %q", reason, got)
		}
	}
	if got := allowWarningReason("secret@example.com"); got != "other" {
		t.Errorf("allowWarningReason(hostile) = %q, want other", got)
	}

	for _, dec := range []scopecursor.Decision{
		scopecursor.DecisionMiss, scopecursor.DecisionUnchanged, scopecursor.DecisionAdvanced,
		scopecursor.DecisionHeld, scopecursor.DecisionIgnoredInvalid, scopecursor.DecisionBackstopForced,
	} {
		if got := allowCursorDecision(dec); got != string(dec) {
			t.Errorf("allowCursorDecision(%q) = %q", dec, got)
		}
	}
	if got := allowCursorDecision(scopecursor.Decision("HOSTILE")); got != "other" {
		t.Errorf("allowCursorDecision(hostile) = %q, want other", got)
	}

	if got := allowCursorReason(""); got != "" {
		t.Errorf("allowCursorReason(empty) = %q, want empty", got)
	}
	if got := allowCursorReason(reasonNoCursor); got != reasonNoCursor {
		t.Errorf("allowCursorReason(reasonNoCursor) = %q", got)
	}
	if got := allowCursorReason("SECRET_CURSOR_VAL"); got != "other" {
		t.Errorf("allowCursorReason(hostile) = %q, want other", got)
	}

	if got := allowFetchMode("full"); got != "full" {
		t.Errorf("allowFetchMode(full) = %q", got)
	}
	if got := allowFetchMode("probe"); got != "probe" {
		t.Errorf("allowFetchMode(probe) = %q", got)
	}
	if got := allowFetchMode("SECRET"); got != "other" {
		t.Errorf("allowFetchMode(hostile) = %q, want other", got)
	}

	for _, r := range []string{"otel_bootstrap_failed", "collect_failed", "result_budget_exceeded", "shutdown_failed"} {
		if got := allowTelemetryReason(r); got != r {
			t.Errorf("allowTelemetryReason(%q) = %q", r, got)
		}
	}
	if got := allowTelemetryReason("SECRET"); got != "other" {
		t.Errorf("allowTelemetryReason(hostile) = %q, want other", got)
	}
}

func TestEffectiveMaxResultBytesAndAttachTelemetryWithinBudget(t *testing.T) {
	t.Parallel()

	def := DefaultResourceUse().MaxResultBytes
	if got := EffectiveMaxResultBytes(nil); got != def {
		t.Fatalf("EffectiveMaxResultBytes(nil) = %d, want %d", got, def)
	}
	if got := EffectiveMaxResultBytes(map[string]any{"limits": "bad"}); got != def {
		t.Fatalf("EffectiveMaxResultBytes(bad) = %d, want %d", got, def)
	}
	if got := EffectiveMaxResultBytes(map[string]any{"limits": map[string]any{"maxResultBytes": -1}}); got != def {
		t.Fatalf("EffectiveMaxResultBytes(-1) = %d, want %d", got, def)
	}
	if got := EffectiveMaxResultBytes(map[string]any{"limits": map[string]any{"maxResultBytes": 42000}}); got != 42000 {
		t.Fatalf("EffectiveMaxResultBytes(42000) = %d, want 42000", got)
	}

	result, _ := collectScenario(t, "basic")
	tel := &sdk.Telemetry{
		Counters: []sdk.CounterDelta{{
			Name:   MetricClaimsTotal,
			Unit:   "{claim}",
			Labels: map[string]string{"state": "complete", "failure_class": "none"},
			Value:  1,
		}},
	}
	// Nil telemetry is a no-op.
	if out, dropped, _ := AttachTelemetryWithinBudget(result, nil, nil, 100); dropped || out.Telemetry != nil {
		t.Fatalf("nil telemetry: dropped=%v tel=%v", dropped, out.Telemetry)
	}
	// Fits within generous budget.
	fitted, dropped, size := AttachTelemetryWithinBudget(result, nil, tel, def)
	if dropped || fitted.Telemetry == nil || size <= 0 {
		t.Fatalf("expected telemetry to fit: dropped=%v size=%d tel=%v", dropped, size, fitted.Telemetry)
	}
	// Over tight budget drops telemetry and preserves facts.
	withoutTel, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	trimmed, dropped, overSize := AttachTelemetryWithinBudget(result, nil, tel, len(withoutTel))
	if !dropped || trimmed.Telemetry != nil || overSize <= len(withoutTel) {
		t.Fatalf("expected over-budget drop: dropped=%v overSize=%d cap=%d", dropped, overSize, len(withoutTel))
	}
	if len(trimmed.Facts) != len(result.Facts) {
		t.Fatalf("facts lost on telemetry drop: got %d want %d", len(trimmed.Facts), len(result.Facts))
	}
	// Invalid cursor on retryable result drops cleanly.
	retryResult := failureResult(testClaim(), testObservedAt(), Failure{Class: FailureRetryable}, time.Second)
	badUpdate := &scopecursor.Update{CursorValue: "x"}
	if _, dropped, _ := AttachTelemetryWithinBudget(retryResult, badUpdate, tel, def); !dropped {
		t.Fatal("expected marshal error on invalid cursor to drop telemetry cleanly")
	}
}

func TestHandlerWithOTELBootstrapRecordsMetricsSpansAndCanonicalLogs(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")

	scenario := loadScenario(t, "degraded")
	req := scenario.requestFor()
	req.TraceContext = &sdk.TraceContext{
		Traceparent: "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
	}

	var logBuf bytes.Buffer
	tracedCtx, rt, err := sdkotel.BootstrapCollector(context.Background(), sdkotel.CollectorConfig{
		ServiceName:            "eshu-collector-jira",
		LogWriter:              &logBuf,
		DisableGlobalProviders: true,
	}, req.SDKRequest())
	if err != nil {
		t.Fatalf("BootstrapCollector() error = %v", err)
	}
	sr := tracetest.NewSpanRecorder()
	rt.TracerProvider.RegisterSpanProcessor(sr)

	handler, _, _ := scenario.handlerFor()
	handler.Logger = rt.Logger
	handler.Meter = rt.Meter("")
	handler.Tracer = rt.Tracer("")
	// Use a real HTTPClient backed by the replay transport so OnRequest metrics run too.
	handler.NewClient = func(target TargetConfig) (EvidenceClient, error) {
		base, transport, _ := scenario.handlerFor()
		_ = base
		m := newClaimMetrics(handler.Meter)
		return NewHTTPClient(HTTPClientConfig{
			BaseURL:   target.BaseURL,
			Email:     target.Email,
			Token:     target.Token,
			Client:    transport.client(),
			OnRequest: m.recordAPIRequest,
		})
	}

	result, _ := handler.HandleWithCursor(tracedCtx, req)
	if result.State != sdk.ResultPartial {
		t.Fatalf("State = %q, want partial", result.State)
	}

	tel, err := rt.CollectTelemetry(context.WithoutCancel(tracedCtx))
	if err != nil {
		t.Fatalf("CollectTelemetry() error = %v", err)
	}
	if err := rt.Shutdown(context.WithoutCancel(tracedCtx)); err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}
	if tel == nil {
		t.Fatal("expected non-nil telemetry")
	}
	result.Telemetry = tel
	mustValidate(t, result)

	seenMetrics := map[string]bool{}
	for _, c := range tel.Counters {
		seenMetrics[c.Name] = true
		if !strings.HasPrefix(c.Name, MetricsPrefix) {
			t.Errorf("counter %q missing prefix %q", c.Name, MetricsPrefix)
		}
	}
	for _, h := range tel.Histograms {
		seenMetrics[h.Name] = true
		if !strings.HasPrefix(h.Name, MetricsPrefix) {
			t.Errorf("histogram %q missing prefix %q", h.Name, MetricsPrefix)
		}
		if h.Unit == "s" && !slices.Equal(h.Bounds, durationSecondsBuckets) {
			t.Errorf("histogram %q bounds = %v, want durationSecondsBuckets", h.Name, h.Bounds)
		}
		if h.Unit == "By" && !slices.Equal(h.Bounds, resultBytesBuckets) {
			t.Errorf("histogram %q bounds = %v, want resultBytesBuckets", h.Name, h.Bounds)
		}
	}
	for _, want := range []string{
		MetricClaimsTotal,
		MetricClaimDurationSeconds,
		MetricFactsEmittedTotal,
		MetricAPIPagesTotal,
		MetricAPIRequestsTotal,
		MetricAPIRequestDurationSeconds,
		MetricMetadataWarningsTotal,
		MetricCursorDecisionsTotal,
		MetricResultBytes,
	} {
		if !seenMetrics[want] {
			t.Errorf("missing expected metric %q in %v", want, seenMetrics)
		}
	}

	// Verify both spans ended with Ok status and valid trace linkage.
	var sawObserve, sawFetch bool
	for _, sp := range sr.Ended() {
		switch sp.Name() {
		case thirdparty.SpanJiraObserve:
			sawObserve = true
			if sp.Status().Code != codes.Ok {
				t.Errorf("observe status = %+v", sp.Status())
			}
		case thirdparty.SpanJiraFetch:
			sawFetch = true
			if sp.Status().Code != codes.Ok {
				t.Errorf("fetch status = %+v", sp.Status())
			}
		}
	}
	if !sawObserve || !sawFetch {
		t.Fatalf("missing spans: observe=%v fetch=%v", sawObserve, sawFetch)
	}
	if !strings.Contains(logBuf.String(), `"trace_id":"4bf92f3577b34da6a3ce929d0e0e4736"`) {
		t.Fatalf("stderr logs missing inherited trace_id:\n%s", logBuf.String())
	}
}

func TestHandlerWithOTELBootstrapLogsConfigAndFailurePaths(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")

	for _, name := range []string{"invalid_config", "rate_limited", "deadline"} {
		t.Run(name, func(t *testing.T) {
			scenario := loadScenario(t, "basic")
			req := scenario.requestFor()
			if name == "invalid_config" {
				delete(scenario.Env, "JIRA_TOKEN")
			}
			if name == "deadline" {
				req.Claim.Deadline = scenario.Now.Add(-time.Minute)
			}
			if name == "rate_limited" {
				scenario = loadScenario(t, "failure_rate_limited")
				req = scenario.requestFor()
			}
			var logBuf bytes.Buffer
			ctx, rt, err := sdkotel.BootstrapCollector(context.Background(), sdkotel.CollectorConfig{
				ServiceName:            "eshu-collector-jira",
				LogWriter:              &logBuf,
				DisableGlobalProviders: true,
			}, req.SDKRequest())
			if err != nil {
				t.Fatal(err)
			}
			sr := tracetest.NewSpanRecorder()
			rt.TracerProvider.RegisterSpanProcessor(sr)

			handler, _, _ := scenario.handlerFor()
			handler.Logger = rt.Logger
			handler.Meter = rt.Meter("")
			handler.Tracer = rt.Tracer("")
			result, _ := handler.HandleWithCursor(ctx, req)
			tel, err := rt.CollectTelemetry(context.WithoutCancel(ctx))
			if err != nil {
				t.Fatal(err)
			}
			_ = rt.Shutdown(context.WithoutCancel(ctx))
			result.Telemetry = tel
			mustValidate(t, result)

			var sawErrorSpan bool
			for _, sp := range sr.Ended() {
				if sp.Name() == thirdparty.SpanJiraObserve && sp.Status().Code == codes.Error {
					sawErrorSpan = true
				}
			}
			if !sawErrorSpan {
				t.Fatalf("%s: expected jira.observe span with codes.Error", name)
			}
			if !strings.Contains(logBuf.String(), `"severity_text":"WARN"`) {
				t.Fatalf("%s: expected canonical WARN log on stderr:\n%s", name, logBuf.String())
			}
		})
	}
}

func TestParseRequestRejectsHostileProtocolAndTraceContextWithoutEcho(t *testing.T) {
	t.Parallel()

	const hostile = "SUPER_SECRET_HOSTILE_VALUE_123"
	cases := map[string]string{
		"hostile protocol": `{"protocol_version":"` + hostile + `"}`,
		"hostile trace": requestJSON(t, func(doc map[string]any) {
			doc["trace_context"] = map[string]any{"traceparent": hostile}
		}),
		"hostile collector kind": requestJSON(t, func(doc map[string]any) {
			doc["claim"].(map[string]any)["collector_kind"] = hostile
		}),
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseRequest(strings.NewReader(input))
			if err == nil {
				t.Fatal("ParseRequest() error = nil, want rejection")
			}
			if strings.Contains(err.Error(), hostile) {
				t.Fatalf("ParseRequest() error echoed hostile input: %v", err)
			}
		})
	}
}

func TestLogCursorDecisionUsesCanonicalSlogAndSDKLogDecisionContext(t *testing.T) {
	t.Parallel()

	// Nil logger and nil fallback is a safe no-op.
	LogCursorDecision(context.Background(), nil, nil, scopecursor.DecisionMiss, reasonNoCursor)

	traceID, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	spanID, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	tracedCtx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: traceID, SpanID: spanID, TraceFlags: trace.FlagsSampled,
	}))
	bootstrap, err := telemetrycontract.NewBootstrap("eshu-collector-jira")
	if err != nil {
		t.Fatalf("NewBootstrap() error = %v", err)
	}

	cases := []struct {
		name          string
		decision      scopecursor.Decision
		reason        string
		wantDecision  string
		wantReason    string
		wantEventName bool
	}{
		{"sdk invalid reason", scopecursor.DecisionIgnoredInvalid, scopecursor.InvalidReasonBoundsExceeded, "ignored_invalid", "bounds_exceeded", false},
		{"sdk empty reason omitted", scopecursor.DecisionAdvanced, "", "advanced", "", false},
		{"sdk hostile decision normalized", scopecursor.Decision("HOSTILE_DEC"), "", "other", "", false},
		{"jira closed reason", scopecursor.DecisionUnchanged, reasonProbeUnchanged, "unchanged", reasonProbeUnchanged, true},
		{"hostile decision and reason normalized", scopecursor.Decision("HOSTILE_DEC"), "HOSTILE_SECRET_REASON", "other", "other", true},
	}

	for _, useNilLogger := range []bool{false, true} {
		for _, tc := range cases {
			var buf bytes.Buffer
			var logger *slog.Logger
			var fallback io.Writer = &buf
			if !useNilLogger {
				logger = telemetrycontract.NewLoggerWithWriter(bootstrap, "collector", "collector", &buf)
				fallback = nil
			}
			LogCursorDecision(tracedCtx, logger, fallback, tc.decision, tc.reason)
			raw := buf.String()
			if strings.Contains(raw, "HOSTILE_") {
				t.Fatalf("%s (nilLogger=%v): leaked hostile token:\n%s", tc.name, useNilLogger, raw)
			}
			var rec map[string]any
			if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &rec); err != nil {
				t.Fatalf("%s (nilLogger=%v): not JSON: %v\n%s", tc.name, useNilLogger, err, raw)
			}
			ts, _ := rec["timestamp"].(string)
			if ts == "" || rec["severity_text"] != "INFO" || rec["message"] != "scope_cursor" ||
				rec["service_name"] != "eshu-collector-jira" || rec["component"] != "collector" ||
				rec["runtime_role"] != "collector" || rec["trace_id"] != traceID.String() || rec["span_id"] != spanID.String() {
				t.Fatalf("%s (nilLogger=%v): missing canonical/trace fields: %v", tc.name, useNilLogger, rec)
			}
			if rec["event"] != "scope_cursor" || rec["cursor_decision"] != tc.wantDecision {
				t.Fatalf("%s (nilLogger=%v): event/decision mismatch: %v", tc.name, useNilLogger, rec)
			}
			gotReason, hasReason := rec["reason"]
			if (tc.wantReason == "" && hasReason) || (tc.wantReason != "" && gotReason != tc.wantReason) {
				t.Fatalf("%s (nilLogger=%v): reason=%v (present=%v), want %q", tc.name, useNilLogger, gotReason, hasReason, tc.wantReason)
			}
			gotEventName, hasEventName := rec["event_name"]
			if hasEventName != tc.wantEventName || (tc.wantEventName && gotEventName != "scope_cursor") {
				t.Fatalf("%s (nilLogger=%v): event_name=%v (present=%v), want present=%v", tc.name, useNilLogger, gotEventName, hasEventName, tc.wantEventName)
			}
		}
	}
}
