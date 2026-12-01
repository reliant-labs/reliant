// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/reliant-labs/reliant/internal/gtm/library"
	"github.com/reliant-labs/reliant/internal/store"
)

var (
	strategyStatuses   = []StrategyStatus{StrategyProposed, StrategyActive, StrategyDone, StrategyRejected, StrategyArchived}
	strategyCategories = []StrategyCategory{
		CategoryPricingOffersIncentives, CategoryReferralViralGrowth, CategoryPaidAcquisition,
		CategoryOrganicContentSEO, CategoryOutboundSalesProspecting, CategoryPartnershipsDistribution,
		CategoryLaunchesPR, CategoryCommunityEvents, CategoryProductLedGrowth, CategoryConversionOptimization,
		CategoryRetentionExpansion, CategoryTrustReputation, CategoryMarketResearchPositioning,
	}
)

const (
	maxStrategyNameLen = 200
	maxTargetMetricLen = 500
)

// strategyStatus is s with the legacy DRAFT read as PROPOSED: the stored
// form of a proposal, and an input's old name for one.
func strategyStatus(s StrategyStatus) StrategyStatus {
	if s == StrategyLegacyDraft {
		return StrategyProposed
	}
	return s
}

// storedStrategyStatus is the column value for s: a proposal is stored as
// the legacy DRAFT until the gtm_ideas cleanup PR, so the previous release,
// which lets an agent edit a stored DRAFT only, still edits it during a
// rollout or after a rollback, and never reads a status it does not know.
func storedStrategyStatus(s StrategyStatus) string {
	if s == StrategyProposed {
		return string(StrategyLegacyDraft)
	}
	return string(s)
}

// agentMayMove reports whether an agent may move a strategy of source from
// one status to another: it never leaves PROPOSED except to withdraw an
// agent's own proposal (ARCHIVED), never a person's. ACTIVE, REJECTED and
// DONE are a person's call.
func agentMayMove(from, to StrategyStatus, source StrategySource) bool {
	if from != StrategyProposed {
		return false
	}
	return to == StrategyProposed || (to == StrategyArchived && source == StrategySourceAgent)
}

// ListStrategies lists the org's strategies, newest first.
func (s *service) ListStrategies(ctx context.Context, actor Actor, in ListStrategiesInput) (ListStrategiesResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ListStrategiesResult{}, err
	}
	limit, offset, err := page(in.PageSize, in.PageToken, DefaultStrategyPageSize, MaxStrategyPageSize)
	if err != nil {
		return ListStrategiesResult{}, err
	}
	status := strategyStatus(in.Status)
	if status != "" && !slices.Contains(strategyStatuses, status) {
		return ListStrategiesResult{}, invalid("status", "unknown status")
	}
	rows, err := s.store.ListStrategies(ctx, StrategyFilter{OrgID: actor.OrgID, Status: status, Limit: limit, Offset: offset})
	if err != nil {
		return ListStrategiesResult{}, err
	}
	rows, next := nextToken(rows, limit, offset)
	out := make([]Strategy, 0, len(rows))
	for _, r := range rows {
		st, err := strategyFromRow(r)
		if err != nil {
			return ListStrategiesResult{}, err
		}
		out = append(out, st)
	}
	return ListStrategiesResult{Strategies: out, NextPageToken: next}, nil
}

// GetStrategy returns a strategy with its campaigns, newest first, capped.
func (s *service) GetStrategy(ctx context.Context, actor Actor, in GetStrategyInput) (StrategyDetail, error) {
	if err := s.admit(ctx, actor); err != nil {
		return StrategyDetail{}, err
	}
	if err := checkID("id", in.ID); err != nil {
		return StrategyDetail{}, err
	}
	row, err := s.store.GetStrategy(ctx, actor.OrgID, in.ID)
	if err != nil {
		return StrategyDetail{}, s.notFound(ctx, err, "strategy", in.ID)
	}
	st, err := strategyFromRow(row)
	if err != nil {
		return StrategyDetail{}, err
	}
	campaigns, err := s.store.ListCampaigns(ctx, CampaignFilter{OrgID: actor.OrgID, StrategyID: in.ID, Limit: MaxStrategyCampaigns + 1})
	if err != nil {
		return StrategyDetail{}, err
	}
	truncated := len(campaigns) > MaxStrategyCampaigns
	campaigns = campaigns[:min(len(campaigns), MaxStrategyCampaigns)]
	return StrategyDetail{Strategy: st, Campaigns: campaignsFromRows(campaigns), Truncated: truncated}, nil
}

