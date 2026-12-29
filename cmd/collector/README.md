# cmd/collector

CLI entrypoint for the standalone Eshu Jira Cloud collector (`dev.eshu.collector.jira`).

## Modes

- **Claim mode (`collector` or `collector --sdk-stdio`)**:
  - Reads one bounded `collector-sdk/v1alpha1` JSON request from `stdin`.
  - Silences global OTEL internal diagnostics and bootstraps per-claim
    OpenTelemetry via `github.com/eshu-hq/eshu-sdk/otel.BootstrapCollector`
    (extracting W3C trace context from `Request.TraceContext` with
    `TRACEPARENT`/`TRACESTATE` env fallback).
  - Runs `internal/collector.Handler.HandleWithCursor` with canonical stderr
    `slog` logging, bounded `eshu_dp_jira_collector_*` metrics, and bracketed
    `jira.observe` / `jira.fetch` spans.
  - Collects `Result.Telemetry` and shuts down providers with
    `context.WithoutCancel(ctx)`, enforces `MaxResultBytes` after attaching
    telemetry (dropping telemetry with a bounded `WARN` if over budget), and
    writes exactly one JSON result document to `stdout`.
- **Seed mode (`collector seed --dest DIR [--image-ref REF@sha256:DIGEST]`)**:
  - Delegates directly to `github.com/eshu-hq/eshu-sdk/collector/seed.Run` to
    install the binary and embedded `manifest.yaml` idempotently without
    telemetry bootstrap.
