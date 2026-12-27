// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// probeTransport answers the probe's two requests and records them.
type probeTransport struct {
	myself       replayResult
	search       replayResult
	searchBodies []searchRequest
	paths        []string
}

func (p *probeTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	p.paths = append(p.paths, request.Method+" "+request.URL.Path)
	entry := p.search
	if strings.HasSuffix(request.URL.Path, "/myself") {
		entry = p.myself
	} else {
		var body searchRequest
		raw, _ := io.ReadAll(request.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			return nil, err
		}
		p.searchBodies = append(p.searchBodies, body)
	}
	return &http.Response{
		StatusCode: entry.Status,
		Status:     http.StatusText(entry.Status),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(entry.Body)),
		Request:    request,
	}, nil
}

func newProbeClient(t *testing.T, transport *probeTransport) HTTPClient {
	t.Helper()
	client, err := NewHTTPClient(HTTPClientConfig{
		BaseURL: "https://jira.fixture.invalid", Email: "bot@fixture.invalid", Token: "tok",
		Client: &http.Client{Transport: transport},
	})
	if err != nil {
		t.Fatalf("NewHTTPClient() error = %v", err)
	}
	return client
}

func okBody(body string) replayResult { return replayResult{Status: 200, Body: json.RawMessage(body)} }

func TestProbeUpdatedSinceBuildsMinuteResolutionJQLInTheUserZone(t *testing.T) {
	t.Parallel()

	since := time.Date(2026, 10, 1, 11, 58, 59, 0, time.UTC) // seconds must not reach the JQL
	cases := map[string]struct {
		jql  string
		zone string
		want string
	}{
		"utc": {
			jql: "project = ESHU", zone: "UTC",
			want: `(project = ESHU) AND updated >= "2026-10-01 11:58"`,
		},
		"order by dropped": {
			jql: "project = ESHU ORDER BY created DESC", zone: "UTC",
			want: `(project = ESHU) AND updated >= "2026-10-01 11:58"`,
		},
		"only order by": {
			jql: "ORDER BY created DESC", zone: "UTC",
			want: `updated >= "2026-10-01 11:58"`,
		},
		"user zone": {
			jql: "project = ESHU", zone: "Asia/Tokyo",
			want: `(project = ESHU) AND updated >= "2026-10-01 20:58"`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			transport := &probeTransport{
				myself: okBody(`{"timeZone":"` + tc.zone + `"}`),
				search: okBody(`{"issues":[],"isLast":true}`),
			}
			updated, err := newProbeClient(t, transport).ProbeUpdatedSince(t.Context(), TargetConfig{JQL: tc.jql}, since)
			if err != nil || updated {
				t.Fatalf("updated=%v err=%v, want false and no error for an empty page", updated, err)
			}
			if len(transport.searchBodies) != 1 {
				t.Fatalf("search calls = %d, want 1", len(transport.searchBodies))
			}
			body := transport.searchBodies[0]
			if body.JQL != tc.want || body.MaxResults != 1 || body.NextPageToken != "" {
				t.Fatalf("search = %+v, want jql %q with maxResults 1", body, tc.want)
			}
			if strings.Join(body.Fields, ",") != "updated" {
				t.Fatalf("fields = %v, want only updated", body.Fields)
			}
		})
	}
}

func TestProbeUpdatedSinceWidensTheQueryWhenTheZoneIsUnknown(t *testing.T) {
	t.Parallel()

	for name, myself := range map[string]replayResult{
		"forbidden":  {Status: 403, Body: json.RawMessage(`{}`)},
		"no zone":    okBody(`{"timeZone":""}`),
		"bad zone":   okBody(`{"timeZone":"Not/AZone"}`),
		"server err": {Status: 500, Body: json.RawMessage(`{}`)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			transport := &probeTransport{myself: myself, search: okBody(`{"issues":[],"isLast":true}`)}
			since := time.Date(2026, 10, 1, 11, 58, 0, 0, time.UTC)
			if _, err := newProbeClient(t, transport).ProbeUpdatedSince(t.Context(), TargetConfig{JQL: "project = ESHU"}, since); err != nil {
				t.Fatalf("ProbeUpdatedSince() error = %v", err)
			}
			// 15h earlier than the watermark, read as UTC: a superset in any zone.
			if want := `(project = ESHU) AND updated >= "2026-09-30 20:58"`; transport.searchBodies[0].JQL != want {
				t.Fatalf("jql = %q, want %q", transport.searchBodies[0].JQL, want)
			}
		})
	}
}