// CreateStrategy creates a strategy; an agent's is always PROPOSED, sourced
// AGENT with its chat.
func (s *service) CreateStrategy(ctx context.Context, actor Actor, in CreateStrategyInput) (Strategy, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Strategy{}, err
	}
	status := strategyStatus(in.Status)
	if status == "" {
		status = StrategyProposed
	}
	if !slices.Contains(strategyStatuses, status) {
		return Strategy{}, invalid("status", "unknown status")
	}
	if status != StrategyProposed && !actor.Person() {
		return Strategy{}, personOnly("create a strategy that is not proposed")
	}
	if in.Category != "" && !slices.Contains(strategyCategories, in.Category) {
		return Strategy{}, invalid("category", "unknown category")
	}
	if err := firstErr(
		checkLen("name", in.Name, 1, maxStrategyNameLen),
		checkLen("goal_md", in.GoalMD, 0, MaxBodyLen),
		checkLen("target_metric", in.TargetMetric, 0, maxTargetMetricLen),
		checkLen("body_md", in.BodyMD, 0, MaxBodyLen),
		checkEvidence(in.Evidence),
		checkLibraryFields(in.LibraryKey, in.TailorAnswers, in.SuggestedWorkflowMD),
	); err != nil {
		return Strategy{}, err
	}
	start, end, err := strategyPeriod(in.PeriodStart, in.PeriodEnd)
	if err != nil {
		return Strategy{}, err
	}
	ev, err := evidenceJSON(in.Evidence)
	if err != nil {
		return Strategy{}, err
	}
	answers, err := tailorAnswersJSON(in.TailorAnswers)
	if err != nil {
		return Strategy{}, err
	}
	now := s.now()
	row := &store.GtmStrategy{
		OrgID:               actor.OrgID,
		Name:                in.Name,
		GoalMd:              in.GoalMD,
		TargetMetric:        in.TargetMetric,
		PeriodStart:         start,
		PeriodEnd:           end,
		Status:              storedStrategyStatus(status),
		Category:            strPtrOrNil(string(in.Category)),
		LibraryKey:          strPtrOrNil(in.LibraryKey),
		BodyMd:              in.BodyMD,
		Evidence:            ev,
		TailorAnswers:       answers,
		SuggestedWorkflowMd: in.SuggestedWorkflowMD,
		Revision:            1,
		CreatedBy:           actor.UserID,
		UpdatedBy:           actor.UserID,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	row.Source, row.SourceChatID = strategySource(actor)
	var out Strategy
	err = s.store.InTx(ctx, func(ctx context.Context) error {
		r := *row
		if err := s.store.CreateStrategy(ctx, &r); err != nil {
			return err
		}
		var err error
		out, err = strategyFromRow(&r)
		return err
	})
	return out, err
}

// strategySource is who proposes a strategy the actor creates, and from
// which chat.
func strategySource(actor Actor) (string, string) {
	if actor.Person() {
		return string(StrategySourceHuman), ""
	}
	return string(StrategySourceAgent), actor.ChatID
}

