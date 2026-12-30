// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

func TestNewHTTPClientEnforcesHTTPSForNonLoopbackHosts(t *testing.T) {
	t.Parallel()

	const wantDetail = "jira base_url must use https unless the host is loopback"
	for _, raw := range []string{
		"http://jira.example.invalid",
		"http://10.0.0.5:8080",
		"http://[fe80::1]",
		"http://example.invalid:8080",
		"http://localhost.evil.com",
	} {
		_, err := NewHTTPClient(HTTPClientConfig{BaseURL: raw, Token: "t"})
		if err == nil {
			t.Errorf("cleartext non-loopback base URL %q accepted", raw)
			continue
		}
		var configErr ConfigError
		if !errors.As(err, &configErr) {
			t.Errorf("base URL %q error type = %T, want ConfigError", raw, err)
		} else if configErr.FailureClass() != FailureInvalidConfig {
			t.Errorf("base URL %q failure class = %q, want %q", raw, configErr.FailureClass(), FailureInvalidConfig)
		}
		if err.Error() != wantDetail {
			t.Errorf("base URL %q error = %q, want %q", raw, err.Error(), wantDetail)
		}
		if strings.Contains(err.Error(), raw) || strings.Contains(err.Error(), "evil") {
			t.Errorf("base URL %q error echoed URL: %v", raw, err)
		}
	}
	for _, raw := range []string{
		"http://127.0.0.1:8080",
		"http://localhost:8080",
		"http://LOCALHOST:8080",
		"http://[::1]:8080",
		"https://jira.example.invalid",
	} {
		if _, err := NewHTTPClient(HTTPClientConfig{BaseURL: raw, Token: "t"}); err != nil {
			t.Errorf("base URL %q rejected: %v", raw, err)
		}
	}
}

func TestHandlerLogsBoundedDetailForCleartextNonLoopbackBaseURL(t *testing.T) {
	t.Parallel()

	const rawURL = "http://localhost.evil.com"
	const wantDetail = "jira base_url must use https unless the host is loopback"

	cfg := validConfig()
	cfg["base_url"] = rawURL
	var logBuf bytes.Buffer
	handler := Handler{
		Getenv: testEnv(),
		Now:    testObservedAt,
		Log:    &logBuf,
	}
	result := handler.Handle(context.Background(), Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           testClaim(),
		Config:          cfg,
	})
	if result.State != sdk.ResultTerminal {
		t.Fatalf("State = %q, want terminal", result.State)
	}
	rawLog := logBuf.String()
	if strings.Contains(rawLog, "localhost.evil.com") {
		t.Fatalf("diagnostic log echoed cleartext base_url:\n%s", rawLog)
	}
	var line logLine
	if err := json.Unmarshal(bytes.TrimSpace(logBuf.Bytes()), &line); err != nil {
		t.Fatalf("diagnostic log not valid JSON: %v\n%s", err, rawLog)
	}
	if line.FailureClass != FailureInvalidConfig {
		t.Fatalf("failure_class = %q, want %q", line.FailureClass, FailureInvalidConfig)
	}
	if line.Detail != wantDetail {
		t.Fatalf("detail = %q, want %q", line.Detail, wantDetail)
	}
}
