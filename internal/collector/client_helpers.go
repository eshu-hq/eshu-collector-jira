// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
)

func changelogValues(item changelogItem) (string, string, bool) {
	field := strings.ToLower(strings.TrimSpace(firstNonBlank(item.FieldID, item.Field)))
	if redactedChangelogField(field) {
		return "", "", true
	}
	return scrubEmails(firstNonBlank(item.From, item.FromID)), scrubEmails(firstNonBlank(item.To, item.ToID)), false
}

func redactedChangelogField(field string) bool {
	switch field {
	case "assignee", "reporter", "creator", "comment", "description", "attachment":
		return true
	default:
		return strings.HasPrefix(field, "customfield_")
	}
}

func changelogPaginationPresent(response changelogResponse) bool {
	return response.IsLast || response.Total > 0 || response.MaxResults > 0 || response.StartAt > 0
}

func changelogHasMore(response changelogResponse) bool {
	if !changelogPaginationPresent(response) || response.IsLast || len(response.Values) == 0 {
		return false
	}
	pageSize := response.MaxResults
	if pageSize <= 0 {
		pageSize = len(response.Values)
	}
	nextStart := response.StartAt + pageSize
	return response.Total <= 0 || nextStart < response.Total
}

func remoteLinkProviderSupportState(application LinkApplication, rawURL string) string {
	value := strings.ToLower(firstNonBlank(application.Type, application.Name, rawURL))
	switch {
	case strings.Contains(value, "github") && strings.Contains(strings.ToLower(rawURL), "/pull/"):
		return "supported_provider"
	case strings.Contains(value, "gitlab") && strings.Contains(strings.ToLower(rawURL), "/merge_requests/"):
		return "supported_provider"
	default:
		return "unsupported_provider"
	}
}

func cleanStrings(values []string) []string {
	var out []string
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func extractReferenceNames(refs []Reference) []string {
	var out []string
	for _, ref := range refs {
		if name := strings.TrimSpace(ref.Name); name != "" {
			out = append(out, name)
		}
	}
	return out
}

func extractReferenceKeys(refs []Reference) []string {
	var out []string
	for _, ref := range refs {
		if key := strings.TrimSpace(ref.Key); key != "" {
			out = append(out, key)
		}
	}
	return out
}

func extractParentAndEpic(fields issueFields, epicFieldIDs []string) (string, string) {
	parentKey := ""
	epicKey := ""
	if fields.Parent != nil {
		parentKey = strings.TrimSpace(fields.Parent.Key)
		if parentKey != "" && isEpicIssueType(fields.Parent.Fields.IssueType) {
			epicKey = parentKey
		}
	}
	if epicKey == "" && fields.Epic != nil {
		epicKey = strings.TrimSpace(fields.Epic.Key)
	}
	if epicKey == "" {
		for _, fieldID := range appendUniqueStrings(epicFieldIDs, defaultClassicEpicField) {
			if key := extractEpicKeyFromRaw(fields.Raw[fieldID]); key != "" {
				epicKey = key
				break
			}
		}
	}
	return parentKey, epicKey
}

func extractEpicKeyFromRaw(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	switch trimmed[0] {
	case '"':
		var key string
		if err := json.Unmarshal(trimmed, &key); err == nil {
			return strings.TrimSpace(key)
		}
	case '{':
		var obj struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal(trimmed, &obj); err == nil {
			return strings.TrimSpace(obj.Key)
		}
	}
	return ""
}

func isEpicIssueType(issueType rawIssueTypeRef) bool {
	return strings.EqualFold(strings.TrimSpace(issueType.Name), "epic") || issueType.HierarchyLevel == 1
}

func extractIssueLinks(rawLinks []rawIssueLink) []IssueLink {
	if len(rawLinks) == 0 {
		return nil
	}
	var links []IssueLink
	for _, raw := range rawLinks {
		if raw.OutwardIssue != nil {
			if key := strings.TrimSpace(raw.OutwardIssue.Key); key != "" {
				links = append(links, IssueLink{
					LinkType:          firstNonBlank(raw.Type.Name, raw.Type.Outward),
					Direction:         "outward",
					TargetWorkItemKey: key,
					TargetSummary:     scrubEmails(strings.TrimSpace(raw.OutwardIssue.Fields.Summary)),
				})
			}
		}
		if raw.InwardIssue != nil {
			if key := strings.TrimSpace(raw.InwardIssue.Key); key != "" {
				links = append(links, IssueLink{
					LinkType:          firstNonBlank(raw.Type.Name, raw.Type.Inward),
					Direction:         "inward",
					TargetWorkItemKey: key,
					TargetSummary:     scrubEmails(strings.TrimSpace(raw.InwardIssue.Fields.Summary)),
				})
			}
		}
	}
	return links
}

type rawSprint struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
}

