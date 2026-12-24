// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// TestRequestExampleDecodesAndParses proves request.example.json, the file
// the README quickstart runs, decodes as one host Request, carries the
// collector Contract, and parses as a valid activation config. The
// environment resolver is a stub, so the test proves the *_env names in the
// fixture resolve without carrying any credential value.
func TestRequestExampleDecodesAndParses(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile(repoFile(t, "request.example.json"))
	if err != nil {
		t.Fatalf("os.ReadFile(request.example.json) error = %v", err)
	}
	request, err := ParseRequest(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("ParseRequest(request.example.json) error = %v", err)
	}
	if request.Claim.CollectorKind != CollectorKind {
		t.Fatalf("claim collector_kind = %q, want %q", request.Claim.CollectorKind, CollectorKind)
	}
	if request.Claim.ComponentID != ComponentID {
		t.Fatalf("claim component_id = %q, want %q", request.Claim.ComponentID, ComponentID)
	}
	if !reflect.DeepEqual(request.Contract, Contract()) {
		t.Fatalf("contract = %+v, want %+v", request.Contract, Contract())
	}
	getenv := func(name string) string {
		switch name {
		case "JIRA_EMAIL":
			return "bot@example.invalid"
		case "JIRA_API_TOKEN":
			return "example-api-token"
		default:
			return ""
		}
	}
	settings, err := ParseSettings(request.Config, request.Claim.Scope.ID, getenv)
	if err != nil {
		t.Fatalf("ParseSettings(request.example.json config) error = %v", err)
	}
	target := settings.Target
	if target.ScopeID != request.Claim.Scope.ID {
		t.Fatalf("target scope_id = %q, want claim scope %q", target.ScopeID, request.Claim.Scope.ID)
	}
	if target.Email != "bot@example.invalid" || target.Token != "example-api-token" {
		t.Fatal("example request credentials did not resolve from the stub environment")
	}
	if target.BaseURL != "http://127.0.0.1:3100" {
		t.Fatalf("target base_url = %q, want the committed placeholder", target.BaseURL)
	}
}
