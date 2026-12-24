// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu-collector-jira/internal/stableid"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
	workitemv1 "github.com/eshu-hq/eshu-sdk/factschema/workitem/v1"
)

// buildRecordFact converts one Jira issue into a source fact.
func buildRecordFact(ctx FactContext, issue Issue) (sdk.Fact, error) {
	if err := validateFactContext(ctx); err != nil {
		return sdk.Fact{}, err
	}
	issueID := strings.TrimSpace(issue.ID)
	issueKey := strings.TrimSpace(issue.Key)
	if issueID == "" || issueKey == "" {
		return sdk.Fact{}, fmt.Errorf("jira issue id and key are required")
	}
	stableFactKey := stableid.StableID(FactKindRecord, map[string]any{
		"provider":  ProviderJiraCloud,
		"scope_id":  ctx.ScopeID,
		"issue_id":  issueID,
		"issue_key": issueKey,
	})
	summary := scrubEmails(strings.TrimSpace(issue.Summary))
	projectName := scrubEmails(strings.TrimSpace(issue.Project.Name))
	selfURL := sanitizeURL(issue.Self)
	sourceURL := sanitizeURL(firstNonBlank(issue.BrowseURL, issue.Self, ctx.SourceURI))
	payload := map[string]any{
		"collector_instance_id":    ctx.CollectorInstanceID,
		"provider":                 ProviderJiraCloud,
		"redaction_policy_version": redactionPolicyVersion,
		"provider_work_item_id":    issueID,
		"work_item_key":            issueKey,
		"summary":                  summary,
		"summary_present":          summary != "",
		"issue_type_id":            strings.TrimSpace(issue.IssueType.ID),
		"issue_type_name":          scrubEmails(strings.TrimSpace(issue.IssueType.Name)),
		"status_id":                strings.TrimSpace(issue.Status.ID),
		"status_name":              scrubEmails(strings.TrimSpace(issue.Status.Name)),
		"project_id":               strings.TrimSpace(issue.Project.ID),
		"project_key":              strings.TrimSpace(issue.Project.Key),
		"project_name":             projectName,
		"project_name_present":     projectName != "",
		"assignee_account_id":      "",
		"assignee_display_name":    "",
		"assignee_present":         referencePresent(issue.Assignee),
		"reporter_account_id":      "",
		"reporter_display_name":    "",
		"reporter_present":         referencePresent(issue.Reporter),
		"created_at":               formatTime(issue.CreatedAt),
		"updated_at":               formatTime(issue.UpdatedAt),
		"resolved_at":              formatTime(issue.ResolvedAt),
		"self_url":                 selfURL,
		"self_url_fingerprint":     urlFingerprint(selfURL),
		"source_url":               sourceURL,
		"source_url_fingerprint":   urlFingerprint(sourceURL),
	}
	if err := mergeContractPayload(payload, func() (map[string]any, error) {
		return factschema.EncodeWorkItemRecord(workitemv1.WorkItemRecord{
			Provider:               ProviderJiraCloud,
			ProviderWorkItemID:     issueID,
			WorkItemKey:            issueKey,
			RedactionPolicyVersion: stringPtr(redactionPolicyVersion),
			Summary:                stringPtr(summary),
			SummaryPresent:         boolPtr(summary != ""),
			IssueTypeID:            stringPtr(strings.TrimSpace(issue.IssueType.ID)),
			IssueTypeName:          stringPtr(scrubEmails(strings.TrimSpace(issue.IssueType.Name))),
			StatusID:               stringPtr(strings.TrimSpace(issue.Status.ID)),
			StatusName:             stringPtr(scrubEmails(strings.TrimSpace(issue.Status.Name))),
			ProjectID:              stringPtr(strings.TrimSpace(issue.Project.ID)),
			ProjectKey:             stringPtr(strings.TrimSpace(issue.Project.Key)),
			ProjectName:            stringPtr(projectName),
			ProjectNamePresent:     boolPtr(projectName != ""),
			AssigneeAccountID:      stringPtr(""),
			AssigneeDisplayName:    stringPtr(""),
			AssigneePresent:        boolPtr(referencePresent(issue.Assignee)),
			ReporterAccountID:      stringPtr(""),
			ReporterDisplayName:    stringPtr(""),
			ReporterPresent:        boolPtr(referencePresent(issue.Reporter)),
			CreatedAt:              stringPtr(formatTime(issue.CreatedAt)),
			UpdatedAt:              stringPtr(formatTime(issue.UpdatedAt)),
			ResolvedAt:             stringPtr(formatTime(issue.ResolvedAt)),
			SelfURL:                stringPtr(selfURL),
			SelfURLFingerprint:     stringPtr(urlFingerprint(selfURL)),
			SourceURL:              stringPtr(sourceURL),
			SourceURLFingerprint:   stringPtr(urlFingerprint(sourceURL)),
			CollectorInstanceID:    stringPtr(ctx.CollectorInstanceID),
			Priority:               optionalStringPtr(scrubEmails(issue.Priority)),
			Resolution:             optionalStringPtr(scrubEmails(issue.Resolution)),
			Labels:                 scrubEmailsSlice(issue.Labels),
			Components:             scrubEmailsSlice(issue.Components),
			FixVersions:            scrubEmailsSlice(issue.FixVersions),
			ParentKey:              optionalStringPtr(issue.ParentKey),
			EpicKey:                optionalStringPtr(issue.EpicKey),
			SprintName:             optionalStringPtr(scrubEmails(issue.SprintName)),
			SprintState:            optionalStringPtr(scrubEmails(issue.SprintState)),
			SubtaskKeys:            cleanStrings(issue.SubtaskKeys),
			IssueLinks:             workItemIssueLinks(issue.IssueLinks),
		})
	}); err != nil {
		return sdk.Fact{}, err
	}
	return workItemFact(ctx, FactKindRecord, stableFactKey, payload, issueID, ctx.SourceURI), nil
}