// UpdateStrategy edits a strategy or moves its status; an agent edits
// PROPOSED ones and moves one only to ARCHIVED (withdrawing it).
func (s *service) UpdateStrategy(ctx context.Context, actor Actor, in UpdateStrategyInput) (Strategy, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Strategy{}, err
	}
	if err := firstErr(checkID("id", in.ID), checkRevision(in.ExpectedRevision)); err != nil {
		return Strategy{}, err
	}
	var to StrategyStatus
	if in.Status != nil {
		to = strategyStatus(*in.Status)
	}
	var checks []error
	if in.Name != nil {
		checks = append(checks, checkLen("name", *in.Name, 1, maxStrategyNameLen))
	}
	if in.GoalMD != nil {
		checks = append(checks, checkLen("goal_md", *in.GoalMD, 0, MaxBodyLen))
	}
	if in.TargetMetric != nil {
		checks = append(checks, checkLen("target_metric", *in.TargetMetric, 0, maxTargetMetricLen))
	}
	if in.BodyMD != nil {
		checks = append(checks, checkLen("body_md", *in.BodyMD, 0, MaxBodyLen))
	}
	if in.Evidence != nil {
		checks = append(checks, checkEvidence(*in.Evidence))
	}
	if in.Status != nil && !slices.Contains(strategyStatuses, to) {
		checks = append(checks, invalid("status", "unknown status"))
	}
	if in.Category != nil && *in.Category != "" && !slices.Contains(strategyCategories, *in.Category) {
		checks = append(checks, invalid("category", "unknown category"))
	}
	var key, workflow string
	var answers []TailorAnswer
	if in.LibraryKey != nil {
		key = *in.LibraryKey
	}
	if in.TailorAnswers != nil {
		answers = *in.TailorAnswers
	}
	if in.SuggestedWorkflowMD != nil {
		workflow = *in.SuggestedWorkflowMD
	}
	checks = append(checks, checkLibraryFields(key, answers, workflow))
	if err := firstErr(checks...); err != nil {
		return Strategy{}, err
	}
	// Refused before any read: an agent never makes these moves.
	if !actor.Person() && in.Status != nil && to != StrategyProposed && to != StrategyArchived {
		return Strategy{}, personOnly("move a strategy to " + statusName(string(to), "GTM_STRATEGY_STATUS_"))
	}
	var out Strategy
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		row, err := s.store.GetStrategy(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "strategy", in.ID)
		}
		if row.Revision != in.ExpectedRevision {
			return conflict(in.ID, in.ExpectedRevision, row.Revision)
		}
		from := strategyStatus(StrategyStatus(row.Status))
		if !actor.Person() {
			if from != StrategyProposed {
				return personOnly("change a strategy that is not proposed")
			}
			if in.Status != nil && !agentMayMove(from, to, StrategySource(row.Source)) {
				if to == StrategyArchived {
					return personOnly("withdraw a proposal a person made")
				}
				return personOnly("move a strategy to " + statusName(string(to), "GTM_STRATEGY_STATUS_"))
			}
		}
		if in.Name != nil {
			row.Name = *in.Name
		}
		if in.GoalMD != nil {
			row.GoalMd = *in.GoalMD
		}
		if in.TargetMetric != nil {
			row.TargetMetric = *in.TargetMetric
		}
		start, end := dateString(row.PeriodStart), dateString(row.PeriodEnd)
		if in.PeriodStart != nil {
			start = *in.PeriodStart
		}
		if in.PeriodEnd != nil {
			end = *in.PeriodEnd
		}
		if row.PeriodStart, row.PeriodEnd, err = strategyPeriod(start, end); err != nil {
			return err
		}
		// A proposal stays stored as DRAFT (storedStrategyStatus).
		row.Status = storedStrategyStatus(from)
		if in.Status != nil {
			row.Status = storedStrategyStatus(to)
		}
		if in.Category != nil {
			row.Category = strPtrOrNil(string(*in.Category))
		}
		if in.BodyMD != nil {
			row.BodyMd = *in.BodyMD
		}
		if in.Evidence != nil {
			if row.Evidence, err = evidenceJSON(*in.Evidence); err != nil {
				return err
			}
		}
		if in.LibraryKey != nil {
			row.LibraryKey = strPtrOrNil(*in.LibraryKey)
		}
		if in.TailorAnswers != nil {
			if row.TailorAnswers, err = tailorAnswersJSON(*in.TailorAnswers); err != nil {
				return err
			}
		}
		if in.SuggestedWorkflowMD != nil {
			row.SuggestedWorkflowMd = *in.SuggestedWorkflowMD
		}
		row.UpdatedBy = actor.UserID
		row.UpdatedAt = s.now()
		if err := s.store.UpdateStrategy(ctx, row, in.ExpectedRevision); err != nil {
			return s.writeErr(err, in.ID, in.ExpectedRevision, func() (int32, error) {
				cur, err := s.store.GetStrategy(ctx, actor.OrgID, in.ID)
				if err != nil {
					return 0, err
				}
				return cur.Revision, nil
			})
		}
		stored, err := s.store.GetStrategy(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "strategy", in.ID)
		}
		out, err = strategyFromRow(stored)
		return err
	})
	return out, err
}

