// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

const (
	jiraDevStatusSummaryEndpoint = "/rest/dev-status/latest/issue/summary"
	jiraDevStatusEndpoint        = "/rest/dev-status/latest/issue/detail"
)

type devStatusSummaryResponse struct {
	Summary devStatusSummary `json:"summary"`
}

type devStatusSummary struct {
	PullRequest devStatusSummarySection `json:"pullrequest"`
	Branch      devStatusSummarySection `json:"branch"`
	Repository  devStatusSummarySection `json:"repository"`
}

type devStatusSummarySection struct {
	ByInstanceType map[string]devStatusSummaryBucket `json:"byInstanceType"`
}

type devStatusSummaryBucket struct {
	Count int `json:"count"`
}

type devStatusTarget struct {
	DataType        string
	ApplicationType string
}

type devStatusResponse struct {
	Detail []devStatusDetail `json:"detail"`
}

type devStatusDetail struct {
	Instance     devStatusInstance      `json:"_instance"`
	PullRequests []devStatusPullRequest `json:"pullRequests"`
	Branches     []devStatusBranch      `json:"branches"`
	Repositories []devStatusRepository  `json:"repositories"`
}

type devStatusInstance struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type devStatusPullRequest struct {
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	URL           string          `json:"url"`
	Status        string          `json:"status"`
	RepositoryURL string          `json:"repositoryUrl"`
	Source        devStatusBranch `json:"source"`
}

type devStatusBranch struct {
	Name       string               `json:"name"`
	Branch     string               `json:"branch"`
	URL        string               `json:"url"`
	Repository devStatusRepoSummary `json:"repository"`
}

type devStatusRepoSummary struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type devStatusRepository struct {
	Name    string            `json:"name"`
	URL     string            `json:"url"`
	Commits []devStatusCommit `json:"commits"`
}

// devStatusCommit intentionally omits author, emailAddress, and commit message
// fields so personal emails and free-form commit text never enter facts.
type devStatusCommit struct {
	ID        string `json:"id"`
	DisplayID string `json:"displayId"`
	URL       string `json:"url"`
}

func (c HTTPClient) issueDevStatus(
	ctx context.Context,
	issue Issue,
	appType string,
	limit int,
	result *CollectionResult,
) ([]ExternalLink, bool, error) {
	targets, disableClaim, err := c.devStatusTargets(ctx, issue, appType, result)
	if err != nil || disableClaim || len(targets) == 0 {
		return nil, disableClaim, err
	}
	seen := make(map[string]struct{})
	seenWarnings := make(map[string]struct{})
	links := make([]ExternalLink, 0)
	truncated := false
	for _, target := range targets {
		if target.ApplicationType == "" {
			continue
		}
		query := url.Values{}
		query.Set("issueId", strings.TrimSpace(issue.ID))
		query.Set("applicationType", target.ApplicationType)
		query.Set("dataType", target.DataType)
		var response devStatusResponse
		if err := c.doJSON(ctx, http.MethodGet, jiraDevStatusEndpoint, query, nil, &response); err != nil {
			if warning, disable, degraded := devStatusWarningFromError(issue.ID, err); degraded {
				warnKey := warning.Reason + "\x00" + warning.ProviderID
				if _, dup := seenWarnings[warnKey]; !dup {
					seenWarnings[warnKey] = struct{}{}
					recordWarning(result, warning)
				}
				if disable {
					if truncated {
						recordTruncationWarning(result, "dev_status", issue.ID, len(links), limit)
					}
					return links, true, nil
				}
				continue
			}
			return nil, false, err
		}
		result.Stats.DevStatusPages++
		for _, detail := range response.Detail {
			app := LinkApplication{
				Name: strings.TrimSpace(detail.Instance.Name),
				Type: strings.TrimSpace(detail.Instance.Type),
			}
			for _, candidate := range devStatusLinksFromDetail(issue, app, detail) {
				if _, exists := seen[candidate.ID]; exists {
					continue
				}
				seen[candidate.ID] = struct{}{}
				if len(links) >= limit {
					truncated = true
					continue
				}
				links = append(links, candidate)
			}
		}
	}
	if truncated {
		recordTruncationWarning(result, "dev_status", issue.ID, len(links), limit)
	}
	return links, false, nil
}

