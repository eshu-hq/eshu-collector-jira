// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"strings"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"

	"github.com/eshu-hq/eshu-collector-jira/internal/scopecursor"
)

const (
	// DigestVersion names the cursor digest scheme. Changing how the cursor
	// value, watermark, or config fingerprint is computed must change it, so
	// an old cursor is a miss instead of a false "unchanged".
	DigestVersion = "jira-cursor-v1"
	// FullReconcileMaxAge caps how long a watermark probe may stand in for a
	// full collection. A JQL probe sees only issues whose updated time moved,
	// so it cannot see deleted issues or revoked permissions; a full
	// collection at least this often retires those.
	FullReconcileMaxAge = 6 * time.Hour
	// WatermarkOverlap is subtracted from the probe start before the
	// watermark is stored, so an issue whose update was still being indexed
	// when the probe ran is queried again on the next claim.
	WatermarkOverlap = 5 * time.Minute
	// UnconfirmedCursorValue is the sentinel cursor_value emitted on any
	// committed partial or degraded collection (and when building a clean
	// cursor fails wire validation). Writing it with hold=false and empty
	// watermark_at/metadata clears the stored watermark and metadata in the
	// host cursor table, forcing the next claim to run a full collection.
	UnconfirmedCursorValue = "jira-unconfirmed"
)

// Closed reason tokens for the scope_cursor diagnostic line.
const (
	reasonNoCursor          = "no_cursor"
	reasonUnconfirmedCursor = "unconfirmed_cursor"
	reasonGuardMismatch     = "guard_mismatch"
	reasonNoWatermark       = "no_watermark"
	reasonFutureWatermark   = "future_watermark"
	reasonFutureFullAt      = "future_full_at"
	reasonNoProber          = "no_prober"
	reasonProbeFailed       = "probe_failed"
	reasonUpdated           = "updated_since_watermark"
	reasonDigestChanged     = "digest_changed"
	reasonProbeUnchanged    = "probe_no_updates"
	reasonDigestUnchanged   = "digest_unchanged"
	reasonBackstop          = "full_reconcile_due"
	reasonDegraded          = "degraded_collection"
	reasonNoDigest          = "digest_unavailable"
)

// cursorPlan is the per-claim cursor decision made before any Jira call.
type cursorPlan struct {
	state    scopecursor.State
	configFP string
	started  time.Time
	// reusable reports that the stored cursor matches this config, carries a
	// usable watermark and digest, and is inside the age cap, so a probe or
	// a digest comparison may stand in for a full emit.
	reusable bool
	// fullAt is the stored full-reconcile time; zero unless reusable.
	fullAt time.Time
	// decision and reason describe why the claim cannot reuse the cursor,
	// when it cannot; they seed the final diagnostic line.
	decision scopecursor.Decision
	reason   string
	// probed reports that the probe found an updated issue; probeFailure
	// names why a probe could not run or could not prove "no updates". Both
	// only shape the diagnostic line: either way the full collection runs.
	probed       bool
	probeFailure string
}

// planCursor decides, from the injected state alone, whether this claim may
// reuse the stored cursor. started is captured before any provider call.
func planCursor(state scopecursor.State, have bool, settings Settings, started time.Time) cursorPlan {
	plan := cursorPlan{
		state:    state,
		configFP: configFingerprint(settings),
		started:  started,
		decision: scopecursor.DecisionMiss,
	}
	switch {
	case !have:
		plan.reason = reasonNoCursor
	case state.CursorValue == UnconfirmedCursorValue:
		// A stored unconfirmed sentinel came from a partial or degraded commit
		// and must never enable the JQL probe or match as unchanged.
		plan.reason = reasonUnconfirmedCursor
	case !scopecursor.GuardMatch(state, plan.configFP, DigestVersion):
		plan.reason = reasonGuardMismatch
	case state.CursorValue == "" || state.WatermarkAt == nil:
		plan.reason = reasonNoWatermark
	case state.WatermarkAt.After(started):
		// A watermark ahead of the clock would make every probe report "no
		// updates"; refuse it rather than trust it.
		plan.reason = reasonFutureWatermark
	default:
		fullAt, err := time.Parse(time.RFC3339, strings.TrimSpace(state.Metadata[scopecursor.MetaFullAt]))
		switch {
		case err != nil || scopecursor.BackstopDue(state, started, FullReconcileMaxAge):
			plan.decision, plan.reason = scopecursor.DecisionBackstopForced, reasonBackstop
		case fullAt.After(started):
			// BackstopDue measures elapsed time, so a future full_at would
			// never expire. Force a full collection to rewrite it.
			plan.reason = reasonFutureFullAt
		default:
			plan.reusable, plan.fullAt = true, fullAt.UTC()
		}
	}
	return plan
}

// watermark is the stored watermark for a clean full collection that began
// at started: the start minus the overlap, rounded down to Jira's minute
// resolution.
func (p cursorPlan) watermark() time.Time {
	return p.started.UTC().Add(-WatermarkOverlap).Truncate(time.Minute)
}

