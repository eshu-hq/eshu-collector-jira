// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-sdk/collector/transport"
)

const (
	defaultHTTPTimeout = 30 * time.Second
	// maxResponseBytes caps one decoded Jira response body. A body past the
	// cap fails the request with transport.ErrResponseTooLarge instead of
	// being decoded; the shared transport reads unbounded when it is zero.
	maxResponseBytes       int64 = 32 << 20
	defaultIssueLimit            = 50
	defaultChangelogLimit        = 50
	defaultRemoteLinkLimit       = 50
	defaultMetadataLimit         = 100
	maxIssueLimit                = 5000
	maxChangelogLimit            = 1000
	maxRemoteLinkLimit           = 1000
	maxMetadataLimit             = 2000
	jiraSearchPageSize           = 100
	jiraChangelogPageSize        = 100
	jiraMetadataPageSize         = 100
	// maxChangelogPages bounds the changelog walk for one issue. A page can
	// carry entries with no items, so the item limit alone would not stop a
	// provider that keeps advertising more pages.
	maxChangelogPages       = 100
	maxJiraErrorBodyBytes   = 4096
	jiraTimeLayout          = "2006-01-02T15:04:05.000-0700"
	jiraSearchEndpoint      = "/rest/api/3/search/jql"
	jiraIssueEndpointPrefix = "/rest/api/3/issue"
)

// HTTPClientConfig configures the bounded Jira Cloud REST client.
type HTTPClientConfig struct {
	BaseURL string
	Email   string
	Token   string
	// Client overrides the default HTTP client. When nil, NewHTTPClient uses
	// transport.NoRedirectHTTPClient(defaultHTTPTimeout), which refuses HTTP
	// redirects so a provider cannot redirect requests to another host. Callers
	// that pass a non-nil Client own its redirect policy.
	Client *http.Client
	// OnRequest optionally observes bounded Jira API request completions
	// (closed operation token, error, and wall duration) for metrics.
	OnRequest func(ctx context.Context, operation string, err error, duration time.Duration)
}

// HTTPClient reads Jira work-item evidence through bounded REST API calls.
type HTTPClient struct {
	baseURL    *url.URL
	email      string
	token      string
	httpClient *http.Client
	onRequest  func(ctx context.Context, operation string, err error, duration time.Duration)
}

