// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	sdkotel "github.com/eshu-hq/eshu-sdk/otel"
	"github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract/thirdparty"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	collector "github.com/eshu-hq/eshu-collector-jira/internal/collector"
	"github.com/eshu-hq/eshu-collector-jira/internal/scopecursor"
)

const (
	testTraceID      = "4bf92f3577b34da6a3ce929d0e0e4736"
	testParentSpanID = "00f067aa0ba902b7"
	testTraceparent  = "00-" + testTraceID + "-" + testParentSpanID + "-01"
	testTracestate   = "eshu=active"
)

var defaultOTELMillisBuckets = []float64{0, 5, 10, 25, 50, 75, 100, 250, 500, 750, 1000, 2500, 5000, 7500, 10000}

func requestJSONWithOptions(t *testing.T, baseURL string, tc *sdk.TraceContext, limits map[string]any) string {
	t.Helper()
	cfg := map[string]any{
		"site_id":   "fixture.invalid",
		"base_url":  baseURL,
		"token_env": "JIRA_TOKEN",
		"email_env": "JIRA_EMAIL",
		"jql":       "project = ESHU",
	}
	if limits != nil {
		cfg["limits"] = limits
	}
	raw, err := json.Marshal(collector.Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           claim(),
		Contract:        collector.Contract(),
		Config:          cfg,
		TraceContext:    tc,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func decodeWireResult(t *testing.T, stdout []byte) wireOut {
	t.Helper()
	var out wireOut
	dec := json.NewDecoder(bytes.NewReader(stdout))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("decode wire result: %v\n%s", err, string(stdout))
	}
	if dec.More() {
		t.Fatal("stdout contains more than one JSON document")
	}
	return out
}

func parseLogLines(t *testing.T, stderr string) []map[string]any {
	t.Helper()
	trimmed := strings.TrimSpace(stderr)
	if trimmed == "" {
		return nil
	}
	rawLines := strings.Split(trimmed, "\n")
	parsed := make([]map[string]any, 0, len(rawLines))
	for _, line := range rawLines {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("stderr line is not valid JSON: %v\n%s", err, line)
		}
		parsed = append(parsed, entry)
	}
	return parsed
}

func findSpan(spans []sdktrace.ReadOnlySpan, name string) sdktrace.ReadOnlySpan {
	for _, sp := range spans {
		if sp.Name() == name {
			return sp
		}
	}
	return nil
}

type spyingRuntime struct {
	inner             *sdkotel.CollectorRuntime
	collectCtxErr     error
	shutdownCtxErr    error
	collectCalled     bool
	shutdownCalled    bool
	injectCollectErr  error
	injectShutdownErr error
}

func (s *spyingRuntime) CollectTelemetry(ctx context.Context) (*sdk.Telemetry, error) {
	s.collectCalled = true
	s.collectCtxErr = ctx.Err()
	if s.injectCollectErr != nil {
		return nil, s.injectCollectErr
	}
	return s.inner.CollectTelemetry(ctx)
}

func (s *spyingRuntime) Shutdown(ctx context.Context) error {
	s.shutdownCalled = true
	s.shutdownCtxErr = ctx.Err()
	if s.injectShutdownErr != nil {
		_ = s.inner.Shutdown(ctx)
		return s.injectShutdownErr
	}
	return s.inner.Shutdown(ctx)
}

