// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

const jiraDevStatusEndpoint = "/rest/dev-status/latest/issue/detail"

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
	seen := make(map[string]struct{})
	links := make([]ExternalLink, 0)
	truncated := false
	for _, dataType := range []string{"pullrequest", "repository"} {
		query := url.Values{}
		query.Set("issueId", strings.TrimSpace(issue.ID))
		query.Set("applicationType", strings.TrimSpace(appType))
		query.Set("dataType", dataType)
		var response devStatusResponse
		if err := c.doJSON(ctx, http.MethodGet, jiraDevStatusEndpoint, query, nil, &response); err != nil {
			if warning, degraded := devStatusWarningFromError(err); degraded {
				recordWarning(result, warning)
				return nil, true, nil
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

func devStatusWarningFromError(err error) (MetadataWarning, bool) {
	if warning, ok := metadataWarningFromError("dev_status", "", err); ok {
		return warning, true
	}
	var jiraErr JiraError
	if errors.As(err, &jiraErr) && jiraErr.StatusCode == http.StatusBadRequest {
		return MetadataWarning{
			MetadataType: "dev_status",
			Reason:       "unsupported",
			FailureClass: string(FailureTerminal),
		}, true
	}
	return MetadataWarning{}, false
}

func devStatusLinksFromDetail(issue Issue, app LinkApplication, detail devStatusDetail) []ExternalLink {
	issueID := strings.TrimSpace(issue.ID)
	issueKey := strings.TrimSpace(issue.Key)
	var links []ExternalLink
	for _, pr := range detail.PullRequests {
		rawURL := strings.TrimSpace(pr.URL)
		sanitizedPR := sanitizeURL(rawURL)
		repoURL := sanitizeURL(firstNonBlank(pr.RepositoryURL, pr.Source.Repository.URL))
		branchName := firstNonBlank(pr.Source.Branch, pr.Source.Name)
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
			Object:               LinkObject{URL: sanitizedPR, Title: strings.TrimSpace(pr.Name)},
			URLFingerprint:       urlFingerprint(sanitizedPR),
			URLRedacted:          rawURL != "" && sanitizedPR != rawURL,
			ProviderSupportState: devStatusSupportState(app, sanitizedPR),
			BranchName:           branchName,
			PullRequestURL:       sanitizedPR,
			RepositoryURL:        repoURL,
			LinkSource:           "dev_status",
		})
	}
	for _, branch := range detail.Branches {
		branchName := firstNonBlank(branch.Name, branch.Branch)
		rawURL := strings.TrimSpace(branch.URL)
		sanitizedBranchURL := sanitizeURL(rawURL)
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
			URLRedacted:          rawURL != "" && sanitizedBranchURL != rawURL,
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
				Object:               LinkObject{URL: repoURL, Title: strings.TrimSpace(repo.Name)},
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
			sanitizedCommitURL := sanitizeURL(rawURL)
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
				URLRedacted:          rawURL != "" && sanitizedCommitURL != rawURL,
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
