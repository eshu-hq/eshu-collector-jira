// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
	_ "time/tzdata"
)

const (
	jiraMyselfEndpoint         = "/rest/api/3/myself"
	jiraJQLTimeLayout          = "2006-01-02 15:04"
	jiraTimezoneFallbackBuffer = 15 * time.Hour
	jiraSprintSchemaCustom     = "com.pyxis.greenhopper.jira:gh-sprint"
	jiraEpicLinkSchemaCustom   = "com.pyxis.greenhopper.jira:gh-epic-link"
	defaultClassicEpicField    = "customfield_10014"
	defaultSprintField         = "customfield_10020"
)

type discoveredCustomFields struct {
	SprintFieldIDs   []string
	EpicLinkFieldIDs []string
}

type searchOptions struct {
	Location     *time.Location
	ClientFilter bool
	CustomFields discoveredCustomFields
}

func (c HTTPClient) resolveUserLocation(ctx context.Context) (*time.Location, bool) {
	var resp myselfResponse
	if err := c.doJSON(ctx, http.MethodGet, jiraMyselfEndpoint, nil, nil, &resp); err != nil {
		return time.UTC, false
	}
	tz := strings.TrimSpace(resp.TimeZone)
	if tz == "" {
		return time.UTC, false
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC, false
	}
	return loc, true
}

func discoverCustomFields(fields []FieldMetadata) discoveredCustomFields {
	var discovered discoveredCustomFields
	for _, field := range fields {
		id := strings.TrimSpace(field.ID)
		if id == "" {
			continue
		}
		custom := strings.TrimSpace(field.Schema.Custom)
		switch {
		case strings.EqualFold(custom, jiraSprintSchemaCustom):
			discovered.SprintFieldIDs = appendUniqueStrings(discovered.SprintFieldIDs, id)
		case strings.EqualFold(custom, jiraEpicLinkSchemaCustom):
			discovered.EpicLinkFieldIDs = appendUniqueStrings(discovered.EpicLinkFieldIDs, id)
		}
	}
	return discovered
}

func jiraSearchFields(custom discoveredCustomFields) []string {
	base := []string{
		"summary",
		"created",
		"updated",
		"resolutiondate",
		"issuetype",
		"status",
		"project",
		"assignee",
		"reporter",
		"priority",
		"resolution",
		"labels",
		"components",
		"fixVersions",
		"parent",
		"subtasks",
		"issuelinks",
		"sprint",
	}
	fields := appendUniqueStrings(base, custom.EpicLinkFieldIDs...)
	fields = appendUniqueStrings(fields, defaultClassicEpicField)
	fields = appendUniqueStrings(fields, custom.SprintFieldIDs...)
	fields = appendUniqueStrings(fields, defaultSprintField)
	return fields
}

func (c HTTPClient) searchIssues(
	ctx context.Context,
	target TargetConfig,
	window CollectionWindow,
	stats *CollectionStats,
) ([]Issue, bool, error) {
	return c.searchIssuesWithOptions(ctx, target, window, searchOptions{Location: time.UTC}, stats)
}

