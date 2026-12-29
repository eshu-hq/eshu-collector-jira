// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"encoding/json"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract/thirdparty"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu-collector-jira/internal/scopecursor"
)

// Bounded metric names emitted under the manifest's eshu_dp_jira_collector_
// prefix into collector.Result.Telemetry.
const (
	MetricClaimsTotal               = MetricsPrefix + "claims_total"
	MetricClaimDurationSeconds      = MetricsPrefix + "claim_duration_seconds"
	MetricFactsEmittedTotal         = MetricsPrefix + "facts_emitted_total"
	MetricAPIPagesTotal             = MetricsPrefix + "api_pages_total"
	MetricAPIRequestsTotal          = MetricsPrefix + "api_requests_total"
	MetricAPIRequestDurationSeconds = MetricsPrefix + "api_request_duration_seconds"
	MetricMetadataWarningsTotal     = MetricsPrefix + "metadata_warnings_total"
	MetricCursorDecisionsTotal      = MetricsPrefix + "cursor_decisions_total"
	MetricResultBytes               = MetricsPrefix + "result_bytes"
)

var (
	// Explicit seconds boundaries for latency histograms (never OTEL default ms buckets).
	durationSecondsBuckets = []float64{
		0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300,
	}
	// Explicit byte boundaries for encoded result sizes.
	resultBytesBuckets = []float64{
		256, 1024, 4096, 16384, 65536, 262144, 1048576, 3145728, 4194304,
	}
)

// claimMetrics holds bounded OTEL instruments recorded for one claim. A nil
// receiver is a no-op so unit tests without a Meter stay deterministic.
type claimMetrics struct {
	claimsTotal       metric.Int64Counter
	claimDurationSec  metric.Float64Histogram
	factsEmittedTotal metric.Int64Counter
	apiPagesTotal     metric.Int64Counter
	apiRequestsTotal  metric.Int64Counter
	apiRequestDurSec  metric.Float64Histogram
	metadataWarnings  metric.Int64Counter
	cursorDecisions   metric.Int64Counter
	resultBytes       metric.Int64Histogram
}

func newClaimMetrics(meter metric.Meter) *claimMetrics {
	if meter == nil {
		return nil
	}
	m := &claimMetrics{}
	m.claimsTotal, _ = meter.Int64Counter(MetricClaimsTotal, metric.WithUnit("{claim}"))
	m.claimDurationSec, _ = meter.Float64Histogram(
		MetricClaimDurationSeconds,
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(durationSecondsBuckets...),
	)
	m.factsEmittedTotal, _ = meter.Int64Counter(MetricFactsEmittedTotal, metric.WithUnit("{fact}"))
	m.apiPagesTotal, _ = meter.Int64Counter(MetricAPIPagesTotal, metric.WithUnit("{page}"))
	m.apiRequestsTotal, _ = meter.Int64Counter(MetricAPIRequestsTotal, metric.WithUnit("{request}"))
	m.apiRequestDurSec, _ = meter.Float64Histogram(
		MetricAPIRequestDurationSeconds,
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(durationSecondsBuckets...),
	)
	m.metadataWarnings, _ = meter.Int64Counter(MetricMetadataWarningsTotal, metric.WithUnit("{warning}"))
	m.cursorDecisions, _ = meter.Int64Counter(MetricCursorDecisionsTotal, metric.WithUnit("{decision}"))
	m.resultBytes, _ = meter.Int64Histogram(
		MetricResultBytes,
		metric.WithUnit("By"),
		metric.WithExplicitBucketBoundaries(resultBytesBuckets...),
	)
	return m
}

func (m *claimMetrics) recordClaim(
	ctx context.Context,
	state sdk.ResultState,
	failureClass string,
	duration time.Duration,
	encodedBytes int,
) {
	if m == nil {
		return
	}
	stateLabel := allowResultState(state)
	classLabel := allowFailureClass(failureClass)
	if m.claimsTotal != nil {
		m.claimsTotal.Add(ctx, 1, metric.WithAttributes(
			attribute.String("state", stateLabel),
			attribute.String("failure_class", classLabel),
		))
	}
	if m.claimDurationSec != nil {
		sec := duration.Seconds()
		if sec < 0 {
			sec = 0
		}
		m.claimDurationSec.Record(ctx, sec, metric.WithAttributes(
			attribute.String("state", stateLabel),
		))
	}
	if m.resultBytes != nil && encodedBytes >= 0 {
		m.resultBytes.Record(ctx, int64(encodedBytes), metric.WithAttributes(
			attribute.String("state", stateLabel),
		))
	}
}

