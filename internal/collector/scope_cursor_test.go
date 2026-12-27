// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/eshu-hq/eshu-sdk/collector"

	"github.com/eshu-hq/eshu-collector-jira/internal/scopecursor"
)

const hostScopeCursorKey = "host_scope_cursor"

func validHostScopeCursor() map[string]any {
	return map[string]any{
		"cursor_value": "opaque-cursor",
		"etag":         "etag-1",
		"serial":       "7",
		"watermark_at": "2026-12-01T00:00:00Z",
		"metadata":     map[string]any{"config_fingerprint": "abc"},
		"cas_version":  float64(3),
		"updated_at":   "2026-12-01T00:00:01Z",
	}
}

// handleBytes runs the basic scenario with the edited config and returns the
// exact bytes the process would write for the result, plus the stderr log.
func handleBytes(t *testing.T, edit func(config map[string]any)) ([]byte, sdk.Result, string) {
	t.Helper()
	result, transport, logs := runScenario(t, "basic", func(_ *replayScenario, request *Request) {
		config := make(map[string]any, len(request.Config)+1)
		for key, value := range request.Config {
			config[key] = value
		}
		if edit != nil {
			edit(config)
		}
		request.Config = config
	})
	mustNotMiss(t, transport)
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("json.Marshal(result) error = %v", err)
	}
	return encoded, result, logs
}

func TestHostScopeCursorIsToleratedWithByteIdenticalOutput(t *testing.T) {
	t.Parallel()

	golden, goldenResult, _ := handleBytes(t, nil)
	if goldenResult.State != sdk.ResultComplete {
		t.Fatalf("baseline State = %q, want complete", goldenResult.State)
	}
	oversized := validHostScopeCursor()
	oversized["cursor_value"] = strings.Repeat("x", scopecursor.MaxCursorValueBytes+1)

	cases := map[string]struct {
		value      any
		wantReason string
	}{
		"valid":               {value: validHostScopeCursor()},
		"null":                {value: nil},
		"not an object":       {value: "stale", wantReason: "not_object"},
		"unknown field":       {value: map[string]any{"surprise": true}, wantReason: "decode_failed"},
		"oversized value":     {value: oversized, wantReason: "bounds_exceeded"},
		"bad timestamp":       {value: map[string]any{"watermark_at": "yesterday"}, wantReason: "invalid_timestamp"},
		"too much metadata":   {value: map[string]any{"metadata": tooManyMetadata()}, wantReason: "invalid_metadata"},
		"wrong field type":    {value: map[string]any{"cas_version": "three"}, wantReason: "decode_failed"},
		"empty object":        {value: map[string]any{}},
		"array instead":       {value: []any{1, 2}, wantReason: "not_object"},
		"number instead":      {value: float64(5), wantReason: "not_object"},
		"nested hostile text": {value: map[string]any{"cursor_value": "token=SECRET-VALUE-9", "serial": strings.Repeat("s", 300)}, wantReason: "bounds_exceeded"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, result, logs := handleBytes(t, func(config map[string]any) { config[hostScopeCursorKey] = tc.value })
			if result.State != sdk.ResultComplete {
				t.Fatalf("State = %q, want complete (the cursor key must never be terminal)", result.State)
			}
			if !bytes.Equal(got, golden) {
				t.Fatalf("output differs from the same request without %s", hostScopeCursorKey)
			}
			if bytes.Contains(got, []byte(`"cursor"`)) {
				t.Fatal(`Handle must return the bare SDK result; the cursor travels via HandleWithCursor`)
			}
			if strings.Contains(logs, "SECRET-VALUE-9") {
				t.Fatalf("log line quotes cursor input: %q", logs)
			}
			if tc.wantReason == "" {
				if strings.Contains(logs, "ignored_invalid") {
					t.Fatalf("log = %q, want no ignored_invalid line for a tolerated value", logs)
				}
				return
			}
			if !strings.Contains(logs, `"cursor_decision":"ignored_invalid"`) || !strings.Contains(logs, `"reason":"`+tc.wantReason+`"`) {
				t.Fatalf("log = %q, want one ignored_invalid line with reason %q", logs, tc.wantReason)
			}
		})
	}
}

func TestHostScopeCursorDoesNotMutateRequestConfig(t *testing.T) {
	t.Parallel()

	config := validConfig()
	config[hostScopeCursorKey] = validHostScopeCursor()
	if _, err := ParseSettings(config, "jira:site:fixture", testEnv()); err != nil {
		t.Fatalf("ParseSettings() error = %v, want the cursor key tolerated", err)
	}
	if _, ok := config[hostScopeCursorKey]; !ok {
		t.Fatal("ParseSettings removed the key from the caller's map")
	}
}

func TestParseSettingsStillRejectsUnknownKeysBesideCursor(t *testing.T) {
	t.Parallel()

	config := validConfig()
	config[hostScopeCursorKey] = validHostScopeCursor()
	config["not_a_real_key"] = true
	if _, err := ParseSettings(config, "jira:site:fixture", testEnv()); err == nil {
		t.Fatal("ParseSettings() error = nil, want unknown keys still rejected")
	}
}

func tooManyMetadata() map[string]any {
	metadata := map[string]any{}
	for i := 0; i < 17; i++ {
		metadata[strings.Repeat("k", i+1)] = "v"
	}
	return metadata
}
