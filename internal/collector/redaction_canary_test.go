// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

// TestRedactionCanaryOmitsPersonalEmailsAndStripsURLCredentials proves the
// non-negotiable Jira privacy and URL redaction invariants end to end:
//   - Personal user email addresses never appear anywhere in emitted facts,
//     serialized results, or diagnostic logs.
//   - Query credentials and basic-auth userinfo are stripped from every
//     emitted URL (source_url, self_url, sanitized_url, url, pull_request_url,
//     repository_url, project self_url, source_ref.uri).
//   - Every emitted fact passes sdk.ValidateShareSafeKeys.
func TestRedactionCanaryOmitsPersonalEmailsAndStripsURLCredentials(t *testing.T) {
	t.Parallel()

	const (
		assigneeEmail  = "canary.assignee@example.com"
		reporterEmail  = "canary.reporter@example.com"
		creatorEmail   = "canary.creator@example.com"
		changelogEmail = "canary.changelog@example.com"
		devPREmail     = "canary.pr.author@example.com"
		devCommitEmail = "canary.commit.author@example.com"
		commitMsgEmail = "Co-authored-by: canary.coauthor@example.com"
		secretToken    = "supersecret-canary-token-999"
		secretAPIKey   = "xyz-canary-apikey-888"
		basicAuthCreds = "canaryuser:canarypass"
	)

	result, _, logs := runScenario(t, "basic", func(s *replayScenario, _ *Request) {
		s.Responses["POST /rest/api/3/search/jql#"] = replayResult{
			Status: 200,
			Body: json.RawMessage(`{
				"isLast": true,
				"issues": [{
					"id": "99001",
					"key": "SEC-1",
					"self": "https://` + basicAuthCreds + `@jira.fixture.invalid/rest/api/3/issue/99001?token=` + secretToken + `&api_key=` + secretAPIKey + `#frag",
					"fields": {
						"summary": "Harden webhook verification",
						"created": "2026-09-01T10:00:00.000+0000",
						"updated": "2026-09-30T11:30:00.000+0000",
						"issuetype": {"id": "10002", "name": "Task"},
						"status": {"id": "3", "name": "In Progress"},
						"project": {"id": "10000", "key": "SEC", "name": "Security Engineering"},
						"assignee": {"accountId": "acct-sec-1", "displayName": "Alice Canary", "emailAddress": "` + assigneeEmail + `"},
						"reporter": {"accountId": "acct-sec-2", "displayName": "Bob Canary", "emailAddress": "` + reporterEmail + `"},
						"creator": {"accountId": "acct-sec-3", "displayName": "Carol Canary", "emailAddress": "` + creatorEmail + `"},
						"priority": {"id": "1", "name": "Critical"},
						"labels": ["security", "webhooks"]
					}
				}]
			}`),
		}
		s.Responses["GET /rest/api/3/project/search?maxResults=100&startAt=0"] = replayResult{
			Status: 200,
			Body: json.RawMessage(`{
				"startAt": 0, "maxResults": 100, "total": 1, "isLast": true,
				"values": [{
					"id": "10000", "key": "SEC", "name": "Security Engineering",
					"projectTypeKey": "software", "style": "next-gen",
					"self": "https://` + basicAuthCreds + `@jira.fixture.invalid/rest/api/3/project/10000?token=` + secretToken + `&password=pw"
				}]
			}`),
		}
		s.Responses["GET /rest/api/3/issue/SEC-1/changelog?maxResults=50&startAt=0"] = replayResult{
			Status: 200,
			Body: json.RawMessage(`{
				"startAt": 0, "maxResults": 50, "total": 1, "isLast": true,
				"values": [{
					"id": "8001",
					"created": "2026-09-20T09:00:00.000+0000",
					"author": {"accountId": "acct-sec-4", "displayName": "Dave Canary", "emailAddress": "` + changelogEmail + `"},
					"items": [
						{"field": "status", "fromString": "To Do", "toString": "In Progress"},
						{"field": "assignee", "fromString": "` + assigneeEmail + `", "toString": "` + reporterEmail + `"}
					]
				}]
			}`),
		}
		s.Responses["GET /rest/api/3/issue/SEC-1/remotelink"] = replayResult{
			Status: 200,
			Body: json.RawMessage(`[{
				"id": 9101,
				"application": {"name": "GitHub", "type": "com.github"},
				"relationship": "mentioned in",
				"object": {
					"title": "Harden webhook signature check",
					"summary": "Contact ` + assigneeEmail + `",
					"url": "https://` + basicAuthCreds + `@github.com/eshu-hq/eshu/pull/99?token=` + secretToken + `&api_key=` + secretAPIKey + `&client_secret=cs&sig=s&keep=1#diff"
				}
			}]`),
		}
		s.Responses["GET /rest/dev-status/latest/issue/summary?issueId=99001"] = replayResult{
			Status: 200,
			Body: json.RawMessage(`{"summary":{
				"pullrequest":{"byInstanceType":{"GitHub":{"count":1}}},
				"repository":{"byInstanceType":{"GitHub":{"count":1}}}
			}}`),
		}
		s.Responses["GET /rest/dev-status/latest/issue/detail?applicationType=GitHub&dataType=pullrequest&issueId=99001"] = replayResult{
			Status: 200,
			Body: json.RawMessage(`{"detail":[{
				"_instance": {"name": "GitHub", "type": "GitHub"},
				"pullRequests": [{
					"id": "#99",
					"name": "Harden webhook signature check",
					"url": "https://` + basicAuthCreds + `@github.com/eshu-hq/eshu/pull/99?token=` + secretToken + `&api_key=` + secretAPIKey + `#top",
					"repositoryUrl": "https://` + basicAuthCreds + `@github.com/eshu-hq/eshu?access_token=` + secretToken + `",
					"author": {"name": "Eve Canary", "emailAddress": "` + devPREmail + `"},
					"source": {"branch": "sec/webhook-hmac"}
				}]
			}]}`),
		}
		s.Responses["GET /rest/dev-status/latest/issue/detail?applicationType=GitHub&dataType=repository&issueId=99001"] = replayResult{
			Status: 200,
			Body: json.RawMessage(`{"detail":[{
				"_instance": {"name": "GitHub", "type": "GitHub"},
				"repositories": [{
					"name": "eshu",
					"url": "https://` + basicAuthCreds + `@github.com/eshu-hq/eshu?secret=` + secretToken + `",
					"commits": [{
						"id": "abcdef0123456789abcdef0123456789abcdef01",
						"displayId": "abcdef0",
						"message": "` + commitMsgEmail + `",
						"author": {"name": "Frank Canary", "emailAddress": "` + devCommitEmail + `"},
						"url": "https://` + basicAuthCreds + `@github.com/eshu-hq/eshu/commit/abcdef0123456789abcdef0123456789abcdef01?auth=` + secretToken + `&key=k"
					}]
				}]
			}]}`),
		}
	})

	if result.State != sdk.ResultComplete {
		t.Fatalf("State = %q (%+v), want complete", result.State, result.Statuses)
	}
	mustValidate(t, result)
	mustConform(t, result)

	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	wire := string(encoded)

	// Zero personal emails, zero credentials, zero sensitive query params anywhere in facts or logs.
	forbidden := []string{
		assigneeEmail, reporterEmail, creatorEmail, changelogEmail,
		devPREmail, devCommitEmail, commitMsgEmail, "canary.coauthor@example.com",
		"Alice Canary", "Bob Canary", "Carol Canary", "Dave Canary", "Eve Canary", "Frank Canary",
		"acct-sec-1", "acct-sec-2", "acct-sec-3", "acct-sec-4",
		secretToken, secretAPIKey, basicAuthCreds, "canaryuser", "canarypass",
		"token=", "api_key=", "client_secret=", "access_token=", "password=", "secret=", "auth=", "sig=", "key=",
		testToken, "bot@fixture.invalid",
	}
	for _, canary := range forbidden {
		if strings.Contains(wire, canary) {
			t.Errorf("emitted result leaked canary %q", canary)
		}
		if strings.Contains(logs, canary) {
			t.Errorf("diagnostic log leaked canary %q", canary)
		}
	}

	// Verify sanitized URLs ARE emitted cleanly (without credentials/secrets).
	var sawRecord, sawProject, sawRemoteLink, sawDevPR, sawDevCommit bool
	for _, fact := range result.Facts {
		var canonical any
		rawPayload, err := json.Marshal(fact.Payload)
		if err != nil {
			t.Fatalf("marshal payload for %s: %v", fact.Kind, err)
		}
		if err := json.Unmarshal(rawPayload, &canonical); err != nil {
			t.Fatalf("unmarshal payload for %s: %v", fact.Kind, err)
		}
		if err := sdk.ValidateShareSafeKeys(canonical); err != nil {
			t.Errorf("fact %s (%s) failed ValidateShareSafeKeys: %v", fact.Kind, fact.StableKey, err)
		}
		switch fact.Kind {
		case FactKindRecord:
			sawRecord = true
			if fact.Payload["summary"] != "Harden webhook verification" {
				t.Errorf("record summary = %v", fact.Payload["summary"])
			}
			if fact.Payload["source_url"] != "https://jira.fixture.invalid/browse/SEC-1" {
				t.Errorf("record source_url = %v", fact.Payload["source_url"])
			}
			if fact.Payload["self_url"] != "https://jira.fixture.invalid/rest/api/3/issue/99001" {
				t.Errorf("record self_url = %v", fact.Payload["self_url"])
			}
		case FactKindProjectMetadata:
			sawProject = true
			if fact.Payload["project_name"] != "Security Engineering" {
				t.Errorf("project_name = %v", fact.Payload["project_name"])
			}
			if fact.Payload["self_url"] != "https://jira.fixture.invalid/rest/api/3/project/10000" {
				t.Errorf("project self_url = %v", fact.Payload["self_url"])
			}
		case FactKindExternalLink:
			switch fact.Payload["link_source"] {
			case "remote_link":
				sawRemoteLink = true
				if fact.Payload["url"] != "https://github.com/eshu-hq/eshu/pull/99" ||
					fact.Payload["sanitized_url"] != "https://github.com/eshu-hq/eshu/pull/99" ||
					fact.Payload["title"] != "Harden webhook signature check" {
					t.Errorf("remote_link payload = %+v", fact.Payload)
				}
			case "dev_status":
				if fact.Payload["relationship"] == "pull_request" {
					sawDevPR = true
					if fact.Payload["pull_request_url"] != "https://github.com/eshu-hq/eshu/pull/99" ||
						fact.Payload["repository_url"] != "https://github.com/eshu-hq/eshu" {
						t.Errorf("dev_status PR payload = %+v", fact.Payload)
					}
				}
				if fact.Payload["relationship"] == "commit" {
					sawDevCommit = true
					if fact.Payload["sanitized_url"] != "https://github.com/eshu-hq/eshu/commit/abcdef0123456789abcdef0123456789abcdef01" ||
						fact.Payload["repository_url"] != "https://github.com/eshu-hq/eshu" {
						t.Errorf("dev_status commit payload = %+v", fact.Payload)
					}
				}
			}
		}
	}
	if !sawRecord || !sawProject || !sawRemoteLink || !sawDevPR || !sawDevCommit {
		t.Fatalf("missing expected facts: record=%v project=%v remote=%v devPR=%v devCommit=%v",
			sawRecord, sawProject, sawRemoteLink, sawDevPR, sawDevCommit)
	}
}

