// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
)

func TestDevStatusEmitsPRBranchAndCommitExternalLinks(t *testing.T) {
	t.Parallel()

	stub := newJiraStub(t, func(w http.ResponseWriter, r stubRequest) {
		switch {
		case r.Path == jiraDevStatusEndpoint && strings.Contains(r.Query, "dataType=pullrequest"):
			writeJSON(w, 200, `{"detail":[{
				"_instance":{"name":"GitHub","type":"GitHub"},
				"pullRequests":[{
					"id":"#12",
					"name":"Fix ingress certificate rotation",
					"url":"https://user:pass@github.com/eshu-hq/eshu/pull/12?token=secret#files",
					"status":"MERGED",
					"repositoryUrl":"https://user:pass@github.com/eshu-hq/eshu?api_key=xyz",
					"source":{"branch":"fix/ingress-cert"}
				}],
				"branches":[{
					"name":"fix/ingress-cert",
					"url":"https://github.com/eshu-hq/eshu/tree/fix/ingress-cert?token=abc",
					"repository":{"name":"eshu","url":"https://github.com/eshu-hq/eshu"}
				}]
			}]}`)
		case r.Path == jiraDevStatusEndpoint && strings.Contains(r.Query, "dataType=repository"):
			writeJSON(w, 200, `{"detail":[{
				"_instance":{"name":"GitHub","type":"GitHub"},
				"repositories":[
					{
						"name":"eshu",
						"url":"https://github.com/eshu-hq/eshu",
						"commits":[{
							"id":"0123456789abcdef0123456789abcdef01234567",
							"displayId":"0123456",
							"url":"https://github.com/eshu-hq/eshu/commit/0123456789abcdef0123456789abcdef01234567?sig=bad"
						}]
					},
					{
						"name":"docs",
						"url":"https://github.com/eshu-hq/docs",
						"commits":[]
					}
				]
			}]}`)
		default:
			writeJSON(w, 404, `{}`)
		}
	})

	client := newTestClient(t, stub.URL, "")
	result := CollectionResult{}
	links, disabled, err := client.issueDevStatus(t.Context(), Issue{ID: "10001", Key: "OPS-123"}, "GitHub", 50, &result)
	if err != nil || disabled || len(links) != 4 {
		t.Fatalf("issueDevStatus() len=%d disabled=%v err=%v", len(links), disabled, err)
	}
	if !strings.Contains(stub.recorded()[0].Query, "applicationType=GitHub") {
		t.Fatalf("query = %q, want applicationType=GitHub", stub.recorded()[0].Query)
	}

	ctx := testFactContext()
	byRel := map[string]sdk.Fact{}
	for _, link := range links {
		fact, err := buildExternalLinkFact(ctx, link)
		if err != nil {
			t.Fatalf("buildExternalLinkFact(%s) error = %v", link.Relationship, err)
		}
		decoded, err := factschema.DecodeWorkItemExternalLink(factschema.Envelope{
			FactKind: fact.Kind, SchemaVersion: fact.SchemaVersion, Payload: fact.Payload,
		})
		if err != nil {
			t.Fatalf("DecodeWorkItemExternalLink(%s) error = %v", link.Relationship, err)
		}
		if *decoded.LinkSource != "dev_status" {
			t.Fatalf("link_source = %q, want dev_status", *decoded.LinkSource)
		}
		byRel[link.Relationship] = fact
	}

	pr := byRel["pull_request"].Payload
	if pr["pull_request_url"] != "https://github.com/eshu-hq/eshu/pull/12" ||
		pr["sanitized_url"] != "https://github.com/eshu-hq/eshu/pull/12" ||
		pr["repository_url"] != "https://github.com/eshu-hq/eshu" ||
		pr["branch_name"] != "fix/ingress-cert" ||
		pr["title"] != "Fix ingress certificate rotation" ||
		pr["linked_repository_id"] == "" {
		t.Fatalf("pr payload = %+v", pr)
	}
	commit := byRel["commit"].Payload
	if commit["commit_sha"] != "0123456789abcdef0123456789abcdef01234567" ||
		commit["sanitized_url"] != "https://github.com/eshu-hq/eshu/commit/0123456789abcdef0123456789abcdef01234567" ||
		commit["repository_url"] != "https://github.com/eshu-hq/eshu" ||
		commit["linked_repository_id"] == "" {
		t.Fatalf("commit payload = %+v", commit)
	}
	branch := byRel["branch"].Payload
	if branch["branch_name"] != "fix/ingress-cert" || branch["repository_url"] != "https://github.com/eshu-hq/eshu" {
		t.Fatalf("branch payload = %+v", branch)
	}
	repo := byRel["repository"].Payload
	if repo["repository_url"] != "https://github.com/eshu-hq/docs" || repo["linked_repository_id"] == "" {
		t.Fatalf("repo payload = %+v", repo)
	}
}

