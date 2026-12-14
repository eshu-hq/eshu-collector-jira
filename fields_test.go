// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
)

func TestSearchAndRecordEmitAllRicherJiraFields(t *testing.T) {
	t.Parallel()

	searchBody := `{
		"isLast": true,
		"issues": [
			{
				"id": "20001",
				"key": "OPS-123",
				"self": "https://example.atlassian.net/rest/api/3/issue/20001?token=secret#frag",
				"fields": {
					"summary": "Rotate payments ingress certificate",
					"created": "2026-09-01T10:00:00.000+0000",
					"updated": "2026-09-30T11:30:00.000+0000",
					"resolutiondate": "2026-09-30T12:00:00.000+0000",
					"issuetype": {"id": "10002", "name": "Task"},
					"status": {"id": "10001", "name": "Done"},
					"project": {"id": "10000", "key": "OPS", "name": "Operations"},
					"priority": {"id": "2", "name": "High"},
					"resolution": {"id": "10000", "name": "Done"},
					"labels": ["payments", " tls ", ""],
					"components": [{"id": "1", "name": "ingress"}, {"id": "2", "name": " "}, {"id": "3", "name": "edge"}],
					"fixVersions": [{"id": "10", "name": "2026.12"}],
					"parent": {"id": "19999", "key": "OPS-90", "fields": {"summary": "TLS Automation", "issuetype": {"id": "10000", "name": "Epic", "hierarchyLevel": 1}}},
					"subtasks": [{"id": "20002", "key": "OPS-124"}, {"id": "20003", "key": "OPS-125"}],
					"issuelinks": [
						{"id": "1", "type": {"name": "Blocks", "outward": "blocks", "inward": "is blocked by"}, "outwardIssue": {"key": "OPS-130", "fields": {"summary": "Deploy new ingress controller"}}},
						{"id": "2", "type": {"name": "Relates"}, "inwardIssue": {"key": "OPS-110", "fields": {"summary": "Audit cert expiry"}}}
					],
					"customfield_10020": [
						{"id": 41, "name": "Ops Sprint 41", "state": "closed"},
						{"id": 42, "name": "Ops Sprint 42", "state": "ACTIVE"}
					]
				}
			},
			{
				"id": "20002",
				"key": "OPS-124",
				"fields": {
					"summary": "Subtask child",
					"parent": {"id": "20001", "key": "OPS-123", "fields": {"issuetype": {"id": "10002", "name": "Task", "hierarchyLevel": 0}}},
					"customfield_10014": "OPS-90",
					"customfield_10020": [
						"com.atlassian.greenhopper.service.sprint.Sprint@123[id=40,rapidViewId=1,state=CLOSED,name=Legacy Sprint 40,startDate=2026-08-01]",
						"com.atlassian.greenhopper.service.sprint.Sprint@456[id=43,rapidViewId=1,state=FUTURE,name=Legacy Sprint 43,startDate=2026-10-01]"
					]
				}
			}
		]
	}`
	stub := newJiraStub(t, func(w http.ResponseWriter, _ stubRequest) {
		writeJSON(w, 200, searchBody)
	})
	client := newTestClient(t, stub.URL, "")
	var stats CollectionStats
	issues, truncated, err := client.searchIssues(t.Context(), TargetConfig{JQL: "project = OPS", IssueLimit: 50}, testWindow(), &stats)
	if err != nil || truncated || len(issues) != 2 {
		t.Fatalf("searchIssues() issues=%d truncated=%v err=%v", len(issues), truncated, err)
	}

	fact, err := buildRecordFact(testFactContext(), issues[0])
	if err != nil {
		t.Fatalf("buildRecordFact() error = %v", err)
	}
	decoded, err := factschema.DecodeWorkItemRecord(factschema.Envelope{
		FactKind: fact.Kind, SchemaVersion: fact.SchemaVersion, Payload: fact.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeWorkItemRecord() error = %v", err)
	}
	if *decoded.Summary != "Rotate payments ingress certificate" || *decoded.ProjectName != "Operations" {
		t.Fatalf("summary/project = %q/%q", *decoded.Summary, *decoded.ProjectName)
	}
	if *decoded.Priority != "High" || *decoded.Resolution != "Done" {
		t.Fatalf("priority/resolution = %v/%v", decoded.Priority, decoded.Resolution)
	}
	if !reflect.DeepEqual(decoded.Labels, []string{"payments", "tls"}) ||
		!reflect.DeepEqual(decoded.Components, []string{"ingress", "edge"}) ||
		!reflect.DeepEqual(decoded.FixVersions, []string{"2026.12"}) ||
		!reflect.DeepEqual(decoded.SubtaskKeys, []string{"OPS-124", "OPS-125"}) {
		t.Fatalf("slices = labels:%v components:%v fix:%v subtasks:%v", decoded.Labels, decoded.Components, decoded.FixVersions, decoded.SubtaskKeys)
	}
	if *decoded.ParentKey != "OPS-90" || *decoded.EpicKey != "OPS-90" {
		t.Fatalf("parent/epic = %v/%v, want OPS-90/OPS-90", decoded.ParentKey, decoded.EpicKey)
	}
	if *decoded.SprintName != "Ops Sprint 42" || *decoded.SprintState != "active" {
		t.Fatalf("sprint = %v/%v, want Ops Sprint 42/active", decoded.SprintName, decoded.SprintState)
	}
	if len(decoded.IssueLinks) != 2 ||
		*decoded.IssueLinks[0].LinkType != "Blocks" || *decoded.IssueLinks[0].Direction != "outward" ||
		*decoded.IssueLinks[0].TargetWorkItemKey != "OPS-130" || *decoded.IssueLinks[0].TargetSummary != "Deploy new ingress controller" ||
		*decoded.IssueLinks[1].LinkType != "Relates" || *decoded.IssueLinks[1].Direction != "inward" ||
		*decoded.IssueLinks[1].TargetWorkItemKey != "OPS-110" {
		t.Fatalf("issue_links = %+v", decoded.IssueLinks)
	}

	// Second issue: non-epic parent + classic epic link + legacy GreenHopper sprint string (future preferred over closed).
	if issues[1].ParentKey != "OPS-123" || issues[1].EpicKey != "OPS-90" {
		t.Fatalf("child parent/epic = %q/%q, want OPS-123/OPS-90", issues[1].ParentKey, issues[1].EpicKey)
	}
	if issues[1].SprintName != "Legacy Sprint 43" || issues[1].SprintState != "future" {
		t.Fatalf("legacy sprint = %q/%q, want Legacy Sprint 43/future", issues[1].SprintName, issues[1].SprintState)
	}
}

func TestBoundedJQLNeverEmitsTimezoneOffset(t *testing.T) {
	t.Parallel()

	offsetPattern := regexp.MustCompile(`([+-]\d{2}:?\d{2}|\d{2}:\d{2}Z)`)
	edt := time.FixedZone("EDT", -4*3600)
	ist := time.FixedZone("IST", 5*3600+30*60)
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("LoadLocation(America/New_York) error = %v", err)
	}
	tokyo, err := time.LoadLocation("Asia/Tokyo")
	if err != nil {
		t.Fatalf("LoadLocation(Asia/Tokyo) error = %v", err)
	}
	window := CollectionWindow{
		Since: time.Date(2026, 9, 29, 8, 5, 0, 0, edt),   // 12:05 UTC
		Until: time.Date(2026, 10, 1, 17, 30, 0, 0, ist), // 12:00 UTC
	}

	cases := []struct {
		name string
		loc  *time.Location
		want string
	}{
		{"utc default", nil, `(project = OPS) AND updated >= "2026-09-29 12:05" AND updated <= "2026-10-01 12:00" ORDER BY updated ASC`},
		{"new york", ny, `(project = OPS) AND updated >= "2026-09-29 08:05" AND updated <= "2026-10-01 08:00" ORDER BY updated ASC`},
		{"tokyo", tokyo, `(project = OPS) AND updated >= "2026-09-29 21:05" AND updated <= "2026-10-01 21:00" ORDER BY updated ASC`},
	}
	for _, tc := range cases {
		got := boundedJQLInLocation("project = OPS", window, tc.loc)
		if offsetPattern.MatchString(got) {
			t.Fatalf("%s: JQL must never contain a timezone offset (+0000/-0700/Z), got %q", tc.name, got)
		}
		if got != tc.want {
			t.Fatalf("%s: boundedJQLInLocation() = %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := boundedJQL("project = OPS", window); offsetPattern.MatchString(got) || got != cases[0].want {
		t.Fatalf("boundedJQL() = %q, want %q without timezone offset", got, cases[0].want)
	}
}

func TestMyselfTimezoneFormatsJQLAndFallsBackWithClientFilter(t *testing.T) {
	t.Parallel()

	window := CollectionWindow{
		Since: time.Date(2026, 9, 30, 10, 0, 0, 0, time.UTC),
		Until: time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC),
	}

	t.Run("myself timezone formats JQL in user location", func(t *testing.T) {
		t.Parallel()
		var gotJQL string
		stub := newJiraStub(t, func(w http.ResponseWriter, r stubRequest) {
			switch r.Path {
			case jiraMyselfEndpoint:
				writeJSON(w, 200, `{"timeZone":"America/New_York"}`)
			case jiraSearchEndpoint:
				var req searchRequest
				_ = json.Unmarshal([]byte(r.Body), &req)
				gotJQL = req.JQL
				writeJSON(w, 200, `{"isLast":true,"issues":[]}`)
			default:
				writeJSON(w, 200, `{"values":[],"isLast":true}`)
			}
		})
		client := newTestClient(t, stub.URL, "")
		if _, err := client.CollectWorkItemEvidence(t.Context(), TargetConfig{JQL: "project = OPS"}, window); err != nil {
			t.Fatalf("CollectWorkItemEvidence() error = %v", err)
		}
		// 10:00 UTC and 12:00 UTC on 2026-09-30 are 06:00 and 08:00 EDT (America/New_York).
		wantClause := `updated >= "2026-09-30 06:00" AND updated <= "2026-09-30 08:00"`
		if !strings.Contains(gotJQL, wantClause) {
			t.Fatalf("JQL = %q, want clause %q", gotJQL, wantClause)
		}
	})

	t.Run("myself unavailable buffers UTC JQL and filters client-side", func(t *testing.T) {
		t.Parallel()
		var gotJQL string
		stub := newJiraStub(t, func(w http.ResponseWriter, r stubRequest) {
			switch {
			case r.Path == jiraMyselfEndpoint:
				writeJSON(w, 403, `{"errorMessages":["forbidden"]}`)
			case r.Path == jiraSearchEndpoint:
				var req searchRequest
				_ = json.Unmarshal([]byte(r.Body), &req)
				gotJQL = req.JQL
				writeJSON(w, 200, `{"isLast":true,"issues":[
					{"id":"1","key":"OPS-1","fields":{"updated":"2026-09-30T09:59:59.000+0000"}},
					{"id":"2","key":"OPS-2","fields":{"updated":"2026-09-30T10:00:00.000+0000"}},
					{"id":"3","key":"OPS-3","fields":{"updated":"2026-09-30T11:30:00.000+0000"}},
					{"id":"4","key":"OPS-4","fields":{"updated":"2026-09-30T12:00:00.000+0000"}},
					{"id":"5","key":"OPS-5","fields":{"updated":"2026-09-30T13:00:00.000+0000"}}
				]}`)
			case strings.HasSuffix(r.Path, "/changelog"):
				writeJSON(w, 200, `{"values":[]}`)
			case strings.HasSuffix(r.Path, "/remotelink"):
				writeJSON(w, 200, `[]`)
			case r.Path == jiraDevStatusSummaryEndpoint:
				writeJSON(w, 200, `{"summary":{}}`)
			default:
				writeJSON(w, 200, `{"values":[],"isLast":true}`)
			}
		})
		client := newTestClient(t, stub.URL, "")
		res, err := client.CollectWorkItemEvidence(t.Context(), TargetConfig{JQL: "project = OPS"}, window)
		if err != nil {
			t.Fatalf("CollectWorkItemEvidence() error = %v", err)
		}
		// Buffered by +/-15h around [10:00, 12:00] UTC => [2026-09-29 19:00, 2026-10-01 03:00].
		wantClause := `updated >= "2026-09-29 19:00" AND updated <= "2026-10-01 03:00"`
		if !strings.Contains(gotJQL, wantClause) {
			t.Fatalf("buffered JQL = %q, want %q", gotJQL, wantClause)
		}
		// Client-side [Since, Until] matches JQL inclusive <=: keeps OPS-2 (==Since), OPS-3, OPS-4 (==Until); drops OPS-1 (<Since), OPS-5 (>Until).
		var gotKeys []string
		for _, issue := range res.Issues {
			gotKeys = append(gotKeys, issue.Key)
		}
		if !reflect.DeepEqual(gotKeys, []string{"OPS-2", "OPS-3", "OPS-4"}) {
			t.Fatalf("filtered issue keys = %v, want [OPS-2 OPS-3 OPS-4]", gotKeys)
		}
	})
}

func TestDynamicSprintAndEpicLinkFieldDiscovery(t *testing.T) {
	t.Parallel()

	var order []string
	var requestedFields []string
	stub := newJiraStub(t, func(w http.ResponseWriter, r stubRequest) {
		switch {
		case r.Path == jiraFieldsEndpoint:
			order = append(order, "fields")
			writeJSON(w, 200, `{"isLast":true,"startAt":0,"maxResults":100,"total":2,"values":[
				{"id":"customfield_10500","name":"Sprint","schema":{"type":"array","custom":"com.pyxis.greenhopper.jira:gh-sprint","customId":10500}},
				{"id":"customfield_10501","name":"Epic Link","schema":{"type":"any","custom":"com.pyxis.greenhopper.jira:gh-epic-link","customId":10501}}
			]}`)
		case r.Path == jiraMyselfEndpoint:
			writeJSON(w, 200, `{"timeZone":"UTC"}`)
		case r.Path == jiraSearchEndpoint:
			order = append(order, "search")
			var req searchRequest
			_ = json.Unmarshal([]byte(r.Body), &req)
			requestedFields = req.Fields
			writeJSON(w, 200, `{"isLast":true,"issues":[{
				"id":"30001","key":"DYN-1",
				"fields":{
					"summary":"Dynamic custom fields",
					"customfield_10501":"DYN-EPIC-9",
					"customfield_10500":[{"id":99,"name":"Dynamic Sprint 99","state":"ACTIVE"}]
				}
			}]}`)
		case strings.HasSuffix(r.Path, "/changelog"):
			writeJSON(w, 200, `{"values":[]}`)
		case strings.HasSuffix(r.Path, "/remotelink"):
			writeJSON(w, 200, `[]`)
		case r.Path == jiraDevStatusSummaryEndpoint:
			writeJSON(w, 200, `{"summary":{}}`)
		default:
			writeJSON(w, 200, `{"values":[],"isLast":true}`)
		}
	})

	client := newTestClient(t, stub.URL, "")
	res, err := client.CollectWorkItemEvidence(t.Context(), TargetConfig{JQL: "project = DYN"}, testWindow())
	if err != nil {
		t.Fatalf("CollectWorkItemEvidence() error = %v", err)
	}
	if !reflect.DeepEqual(order, []string{"fields", "search"}) {
		t.Fatalf("endpoint order = %v, want [fields search]", order)
	}
	joined := strings.Join(requestedFields, ",")
	for _, wantID := range []string{"customfield_10500", "customfield_10501", "customfield_10014", "customfield_10020"} {
		if !strings.Contains(joined, wantID) {
			t.Fatalf("searchRequest.Fields = %v, missing %s", requestedFields, wantID)
		}
	}
	if len(res.Issues) != 1 || res.Issues[0].EpicKey != "DYN-EPIC-9" ||
		res.Issues[0].SprintName != "Dynamic Sprint 99" || res.Issues[0].SprintState != "active" {
		t.Fatalf("decoded dynamic issue = %+v", res.Issues)
	}
}

func TestMultiItemChangelogTransitionsNeverCollide(t *testing.T) {
	t.Parallel()

	ctx := testFactContext()
	result := CollectionResult{
		Issues: []Issue{{ID: "100", Key: "OPS-1"}},
		Transitions: map[string][]Transition{
			"100": {
				{ID: "900", IssueID: "100", IssueKey: "OPS-1", Field: "labels", From: "a", To: "b"},
				{ID: "900", IssueID: "100", IssueKey: "OPS-1", Field: "labels", From: "b", To: "c"},
				{ID: "900", IssueID: "100", IssueKey: "OPS-1", Field: "customfield_10010", ValueRedacted: true},
				{ID: "900", IssueID: "100", IssueKey: "OPS-1", Field: "customfield_10010", ValueRedacted: true},
			},
		},
	}
	built, err := buildFacts(ctx, result)
	if err != nil {
		t.Fatalf("buildFacts() error = %v", err)
	}
	deduped := dedupeFacts(built)
	if len(deduped) != 5 {
		t.Fatalf("deduped facts = %d, want 5 (1 record + 4 distinct transitions)", len(deduped))
	}
	keys := make(map[string]struct{}, len(deduped))
	for _, fact := range deduped {
		if _, dup := keys[fact.StableKey]; dup {
			t.Fatalf("duplicate stable key %s across distinct transitions", fact.StableKey)
		}
		keys[fact.StableKey] = struct{}{}
	}
}

func TestRaisedPaginationLimitsAndConfigValidation(t *testing.T) {
	t.Parallel()

	cfg := validConfig()
	cfg["issue_limit"] = 5000
	cfg["changelog_limit"] = 1000
	cfg["remote_link_limit"] = 1000
	cfg["metadata_limit"] = 2000
	settings, err := ParseSettings(cfg, "scope", testEnv())
	if err != nil {
		t.Fatalf("ParseSettings() rejected raised limits: %v", err)
	}
	if settings.Target.IssueLimit != 5000 || settings.Target.ChangelogLimit != 1000 ||
		settings.Target.RemoteLinkLimit != 1000 || settings.Target.MetadataLimit != 2000 {
		t.Fatalf("raised limits = %+v", settings.Target)
	}

	for key, bad := range map[string]int{
		"issue_limit":       5001,
		"changelog_limit":   1001,
		"remote_link_limit": 1001,
		"metadata_limit":    2001,
	} {
		over := validConfig()
		over[key] = bad
		if _, err := ParseSettings(over, "scope", testEnv()); err == nil {
			t.Errorf("%s=%d: expected ConfigError above ceiling", key, bad)
		}
		neg := validConfig()
		neg[key] = -1
		if _, err := ParseSettings(neg, "scope", testEnv()); err == nil {
			t.Errorf("%s=-1: expected ConfigError for negative limit", key)
		}
	}

	// Prove issue_limit > 100 paginates across multiple 100-item pages instead of clamping at 100.
	stub := newJiraStub(t, func(w http.ResponseWriter, r stubRequest) {
		var body searchRequest
		_ = json.Unmarshal([]byte(r.Body), &body)
		if body.NextPageToken == "" {
			if body.MaxResults != 100 {
				writeJSON(w, 400, fmt.Sprintf(`{"errorMessages":["expected page size 100, got %d"]}`, body.MaxResults))
				return
			}
			issues := make([]string, 0, 100)
			for i := 1; i <= 100; i++ {
				issues = append(issues, fmt.Sprintf(`{"id":"%d","key":"OPS-%d","fields":{}}`, i, i))
			}
			writeJSON(w, 200, `{"issues":[`+strings.Join(issues, ",")+`],"nextPageToken":"p2","isLast":false}`)
			return
		}
		if body.MaxResults != 50 {
			writeJSON(w, 400, fmt.Sprintf(`{"errorMessages":["expected remaining 50, got %d"]}`, body.MaxResults))
			return
		}
		issues := make([]string, 0, 50)
		for i := 101; i <= 150; i++ {
			issues = append(issues, fmt.Sprintf(`{"id":"%d","key":"OPS-%d","fields":{}}`, i, i))
		}
		writeJSON(w, 200, `{"issues":[`+strings.Join(issues, ",")+`],"isLast":true}`)
	})
	client := newTestClient(t, stub.URL, "")
	var stats CollectionStats
	issues, truncated, err := client.searchIssues(t.Context(), TargetConfig{JQL: "project = OPS", IssueLimit: 150}, testWindow(), &stats)
	if err != nil || truncated || len(issues) != 150 || stats.SearchPages != 2 {
		t.Fatalf("searchIssues(150) len=%d truncated=%v pages=%d err=%v", len(issues), truncated, stats.SearchPages, err)
	}
}

func TestPagedScenarioEmitsExplicitTruncationWarnings(t *testing.T) {
	t.Parallel()

	result, transport, _ := runScenario(t, "paged", nil)
	mustNotMiss(t, transport)
	if result.State != sdk.ResultPartial {
		t.Fatalf("State = %q, want partial when endpoints are truncated", result.State)
	}
	mustValidate(t, result)
	mustConform(t, result)

	gotTypes := map[string]bool{}
	for _, fact := range result.Facts {
		if fact.Kind != FactKindMetadataWarning {
			continue
		}
		if fact.Payload["reason"] != "truncated" || fact.Payload["truncated"] != true {
			t.Fatalf("unexpected non-truncation warning in paged scenario: %+v", fact.Payload)
		}
		if limit, ok := fact.Payload["limit"].(int); !ok || limit <= 0 {
			t.Fatalf("truncation warning missing positive limit: %+v", fact.Payload)
		}
		mt, _ := fact.Payload["metadata_type"].(string)
		gotTypes[mt] = true
	}
	for _, want := range []string{"issue", "changelog", "remote_link", "project", "issue_type", "status", "field", "workflow"} {
		if !gotTypes[want] {
			t.Errorf("missing truncation warning for %q (got: %v)", want, gotTypes)
		}
	}
}

func TestFreshnessHintTracksContentAndIgnoresWallClockWindow(t *testing.T) {
	t.Parallel()

	base, _, _ := runScenario(t, "basic", nil)
	again, _, _ := runScenario(t, "basic", nil)
	if base.Generation.FreshnessHint == "" || base.Generation.FreshnessHint != again.Generation.FreshnessHint {
		t.Fatalf("identical retries must share non-empty freshness hint: %q vs %q", base.Generation.FreshnessHint, again.Generation.FreshnessHint)
	}
	retried, _, _ := runScenario(t, "basic", func(_ *replayScenario, r *Request) {
		r.Claim.Attempt = 2
		r.Claim.FencingToken = "8"
		r.Claim.GenerationID = "generation-2"
	})
	if retried.Generation.FreshnessHint != base.Generation.FreshnessHint {
		t.Fatal("claim attempt, fencing token, and generation id must stay out of the freshness hint")
	}

	flipped, _, _ := runScenario(t, "basic", func(s *replayScenario, _ *Request) {
		entry := s.Responses["POST /rest/api/3/search/jql#tok2"]
		entry.Body = json.RawMessage(strings.Replace(string(entry.Body), `"To Do"`, `"Done"`, 1))
		s.Responses["POST /rest/api/3/search/jql#tok2"] = entry
	})
	if flipped.Generation.FreshnessHint == base.Generation.FreshnessHint {
		t.Fatal("a status flip on an existing issue must change the freshness hint")
	}

	for _, shift := range []time.Duration{5 * time.Minute, time.Hour, 24 * time.Hour} {
		shifted, _, _ := runScenario(t, "basic", func(s *replayScenario, r *Request) {
			s.Now = s.Now.Add(shift)
			r.Claim.Deadline = s.Now.Add(time.Hour)
		})
		if shifted.State != sdk.ResultComplete {
			t.Fatalf("shifted +%s poll State = %q, want complete", shift, shifted.State)
		}
		if shifted.Generation.FreshnessHint != base.Generation.FreshnessHint {
			t.Fatalf("shifted +%s poll FreshnessHint = %q, want identical %q", shift, shifted.Generation.FreshnessHint, base.Generation.FreshnessHint)
		}
	}

	truncated, _, _ := runScenario(t, "basic", func(_ *replayScenario, r *Request) { r.Config["issue_limit"] = 2 })
	if truncated.Generation.FreshnessHint == base.Generation.FreshnessHint {
		t.Fatal("a capped issue set must not share a hint with a complete one")
	}
}