func TestAllScenarioFactsPassValidateShareSafeKeys(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"basic", "degraded", "paged", "failure_metadata_forbidden_projects"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			result, _ := collectScenario(t, name)
			if len(result.Facts) == 0 {
				t.Fatalf("%s emitted no facts", name)
			}
			for _, fact := range result.Facts {
				var doc any
				raw, err := json.Marshal(fact.Payload)
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(raw, &doc); err != nil {
					t.Fatal(err)
				}
				if err := sdk.ValidateShareSafeKeys(doc); err != nil {
					t.Fatalf("%s: fact %s failed ValidateShareSafeKeys: %v", name, fact.Kind, err)
				}
			}
		})
	}
}

// TestRedactionCanaryScrubsEmailsFromAllFreeTextFields injects a canary email
// into every emitted free-text field (summary, target_summary, labels,
// remote-link title, PR title, branch_name, and summary changelog from/to)
// and proves zero occurrences survive into the serialized facts or logs.
func TestRedactionCanaryScrubsEmailsFromAllFreeTextFields(t *testing.T) {
	t.Parallel()

	const canary = "canary.person@example.com"

	result, _, logs := runScenario(t, "basic", func(s *replayScenario, _ *Request) {
		s.Responses["POST /rest/api/3/search/jql#"] = replayResult{
			Status: 200,
			Body: json.RawMessage(`{
				"isLast": true,
				"issues": [{
					"id": "99100",
					"key": "SEC-9",
					"self": "https://jira.fixture.invalid/rest/api/3/issue/99100",
					"fields": {
						"summary": "Rotate creds with ` + canary + ` ASAP",
						"created": "2026-09-01T10:00:00.000+0000",
						"updated": "2026-09-30T11:30:00.000+0000",
						"issuetype": {"id": "10002", "name": "Task"},
						"status": {"id": "3", "name": "In Progress"},
						"project": {"id": "10000", "key": "SEC", "name": "Security (` + canary + `)"},
						"labels": ["owner:` + canary + `", "security"],
						"issuelinks": [{
							"id": "501",
							"type": {"name": "Blocks", "outward": "blocks"},
							"outwardIssue": {
								"id": "99101",
								"key": "SEC-10",
								"fields": {"summary": "Blocked for ` + canary + `"}
							}
						}]
					}
				}]
			}`),
		}
		s.Responses["GET /rest/api/3/issue/SEC-9/changelog?maxResults=50&startAt=0"] = replayResult{
			Status: 200,
			Body: json.RawMessage(`{
				"startAt": 0, "maxResults": 50, "total": 1, "isLast": true,
				"values": [{
					"id": "8101",
					"created": "2026-09-20T09:00:00.000+0000",
					"items": [{
						"field": "summary",
						"fromString": "Old title ` + canary + `",
						"toString": "New title ` + canary + `"
					}]
				}]
			}`),
		}
		s.Responses["GET /rest/api/3/issue/SEC-9/remotelink"] = replayResult{
			Status: 200,
			Body: json.RawMessage(`[{
				"id": 9201,
				"application": {"name": "GitHub", "type": "com.github"},
				"relationship": "mentioned in",
				"object": {
					"title": "Remote PR for ` + canary + `",
					"url": "https://github.com/eshu-hq/eshu/pull/77"
				}
			}]`),
		}
		s.Responses["GET /rest/dev-status/latest/issue/summary?issueId=99100"] = replayResult{
			Status: 200,
			Body: json.RawMessage(`{"summary":{
				"pullrequest":{"byInstanceType":{"GitHub":{"count":1}}},
				"branch":{"byInstanceType":{"GitHub":{"count":1}}},
				"repository":{"byInstanceType":{}}
			}}`),
		}
		s.Responses["GET /rest/dev-status/latest/issue/detail?applicationType=GitHub&dataType=pullrequest&issueId=99100"] = replayResult{
			Status: 200,
			Body: json.RawMessage(`{"detail":[{
				"_instance": {"name": "GitHub", "type": "GitHub"},
				"pullRequests": [{
					"id": "#77",
					"name": "Fix login for ` + canary + `",
					"url": "https://github.com/eshu-hq/eshu/pull/77",
					"repositoryUrl": "https://github.com/eshu-hq/eshu",
					"source": {"branch": "fix/` + canary + `-login"}
				}],
				"branches": [{
					"name": "feat/` + canary + `/branch",
					"repository": {"name": "eshu", "url": "https://github.com/eshu-hq/eshu"}
				}]
			}]}`),
		}
	})

	if result.State != sdk.ResultComplete {
		t.Fatalf("State = %q (%+v), want complete", result.State, result.Statuses)
	}
	mustValidate(t, result)
	mustConform(t, result)

	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	wire := string(encoded)
	if strings.Contains(wire, canary) {
		t.Fatalf("serialized facts leaked canary email %q:\n%s", canary, wire)
	}
	if strings.Contains(logs, canary) {
		t.Fatalf("diagnostic logs leaked canary email %q: %s", canary, logs)
	}

	// Confirm every target field was emitted AND scrubbed to [redacted-email].
	var sawSummary, sawTargetSummary, sawLabel, sawChangelog, sawRemoteTitle, sawPRTitle, sawPRBranch, sawStandaloneBranch bool
	for _, fact := range result.Facts {
		switch fact.Kind {
		case FactKindRecord:
			if fact.Payload["summary"] == "Rotate creds with "+redactedEmailPlaceholder+" ASAP" {
				sawSummary = true
			}
			if labels, ok := fact.Payload["labels"].([]string); ok {
				for _, l := range labels {
					if l == "owner:"+redactedEmailPlaceholder {
						sawLabel = true
					}
				}
			}
			rawLinks, _ := json.Marshal(fact.Payload["issue_links"])
			if strings.Contains(string(rawLinks), "Blocked for "+redactedEmailPlaceholder) {
				sawTargetSummary = true
			}
		case FactKindTransition:
			if fact.Payload["field"] == "summary" &&
				fact.Payload["from"] == "Old title "+redactedEmailPlaceholder &&
				fact.Payload["to"] == "New title "+redactedEmailPlaceholder {
				sawChangelog = true
			}
		case FactKindExternalLink:
			switch {
			case fact.Payload["link_source"] == "remote_link" && fact.Payload["title"] == "Remote PR for "+redactedEmailPlaceholder:
				sawRemoteTitle = true
			case fact.Payload["link_source"] == "dev_status" && fact.Payload["relationship"] == "pull_request":
				if fact.Payload["title"] == "Fix login for "+redactedEmailPlaceholder {
					sawPRTitle = true
				}
				if fact.Payload["branch_name"] == "fix/"+redactedEmailPlaceholder+"-login" {
					sawPRBranch = true
				}
			case fact.Payload["link_source"] == "dev_status" && fact.Payload["relationship"] == "branch":
				if fact.Payload["branch_name"] == "feat/"+redactedEmailPlaceholder+"/branch" {
					sawStandaloneBranch = true
				}
			}
		}
	}
	if !sawSummary || !sawTargetSummary || !sawLabel || !sawChangelog || !sawRemoteTitle || !sawPRTitle || !sawPRBranch || !sawStandaloneBranch {
		t.Fatalf("missing scrubbed field assertions: summary=%v targetSummary=%v label=%v changelog=%v remoteTitle=%v prTitle=%v prBranch=%v branch=%v",
			sawSummary, sawTargetSummary, sawLabel, sawChangelog, sawRemoteTitle, sawPRTitle, sawPRBranch, sawStandaloneBranch)
	}
}
