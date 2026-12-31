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

## Is this the one you want?

Reach for it when Eshu needs current Jira issues, their change history,
remote links, and basic site details for one Jira Cloud site, refreshed
on a schedule Eshu controls.

Skip it if you want to change anything in Jira, read more than one site
from one setup (just run one setup per site), or use it as a general
Jira API tool. It reads only what the fact list in
[facts](docs/reference/facts.md) covers, and that's it.

## How Eshu runs it

Eshu's component host starts the program for one claim (one job) at a time.
It sends one bounded `collector-sdk/v1alpha1` request on stdin and reads
one result back from stdout: `collector --sdk-stdio`.
The collector gets no database, graph, queue, or lease handle of its own.
The host builds the final fact envelope, checks the result, and owns
claims and commits, so this program never stores anything itself.

## Quickstart

Smoke-test the binary locally with the committed example request. The
placeholder `base_url` in [request.example.json](request.example.json)
points at `http://127.0.0.1:3100`; replace it with
`https://<your-site>.atlassian.net` and set real credentials before
expecting facts:

```bash
export JIRA_EMAIL=bot@example.invalid
export JIRA_API_TOKEN=example-api-token
go run ./cmd/collector --sdk-stdio < request.example.json > result.json
```

One request goes in on stdin, one result comes out on stdout; that is
the only serving mode. With the placeholder address the command still
exits 0 with a bounded `retryable` result, which proves the request
decodes and the config resolves. Without `JIRA_API_TOKEN` set it exits
0 with a terminal `invalid_config` result instead. To enable one
activation per site, copy [config.example.yaml](config.example.yaml),
record the grants in [grant.example.json](grant.example.json), then run
`eshu component enable dev.eshu.collector.jira --instance jira-example --claims --config config.example.yaml`.
See [getting started](docs/getting-started/README.md) for the full
path and `make ci` below for the local checks.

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

| Page | What's in it |
| --- | --- |
| [Getting started](docs/getting-started/README.md) | The fastest honest path to a first successful claim |
| [Architecture](docs/architecture/README.md) | Claim lifecycle, auth flow, identity, grants, and boundaries |
| [Configuration](docs/reference/configuration.md) | Every setting, credentials, limits, and identity on a switch |
| [Facts](docs/reference/facts.md) | The fact kinds, schemas, and confidence, mirroring the manifest |
| [Telemetry](docs/reference/telemetry.md) | OTEL bootstrap, `eshu_dp_jira_collector_*` metrics, spans, canonical stderr logs, and privacy bounds |
| [Change detection](docs/reference/change-detection.md) | How a claim ends `unchanged`, the JQL probe, and the six-hour full reconcile |
| [Seed and enable](docs/guides/seed-and-enable.md) | Install the image into a component folder and enable an activation |
| [Operate](docs/guides/operate.md) | Host signals, failure classes, troubleshooting, and day-to-day checks |
| [Release](docs/guides/release.md) | Build, test, tag, and verify a published image |
| [Example config](config.example.yaml) | A full activation config you can copy and adapt |
| [Manifest](manifest.yaml) | Component identity, fact list, and the core version range |
| [Grant requests](grant.example.json) | The nine producer grants this component asks core for |
| [Example request](request.example.json) | A sanitized host request for the local smoke test |
| [Contributing](CONTRIBUTING.md) | The local check to run before you push |

## Related repos

These are neighbours, not extra build dependencies beyond what's pinned
in `go.mod` (see [configuration](docs/reference/configuration.md) for the exact
pins). The SDK modules this build uses are
`github.com/eshu-hq/eshu-sdk/collector` (`v0.6.0`),
`github.com/eshu-hq/eshu-sdk/factschema` (`v0.2.0`),
`github.com/eshu-hq/eshu-sdk/otel` (`v0.1.0`), and
`github.com/eshu-hq/eshu-sdk/runtimecontract` (`v0.5.0`).

- [Eshu core](https://github.com/eshu-hq/eshu) runs this collector.
- [eshu-sdk](https://github.com/eshu-hq/eshu-sdk) holds the published collector
  and factschema Go SDK modules.
- [eshu-deploy](https://github.com/eshu-hq/eshu-deploy) has deployment
  examples. It's related reading only; nothing here depends on it.
- [Eshu documentation](https://github.com/eshu-hq/eshu/blob/main/docs/public/index.md), [Collector and Reducer Readiness](https://github.com/eshu-hq/eshu/blob/main/docs/public/reference/collector-reducer-readiness.md), [Start Here](https://github.com/eshu-hq/eshu/blob/main/docs/public/start-here.md), and the [Repository Map](https://github.com/eshu-hq/eshu/blob/main/REPOSITORIES.md).

## Development

Run `make ci` and you've run the same lint, test, and race checks CI runs.

## Contributing, security, and license

Contributing notes live in [CONTRIBUTING.md](CONTRIBUTING.md). Report
security problems privately through [GitHub Private Vulnerability
Reporting](https://github.com/eshu-hq/eshu/security/advisories/new); see
the [organization security policy](https://github.com/eshu-hq/.github/blob/main/SECURITY.md).
Do not open a public issue for a vulnerability or a credential leak.
The license is MIT, in [LICENSE](LICENSE).
