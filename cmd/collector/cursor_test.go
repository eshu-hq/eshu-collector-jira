// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	sdk "github.com/eshu-hq/eshu-sdk/collector"

	collector "github.com/eshu-hq/eshu-collector-jira/internal/collector"
	"github.com/eshu-hq/eshu-collector-jira/internal/scopecursor"
)

type wireOut struct {
	sdk.Result
	Cursor *scopecursor.Update `json:"cursor"`
}

// cursorJira serves the one-issue site and answers the one-result probe with
// either no issues or the issue, counting every evidence endpoint it serves.
func cursorJira(t *testing.T, probeFindsIssue *atomic.Bool, evidenceCalls *atomic.Int64) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/rest/api/3/myself":
			_, _ = io.WriteString(w, `{"timeZone":"UTC"}`)
		case r.URL.Path == "/rest/api/3/search/jql":
			var body struct {
				MaxResults int `json:"maxResults"`
			}
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)
			if body.MaxResults == 1 {
				if probeFindsIssue.Load() {
					_, _ = io.WriteString(w, `{"issues":[{"id":"10001","key":"ESHU-1","fields":{}}],"isLast":true}`)
					return
				}
				_, _ = io.WriteString(w, `{"issues":[],"isLast":true}`)
				return
			}
			evidenceCalls.Add(1)
			_, _ = io.WriteString(w, `{"issues":[{"id":"10001","key":"ESHU-1","fields":{"summary":"private","status":{"id":"3","name":"In Progress"},"project":{"id":"10000","key":"ESHU"}}}],"isLast":true}`)
		case strings.HasSuffix(r.URL.Path, "/changelog"):
			evidenceCalls.Add(1)
			_, _ = io.WriteString(w, `{"values":[{"id":"1","items":[{"field":"status","fromString":"To Do","toString":"In Progress"}]}]}`)
		case strings.HasSuffix(r.URL.Path, "/remotelink"):
			evidenceCalls.Add(1)
			_, _ = io.WriteString(w, `[]`)
		case r.URL.Path == "/rest/api/3/issuetype/project":
			_, _ = io.WriteString(w, `[]`)
		default:
			_, _ = io.WriteString(w, `{"values":[],"isLast":true}`)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func runWithCursor(t *testing.T, baseURL string, stored map[string]any) (wireOut, string, string) {
	t.Helper()
	var request map[string]any
	if err := json.Unmarshal([]byte(requestFor(t, baseURL)), &request); err != nil {
		t.Fatal(err)
	}
	if stored != nil {
		request["config"].(map[string]any)[scopecursor.HostConfigKey] = stored
	}
	raw, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), nil, bytes.NewReader(raw), &stdout, &stderr, getenv); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	var out wireOut
	decoder := json.NewDecoder(bytes.NewReader(stdout.Bytes()))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&out); err != nil {
		t.Fatalf("stdout is not one result with an optional cursor: %v", err)
	}
	return out, stdout.String(), stderr.String()
}

func storedFrom(update *scopecursor.Update) map[string]any {
	meta := map[string]any{}
	for key, value := range update.Metadata {
		meta[key] = value
	}
	return map[string]any{
		"cursor_value": update.CursorValue,
		"watermark_at": update.WatermarkAt,
		"metadata":     meta,
		"cas_version":  float64(1),
		"updated_at":   update.Metadata[scopecursor.MetaFullAt],
	}
}