func TestProbeUpdatedSinceAnswers(t *testing.T) {
	t.Parallel()

	utc := okBody(`{"timeZone":"UTC"}`)
	cases := map[string]struct {
		search      replayResult
		wantUpdated bool
		wantErr     bool
	}{
		"one issue":          {search: okBody(`{"issues":[{"id":"1","key":"A-1","fields":{}}],"isLast":false,"nextPageToken":"x"}`), wantUpdated: true},
		"empty last page":    {search: okBody(`{"issues":[],"isLast":true}`)},
		"empty page no flag": {search: okBody(`{"issues":[]}`)},
		"empty page, more":   {search: okBody(`{"issues":[],"isLast":false,"nextPageToken":"x"}`), wantErr: true},
		"invalid jql 400":    {search: replayResult{Status: 400, Body: json.RawMessage(`{"errorMessages":["bad jql"]}`)}, wantErr: true},
		"gone 410":           {search: replayResult{Status: 410, Body: json.RawMessage(`{}`)}, wantErr: true},
		"unauthorized":       {search: replayResult{Status: 401, Body: json.RawMessage(`{}`)}, wantErr: true},
		"rate limited":       {search: replayResult{Status: 429, Body: json.RawMessage(`{}`)}, wantErr: true},
		"malformed":          {search: okBody(`not json`), wantErr: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			transport := &probeTransport{myself: utc, search: tc.search}
			updated, err := newProbeClient(t, transport).ProbeUpdatedSince(t.Context(), TargetConfig{JQL: "project = ESHU"}, time.Now())
			if (err != nil) != tc.wantErr || updated != tc.wantUpdated {
				t.Fatalf("updated=%v err=%v, want updated=%v err=%v", updated, err, tc.wantUpdated, tc.wantErr)
			}
			if got := strings.Join(transport.paths, ","); got != "GET /rest/api/3/myself,POST /rest/api/3/search/jql" {
				t.Fatalf("calls = %s, want one /myself and one search, nothing else", got)
			}
		})
	}
}

func TestProbeUpdatedSinceStopsOnACanceledContext(t *testing.T) {
	t.Parallel()

	canceled, stop := context.WithCancel(t.Context())
	stop()
	transport := &probeTransport{myself: okBody(`{"timeZone":"UTC"}`), search: okBody(`{"issues":[],"isLast":true}`)}
	// The replay-style transport above ignores the context, so the probe must
	// check it itself before trusting an empty answer.
	_, err := newProbeClient(t, transport).ProbeUpdatedSince(canceled, TargetConfig{JQL: "project = ESHU"}, time.Now())
	if err == nil || !errors.Is(err, canceled.Err()) {
		t.Fatalf("err = %v, want the context error", err)
	}
	if len(transport.searchBodies) != 0 {
		t.Fatal("probe issued the search after the context ended")
	}
}

func TestSplitJQLOrder(t *testing.T) {
	t.Parallel()

	cases := map[string][2]string{
		"":                                  {"", ""},
		"project = A":                       {"project = A", ""},
		"project = A order by updated desc": {"project = A", "order by updated desc"},
		"ORDER BY updated":                  {"", "ORDER BY updated"},
		"  project = A  ":                   {"project = A", ""},
	}
	for raw, want := range cases {
		base, order := splitJQLOrder(raw)
		if base != want[0] || order != want[1] {
			t.Errorf("splitJQLOrder(%q) = (%q, %q), want (%q, %q)", raw, base, order, want[0], want[1])
		}
	}
}