func TestDevStatusDiscoversAppTypesFromSummaryAndNeverSendsEmpty(t *testing.T) {
	t.Parallel()

	const ghOAuth = "oAuth-com.github.integration.production"
	var detailCalls atomic.Int64
	stub := newJiraStub(t, func(w http.ResponseWriter, r stubRequest) {
		if strings.Contains(r.Query, "applicationType=&") || strings.HasSuffix(r.Query, "applicationType=") {
			writeJSON(w, 400, `{"errorMessages":["empty applicationType is invalid"]}`)
			return
		}
		switch {
		case r.Path == jiraDevStatusSummaryEndpoint && strings.Contains(r.Query, "issueId=10001"):
			writeJSON(w, 200, `{"summary":{
				"pullrequest":{"byInstanceType":{"`+ghOAuth+`":{"count":1},"GitLab":{"count":0}}},
				"repository":{"byInstanceType":{"stash":{"count":1},"GitHub":{"count":0}}}
			}}`)
		case r.Path == jiraDevStatusSummaryEndpoint && strings.Contains(r.Query, "issueId=10002"):
			writeJSON(w, 200, `{"summary":{
				"pullrequest":{"byInstanceType":{"GitHub":{"count":0}}},
				"repository":{"byInstanceType":{}}
			}}`)
		case r.Path == jiraDevStatusEndpoint && strings.Contains(r.Query, "applicationType="+ghOAuth) && strings.Contains(r.Query, "dataType=pullrequest"):
			detailCalls.Add(1)
			writeJSON(w, 200, `{"detail":[{"_instance":{"name":"GitHub","type":"GitHub"},"pullRequests":[
				{"id":"#5","name":"OAuth PR","url":"https://github.com/eshu-hq/eshu/pull/5"}
			]}]}`)
		case r.Path == jiraDevStatusEndpoint && strings.Contains(r.Query, "applicationType=stash") && strings.Contains(r.Query, "dataType=repository"):
			detailCalls.Add(1)
			writeJSON(w, 200, `{"detail":[{"_instance":{"name":"Bitbucket","type":"stash"},"repositories":[
				{"name":"core","url":"https://bitbucket.example.invalid/projects/OPS/repos/core","commits":[]}
			]}]}`)
		default:
			writeJSON(w, 404, `{"errorMessages":["unexpected dev-status request"]}`)
		}
	})

	client := newTestClient(t, stub.URL, "")
	var result CollectionResult
	links, disabled, err := client.issueDevStatus(t.Context(), Issue{ID: "10001", Key: "OPS-1"}, "", 50, &result)
	if err != nil || disabled || len(links) != 2 {
		t.Fatalf("issue 10001: len=%d disabled=%v err=%v", len(links), disabled, err)
	}
	if detailCalls.Load() != 2 {
		t.Fatalf("detailCalls = %d, want 2 (zero-count types must be skipped)", detailCalls.Load())
	}

	// Issue with zero counts in summary makes zero detail calls.
	detailCalls.Store(0)
	emptyLinks, disabled, err := client.issueDevStatus(t.Context(), Issue{ID: "10002", Key: "OPS-2"}, "", 50, &result)
	if err != nil || disabled || len(emptyLinks) != 0 || detailCalls.Load() != 0 {
		t.Fatalf("issue 10002: len=%d disabled=%v detailCalls=%d err=%v", len(emptyLinks), disabled, detailCalls.Load(), err)
	}

	for _, req := range stub.recorded() {
		if strings.Contains(req.Query, "applicationType=&") || strings.HasSuffix(req.Query, "applicationType=") {
			t.Fatalf("sent empty applicationType in request %s?%s", req.Path, req.Query)
		}
	}
}

