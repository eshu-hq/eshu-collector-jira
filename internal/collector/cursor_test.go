// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"

	"github.com/eshu-hq/eshu-collector-jira/internal/scopecursor"
)

// probeClient is the real replay-backed client plus a scripted probe, so a
// test sees both the facts a full collection produces and every HTTP call a
// claim makes.
type probeClient struct {
	HTTPClient
	updated bool
	err     error
	calls   int
	since   []time.Time
}

func (p *probeClient) ProbeUpdatedSince(_ context.Context, _ TargetConfig, since time.Time) (bool, error) {
	p.calls++
	p.since = append(p.since, since)
	return p.updated, p.err
}

// plainClient hides the probe, standing in for a client without one.
type plainClient struct{ HTTPClient }

type cursorRun struct {
	result    sdk.Result
	update    *scopecursor.Update
	probe     *probeClient
	transport *replayTransport
	logs      string
}

// runCursor runs one claim of a scenario at now, with an optional stored host
// cursor, and a scripted probe answer.
func runCursor(
	t *testing.T,
	name string,
	now time.Time,
	stored map[string]any,
	probe *probeClient,
	edit func(*replayScenario, *Request),
) cursorRun {
	t.Helper()
	scenario := loadScenario(t, name)
	scenario.Now = now
	request := scenario.requestFor()
	request.Claim.Deadline = now.Add(time.Hour)
	if stored != nil {
		config := make(map[string]any, len(request.Config)+1)
		for key, value := range request.Config {
			config[key] = value
		}
		config[scopecursor.HostConfigKey] = stored
		request.Config = config
	}
	if edit != nil {
		edit(&scenario, &request)
	}
	handler, transport, logs := scenario.handlerFor()
	if probe == nil {
		probe = &probeClient{}
	}
	handler.NewClient = func(target TargetConfig) (EvidenceClient, error) {
		client, err := NewHTTPClient(HTTPClientConfig{
			BaseURL: target.BaseURL, Email: target.Email, Token: target.Token, Client: transport.client(),
		})
		probe.HTTPClient = client
		return probe, err
	}
	result, update := handler.HandleWithCursor(t.Context(), request)
	return cursorRun{result: result, update: update, probe: probe, transport: transport, logs: logs.String()}
}

// hostCursor renders an emitted cursor update the way the host injects it on
// the next claim.
func hostCursor(t *testing.T, update *scopecursor.Update) map[string]any {
	t.Helper()
	if update == nil {
		t.Fatal("no cursor update to store")
	}
	raw := map[string]any{
		"cursor_value": update.CursorValue,
		"watermark_at": update.WatermarkAt,
		"cas_version":  float64(1),
		"updated_at":   "2026-10-01T12:00:00Z",
	}
	meta := map[string]any{}
	for key, value := range update.Metadata {
		meta[key] = value
	}
	raw["metadata"] = meta
	return raw
}

func baseTime() time.Time { return time.Date(2026, time.October, 1, 12, 3, 42, 0, time.UTC) }

func mustLogDecision(t *testing.T, logs string, decision scopecursor.Decision, reason string) {
	t.Helper()
	want := `"cursor_decision":"` + string(decision) + `"`
	if !strings.Contains(logs, want) || (reason != "" && !strings.Contains(logs, `"reason":"`+reason+`"`)) {
		t.Fatalf("logs = %q, want decision %s reason %q", logs, decision, reason)
	}
	if strings.Count(logs, `"event":"scope_cursor"`) != 1 {
		t.Fatalf("logs = %q, want exactly one scope_cursor line", logs)
	}
}

func fetchedEvidence(calls []string) []string {
	var found []string
	for _, call := range calls {
		for _, marker := range []string{"/changelog", "/remotelink", "dev-status", "/field/search", "/project/search", "/statuses/search", "/workflows/search", "/issuetype/"} {
			if strings.Contains(call, marker) {
				found = append(found, call)
			}
		}
	}
	return found
}

