// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package collector at the repository root holds only the embedded
// component manifest. manifest.yaml stays at the repository root so
// external URLs, release workflows, and Dockerfiles keep resolving it,
// and go:embed cannot reach it from a subdirectory. The collector
// implementation lives in internal/collector; cmd/collector imports
// this package solely for ManifestYAML.
package collector