func (c HTTPClient) searchIssuesWithOptions(
	ctx context.Context,
	target TargetConfig,
	window CollectionWindow,
	opts searchOptions,
	stats *CollectionStats,
) ([]Issue, bool, error) {
	limit := normalizedLimit(target.IssueLimit, defaultIssueLimit, maxIssueLimit)
	issues := make([]Issue, 0, limit)
	nextPageToken := ""
	loc := opts.Location
	if loc == nil {
		loc = time.UTC
	}
	queryWindow := window
	if opts.ClientFilter {
		loc = time.UTC
		queryWindow = CollectionWindow{
			Since: window.Since.UTC().Add(-jiraTimezoneFallbackBuffer),
			Until: window.Until.UTC().Add(jiraTimezoneFallbackBuffer),
		}
	}
	jql := boundedJQLInLocation(target.JQL, queryWindow, loc)
	fields := jiraSearchFields(opts.CustomFields)
	for len(issues) < limit {
		body := searchRequest{
			JQL:           jql,
			MaxResults:    min(limit-len(issues), jiraSearchPageSize),
			Fields:        fields,
			NextPageToken: nextPageToken,
		}
		var response searchResponse
		if err := c.doJSON(ctx, http.MethodPost, jiraSearchEndpoint, nil, body, &response); err != nil {
			return nil, false, err
		}
		stats.SearchPages++
		droppedOnPage := false
		for _, raw := range response.Issues {
			if strings.TrimSpace(raw.ID) == "" || strings.TrimSpace(raw.Key) == "" {
				// An issue that cannot be named cannot be fetched or keyed;
				// stop before the changelog call would build a bogus path.
				return nil, false, InvalidEvidenceError{Reason: "search returned an issue without an id or key"}
			}
			updatedAt := parseJiraTime(raw.Fields.Updated)
			if opts.ClientFilter && !issueInWindow(updatedAt, window) {
				continue
			}
			if len(issues) >= limit {
				droppedOnPage = true
				break
			}
			parentKey, epicKey := extractParentAndEpic(raw.Fields, opts.CustomFields.EpicLinkFieldIDs)
			sprintName, sprintState := extractSprintFromFields(raw.Fields, opts.CustomFields.SprintFieldIDs)
			issues = append(issues, Issue{
				ID:          strings.TrimSpace(raw.ID),
				Key:         strings.TrimSpace(raw.Key),
				Summary:     scrubEmails(strings.TrimSpace(raw.Fields.Summary)),
				IssueType:   raw.Fields.IssueType,
				Status:      raw.Fields.Status,
				Project:     raw.Fields.Project,
				Assignee:    raw.Fields.Assignee,
				Reporter:    raw.Fields.Reporter,
				Priority:    strings.TrimSpace(raw.Fields.Priority.Name),
				Resolution:  strings.TrimSpace(raw.Fields.Resolution.Name),
				Labels:      scrubEmailsSlice(raw.Fields.Labels),
				Components:  extractReferenceNames(raw.Fields.Components),
				FixVersions: extractReferenceNames(raw.Fields.FixVersions),
				ParentKey:   parentKey,
				EpicKey:     epicKey,
				SprintName:  sprintName,
				SprintState: sprintState,
				SubtaskKeys: extractReferenceKeys(raw.Fields.Subtasks),
				IssueLinks:  extractIssueLinks(raw.Fields.IssueLinks),
				CreatedAt:   parseJiraTime(raw.Fields.Created),
				UpdatedAt:   updatedAt,
				ResolvedAt:  parseJiraTime(raw.Fields.ResolutionDate),
				Self:        sanitizeURL(raw.Self),
				BrowseURL:   c.browseURL(raw.Key),
			})
		}
		nextPageToken = strings.TrimSpace(response.NextPageToken)
		if len(issues) >= limit {
			// The cap, not the provider, ended the walk: truncated if items
			// were cut from this page or further pages exist.
			return issues, droppedOnPage || (nextPageToken != "" && !response.IsLast), nil
		}
		if response.IsLast || nextPageToken == "" || len(response.Issues) == 0 {
			break
		}
	}
	return issues, false, nil
}

func issueInWindow(updatedAt time.Time, window CollectionWindow) bool {
	if updatedAt.IsZero() {
		return true
	}
	if !window.Since.IsZero() && updatedAt.Before(window.Since) {
		return false
	}
	if !window.Until.IsZero() && updatedAt.After(window.Until) {
		return false
	}
	return true
}

func boundedJQL(raw string, window CollectionWindow) string {
	return boundedJQLInLocation(raw, window, time.UTC)
}

func boundedJQLInLocation(raw string, window CollectionWindow, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	base, order := splitJQLOrder(raw)
	since := window.Since.In(loc).Format(jiraJQLTimeLayout)
	until := window.Until.In(loc).Format(jiraJQLTimeLayout)
	windowClause := fmt.Sprintf(`updated >= "%s" AND updated <= "%s"`, since, until)
	if order == "" {
		order = "ORDER BY updated ASC"
	}
	if base == "" {
		return windowClause + " " + order
	}
	return fmt.Sprintf("(%s) AND %s %s", base, windowClause, order)
}

// splitJQLOrder separates a JQL query into its filter and its trailing ORDER
// BY clause, either of which may be empty.
func splitJQLOrder(raw string) (base string, order string) {
	base = strings.TrimSpace(raw)
	lower := strings.ToLower(base)
	if strings.HasPrefix(lower, "order by ") {
		return "", base
	}
	if idx := strings.LastIndex(lower, " order by "); idx >= 0 {
		return strings.TrimSpace(base[:idx]), strings.TrimSpace(base[idx:])
	}
	return base, ""
}
