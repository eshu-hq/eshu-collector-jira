# eshu-collector-jira

In a nutshell: this little program reads work items from one Jira Cloud
site and hands Eshu a checked, redacted summary of what it found. Eshu is
the core system, and a collector is just a helper that reads one outside
system and turns what it sees into facts, which are small typed records.
This one only ever reads Jira. It never writes to Jira.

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
[how it works](docs/concepts/README.md) covers, and that's it.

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
there is no OAuth option. Use a dedicated service account whose API
token only needs read access: the Browse Projects permission (and View
Issues where issue security applies) on every project your JQL selects.
Full detail is in the
[configuration reference](docs/reference/configuration.md).

## Documentation

| Page | What's in it |
| --- | --- |
| [Documentation](docs/README.md) | Start here: the whole docs tree in one index |
| [Getting started](docs/getting-started/README.md) | The fastest honest path to a first successful claim |
| [Concepts](docs/concepts/README.md) | What it does, the facts story, identity and grants, and what it never does |
| [Configuration](docs/reference/configuration.md) | Every setting, credentials, limits, and identity on a switch |
| [Facts](docs/reference/facts.md) | The fact kinds, schemas, and confidence, mirroring the manifest |
| [Guides](docs/guides/README.md) | Seed and enable, operate, troubleshoot, release |
| [Diagrams](docs/diagrams/README.md) | Every diagram, each with a text version |
| [Example config](config.example.yaml) | A full activation config you can copy and adapt |
| [Manifest](manifest.yaml) | Component identity, fact list, and the core version range |
| [Grant requests](grant.example.json) | The nine producer grants this component asks core for |
| [Example request](request.example.json) | A sanitized host request for the local smoke test |
| [Contributing](CONTRIBUTING.md) | The local check to run before you push |

## Related repos

These are neighbours, not extra build dependencies beyond what's pinned
in `go.mod` (see [configuration](docs/reference/configuration.md) for the exact
pins). The SDK modules this build uses are
`github.com/eshu-hq/eshu-sdk/collector` (`v0.2.0-rc.4`) and
`github.com/eshu-hq/eshu-sdk/factschema` (`v0.1.0-rc.25`).

- [Eshu core](https://github.com/eshu-hq/eshu) runs this collector.
- [eshu-sdk](https://github.com/eshu-hq/eshu-sdk) holds the published collector
  and factschema Go SDK modules.
- [eshu-deploy](https://github.com/eshu-hq/eshu-deploy) has deployment
  examples. It's related reading only; nothing here depends on it.
- [Collector and Reducer Readiness](https://github.com/eshu-hq/eshu/blob/main/docs/public/reference/collector-reducer-readiness.md), [Start Here](https://github.com/eshu-hq/eshu/blob/main/docs/public/start-here.md), and the 31-repo [Repository Map](https://github.com/eshu-hq/eshu/blob/main/REPOSITORIES.md).

## Development

Run `make ci` and you've run the same lint, test, and race checks CI runs.

## Contributing, security, and license

Contributing notes live in [CONTRIBUTING.md](CONTRIBUTING.md). Report
security problems privately through [GitHub Private Vulnerability
Reporting](https://github.com/eshu-hq/eshu/security/advisories/new); see
the [organization security policy](https://github.com/eshu-hq/.github/blob/main/SECURITY.md).
Do not open a public issue for a vulnerability or a credential leak.
The license is MIT, in [LICENSE](LICENSE).
