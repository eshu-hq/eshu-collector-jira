// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
)

var updateConformanceFixtures = flag.Bool("update-conformance-fixtures", false,
	"rewrite testdata/conformance from the HTTP fixture scenarios")

// conformanceFixtures maps each checked-in SDK result fixture to the recorded
// scenario that produces it. The fixtures are what `eshu component conform`
// reads, so the CLI and these tests judge the same bytes.
var conformanceFixtures = []struct {
	file     string
	scenario string
	state    sdk.ResultState
}{
	{"complete.json", "basic", sdk.ResultComplete},
	{"partial.json", "degraded", sdk.ResultPartial},
	{"retryable.json", "failure_rate_limited", sdk.ResultRetryable},
	{"terminal.json", "failure_unauthorized", sdk.ResultTerminal},
}

// newScenarioHTTPServer serves a recorded Jira scenario over a deterministic
// local TLS HTTP server and returns an *http.Client whose standard
// http.Transport dials the local server while preserving the scenario's
// configured HTTPS host URL.
func newScenarioHTTPServer(t *testing.T, scenario replayScenario) (*httptest.Server, *http.Client) {
	t.Helper()

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
			_ = r.Body.Close()
		}
		key := replayKey(r.Method, r.URL, body)
		entry, ok := scenario.Responses[key]
		if !ok {
			entry = replayResult{
				Status: http.StatusNotFound,
				Body:   json.RawMessage(`{"errorMessages":["no replay entry"]}`),
			}
		}
		w.Header().Set("Content-Type", "application/json")
		for name, value := range entry.Headers {
			w.Header().Set(name, value)
		}
		w.WriteHeader(entry.Status)
		_, _ = w.Write(entry.Body)
	}))
	t.Cleanup(srv.Close)

	baseTransport, ok := srv.Client().Transport.(*http.Transport)
	if !ok {
		t.Fatalf("httptest.NewTLSServer client transport = %T, want *http.Transport", srv.Client().Transport)
	}
	transport := baseTransport.Clone()
	transport.TLSClientConfig = transport.TLSClientConfig.Clone()
	transport.TLSClientConfig.ServerName = "127.0.0.1"
	dialer := &net.Dialer{}
	addr := srv.Listener.Addr().String()
	transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, network, addr)
	}
	return srv, &http.Client{Transport: transport}
}

// collectScenarioHTTP drives Handler.Handle -> NewHTTPClient -> Collect over
// HTTP against a deterministic local httptest server.
func collectScenarioHTTP(t *testing.T, name string) sdk.Result {
	t.Helper()
	scenario := loadScenario(t, name)
	_, httpClient := newScenarioHTTPServer(t, scenario)
	logs := &bytes.Buffer{}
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
		Log: logs,
	}
	return handler.Handle(t.Context(), scenario.requestFor())
}

func encodeFixture(t *testing.T, result sdk.Result) []byte {
	t.Helper()
	encoded, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(encoded, '\n')
}

// TestConformanceFixturesAreCurrent keeps testdata/conformance byte-equal to
// what the handler produces over HTTP. Run with -update-conformance-fixtures
// after a deliberate output change, then read the diff.
func TestConformanceFixturesAreCurrent(t *testing.T) {
	for _, fixture := range conformanceFixtures {
		result := collectScenarioHTTP(t, fixture.scenario)
		want := encodeFixture(t, result)
		path := repoFile(t, "testdata", "conformance", fixture.file)
		if *updateConformanceFixtures {
			if err := os.WriteFile(path, want, 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v (run with -update-conformance-fixtures)", path, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s is stale; rerun with -update-conformance-fixtures and review the diff", fixture.file)
		}
	}
}

// TestConformanceHarnessPassesHTTPCollectedFixtures runs the public SDK
// conformance harness over results produced by real Collect() calls against
// deterministic local httptest servers, covering all 9 declared fact kinds.
func TestConformanceHarnessPassesHTTPCollectedFixtures(t *testing.T) {
	t.Parallel()

	manifest := loadManifest(t)
	results := make([]sdk.Result, 0, len(conformanceFixtures))
	seenKinds := make(map[string]bool, len(FactKinds()))
	for _, fixture := range conformanceFixtures {
		result := collectScenarioHTTP(t, fixture.scenario)
		if result.State != fixture.state {
			t.Fatalf("%s: state = %q, want %q", fixture.scenario, result.State, fixture.state)
		}
		for _, fact := range result.Facts {
			seenKinds[fact.Kind] = true
		}
		results = append(results, result)
	}
	for _, kind := range FactKinds() {
		if !seenKinds[kind] {
			t.Errorf("HTTP conformance fixtures did not exercise fact kind %q", kind)
		}
	}
	report := conformance.Run(conformanceRequest(manifest, results...))
	if !report.OK() {
		t.Fatalf("conformance findings = %#v, want passed", report.Findings)
	}
	if !report.Summary.IdempotentReemissionChecked {
		t.Fatal("IdempotentReemissionChecked = false, want true")
	}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"status":"passed"`, `"component_id":"` + ComponentID + `"`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("conformance report JSON missing %q: %s", want, raw)
		}
	}
}

// TestConformanceHarnessPassesTheCheckedInFixtures runs the public SDK
// conformance harness over the fixture files exactly as the CLI reads them,
// with the published payload schemas the manifest references.
func TestConformanceHarnessPassesTheCheckedInFixtures(t *testing.T) {
	t.Parallel()

	manifest := loadManifest(t)
	var results []sdk.Result
	for _, fixture := range conformanceFixtures {
		raw, err := os.ReadFile(repoFile(t, "testdata", "conformance", fixture.file))
		if err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		var result sdk.Result
		if err := decoder.Decode(&result); err != nil {
			t.Fatalf("%s: %v", fixture.file, err)
		}
		if result.State != fixture.state {
			t.Fatalf("%s: state = %q, want %q", fixture.file, result.State, fixture.state)
		}
		results = append(results, result)
	}
	report := conformance.Run(conformanceRequest(manifest, results...))
	if !report.OK() {
		t.Fatalf("conformance findings = %#v, want passed", report.Findings)
	}
	if !report.Summary.IdempotentReemissionChecked {
		t.Fatal("IdempotentReemissionChecked = false, want true")
	}
}

// TestConformanceRejectsAPayloadThatBreaksThePublishedSchema proves the
// harness is wired to the payload schemas, not a rubber stamp: dropping a
// required field from a real HTTP-collected fact must fail with
// payload_schema_invalid.
func TestConformanceRejectsAPayloadThatBreaksThePublishedSchema(t *testing.T) {
	t.Parallel()

	result := collectScenarioHTTP(t, "basic")
	for i := range result.Facts {
		if result.Facts[i].Kind == FactKindRecord {
			delete(result.Facts[i].Payload, "provider")
			break
		}
	}
	report := conformance.Run(conformanceRequest(loadManifest(t), result))
	if report.OK() || !hasFinding(report, conformance.FindingPayloadSchemaInvalid) {
		t.Fatalf("findings = %#v, want payload_schema_invalid", report.Findings)
	}
}
