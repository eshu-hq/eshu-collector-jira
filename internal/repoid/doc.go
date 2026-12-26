// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package repoid derives the canonical repository identifier that Jira
// external links carry as linked_repository_id.
//
// COPIED CODE: NormalizeRemoteURL and CanonicalRepositoryID are copies of the
// Eshu core functions in go/internal/repositoryidentity (eshu-hq/eshu), which
// is not importable from a standalone collector. The identifier must match
// what core stores for every repository, so the golden table in
// golden_table_test.go pins this copy against values produced by the in-tree
// functions. Replace this package with a published eshu-sdk helper when one
// exists, alongside the stable-id and HTTP helpers.
package repoid
