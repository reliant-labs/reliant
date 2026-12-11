// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// Manual metric snapshots (gtm_metric_snapshots): the value of one of the
// org's metrics for one period, recorded by a person or an agent, for orgs
// whose product does not send product events to Reliant observability. The
// growth-review and investor-update templates read them when
// ReadProductAnalytics has no answer and say where each number came from.
//
// Provenance follows the claims registry: a person's record is VERIFIED (they
// vouch for it), an agent's is UNVERIFIED and carries its source until a
// person verifies it. Only a person verifies or retires one; an agent edits
// only an UNVERIFIED snapshot an agent recorded. The org holds one live (not
// RETIRED) value per metric and period.

// MetricSnapshotStatus is a snapshot's state, stored as the
// GtmMetricSnapshotStatus value name.
type MetricSnapshotStatus string

// MetricSnapshotStatus values.
const (
	// MetricSnapshotVerified is a value a person vouched for.
	MetricSnapshotVerified MetricSnapshotStatus = "GTM_METRIC_SNAPSHOT_STATUS_VERIFIED"
	// MetricSnapshotUnverified is an agent's record (or a person's they
	// marked unverified), not vouched for yet.
	MetricSnapshotUnverified MetricSnapshotStatus = "GTM_METRIC_SNAPSHOT_STATUS_UNVERIFIED"
	// MetricSnapshotRetired is a value withdrawn as wrong; it frees its
	// period for a new record.
	MetricSnapshotRetired MetricSnapshotStatus = "GTM_METRIC_SNAPSHOT_STATUS_RETIRED"
)

var metricSnapshotStatuses = []MetricSnapshotStatus{MetricSnapshotVerified, MetricSnapshotUnverified, MetricSnapshotRetired}

// Metric snapshot limits, matching the proto's and the table's.
const (
	DefaultMetricSnapshotPageSize = 200
	MaxMetricSnapshotPageSize     = 500
	MaxMetricKeyLen               = 64
	MaxMetricUnitLen              = 32
	MaxMetricSourceLen            = 2000
	MaxMetricNotesLen             = 2000
)