// fullUpdate is the cursor written after a clean full collection.
func (p cursorPlan) fullUpdate(hint string) *scopecursor.Update {
	return &scopecursor.Update{
		CursorValue: hint,
		WatermarkAt: p.watermark().Format(time.RFC3339),
		Metadata:    scopecursor.NewMetadata(p.configFP, DigestVersion, p.started, nil),
	}
}

// keepUpdate re-asserts the stored cursor (same digest, same full_at) with
// the given watermark. It is used when nothing changed, so the age cap keeps
// counting from the last real full collection.
func (p cursorPlan) keepUpdate(watermark time.Time) *scopecursor.Update {
	return &scopecursor.Update{
		CursorValue: p.state.CursorValue,
		WatermarkAt: watermark.UTC().Format(time.RFC3339),
		Metadata:    maps.Clone(p.state.Metadata),
	}
}

// probeUnchangedResult is the zero-fact result for a probe that found no
// issue updated since the watermark. The stored watermark is kept: it is
// still a valid lower bound and keeps the probe query cheap.
func (p cursorPlan) probeUnchangedResult(claim sdk.Claim, latency time.Duration) (sdk.Result, *scopecursor.Update) {
	return unchangedResult(claim, p.started, p.state.CursorValue, latency), p.keepUpdate(*p.state.WatermarkAt)
}

func unchangedResult(claim sdk.Claim, observedAt time.Time, hint string, latency time.Duration) sdk.Result {
	return sdk.Result{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		State:           sdk.ResultUnchanged,
		Claim:           claim,
		Generation:      sdk.Generation{ID: claim.GenerationID, ObservedAt: observedAt.UTC(), FreshnessHint: hint},
		Statuses: []sdk.Status{{
			Class:           sdk.StatusProgress,
			FactCount:       0,
			SourceLatencyMS: latencyMillis(latency),
		}},
	}
}

// UnconfirmedCursorUpdate returns the explicit unconfirmed sentinel advance
// emitted on any committed partial or degraded collection (and on an invalid
// cursor build). Omitting watermark_at, etag, serial, and metadata with
// hold=false clears the host's stored watermark and metadata so the next claim
// skips the JQL probe and runs a full collection.
func UnconfirmedCursorUpdate() *scopecursor.Update {
	return &scopecursor.Update{CursorValue: UnconfirmedCursorValue}
}

// finishCursor turns a finished full collection into the cursor outcome. It
// returns the result to send (possibly rewritten to unchanged) and the cursor
// update, nil when none may be emitted. It also names the diagnostic decision.
func (p cursorPlan) finishCursor(
	result sdk.Result,
	collected CollectionResult,
	latency time.Duration,
) (sdk.Result, *scopecursor.Update, scopecursor.Decision, string) {
	switch result.State {
	case sdk.ResultComplete:
	case sdk.ResultPartial:
		return result, UnconfirmedCursorUpdate(), scopecursor.DecisionAdvanced, reasonDegraded
	default:
		return result, nil, "", ""
	}
	hint := result.Generation.FreshnessHint
	switch {
	case collectionDegraded(collected):
		return result, UnconfirmedCursorUpdate(), scopecursor.DecisionAdvanced, reasonDegraded
	case hint == "" || hint == UnconfirmedCursorValue:
		return result, UnconfirmedCursorUpdate(), scopecursor.DecisionAdvanced, reasonNoDigest
	case p.reusable && hint == p.state.CursorValue:
		// The full collection reproduced the stored digest and the age cap
		// has not expired, so the host has nothing new to commit. The scan
		// was authoritative, so the watermark may advance.
		update := p.keepUpdate(p.watermark())
		if err := scopecursor.ValidateUpdate(update); err != nil {
			return result, UnconfirmedCursorUpdate(), scopecursor.DecisionIgnoredInvalid, scopecursor.InvalidReasonBoundsExceeded
		}
		return unchangedResult(result.Claim, p.started, hint, latency), update,
			scopecursor.DecisionUnchanged, reasonDigestUnchanged
	}
	update := p.fullUpdate(hint)
	if err := scopecursor.ValidateUpdate(update); err != nil {
		return result, UnconfirmedCursorUpdate(), scopecursor.DecisionIgnoredInvalid, scopecursor.InvalidReasonBoundsExceeded
	}
	decision, reason := p.decision, p.reason
	if p.reusable {
		decision, reason = scopecursor.DecisionAdvanced, reasonDigestChanged
		switch {
		case p.probeFailure != "":
			decision, reason = scopecursor.DecisionMiss, p.probeFailure
		case p.probed:
			reason = reasonUpdated
		}
	}
	return result, update, decision, reason
}

// collectionDegraded reports a collection that returned data but not all of
// it: a cursor advanced past it could hide the missing part.
func collectionDegraded(collected CollectionResult) bool {
	stats := collected.Stats
	return len(collected.MetadataWarnings) > 0 || collected.SearchTruncated ||
		stats.PartialFailures > 0 || stats.TruncatedEndpoints > 0 || stats.StaleWindows > 0
}

