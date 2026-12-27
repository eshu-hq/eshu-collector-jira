// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"

	"github.com/eshu-hq/eshu-collector-jira/internal/scopecursor"
)

func TestUnusableStoredCursorForcesFullEmit(t *testing.T) {
	t.Parallel()

	first := runCursor(t, "basic", baseTime(), nil, nil, nil)
	later := baseTime().Add(time.Hour)
	cases := map[string]struct {
		mutate func(map[string]any)
		reason string
	}{
		"config fingerprint changed": {
			mutate: func(c map[string]any) { c["metadata"].(map[string]any)[scopecursor.MetaConfigFingerprint] = "other" },
			reason: reasonGuardMismatch,
		},
		"digest version changed": {
			mutate: func(c map[string]any) {
				c["metadata"].(map[string]any)[scopecursor.MetaDigestVersion] = "jira-cursor-v0"
			},
			reason: reasonGuardMismatch,
		},
		"guards missing": {
			mutate: func(c map[string]any) { delete(c, "metadata") },
			reason: reasonGuardMismatch,
		},
		"no watermark": {
			mutate: func(c map[string]any) { delete(c, "watermark_at") },
			reason: reasonNoWatermark,
		},
		"no cursor value": {
			mutate: func(c map[string]any) { c["cursor_value"] = "" },
			reason: reasonNoWatermark,
		},
		"watermark in the future": {
			mutate: func(c map[string]any) { c["watermark_at"] = "2026-10-01T14:00:00Z" },
			reason: reasonFutureWatermark,
		},
		"full_at in the future": {
			mutate: func(c map[string]any) {
				c["metadata"].(map[string]any)[scopecursor.MetaFullAt] = "2027-01-01T00:00:00Z"
			},
			reason: reasonFutureFullAt,
		},
		"full_at unparseable": {
			mutate: func(c map[string]any) { c["metadata"].(map[string]any)[scopecursor.MetaFullAt] = "soon" },
			reason: reasonBackstop,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			stored := hostCursor(t, first.update)
			tc.mutate(stored)
			run := runCursor(t, "basic", later, stored, &probeClient{}, nil)
			if run.result.State != sdk.ResultComplete || len(run.result.Facts) == 0 || run.probe.calls != 0 {
				t.Fatalf("State=%q facts=%d probe calls=%d, want a full emit with no probe", run.result.State, len(run.result.Facts), run.probe.calls)
			}
			if run.update == nil || run.update.Hold || run.update.Metadata[scopecursor.MetaFullAt] != later.Format(time.RFC3339) {
				t.Fatalf("update = %+v, want a rewritten cursor with a fresh full_at", run.update)
			}
			if !strings.Contains(run.logs, `"reason":"`+tc.reason+`"`) {
				t.Fatalf("logs = %q, want reason %q", run.logs, tc.reason)
			}
		})
	}
}

func TestChangedConfigInvalidatesCursor(t *testing.T) {
	t.Parallel()

	first := runCursor(t, "basic", baseTime(), nil, nil, nil)
	stored := hostCursor(t, first.update)
	run := runCursor(t, "basic", baseTime().Add(time.Hour), stored, &probeClient{}, func(_ *replayScenario, request *Request) {
		request.Config["jql"] = "project = OTHER"
	})
	if run.probe.calls != 0 || run.result.State != sdk.ResultComplete {
		t.Fatalf("State=%q probe calls=%d, want a full emit after the JQL changed", run.result.State, run.probe.calls)
	}
	if run.update.Metadata[scopecursor.MetaConfigFingerprint] == first.update.Metadata[scopecursor.MetaConfigFingerprint] {
		t.Fatal("config fingerprint did not change with the JQL")
	}
}

func TestProbeFailureFallsBackToFullCollection(t *testing.T) {
	t.Parallel()

	first := runCursor(t, "basic", baseTime(), nil, nil, nil)
	stored := hostCursor(t, first.update)
	later := baseTime().Add(time.Hour)

	failed := runCursor(t, "basic", later, stored, &probeClient{err: errors.New("jira 400: invalid jql")}, func(s *replayScenario, _ *Request) {
		retitleFirstIssue(t, s)
	})
	if failed.result.State != sdk.ResultComplete || len(failed.result.Facts) == 0 || failed.update == nil || failed.update.Hold {
		t.Fatalf("State=%q update=%+v, want a full emit after a probe error", failed.result.State, failed.update)
	}
	mustLogDecision(t, failed.logs, scopecursor.DecisionMiss, reasonProbeFailed)
	if strings.Contains(failed.logs, "invalid jql") {
		t.Fatal("log quotes the probe error text")
	}

	// A client with no probe at all behaves the same way.
	scenario := loadScenario(t, "basic")
	scenario.Now = later
	request := scenario.requestFor()
	request.Claim.Deadline = later.Add(time.Hour)
	request.Config[scopecursor.HostConfigKey] = stored
	handler, transport, logs := scenario.handlerFor()
	handler.NewClient = func(target TargetConfig) (EvidenceClient, error) {
		client, err := NewHTTPClient(HTTPClientConfig{BaseURL: target.BaseURL, Email: target.Email, Token: target.Token, Client: transport.client()})
		return plainClient{client}, err
	}
	result, update := handler.HandleWithCursor(t.Context(), request)
	// Same content as the first claim, so the digest path answers unchanged.
	if result.State != sdk.ResultUnchanged || update == nil {
		t.Fatalf("State=%q update=%+v, want the digest check to answer", result.State, update)
	}
	if found := fetchedEvidence(transport.sortedCalls()); len(found) == 0 {
		t.Fatal("no prober: the full collection did not run")
	}
	if !strings.Contains(logs.String(), `"cursor_decision":"unchanged"`) {
		t.Fatalf("logs = %q", logs.String())
	}
}

