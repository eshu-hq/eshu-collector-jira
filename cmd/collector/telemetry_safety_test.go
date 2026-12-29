// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	sdkotel "github.com/eshu-hq/eshu-sdk/otel"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	collector "github.com/eshu-hq/eshu-collector-jira/internal/collector"
)

func TestRunClaimTelemetryErrorsLogBoundedWarnWithoutRawErrorEcho(t *testing.T) {
	t.Parallel()

	const rawSecretErr = "RAW_ERR_https://user:supersecret@otlp.internal:4317/v1/traces"
	server := fakeJira(t)

	t.Run("bootstrap failure degrades gracefully without echoing error", func(t *testing.T) {
		t.Parallel()
		req := requestJSONWithOptions(t, server.URL, nil, nil)
		var stdout, stderr bytes.Buffer
		err := runClaimWithOptions(context.Background(), nil, strings.NewReader(req), &stdout, &stderr, getenv, claimOptions{
			now:                    time.Now,
			disableGlobalProviders: true,
			bootstrap: func(context.Context, sdkotel.CollectorConfig, sdk.Request) (context.Context, *sdkotel.CollectorRuntime, error) {
				return context.Background(), nil, errors.New(rawSecretErr)
			},
		})
		if err != nil {
			t.Fatalf("bootstrap failure should degrade gracefully, got error = %v", err)
		}
		out := decodeWireResult(t, stdout.Bytes())
		if out.State != sdk.ResultComplete || len(out.Facts) == 0 {
			t.Fatalf("claim should still succeed on bootstrap failure: %+v", out.Result)
		}
		if strings.Contains(stderr.String(), rawSecretErr) || strings.Contains(stdout.String(), rawSecretErr) {
			t.Fatalf("raw bootstrap error leaked:\nstderr=%s", stderr.String())
		}
		if !strings.Contains(stderr.String(), `"reason":"otel_bootstrap_failed"`) {
			t.Fatalf("stderr missing bounded reason:\n%s", stderr.String())
		}
	})

	t.Run("collect and shutdown errors log bounded warn without echoing error", func(t *testing.T) {
		t.Parallel()
		req := requestJSONWithOptions(t, server.URL, nil, nil)
		var stdout, stderr bytes.Buffer
		err := runClaimWithOptions(context.Background(), nil, strings.NewReader(req), &stdout, &stderr, getenv, claimOptions{
			now:                    time.Now,
			disableGlobalProviders: true,
			wrapRuntime: func(rt *sdkotel.CollectorRuntime) telemetryRuntime {
				return &spyingRuntime{
					inner:             rt,
					injectCollectErr:  errors.New(rawSecretErr),
					injectShutdownErr: errors.New(rawSecretErr),
				}
			},
		})
		if err != nil {
			t.Fatalf("runClaimWithOptions() error = %v", err)
		}
		out := decodeWireResult(t, stdout.Bytes())
		if out.State != sdk.ResultComplete || out.Telemetry != nil {
			t.Fatalf("expected complete result with nil telemetry on collect failure: %+v", out.Result)
		}
		if strings.Contains(stderr.String(), rawSecretErr) || strings.Contains(stdout.String(), rawSecretErr) {
			t.Fatalf("raw collect/shutdown error leaked:\nstderr=%s", stderr.String())
		}
		if !strings.Contains(stderr.String(), `"reason":"collect_failed"`) || !strings.Contains(stderr.String(), `"reason":"shutdown_failed"`) {
			t.Fatalf("stderr missing bounded warn reasons:\n%s", stderr.String())
		}
	})
}