func (m *claimMetrics) recordFacts(ctx context.Context, facts []sdk.Fact) {
	if m == nil || m.factsEmittedTotal == nil || len(facts) == 0 {
		return
	}
	counts := make(map[string]int64, len(FactKinds()))
	for _, fact := range facts {
		counts[allowFactKind(fact.Kind)]++
	}
	for kind, count := range counts {
		m.factsEmittedTotal.Add(ctx, count, metric.WithAttributes(
			attribute.String("kind", kind),
		))
	}
}

func (m *claimMetrics) recordPages(ctx context.Context, stats CollectionStats) {
	if m == nil || m.apiPagesTotal == nil {
		return
	}
	for _, surface := range []struct {
		name  string
		pages int
	}{
		{"search", stats.SearchPages},
		{"changelog", stats.ChangelogPages},
		{"remote_links", stats.RemoteLinkPages},
		{"dev_status", stats.DevStatusPages},
		{"metadata", stats.MetadataPages},
	} {
		if surface.pages > 0 {
			m.apiPagesTotal.Add(ctx, int64(surface.pages), metric.WithAttributes(
				attribute.String("surface", allowPageSurface(surface.name)),
			))
		}
	}
}

func (m *claimMetrics) recordWarnings(ctx context.Context, facts []sdk.Fact) {
	if m == nil || m.metadataWarnings == nil || len(facts) == 0 {
		return
	}
	counts := map[string]int64{}
	for _, fact := range facts {
		if fact.Kind != FactKindMetadataWarning {
			continue
		}
		reason, _ := fact.Payload["reason"].(string)
		counts[allowWarningReason(reason)]++
	}
	for reason, count := range counts {
		m.metadataWarnings.Add(ctx, count, metric.WithAttributes(
			attribute.String("reason", reason),
		))
	}
}

func (m *claimMetrics) recordCursorDecision(ctx context.Context, decision scopecursor.Decision) {
	if m == nil || m.cursorDecisions == nil || decision == "" {
		return
	}
	m.cursorDecisions.Add(ctx, 1, metric.WithAttributes(
		attribute.String("decision", allowCursorDecision(decision)),
	))
}

func (m *claimMetrics) recordAPIRequest(ctx context.Context, operation string, err error, duration time.Duration) {
	if m == nil {
		return
	}
	attrs := metric.WithAttributes(
		attribute.String("operation", allowOperation(operation)),
		attribute.String("outcome", allowRequestOutcome(err)),
	)
	if m.apiRequestsTotal != nil {
		m.apiRequestsTotal.Add(ctx, 1, attrs)
	}
	if m.apiRequestDurSec != nil {
		sec := duration.Seconds()
		if sec < 0 {
			sec = 0
		}
		m.apiRequestDurSec.Record(ctx, sec, attrs)
	}
}

func startObserveSpan(ctx context.Context, tracer trace.Tracer, attempt int) (context.Context, trace.Span) {
	if tracer == nil {
		return ctx, nil
	}
	return tracer.Start(ctx, thirdparty.SpanJiraObserve, trace.WithAttributes(
		attribute.Int("jira.attempt", attempt),
	))
}

func finishObserveSpan(span trace.Span, result sdk.Result, failureClass string, decision scopecursor.Decision) {
	if span == nil {
		return
	}
	attrs := []attribute.KeyValue{
		attribute.String("jira.result_state", allowResultState(result.State)),
		attribute.Int("jira.facts_emitted", len(result.Facts)),
	}
	if decision != "" {
		attrs = append(attrs, attribute.String("jira.cursor_decision", allowCursorDecision(decision)))
	}
	if failureClass != "" {
		boundedClass := allowFailureClass(failureClass)
		attrs = append(attrs, attribute.String("jira.failure_class", boundedClass))
		span.SetStatus(codes.Error, boundedClass)
	} else if result.State == sdk.ResultRetryable || result.State == sdk.ResultTerminal {
		boundedClass := allowFailureClass(firstFailureClass(result))
		attrs = append(attrs, attribute.String("jira.failure_class", boundedClass))
		span.SetStatus(codes.Error, boundedClass)
	} else {
		span.SetStatus(codes.Ok, "")
	}
	span.SetAttributes(attrs...)
	span.End()
}

func startFetchSpan(ctx context.Context, tracer trace.Tracer, mode string) (context.Context, trace.Span) {
	if tracer == nil {
		return ctx, nil
	}
	return tracer.Start(ctx, thirdparty.SpanJiraFetch, trace.WithAttributes(
		attribute.String("jira.fetch_mode", allowFetchMode(mode)),
	))
}