func TestDegradedCollectionHoldsTheCursor(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"degraded", "paged"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			first := runCursor(t, "basic", baseTime(), nil, nil, nil)
			for _, stored := range []map[string]any{nil, hostCursor(t, first.update)} {
				run := runCursor(t, name, baseTime().Add(time.Hour), stored, &probeClient{updated: true}, nil)
				if run.result.State != sdk.ResultPartial {
					t.Fatalf("State = %q, want partial", run.result.State)
				}
				if run.update == nil || !run.update.Hold || run.update.CursorValue != "" || run.update.WatermarkAt != "" || len(run.update.Metadata) != 0 {
					t.Fatalf("update = %+v, want a bare hold", run.update)
				}
				var out bytes.Buffer
				if err := scopecursor.Encode(&out, run.result, run.update); err != nil {
					t.Fatalf("Encode() error = %v", err)
				}
				if !strings.Contains(out.String(), `"cursor":{"hold":true}`) {
					t.Fatalf("encoded result lacks the hold cursor: %s", out.String()[:min(out.Len(), 200)])
				}
				mustLogDecision(t, run.logs, scopecursor.DecisionHeld, reasonDegraded)
			}
		})
	}
}

func TestCollectionDegradedAndEmptyDigestHold(t *testing.T) {
	t.Parallel()

	cases := map[string]CollectionResult{
		"warning":      {MetadataWarnings: []MetadataWarning{{MetadataType: "field"}}},
		"truncated":    {SearchTruncated: true},
		"partial":      {Stats: CollectionStats{PartialFailures: 1}},
		"truncated ep": {Stats: CollectionStats{TruncatedEndpoints: 1}},
		"stale window": {Stats: CollectionStats{StaleWindows: 1}},
	}
	for name, collected := range cases {
		if !collectionDegraded(collected) {
			t.Errorf("%s: collectionDegraded = false, want true", name)
		}
		plan := cursorPlan{}
		withHint := sdk.Result{State: sdk.ResultComplete, Generation: sdk.Generation{FreshnessHint: "hint"}}
		_, update, decision, reason := plan.finishCursor(withHint, collected, 0)
		if update == nil || !update.Hold || decision != scopecursor.DecisionHeld || reason != reasonDegraded {
			t.Errorf("%s: update=%+v decision=%q reason=%q, want a hold on a complete-but-degraded result", name, update, decision, reason)
		}
	}
	if collectionDegraded(CollectionResult{}) {
		t.Error("a clean collection reported degraded")
	}
	plan := cursorPlan{}
	_, update, decision, reason := plan.finishCursor(sdk.Result{State: sdk.ResultComplete}, CollectionResult{}, 0)
	if update == nil || !update.Hold || decision != scopecursor.DecisionHeld || reason != reasonNoDigest {
		t.Errorf("empty digest: update=%+v decision=%q reason=%q, want a hold", update, decision, reason)
	}
}

func TestRetryableAndTerminalResultsNeverCarryACursor(t *testing.T) {
	t.Parallel()

	first := runCursor(t, "basic", baseTime(), nil, nil, nil)
	stored := hostCursor(t, first.update)
	cases := map[string]struct {
		scenario string
		want     sdk.ResultState
		edit     func(*replayScenario, *Request)
	}{
		"retryable server error": {scenario: "failure_server_error", want: sdk.ResultRetryable},
		"terminal unauthorized":  {scenario: "failure_unauthorized", want: sdk.ResultTerminal},
		"terminal bad config": {scenario: "basic", want: sdk.ResultTerminal, edit: func(_ *replayScenario, r *Request) {
			r.Config["bogus_key"] = true
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, cursor := range []map[string]any{nil, stored} {
				run := runCursor(t, tc.scenario, baseTime().Add(time.Hour), cursor, &probeClient{updated: true}, tc.edit)
				if run.result.State != tc.want {
					t.Fatalf("State = %q, want %q", run.result.State, tc.want)
				}
				if run.update != nil {
					t.Fatalf("update = %+v, want none on a %s result", run.update, tc.want)
				}
				if strings.Contains(run.logs, `"event":"scope_cursor"`) && !strings.Contains(run.logs, "ignored_invalid") {
					t.Fatalf("logs = %q, want no cursor decision on a failure", run.logs)
				}
				if err := scopecursor.Encode(&bytes.Buffer{}, run.result, scopecursor.Hold()); err == nil {
					t.Fatal("Encode accepted a cursor on a failure result")
				}
			}
		})
	}
}