func TestFirstClaimEmitsFullResultWithMinuteTruncatedWatermarkCursor(t *testing.T) {
	t.Parallel()

	now := baseTime()
	run := runCursor(t, "basic", now, nil, nil, nil)
	mustNotMiss(t, run.transport)
	if run.result.State != sdk.ResultComplete || len(run.result.Facts) == 0 {
		t.Fatalf("State=%q facts=%d, want a full complete emit", run.result.State, len(run.result.Facts))
	}
	mustValidate(t, run.result)
	mustConform(t, run.result)
	if run.probe.calls != 0 {
		t.Fatalf("probe calls = %d, want 0 without a stored cursor", run.probe.calls)
	}
	update := run.update
	if update == nil || update.Hold {
		t.Fatalf("update = %+v, want an advancing cursor", update)
	}
	if err := scopecursor.ValidateUpdate(update); err != nil {
		t.Fatalf("ValidateUpdate() error = %v", err)
	}
	if update.CursorValue == "" || update.CursorValue != run.result.Generation.FreshnessHint {
		t.Fatalf("cursor_value = %q, want the freshness hint %q", update.CursorValue, run.result.Generation.FreshnessHint)
	}
	// 12:03:42 minus the 5 minute overlap is 11:58:42, rounded down to the minute.
	if want := "2026-10-01T11:58:00Z"; update.WatermarkAt != want {
		t.Fatalf("watermark_at = %q, want %q", update.WatermarkAt, want)
	}
	meta := update.Metadata
	if meta[scopecursor.MetaDigestVersion] != DigestVersion || meta[scopecursor.MetaFullAt] != "2026-10-01T12:03:42Z" {
		t.Fatalf("metadata = %v, want digest_version %s and full_at at probe start", meta, DigestVersion)
	}
	if fp := meta[scopecursor.MetaConfigFingerprint]; len(fp) != 64 || strings.Trim(fp, "0123456789abcdef") != "" {
		t.Fatalf("config_fingerprint = %q, want 64 lowercase hex characters", fp)
	}
	mustLogDecision(t, run.logs, scopecursor.DecisionMiss, reasonNoCursor)
	var out bytes.Buffer
	if err := scopecursor.Encode(&out, run.result, update); err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	for _, secret := range []string{testToken, "bot@fixture.invalid", "jira.fixture.invalid", "project = ESHU"} {
		if strings.Contains(out.String()[strings.Index(out.String(), `"cursor"`):], secret) || strings.Contains(run.logs, secret) {
			t.Fatalf("cursor or log leaks %q", secret)
		}
	}
}

func TestSecondClaimWithNoUpdatedIssuesReturnsUnchangedWithoutFetching(t *testing.T) {
	t.Parallel()

	first := runCursor(t, "basic", baseTime(), nil, nil, nil)
	stored := hostCursor(t, first.update)
	later := baseTime().Add(time.Hour)
	second := runCursor(t, "basic", later, stored, &probeClient{updated: false}, nil)

	if second.result.State != sdk.ResultUnchanged || len(second.result.Facts) != 0 {
		t.Fatalf("State=%q facts=%d, want unchanged with no facts", second.result.State, len(second.result.Facts))
	}
	if got := second.result.Statuses; len(got) != 1 || got[0].Class != sdk.StatusProgress || got[0].FactCount != 0 {
		t.Fatalf("Statuses = %+v, want one progress status with 0 facts", got)
	}
	mustValidate(t, second.result)
	mustConform(t, second.result)
	if second.probe.calls != 1 {
		t.Fatalf("probe calls = %d, want 1", second.probe.calls)
	}
	if want := time.Date(2026, 10, 1, 11, 58, 0, 0, time.UTC); !second.probe.since[0].Equal(want) {
		t.Fatalf("probe since = %v, want the stored watermark %v", second.probe.since[0], want)
	}
	if calls := second.transport.sortedCalls(); len(calls) != 0 {
		t.Fatalf("an unchanged claim made provider calls %v, want none beyond the probe", calls)
	}
	if found := fetchedEvidence(second.transport.sortedCalls()); len(found) != 0 {
		t.Fatalf("fetched evidence on an unchanged claim: %v", found)
	}
	got := second.update
	if got == nil || got.Hold || got.CursorValue != first.update.CursorValue || got.WatermarkAt != first.update.WatermarkAt {
		t.Fatalf("update = %+v, want the stored cursor value and watermark preserved", got)
	}
	if got.Metadata[scopecursor.MetaFullAt] != first.update.Metadata[scopecursor.MetaFullAt] {
		t.Fatalf("full_at = %q, want %q kept so the age cap keeps counting", got.Metadata[scopecursor.MetaFullAt], first.update.Metadata[scopecursor.MetaFullAt])
	}
	if err := scopecursor.ValidateUpdate(got); err != nil {
		t.Fatalf("ValidateUpdate() error = %v", err)
	}
	mustLogDecision(t, second.logs, scopecursor.DecisionUnchanged, reasonProbeUnchanged)
}

func TestUnchangedClaimsKeepFullAtSoTheBackstopStillFires(t *testing.T) {
	t.Parallel()

	first := runCursor(t, "basic", baseTime(), nil, nil, nil)
	stored := hostCursor(t, first.update)
	second := runCursor(t, "basic", baseTime().Add(3*time.Hour), stored, &probeClient{}, nil)
	if second.result.State != sdk.ResultUnchanged {
		t.Fatalf("State = %q, want unchanged", second.result.State)
	}
	third := runCursor(t, "basic", baseTime().Add(6*time.Hour), hostCursor(t, second.update), &probeClient{}, nil)
	if third.result.State != sdk.ResultComplete || third.probe.calls != 0 {
		t.Fatalf("State=%q probe calls=%d, want a forced full emit after 6h of unchanged claims", third.result.State, third.probe.calls)
	}
}

