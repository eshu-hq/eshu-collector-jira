# Getting started

The honest first thing to know: you don't run this collector as a
daemon. Eshu's host starts it for one claim (one job) at a time, sends
one bounded request on stdin, and reads one result from stdout. So
"getting started" really means getting one activation enabled and one
claim to succeed.

## Smoke-test the binary locally

The committed [request.example.json](../../request.example.json) is a
sanitized host request with placeholder values. Its `base_url` points
at `http://127.0.0.1:3100`; replace it with
`https://<your-site>.atlassian.net` and use real credentials before
expecting facts. With placeholder credentials the command still exits
0 with a bounded `retryable` result, which proves the request decodes
and the config resolves:

```bash
export JIRA_EMAIL=bot@example.invalid
export JIRA_API_TOKEN=example-api-token
go run ./cmd/collector --sdk-stdio < request.example.json > result.json
```

Leave `JIRA_API_TOKEN` unset and the same command exits 0 with a
terminal `invalid_config` result, because `token_env` must resolve to
a credential before any Jira call is made.

1. Check your core version fits the range in the [manifest](../../manifest.yaml)
   (`>=0.1.1 <0.2.0`). A mismatch makes the host refuse the component.
2. Copy [config.example.yaml](../../config.example.yaml). Set `site_id` and
   `base_url` for your site, exactly one of `jql` / `jql_env`, and the
   `email_env` / `token_env` names (for example `JIRA_EMAIL` and
   `JIRA_API_TOKEN`). Secrets stay in those environment variables, never
   in the file. For Jira Cloud, create an API token for a dedicated
   read-only service account (Atlassian account → API tokens) and give
   that account the Browse Projects permission, plus View Issues where
   issue security applies, on every project your JQL selects. The
   collector sends it as HTTP basic auth (`email:api-token`); leave
   `email_env` unset to send the token as a Bearer token instead. Full
   detail is in the
   [configuration reference](../reference/configuration.md).
3. Record the nine producer grants from
   [grant.example.json](../../grant.example.json) (see
   [seed and enable](../guides/seed-and-enable.md)).
4. Seed the image and enable one activation per site:

   ```bash
   eshu component enable dev.eshu.collector.jira --instance jira-example --claims --config config.example.yaml
   ```

   If you're replacing
   the built-in collector, keep `host.scope.id`, `host.scope.kind`
   (`jira_site`), and `host.sourceSystem` (`jira`) identical, and pick a
   new instance ID.
5. Let Eshu run a first claim. You're looking for a `complete` (or
   honestly `partial`) result, not a failure class. On a large site, give
   the worker lease at least 5 minutes or you'll meet
   `claim_deadline_exceeded` first.

Where to go next: [architecture](../architecture/README.md) for the mental
model and diagrams, the [configuration reference](../reference/configuration.md)
for every setting, [facts](../reference/facts.md) for what comes out,
and [operate](../guides/operate.md#troubleshooting) when the first claim
doesn't land.
