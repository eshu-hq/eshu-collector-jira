# Architecture

## Place in Eshu

Eshu is the core system. This repo is one collector: a small helper
process that reads one Jira Cloud site and returns facts. Eshu's
component host starts it per claim, sends one bounded
`collector-sdk/v1alpha1` request on stdin, and reads one result from
stdout (`collector --sdk-stdio`). The host validates and commits;
this program stores nothing and holds no database, graph, queue, or
lease handle. The picture is in
[diagrams](../diagrams/README.md#system-context), and the per-claim
flow is the [claim lifecycle](../diagrams/README.md#claim-lifecycle).

The component behind that table is `dev.eshu.collector.jira`, version
`0.2.0`, collector kind `jira`. It declares support for Eshu core
`>=0.0.5 <0.2.0` and speaks `collector-sdk/v1alpha1` over the process
adapter. It's worth checking that range against your core version
before you enable it, because a mismatch makes the host refuse the
component.

## Components in this repo

- The binary under `cmd/` is the process adapter entry point. It also
  seeds itself into a component folder (`collector seed`).
- `internal/collector` holds config parsing, the provider client, fact
  building, and failure classification; the root package holds only the
  embedded `manifest.yaml`.
- `manifest.yaml` is embedded into the binary and declares identity,
  the fact list, and the core range. It keeps an all-zero placeholder
  image digest on purpose; the deployed digest is stamped at seed
  time (see [seed and enable](../guides/seed-and-enable.md)).
- Boundary tests fail the build if this repo ever imports Eshu core
  internals or another collector.

## Stack

Go, the collector SDK, and the exact module pins are listed in the
[configuration reference](../reference/configuration.md) under its
versions section. `go.mod` is the version of record; please don't
substitute another SDK line.

## Boundaries

What it never does, and the deliberate limits, are covered in
[concepts](../concepts/README.md). Facts it can emit are in the
[facts reference](../reference/facts.md).
