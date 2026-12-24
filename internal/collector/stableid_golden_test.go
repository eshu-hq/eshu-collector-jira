// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema/identity"
)

// Golden values were produced by the in-tree function facts.StableID in
// eshu-hq/eshu (origin/main ce050339cf) with a throwaway generator test. A
// mismatch means the shared function no longer keys facts the way the in-tree
// collector does, which would re-key evidence at cutover.
//
// sharedStableIDGolden pins eshu-sdk's factschema/identity.StableID to the
// in-tree digests, one case per block.
var sharedStableIDGolden = []struct {
	name     string
	factType string
	identity map[string]any
	want     string
}{
	{
		name:     "record",
		factType: "work_item.record",
		identity: map[string]any{"provider": "jira_cloud", "scope_id": "jira-scope", "issue_id": "10001", "issue_key": "ESHU-1"},
		want:     "19bec387809f7309be9954f200f78fca1d0e5856c4adf794d449a20f8689a036",
	},
	{
		name:     "transition",
		factType: "work_item.transition",
		identity: map[string]any{"provider": "jira_cloud", "scope_id": "jira-scope", "issue_id": "10001", "changelog_id": "555", "field": "status"},
		want:     "7ceaf0d4bcdd520700500799a549980b4f7379c28026e3e83b13e9fbfccb68b9",
	},
	{
		name:     "html_unicode",
		factType: "WorkItemFact",
		identity: map[string]any{"a": "<b>&amp;</b>", "u": "café ☃ \U0001F600", "ctl": "line\nbreak\ttab"},
		want:     "c88892df272f6b291f957f64e437500a266d041ff6118fbf19775c6a8201cac1",
	},
	{
		name:     "nested",
		factType: "jira.collection.freshness",
		identity: map[string]any{
			"envelopes": []string{"b", "a"}, "issue_limit": 50, "search_truncated": true, "since": "2026-10-01T00:00:00Z",
			"n": map[string]any{"k": []any{1, "x", map[string]any{"z": false}}},
		},
		want: "d7fe222547234a7315b96f917d29bc4274ade81867d4522914c8063c79c254c5",
	},
	{
		name:     "time_value",
		factType: "T",
		identity: map[string]any{
			"at":   time.Date(2026, 10, 1, 12, 30, 45, 123456789, time.FixedZone("x", 3600*5)),
			"list": []any{time.Date(2026, 10, 1, 12, 30, 45, 123456789, time.FixedZone("x", 3600*5))},
		},
		want: "71424113a073f8ab6adf9fc92f1864b97457ee6af84cfa2697b25ada4e2103f1",
	},
	{
		name:     "empty",
		factType: "",
		identity: map[string]any{},
		want:     "c879d9fc6684c7042e1f18f40581da87611cdf955f8a7a288f5f36615eab68d5",
	},
	{
		name:     "nil_identity",
		factType: "N",
		identity: nil,
		want:     "0c9ef4afc44774d721e654731d87734dc698e5567172632a6712702cce28b10e",
	},
}

func TestSDKStableIDMatchesInTreeGolden(t *testing.T) {
	t.Parallel()
	for _, tc := range sharedStableIDGolden {
		if got := identity.StableID(tc.factType, tc.identity); got != tc.want {
			t.Errorf("%s: identity.StableID() = %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestStableIDIsIndependentOfMapOrderAndNormalizesTime(t *testing.T) {
	t.Parallel()
	loc := time.FixedZone("x", 5*3600)
	local := map[string]any{"at": time.Date(2026, 10, 1, 17, 0, 0, 0, loc), "k": "v"}
	utc := map[string]any{"k": "v", "at": time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)}
	if identity.StableID("T", local) != identity.StableID("T", utc) {
		t.Fatal("equal instants in different zones must share a stable id")
	}
	if identity.StableID("T", utc) == identity.StableID("U", utc) {
		t.Fatal("fact type must be part of the identity")
	}
}
