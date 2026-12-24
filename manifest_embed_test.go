// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"os"
	"testing"
)

func TestManifestYAMLMatchesCheckedInManifest(t *testing.T) {
	t.Parallel()

	if len(ManifestYAML) == 0 {
		t.Fatal("ManifestYAML is empty")
	}
	onDisk, err := os.ReadFile("manifest.yaml")
	if err != nil {
		t.Fatalf("os.ReadFile(manifest.yaml) error = %v", err)
	}
	if !bytes.Equal(ManifestYAML, onDisk) {
		t.Fatal("ManifestYAML differs from manifest.yaml")
	}
}
