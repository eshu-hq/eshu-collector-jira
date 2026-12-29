// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// errProbeInconclusive reports a probe response that cannot prove "nothing
// changed": the provider returned an empty page but advertised more results.
// The caller falls back to a full collection.
var errProbeInconclusive = errors.New("jira updated probe was inconclusive")

// UpdateProber is the optional lightweight change probe a client can offer
// beside EvidenceClient. A client that does not implement it always gets a
// full collection.
type UpdateProber interface {
	// ProbeUpdatedSince reports whether at least one issue matching the
	// target JQL has been updated at or after since. Any error means the
	// probe could not prove the answer; the caller must run a full collection.
	ProbeUpdatedSince(ctx context.Context, target TargetConfig, since time.Time) (bool, error)
}

// ProbeUpdatedSince asks Jira for one issue updated at or after since, within
// the target JQL. Jira JQL has minute resolution and reads timestamps in the
// calling user's time zone, so since is truncated to the minute and rendered
// in that zone. When the zone cannot be resolved the timestamp is widened by
// jiraTimezoneFallbackBuffer and rendered in UTC: the query then matches a
// superset of the issues, which costs a spare full collection and never hides
// an update.
//
// The probe is blind to deletes, permission removals, and changes that do not
// bump an issue's updated time (remote links, dev-status, site metadata);
// the caller's full-reconcile age cap bounds that blindness.
func (c HTTPClient) ProbeUpdatedSince(ctx context.Context, target TargetConfig, since time.Time) (bool, error) {
	loc, resolved := c.resolveUserLocation(ctx)
	if err := ctx.Err(); err != nil {
		return false, err
	}
	since = since.UTC().Truncate(time.Minute)
	if !resolved {
		since = since.Add(-jiraTimezoneFallbackBuffer)
	}
	body := searchRequest{
		JQL:        probeJQL(target.JQL, since, loc),
		MaxResults: 1,
		Fields:     []string{"updated"},
	}
	var response searchResponse
	if err := c.doJSONWithOperation(ctx, http.MethodPost, jiraSearchEndpoint, "probe_updated", nil, body, &response); err != nil {
		return false, err
	}
	if len(response.Issues) > 0 {
		return true, nil
	}
	if strings.TrimSpace(response.NextPageToken) != "" && !response.IsLast {
		return false, errProbeInconclusive
	}
	return false, nil
}

// probeJQL scopes the target JQL to issues updated at or after since,
// dropping any ORDER BY: the probe reads at most one issue.
func probeJQL(raw string, since time.Time, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	base, _ := splitJQLOrder(raw)
	clause := fmt.Sprintf(`updated >= "%s"`, since.In(loc).Format(jiraJQLTimeLayout))
	if base == "" {
		return clause
	}
	return fmt.Sprintf("(%s) AND %s", base, clause)
}
