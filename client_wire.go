// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"encoding/json"
)

// Wire shapes for the Jira Cloud REST responses the client decodes.

type myselfResponse struct {
	TimeZone string `json:"timeZone"`
}

type searchRequest struct {
	JQL           string   `json:"jql"`
	MaxResults    int      `json:"maxResults"`
	Fields        []string `json:"fields,omitempty"`
	Expand        string   `json:"expand,omitempty"`
	NextPageToken string   `json:"nextPageToken,omitempty"`
}

type searchResponse struct {
	Issues        []searchIssue `json:"issues"`
	NextPageToken string        `json:"nextPageToken"`
	IsLast        bool          `json:"isLast"`
}

type searchIssue struct {
	ID     string      `json:"id"`
	Key    string      `json:"key"`
	Self   string      `json:"self"`
	Fields issueFields `json:"fields"`
}

type issueFields struct {
	Summary        string                     `json:"summary"`
	Created        string                     `json:"created"`
	Updated        string                     `json:"updated"`
	ResolutionDate string                     `json:"resolutiondate"`
	IssueType      Reference                  `json:"issuetype"`
	Status         Reference                  `json:"status"`
	Project        Reference                  `json:"project"`
	Assignee       Reference                  `json:"assignee"`
	Reporter       Reference                  `json:"reporter"`
	Priority       Reference                  `json:"priority"`
	Resolution     Reference                  `json:"resolution"`
	Labels         []string                   `json:"labels"`
	Components     []Reference                `json:"components"`
	FixVersions    []Reference                `json:"fixVersions"`
	Parent         *rawIssueParent            `json:"parent"`
	Epic           *rawIssueParent            `json:"epic"`
	Subtasks       []Reference                `json:"subtasks"`
	IssueLinks     []rawIssueLink             `json:"issuelinks"`
	Sprint         json.RawMessage            `json:"sprint"`
	Raw            map[string]json.RawMessage `json:"-"`
}

type issueFieldsAlias issueFields

func (f *issueFields) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var alias issueFieldsAlias
	if err := json.Unmarshal(trimmed, &alias); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return err
	}
	*f = issueFields(alias)
	f.Raw = raw
	return nil
}

type rawIssueParent struct {
	ID     string `json:"id"`
	Key    string `json:"key"`
	Fields struct {
		Summary   string          `json:"summary"`
		IssueType rawIssueTypeRef `json:"issuetype"`
	} `json:"fields"`
}

type rawIssueTypeRef struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	HierarchyLevel int    `json:"hierarchyLevel"`
}

type rawIssueLink struct {
	ID           string           `json:"id"`
	Type         rawIssueLinkType `json:"type"`
	InwardIssue  *rawLinkedIssue  `json:"inwardIssue"`
	OutwardIssue *rawLinkedIssue  `json:"outwardIssue"`
}

type rawIssueLinkType struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Inward  string `json:"inward"`
	Outward string `json:"outward"`
}

type rawLinkedIssue struct {
	ID     string `json:"id"`
	Key    string `json:"key"`
	Fields struct {
		Summary string `json:"summary"`
	} `json:"fields"`
}

type changelogResponse struct {
	StartAt    int              `json:"startAt"`
	MaxResults int              `json:"maxResults"`
	Total      int              `json:"total"`
	IsLast     bool             `json:"isLast"`
	Values     []changelogEntry `json:"values"`
}

type changelogEntry struct {
	ID        string          `json:"id"`
	Author    Reference       `json:"author"`
	CreatedAt string          `json:"created"`
	Items     []changelogItem `json:"items"`
}

type changelogItem struct {
	Field     string `json:"field"`
	From      string `json:"fromString"`
	To        string `json:"toString"`
	FromID    string `json:"from"`
	ToID      string `json:"to"`
	FieldType string `json:"fieldtype"`
	FieldID   string `json:"fieldId"`
}

type remoteLinkResponse struct {
	ID           any             `json:"id"`
	GlobalID     string          `json:"globalId"`
	Application  LinkApplication `json:"application"`
	Relationship string          `json:"relationship"`
	Object       LinkObject      `json:"object"`
}

type jiraErrorResponse struct {
	ErrorMessages []string `json:"errorMessages"`
}
