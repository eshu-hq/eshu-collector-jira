// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
)

const producerFixtureRelPath = "testdata/contract-fixture.json"

func producerFixturePayloadSchemas(t *testing.T, manifest conformance.Manifest) map[string]json.RawMessage {
	t.Helper()

	schemas := make(map[string]json.RawMessage, len(manifest.Spec.EmittedFacts))
	for _, family := range manifest.Spec.EmittedFacts {
		ref := family.PayloadSchemaRef
		if ref == "" {
			ref = family.Kind
		}
		raw, ok := fixturepack.SchemaFor(ref)
		if !ok {
			t.Fatalf("fixturepack missing schema for %q", ref)
		}
		schemas[family.Kind] = raw
	}
	return schemas
}

func producerFixtureScenario(t *testing.T) replayScenario {
	t.Helper()

	scenario := loadScenario(t, "basic")
	responses := make(map[string]replayResult, len(scenario.Responses))
	for k, v := range scenario.Responses {
		responses[k] = v
	}
	// Degrade one secondary issue's dev-status summary with 403 so the
	// producer fixture exercises work_item.metadata_warning alongside all
	// eight other declared fact kinds in a single HTTP collection.
	responses["GET /rest/dev-status/latest/issue/summary?issueId=10002"] = replayResult{
		Status: http.StatusForbidden,
		Body:   json.RawMessage(`{"errorMessages":["dev-status forbidden for fixture warning coverage"]}`),
	}
	scenario.Responses = responses
	return scenario
}

func TestProducerFixtureConformance(t *testing.T) {
	t.Parallel()

	scenario := producerFixtureScenario(t)
	srv, httpClient := newScenarioHTTPServer(t, scenario)
	manifest := loadManifest(t)
	contract := manifest.Contract()
	schemas := producerFixturePayloadSchemas(t, manifest)

	collect := func() (sdk.Result, error) {
		handler := Handler{
			Getenv: scenario.getenv,
			Now:    func() time.Time { return scenario.Now },
			NewClient: func(target TargetConfig) (EvidenceClient, error) {
				return NewHTTPClient(HTTPClientConfig{
					BaseURL: target.BaseURL,
					Email:   target.Email,
					Token:   target.Token,
					Client:  httpClient,
				})
			},
			Log: &bytes.Buffer{},
		}
		res := handler.Handle(t.Context(), scenario.requestFor())
		if res.State != sdk.ResultPartial && res.State != sdk.ResultComplete {
			return sdk.Result{}, fmt.Errorf("Handle() state = %q, want partial or complete", res.State)
		}
		for i := range res.Statuses {
			if res.Statuses[i].SourceLatencyMS < 0 {
				return sdk.Result{}, fmt.Errorf("statuses[%d].SourceLatencyMS = %d, want >= 0", i, res.Statuses[i].SourceLatencyMS)
			}
			res.Statuses[i].SourceLatencyMS = 0
		}
		return res, nil
	}

	coreFacts, reserved := hostCoreFacts(manifest)
	opts := conformance.VerifyProducerFixtureOptions{
		ProducerFixtureOptions: conformance.ProducerFixtureOptions{
			PayloadSchemas:    schemas,
			Contract:          &contract,
			Manifest:          &manifest,
			CoreFacts:         coreFacts,
			ReservedFactKinds: reserved,
			HostRewrites: map[string]string{
				srv.URL:                           "https://jira.example.test",
				"fixture.invalid":                 "example.test",
				"example.invalid":                 "example.test",
				"https://github.com/Eshu-HQ/Eshu": "https://git.example.test/example-org/example-repo",
			},
			EnforcePlaceholderHosts: true,
		},
		Collect: collect,
	}

	fixturePath := repoFile(t, "testdata", "contract-fixture.json")
	pinPath := repoFile(t, "testdata", "contract-fixture.pin.json")

	if os.Getenv("ESHU_UPDATE_PRODUCER_FIXTURE") == "1" {
		artifact, err := conformance.VerifyProducerFixture(opts)
		if err != nil {
			t.Fatalf("VerifyProducerFixture(update) error = %v", err)
		}
		writeProducerFixture(t, fixturePath, pinPath, artifact)
		return
	}

	committedJSON, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read %s: %v (run with ESHU_UPDATE_PRODUCER_FIXTURE=1)", fixturePath, err)
	}
	pinRaw, err := os.ReadFile(pinPath)
	if err != nil {
		t.Fatalf("read %s: %v (run with ESHU_UPDATE_PRODUCER_FIXTURE=1)", pinPath, err)
	}
	var pin conformance.ProducerFixturePin
	if err := json.Unmarshal(pinRaw, &pin); err != nil {
		t.Fatalf("decode %s: %v", pinPath, err)
	}

	opts.CommittedJSON = committedJSON
	opts.CommittedSHA256 = pin.SHA256

	artifact, err := conformance.VerifyProducerFixture(opts)
	if err != nil {
		t.Fatalf("VerifyProducerFixture() error = %v", err)
	}

	if pin.SchemaVersion != conformance.ProducerFixturePinSchemaVersion {
		t.Fatalf("pin.SchemaVersion = %q, want %q", pin.SchemaVersion, conformance.ProducerFixturePinSchemaVersion)
	}
	if pin.FixturePath != producerFixtureRelPath {
		t.Fatalf("pin.FixturePath = %q, want %q", pin.FixturePath, producerFixtureRelPath)
	}
	if pin.FactCount != artifact.FactCount {
		t.Fatalf("pin.FactCount = %d, want %d", pin.FactCount, artifact.FactCount)
	}
	if !slices.Equal(pin.FactKinds, artifact.FactKinds) {
		t.Fatalf("pin.FactKinds = %v, want %v", pin.FactKinds, artifact.FactKinds)
	}
	if pin.SHA256 != artifact.SHA256 {
		t.Fatalf("pin.SHA256 = %q, want %q", pin.SHA256, artifact.SHA256)
	}
	for _, wantKind := range FactKinds() {
		if !slices.Contains(artifact.FactKinds, wantKind) {
			t.Errorf("producer fixture missing declared fact kind %q", wantKind)
		}
	}
}

func writeProducerFixture(t *testing.T, fixturePath, pinPath string, artifact conformance.ProducerFixtureArtifact) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(fixturePath), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(fixturePath), err)
	}
	if err := os.WriteFile(fixturePath, artifact.CanonicalJSON, 0o644); err != nil {
		t.Fatalf("write %s: %v", fixturePath, err)
	}
	pinBytes, err := json.MarshalIndent(artifact.Pin(producerFixtureRelPath), "", "  ")
	if err != nil {
		t.Fatalf("marshal pin: %v", err)
	}
	pinBytes = append(pinBytes, '\n')
	if err := os.WriteFile(pinPath, pinBytes, 0o644); err != nil {
		t.Fatalf("write %s: %v", pinPath, err)
	}
}