func finishFetchSpan(span trace.Span, stats CollectionStats, failure Failure, failed bool) {
	if span == nil {
		return
	}
	attrs := []attribute.KeyValue{
		attribute.Int(thirdparty.SpanAttrJiraSearchPages, stats.SearchPages),
		attribute.Int(thirdparty.SpanAttrJiraChangelogPages, stats.ChangelogPages),
		attribute.Int(thirdparty.SpanAttrJiraRemoteLinkPages, stats.RemoteLinkPages),
		attribute.Int(thirdparty.SpanAttrJiraIssuesEmitted, stats.IssuesEmitted),
		attribute.Int(thirdparty.SpanAttrJiraChangelogEventsEmitted, stats.ChangelogEventsEmitted),
		attribute.Int(thirdparty.SpanAttrJiraRemoteLinksEmitted, stats.RemoteLinksEmitted),
		attribute.Int(thirdparty.SpanAttrJiraRemoteLinksRejected, stats.RemoteLinksRejected),
		attribute.Int(thirdparty.SpanAttrJiraUnsupportedProviderLinks, stats.UnsupportedProviderLinks),
		attribute.Int(thirdparty.SpanAttrJiraMetadataPages, stats.MetadataPages),
		attribute.Int(thirdparty.SpanAttrJiraMetadataObjectsScanned, stats.MetadataObjectsScanned),
		attribute.Int(thirdparty.SpanAttrJiraMetadataObjectsEmitted, stats.MetadataObjectsEmitted),
		attribute.Int(thirdparty.SpanAttrJiraUnsupportedMetadata, stats.UnsupportedMetadata),
		attribute.Int(thirdparty.SpanAttrJiraPermissionHiddenMetadata, stats.PermissionHiddenMetadata),
		attribute.Int(thirdparty.SpanAttrJiraStaleMetadata, stats.StaleMetadata),
		attribute.Int(thirdparty.SpanAttrJiraMetadataRedactions, stats.MetadataRedactions),
		attribute.Int(thirdparty.SpanAttrJiraPartialFailures, stats.PartialFailures),
		attribute.Int(thirdparty.SpanAttrJiraRateLimits, stats.RateLimits),
		attribute.Int(thirdparty.SpanAttrJiraRetryAfterSeconds, stats.RetryAfterSeconds),
		attribute.Int(thirdparty.SpanAttrJiraStaleWindows, stats.StaleWindows),
	}
	if failed {
		boundedClass := allowFailureClass(failure.Class)
		attrs = append(attrs, attribute.String("jira.failure_class", boundedClass))
		if failure.Operation != "" {
			attrs = append(attrs, attribute.String("jira.operation", allowOperation(failure.Operation)))
		}
		if failure.HTTPStatus >= 100 && failure.HTTPStatus <= 599 {
			attrs = append(attrs, attribute.Int("jira.http_status", failure.HTTPStatus))
		}
		span.SetStatus(codes.Error, boundedClass)
	} else {
		span.SetStatus(codes.Ok, "")
	}
	span.SetAttributes(attrs...)
	span.End()
}

func firstFailureClass(result sdk.Result) string {
	for _, status := range result.Statuses {
		if status.FailureClass != "" {
			return status.FailureClass
		}
	}
	return ""
}

// EffectiveMaxResultBytes extracts the configured limits.maxResultBytes bound
// from rawConfig when valid, falling back to DefaultResourceUse().MaxResultBytes.
func EffectiveMaxResultBytes(rawConfig map[string]any) int {
	fallback := DefaultResourceUse().MaxResultBytes
	if len(rawConfig) == 0 {
		return fallback
	}
	encoded, err := json.Marshal(rawConfig)
	if err != nil {
		return fallback
	}
	var partial struct {
		Limits *limitsConfig `json:"limits"`
	}
	if err := json.Unmarshal(encoded, &partial); err != nil || partial.Limits == nil {
		return fallback
	}
	limits, err := buildLimits(partial.Limits)
	if err != nil {
		return fallback
	}
	return limits.MaxResultBytes
}

// AttachTelemetryWithinBudget attaches tel to result and checks the encoded
// wire size (including any validated host scope cursor) against maxBytes. If
// attaching tel pushes the encoded JSON over maxBytes, Telemetry is dropped so
// collected facts survive intact and dropped=true is returned alongside the
// over-budget encoded byte length.
func AttachTelemetryWithinBudget(
	result sdk.Result,
	update *scopecursor.Update,
	tel *sdk.Telemetry,
	maxBytes int,
) (out sdk.Result, dropped bool, encodedBytes int) {
	if tel == nil {
		return result, false, 0
	}
	candidate := result
	candidate.Telemetry = tel
	encoded, err := scopecursor.MarshalResult(candidate, update)
	if err != nil {
		return result, true, 0
	}
	if maxBytes > 0 && len(encoded) > maxBytes {
		return result, true, len(encoded)
	}
	return candidate, false, len(encoded)
}
