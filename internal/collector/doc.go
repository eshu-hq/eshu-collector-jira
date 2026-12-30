// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package collector is the Eshu Jira work-item collector, extracted from the
// Eshu core repository.
//
// It runs through the Eshu component-extension host with the process runner:
// the host passes one bounded collector-sdk/v1alpha1 request on stdin and the
// collector returns one result on stdout. A claim names a Jira site scope; the
// collector reads changed issues, changelogs, remote links, and project,
// issue-type, status, workflow, and field metadata through bounded Jira Cloud
// REST calls, and emits the nine core work_item.* fact kinds.
//
// Boundary: this package imports only the published SDK modules
// (github.com/eshu-hq/eshu-sdk/collector, github.com/eshu-hq/eshu-sdk/factschema,
// github.com/eshu-hq/eshu-sdk/otel, github.com/eshu-hq/eshu-sdk/runtimecontract),
// OpenTelemetry API/SDK packages, logr, yaml.v3, the standard library, and its
// own internal helpers. It never imports go/internal, another collector
// implementation, or any core Postgres, graph, queue, or lease handle; the
// import-boundary test enforces this. The host, not this package, builds the
// core fact envelope, validates the result, and owns claims and commits.
//
// Telemetry: cmd/collector bootstraps eshu-sdk/otel.BootstrapCollector per
// claim, extracts host W3C trace context (Request.TraceContext with
// TRACEPARENT/TRACESTATE env fallback), emits bracketed jira.observe and
// jira.fetch spans, records bounded eshu_dp_jira_collector_* metrics with
// closed-set label allowlists and explicit histogram buckets into
// Result.Telemetry (dropping telemetry with a bounded WARN log if attaching it
// exceeds MaxResultBytes), and writes canonical trace-correlated JSON logs to
// stderr only. See docs/reference/telemetry.md.
//
// Structural work-item metadata (summaries, project names, priorities, labels,
// components, fix versions, epics/parents, subtasks, issue links, sprints,
// sanitized URLs, and dev-status pull-request/commit/branch links) is emitted
// in plaintext with credentials, query parameters, fragments, and matrix/path
// parameters stripped from every URL. Personal user identities (display names,
// account IDs, and email addresses, including emails embedded in free text)
// are omitted or redacted before emission. Credentials are read from
// environment variables named in the activation config and never enter facts,
// source URIs, logs, or statuses.
//
// Change detection: the host injects a stored scope cursor under
// Request.Config["host_scope_cursor"] and accepts an optional top-level
// "cursor" object beside the result (see github.com/eshu-hq/eshu-sdk/collector/scopecursor). When the
// stored cursor matches the effective config (config_fingerprint,
// digest_version) and its last full reconcile is under FullReconcileMaxAge old,
// the collector issues one JQL search for an issue updated since the
// watermark and returns an unchanged result without reading anything else when
// there is none. Otherwise it runs the full collection and stores a minute
// resolution watermark with a WatermarkOverlap. Any committed partial or
// degraded collection advances the cursor to the UnconfirmedCursorValue
// sentinel ("jira-unconfirmed", with watermark and metadata cleared) so the
// next claim runs a full collection; retryable and terminal results never
// carry a cursor. The probe cannot see deletes or changes that leave an
// issue's updated time alone, so the age cap forces a periodic full reconcile.
package collector
