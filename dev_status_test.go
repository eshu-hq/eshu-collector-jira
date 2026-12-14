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

func TestDevStatusDegradesGracefullyOnForbiddenNotFoundOrUnsupported(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		status int
		reason string
		class  string
	}{
		{http.StatusForbidden, "permission_hidden", FailurePermissionHidden},
		{http.StatusNotFound, "unsupported", FailureDeleted},
		{http.StatusBadRequest, "unsupported", FailureTerminal},
		{http.StatusGone, "archived", FailureArchived},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			t.Parallel()
			result, _, _ := runScenario(t, "basic", func(s *replayScenario, _ *Request) {
				for key := range s.Responses {
					if strings.Contains(key, jiraDevStatusEndpoint) {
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
			if len(devWarnings) != 1 {
				t.Fatalf("dev_status warnings = %d, want 1 scoped site warning", len(devWarnings))
			}
			if devWarnings[0].Payload["reason"] != tc.reason || devWarnings[0].Payload["failure_class"] != tc.class {
				t.Fatalf("warning payload = %+v, want reason=%q class=%q", devWarnings[0].Payload, tc.reason, tc.class)
			}
			// All issues and remote links are still emitted!
			if factCounts(result)[FactKindRecord] != 3 || factCounts(result)[FactKindExternalLink] != 4 {
				t.Fatalf("fact counts = %v, want 3 records and 4 remote links preserved", factCounts(result))
			}
		})
	}
}

func TestDevStatusDisablesAfterFirstUnsupportedAndHonorsOptOut(t *testing.T) {
	t.Parallel()

	var devCalls atomic.Int64
	stub := newJiraStub(t, func(w http.ResponseWriter, r stubRequest) {
		switch {
		case r.Path == jiraSearchEndpoint:
			writeJSON(w, 200, `{"isLast":true,"issues":[{"id":"1","key":"K-1","fields":{}},{"id":"2","key":"K-2","fields":{}}]}`)
		case r.Path == jiraDevStatusEndpoint:
			devCalls.Add(1)
			writeJSON(w, 404, `{"errorMessages":["unsupported"]}`)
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
	if devCalls.Load() != 1 || len(res.MetadataWarnings) != 1 {
		t.Fatalf("devCalls=%d warnings=%d, want 1 call and 1 warning (circuit breaks for rest of claim)", devCalls.Load(), len(res.MetadataWarnings))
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
}

func TestDevStatusServerErrorSurfacesAsPartialCollectionErrorAndTruncationWarns(t *testing.T) {
	t.Parallel()

	stub := newJiraStub(t, func(w http.ResponseWriter, r stubRequest) {
		switch {
		case r.Path == jiraSearchEndpoint:
			writeJSON(w, 200, `{"isLast":true,"issues":[{"id":"1","key":"K-1","fields":{}}]}`)
		case r.Path == jiraDevStatusEndpoint:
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
		if r.Path == jiraDevStatusEndpoint && strings.Contains(r.Query, "dataType=pullrequest") {
			writeJSON(w, 200, `{"detail":[{"_instance":{"name":"GitHub","type":"GitHub"},"pullRequests":[
				{"id":"#1","name":"PR 1","url":"https://github.com/o/r/pull/1"},
				{"id":"#2","name":"PR 2","url":"https://github.com/o/r/pull/2"}
			]}]}`)
			return
		}
		writeJSON(w, 200, `{"detail":[]}`)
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
