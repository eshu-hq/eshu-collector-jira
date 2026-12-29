# Operate

What you'll actually see once claims are running, and what every
ending means. Run states (`complete`, `partial`, `retryable`,
`terminal`, `unchanged`) are explained in
[architecture](../architecture/README.md).

## What you'll actually see

The main signal is the failure class on the work item. On current Eshu
`main`, the worker also records each result as
`eshu_dp_component_extension_*` metrics and one
`component extension result` log line (including source wait time and
fact counts), and it honours `retry_after_seconds`, the wait the
collector asks for before a retry, capped at one hour.

The collector bootstraps OpenTelemetry via `eshu-sdk/otel.BootstrapCollector`
on every claim:

- **Metrics (`Result.Telemetry`):** live bounded `eshu_dp_jira_collector_*`
  counters and explicit-bucket histograms are collected in-process via
  `ManualReader` and attached to `Result.Telemetry` (dropped with a bounded
  `WARN` if attaching them would exceed `limits.maxResultBytes`).
- **Traces:** W3C trace context is extracted from `Request.TraceContext`
  (falling back to `TRACEPARENT` / `TRACESTATE`), bracketing `jira.observe`
  and `jira.fetch` spans with optional bounded non-fatal OTLP export when
  `OTEL_EXPORTER_OTLP_ENDPOINT` is set.
- **Logs (`stderr`):** canonical trace-correlated JSON `slog` records carry
  one `jira.claim` line with the failed step, HTTP status, and bounded
  counters, plus one `scope_cursor` line when the claim emits a cursor or
  ignores a malformed injected cursor (see
  [change detection](../reference/change-detection.md)). A `retryable` or
  `terminal` claim with a valid or absent stored cursor emits no
  `scope_cursor` line.

A claim can also end `unchanged`: a cheap Jira search found no issue
updated since the last clean run, so the result carries no facts. Partial
or degraded runs advance the cursor to the `jira-unconfirmed` sentinel so
the next claim runs a full collection instead of trusting a stale
watermark. See the [telemetry reference](../reference/telemetry.md) for the
full metric catalog, span attributes, and privacy guarantees.

## When a claim fails

`retryable` means the host can try again later. `terminal` means it
should stop until a person fixes something. This collector has no
`provider-rejected` or `internal-error` class of its own (those names
belong to the Confluence collector); its vocabulary comes from
`internal/collector/failure.go`, `internal/collector/client_errors.go`, and the
shared `eshu-sdk/collector/transport` failure classes, and every class below is
in one of those places.

Terminal classes, so retrying won't help on its own:

| Class | What happened |
| --- | --- |
| `invalid_config` | The activation config can't run, including an unresolved or badly named `*_env` value |
| `unsupported_option` | A recognised option the pinned SDK can't honour, today that's `allow_empty_successor: true` |
| `invalid_evidence` | Provider data that can't become a fact, such as an issue with no id or key |
| `permission_hidden` | Jira refused on permission or issue-security grounds (HTTP 401 or 403 under the Jira status policy) |
| `deleted` | The issue or site is missing (HTTP 404 under that policy) |
| `archived` | The project or issue is archived (HTTP 410, or the archived sentinel with no distinct status) |
| `terminal` | Any other non-retryable provider status (other 4xx), malformed input, or a response past the size cap |
| `record_budget_exceeded` | The claim went past its fact-count bound |
| `payload_budget_exceeded` | One fact went past its payload-size bound |
| `result_budget_exceeded` | The encoded result went past its size bound |

Retryable classes, so a later attempt may well succeed:

| Class | What happened |
| --- | --- |
| `claim_deadline_exceeded` | The claim's lease deadline passed; the result carries no facts |
| `rate_limited` | Jira throttled the collector (408, 409, 425, or 429 under the shared status policy) |
| `retryable` | A transient transport or provider failure, including 5xx responses |

A couple of shared helpers define `auth_denied` and `not_found` as
generic fallbacks, but Jira's own status policy maps those statuses
to `permission_hidden` and `deleted` instead, so they're not what a
Jira claim reports.

## Troubleshooting

If a config was rejected and the host only shows you `invalid_config`,
run the binary locally with that config and a recorded request. The
stderr line names the failed step locally, while the host records only
the class. If you keep hitting `claim_deadline_exceeded` on a big
site, check the worker lease first (see
[configuration](../reference/configuration.md)); a 60-second default is rarely
enough there. If results keep failing with `result_budget_exceeded`,
raise `process.stdout_limit_bytes` and `limits.maxResultBytes`
together rather than one at a time.
