# Change detection

The Eshu host can store a small cursor for each Jira scope and hand it back
on the next claim (the `host_scope_cursor` entry in the claim config). This
collector uses it to answer one cheap question before it reads anything:
has any issue in this scope changed since the last clean run?

## What happens on a claim

| Stored cursor | What the collector does | Result |
| --- | --- | --- |
| none, unreadable, or written under other settings | Full collection | `complete` with a new cursor |
| valid, full reconcile not yet due | One Jira search for a single issue updated since the watermark | See below |
| valid, but the last full reconcile is six hours old or more | Full collection, no probe | `complete` with a new cursor |

The probe is `(<your jql>) AND updated >= "<yyyy-MM-dd HH:mm>"` with
`maxResults=1`. Jira reads that time in the token user's time zone, so the
collector looks the zone up with `/myself` first. If it cannot, it widens the
time by 15 hours and reads it as UTC, which can only cause an extra full
collection, never a missed update.

- **Probe finds nothing:** the claim ends `unchanged` with no facts. No issue
  pages, changelogs, remote links, dev-status, or site metadata are read.
- **Probe finds an issue:** the collector does a full collection. If the
  facts hash to the digest it stored last time, it still returns `unchanged`.
- **Probe fails** (an invalid-JQL `400`, a `410`, a timeout, an empty page that
  says more pages exist): the collector falls back to a full collection.

## What the cursor holds

| Field | Value |
| --- | --- |
| `cursor_value` | The freshness hint of the last clean full collection |
| `watermark_at` | The time the full collection began, minus 5 minutes, rounded down to the minute |
| `metadata.config_fingerprint` | SHA-256 of the non-secret settings: provider, scope, site, base URL, JQL, limits, lookback, dev-status options. Never a credential |
| `metadata.digest_version` | `jira-cursor-v1`. A change to how any of this is computed bumps it |
| `metadata.full_at` | When the last full collection began. An `unchanged` claim keeps it, so the six-hour cap keeps counting |

The 5-minute overlap and the minute rounding keep an issue whose update was
still being indexed when the probe ran from being missed. The cursor holds no
URL, issue content, or secret.

## What the probe cannot see

A JQL probe only notices issues whose `updated` time moved. It is blind to:

- issues that were deleted, or that a permission change hid from the token;
- changes that do not move `updated`, such as remote links and dev-status
  links added later;
- changes to projects, issue types, statuses, workflows, and fields.

That is why a full collection runs at least every **6 hours** whatever the
probe says. Until then, those changes can show up late. The cap is fixed in
the collector and is not a setting.

## When the cursor is held

If a run finishes `partial` (a warning, a truncated search, a truncated
changelog or link list, or a result trimmed to fit `maxResultBytes`), the
collector sends `cursor: {"hold": true}`. The host keeps the previous cursor,
so the next claim cannot skip past data this run failed to read. A
`retryable` or `terminal` result never carries a cursor.

## Operator signals

Each claim that sends a cursor also writes one JSON line to stderr:
`{"event":"scope_cursor","cursor_decision":"...","reason":"..."}`. The
decision is one of `miss`, `unchanged`, `advanced`, `held`, `ignored_invalid`,
or `backstop_forced`, and the reason is a fixed token (for example
`no_cursor`, `guard_mismatch`, `probe_no_updates`, `full_reconcile_due`). The
host keeps only a byte count of stderr, so the line helps in a local run and
in tests, not in production dashboards.

## Core version

This behavior needs an Eshu core that strictly decodes the cursor wire object
(eshu-hq/eshu#13386). The manifest pins `compatibleCore` to
`>=0.1.1 <0.2.0`: the earlier `v0.1.0` core is refused, and a `dev` build and
`v0.1.1` or later are accepted.
