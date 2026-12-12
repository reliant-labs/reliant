// Copyright (c) 2026 Reliant Labs

package tools

import (
	"context"
	"strings"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
)

// The GTM manual metrics tools: read and record the values of an org's
// metrics (MAU, signups, revenue, pipeline…) for a period, for orgs whose
// product does not send product events to Reliant (read_product_analytics).
// An agent's record is UNVERIFIED and names its source; a person verifies.

const (
	ToolListGtmMetrics = names.ToolListGtmMetrics
	ToolSaveGtmMetric  = names.ToolSaveGtmMetric
)

const gtmMetricStatus = "GTM_METRIC_SNAPSHOT_STATUS_"

type ListGtmMetricsParams struct {
	MetricKey      string `json:"metric_key,omitempty" jsonschema:"description=Only this metric (mau\\, signups\\, revenue_usd…). Omit for every metric."`
	From           string `json:"from,omitempty" jsonschema:"description=YYYY-MM-DD: only values whose period ends on or after this day."`
	To             string `json:"to,omitempty" jsonschema:"description=YYYY-MM-DD: only values whose period starts on or before this day."`
	Status         string `json:"status,omitempty" jsonschema:"enum=VERIFIED,enum=UNVERIFIED,enum=RETIRED,description=Only values in this status. Omit for every status but RETIRED."`
	IncludeRetired bool   `json:"include_retired,omitempty" jsonschema:"description=Also list RETIRED values (withdrawn as wrong)."`
	PageSize       int    `json:"page_size,omitempty" jsonschema:"description=Values per page: default 50; at most 200."`
	PageToken      string `json:"page_token,omitempty" jsonschema:"description=next_page_token from the previous page."`
}

const listGtmMetricsDescription = `List the org's recorded metric values: numbers a person or an agent entered by hand (MAU, signups, churn, revenue, pipeline: free-form keys) for a period, for orgs whose product does not send product events to Reliant. Latest period first. Each value has its metric_key, period_start and period_end (both days included), value and unit, source (where the number comes from), status (VERIFIED: a person vouched for it; UNVERIFIED: recorded, nobody vouched for it yet, usually an agent's; RETIRED: withdrawn as wrong, listed only when asked for), who recorded it (recorded_by_kind PERSON or AGENT) and its revision, which save_gtm_metric needs to edit it.
Read it when read_product_analytics is unavailable or has no events for a period. Whenever you state one of these numbers, say it was recorded by hand and by whom, and say UNVERIFIED for an unverified one (for example "MAU 1,240 (recorded by an agent from a Stripe export; unverified)"). Never present a recorded number as measured product analytics, and never add, average or extrapolate them into numbers nobody recorded.`

type gtmMetricView struct {
	ID             string  `json:"id"`
	MetricKey      string  `json:"metric_key"`
	PeriodStart    string  `json:"period_start"`
	PeriodEnd      string  `json:"period_end"`
	Value          float64 `json:"value"`
	Unit           string  `json:"unit,omitempty"`
	Source         string  `json:"source,omitempty"`
	Notes          string  `json:"notes,omitempty"`
	Status         string  `json:"status"`
	RecordedByKind string  `json:"recorded_by_kind"`
	VerifiedBy     string  `json:"verified_by,omitempty"`
	VerifiedAt     string  `json:"verified_at,omitempty"`
	Revision       int32   `json:"revision"`
}

func gtmMetric(m gtm.MetricSnapshot) gtmMetricView {
	return gtmMetricView{
		ID: m.ID, MetricKey: m.MetricKey, PeriodStart: m.PeriodStart, PeriodEnd: m.PeriodEnd,
		Value: m.Value, Unit: m.Unit, Source: m.Source, Notes: m.Notes,
		Status:         gtmShort(gtmMetricStatus, string(m.Status)),
		RecordedByKind: gtmShort(gtmActorKind, string(m.RecordedByKind)),
		VerifiedBy:     m.VerifiedBy, VerifiedAt: gtmTimeOut(m.VerifiedAt), Revision: m.Revision,
	}
}

func listGtmMetrics(ctx context.Context, svc GTMService, actor gtm.Actor, p ListGtmMetricsParams) ToolResponse {
	size := p.PageSize
	switch {
	case size < 0 || size > 200:
		return NewTextErrorResponse("page_size is 1 to 200.")
	case size == 0:
		size = 50
	}
	res, err := svc.ListMetricSnapshots(ctx, actor, gtm.ListMetricSnapshotsInput{
		MetricKey: p.MetricKey, From: strings.TrimSpace(p.From), To: strings.TrimSpace(p.To),
		Status:         gtm.MetricSnapshotStatus(gtmLong(gtmMetricStatus, p.Status)),
		IncludeRetired: p.IncludeRetired, PageSize: size, PageToken: p.PageToken,
	})
	if err != nil {
		return gtmFailure(err, "Not found.", false)
	}
	out := struct {
		Metrics       []gtmMetricView `json:"metrics"`
		NextPageToken string          `json:"next_page_token,omitempty"`
		Note          string          `json:"note,omitempty"`
	}{Metrics: []gtmMetricView{}, NextPageToken: res.NextPageToken}
	for _, m := range res.Snapshots {
		out.Metrics = append(out.Metrics, gtmMetric(m))
	}
	if len(out.Metrics) == 0 {
		out.Note = "No metric values are recorded for this. Say the number was not measured; never estimate one. A person can record values on GTM › Positioning & facts, or ask you to record them from an export they give you (save_gtm_metric)."
	}
	return gtmJSON(out)
}

