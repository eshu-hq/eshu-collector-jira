# eshu-collector-jira Agent Rules

`eshu-collector-jira` is a standalone, read-only Jira Cloud REST API v3
collector for Eshu. Eshu's extension host invokes one process per claim
(`collector --sdk-stdio`), writes one bounded `collector-sdk/v1alpha1` JSON
request on `stdin`, and reads one JSON `collector.Result` (with optional
top-level `"cursor"` and `"telemetry"`) on `stdout`.

## Non-Negotiable Rules

- **Import boundary:** Never import Eshu core (`github.com/eshu-hq/eshu/go/...`),
  another collector, or cgo, and never add `replace` directives to `go.mod`.
  `TestImportBoundaryRejectsCoreAndCrossCollectorImports` and
  `TestGoModRequiresNoEshuCoreModule` enforce this.
- **Privacy and secret redaction:** Never emit API tokens, URL credentials,
  query secrets, user emails, display names, or account IDs into facts,
  results, logs, metrics, or spans. Never emit project keys, issue keys,
  summaries, or issue bodies in logs, metric labels, or span attributes. Never
  echo raw `err.Error()` from external calls, flags, `protocol_version`, or
  OTEL bootstrap/collect/shutdown to `stderr` or `stdout`.
- **Telemetry invariants:**
  - Wire telemetry through `github.com/eshu-hq/eshu-sdk/otel.BootstrapCollector`
    in `cmd/collector` (keep `seed` untouched).
  - Keep `stdout` strictly a single JSON `collector.Result` document and
    canonical trace-correlated JSON `slog` logs on `stderr` only.
  - Install `otel.SetErrorHandler` no-op and `otel.SetLogger(logr.Discard())`.
  - Pass `context.WithoutCancel(ctx)` to both `rt.CollectTelemetry` and
    `rt.Shutdown`.
  - Enforce `MaxResultBytes` after attaching `Result.Telemetry`; drop
    `Result.Telemetry = nil` with a bounded `WARN` log if over budget so facts
    survive.
  - Pass `metric.WithExplicitBucketBoundaries(...)` on every histogram and
    enforce closed-set allowlists on every metric label and span attribute.
- **Code & CI quality gates:**
  - MIT SPDX header (`// SPDX-License-Identifier: MIT` /
    `// Copyright (c) 2025-2026 eshu-hq`) on every `.go` file.
  - Keep every `.go` file `<= 500` lines, zero `//nolint` directives, and zero
    AI attribution.
  - Maintain statement coverage `>= 90%` without weakening assertions.
  - Keep package `doc.go` and `README.md` current when contracts change.
  - Run `make ci` and `./scripts/run-conformance.sh` after the final edit.