func TestRunClaimSecondClaimIsUnchangedOverTheWire(t *testing.T) {
	t.Parallel()

	var probeFinds atomic.Bool
	var evidence atomic.Int64
	server := cursorJira(t, &probeFinds, &evidence)

	first, firstRaw, _ := runWithCursor(t, server.URL, nil)
	if first.State != sdk.ResultComplete || first.Cursor == nil || first.Cursor.Hold {
		t.Fatalf("first claim State=%q cursor=%+v, want complete with a cursor", first.State, first.Cursor)
	}
	if err := scopecursor.ValidateUpdate(first.Cursor); err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{testToken, "bot@fixture.invalid", "project = ESHU", server.URL} {
		if strings.Contains(firstRaw[strings.Index(firstRaw, `"cursor"`):], leak) {
			t.Fatalf("cursor object leaks %q", leak)
		}
	}
	evidenceAfterFirst := evidence.Load()

	// Nothing updated: the probe is the only search, and no evidence is read.
	second, secondRaw, errLog := runWithCursor(t, server.URL, storedFrom(first.Cursor))
	if second.State != sdk.ResultUnchanged || len(second.Facts) != 0 {
		t.Fatalf("second claim State=%q facts=%d, want unchanged", second.State, len(second.Facts))
	}
	if evidence.Load() != evidenceAfterFirst {
		t.Fatal("the unchanged claim read issue evidence")
	}
	if second.Cursor == nil || second.Cursor.CursorValue != first.Cursor.CursorValue ||
		second.Cursor.Metadata[scopecursor.MetaFullAt] != first.Cursor.Metadata[scopecursor.MetaFullAt] {
		t.Fatalf("second cursor = %+v, want the first cursor kept", second.Cursor)
	}
	if _, err := sdk.NewValidator(collector.Contract()).ValidateResult(second.Result); err != nil {
		t.Fatalf("ValidateResult() error = %v", err)
	}
	if !strings.Contains(errLog, `"cursor_decision":"unchanged"`) || strings.Contains(secondRaw, testToken) {
		t.Fatalf("stderr = %q", errLog)
	}

	// An updated issue: the same claim now runs the full collection.
	probeFinds.Store(true)
	third, _, _ := runWithCursor(t, server.URL, storedFrom(first.Cursor))
	if evidence.Load() == evidenceAfterFirst {
		t.Fatal("an updated issue did not trigger the full collection")
	}
	if third.Cursor == nil || third.Cursor.Hold {
		t.Fatalf("third cursor = %+v, want a cursor", third.Cursor)
	}
}

func TestWriteResultHandlesInvalidCursorByResultState(t *testing.T) {
	t.Parallel()

	bad := &scopecursor.Update{CursorValue: strings.Repeat("x", scopecursor.MaxCursorValueBytes+1)}
	for _, state := range []sdk.ResultState{sdk.ResultComplete, sdk.ResultPartial} {
		result := sdk.Result{ProtocolVersion: sdk.ProtocolVersionV1Alpha1, State: state}
		var stdout, stderr bytes.Buffer
		if err := writeResult(&stdout, &stderr, result, bad); err != nil {
			t.Fatalf("writeResult(%s) error = %v", state, err)
		}
		if !strings.Contains(stdout.String(), `"cursor":{"cursor_value":"jira-unconfirmed"}`) {
			t.Fatalf("stdout(%s) = %s, want unconfirmed sentinel cursor", state, stdout.String())
		}
		if !strings.Contains(stderr.String(), "ignored_invalid") {
			t.Fatalf("stderr(%s) = %q, want a bounded diagnostic", state, stderr.String())
		}
	}
	for _, state := range []sdk.ResultState{sdk.ResultUnchanged, sdk.ResultRetryable, sdk.ResultTerminal} {
		result := sdk.Result{ProtocolVersion: sdk.ProtocolVersionV1Alpha1, State: state}
		var stdout, stderr bytes.Buffer
		if err := writeResult(&stdout, &stderr, result, bad); err != nil {
			t.Fatalf("writeResult(%s) error = %v", state, err)
		}
		if strings.Contains(stdout.String(), `"cursor"`) {
			t.Fatalf("stdout(%s) = %s, want no cursor", state, stdout.String())
		}
		if !strings.Contains(stderr.String(), "ignored_invalid") {
			t.Fatalf("stderr(%s) = %q, want a bounded diagnostic", state, stderr.String())
		}
	}
}

func TestWriteResultSurfacesWriteFailures(t *testing.T) {
	t.Parallel()

	err := writeResult(failingWriter{}, io.Discard, sdk.Result{State: sdk.ResultComplete}, nil)
	if err == nil {
		t.Fatal("writeResult() error = nil, want the write failure")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