// fingerprintInput is the non-secret effective configuration a cursor is
// valid for. It is built field by field so a credential can never reach the
// hash: the token, the email, and the *_env variable names stay out.
type fingerprintInput struct {
	Provider                 string `json:"provider"`
	ScopeID                  string `json:"scope_id"`
	SiteID                   string `json:"site_id"`
	BaseURL                  string `json:"base_url"`
	JQL                      string `json:"jql"`
	IssueLimit               int    `json:"issue_limit"`
	ChangelogLimit           int    `json:"changelog_limit"`
	RemoteLinkLimit          int    `json:"remote_link_limit"`
	MetadataLimit            int    `json:"metadata_limit"`
	UpdatedLookbackSeconds   int64  `json:"updated_lookback_seconds"`
	IncludeDevStatus         bool   `json:"include_dev_status"`
	DevStatusApplicationType string `json:"dev_status_application_type"`
	MaxRecordsPerClaim       int    `json:"max_records_per_claim"`
	MaxPayloadBytes          int    `json:"max_payload_bytes"`
	MaxResultBytes           int    `json:"max_result_bytes"`
}

// configFingerprint returns the SHA-256 hex of the effective non-secret
// collection settings. Any change to what the claim would collect changes it,
// so a cursor written under other settings is a miss.
func configFingerprint(settings Settings) string {
	target := settings.Target
	input := fingerprintInput{
		Provider:                 target.Provider,
		ScopeID:                  target.ScopeID,
		SiteID:                   target.SiteID,
		BaseURL:                  target.BaseURL,
		JQL:                      target.JQL,
		IssueLimit:               normalizedLimit(target.IssueLimit, defaultIssueLimit, maxIssueLimit),
		ChangelogLimit:           normalizedLimit(target.ChangelogLimit, defaultChangelogLimit, maxChangelogLimit),
		RemoteLinkLimit:          normalizedLimit(target.RemoteLinkLimit, defaultRemoteLinkLimit, maxRemoteLinkLimit),
		MetadataLimit:            normalizedLimit(target.MetadataLimit, defaultMetadataLimit, maxMetadataLimit),
		UpdatedLookbackSeconds:   int64(target.UpdatedLookback / time.Second),
		IncludeDevStatus:         !target.DisableDevStatus,
		DevStatusApplicationType: target.DevStatusApplicationType,
		MaxRecordsPerClaim:       settings.Limits.MaxRecordsPerClaim,
		MaxPayloadBytes:          settings.Limits.MaxPayloadBytes,
		MaxResultBytes:           settings.Limits.MaxResultBytes,
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		// Unreachable for this fixed struct. An empty fingerprint never
		// matches a guard (GuardMatch rejects it), so the claim stays a miss.
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// probeUnchanged runs the watermark probe when the stored cursor is reusable.
// It reports ok only when the probe proved that no issue changed since the
// watermark; every other outcome (no prober, probe error, updated issue)
// records its reason on plan and returns ok=false so the caller runs a full
// collection.
func (h Handler) probeUnchanged(
	ctx context.Context,
	client EvidenceClient,
	settings Settings,
	plan *cursorPlan,
	claim sdk.Claim,
	metrics *claimMetrics,
) (sdk.Result, *scopecursor.Update, bool) {
	if !plan.reusable {
		return sdk.Result{}, nil, false
	}
	prober, ok := client.(UpdateProber)
	if !ok {
		plan.probeFailure = reasonNoProber
		return sdk.Result{}, nil, false
	}
	fetchCtx, fetchSpan := startFetchSpan(ctx, h.Tracer, "probe")
	updated, err := prober.ProbeUpdatedSince(fetchCtx, settings.Target, *plan.state.WatermarkAt)
	if err != nil {
		// Fail open: any probe error (an invalid-JQL 400, a 410, a timeout)
		// is a miss, and the full collection reports its own failure class.
		finishFetchSpan(fetchSpan, CollectionStats{}, classifyFailure(err), true)
		plan.probeFailure = reasonProbeFailed
		return sdk.Result{}, nil, false
	}
	if updated {
		finishFetchSpan(fetchSpan, CollectionStats{SearchPages: 1}, Failure{}, false)
		plan.probed = true
		return sdk.Result{}, nil, false
	}
	if stoppedAtClaimDeadline(ctx) {
		finishFetchSpan(fetchSpan, CollectionStats{}, Failure{Class: FailureClaimDeadline}, true)
		plan.probeFailure = reasonProbeFailed
		return sdk.Result{}, nil, false
	}
	probeStats := CollectionStats{SearchPages: 1}
	finishFetchSpan(fetchSpan, probeStats, Failure{}, false)
	metrics.recordPages(context.WithoutCancel(ctx), probeStats)
	result, update := plan.probeUnchangedResult(claim, h.now().Sub(plan.started))
	h.logSuccess(ctx, claim, result, probeStats)
	LogCursorDecision(ctx, h.Logger, h.Log, scopecursor.DecisionUnchanged, reasonProbeUnchanged)
	metrics.recordCursorDecision(context.WithoutCancel(ctx), scopecursor.DecisionUnchanged)
	return result, update, true
}
