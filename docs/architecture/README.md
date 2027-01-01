# Architecture

## Place in Eshu

Eshu is the core system. This repo is one collector: a small helper
process that reads one Jira Cloud site and returns facts. Eshu's
component host starts it per claim, sends one bounded
`collector-sdk/v1alpha1` request on stdin, and reads one result from
stdout (`collector --sdk-stdio`). The host validates and commits;
this program stores nothing and holds no database, graph, queue, or
lease handle.

This component is `dev.eshu.collector.jira`, version `0.3.1`, collector
kind `jira`. It declares support for Eshu core `>=0.1.1 <0.2.0` and
speaks `collector-sdk/v1alpha1` over the process adapter. Check that
range against your core version before enabling, because a mismatch
makes the host refuse the component.

## Claim lifecycle

```mermaid
sequenceDiagram
  participant H as Eshu host
  participant C as This collector
  participant J as Jira Cloud
  H->>C: one claim on stdin, with the stored scope cursor if any
  C->>C: check config and resolve credentials
  opt stored cursor matches and is under 6 hours old
    C->>J: one search for an issue updated since the watermark
    J-->>C: none found
    C-->>H: unchanged result, no facts, cursor kept
  end
  C->>J: bounded reads for issues, history, links, site details
  J-->>C: responses
  C->>C: redact, build facts, check budgets
  C-->>H: one result on stdout, with a cursor update or unconfirmed sentinel
  H->>H: validate and commit, or record the failure class
```

A run ends as `complete`, `partial` (some site details were hidden or
unsupported and became warnings), `retryable`, `terminal`, or
`unchanged` (no facts, when the host scope cursor matches; see
[change detection](../reference/change-detection.md)). A failed run
returns no facts. Sensitive text (summaries, names, account IDs, web
addresses, and link titles) is replaced with yes/no flags and SHA-256
fingerprints before anything leaves the collector.

## Auth and permissions

```mermaid
flowchart LR
  Env["token_env (+ optional email_env)"] -->|"Basic or Bearer"| Col["internal/collector"]
  Col -->|"GET + POST /search/jql"| Jira["Jira Cloud REST v3"]
  Jira -->|"read-only scopes"| Data["Issues, history, links, metadata"]
  Jira -->|"401/403 core"| Term["terminal permission_hidden"]
  Jira -->|"403 metadata / dev-status"| Part["partial metadata_warning"]
```

When both `email_env` and `token_env` are set, the collector sends
`Authorization: Basic base64(email:token)`. When `email_env` is unset,
it sends `Authorization: Bearer <token>`. There is no OAuth flow.

## Components in this repo

- The binary under `cmd/` is the process adapter entry point. It bootstraps
  per-claim OpenTelemetry (`eshu-sdk/otel.BootstrapCollector`,
  [telemetry reference](../reference/telemetry.md)) and also seeds itself into
  a component folder (`collector seed`).
- `internal/collector` holds config parsing, the provider client, fact
  building, and failure classification; the root package holds only the
  embedded `manifest.yaml`.
- `internal/repoid` keeps a small repository-URL normalization helper
  copied from core until a shared SDK helper is published. Tests pin it
  to the original behavior.
- `manifest.yaml` is embedded into the binary and declares identity,
  the fact list, the core range, and the reducer phases that consume
  the facts. Its image digest can trail the running build, so the
  deployed digest is stamped at seed time (see [seed and enable](../guides/seed-and-enable.md)).
- Boundary tests fail the build if this repo ever imports Eshu core
  internals or another collector.

## Identity, grants, and boundaries

If this collector replaces Eshu's built-in Jira collector for a site,
keep `host.scope.id`, `host.scope.kind` (`jira_site`), and
`host.sourceSystem` (`jira`) identical, and choose a new activation
instance ID. All nine emitted kinds belong to Eshu core, so the host
requires a producer grant for each one (see
[grant.example.json](../../grant.example.json) and
[seed and enable](../guides/seed-and-enable.md)).

This collector never writes to Jira, never stores state, and never
imports Eshu core internals (`boundary_test.go`). The full fact table
lives in [facts](../reference/facts.md).

## Stack

Go, the collector SDK, and the exact module pins are listed in the
[configuration reference](../reference/configuration.md#versions-it-builds-against).
`go.mod` is the version of record.
