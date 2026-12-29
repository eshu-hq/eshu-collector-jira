# Telemetry reference: Jira collector

This collector uses `github.com/eshu-hq/eshu-sdk/otel` (`BootstrapCollector`)
to emit bounded OpenTelemetry metrics, W3C-parented trace spans, and canonical
JSON structured logs for every `--sdk-stdio` claim invocation.

The `seed` subcommand (`collector seed --dest DIR`) stays self-contained and
does not bootstrap telemetry.

## Stdout and stderr separation

- **`stdout`**: carries exactly one JSON document (`collector.Result`, with
  optional top-level `"cursor"` and optional `"telemetry"`). No logs or OTEL
  SDK diagnostics ever reach `stdout`.
- **`stderr`**: carries canonical trace-correlated JSON logs emitted through
  `rt.Logger` (`runtimecontract/telemetrycontract`). Global OTEL error and log
  handlers are silenced (`otel.SetErrorHandler` no-op and
  `otel.SetLogger(logr.Discard())`) so SDK internals never emit unstructured
  text or echo URLs/credentials.

## Trace propagation and spans

On each claim, `BootstrapCollector` extracts W3C Trace Context from
`Request.TraceContext` (`traceparent`, `tracestate`) and falls back to the
`TRACEPARENT` and `TRACESTATE` environment variables when `Request.TraceContext`
is absent or empty.

Spans are exported over OTLP only when `OTEL_EXPORTER_OTLP_ENDPOINT` is set
(with optional `OTEL_EXPORTER_OTLP_PROTOCOL` of `grpc` or `http/protobuf` and
`OTEL_EXPORTER_OTLP_INSECURE`). Shutdown is bounded (default `500ms`) and
non-fatal so unreachable OTLP endpoints never stall or fail a claim. Both
`rt.CollectTelemetry` and `rt.Shutdown` run with `context.WithoutCancel(ctx)`
so a canceled claim context still flushes bounded metrics and spans.

### Emitted spans

| Span | Parent | Attributes (all bounded/closed or numeric) | Error status |
| --- | --- | --- | --- |
| `jira.observe` | Host W3C trace context | `jira.attempt`, `jira.result_state`, `jira.facts_emitted`, optional `jira.cursor_decision`, optional `jira.failure_class` | `codes.Error` with bounded `failure_class` on `retryable` / `terminal` |
| `jira.fetch` | `jira.observe` | `jira.fetch_mode` (`full` \| `probe`), numeric `thirdparty.SpanAttrJira*` counters (`jira.search_pages`, `jira.changelog_pages`, `jira.remote_link_pages`, `jira.issues_emitted`, `jira.changelog_events_emitted`, `jira.remote_links_emitted`, `jira.remote_links_rejected`, `jira.unsupported_provider_links`, `jira.metadata_pages`, `jira.metadata_objects_scanned`, `jira.metadata_objects_emitted`, `jira.unsupported_metadata`, `jira.permission_hidden_metadata`, `jira.stale_metadata`, `jira.metadata_redactions`, `jira.partial_failures`, `jira.rate_limits`, `jira.retry_after_seconds`, `jira.stale_windows`), optional `jira.failure_class`, `jira.operation`, `jira.http_status` | `codes.Error` with bounded `failure_class` on provider, probe, or deadline failure |

## Metrics (`Result.Telemetry`)

All metrics are recorded in-process through `sdkmetric.ManualReader`, validated
by `collector.Telemetry.Validate()`, and attached to `Result.Telemetry` under
the manifest prefix `eshu_dp_jira_collector_`. Every label value passes through
an explicit closed-set allowlist (unknown values fold to `"other"` or
`"unknown"`), and every histogram sets explicit bucket boundaries.

| Metric | Type | Unit | Labels (closed allowlists) | Explicit histogram buckets |
| --- | --- | --- | --- | --- |
| `eshu_dp_jira_collector_claims_total` | Counter | `{claim}` | `state`, `failure_class` | — |
| `eshu_dp_jira_collector_claim_duration_seconds` | Histogram | `s` | `state` | `0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300` |
| `eshu_dp_jira_collector_facts_emitted_total` | Counter | `{fact}` | `kind` (9 declared `work_item.*` kinds) | — |
| `eshu_dp_jira_collector_api_pages_total` | Counter | `{page}` | `surface` (`search`, `changelog`, `remote_links`, `dev_status`, `metadata`) | — |
| `eshu_dp_jira_collector_api_requests_total` | Counter | `{request}` | `operation`, `outcome` | — |
| `eshu_dp_jira_collector_api_request_duration_seconds` | Histogram | `s` | `operation`, `outcome` | `0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300` |
| `eshu_dp_jira_collector_metadata_warnings_total` | Counter | `{warning}` | `reason` (`permission_hidden`, `unsupported`, `archived`, `truncated`, `stale`) | — |
| `eshu_dp_jira_collector_cursor_decisions_total` | Counter | `{decision}` | `decision` (`miss`, `unchanged`, `advanced`, `held`, `ignored_invalid`, `backstop_forced`) | — |
| `eshu_dp_jira_collector_result_bytes` | Histogram | `By` | `state` | `256, 1024, 4096, 16384, 65536, 262144, 1048576, 3145728, 4194304` |

### Post-telemetry byte cap (`MaxResultBytes`)

After attaching `Result.Telemetry`, the collector measures the full wire JSON
size (including any validated host scope `"cursor"`). If attaching telemetry
pushes the encoded result over `limits.maxResultBytes` (default `3 MiB`), the
collector sets `result.Telemetry = nil` and emits a canonical `WARN` log on
`stderr` (`event_name: "jira.telemetry"`, `reason: "result_budget_exceeded"`) so
collected facts survive intact within budget.

## Structured logs (`stderr`)

Every log line uses the canonical JSON schema produced by
`telemetrycontract.NewLoggerWithWriter`:

- Base fields: `timestamp`, `severity_text`, `severity_number`, `message`,
  `service_name` (`eshu-collector-jira`), `service_namespace` (`eshu`),
  `component` (`collector`), `runtime_role` (`collector`), and (when a span is
  active) `trace_id` and `span_id`.
- `event_name: "jira.claim"`: one line per claim with `outcome`, `attempt`,
  `generation_id`, `work_item_id`, `facts` (on success), bounded `failure_class`
  / `operation` / `http_status` / `detail` (on failure), and bounded numeric
  collection counters.
- `event_name: "scope_cursor"`: bounded `cursor_decision` and closed `reason`
  when a cursor update is emitted or a malformed injected cursor is ignored.
- `event_name: "jira.telemetry"` (`WARN`): emitted with a closed `reason`
  (`otel_bootstrap_failed`, `collect_failed`, `result_budget_exceeded`,
  `shutdown_failed`) if telemetry degrades. Raw error strings are never logged.

## Privacy and redaction invariants

Telemetry surfaces (logs, metric names/labels, and span names/attributes/status)
must never contain:

- Jira project keys, issue keys, issue summaries, or issue descriptions/bodies
- User email addresses, display names, or Atlassian account IDs
- API tokens, basic-auth credentials, or raw request/OTLP URLs
- Raw untrusted input (`protocol_version`, CLI flags/args, `trace_context`,
  unknown JSON keys) or raw `err.Error()` strings from external calls
