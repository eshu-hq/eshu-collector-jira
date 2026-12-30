// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import "testing"

func TestNewHTTPClientEnforcesHTTPSForNonLoopbackHosts(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{
		"http://jira.example.invalid",
		"http://10.0.0.5:8080",
		"http://[fe80::1]",
		"http://example.invalid:8080",
	} {
		if _, err := NewHTTPClient(HTTPClientConfig{BaseURL: raw, Token: "t"}); err == nil {
			t.Errorf("cleartext non-loopback base URL %q accepted", raw)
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