type SaveGtmMetricParams struct {
	ID               string   `json:"id,omitempty" jsonschema:"description=The value to edit (list_gtm_metrics). Omit to record a new one."`
	ExpectedRevision int32    `json:"expected_revision,omitempty" jsonschema:"description=The revision you read. Required to edit."`
	MetricKey        string   `json:"metric_key,omitempty" jsonschema:"description=The metric: a lower-case key of letters\\, digits and underscores (mau\\, wau\\, signups\\, activated_users\\, churn_pct\\, mrr_usd\\, revenue_usd\\, pipeline_usd\\, paying_customers). Reuse the keys list_gtm_metrics already has. Required to record; it never changes."`
	PeriodStart      string   `json:"period_start,omitempty" jsonschema:"description=YYYY-MM-DD: the first day the value covers. Required to record; it never changes."`
	PeriodEnd        string   `json:"period_end,omitempty" jsonschema:"description=YYYY-MM-DD: the last day the value covers (included). Required to record; it never changes."`
	Value            *float64 `json:"value,omitempty" jsonschema:"description=The number exactly as the source states it. Required to record."`
	Unit             *string  `json:"unit,omitempty" jsonschema:"description=What it counts: users\\, USD\\, %. Empty for a plain count."`
	Source           *string  `json:"source,omitempty" jsonschema:"description=Where the number comes from: the export\\, dashboard\\, report or message the user gave you\\, with its date (e.g. Stripe MRR export the user pasted on 2026-12-02). Required."`
	Notes            *string  `json:"notes,omitempty" jsonschema:"description=Anything a reader needs: how it is counted\\, what it excludes."`
}

const saveGtmMetricDescription = `Record the value of one of the org's metrics for a period (MAU, signups, churn, revenue, pipeline: a free-form key), or edit one you recorded, for an org whose product does not send product events to Reliant (read_product_analytics has no answer). Record only a number the user gave you or that you read from a source they pointed you to (an export, a dashboard screenshot, a report), exactly as stated, with its source; never estimate, compute or extrapolate a value. Search list_gtm_metrics first: the org holds one live value per metric and period, and a second is refused; edit that one by id instead.
What you record is UNVERIFIED, marked as recorded by an agent in this chat, until a person verifies it on GTM › Positioning & facts. You cannot verify or retire a value, and you can edit only an UNVERIFIED value an agent recorded; a person's numbers are theirs: propose a change to the user instead. The metric and period never change; record a new value instead. Tell the user what you recorded, and that it is unverified.`

func saveGtmMetric(ctx context.Context, svc GTMService, actor gtm.Actor, p SaveGtmMetricParams) ToolResponse {
	in := gtm.UpsertMetricSnapshotInput{
		ID: strings.TrimSpace(p.ID), ExpectedRevision: p.ExpectedRevision,
		Value: p.Value, Unit: p.Unit, Source: p.Source, Notes: p.Notes,
	}
	if in.ID == "" {
		if p.MetricKey == "" || p.PeriodStart == "" || p.PeriodEnd == "" || p.Value == nil {
			return gtmInvalid("A new value needs metric_key, period_start, period_end and value")
		}
		if p.Source == nil || strings.TrimSpace(*p.Source) == "" {
			return gtmInvalid("A new value needs its source: where the number comes from")
		}
	}
	if p.MetricKey != "" {
		in.MetricKey = &p.MetricKey
	}
	if p.PeriodStart != "" {
		in.PeriodStart = &p.PeriodStart
	}
	if p.PeriodEnd != "" {
		in.PeriodEnd = &p.PeriodEnd
	}
	res, err := svc.UpsertMetricSnapshot(ctx, actor, in)
	if err != nil {
		return gtmFailure(err, gtmNotFound("metric value", in.ID, ToolListGtmMetrics), true)
	}
	return gtmJSON(struct {
		Created bool `json:"created"`
		gtmMetricView
		Note string `json:"note"`
	}{res.Created, gtmMetric(res.Snapshot), "This value is " + gtmShort(gtmMetricStatus, string(res.Snapshot.Status)) + ": a person verifies it on GTM › Positioning & facts. Say so wherever you use it."})
}

func NewListGtmMetricsTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolListGtmMetrics, listGtmMetricsDescription, listGtmMetrics)
}

func NewSaveGtmMetricTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolSaveGtmMetric, saveGtmMetricDescription, saveGtmMetric)
}

func (f *ToolsFactory) ListGtmMetrics() Tool { return NewListGtmMetricsTool(f.store(), f.gtm()) }
func (f *ToolsFactory) SaveGtmMetric() Tool  { return NewSaveGtmMetricTool(f.store(), f.gtm()) }