// NewHTTPClient builds a Jira Cloud REST client. It validates only local
// configuration; credentials are not checked until requests are made.
func NewHTTPClient(config HTTPClientConfig) (HTTPClient, error) {
	base, err := transport.ParseBaseURL("jira", config.BaseURL)
	if err != nil {
		return HTTPClient{}, err
	}
	// Credentials travel in the Authorization header, so cleartext HTTP is
	// allowed only to a loopback host (a local test double or a sidecar proxy).
	if base.Scheme == "http" && !isLoopbackHost(base.Hostname()) {
		return HTTPClient{}, configErrorf("jira base_url must use https unless the host is loopback")
	}
	if strings.TrimSpace(config.Token) == "" {
		return HTTPClient{}, fmt.Errorf("jira token is required")
	}
	client := config.Client
	if client == nil {
		client = transport.NoRedirectHTTPClient(defaultHTTPTimeout)
	}
	return HTTPClient{
		baseURL:    base,
		email:      strings.TrimSpace(config.Email),
		token:      strings.TrimSpace(config.Token),
		httpClient: client,
		onRequest:  config.OnRequest,
	}, nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// CollectWorkItemEvidence fetches changed Jira issues plus changelogs and
// remote links through bounded Jira REST endpoints.
func (c HTTPClient) CollectWorkItemEvidence(
	ctx context.Context,
	target TargetConfig,
	window CollectionWindow,
) (CollectionResult, error) {
	issueLimit := normalizedLimit(target.IssueLimit, defaultIssueLimit, maxIssueLimit)
	metadataLimit := normalizedLimit(target.MetadataLimit, defaultMetadataLimit, maxMetadataLimit)
	result := CollectionResult{
		ObservedAt: window.Until.UTC(),
		IssueLimit: issueLimit,
	}
	if result.ObservedAt.IsZero() {
		result.ObservedAt = time.Now().UTC()
	}
	if err := c.collectFields(ctx, metadataLimit, &result); err != nil {
		result.Stats.PartialFailures++
		return CollectionResult{}, PartialCollectionError{
			Stage: "metadata",
			Stats: result.Stats,
			Cause: err,
		}
	}
	customFields := discoverCustomFields(result.Fields)
	userLoc, resolvedTZ := c.resolveUserLocation(ctx)
	issues, searchTruncated, err := c.searchIssuesWithOptions(ctx, target, window, searchOptions{
		Location:     userLoc,
		ClientFilter: !resolvedTZ,
		CustomFields: customFields,
	}, &result.Stats)
	if err != nil {
		return CollectionResult{}, err
	}
	result.Issues = issues
	result.Transitions = make(map[string][]Transition, len(issues))
	result.ExternalLinks = make(map[string][]ExternalLink, len(issues))
	result.Stats.IssuesEmitted = len(issues)
	result.SearchTruncated = searchTruncated
	if searchTruncated {
		recordTruncationWarning(&result, "issue", "", len(issues), issueLimit)
	}
	if err := c.collectRemainingMetadata(ctx, target, &result); err != nil {
		result.Stats.PartialFailures++
		return CollectionResult{}, PartialCollectionError{
			Stage: "metadata",
			Stats: result.Stats,
			Cause: err,
		}
	}
	changelogLimit := normalizedLimit(target.ChangelogLimit, defaultChangelogLimit, maxChangelogLimit)
	remoteLinkLimit := normalizedLimit(target.RemoteLinkLimit, defaultRemoteLinkLimit, maxRemoteLinkLimit)
	devStatusEnabled := !target.DisableDevStatus
	for _, issue := range issues {
		transitions, changelogTruncated, err := c.issueChangelog(ctx, issue, changelogLimit, &result.Stats)
		if err != nil {
			result.Stats.PartialFailures++
			return CollectionResult{}, PartialCollectionError{
				Stage: "changelog",
				Stats: result.Stats,
				Cause: err,
			}
		}
		if changelogTruncated {
			recordTruncationWarning(&result, "changelog", issue.ID, len(transitions), changelogLimit)
		}
		if len(transitions) > 0 {
			result.Transitions[issue.ID] = transitions
			result.Stats.ChangelogEventsEmitted += len(transitions)
		}
		links, remoteTruncated, err := c.issueRemoteLinks(ctx, issue, remoteLinkLimit, &result.Stats)
		if err != nil {
			result.Stats.PartialFailures++
			return CollectionResult{}, PartialCollectionError{
				Stage: "remote_links",
				Stats: result.Stats,
				Cause: err,
			}
		}
		if remoteTruncated {
			recordTruncationWarning(&result, "remote_link", issue.ID, len(links), remoteLinkLimit)
		}
		if len(links) > 0 {
			result.ExternalLinks[issue.ID] = append(result.ExternalLinks[issue.ID], links...)
			result.Stats.RemoteLinksEmitted += len(links)
		}
		if devStatusEnabled {
			devLinks, disableDev, err := c.issueDevStatus(ctx, issue, target.DevStatusApplicationType, remoteLinkLimit, &result)
			if err != nil {
				result.Stats.PartialFailures++
				return CollectionResult{}, PartialCollectionError{
					Stage: "dev_status",
					Stats: result.Stats,
					Cause: err,
				}
			}
			if disableDev {
				devStatusEnabled = false
			}
			if len(devLinks) > 0 {
				result.ExternalLinks[issue.ID] = append(result.ExternalLinks[issue.ID], devLinks...)
				result.Stats.DevStatusLinksEmitted += len(devLinks)
			}
		}
	}
	return result, nil
}

func (c HTTPClient) issueChangelog(ctx context.Context, issue Issue, limit int, stats *CollectionStats) ([]Transition, bool, error) {
	endpoint := path.Join(jiraIssueEndpointPrefix, issue.Key, "changelog")
	transitions := make([]Transition, 0, min(limit, jiraChangelogPageSize))
	startAt := 0
	for pages := 0; len(transitions) < limit && pages < maxChangelogPages; pages++ {
		query := url.Values{}
		query.Set("maxResults", fmt.Sprintf("%d", min(limit-len(transitions), jiraChangelogPageSize)))
		query.Set("startAt", fmt.Sprintf("%d", startAt))
		var response changelogResponse
		if err := c.doJSON(ctx, http.MethodGet, endpoint, query, nil, &response); err != nil {
			return nil, false, err
		}
		stats.ChangelogPages++
		droppedOnPage := false
		for _, entry := range response.Values {
			fieldCounts := make(map[string]int, len(entry.Items))
			for _, item := range entry.Items {
				if len(transitions) >= limit {
					droppedOnPage = true
					break
				}
				field := strings.TrimSpace(item.Field)
				idx := fieldCounts[field]
				fieldCounts[field] = idx + 1
				from, to, redacted := changelogValues(item)
				transitions = append(transitions, Transition{
					ID:             strings.TrimSpace(entry.ID),
					IssueID:        strings.TrimSpace(issue.ID),
					IssueKey:       strings.TrimSpace(issue.Key),
					Field:          field,
					ItemIndex:      idx,
					From:           from,
					To:             to,
					Author:         entry.Author,
					CreatedAt:      parseJiraTime(entry.CreatedAt),
					ValueRedacted:  redacted,
					AuthorRedacted: referencePresent(entry.Author),
				})
			}
			if droppedOnPage {
				break
			}
		}
		hasMore := changelogHasMore(response)
		if len(transitions) >= limit {
			return transitions, droppedOnPage || hasMore, nil
		}
		if !hasMore {
			break
		}
		if pages+1 >= maxChangelogPages {
			return transitions, true, nil
		}
		pageSize := response.MaxResults
		if pageSize <= 0 {
			pageSize = len(response.Values)
		}
		startAt = response.StartAt + pageSize
	}
	return transitions, false, nil
}

func (c HTTPClient) issueRemoteLinks(ctx context.Context, issue Issue, limit int, stats *CollectionStats) ([]ExternalLink, bool, error) {
	endpoint := path.Join(jiraIssueEndpointPrefix, issue.Key, "remotelink")
	var response []remoteLinkResponse
	if err := c.doJSON(ctx, http.MethodGet, endpoint, nil, nil, &response); err != nil {
		return nil, false, err
	}
	stats.RemoteLinkPages++
	truncated := false
	links := make([]ExternalLink, 0, min(len(response), limit))
	seen := make(map[string]struct{}, len(response))
	for _, raw := range response {
		id := anyString(raw.ID)
		rawURL := strings.TrimSpace(raw.Object.URL)
		sanitizedURL, urlRedacted := sanitizeURLWithRedaction(rawURL)
		fingerprint := urlFingerprint(sanitizedURL)
		key := firstNonBlank(id, raw.GlobalID, fingerprint)
		if key == "" {
			stats.RemoteLinksRejected++
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		if len(links) >= limit {
			truncated = true
			break
		}
		raw.Object.URL = sanitizedURL
		raw.Object.Title = scrubEmails(strings.TrimSpace(raw.Object.Title))
		supportState := remoteLinkProviderSupportState(raw.Application, raw.Object.URL)
		if supportState == "unsupported_provider" {
			stats.UnsupportedProviderLinks++
		}
		links = append(links, ExternalLink{
			ID:                   id,
			IssueID:              strings.TrimSpace(issue.ID),
			IssueKey:             strings.TrimSpace(issue.Key),
			GlobalID:             strings.TrimSpace(raw.GlobalID),
			Application:          raw.Application,
			Relationship:         strings.TrimSpace(raw.Relationship),
			Object:               raw.Object,
			URLFingerprint:       fingerprint,
			URLRedacted:          urlRedacted,
			ProviderSupportState: supportState,
			LinkSource:           "remote_link",
		})
	}
	return links, truncated, nil
}

func (c HTTPClient) doJSON(
	ctx context.Context,
	method string,
	endpoint string,
	query url.Values,
	body any,
	out any,
) error {
	return c.doJSONWithOperation(ctx, method, endpoint, jiraOperationForEndpoint(endpoint), query, body, out)
}

func (c HTTPClient) doJSONWithOperation(
	ctx context.Context,
	method string,
	endpoint string,
	operation string,
	query url.Values,
	body any,
	out any,
) error {
	started := time.Now()
	err := transport.DoJSON(ctx, transport.JSONRequest{
		Provider:         "jira",
		Method:           method,
		BaseURL:          c.baseURL,
		Endpoint:         endpoint,
		Operation:        operation,
		Query:            query,
		Body:             body,
		Out:              out,
		Client:           c.httpClient,
		MaxResponseBytes: maxResponseBytes,
		Headers:          c.setAuth,
		StatusError: func(response *http.Response) error {
			return jiraStatusErrorWithOperation(response, operation)
		},
	})
	if c.onRequest != nil {
		c.onRequest(ctx, operation, err, time.Since(started))
	}
	return err
}

func (c HTTPClient) setAuth(request *http.Request) {
	if c.email != "" {
		encoded := base64.StdEncoding.EncodeToString([]byte(c.email + ":" + c.token))
		request.Header.Set("Authorization", "Basic "+encoded)
		return
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
}

func (c HTTPClient) browseURL(issueKey string) string {
	if strings.TrimSpace(issueKey) == "" {
		return ""
	}
	browse := *c.baseURL
	browse.User = nil
	browse.Path = path.Join(c.baseURL.Path, "browse", strings.TrimSpace(issueKey))
	browse.RawQuery = ""
	browse.Fragment = ""
	return browse.String()
}

func jiraStatusError(response *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(response.Body, maxJiraErrorBodyBytes))
	message := response.Status
	var decoded jiraErrorResponse
	if err := json.Unmarshal(body, &decoded); err == nil && len(decoded.ErrorMessages) > 0 {
		message = strings.Join(decoded.ErrorMessages, "; ")
	}
	if response.StatusCode == http.StatusGone {
		return fmt.Errorf("%w: %s", ErrArchivedIssue, message)
	}
	return JiraError{
		Provider:        "jira",
		StatusCode:      response.StatusCode,
		Message:         message,
		RetryAfter:      transport.ParseRetryAfterHeader(response.Header.Get("Retry-After")),
		RateLimitReason: strings.TrimSpace(response.Header.Get("RateLimit-Reason")),
	}
}

func parseJiraTime(raw string) time.Time {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}
	}
	for _, layout := range []string{jiraTimeLayout, time.RFC3339Nano, time.RFC3339} {
		value, err := time.Parse(layout, trimmed)
		if err == nil {
			return value.UTC()
		}
	}
	return time.Time{}
}

func normalizedLimit(value int, fallback int, max int) int {
	if value <= 0 {
		return fallback
	}
	if value > max {
		return max
	}
	return value
}