func TestUpdatedIssueRunsFullCollectionAndAdvancesCursor(t *testing.T) {
	t.Parallel()

	first := runCursor(t, "basic", baseTime(), nil, nil, nil)
	stored := hostCursor(t, first.update)
	later := baseTime().Add(time.Hour)
	second := runCursor(t, "basic", later, stored, &probeClient{updated: true}, func(s *replayScenario, _ *Request) {
		retitleFirstIssue(t, s)
	})
	mustNotMiss(t, second.transport)
	if second.result.State != sdk.ResultComplete || len(second.result.Facts) == 0 {
		t.Fatalf("State=%q facts=%d, want a full emit after an updated issue", second.result.State, len(second.result.Facts))
	}
	if second.result.Generation.FreshnessHint == first.result.Generation.FreshnessHint {
		t.Fatal("freshness hint did not change with the issue content")
	}
	if found := fetchedEvidence(second.transport.sortedCalls()); len(found) == 0 {
		t.Fatal("full collection fetched no evidence")
	}
	got := second.update
	if got == nil || got.Hold || got.CursorValue != second.result.Generation.FreshnessHint {
		t.Fatalf("update = %+v, want the new freshness hint", got)
	}
	if want := "2026-10-01T12:58:00Z"; got.WatermarkAt != want {
		t.Fatalf("watermark_at = %q, want %q (advanced)", got.WatermarkAt, want)
	}
	if want := "2026-10-01T13:03:42Z"; got.Metadata[scopecursor.MetaFullAt] != want {
		t.Fatalf("full_at = %q, want %q", got.Metadata[scopecursor.MetaFullAt], want)
	}
	mustLogDecision(t, second.logs, scopecursor.DecisionAdvanced, reasonUpdated)
}

func TestProbeHitWithIdenticalDigestIsUnchangedAndAdvancesWatermark(t *testing.T) {
	t.Parallel()

	first := runCursor(t, "basic", baseTime(), nil, nil, nil)
	later := baseTime().Add(time.Hour)
	second := runCursor(t, "basic", later, hostCursor(t, first.update), &probeClient{updated: true}, nil)
	if second.result.State != sdk.ResultUnchanged || len(second.result.Facts) != 0 {
		t.Fatalf("State=%q facts=%d, want unchanged when the digest matches", second.result.State, len(second.result.Facts))
	}
	mustValidate(t, second.result)
	got := second.update
	if got == nil || got.CursorValue != first.update.CursorValue || got.WatermarkAt != "2026-10-01T12:58:00Z" {
		t.Fatalf("update = %+v, want the digest kept and the watermark advanced", got)
	}
	if got.Metadata[scopecursor.MetaFullAt] != first.update.Metadata[scopecursor.MetaFullAt] {
		t.Fatal("full_at moved on an unchanged digest")
	}
	mustLogDecision(t, second.logs, scopecursor.DecisionUnchanged, reasonDigestUnchanged)
}

func TestBackstopForcesFullEmitAndSkipsTheProbe(t *testing.T) {
	t.Parallel()

	first := runCursor(t, "basic", baseTime(), nil, nil, nil)
	stored := hostCursor(t, first.update)
	cases := map[string]struct {
		age       time.Duration
		wantProbe int
		wantState sdk.ResultState
	}{
		"just inside the cap": {age: 6*time.Hour - time.Second, wantProbe: 1, wantState: sdk.ResultUnchanged},
		"at the cap":          {age: 6 * time.Hour, wantProbe: 0, wantState: sdk.ResultComplete},
		"past the cap":        {age: 30 * time.Hour, wantProbe: 0, wantState: sdk.ResultComplete},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run := runCursor(t, "basic", baseTime().Add(tc.age), stored, &probeClient{}, nil)
			if run.result.State != tc.wantState || run.probe.calls != tc.wantProbe {
				t.Fatalf("State=%q probe calls=%d, want %q and %d", run.result.State, run.probe.calls, tc.wantState, tc.wantProbe)
			}
			if tc.wantState != sdk.ResultComplete {
				return
			}
			if len(run.result.Facts) == 0 {
				t.Fatal("backstop emit carried no facts, so deletes could not retire")
			}
			wantFullAt := baseTime().Add(tc.age).UTC().Format(time.RFC3339)
			if run.update == nil || run.update.Metadata[scopecursor.MetaFullAt] != wantFullAt {
				t.Fatalf("update = %+v, want full_at reset to %s", run.update, wantFullAt)
			}
			mustLogDecision(t, run.logs, scopecursor.DecisionBackstopForced, reasonBackstop)
		})
	}
}

// retitleFirstIssue changes the summary of the first issue the scenario's
// search returns, so a full collection produces a different content digest.
func retitleFirstIssue(t *testing.T, scenario *replayScenario) {
	t.Helper()
	const key = "POST /rest/api/3/search/jql#"
	entry := scenario.Responses[key]
	var body map[string]any
	if err := json.Unmarshal(entry.Body, &body); err != nil {
		t.Fatalf("decode search page: %v", err)
	}
	issues, _ := body["issues"].([]any)
	if len(issues) == 0 {
		t.Fatal("search page has no issues")
	}
	fields := issues[0].(map[string]any)["fields"].(map[string]any)
	fields["summary"] = "Retitled after the first claim"
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	entry.Body = encoded
	scenario.Responses[key] = entry
}
