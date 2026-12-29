# internal/repoid

Derives canonical repository identifiers (`linked_repository_id`) from remote
repository URLs attached to Jira external and dev-status links.

## Contract

- `NormalizeRemoteURL` and `CanonicalRepositoryID` mirror Eshu core's
  `go/internal/repositoryidentity` without importing Eshu core internals.
- `golden_table_test.go` pins parity against the core canonical outputs so
  emitted `work_item.external_link` facts correlate cleanly in Eshu's graph.
