# Test data

## `source/` — recorded Jira sites

Each `source/<scenario>.json` is a synthetic Jira Cloud site: the activation
`config`, the credential `env`, a fixed clock (`now`), and the HTTP responses
keyed by `METHOD path?sortedQuery` (a POST search adds `#<nextPageToken>`).
They drive the collector via local `httptest` servers in `conformance_test.go`
and in-memory replay in `replay_test.go`. Every value is synthetic: the host is
`jira.fixture.invalid` and the token is a placeholder.

`source/generate.py` writes the scenarios. From the repository root:

```bash
python3 -I testdata/source/generate.py
```

| Scenario | What it exercises |
| --- | --- |
| `basic` | two-page token search, changelog with redacted fields and a duplicate-key pair, remote links (GitHub PR, GitLab MR, Confluence, duplicates, an anonymous link, a credentialed URL), all five metadata kinds |
| `degraded` | metadata the site hides (403), does not support (404), or archived (410) becoming warning facts |
| `paged` | issue cap with more pages available, changelog and metadata pagination, remote-link cap |
| `failure_*` | 400, 401, 403, 404, 410, 429 with `Retry-After`, 503, a changelog 500, a remote-link 410, a metadata 502, and an undecodable search body |

## `golden/` — recorded baseline outputs

`golden/<scenario>.golden.json` holds the recorded baseline output for each
scenario: scope, generation (id, observed time, freshness hint), and per fact
the kind, stable key, schema version, source confidence, source ref, and
payload, in emission order; or, for failures, the class, terminality,
operation token, and retry guidance. `parity_test.go` replays each scenario
through this repository's handler and compares them.

The scenarios use a ten-year `updated_lookback` so recorded freshness hints
remain valid against the fixed clock. `TestFixtureClockStaysInsideStaleWindow`
fails with a pointer here before the window closes.

## `fixtures/supply-chain-demo.json`

A synthetic `work_item.record` payload fixture (already-emitted fact shapes,
not an HTTP recording). `parity_test.go` uses it to pin the `work_item.record`
payload key set expected by downstream consumers.

## Documented collector guarantees

Parity is judged on kind, stable key, payload, scope, generation, and the
freshness hint. Key contract details:

1. **Fact IDs, fencing token, and partition key** are host-owned. The host
   derives them from the component and claim.
2. **Duplicate stable keys** collapse in the handler (last write wins, at the
   first position). The host store resolves repeated fact IDs the same way at
   write time, and the extension host rejects conflicting duplicates outright,
   so collapsing here keeps multi-item changelog entries valid.
3. **Result state.** A claim whose metadata includes warning facts returns
   `partial` (the host commits it like `complete` and records the state).
4. **Trusted deletion.** `allow_empty_successor: true` is rejected with
   terminal `unsupported_option` until trusted-deletion support is wired.
5. **Response size cap.** A provider response body over 32 MiB fails the claim
   as `terminal` (class `terminal`, no facts) so retries do not repeatedly
   download oversized payloads.
6. **Issues without an id or key** fail terminal (`invalid_evidence`) at
   search time before reaching changelog endpoints.
7. **Unresolvable configuration** returns a terminal result (`invalid_config`).
8. **Telemetry & diagnostics.** The binary bootstraps
   `eshu-sdk/otel.BootstrapCollector`, attaching bounded
   `eshu_dp_jira_collector_*` metrics to `Result.Telemetry`, emitting
   bracketed `jira.observe` / `jira.fetch` spans, and writing canonical
   trace-correlated JSON logs on stderr. Replay and conformance tests invoke
   `Handler` directly with `Meter: nil` so checked-in conformance fixtures
   stay deterministic. See [telemetry](../docs/reference/telemetry.md),
   [operate](../docs/guides/operate.md), and
   [change detection](../docs/reference/change-detection.md#operator-signals).
9. **Claim deadline.** The host enforces the initial lease expiry. The handler
   stops starting provider calls at the deadline minus min(2s, 5% of the time
   left) and ends `retryable` with `claim_deadline_exceeded` and no facts
   (never `partial`).
10. **Retry guidance.** A retryable result carries `retry_after_seconds`
   (capped at one hour by the worker); a missing provider `Retry-After`
   becomes 60 s for rate limits and 30 s otherwise, and provider values are
   capped at 24 h.
11. **Changelog page cap.** The changelog walk for one issue stops after 100
    pages (`maxChangelogPages`) so unbounded pagination cannot loop forever;
    `stats.ChangelogPages` records the cap without emitting a warning fact.
12. **Base URL.** Only `https` base URLs (and `http` to loopback hosts for local
    test doubles or sidecar proxies) are accepted, and parse errors never quote
    the URL (which could carry a credential). Non-loopback cleartext `http` is
    rejected so Basic or Bearer credentials never travel in clear text.
13. **Scope-cursor `unchanged` result.** When the host supplies a valid
    `config.host_scope_cursor` from a prior clean run and the six-hour full
    reconcile is not yet due, the collector runs a one-issue JQL probe and
    returns `unchanged` (zero facts) when nothing updated — or when a full
    collection hashes to the stored digest. Partial and degraded runs advance
    the cursor to `jira-unconfirmed` instead. Without a usable cursor, the
    collector runs a full collection and duplicate detection rides on
    `generation.freshness_hint`. See
    [change detection](../docs/reference/change-detection.md).
