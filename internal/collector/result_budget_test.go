// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

func TestHandleOversizedResultTrimsGracefullyToPartial(t *testing.T) {
	t.Parallel()

	full, _, _ := runScenario(t, "basic", nil)
	fullBytes, err := json.Marshal(full)
	if err != nil {
		t.Fatal(err)
	}

	const budget = 8000
	if len(fullBytes) <= budget {
		t.Fatalf("full basic result is only %d bytes; expected > %d to exercise trimming", len(fullBytes), budget)
	}

	result, _, _ := runScenario(t, "basic", func(_ *replayScenario, r *Request) {
		r.Config["limits"] = map[string]any{"maxResultBytes": budget}
	})
	if result.State != sdk.ResultPartial {
		t.Fatalf("State = %q (%+v), want partial when trimmed to MaxResultBytes", result.State, result.Statuses)
	}
	mustValidate(t, result)
	mustConform(t, result)

	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) > budget {
		t.Fatalf("trimmed result is %d bytes, exceeds budget %d", len(encoded), budget)
	}
	if len(result.Facts) < 2 || len(result.Facts) >= len(full.Facts) {
		t.Fatalf("trimmed fact count = %d (full=%d), want strictly trimmed non-empty set", len(result.Facts), len(full.Facts))
	}
	if result.Generation.FreshnessHint == "" || result.Generation.FreshnessHint == full.Generation.FreshnessHint {
		t.Fatalf("trimmed result must carry a distinct non-empty freshness hint")
	}

	var sawTruncWarn bool
	for _, fact := range result.Facts {
		if fact.Kind == FactKindMetadataWarning && fact.Payload["metadata_type"] == "result_bytes" {
			sawTruncWarn = true
			if fact.Payload["reason"] != "truncated" || fact.Payload["truncated"] != true {
				t.Fatalf("result_bytes warning payload = %+v", fact.Payload)
			}
			if fact.Payload["limit"] != budget {
				t.Fatalf("result_bytes warning limit = %v, want %d", fact.Payload["limit"], budget)
			}
		}
	}
	if !sawTruncWarn {
		t.Fatal("trimmed partial result is missing work_item.metadata_warning for result_bytes")
	}
}

type bulkIssuesClient struct {
	count int
}

func (c bulkIssuesClient) CollectWorkItemEvidence(_ context.Context, _ TargetConfig, window CollectionWindow) (CollectionResult, error) {
	issues := make([]Issue, 0, c.count)
	pad := strings.Repeat("release-notes-", 40)
	for i := 1; i <= c.count; i++ {
		issues = append(issues, Issue{
			ID:        fmt.Sprintf("%d", 50000+i),
			Key:       fmt.Sprintf("BULK-%d", i),
			Summary:   fmt.Sprintf("Issue %d %s", i, pad),
			IssueType: Reference{ID: "10002", Name: "Task"},
			Status:    Reference{ID: "3", Name: "In Progress"},
			Project:   Reference{ID: "10000", Key: "BULK", Name: "Bulk Project"},
			CreatedAt: window.Since,
			UpdatedAt: window.Until,
			Self:      fmt.Sprintf("https://jira.fixture.invalid/rest/api/3/issue/%d", 50000+i),
			BrowseURL: fmt.Sprintf("https://jira.fixture.invalid/browse/BULK-%d", i),
		})
	}
	return CollectionResult{
		Issues:     issues,
		ObservedAt: window.Until,
		IssueLimit: c.count,
	}, nil
}

func TestHandleRaisedIssueLimitExceedingMaxResultBytesTrimsGracefully(t *testing.T) {
	t.Parallel()

	scenario := loadScenario(t, "basic")
	req := scenario.requestFor()
	req.Config["issue_limit"] = 550
	req.Config["limits"] = map[string]any{"maxResultBytes": 65536}
	handler := Handler{
		Getenv:    scenario.getenv,
		Now:       func() time.Time { return scenario.Now },
		NewClient: func(TargetConfig) (EvidenceClient, error) { return bulkIssuesClient{count: 550}, nil },
	}
	result := handler.Handle(t.Context(), req)
	if result.State != sdk.ResultPartial {
		t.Fatalf("State = %q (%+v), want partial instead of terminal zero-fact failure", result.State, result.Statuses)
	}
	mustValidate(t, result)
	mustConform(t, result)

	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) > 65536 {
		t.Fatalf("encoded result = %d bytes, want <= 65536", len(encoded))
	}
	if len(result.Facts) < 10 {
		t.Fatalf("trimmed facts = %d, want substantial kept prefix", len(result.Facts))
	}
}