func extractSprintFromFields(fields issueFields, sprintFieldIDs []string) (string, string) {
	sprints := parseRawSprints(fields.Sprint)
	for _, fieldID := range appendUniqueStrings(sprintFieldIDs, defaultSprintField) {
		sprints = append(sprints, parseRawSprints(fields.Raw[fieldID])...)
	}
	if len(sprints) == 0 {
		return "", ""
	}
	best := sprints[0]
	for _, candidate := range sprints[1:] {
		if sprintPreferred(candidate, best) {
			best = candidate
		}
	}
	return scrubEmails(strings.TrimSpace(best.Name)), strings.ToLower(strings.TrimSpace(best.State))
}

func appendUniqueStrings(existing []string, extras ...string) []string {
	out := make([]string, 0, len(existing)+len(extras))
	seen := make(map[string]struct{}, len(existing)+len(extras))
	for _, value := range existing {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	for _, value := range extras {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

func sprintPreferred(candidate, current rawSprint) bool {
	candRank := sprintStateRank(candidate.State)
	currRank := sprintStateRank(current.State)
	if candRank != currRank {
		return candRank > currRank
	}
	if candidate.ID != current.ID {
		return candidate.ID > current.ID
	}
	return true
}

func sprintStateRank(state string) int {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "active":
		return 3
	case "future":
		return 2
	case "closed":
		return 1
	default:
		return 0
	}
}

func parseRawSprints(raw json.RawMessage) []rawSprint {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	switch trimmed[0] {
	case '{':
		var one rawSprint
		if err := json.Unmarshal(trimmed, &one); err == nil && strings.TrimSpace(one.Name) != "" {
			return []rawSprint{one}
		}
	case '[':
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil
		}
		var out []rawSprint
		for _, item := range items {
			out = append(out, parseRawSprints(item)...)
		}
		return out
	case '"':
		var legacy string
		if err := json.Unmarshal(trimmed, &legacy); err == nil {
			if parsed, ok := parseLegacySprintString(legacy); ok {
				return []rawSprint{parsed}
			}
		}
	}
	return nil
}

// parseLegacySprintString parses Jira GreenHopper serialized sprint strings of
// the form "com.atlassian.greenhopper.service.sprint.Sprint@...[id=42,state=ACTIVE,name=Sprint 42,...]".
func parseLegacySprintString(raw string) (rawSprint, bool) {
	start := strings.IndexByte(raw, '[')
	end := strings.LastIndexByte(raw, ']')
	if start < 0 || end <= start {
		return rawSprint{}, false
	}
	var parsed rawSprint
	for _, part := range strings.Split(raw[start+1:end], ",") {
		key, value, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "id":
			if id, err := strconv.Atoi(strings.TrimSpace(value)); err == nil {
				parsed.ID = id
			}
		case "name":
			parsed.Name = strings.TrimSpace(value)
		case "state":
			parsed.State = strings.TrimSpace(value)
		}
	}
	if parsed.Name == "" {
		return rawSprint{}, false
	}
	return parsed, true
}