func (c HTTPClient) devStatusTargets(
	ctx context.Context,
	issue Issue,
	appType string,
	result *CollectionResult,
) ([]devStatusTarget, bool, error) {
	if configured := strings.TrimSpace(appType); configured != "" {
		return []devStatusTarget{
			{DataType: "pullrequest", ApplicationType: configured},
			{DataType: "repository", ApplicationType: configured},
		}, false, nil
	}
	query := url.Values{}
	query.Set("issueId", strings.TrimSpace(issue.ID))
	var summaryResp devStatusSummaryResponse
	if err := c.doJSON(ctx, http.MethodGet, jiraDevStatusSummaryEndpoint, query, nil, &summaryResp); err != nil {
		if warning, disableClaim, degraded := devStatusWarningFromError(issue.ID, err); degraded {
			recordWarning(result, warning)
			return nil, disableClaim, nil
		}
		return nil, false, err
	}
	result.Stats.DevStatusPages++
	prApps := activeDevStatusAppTypes(
		summaryResp.Summary.PullRequest.ByInstanceType,
		summaryResp.Summary.Branch.ByInstanceType,
	)
	repoApps := activeDevStatusAppTypes(summaryResp.Summary.Repository.ByInstanceType)
	targets := make([]devStatusTarget, 0, len(prApps)+len(repoApps))
	for _, app := range prApps {
		targets = append(targets, devStatusTarget{DataType: "pullrequest", ApplicationType: app})
	}
	for _, app := range repoApps {
		targets = append(targets, devStatusTarget{DataType: "repository", ApplicationType: app})
	}
	return targets, false, nil
}

func activeDevStatusAppTypes(maps ...map[string]devStatusSummaryBucket) []string {
	seen := make(map[string]struct{})
	var types []string
	for _, byType := range maps {
		for appType, bucket := range byType {
			trimmed := strings.TrimSpace(appType)
			if trimmed == "" || bucket.Count <= 0 {
				continue
			}
			if _, ok := seen[trimmed]; ok {
				continue
			}
			seen[trimmed] = struct{}{}
			types = append(types, trimmed)
		}
	}
	sort.Strings(types)
	return types
}

// devStatusWarningFromError classifies degradable dev-status errors.
// Only 400 (unsupported endpoint) and 401 (unauthenticated) disable dev-status
// for the entire claim; 403, 404, and 410 are scoped per-issue warnings so one
// restricted or archived issue never disables dev-status for other issues.
func devStatusWarningFromError(issueID string, err error) (MetadataWarning, bool, bool) {
	if errors.Is(err, ErrArchivedIssue) {
		return MetadataWarning{
			MetadataType: "dev_status",
			Reason:       "archived",
			FailureClass: string(FailureArchived),
			ProviderID:   strings.TrimSpace(issueID),
		}, false, true
	}
	var jiraErr JiraError
	if !errors.As(err, &jiraErr) {
		return MetadataWarning{}, false, false
	}
	switch jiraErr.StatusCode {
	case http.StatusBadRequest:
		return MetadataWarning{
			MetadataType: "dev_status",
			Reason:       "unsupported",
			FailureClass: string(FailureTerminal),
		}, true, true
	case http.StatusUnauthorized:
		return MetadataWarning{
			MetadataType: "dev_status",
			Reason:       "permission_hidden",
			FailureClass: string(FailurePermissionHidden),
		}, true, true
	case http.StatusForbidden:
		return MetadataWarning{
			MetadataType: "dev_status",
			Reason:       "permission_hidden",
			FailureClass: string(FailurePermissionHidden),
			ProviderID:   strings.TrimSpace(issueID),
		}, false, true
	case http.StatusNotFound:
		return MetadataWarning{
			MetadataType: "dev_status",
			Reason:       "unsupported",
			FailureClass: string(FailureDeleted),
			ProviderID:   strings.TrimSpace(issueID),
		}, false, true
	default:
		return MetadataWarning{}, false, false
	}
}