func optionalStringPtr(value string) *string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func workItemIssueLinks(links []IssueLink) []workitemv1.WorkItemIssueLink {
	if len(links) == 0 {
		return nil
	}
	out := make([]workitemv1.WorkItemIssueLink, 0, len(links))
	for _, link := range links {
		if strings.TrimSpace(link.TargetWorkItemKey) == "" {
			continue
		}
		out = append(out, workitemv1.WorkItemIssueLink{
			LinkType:          optionalStringPtr(scrubEmails(link.LinkType)),
			Direction:         optionalStringPtr(link.Direction),
			TargetWorkItemKey: optionalStringPtr(link.TargetWorkItemKey),
			TargetSummary:     optionalStringPtr(scrubEmails(link.TargetSummary)),
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// buildTransitionFact converts one Jira changelog item into a source
// fact.
func buildTransitionFact(ctx FactContext, transition Transition) (sdk.Fact, error) {
	if err := validateFactContext(ctx); err != nil {
		return sdk.Fact{}, err
	}
	changelogID := strings.TrimSpace(transition.ID)
	if changelogID == "" {
		return sdk.Fact{}, fmt.Errorf("jira changelog id is required")
	}
	from, to := transitionValues(transition)
	keyInput := map[string]any{
		"provider":     ProviderJiraCloud,
		"scope_id":     ctx.ScopeID,
		"issue_id":     strings.TrimSpace(transition.IssueID),
		"changelog_id": changelogID,
		"field":        strings.TrimSpace(transition.Field),
	}
	if transition.ItemIndex > 0 {
		keyInput["item_index"] = transition.ItemIndex
		keyInput["from"] = from
		keyInput["to"] = to
	}
	stableFactKey := stableid.StableID(FactKindTransition, keyInput)
	payload := map[string]any{
		"collector_instance_id":    ctx.CollectorInstanceID,
		"provider":                 ProviderJiraCloud,
		"redaction_policy_version": redactionPolicyVersion,
		"provider_changelog_id":    changelogID,
		"provider_work_item_id":    strings.TrimSpace(transition.IssueID),
		"work_item_key":            strings.TrimSpace(transition.IssueKey),
		"field":                    scrubEmails(strings.TrimSpace(transition.Field)),
		"from":                     from,
		"to":                       to,
		"value_redacted":           transition.ValueRedacted,
		"author_account_id":        "",
		"author_display_name":      "",
		"author_present":           referencePresent(transition.Author),
		"author_redacted":          transition.AuthorRedacted || referencePresent(transition.Author),
		"created_at":               formatTime(transition.CreatedAt),
	}
	if err := mergeContractPayload(payload, func() (map[string]any, error) {
		return factschema.EncodeWorkItemTransition(workitemv1.WorkItemTransition{
			Provider:               ProviderJiraCloud,
			ProviderChangelogID:    changelogID,
			RedactionPolicyVersion: stringPtr(redactionPolicyVersion),
			ProviderWorkItemID:     stringPtr(strings.TrimSpace(transition.IssueID)),
			WorkItemKey:            stringPtr(strings.TrimSpace(transition.IssueKey)),
			Field:                  stringPtr(scrubEmails(strings.TrimSpace(transition.Field))),
			From:                   stringPtr(from),
			To:                     stringPtr(to),
			ValueRedacted:          boolPtr(transition.ValueRedacted),
			AuthorAccountID:        stringPtr(""),
			AuthorDisplayName:      stringPtr(""),
			AuthorPresent:          boolPtr(referencePresent(transition.Author)),
			AuthorRedacted:         boolPtr(transition.AuthorRedacted || referencePresent(transition.Author)),
			CreatedAt:              stringPtr(formatTime(transition.CreatedAt)),
			CollectorInstanceID:    stringPtr(ctx.CollectorInstanceID),
		})
	}); err != nil {
		return sdk.Fact{}, err
	}
	return workItemFact(ctx, FactKindTransition, stableFactKey, payload, changelogID, ctx.SourceURI), nil
}

// buildExternalLinkFact converts one Jira remote link or dev-status link into
// a source fact.
func buildExternalLinkFact(ctx FactContext, link ExternalLink) (sdk.Fact, error) {
	if err := validateFactContext(ctx); err != nil {
		return sdk.Fact{}, err
	}
	rawURL := strings.TrimSpace(firstNonBlank(link.Object.URL, link.PullRequestURL, link.RepositoryURL))
	sanitizedURL, urlChanged := sanitizeURLWithRedaction(rawURL)
	sanitizedPRURL := sanitizeURL(link.PullRequestURL)
	sanitizedRepoURL := sanitizeURL(link.RepositoryURL)
	fingerprint := firstNonBlank(link.URLFingerprint, urlFingerprint(sanitizedURL))
	recordID := firstNonBlank(link.ID, link.GlobalID, fingerprint)
	if recordID == "" {
		return sdk.Fact{}, fmt.Errorf("jira remote link id, global_id, or url is required")
	}
	stableFactKey := stableid.StableID(FactKindExternalLink, map[string]any{
		"provider":       ProviderJiraCloud,
		"scope_id":       ctx.ScopeID,
		"issue_id":       strings.TrimSpace(link.IssueID),
		"remote_link_id": recordID,
	})
	title := scrubEmails(strings.TrimSpace(link.Object.Title))
	branchName := scrubEmails(strings.TrimSpace(link.BranchName))
	urlRedacted := link.URLRedacted || urlChanged
	linkSource := firstNonBlank(link.LinkSource, "remote_link")
	payload := map[string]any{
		"collector_instance_id":    ctx.CollectorInstanceID,
		"provider":                 ProviderJiraCloud,
		"redaction_policy_version": redactionPolicyVersion,
		"provider_remote_link_id":  strings.TrimSpace(link.ID),
		"provider_work_item_id":    strings.TrimSpace(link.IssueID),
		"work_item_key":            strings.TrimSpace(link.IssueKey),
		"global_id":                scrubEmails(strings.TrimSpace(link.GlobalID)),
		"application_name":         scrubEmails(strings.TrimSpace(link.Application.Name)),
		"application_type":         scrubEmails(strings.TrimSpace(link.Application.Type)),
		"relationship":             scrubEmails(strings.TrimSpace(link.Relationship)),
		"url":                      sanitizedURL,
		"url_present":              rawURL != "",
		"url_fingerprint":          fingerprint,
		"url_redacted":             urlRedacted,
		"title":                    title,
		"title_present":            title != "",
		"summary":                  "",
		"summary_present":          strings.TrimSpace(link.Object.Summary) != "",
		"correlation_anchor_class": externalLinkAnchorClass(link),
		"provider_support_state":   externalLinkSupportState(link),
		"link_source":              linkSource,
	}
	if repoID := linkedRepositoryID(link); repoID != "" {
		payload["linked_repository_id"] = repoID
	}
	if err := mergeContractPayload(payload, func() (map[string]any, error) {
		return factschema.EncodeWorkItemExternalLink(workitemv1.WorkItemExternalLink{
			Provider:               ProviderJiraCloud,
			RedactionPolicyVersion: stringPtr(redactionPolicyVersion),
			ProviderRemoteLinkID:   stringPtr(strings.TrimSpace(link.ID)),
			ProviderWorkItemID:     stringPtr(strings.TrimSpace(link.IssueID)),
			WorkItemKey:            stringPtr(strings.TrimSpace(link.IssueKey)),
			GlobalID:               stringPtr(scrubEmails(strings.TrimSpace(link.GlobalID))),
			ApplicationName:        stringPtr(scrubEmails(strings.TrimSpace(link.Application.Name))),
			ApplicationType:        stringPtr(scrubEmails(strings.TrimSpace(link.Application.Type))),
			Relationship:           stringPtr(scrubEmails(strings.TrimSpace(link.Relationship))),
			URL:                    stringPtr(sanitizedURL),
			URLPresent:             boolPtr(rawURL != ""),
			URLFingerprint:         stringPtr(fingerprint),
			URLRedacted:            boolPtr(urlRedacted),
			Title:                  stringPtr(title),
			TitlePresent:           boolPtr(title != ""),
			Summary:                stringPtr(""),
			SummaryPresent:         boolPtr(strings.TrimSpace(link.Object.Summary) != ""),
			AnchorClass:            stringPtr(externalLinkAnchorClass(link)),
			ProviderSupportState:   stringPtr(externalLinkSupportState(link)),
			LinkedRepositoryID:     optionalStringPtrFromPayload(payload, "linked_repository_id"),
			CollectorInstanceID:    stringPtr(ctx.CollectorInstanceID),
			CommitSHA:              optionalStringPtr(link.CommitSHA),
			BranchName:             optionalStringPtr(branchName),
			PullRequestURL:         optionalStringPtr(sanitizedPRURL),
			SanitizedURL:           optionalStringPtr(sanitizedURL),
			RepositoryURL:          optionalStringPtr(sanitizedRepoURL),
			LinkSource:             stringPtr(linkSource),
		})
	}); err != nil {
		return sdk.Fact{}, err
	}
	return workItemFact(ctx, FactKindExternalLink, stableFactKey, payload, recordID, ctx.SourceURI), nil
}