// strategyPeriod parses a period of real calendar dates, end not before
// start.
func strategyPeriod(start, end string) (*time.Time, *time.Time, error) {
	s, err := parseDate("period_start", start)
	if err != nil {
		return nil, nil, err
	}
	e, err := parseDate("period_end", end)
	if err != nil {
		return nil, nil, err
	}
	if s != nil && e != nil && e.Before(*s) {
		return nil, nil, invalid("period_end", "before period_start")
	}
	return s, e, nil
}

// checkStrategyLink is rule 2 for a campaign's strategy: "" (none) or a
// strategy of the org.
func (s *service) checkStrategyLink(ctx context.Context, orgID, id string) error {
	if id == "" {
		return nil
	}
	if _, err := s.store.GetStrategy(ctx, orgID, id); err != nil {
		if errors.Is(err, ErrNotFound) {
			return &LinkError{Field: "strategy_id", ID: id}
		}
		return err
	}
	return nil
}

// checkCampaignLink is rule 2 for a link: id is "" or a campaign of the org.
func (s *service) checkCampaignLink(ctx context.Context, orgID, id string) error {
	if id == "" {
		return nil
	}
	if _, err := s.store.GetCampaign(ctx, orgID, id); err != nil {
		if errors.Is(err, ErrNotFound) {
			return &LinkError{Field: "campaign_id", ID: id}
		}
		return err
	}
	return nil
}

// writeErr turns a store's bare ErrRevisionConflict (the row moved between
// the read and the write) into a *RevisionConflictError with the revision
// it is at now.
func (s *service) writeErr(err error, id string, expected int32, current func() (int32, error)) error {
	var typed *RevisionConflictError
	if !errors.Is(err, ErrRevisionConflict) || errors.As(err, &typed) {
		return err
	}
	rev, curErr := current()
	if curErr != nil {
		s.log.Warn("gtm: reading the revision of a conflicted row failed", "id", id, "error", curErr)
		return conflict(id, expected, 0)
	}
	return conflict(id, expected, rev)
}

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// checkLibraryFields is the strategy library rule for a strategy's fields: a
// library key the library holds (or none), at most MaxTailorAnswers answers,
// each with a question, and a suggested workflow within
// MaxSuggestedWorkflowLen.
func checkLibraryFields(key string, answers []TailorAnswer, workflow string) error {
	if key != "" {
		if _, ok := library.Get(key); !ok {
			return invalid("library_key", fmt.Sprintf("%q is not an entry of the strategy library", key))
		}
	}
	if len(answers) > MaxTailorAnswers {
		return invalid("tailor_answers", fmt.Sprintf("at most %d", MaxTailorAnswers))
	}
	for i, a := range answers {
		if err := firstErr(
			checkLen(fmt.Sprintf("tailor_answers[%d].question", i), a.Question, 1, MaxTailorAnswerLen),
			checkLen(fmt.Sprintf("tailor_answers[%d].answer", i), a.Answer, 0, MaxTailorAnswerLen),
		); err != nil {
			return err
		}
	}
	return checkLen("suggested_workflow_md", workflow, 0, MaxSuggestedWorkflowLen)
}