// metricKeyPattern is the table's metric_key CHECK.
var metricKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// MetricSnapshot is one recorded value of a metric for a period.
type MetricSnapshot struct {
	ID    string
	OrgID string
	// MetricKey is the metric, a lower-case key: mau, signups, revenue_usd.
	MetricKey string
	// PeriodStart and PeriodEnd are the days the value covers, both
	// included, YYYY-MM-DD.
	PeriodStart string
	PeriodEnd   string
	Value       float64
	// Unit is what the value counts (users, USD, %); "" for a plain count.
	Unit string
	// Source is where the number comes from.
	Source string
	Notes  string
	Status MetricSnapshotStatus
	// RecordedBy is the person who recorded it, or the person an agent
	// acted for; RecordedByKind says which, RecordedChatID the agent's chat.
	RecordedBy     string
	RecordedByKind WrittenBy
	RecordedChatID string
	// VerifiedBy and VerifiedAt are the person who vouched for a VERIFIED
	// value, and when.
	VerifiedBy string
	VerifiedAt *time.Time
	Revision   int32
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// ListMetricSnapshotsInput is the input to Service.ListMetricSnapshots.
type ListMetricSnapshotsInput struct {
	// MetricKey keeps one metric; "" is every metric.
	MetricKey string
	// From and To (YYYY-MM-DD, either may be "") keep the snapshots whose
	// period overlaps [From, To].
	From string
	To   string
	// Status keeps one status; "" is every status but RETIRED, unless
	// IncludeRetired.
	Status         MetricSnapshotStatus
	IncludeRetired bool
	PageSize       int
	PageToken      string
}

// ListMetricSnapshotsResult is the result of Service.ListMetricSnapshots.
type ListMetricSnapshotsResult struct {
	Snapshots     []MetricSnapshot
	NextPageToken string
}

// UpsertMetricSnapshotInput is the input to Service.UpsertMetricSnapshot.
// With no ID it records a value (MetricKey, PeriodStart, PeriodEnd and Value
// required; Status nil is VERIFIED for a person, UNVERIFIED for an agent).
// With an ID it changes that snapshot at ExpectedRevision: MetricKey and the
// period must be nil or equal to the stored ones. A nil field is left alone.
type UpsertMetricSnapshotInput struct {
	ID               string
	ExpectedRevision int32
	MetricKey        *string
	PeriodStart      *string
	PeriodEnd        *string
	Value            *float64
	Unit             *string
	Source           *string
	Notes            *string
	Status           *MetricSnapshotStatus
}

// UpsertMetricSnapshotResult is the result of Service.UpsertMetricSnapshot.
type UpsertMetricSnapshotResult struct {
	Snapshot MetricSnapshot
	// Created is true when this call recorded the snapshot.
	Created bool
}

// MetricSnapshotFilter selects metric snapshots for Store.ListMetricSnapshots.
type MetricSnapshotFilter struct {
	OrgID     string
	MetricKey string
	// From and To keep periods overlapping [From, To]; nil is open.
	From *time.Time
	To   *time.Time
	// Status keeps one status; "" is every status but RETIRED unless
	// IncludeRetired.
	Status         MetricSnapshotStatus
	IncludeRetired bool
	Limit          int
	Offset         int
}

// ListMetricSnapshots lists the org's metric snapshots, latest period first.
func (s *service) ListMetricSnapshots(ctx context.Context, actor Actor, in ListMetricSnapshotsInput) (ListMetricSnapshotsResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ListMetricSnapshotsResult{}, err
	}
	limit, offset, err := page(in.PageSize, in.PageToken, DefaultMetricSnapshotPageSize, MaxMetricSnapshotPageSize)
	if err != nil {
		return ListMetricSnapshotsResult{}, err
	}
	if in.Status != "" && !slices.Contains(metricSnapshotStatuses, in.Status) {
		return ListMetricSnapshotsResult{}, invalid("status", "unknown status")
	}
	key := normalizeMetricKey(in.MetricKey)
	if key != "" && !metricKeyPattern.MatchString(key) {
		return ListMetricSnapshotsResult{}, invalid("metric_key", metricKeyRule)
	}
	from, err := parseDate("from", in.From)
	if err != nil {
		return ListMetricSnapshotsResult{}, err
	}
	to, err := parseDate("to", in.To)
	if err != nil {
		return ListMetricSnapshotsResult{}, err
	}
	if from != nil && to != nil && to.Before(*from) {
		return ListMetricSnapshotsResult{}, invalid("to", "must not be before from")
	}
	rows, err := s.store.ListMetricSnapshots(ctx, MetricSnapshotFilter{
		OrgID: actor.OrgID, MetricKey: key, From: from, To: to,
		Status: in.Status, IncludeRetired: in.IncludeRetired,
		Limit: limit, Offset: offset,
	})
	if err != nil {
		return ListMetricSnapshotsResult{}, err
	}
	rows, next := nextToken(rows, limit, offset)
	out := make([]MetricSnapshot, 0, len(rows))
	for _, r := range rows {
		out = append(out, metricSnapshotFromRow(r))
	}
	return ListMetricSnapshotsResult{Snapshots: out, NextPageToken: next}, nil
}