func TestDevStatusDegradesGracefullyOnForbiddenNotFoundOrUnsupported(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		status       int
		reason       string
		class        string
		wantWarnings int
		perIssue     bool
	}{
		{http.StatusForbidden, "permission_hidden", FailurePermissionHidden, 3, true},
		{http.StatusNotFound, "unsupported", FailureDeleted, 3, true},
		{http.StatusGone, "archived", FailureArchived, 3, true},
		{http.StatusBadRequest, "unsupported", FailureTerminal, 1, false},
		{http.StatusUnauthorized, "permission_hidden", FailurePermissionHidden, 1, false},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			t.Parallel()
			result, _, _ := runScenario(t, "basic", func(s *replayScenario, _ *Request) {
				for key := range s.Responses {
					if strings.Contains(key, jiraDevStatusSummaryEndpoint) || strings.Contains(key, jiraDevStatusEndpoint) {
						s.Responses[key] = replayResult{Status: tc.status, Body: json.RawMessage(`{"errorMessages":["not enabled"]}`)}
					}
				}
			})
			if result.State != sdk.ResultPartial {
				t.Fatalf("status %d: State = %q, want partial (never fail claim on unavailable dev-status)", tc.status, result.State)
			}
			mustValidate(t, result)
			mustConform(t, result)

			var devWarnings []sdk.Fact
			for _, fact := range result.Facts {
				if fact.Kind == FactKindMetadataWarning && fact.Payload["metadata_type"] == "dev_status" {
					devWarnings = append(devWarnings, fact)
				}
			}
			if len(devWarnings) != tc.wantWarnings {
				t.Fatalf("dev_status warnings = %d, want %d", len(devWarnings), tc.wantWarnings)
			}
			for _, warn := range devWarnings {
				if warn.Payload["reason"] != tc.reason || warn.Payload["failure_class"] != tc.class {
					t.Fatalf("warning payload = %+v, want reason=%q class=%q", warn.Payload, tc.reason, tc.class)
				}
				if warn.Payload["provider_id_present"] != tc.perIssue {
					t.Fatalf("warning provider_id_present = %v, want %v", warn.Payload["provider_id_present"], tc.perIssue)
				}
			}
			// All issues and remote links are still emitted!
			if factCounts(result)[FactKindRecord] != 3 || factCounts(result)[FactKindExternalLink] != 4 {
				t.Fatalf("fact counts = %v, want 3 records and 4 remote links preserved", factCounts(result))
			}
		})
	}
}

func TestDevStatusPerIssue403And404DoNotDisableSubsequentIssues(t *testing.T) {
	t.Parallel()

	for _, status := range []int{http.StatusForbidden, http.StatusNotFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()
			stub := newJiraStub(t, func(w http.ResponseWriter, r stubRequest) {
				switch {
				case r.Path == jiraMyselfEndpoint:
					writeJSON(w, 200, `{"timeZone":"UTC"}`)
				case r.Path == jiraSearchEndpoint:
					writeJSON(w, 200, `{"isLast":true,"issues":[{"id":"1","key":"K-1","fields":{}},{"id":"2","key":"K-2","fields":{}}]}`)
				case r.Path == jiraDevStatusSummaryEndpoint && strings.Contains(r.Query, "issueId=1"):
					writeJSON(w, status, `{"errorMessages":["restricted issue"]}`)
				case r.Path == jiraDevStatusSummaryEndpoint && strings.Contains(r.Query, "issueId=2"):
					writeJSON(w, 200, `{"summary":{"pullrequest":{"byInstanceType":{"GitHub":{"count":1}}}}}`)
				case r.Path == jiraDevStatusEndpoint && strings.Contains(r.Query, "issueId=2"):
					writeJSON(w, 200, `{"detail":[{"_instance":{"name":"GitHub","type":"GitHub"},"pullRequests":[{"id":"#2","name":"PR 2","url":"https://github.com/o/r/pull/2"}]}]}`)
				case strings.HasSuffix(r.Path, "/changelog"):
					writeJSON(w, 200, `{"values":[]}`)
				case strings.HasSuffix(r.Path, "/remotelink"):
					writeJSON(w, 200, `[]`)
				case r.Path == jiraIssueTypesEndpoint:
					writeJSON(w, 200, `[]`)
				default:
					writeJSON(w, 200, `{"values":[],"isLast":true}`)
				}
			})
			client := newTestClient(t, stub.URL, "")
			res, err := client.CollectWorkItemEvidence(t.Context(), TargetConfig{JQL: "project = K"}, testWindow())
			if err != nil {
				t.Fatalf("CollectWorkItemEvidence() error = %v", err)
			}
			if len(res.MetadataWarnings) != 1 || res.MetadataWarnings[0].ProviderID != "1" {
				t.Fatalf("warnings = %+v, want 1 per-issue warning for issue 1", res.MetadataWarnings)
			}
			if len(res.ExternalLinks["2"]) != 1 || res.ExternalLinks["2"][0].PullRequestURL != "https://github.com/o/r/pull/2" {
				t.Fatalf("issue 2 dev-status links = %+v, want PR #2 preserved after issue 1 %d", res.ExternalLinks["2"], status)
			}
		})
	}
}

