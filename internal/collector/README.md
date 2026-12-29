# internal/collector

Core Jira Cloud REST API v3 collection engine, fact builders, redaction and
share-safety enforcement, failure classification, host scope cursor planning,
and bounded OpenTelemetry instrumentation.

## Responsibilities

- **Request & config parsing (`request.go`, `config.go`, `limits.go`)**:
  strict JSON decoding with redacted errors that never echo credentials,
  hostile `protocol_version`, `trace_context`, or unknown config keys.
- **Jira Cloud HTTP client (`client*.go`)**: read-only, no-redirect bounded
  REST client covering issue search, changelogs, remote links, dev-status
  links, and site metadata with per-operation request metrics hooks.
- **Fact emission & privacy (`facts*.go`, `freshness.go`, `linked_repository.go`)**:
  emits the nine declared `work_item.*` fact kinds, strips credentials and
  query parameters from URLs, scrubs personal emails from free text, and
  enforces share-safe payload keys.
- **Telemetry (`telemetry.go`, `telemetry_allowlist.go`)**: records bounded
  `eshu_dp_jira_collector_*` counters and explicit-bucket histograms with
  closed-set label allowlists, brackets `jira.observe` and `jira.fetch` spans
  with `thirdparty.SpanAttrJira*` attributes and `codes.Error` on failures,
  enforces post-telemetry `MaxResultBytes`, and emits canonical trace-correlated
  JSON logs via `slog`. See [telemetry reference](../../docs/reference/telemetry.md).
