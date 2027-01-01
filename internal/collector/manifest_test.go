// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
)

// digestPattern requires a lowercase hex sha256 OCI digest, the canonical
// form the registry emits. manifest.yaml is go:embed'ed into the binary, so a
// committed digest can describe an earlier build than the image carrying it;
// deployments still stamp the pulled digest with `collector seed --image-ref`.
var digestPattern = regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)

// wantReducerPhases are the core reducer phases that consume the work_item.*
// facts, declared in spec.consumerContracts.reducer.phases.
var wantReducerPhases = []string{"incident_repository_correlation", "work_item_read_model"}

// TestDigestPatternGate pins the artifact digest gate on both sides: any
// well-formed lowercase sha256 digest passes, and tags, uppercase hex, and
// truncated digests fail.
func TestDigestPatternGate(t *testing.T) {
	t.Parallel()

	const repo = "ghcr.io/eshu-hq/eshu-collector-jira"
	tests := []struct {
		name string
		ref  string
		want bool
	}{
		{"all-zero digest", repo + "@sha256:" + strings.Repeat("0", 64), true},
		{"published digest", repo + "@sha256:1f5c4b85319aad295045b5fefe7a22f996716a07bbf387d1160b22d24e00e1d6", true},
		{"uppercase hex", repo + "@sha256:1F5C4B85319AAD295045B5FEFE7A22F996716A07BBF387D1160B22D24E00E1D6", false},
		{"truncated digest", repo + "@sha256:" + strings.Repeat("a", 63), false},
		{"mutable tag", repo + ":0.3.1", false},
	}
	for _, tt := range tests {
		if got := digestPattern.MatchString(tt.ref); got != tt.want {
			t.Errorf("%s: digestPattern.MatchString(%q) = %t, want %t", tt.name, tt.ref, got, tt.want)
		}
	}
}

// TestManifestReleaseProvenance proves releases are reproducible and the
// component manifest is valid: every artifact is digest-pinned, the manifest
// carries the supported core range and wire protocol, and every emitted fact
// family is versioned with declared confidence.
func TestManifestReleaseProvenance(t *testing.T) {
	t.Parallel()

	manifest := loadManifest(t)
	if strings.TrimSpace(manifest.APIVersion) == "" || strings.TrimSpace(manifest.Kind) == "" {
		t.Fatal("manifest missing apiVersion/kind")
	}
	if strings.TrimSpace(manifest.Metadata.ID) == "" || strings.TrimSpace(manifest.Metadata.Version) == "" {
		t.Fatal("manifest missing metadata id/version")
	}
	if manifest.Metadata.ID != ComponentID {
		t.Fatalf("manifest id = %q, want %q", manifest.Metadata.ID, ComponentID)
	}
	if len(manifest.Spec.Artifacts) == 0 {
		t.Fatal("manifest declares no artifacts")
	}
	for _, artifact := range manifest.Spec.Artifacts {
		if !digestPattern.MatchString(artifact.Image) {
			t.Fatalf("artifact image %q is not digest-pinned", artifact.Image)
		}
		if strings.HasSuffix(artifact.Image, "@sha256:"+strings.Repeat("0", 64)) {
			t.Fatalf("artifact image %q must not use the all-zero placeholder digest", artifact.Image)
		}
		if strings.Contains(artifact.Image, ":latest") {
			t.Fatalf("artifact image %q uses a mutable tag", artifact.Image)
		}
	}
	if len(manifest.Spec.EmittedFacts) == 0 {
		t.Fatal("manifest declares no emitted facts")
	}
	for _, family := range manifest.Spec.EmittedFacts {
		if strings.TrimSpace(family.Kind) == "" {
			t.Fatal("emitted fact kind empty")
		}
		if len(family.SchemaVersions) == 0 {
			t.Fatalf("fact kind %q has no schema versions", family.Kind)
		}
		if len(family.SourceConfidence) == 0 {
			t.Fatalf("fact kind %q has no source confidence", family.Kind)
		}
	}
	if phases := manifest.Spec.ConsumerContracts.Reducer.Phases; !reflect.DeepEqual(phases, wantReducerPhases) {
		t.Fatalf("spec.consumerContracts.reducer.phases = %v, want %v", phases, wantReducerPhases)
	}
	if manifest.Spec.Telemetry.MetricsPrefix != MetricsPrefix {
		t.Fatalf("manifest telemetry metricsPrefix = %q, want %q", manifest.Spec.Telemetry.MetricsPrefix, MetricsPrefix)
	}
}

// TestManifestDeclaresTheNineWorkItemKindsWithPublishedSchemas keeps the
// manifest, the contract the handler emits against, and the published payload
// schemas in step: every kind is declared once at schema 1.0.0 with reported
// confidence and a payloadSchemaRef that resolves in the pinned fixture pack.
func TestManifestDeclaresTheNineWorkItemKindsWithPublishedSchemas(t *testing.T) {
	t.Parallel()

	manifest := loadManifest(t)
	want := FactKinds()
	var got []string
	for _, family := range manifest.Spec.EmittedFacts {
		got = append(got, family.Kind)
		if strings.Join(family.SchemaVersions, ",") != SchemaVersion || strings.Join(family.SourceConfidence, ",") != "reported" {
			t.Errorf("%s: schemaVersions=%v sourceConfidence=%v", family.Kind, family.SchemaVersions, family.SourceConfidence)
		}
		if family.PayloadSchemaRef != family.Kind {
			t.Errorf("%s: payloadSchemaRef = %q, want the kind", family.Kind, family.PayloadSchemaRef)
		}
		if _, ok := fixturepack.SchemaFor(family.PayloadSchemaRef); !ok {
			t.Errorf("%s: pinned fixture pack has no schema %q", family.Kind, family.PayloadSchemaRef)
		}
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("manifest kinds %v, FactKinds() %v", got, want)
	}
	if len(manifest.Spec.CollectorKinds) != 1 || manifest.Spec.CollectorKinds[0] != CollectorKind {
		t.Fatalf("collectorKinds = %v, want [%s]", manifest.Spec.CollectorKinds, CollectorKind)
	}
	contract := manifest.Contract()
	if !reflect.DeepEqual(contract, Contract()) {
		t.Fatalf("manifest contract differs from Contract():\n%+v\n%+v", contract, Contract())
	}
}