func TestMalformedHostCursorStillEmitsAFreshCursor(t *testing.T) {
	t.Parallel()

	run := runCursor(t, "basic", baseTime(), map[string]any{"surprise": true}, nil, nil)
	if run.result.State != sdk.ResultComplete || run.update == nil || run.update.Hold {
		t.Fatalf("State=%q update=%+v, want a full emit with a fresh cursor", run.result.State, run.update)
	}
	if !strings.Contains(run.logs, `"reason":"decode_failed"`) {
		t.Fatalf("logs = %q, want the ignored_invalid line", run.logs)
	}
}

func TestConfigFingerprintCoversSettingsButNeverCredentials(t *testing.T) {
	t.Parallel()

	settings := func(edit func(map[string]any), env map[string]string) Settings {
		t.Helper()
		config := validConfig()
		if edit != nil {
			edit(config)
		}
		got, err := ParseSettings(config, "jira:site:fixture", func(key string) string {
			if value, ok := env[key]; ok {
				return value
			}
			return testEnv()(key)
		})
		if err != nil {
			t.Fatalf("ParseSettings() error = %v", err)
		}
		return got
	}
	base := configFingerprint(settings(nil, nil))
	if len(base) != 64 {
		t.Fatalf("fingerprint = %q, want 64 hex characters", base)
	}
	if got := configFingerprint(settings(nil, map[string]string{"JIRA_TOKEN": "rotated-token", "JIRA_EMAIL": "other@fixture.invalid"})); got != base {
		t.Fatal("rotating the credentials changed the fingerprint")
	}
	if got := configFingerprint(settings(func(c map[string]any) { c["email_env"] = "JIRA_JQL" }, nil)); got != base {
		t.Fatal("renaming a credential variable changed the fingerprint")
	}
	changes := map[string]func(map[string]any){
		"jql":         func(c map[string]any) { c["jql"] = "project = OTHER" },
		"site":        func(c map[string]any) { c["site_id"] = "other.atlassian.net" },
		"base url":    func(c map[string]any) { c["base_url"] = "https://other.example" },
		"issue limit": func(c map[string]any) { c["issue_limit"] = 7 },
		"changelog":   func(c map[string]any) { c["changelog_limit"] = 7 },
		"remote":      func(c map[string]any) { c["remote_link_limit"] = 7 },
		"metadata":    func(c map[string]any) { c["metadata_limit"] = 7 },
		"lookback":    func(c map[string]any) { c["updated_lookback"] = "2h" },
		"dev status":  func(c map[string]any) { c["include_dev_status"] = false },
		"dev app":     func(c map[string]any) { c["dev_status_application_type"] = "GitHub" },
		"max records": func(c map[string]any) { c["limits"] = map[string]any{"maxRecordsPerClaim": 11} },
		"max payload": func(c map[string]any) { c["limits"] = map[string]any{"maxPayloadBytes": 1000} },
		"max result":  func(c map[string]any) { c["limits"] = map[string]any{"maxResultBytes": 1000} },
	}
	for name, edit := range changes {
		if got := configFingerprint(settings(edit, nil)); got == base {
			t.Errorf("changing %s left the fingerprint unchanged", name)
		}
	}
	if got := configFingerprint(settings(func(c map[string]any) { c["issue_limit"] = 0 }, nil)); got != base {
		t.Error("an unset limit and its default produce different fingerprints")
	}
}

func TestWatermarkIsOverlapRoundedDownToTheMinute(t *testing.T) {
	t.Parallel()

	cases := map[time.Time]string{
		time.Date(2026, 10, 1, 12, 5, 0, 0, time.UTC):                   "2026-10-01T12:00:00Z",
		time.Date(2026, 10, 1, 12, 5, 59, 999, time.UTC):                "2026-10-01T12:00:00Z",
		time.Date(2026, 10, 1, 12, 4, 59, 0, time.UTC):                  "2026-10-01T11:59:00Z",
		time.Date(2026, 10, 1, 0, 2, 30, 0, time.UTC):                   "2026-09-30T23:57:00Z",
		time.Date(2026, 10, 1, 7, 5, 1, 0, time.FixedZone("x", 7*3600)): "2026-10-01T00:00:00Z",
	}
	for started, want := range cases {
		if got := (cursorPlan{started: started}).watermark().Format(time.RFC3339); got != want {
			t.Errorf("watermark(%s) = %s, want %s", started, got, want)
		}
	}
}

func TestStoredCursorSurvivesRoundTripThroughJSON(t *testing.T) {
	t.Parallel()

	first := runCursor(t, "basic", baseTime(), nil, nil, nil)
	raw, err := json.Marshal(hostCursor(t, first.update))
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	state, found, _, reason := scopecursor.ExtractFromConfig(map[string]any{scopecursor.HostConfigKey: decoded})
	if !found || reason != "" || state.WatermarkAt == nil || state.CursorValue != first.update.CursorValue {
		t.Fatalf("state=%+v found=%v reason=%q, want the emitted cursor read back whole", state, found, reason)
	}
}
