// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package repoid derives the canonical repository identifier that Jira
// external links carry as linked_repository_id.
//
// NormalizeRemoteURL and CanonicalRepositoryID produce the same canonical
// repository identifiers that Eshu core uses; golden_table_test.go pins these
// outputs against recorded canonical digests. Replace this package with a
// published eshu-sdk helper when one becomes available.
package repoid
