// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// TestParseRequestDecodeErrorKeepsCauseWithoutQuotingInput proves a decode
// failure stays redacted in its message while errors.As still reaches the
// decoder's typed error.
func TestParseRequestDecodeErrorKeepsCauseWithoutQuotingInput(t *testing.T) {
	t.Parallel()

	_, err := ParseRequest(strings.NewReader(`{"protocol_version": }`))
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) {
		t.Fatalf("errors.As(%v, *json.SyntaxError) = false, want the decoder cause", err)
	}
	if err.Error() != "decode request: malformed JSON" {
		t.Fatalf("error = %q, want the redacted decode reason", err)
	}
}

// TestParseSettingsDecodeErrorKeepsCause proves a malformed activation config
// is a ConfigError that unwraps to the decoder error without quoting input.
func TestParseSettingsDecodeErrorKeepsCause(t *testing.T) {
	t.Parallel()

	_, err := ParseSettings(map[string]any{"limits": "oops"}, "scope", func(string) string { return "" })
	var cfgErr ConfigError
	if !errors.As(err, &cfgErr) {
		t.Fatalf("errors.As(%v, ConfigError) = false", err)
	}
	var typeErr *json.UnmarshalTypeError
	if !errors.As(err, &typeErr) {
		t.Fatalf("errors.As(%v, *json.UnmarshalTypeError) = false, want the decoder cause", err)
	}
	if !strings.HasPrefix(err.Error(), "decode jira collector config: ") {
		t.Fatalf("error = %q, want the decode prefix", err)
	}
}

// TestConfigErrorfWrapsCause proves a %w operand stays reachable through the
// ConfigError and that a plain message has no cause.
func TestConfigErrorfWrapsCause(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("sentinel")
	err := configErrorf("target: %w", sentinel)
	if !errors.Is(err, sentinel) {
		t.Fatalf("errors.Is(%v, sentinel) = false", err)
	}
	if err.Error() != "target: sentinel" {
		t.Fatalf("message = %q", err)
	}
	if errors.Unwrap(configErrorf("plain")) != nil {
		t.Fatal("a ConfigError without %w must have no cause")
	}
}