func devStatusLinksFromDetail(issue Issue, app LinkApplication, detail devStatusDetail) []ExternalLink {
	issueID := strings.TrimSpace(issue.ID)
	issueKey := strings.TrimSpace(issue.Key)
	var links []ExternalLink
	for _, pr := range detail.PullRequests {
		rawURL := strings.TrimSpace(pr.URL)
		sanitizedPR, urlRedacted := sanitizeURLWithRedaction(rawURL)
		repoURL := sanitizeURL(firstNonBlank(pr.RepositoryURL, pr.Source.Repository.URL))
		branchName := scrubEmails(firstNonBlank(pr.Source.Branch, pr.Source.Name))
		keyPart := firstNonBlank(sanitizedPR, strings.TrimSpace(pr.ID))
		if keyPart == "" {
			continue
		}
		links = append(links, ExternalLink{
			ID:                   "dev_status:pr:" + keyPart,
			IssueID:              issueID,
			IssueKey:             issueKey,
			Application:          app,
			Relationship:         "pull_request",
			Object:               LinkObject{URL: sanitizedPR, Title: scrubEmails(strings.TrimSpace(pr.Name))},
			URLFingerprint:       urlFingerprint(sanitizedPR),
			URLRedacted:          urlRedacted,
			ProviderSupportState: devStatusSupportState(app, sanitizedPR),
			BranchName:           branchName,
			PullRequestURL:       sanitizedPR,
			RepositoryURL:        repoURL,
			LinkSource:           "dev_status",
		})
	}
	for _, branch := range detail.Branches {
		branchName := scrubEmails(firstNonBlank(branch.Name, branch.Branch))
		rawURL := strings.TrimSpace(branch.URL)
		sanitizedBranchURL, urlRedacted := sanitizeURLWithRedaction(rawURL)
		repoURL := sanitizeURL(branch.Repository.URL)
		keyPart := firstNonBlank(sanitizedBranchURL, repoURL+":"+branchName, branchName)
		if keyPart == "" || keyPart == ":" {
			continue
		}
		links = append(links, ExternalLink{
			ID:                   "dev_status:branch:" + keyPart,
			IssueID:              issueID,
			IssueKey:             issueKey,
			Application:          app,
			Relationship:         "branch",
			Object:               LinkObject{URL: sanitizedBranchURL, Title: branchName},
			URLFingerprint:       urlFingerprint(sanitizedBranchURL),
			URLRedacted:          urlRedacted,
			ProviderSupportState: "supported_provider",
			BranchName:           branchName,
			RepositoryURL:        repoURL,
			LinkSource:           "dev_status",
		})
	}
	for _, repo := range detail.Repositories {
		repoURL := sanitizeURL(repo.URL)
		if len(repo.Commits) == 0 && repoURL != "" {
			links = append(links, ExternalLink{
				ID:                   "dev_status:repo:" + repoURL,
				IssueID:              issueID,
				IssueKey:             issueKey,
				Application:          app,
				Relationship:         "repository",
				Object:               LinkObject{URL: repoURL, Title: scrubEmails(strings.TrimSpace(repo.Name))},
				URLFingerprint:       urlFingerprint(repoURL),
				ProviderSupportState: "supported_provider",
				RepositoryURL:        repoURL,
				LinkSource:           "dev_status",
			})
			continue
		}
		for _, commit := range repo.Commits {
			commitSHA := strings.TrimSpace(commit.ID)
			rawURL := strings.TrimSpace(commit.URL)
			sanitizedCommitURL, urlRedacted := sanitizeURLWithRedaction(rawURL)
			keyPart := firstNonBlank(commitSHA, sanitizedCommitURL)
			if keyPart == "" {
				continue
			}
			links = append(links, ExternalLink{
				ID:                   "dev_status:commit:" + keyPart,
				IssueID:              issueID,
				IssueKey:             issueKey,
				Application:          app,
				Relationship:         "commit",
				Object:               LinkObject{URL: sanitizedCommitURL, Title: strings.TrimSpace(commit.DisplayID)},
				URLFingerprint:       urlFingerprint(sanitizedCommitURL),
				URLRedacted:          urlRedacted,
				ProviderSupportState: "supported_provider",
				CommitSHA:            commitSHA,
				RepositoryURL:        repoURL,
				LinkSource:           "dev_status",
			})
		}
	}
	return links
}

func devStatusSupportState(app LinkApplication, sanitizedURL string) string {
	if state := remoteLinkProviderSupportState(app, sanitizedURL); state == "supported_provider" {
		return state
	}
	if sanitizedURL != "" {
		return "supported_provider"
	}
	return "unsupported_provider"
}
