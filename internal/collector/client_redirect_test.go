// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

func TestHTTPClientBlocksRedirectsAndClassifiesTerminal(t *testing.T) {
	t.Parallel()

	for _, status := range []int{
		http.StatusMovedPermanently,
		http.StatusFound,
		http.StatusSeeOther,
		http.StatusTemporaryRedirect,
		http.StatusPermanentRedirect,
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()

			var targetHits atomic.Int64
			targetServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				targetHits.Add(1)
				writeJSON(w, http.StatusOK, `{"issues":[],"isLast":true}`)
			}))
			t.Cleanup(targetServer.Close)

			redirectServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, targetServer.URL+r.URL.RequestURI(), status)
			}))
			t.Cleanup(redirectServer.Close)

			client, err := NewHTTPClient(HTTPClientConfig{
				BaseURL: redirectServer.URL,
				Email:   "bot@fixture.invalid",
				Token:   testToken,
				Client:  nil,
			})
			if err != nil {
				t.Fatalf("NewHTTPClient() error = %v", err)
			}

			var stats CollectionStats
			_, _, err = client.searchIssues(t.Context(), TargetConfig{JQL: "project = X", IssueLimit: 5}, testWindow(), &stats)
			if targetHits.Load() != 0 {
				t.Fatalf("redirect target received %d requests, want 0", targetHits.Load())
			}
			if err == nil {
				t.Fatalf("searchIssues() error = nil for HTTP %d redirect, want terminal failure", status)
			}

			var jiraErr JiraError
			if !errors.As(err, &jiraErr) {
				t.Fatalf("error %T is not a JiraError: %v", err, err)
			}
			if jiraErr.StatusCode != status {
				t.Fatalf("JiraError.StatusCode = %d, want %d", jiraErr.StatusCode, status)
			}

			failure := classifyFailure(err)
			if !failure.Terminal || failure.Class != FailureTerminal || failure.HTTPStatus != status {
				t.Fatalf("classifyFailure() = %+v, want terminal=%v class=%q status=%d", failure, true, FailureTerminal, status)
			}
		})
	}
}

func TestHandlerFailsTerminalOnRedirectWithoutFollowing(t *testing.T) {
	t.Parallel()

	var targetHits atomic.Int64
	targetServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		writeJSON(w, http.StatusOK, `{"values":[],"isLast":true}`)
	}))
	t.Cleanup(targetServer.Close)

	redirectServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetServer.URL+r.URL.RequestURI(), http.StatusFound)
	}))
	t.Cleanup(redirectServer.Close)

	scenario := loadScenario(t, "basic")
	scenario.Config["base_url"] = redirectServer.URL
	handler := Handler{Getenv: scenario.getenv, Now: testObservedAt}
	result := handler.Handle(t.Context(), scenario.requestFor())

	if targetHits.Load() != 0 {
		t.Fatalf("redirect target received %d requests, want 0", targetHits.Load())
	}
	if result.State != sdk.ResultTerminal {
		t.Fatalf("State = %q (%+v), want %q", result.State, result.Statuses, sdk.ResultTerminal)
	}
	if len(result.Facts) != 0 {
		t.Fatalf("redirect failure carries %d facts, want 0", len(result.Facts))
	}
	if len(result.Statuses) != 1 || result.Statuses[0].Class != sdk.StatusFailure || result.Statuses[0].FailureClass != FailureTerminal {
		t.Fatalf("Statuses = %+v, want single failure status with class %q", result.Statuses, FailureTerminal)
	}
	mustValidate(t, result)
}