func TestRunClaimExtractsTraceContextAndEmitsSpansMetricsAndCanonicalLogs(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("TRACEPARENT", "")
	t.Setenv("TRACESTATE", "")

	server := fakeJira(t)
	sr := tracetest.NewSpanRecorder()
	req := requestJSONWithOptions(t, server.URL, &sdk.TraceContext{
		Traceparent: testTraceparent,
		Tracestate:  testTracestate,
	}, nil)

	var stdout, stderr bytes.Buffer
	err := runClaimWithOptions(context.Background(), []string{"--sdk-stdio"}, strings.NewReader(req), &stdout, &stderr, getenv, claimOptions{
		now:                    time.Now,
		disableGlobalProviders: true,
		spanProcessor:          sr,
	})
	if err != nil {
		t.Fatalf("runClaimWithOptions() error = %v", err)
	}

	out := decodeWireResult(t, stdout.Bytes())
	if out.State != sdk.ResultComplete {
		t.Fatalf("State = %q, want complete", out.State)
	}
	if _, err := sdk.NewValidator(collector.Contract()).ValidateResult(out.Result); err != nil {
		t.Fatalf("ValidateResult() error = %v", err)
	}
	if out.Telemetry == nil || len(out.Telemetry.Counters) == 0 || len(out.Telemetry.Histograms) == 0 {
		t.Fatalf("Result.Telemetry = %+v, want populated counters and histograms", out.Telemetry)
	}

	for _, c := range out.Telemetry.Counters {
		if !strings.HasPrefix(c.Name, collector.MetricsPrefix) {
			t.Errorf("counter %q missing prefix %q", c.Name, collector.MetricsPrefix)
		}
	}
	for _, h := range out.Telemetry.Histograms {
		if !strings.HasPrefix(h.Name, collector.MetricsPrefix) {
			t.Errorf("histogram %q missing prefix %q", h.Name, collector.MetricsPrefix)
		}
		if len(h.Bounds) == 0 || slices.Equal(h.Bounds, defaultOTELMillisBuckets) {
			t.Errorf("histogram %q uses invalid/default bounds %v", h.Name, h.Bounds)
		}
	}

	ended := sr.Ended()
	obsSpan := findSpan(ended, thirdparty.SpanJiraObserve)
	fetchSpan := findSpan(ended, thirdparty.SpanJiraFetch)
	if obsSpan == nil || fetchSpan == nil {
		t.Fatalf("ended spans = %d, want both %q and %q", len(ended), thirdparty.SpanJiraObserve, thirdparty.SpanJiraFetch)
	}
	if obsSpan.SpanContext().TraceID().String() != testTraceID || obsSpan.Parent().SpanID().String() != testParentSpanID {
		t.Fatalf("observe span trace/parent = (%s, %s), want (%s, %s)",
			obsSpan.SpanContext().TraceID(), obsSpan.Parent().SpanID(), testTraceID, testParentSpanID)
	}
	if fetchSpan.SpanContext().TraceID().String() != testTraceID || fetchSpan.Parent().SpanID() != obsSpan.SpanContext().SpanID() {
		t.Fatalf("fetch span parent = %s, want observe span %s", fetchSpan.Parent().SpanID(), obsSpan.SpanContext().SpanID())
	}
	if obsSpan.Status().Code != codes.Ok || fetchSpan.Status().Code != codes.Ok {
		t.Fatalf("span statuses = (%v, %v), want Ok", obsSpan.Status(), fetchSpan.Status())
	}

	lines := parseLogLines(t, stderr.String())
	if len(lines) != 2 {
		t.Fatalf("stderr lines = %d, want 2:\n%s", len(lines), stderr.String())
	}
	for _, entry := range lines {
		if entry["service_name"] != serviceName || entry["component"] != componentName || entry["runtime_role"] != runtimeRole {
			t.Errorf("log missing canonical service identity: %v", entry)
		}
		if entry["trace_id"] != testTraceID {
			t.Errorf("log trace_id = %v, want %s", entry["trace_id"], testTraceID)
		}
		if entry["span_id"] == "" || entry["span_id"] == testParentSpanID {
			t.Errorf("log span_id = %v, want child span id", entry["span_id"])
		}
		if entry["timestamp"] == "" || entry["severity_text"] == "" || entry["message"] == "" {
			t.Errorf("log missing canonical timestamp/severity/message: %v", entry)
		}
	}
}