// UpsertMetricSnapshot records a value or changes one. Only a person
// verifies or retires; an agent's record is UNVERIFIED and names its source.
func (s *service) UpsertMetricSnapshot(ctx context.Context, actor Actor, in UpsertMetricSnapshotInput) (UpsertMetricSnapshotResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return UpsertMetricSnapshotResult{}, err
	}
	if err := checkMetricSnapshotInput(&in); err != nil {
		return UpsertMetricSnapshotResult{}, err
	}
	if in.Status != nil && *in.Status != MetricSnapshotUnverified && !actor.Person() {
		if *in.Status == MetricSnapshotVerified {
			return UpsertMetricSnapshotResult{}, personOnly("verify a metric")
		}
		return UpsertMetricSnapshotResult{}, personOnly("retire a metric")
	}
	if in.ID == "" {
		return s.createMetricSnapshot(ctx, actor, in)
	}
	if err := checkRevision(in.ExpectedRevision); err != nil {
		return UpsertMetricSnapshotResult{}, err
	}
	var out MetricSnapshot
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		row, err := s.store.GetMetricSnapshot(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "metric snapshot", in.ID)
		}
		if row.Revision != in.ExpectedRevision {
			return conflict(in.ID, in.ExpectedRevision, row.Revision)
		}
		if in.MetricKey != nil && *in.MetricKey != row.MetricKey {
			return invalid("metric_key", "a snapshot's metric never changes; record a new one")
		}
		if in.PeriodStart != nil && *in.PeriodStart != dateString(&row.PeriodStart) {
			return invalid("period_start", "a snapshot's period never changes; record a new one")
		}
		if in.PeriodEnd != nil && *in.PeriodEnd != dateString(&row.PeriodEnd) {
			return invalid("period_end", "a snapshot's period never changes; record a new one")
		}
		// An agent edits only what an agent recorded and nobody vouched for
		// yet: a person's numbers are theirs.
		if !actor.Person() && WrittenBy(row.RecordedByKind) != WrittenByAgent {
			return personOnly("change a metric a person recorded (propose the change to them instead)")
		}
		if !actor.Person() && MetricSnapshotStatus(row.Status) != MetricSnapshotUnverified {
			return personOnly("change a metric that is " + strings.ToLower(strings.TrimPrefix(row.Status, "GTM_METRIC_SNAPSHOT_STATUS_")))
		}
		was := MetricSnapshotStatus(row.Status)
		contentChanged := (in.Value != nil && *in.Value != row.Value) ||
			(in.Unit != nil && *in.Unit != row.Unit) ||
			(in.Source != nil && *in.Source != row.Source)
		applyMetricSnapshotUpdate(row, in)
		// A person who verifies, or changes a verified value, unit or source,
		// vouches for it now.
		if MetricSnapshotStatus(row.Status) == MetricSnapshotVerified && (was != MetricSnapshotVerified || contentChanged) {
			now := s.now()
			row.VerifiedBy = actor.UserID
			row.VerifiedAt = &now
		}
		if err := checkAgentMetricSource(row); err != nil {
			return err
		}
		row.UpdatedAt = s.now()
		if err := s.store.UpdateMetricSnapshot(ctx, row, in.ExpectedRevision); err != nil {
			return s.writeErr(err, in.ID, in.ExpectedRevision, func() (int32, error) {
				cur, err := s.store.GetMetricSnapshot(ctx, actor.OrgID, in.ID)
				if err != nil {
					return 0, err
				}
				return cur.Revision, nil
			})
		}
		stored, err := s.store.GetMetricSnapshot(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "metric snapshot", in.ID)
		}
		out = metricSnapshotFromRow(stored)
		return nil
	})
	if err != nil {
		return UpsertMetricSnapshotResult{}, err
	}
	return UpsertMetricSnapshotResult{Snapshot: out}, nil
}