func TestDevStatusDisablesClaimWideOn400Or401AndHonorsOptOut(t *testing.T) {
	t.Parallel()

	for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()
			var devCalls atomic.Int64
			stub := newJiraStub(t, func(w http.ResponseWriter, r stubRequest) {
				switch {
				case r.Path == jiraMyselfEndpoint:
					writeJSON(w, 200, `{"timeZone":"UTC"}`)
				case r.Path == jiraSearchEndpoint:
					writeJSON(w, 200, `{"isLast":true,"issues":[{"id":"1","key":"K-1","fields":{}},{"id":"2","key":"K-2","fields":{}}]}`)
				case r.Path == jiraDevStatusSummaryEndpoint || r.Path == jiraDevStatusEndpoint:
					devCalls.Add(1)
					writeJSON(w, status, `{"errorMessages":["unsupported"]}`)
				case strings.HasSuffix(r.Path, "/changelog"):
					writeJSON(w, 200, `{"values":[]}`)
				case strings.HasSuffix(r.Path, "/remotelink"):
					writeJSON(w, 200, `[]`)
				case r.Path == jiraIssueTypesEndpoint:
					writeJSON(w, 200, `[]`)
				default:
					writeJSON(w, 200, `{"values":[],"isLast":true}`)
				}
			})
			client := newTestClient(t, stub.URL, "")
			res, err := client.CollectWorkItemEvidence(t.Context(), TargetConfig{JQL: "project = K"}, testWindow())
			if err != nil {
				t.Fatalf("CollectWorkItemEvidence() error = %v", err)
			}
			if devCalls.Load() != 1 || len(res.MetadataWarnings) != 1 || res.MetadataWarnings[0].ProviderID != "" {
				t.Fatalf("devCalls=%d warnings=%+v, want 1 call and 1 site-wide warning", devCalls.Load(), res.MetadataWarnings)
			}

			// Opt-out via include_dev_status: false skips dev-status entirely.
			cfg := validConfig()
			cfg["include_dev_status"] = false
			settings, err := ParseSettings(cfg, "scope", testEnv())
			if err != nil || !settings.Target.DisableDevStatus {
				t.Fatalf("include_dev_status=false settings=%+v err=%v", settings.Target, err)
			}
			devCalls.Store(0)
			if _, err := client.CollectWorkItemEvidence(t.Context(), TargetConfig{JQL: "project = K", DisableDevStatus: true}, testWindow()); err != nil {
				t.Fatalf("CollectWorkItemEvidence(DisableDevStatus) error = %v", err)
			}
			if devCalls.Load() != 0 {
				t.Fatalf("devCalls = %d when disabled, want 0", devCalls.Load())
			}
		})
	}
}