func TestRunClaimHostileInputsAndPrivacyCanariesNeverLeakAcrossLogsMetricsSpans(t *testing.T) {
	t.Parallel()

	t.Run("hostile protocol flags and args never echo", func(t *testing.T) {
		t.Parallel()
		const hostileSecret = "HOSTILE_CANARY_TOKEN_98765"
		cases := map[string]struct {
			args  []string
			stdin string
		}{
			"hostile protocol":       {nil, `{"protocol_version":"` + hostileSecret + `"}`},
			"hostile flag":           {[]string{"--" + hostileSecret}, `{}`},
			"hostile positional arg": {[]string{hostileSecret}, `{}`},
			"hostile traceparent": {nil, func() string {
				return requestJSONWithOptions(t, "http://127.0.0.1:1", &sdk.TraceContext{Traceparent: hostileSecret}, nil)
			}()},
			"hostile collector kind": {nil, func() string {
				c := claim()
				c.CollectorKind = hostileSecret
				raw, _ := json.Marshal(collector.Request{
					ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
					Claim:           c,
					Contract:        collector.Contract(),
				})
				return string(raw)
			}()},
		}
		for name, tc := range cases {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				var stdout, stderr bytes.Buffer
				err := run(context.Background(), tc.args, strings.NewReader(tc.stdin), &stdout, &stderr, getenv)
				if err == nil {
					t.Fatal("expected rejection error")
				}
				for _, surface := range []string{err.Error(), stdout.String(), stderr.String()} {
					if strings.Contains(surface, hostileSecret) {
						t.Fatalf("surface leaked hostile canary %q: %s", hostileSecret, surface)
					}
				}
			})
		}
	})

	t.Run("secret email project key issue key and issue body never enter logs metrics or spans", func(t *testing.T) {
		t.Parallel()
		const (
			canaryProject = "SECRETPROJ"
			canaryIssue   = "SECRETPROJ-42"
			canaryEmail   = "canary.person@secret-corp.invalid"
			canarySummary = "CANARY_SUMMARY_SECRET_TEXT"
			canaryBody    = "CANARY_ISSUE_BODY_TEXT_777"
			canaryToken   = "CANARY_API_TOKEN_55555"
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.URL.Path == "/rest/api/3/search/jql":
				_, _ = io.WriteString(w, `{"issues":[{"id":"42001","key":"`+canaryIssue+`","fields":{"summary":"`+canarySummary+`","description":"`+canaryBody+`","assignee":{"accountId":"acct-canary","displayName":"Canary User","emailAddress":"`+canaryEmail+`"},"status":{"id":"3","name":"In Progress"},"project":{"id":"10000","key":"`+canaryProject+`","name":"Secret Project"}}}],"isLast":true}`)
			case strings.HasSuffix(r.URL.Path, "/changelog"):
				_, _ = io.WriteString(w, `{"values":[{"id":"1","author":{"accountId":"acct-canary","emailAddress":"`+canaryEmail+`"},"items":[{"field":"status","fromString":"To Do","toString":"In Progress"}]}]}`)
			case strings.HasSuffix(r.URL.Path, "/remotelink"):
				_, _ = io.WriteString(w, `[]`)
			case r.URL.Path == "/rest/api/3/issuetype/project":
				_, _ = io.WriteString(w, `[]`)
			default:
				_, _ = io.WriteString(w, `{"values":[],"isLast":true}`)
			}
		}))
		t.Cleanup(srv.Close)

		sr := tracetest.NewSpanRecorder()
		req := requestJSONWithOptions(t, srv.URL, &sdk.TraceContext{Traceparent: testTraceparent}, nil)
		var stdout, stderr bytes.Buffer
		env := func(key string) string {
			return map[string]string{"JIRA_TOKEN": canaryToken, "JIRA_EMAIL": canaryEmail}[key]
		}
		if err := runClaimWithOptions(context.Background(), nil, strings.NewReader(req), &stdout, &stderr, env, claimOptions{
			now:                    time.Now,
			disableGlobalProviders: true,
			spanProcessor:          sr,
		}); err != nil {
			t.Fatalf("runClaimWithOptions() error = %v", err)
		}

		out := decodeWireResult(t, stdout.Bytes())
		telJSON, err := json.Marshal(out.Telemetry)
		if err != nil {
			t.Fatal(err)
		}
		var spanDump strings.Builder
		for _, sp := range sr.Ended() {
			spanDump.WriteString(sp.Name())
			spanDump.WriteString(sp.Status().Description)
			for _, attr := range sp.Attributes() {
				spanDump.WriteString(string(attr.Key))
				spanDump.WriteString("=")
				spanDump.WriteString(attr.Value.String())
				spanDump.WriteByte(' ')
			}
		}

		// Never emit project keys, issue keys, user emails, summary/body text, or API tokens
		// in logs, metrics, or spans.
		telemetryCanaries := []string{canaryProject, canaryIssue, canaryEmail, canarySummary, canaryBody, canaryToken}
		for _, canary := range telemetryCanaries {
			if strings.Contains(stderr.String(), canary) {
				t.Errorf("stderr logs leaked canary %q: %s", canary, stderr.String())
			}
			if strings.Contains(string(telJSON), canary) {
				t.Errorf("Result.Telemetry leaked canary %q: %s", canary, string(telJSON))
			}
			if strings.Contains(spanDump.String(), canary) {
				t.Errorf("spans leaked canary %q: %s", canary, spanDump.String())
			}
		}
		// Secrets, emails, and issue body must never appear on stdout either.
		for _, stdoutCanary := range []string{canaryEmail, canaryBody, canaryToken} {
			if strings.Contains(stdout.String(), stdoutCanary) {
				t.Errorf("stdout leaked canary %q", stdoutCanary)
			}
		}
	})
}