func TestRunClaimFallsBackToEnvTraceparent(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("TRACEPARENT", testTraceparent)
	t.Setenv("TRACESTATE", testTracestate)

	server := fakeJira(t)
	sr := tracetest.NewSpanRecorder()
	req := requestJSONWithOptions(t, server.URL, nil, nil)

	var stdout, stderr bytes.Buffer
	err := runClaimWithOptions(context.Background(), nil, strings.NewReader(req), &stdout, &stderr, getenv, claimOptions{
		now:                    time.Now,
		disableGlobalProviders: true,
		spanProcessor:          sr,
	})
	if err != nil {
		t.Fatalf("runClaimWithOptions() error = %v", err)
	}

	obsSpan := findSpan(sr.Ended(), thirdparty.SpanJiraObserve)
	if obsSpan == nil || obsSpan.SpanContext().TraceID().String() != testTraceID || obsSpan.Parent().SpanID().String() != testParentSpanID {
		t.Fatalf("env fallback trace context not inherited: %+v", obsSpan)
	}
	for _, entry := range parseLogLines(t, stderr.String()) {
		if entry["trace_id"] != testTraceID {
			t.Fatalf("log trace_id = %v, want env fallback %s", entry["trace_id"], testTraceID)
		}
	}
}

func TestRunClaimFailureSetsErrorStatusOnBracketedSpans(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/rest/api/3/field/search" || r.URL.Path == "/rest/api/3/myself" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"values":[],"isLast":true}`)
			return
		}
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"errorMessages":["slow down SECRET_BODY"]}`)
	}))
	t.Cleanup(srv.Close)

	sr := tracetest.NewSpanRecorder()
	req := requestJSONWithOptions(t, srv.URL, &sdk.TraceContext{Traceparent: testTraceparent}, nil)
	var stdout, stderr bytes.Buffer
	err := runClaimWithOptions(context.Background(), nil, strings.NewReader(req), &stdout, &stderr, getenv, claimOptions{
		now:                    time.Now,
		disableGlobalProviders: true,
		spanProcessor:          sr,
	})
	if err != nil {
		t.Fatalf("runClaimWithOptions() error = %v", err)
	}

	out := decodeWireResult(t, stdout.Bytes())
	if out.State != sdk.ResultRetryable || out.Statuses[0].FailureClass != collector.FailureRateLimited {
		t.Fatalf("result = %+v, want retryable rate_limited", out.Result)
	}
	if out.Telemetry == nil {
		t.Fatal("failed claim should still carry bounded Result.Telemetry")
	}
	obsSpan := findSpan(sr.Ended(), thirdparty.SpanJiraObserve)
	fetchSpan := findSpan(sr.Ended(), thirdparty.SpanJiraFetch)
	if obsSpan == nil || fetchSpan == nil {
		t.Fatalf("ended spans = %d, want both observe and fetch", len(sr.Ended()))
	}
	if obsSpan.Status().Code != codes.Error || obsSpan.Status().Description != collector.FailureRateLimited {
		t.Fatalf("observe span status = %+v, want Error/rate_limited", obsSpan.Status())
	}
	if fetchSpan.Status().Code != codes.Error || fetchSpan.Status().Description != collector.FailureRateLimited {
		t.Fatalf("fetch span status = %+v, want Error/rate_limited", fetchSpan.Status())
	}
	if strings.Contains(stderr.String(), "SECRET_BODY") || strings.Contains(stdout.String(), "SECRET_BODY") {
		t.Fatal("provider error body leaked")
	}
}

func TestRunClaimPostTelemetryByteCapDropsTelemetryAndPreservesFacts(t *testing.T) {
	t.Parallel()

	server := fakeJira(t)

	var baseOut, baseErr bytes.Buffer
	baseReq := requestJSONWithOptions(t, server.URL, nil, nil)
	if err := runClaimWithOptions(context.Background(), nil, strings.NewReader(baseReq), &baseOut, &baseErr, getenv, claimOptions{
		now:                    time.Now,
		disableGlobalProviders: true,
	}); err != nil {
		t.Fatalf("baseline run error = %v", err)
	}
	withTel := decodeWireResult(t, baseOut.Bytes())
	if withTel.Telemetry == nil || len(withTel.Facts) == 0 {
		t.Fatalf("baseline must emit facts and telemetry: facts=%d tel=%v", len(withTel.Facts), withTel.Telemetry)
	}
	withTelBytes, err := scopecursor.MarshalResult(withTel.Result, withTel.Cursor)
	if err != nil {
		t.Fatal(err)
	}
	noTelResult := withTel.Result
	noTelResult.Telemetry = nil
	noTelBytes, err := scopecursor.MarshalResult(noTelResult, withTel.Cursor)
	if err != nil {
		t.Fatal(err)
	}
	if len(withTelBytes) <= len(noTelBytes) {
		t.Fatalf("expected telemetry to add bytes: with=%d without=%d", len(withTelBytes), len(noTelBytes))
	}

	tightCap := len(noTelBytes) + (len(withTelBytes)-len(noTelBytes))/2
	tightReq := requestJSONWithOptions(t, server.URL, &sdk.TraceContext{Traceparent: testTraceparent}, map[string]any{
		"maxResultBytes": tightCap,
	})
	var stdout, stderr bytes.Buffer
	if err := runClaimWithOptions(context.Background(), nil, strings.NewReader(tightReq), &stdout, &stderr, getenv, claimOptions{
		now:                    time.Now,
		disableGlobalProviders: true,
	}); err != nil {
		t.Fatalf("tight-budget run error = %v", err)
	}

	got := decodeWireResult(t, stdout.Bytes())
	if got.State != sdk.ResultComplete || len(got.Facts) != len(withTel.Facts) || got.Telemetry != nil {
		t.Fatalf("got state=%q facts=%d tel=%v, want complete with %d facts and nil telemetry",
			got.State, len(got.Facts), got.Telemetry, len(withTel.Facts))
	}
	if encodedLen := len(bytes.TrimSpace(stdout.Bytes())); encodedLen > tightCap {
		t.Fatalf("stdout encoded bytes = %d, exceeds tightCap %d", encodedLen, tightCap)
	}

	var sawWarn bool
	for _, entry := range parseLogLines(t, stderr.String()) {
		if entry["event_name"] == "jira.telemetry" &&
			entry["severity_text"] == "WARN" &&
			entry["reason"] == "result_budget_exceeded" {
			sawWarn = true
		}
	}
	if !sawWarn {
		t.Fatalf("stderr missing canonical WARN for dropped telemetry:\n%s", stderr.String())
	}
}

func TestRunClaimCanceledContextStillCollectsTelemetryAndShutsDown(t *testing.T) {
	t.Parallel()

	server := fakeJira(t)
	sr := tracetest.NewSpanRecorder()
	var spy *spyingRuntime

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	req := requestJSONWithOptions(t, server.URL, &sdk.TraceContext{Traceparent: testTraceparent}, nil)
	var stdout, stderr bytes.Buffer
	err := runClaimWithOptions(canceledCtx, nil, strings.NewReader(req), &stdout, &stderr, getenv, claimOptions{
		now:                    time.Now,
		disableGlobalProviders: true,
		spanProcessor:          sr,
		wrapRuntime: func(rt *sdkotel.CollectorRuntime) telemetryRuntime {
			spy = &spyingRuntime{inner: rt}
			return spy
		},
	})
	if err != nil {
		t.Fatalf("runClaimWithOptions(canceled) error = %v", err)
	}

	out := decodeWireResult(t, stdout.Bytes())
	if out.State != sdk.ResultRetryable {
		t.Fatalf("State = %q, want retryable on canceled context", out.State)
	}
	if out.Telemetry == nil || len(out.Telemetry.Counters) == 0 {
		t.Fatalf("canceled context should still attach valid Result.Telemetry, got %+v", out.Telemetry)
	}
	if _, err := sdk.NewValidator(collector.Contract()).ValidateResult(out.Result); err != nil {
		t.Fatalf("ValidateResult() error = %v", err)
	}
	if spy == nil || !spy.collectCalled || !spy.shutdownCalled {
		t.Fatalf("expected both CollectTelemetry and Shutdown to be called: %+v", spy)
	}
	if spy.collectCtxErr != nil {
		t.Fatalf("CollectTelemetry received canceled context: %v", spy.collectCtxErr)
	}
	if spy.shutdownCtxErr != nil {
		t.Fatalf("Shutdown received canceled context: %v", spy.shutdownCtxErr)
	}
	obsSpan := findSpan(sr.Ended(), thirdparty.SpanJiraObserve)
	if obsSpan == nil || obsSpan.Status().Code != codes.Error || obsSpan.SpanContext().TraceID().String() != testTraceID {
		t.Fatalf("observe span after canceled context = %+v, want ended Error span with inherited trace_id", obsSpan)
	}
}