func TestDevStatusKeepsPRLinksWhenRepositoryDegrades(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		status      int
		wantDisable bool
	}{
		{http.StatusForbidden, false},
		{http.StatusNotFound, false},
		{http.StatusBadRequest, true},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			t.Parallel()
			stub := newJiraStub(t, func(w http.ResponseWriter, r stubRequest) {
				switch {
				case r.Path == jiraDevStatusSummaryEndpoint:
					writeJSON(w, 200, `{"summary":{
						"pullrequest":{"byInstanceType":{"GitHub":{"count":1}}},
						"repository":{"byInstanceType":{"GitHub":{"count":1}}}
					}}`)
				case r.Path == jiraDevStatusEndpoint && strings.Contains(r.Query, "dataType=pullrequest"):
					writeJSON(w, 200, `{"detail":[{"_instance":{"name":"GitHub","type":"GitHub"},"pullRequests":[
						{"id":"#12","name":"Keep me","url":"https://github.com/eshu-hq/eshu/pull/12"}
					]}]}`)
				case r.Path == jiraDevStatusEndpoint && strings.Contains(r.Query, "dataType=repository"):
					writeJSON(w, tc.status, `{"errorMessages":["repo endpoint degraded"]}`)
				default:
					writeJSON(w, 404, `{}`)
				}
			})
			client := newTestClient(t, stub.URL, "")
			var res CollectionResult
			links, disabled, err := client.issueDevStatus(t.Context(), Issue{ID: "10001", Key: "OPS-1"}, "", 50, &res)
			if err != nil {
				t.Fatalf("issueDevStatus() error = %v", err)
			}
			if disabled != tc.wantDisable {
				t.Fatalf("disabled = %v, want %v", disabled, tc.wantDisable)
			}
			if len(links) != 1 || links[0].PullRequestURL != "https://github.com/eshu-hq/eshu/pull/12" {
				t.Fatalf("links = %+v, want PR #12 preserved when repository degrades", links)
			}
			if len(res.MetadataWarnings) != 1 {
				t.Fatalf("warnings = %+v, want 1 warning", res.MetadataWarnings)
			}
		})
	}
}

func TestDevStatusServerErrorSurfacesAsPartialCollectionErrorAndTruncationWarns(t *testing.T) {
	t.Parallel()

	stub := newJiraStub(t, func(w http.ResponseWriter, r stubRequest) {
		switch {
		case r.Path == jiraMyselfEndpoint:
			writeJSON(w, 200, `{"timeZone":"UTC"}`)
		case r.Path == jiraSearchEndpoint:
			writeJSON(w, 200, `{"isLast":true,"issues":[{"id":"1","key":"K-1","fields":{}}]}`)
		case r.Path == jiraDevStatusSummaryEndpoint:
			writeJSON(w, 503, `{"errorMessages":["downstream unavailable"]}`)
		case strings.HasSuffix(r.Path, "/changelog"):
			writeJSON(w, 200, `{"values":[]}`)
		case strings.HasSuffix(r.Path, "/remotelink"):
			writeJSON(w, 200, `[]`)
		default:
			writeJSON(w, 200, `{"values":[],"isLast":true}`)
		}
	})
	client := newTestClient(t, stub.URL, "")
	_, err := client.CollectWorkItemEvidence(t.Context(), TargetConfig{JQL: "project = K"}, testWindow())
	var partial PartialCollectionError
	if !errors.As(err, &partial) || partial.Stage != "dev_status" {
		t.Fatalf("error = %v, want PartialCollectionError stage=dev_status", err)
	}

	// Truncation warning when dev-status returns more links than remote_link_limit.
	truncStub := newJiraStub(t, func(w http.ResponseWriter, r stubRequest) {
		switch {
		case r.Path == jiraDevStatusSummaryEndpoint:
			writeJSON(w, 200, `{"summary":{"pullrequest":{"byInstanceType":{"GitHub":{"count":2}}}}}`)
		case r.Path == jiraDevStatusEndpoint && strings.Contains(r.Query, "dataType=pullrequest"):
			writeJSON(w, 200, `{"detail":[{"_instance":{"name":"GitHub","type":"GitHub"},"pullRequests":[
				{"id":"#1","name":"PR 1","url":"https://github.com/o/r/pull/1"},
				{"id":"#2","name":"PR 2","url":"https://github.com/o/r/pull/2"}
			]}]}`)
		default:
			writeJSON(w, 200, `{"detail":[]}`)
		}
	})
	truncClient := newTestClient(t, truncStub.URL, "")
	var col CollectionResult
	links, disabled, err := truncClient.issueDevStatus(t.Context(), Issue{ID: "1", Key: "K-1"}, "", 1, &col)
	if err != nil || disabled || len(links) != 1 || len(col.MetadataWarnings) != 1 {
		t.Fatalf("links=%d warnings=%+v disabled=%v err=%v", len(links), col.MetadataWarnings, disabled, err)
	}
	if col.MetadataWarnings[0].MetadataType != "dev_status" || col.MetadataWarnings[0].Reason != "truncated" || !col.MetadataWarnings[0].Truncated {
		t.Fatalf("warning = %+v, want dev_status truncated", col.MetadataWarnings[0])
	}
}