func (s *service) createMetricSnapshot(ctx context.Context, actor Actor, in UpsertMetricSnapshotInput) (UpsertMetricSnapshotResult, error) {
	switch {
	case in.MetricKey == nil:
		return UpsertMetricSnapshotResult{}, invalid("metric_key", "required")
	case in.PeriodStart == nil:
		return UpsertMetricSnapshotResult{}, invalid("period_start", "required")
	case in.PeriodEnd == nil:
		return UpsertMetricSnapshotResult{}, invalid("period_end", "required")
	case in.Value == nil:
		return UpsertMetricSnapshotResult{}, invalid("value", "required")
	case in.Status != nil && *in.Status == MetricSnapshotRetired:
		return UpsertMetricSnapshotResult{}, invalid("status", "a new snapshot cannot be retired")
	}
	start, err := parseDate("period_start", *in.PeriodStart)
	if err != nil {
		return UpsertMetricSnapshotResult{}, err
	}
	end, err := parseDate("period_end", *in.PeriodEnd)
	if err != nil {
		return UpsertMetricSnapshotResult{}, err
	}
	now := s.now()
	row := &store.GtmMetricSnapshot{
		OrgID:          actor.OrgID,
		MetricKey:      *in.MetricKey,
		PeriodStart:    *start,
		PeriodEnd:      *end,
		Status:         string(MetricSnapshotUnverified),
		RecordedBy:     actor.UserID,
		RecordedByKind: string(actor.writtenBy()),
		RecordedChatID: actor.ChatID,
		Revision:       1,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	// A person's record is their word for it unless they say otherwise.
	if actor.Person() && in.Status == nil {
		v := MetricSnapshotVerified
		in.Status = &v
	}
	applyMetricSnapshotUpdate(row, in)
	if MetricSnapshotStatus(row.Status) == MetricSnapshotVerified {
		row.VerifiedBy = actor.UserID
		row.VerifiedAt = &now
	}
	if err := checkAgentMetricSource(row); err != nil {
		return UpsertMetricSnapshotResult{}, err
	}
	var out MetricSnapshot
	err = s.store.InTx(ctx, func(ctx context.Context) error {
		r := *row
		if err := s.store.CreateMetricSnapshot(ctx, &r); err != nil {
			return err
		}
		stored, err := s.store.GetMetricSnapshot(ctx, actor.OrgID, r.ID)
		if err != nil {
			return s.notFound(ctx, err, "metric snapshot", r.ID)
		}
		out = metricSnapshotFromRow(stored)
		return nil
	})
	if err != nil {
		return UpsertMetricSnapshotResult{}, err
	}
	return UpsertMetricSnapshotResult{Snapshot: out, Created: true}, nil
}

const metricKeyRule = "a lower-case key of letters, digits and underscores starting with a letter, at most 64 characters (mau, signups, revenue_usd)"

// normalizeMetricKey trims and lower-cases a key, and joins words with
// underscores: "Revenue USD" and "revenue-usd" are revenue_usd.
func normalizeMetricKey(k string) string {
	k = strings.ToLower(strings.TrimSpace(k))
	return strings.Join(strings.FieldsFunc(k, func(r rune) bool { return r == ' ' || r == '-' || r == '\t' }), "_")
}

// checkMetricSnapshotInput validates in and normalizes its key, unit, source
// and notes in place.
func checkMetricSnapshotInput(in *UpsertMetricSnapshotInput) error {
	if in.MetricKey != nil {
		k := normalizeMetricKey(*in.MetricKey)
		if !metricKeyPattern.MatchString(k) {
			return invalid("metric_key", metricKeyRule)
		}
		in.MetricKey = &k
	}
	var start, end *time.Time
	if in.PeriodStart != nil {
		t, err := parseDate("period_start", *in.PeriodStart)
		if err != nil {
			return err
		}
		if t == nil {
			return invalid("period_start", "required")
		}
		start = t
	}
	if in.PeriodEnd != nil {
		t, err := parseDate("period_end", *in.PeriodEnd)
		if err != nil {
			return err
		}
		if t == nil {
			return invalid("period_end", "required")
		}
		end = t
	}
	if start != nil && end != nil && end.Before(*start) {
		return invalid("period_end", "must not be before period_start")
	}
	if in.Value != nil && (math.IsNaN(*in.Value) || math.IsInf(*in.Value, 0)) {
		return invalid("value", "a finite number")
	}
	if in.Status != nil && !slices.Contains(metricSnapshotStatuses, *in.Status) {
		return invalid("status", "unknown status")
	}
	for _, f := range []struct {
		name string
		v    **string
		max  int
	}{{"unit", &in.Unit, MaxMetricUnitLen}, {"source", &in.Source, MaxMetricSourceLen}, {"notes", &in.Notes, MaxMetricNotesLen}} {
		if *f.v == nil {
			continue
		}
		t := strings.TrimSpace(**f.v)
		if err := checkLen(f.name, t, 0, f.max); err != nil {
			return err
		}
		*f.v = &t
	}
	return nil
}

func applyMetricSnapshotUpdate(row *store.GtmMetricSnapshot, in UpsertMetricSnapshotInput) {
	if in.Value != nil {
		row.Value = *in.Value
	}
	if in.Unit != nil {
		row.Unit = *in.Unit
	}
	if in.Source != nil {
		row.Source = *in.Source
	}
	if in.Notes != nil {
		row.Notes = *in.Notes
	}
	if in.Status != nil {
		row.Status = string(*in.Status)
	}
}

// checkAgentMetricSource is the table's agent_has_source CHECK as a named
// error: an agent records numbers, never vouches for them, so every value it
// records says where it came from.
func checkAgentMetricSource(row *store.GtmMetricSnapshot) error {
	if WrittenBy(row.RecordedByKind) == WrittenByAgent && strings.TrimSpace(row.Source) == "" {
		return invalid("source", "an agent's metric needs its source: where the number comes from (a dashboard, an export, a report)")
	}
	return nil
}

func metricSnapshotFromRow(r *store.GtmMetricSnapshot) MetricSnapshot {
	return MetricSnapshot{
		ID:             r.ID,
		OrgID:          r.OrgID,
		MetricKey:      r.MetricKey,
		PeriodStart:    dateString(&r.PeriodStart),
		PeriodEnd:      dateString(&r.PeriodEnd),
		Value:          r.Value,
		Unit:           r.Unit,
		Source:         r.Source,
		Notes:          r.Notes,
		Status:         MetricSnapshotStatus(r.Status),
		RecordedBy:     r.RecordedBy,
		RecordedByKind: WrittenBy(r.RecordedByKind),
		RecordedChatID: r.RecordedChatID,
		VerifiedBy:     r.VerifiedBy,
		VerifiedAt:     r.VerifiedAt,
		Revision:       r.Revision,
		CreatedAt:      r.CreatedAt,
		UpdatedAt:      r.UpdatedAt,
	}
}
