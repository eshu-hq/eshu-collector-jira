# eshu-collector-jira

> **Jira Cloud REST API v3 only.** This collector targets Jira Cloud
> (`/rest/api/3/*`); Jira Server and Jira Data Center (REST API v2) are not
> supported.

This read-only collector ingests Jira Cloud work items, change history, site
metadata, and pull-request/commit links as redacted facts so Eshu's context
graph can connect tracked tickets and remediation work directly to the
repositories, changes, and services they affect.

Eshu is the core context-graph platform
([Eshu docs](https://github.com/eshu-hq/eshu/blob/main/docs/public/index.md)),
and a collector is a helper process that reads one external system and emits
typed facts. This collector reads one Jira Cloud site per activation and never
writes to Jira.

```mermaid
flowchart LR
  A["Jira Cloud site"] --> B["This collector"] --> C["Eshu host process"] --> D["Eshu core"]
```

Text version: Jira Cloud site, then this collector, then the Eshu host
process (it checks and stores the result), then Eshu core. The collector
never talks to Eshu's database directly.

## When to use and when not to use

Use this collector when Eshu needs current Jira issues, change history,
remote links, dev-status PR/commit links, and site metadata for a Jira Cloud
site on a host-managed schedule.

Do not use it to modify Jira, read multiple Jira sites from a single
activation (configure one activation per site), or query arbitrary Jira APIs
outside the nine fact kinds listed in [facts](docs/reference/facts.md).

## How Eshu runs it

Eshu's component host starts the binary for one claim at a time. It sends one
bounded `collector-sdk/v1alpha1` request on `stdin` and reads one result from
`stdout` via `collector --sdk-stdio` (the `--sdk-stdio` flag defaults to
`true`). The collector holds no database, graph, queue, or lease handle of
its own; the host validates the result, builds the final fact envelope, and
owns claims and commits.

## Quickstart

Smoke-test the binary locally with the committed example request. The
placeholder `base_url` in [request.example.json](request.example.json)
points at `http://127.0.0.1:3100`; replace it with
`https://<your-site>.atlassian.net` and export real credentials to collect
from a live site:

```bash
export JIRA_EMAIL=bot@example.invalid
export JIRA_API_TOKEN=example-api-token
go run ./cmd/collector --sdk-stdio < request.example.json > result.json
```

With the placeholder address the command exits 0 with a bounded `retryable`
result, confirming request decoding and config resolution. Without
`JIRA_API_TOKEN` set it exits 0 with a terminal `invalid_config` result.

Stage the binary and stamped manifest into a shared extension directory
(container seed mode; falls back to `COLLECTOR_IMAGE_REF` when `--image-ref`
is omitted):

```bash
go run ./cmd/collector seed --dest /tmp/collector-seed --image-ref ghcr.io/eshu-hq/eshu-collector-jira@sha256:0000000000000000000000000000000000000000000000000000000000000000
```

To enable one activation per site, copy [config.example.yaml](config.example.yaml),
record the grants in [grant.example.json](grant.example.json), then run
`eshu component enable dev.eshu.collector.jira --instance jira-example --claims --config config.example.yaml`.
See [getting started](docs/getting-started/README.md) for the full setup path.

## CLI flags and environment variables

| Flag / subcommand | Default | Purpose |
| --- | --- | --- |
| `--sdk-stdio` | `true` | Read one `collector-sdk/v1alpha1` host request from `stdin` and write one result to `stdout`. |
| `seed --dest <dir> [--image-ref <ref>]` | — | Copy the `collector` binary and stamp `manifest.yaml` into `--dest` (uses `COLLECTOR_IMAGE_REF` when `--image-ref` is omitted). |

| Variable | Default | Purpose |
| --- | --- | --- |
| `JIRA_EMAIL` | unset | Atlassian account email for Basic auth (name configurable via `config.email_env`). |
| `JIRA_API_TOKEN` | unset | Jira Cloud API or Bearer token (name configurable via `config.token_env`). |
| `COLLECTOR_IMAGE_REF` | unset | Optional digest-pinned `name@sha256:<64 hex>` stamped by `collector seed` when `--image-ref` is omitted. |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | unset | Optional OTLP collector endpoint for bounded trace export. |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `grpc` | OTLP transport protocol (`grpc` or `http/protobuf`). |
| `OTEL_EXPORTER_OTLP_INSECURE` | `false` | Set `true` to disable TLS for bare `host:port` OTLP endpoints. |
| `TRACEPARENT` | unset | Fallback W3C `traceparent` header when `request.trace_context` is omitted. |
| `TRACESTATE` | unset | Optional fallback W3C `tracestate` header paired with `TRACEPARENT`. |

## Authentication

Jira Cloud uses HTTP basic auth with your Atlassian account email and
an API token: `email_env` and `token_env` name the environment
variables that hold them (for example `JIRA_EMAIL` and
`JIRA_API_TOKEN`), and the collector sends
`Authorization: Basic base64(email:token)`. Leave `email_env` unset and
the same token is sent as `Authorization: Bearer <token>` instead;
there is no OAuth option. Full detail is in the
[configuration reference](docs/reference/configuration.md).

## Required permissions and least-privilege token scopes

Use a dedicated read-only Jira Cloud service account. Every request this
collector sends is read-only (`GET` endpoints plus the read-only
`POST /rest/api/3/search/jql` query); no write, edit, transition, delete,
or admin-mutation permission is ever needed.

| Permission / scope | Requirement | Endpoints covered | Behavior if missing |
| --- | --- | --- | --- |
| Browse Projects on each project matched by `jql` / `jql_env` | Required | `/rest/api/3/search/jql`, `/rest/api/3/issue/{key}/changelog`, `/rest/api/3/issue/{key}/remotelink`, `/rest/api/3/project/search`, `/rest/api/3/issuetype/project`, `/rest/api/3/statuses/search`, `/rest/api/3/field/search` | Issue search, changelog, or remote links fail `terminal` (`permission_hidden`); metadata endpoints emit `work_item.metadata_warning` (`partial`) |
| Issue security level access (where issue security schemes apply) | Required for secured issues | Issue search, changelog, and remote links | Restricted issues are hidden from search or fail with `permission_hidden` |
| Account profile read | Optional | `/rest/api/3/myself` (timezone lookup) | Falls back to UTC with a ±15h client-side window filter |
| View Development Tools project permission | Optional (`include_dev_status: true` by default) | `/rest/dev-status/latest/issue/summary`, `/rest/dev-status/latest/issue/detail` | Degrades to `partial` with a `work_item.metadata_warning`; set `include_dev_status: false` to skip |
| Workflow read access | Optional | `/rest/api/3/workflows/search` | Degrades to `partial` with a `work_item.metadata_warning` (`permission_hidden`) |

Classic Atlassian API tokens (`Basic` auth with `email_env` and
`token_env`) inherit the service account's Jira project permissions. If
you supply a scoped or bearer token (`token_env` without `email_env`),
grant read-only Jira scopes only (`read:jira-work`, `read:jira-user`,
`read:project:jira`, `read:issue-details:jira`, and `read:dev-info:jira`
when `include_dev_status` is enabled) — never `write:*` or `manage:*` scopes.
See the
[configuration reference](docs/reference/configuration.md#jira-cloud-authentication)
for credential environment variable rules.

## Documentation

| Page | Summary |
| --- | --- |
| [Getting started](docs/getting-started/README.md) | Step-by-step path to a first successful claim |
| [Architecture](docs/architecture/README.md) | Claim lifecycle, auth flow, identity, grants, and boundaries |
| [Configuration](docs/reference/configuration.md) | Settings, credentials, limits, and scope identity rules |
| [Facts](docs/reference/facts.md) | Fact kinds, schemas, and confidence matching the manifest |
| [Telemetry](docs/reference/telemetry.md) | OTEL bootstrap, `eshu_dp_jira_collector_*` metrics, spans, canonical stderr logs, and privacy bounds |
| [Change detection](docs/reference/change-detection.md) | How a claim ends `unchanged`, the JQL probe, and the six-hour full reconcile |
| [Seed and enable](docs/guides/seed-and-enable.md) | Install the image into a component folder and enable an activation |
| [Operate](docs/guides/operate.md) | Host signals, failure classes, troubleshooting, and day-to-day checks |
| [Release](docs/guides/release.md) | Build, test, tag, and verify a published image |
| [Example config](config.example.yaml) | Full activation config template |
| [Manifest](manifest.yaml) | Component identity, fact list, and compatible core version range |
| [Grant requests](grant.example.json) | Producer grant requests for the nine Jira fact kinds |
| [Example request](request.example.json) | Sanitized host request for local smoke tests |
| [Contributing](CONTRIBUTING.md) | Local verification gates before pushing |

## Related repositories

These repositories are related references, not extra build dependencies beyond
`go.mod` (see [configuration](docs/reference/configuration.md) for exact
pins). This build uses `github.com/eshu-hq/eshu-sdk/collector` (`v0.6.1-0.20261231031356-9fb3a9305f32`),
`github.com/eshu-hq/eshu-sdk/factschema` (`v0.4.0`),
`github.com/eshu-hq/eshu-sdk/otel` (`v0.1.0`), and
`github.com/eshu-hq/eshu-sdk/runtimecontract` (`v0.5.0`).

- [Eshu core](https://github.com/eshu-hq/eshu) hosts and validates this collector.
- [eshu-sdk](https://github.com/eshu-hq/eshu-sdk) publishes the collector,
  factschema, otel, and runtimecontract Go SDK modules.
- [eshu-deploy](https://github.com/eshu-hq/eshu-deploy) provides deployment
  examples.
- [Eshu documentation](https://github.com/eshu-hq/eshu/blob/main/docs/public/index.md), [Collector and Reducer Readiness](https://github.com/eshu-hq/eshu/blob/main/docs/public/reference/collector-reducer-readiness.md), [Start Here](https://github.com/eshu-hq/eshu/blob/main/docs/public/start-here.md), and the [Repository Map](https://github.com/eshu-hq/eshu/blob/main/REPOSITORIES.md).

## Development

Run `make ci` to execute the same lint, test, and race checks that CI runs, or
verify the committed producer fixture directly with:

```bash
go test -v -count=1 -run TestProducerFixtureConformance ./...
```

## Contributing, security, and license

Contributing notes live in [CONTRIBUTING.md](CONTRIBUTING.md). Report
security problems privately through [GitHub Private Vulnerability
Reporting](https://github.com/eshu-hq/eshu/security/advisories/new); see
the [organization security policy](https://github.com/eshu-hq/.github/blob/main/SECURITY.md).
Do not open a public issue for a vulnerability or a credential leak.
The license is MIT, in [LICENSE](LICENSE).
