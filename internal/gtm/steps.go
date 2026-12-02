// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/store"
)

// Campaign steps: a campaign's plan as a checklist (gtm_campaign_steps), in
// position order, each TODO, DOING, DONE or SKIPPED. A step's progress
// counter is derived from the campaign's rows when read (stepProgress), never
// stored.
//
// Who may do what: a person edits, adds and reorders steps and sets any
// status. An agent moves a TODO or DOING step forward (TODO -> DOING,
// TODO -> DONE, DOING -> DONE) and sets its note, and does nothing else to a
// step: a DONE or SKIPPED step is a person's; it may start a campaign's steps from a template
// (ApplyCampaignTemplate, CreateCampaign's TemplateKey), which writes only
// TODO steps to a campaign that has none.

// CampaignStepKind is what a step is about.
type CampaignStepKind string

// CampaignStepKind values.
const (
	StepKindFind     CampaignStepKind = "GTM_CAMPAIGN_STEP_KIND_FIND"
	StepKindResearch CampaignStepKind = "GTM_CAMPAIGN_STEP_KIND_RESEARCH"
	StepKindDraft    CampaignStepKind = "GTM_CAMPAIGN_STEP_KIND_DRAFT"
	StepKindApprove  CampaignStepKind = "GTM_CAMPAIGN_STEP_KIND_APPROVE"
	StepKindSend     CampaignStepKind = "GTM_CAMPAIGN_STEP_KIND_SEND"
	StepKindFollowUp CampaignStepKind = "GTM_CAMPAIGN_STEP_KIND_FOLLOW_UP"
	StepKindTrack    CampaignStepKind = "GTM_CAMPAIGN_STEP_KIND_TRACK"
	StepKindCRM      CampaignStepKind = "GTM_CAMPAIGN_STEP_KIND_CRM"
	StepKindPublish  CampaignStepKind = "GTM_CAMPAIGN_STEP_KIND_PUBLISH"
	StepKindLearn    CampaignStepKind = "GTM_CAMPAIGN_STEP_KIND_LEARN"
	StepKindCustom   CampaignStepKind = "GTM_CAMPAIGN_STEP_KIND_CUSTOM"
)

// CampaignStepStatus is where a step stands.
type CampaignStepStatus string

// CampaignStepStatus values.
const (
	StepTodo    CampaignStepStatus = "GTM_CAMPAIGN_STEP_STATUS_TODO"
	StepDoing   CampaignStepStatus = "GTM_CAMPAIGN_STEP_STATUS_DOING"
	StepDone    CampaignStepStatus = "GTM_CAMPAIGN_STEP_STATUS_DONE"
	StepSkipped CampaignStepStatus = "GTM_CAMPAIGN_STEP_STATUS_SKIPPED"
)

var (
	stepKinds = []CampaignStepKind{
		StepKindFind, StepKindResearch, StepKindDraft, StepKindApprove, StepKindSend, StepKindFollowUp,
		StepKindTrack, StepKindCRM, StepKindPublish, StepKindLearn, StepKindCustom,
	}
	stepStatuses = []CampaignStepStatus{StepTodo, StepDoing, StepDone, StepSkipped}
	// agentStepStatuses are the statuses an agent may move a step to.
	agentStepStatuses = []CampaignStepStatus{StepDoing, StepDone}
)

const (
	// MaxCampaignSteps caps a campaign's steps, and a template's.
	MaxCampaignSteps = 50
	// MaxStepNoteLen caps a step's note.
	MaxStepNoteLen = 2000
	// MaxDirectionLen caps a campaign's direction_md.
	MaxDirectionLen = 20000
)

var (
	// ErrCampaignHasSteps is a template applied to a campaign that already
	// has steps (FailedPrecondition): applying never replaces a checklist.
	ErrCampaignHasSteps = svcerr.FailedPrecondition("the campaign already has steps; edit them instead")
	// ErrTooManySteps is a step past MaxCampaignSteps (ResourceExhausted).
	ErrTooManySteps = svcerr.ResourceExhausted("the campaign has the most steps allowed")
	// ErrTooManyTemplates is a template past MaxCampaignTemplates
	// (ResourceExhausted).
	ErrTooManyTemplates = svcerr.ResourceExhausted("the org has the most campaign templates allowed")
)

// CampaignStep is one step of a campaign's checklist.
type CampaignStep struct {
	ID            string
	OrgID         string
	CampaignID    string
	Position      int32
	Title         string
	DescriptionMD string
	Kind          CampaignStepKind
	Status        CampaignStepStatus
	Note          string
	// DoneBy and DoneAt are set while DONE only.
	DoneBy    string
	DoneAt    *time.Time
	Revision  int32
	CreatedBy string
	UpdatedBy string
	CreatedAt time.Time
	UpdatedAt time.Time
	// Progress is the kind's derived counter; nil for a kind with none.
	Progress *StepProgress
}

// StepProgress is a derived counter: Done of Total, in Unit. Total 0 is a
// running count with no denominator.
type StepProgress struct {
	Done  int
	Total int
	Unit  string
}

// ListCampaignStepsInput is the input to Service.ListCampaignSteps.
type ListCampaignStepsInput struct {
	CampaignID string
}

// UpdateCampaignStepInput is the input to Service.UpdateCampaignStep. A nil
// field is left alone.
type UpdateCampaignStepInput struct {
	ID               string
	ExpectedRevision int32
	Title            *string
	DescriptionMD    *string
	Kind             *CampaignStepKind
	Status           *CampaignStepStatus
	Note             *string
}

// StepRef names a step at the revision read.
type StepRef struct {
	ID               string
	ExpectedRevision int32
}

// ReorderCampaignStepsInput is the input to Service.ReorderCampaignSteps:
// every step of the campaign, once, in the new order.
type ReorderCampaignStepsInput struct {
	CampaignID string
	Steps      []StepRef
}

// AddCampaignStepInput is the input to Service.AddCampaignStep.
type AddCampaignStepInput struct {
	CampaignID    string
	Title         string
	DescriptionMD string
	// Kind "" is CUSTOM.
	Kind CampaignStepKind
}

// ListCampaignSteps lists a campaign's steps in order, with their counters.
func (s *service) ListCampaignSteps(ctx context.Context, actor Actor, in ListCampaignStepsInput) ([]CampaignStep, error) {
	if err := s.admit(ctx, actor); err != nil {
		return nil, err
	}
	if err := checkID("campaign_id", in.CampaignID); err != nil {
		return nil, err
	}
	if _, err := s.store.GetCampaign(ctx, actor.OrgID, in.CampaignID); err != nil {
		return nil, s.notFound(ctx, err, "campaign", in.CampaignID)
	}
	return s.campaignSteps(ctx, actor.OrgID, in.CampaignID)
}

// UpdateCampaignStep edits a step. An agent only moves a TODO or DOING step
// forward (TODO -> DOING, TODO -> DONE, DOING -> DONE) and sets its note
// (agentStepChange).
func (s *service) UpdateCampaignStep(ctx context.Context, actor Actor, in UpdateCampaignStepInput) (CampaignStep, error) {
	if err := s.admit(ctx, actor); err != nil {
		return CampaignStep{}, err
	}
	if err := firstErr(checkID("id", in.ID), checkRevision(in.ExpectedRevision)); err != nil {
		return CampaignStep{}, err
	}
	var checks []error
	if in.Title != nil {
		checks = append(checks, checkLen("title", *in.Title, 1, MaxTitleLen))
	}
	if in.DescriptionMD != nil {
		checks = append(checks, checkLen("description_md", *in.DescriptionMD, 0, MaxShortTextLen))
	}
	if in.Kind != nil && !slices.Contains(stepKinds, *in.Kind) {
		checks = append(checks, invalid("kind", "unknown kind"))
	}
	if in.Status != nil && !slices.Contains(stepStatuses, *in.Status) {
		checks = append(checks, invalid("status", "unknown status"))
	}
	if in.Note != nil {
		checks = append(checks, checkLen("note", *in.Note, 0, MaxStepNoteLen))
	}
	if err := firstErr(checks...); err != nil {
		return CampaignStep{}, err
	}
	if !actor.Person() {
		if in.Title != nil || in.DescriptionMD != nil || in.Kind != nil {
			return CampaignStep{}, personOnly("change a campaign step's title, description or kind")
		}
		if in.Status != nil && !slices.Contains(agentStepStatuses, *in.Status) {
			return CampaignStep{}, personOnly("move a campaign step to TODO or SKIPPED")
		}
	}
	var out CampaignStep
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		row, err := s.store.GetCampaignStep(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "campaign step", in.ID)
		}
		if row.Revision != in.ExpectedRevision {
			return conflict(in.ID, in.ExpectedRevision, row.Revision)
		}
		if !actor.Person() {
			if err := agentStepChange(CampaignStepStatus(row.Status)); err != nil {
				return err
			}
		}
		now := s.now()
		if in.Title != nil {
			row.Title = *in.Title
		}
		if in.DescriptionMD != nil {
			row.DescriptionMd = *in.DescriptionMD
		}
		if in.Kind != nil {
			row.Kind = string(*in.Kind)
		}
		if in.Note != nil {
			row.Note = *in.Note
		}
		if in.Status != nil && CampaignStepStatus(row.Status) != *in.Status {
			row.Status = string(*in.Status)
			if *in.Status == StepDone {
				row.DoneBy, row.DoneAt = actor.UserID, &now
			} else {
				row.DoneBy, row.DoneAt = "", nil
			}
		}
		row.UpdatedBy = actor.UserID
		row.UpdatedAt = now
		if err := s.store.UpdateCampaignStep(ctx, row, in.ExpectedRevision); err != nil {
			return s.writeErr(err, in.ID, in.ExpectedRevision, func() (int32, error) {
				cur, err := s.store.GetCampaignStep(ctx, actor.OrgID, in.ID)
				if err != nil {
					return 0, err
				}
				return cur.Revision, nil
			})
		}
		stored, err := s.store.GetCampaignStep(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "campaign step", in.ID)
		}
		steps, err := s.withProgress(ctx, actor.OrgID, stored.CampaignID, []*store.GtmCampaignStep{stored})
		if err != nil {
			return err
		}
		out = steps[0]
		return nil
	})
	if err != nil {
		return CampaignStep{}, err
	}
	return out, nil
}

// ReorderCampaignSteps puts every step of a campaign in a new order: a
// person's act.
func (s *service) ReorderCampaignSteps(ctx context.Context, actor Actor, in ReorderCampaignStepsInput) ([]CampaignStep, error) {
	if err := s.admit(ctx, actor); err != nil {
		return nil, err
	}
	if err := checkID("campaign_id", in.CampaignID); err != nil {
		return nil, err
	}
	if !actor.Person() {
		return nil, personOnly("reorder a campaign's steps")
	}
	if len(in.Steps) == 0 || len(in.Steps) > MaxCampaignSteps {
		return nil, invalid("steps", fmt.Sprintf("1 to %d", MaxCampaignSteps))
	}
	seen := map[string]bool{}
	for _, ref := range in.Steps {
		if err := firstErr(checkID("steps.id", ref.ID), checkRevision(ref.ExpectedRevision)); err != nil {
			return nil, err
		}
		if seen[ref.ID] {
			return nil, invalid("steps", "each step once")
		}
		seen[ref.ID] = true
	}
	var out []CampaignStep
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		if _, err := s.store.GetCampaign(ctx, actor.OrgID, in.CampaignID); err != nil {
			return s.notFound(ctx, err, "campaign", in.CampaignID)
		}
		rows, err := s.store.ListCampaignSteps(ctx, actor.OrgID, in.CampaignID)
		if err != nil {
			return err
		}
		byID := make(map[string]*store.GtmCampaignStep, len(rows))
		for _, r := range rows {
			byID[r.ID] = r
		}
		if len(rows) != len(in.Steps) {
			return invalid("steps", "every step of the campaign, each once")
		}
		for _, ref := range in.Steps {
			r, ok := byID[ref.ID]
			if !ok {
				return &LinkError{Field: "steps.id", ID: ref.ID}
			}
			if r.Revision != ref.ExpectedRevision {
				return conflict(ref.ID, ref.ExpectedRevision, r.Revision)
			}
		}
		now := s.now()
		for i, ref := range in.Steps {
			r := byID[ref.ID]
			pos := int32(i + 1) //nolint:gosec // at most MaxCampaignSteps
			if r.Position == pos {
				continue
			}
			r.Position, r.UpdatedBy, r.UpdatedAt = pos, actor.UserID, now
			// The (campaign, position) key is checked at commit, so steps
			// may pass through each other's positions here.
			if err := s.store.UpdateCampaignStep(ctx, r, ref.ExpectedRevision); err != nil {
				return s.writeErr(err, ref.ID, ref.ExpectedRevision, func() (int32, error) {
					cur, err := s.store.GetCampaignStep(ctx, actor.OrgID, ref.ID)
					if err != nil {
						return 0, err
					}
					return cur.Revision, nil
				})
			}
		}
		out, err = s.campaignSteps(ctx, actor.OrgID, in.CampaignID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// AddCampaignStep adds a TODO step at the end of a campaign's order: a
// person's act.
func (s *service) AddCampaignStep(ctx context.Context, actor Actor, in AddCampaignStepInput) (CampaignStep, error) {
	if err := s.admit(ctx, actor); err != nil {
		return CampaignStep{}, err
	}
	kind := in.Kind
	if kind == "" {
		kind = StepKindCustom
	}
	if err := firstErr(
		checkID("campaign_id", in.CampaignID),
		checkLen("title", in.Title, 1, MaxTitleLen),
		checkLen("description_md", in.DescriptionMD, 0, MaxShortTextLen),
	); err != nil {
		return CampaignStep{}, err
	}
	if !slices.Contains(stepKinds, kind) {
		return CampaignStep{}, invalid("kind", "unknown kind")
	}
	if !actor.Person() {
		return CampaignStep{}, personOnly("add a campaign step")
	}
	var out CampaignStep
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		if _, err := s.store.GetCampaign(ctx, actor.OrgID, in.CampaignID); err != nil {
			return s.notFound(ctx, err, "campaign", in.CampaignID)
		}
		rows, err := s.store.ListCampaignSteps(ctx, actor.OrgID, in.CampaignID)
		if err != nil {
			return err
		}
		if len(rows) >= MaxCampaignSteps {
			return ErrTooManySteps
		}
		var last int32
		for _, r := range rows {
			last = max(last, r.Position)
		}
		now := s.now()
		row := &store.GtmCampaignStep{
			ID:            ulid.Make().String(),
			OrgID:         actor.OrgID,
			CampaignID:    in.CampaignID,
			Position:      last + 1,
			Title:         in.Title,
			DescriptionMd: in.DescriptionMD,
			Kind:          string(kind),
			Status:        string(StepTodo),
			Revision:      1,
			CreatedBy:     actor.UserID,
			UpdatedBy:     actor.UserID,
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		if err := s.store.CreateCampaignSteps(ctx, []*store.GtmCampaignStep{row}); err != nil {
			return err
		}
		steps, err := s.withProgress(ctx, actor.OrgID, in.CampaignID, []*store.GtmCampaignStep{row})
		if err != nil {
			return err
		}
		out = steps[0]
		return nil
	})
	if err != nil {
		return CampaignStep{}, err
	}
	return out, nil
}

// agentStepChange is an agent's rule on a step it read at status from: it
// touches (status or note) only a TODO or DOING step. With the target
// statuses UpdateCampaignStep already holds to DOING and DONE, its moves
// are TODO -> DOING, TODO -> DONE and DOING -> DONE (DOING -> DOING changes
// only the note). Reopening a DONE step, un-skipping one, or a note on
// either is a person's.
func agentStepChange(from CampaignStepStatus) error {
	switch from {
	case StepTodo, StepDoing:
		return nil
	case StepDone:
		return personOnly("change a DONE campaign step (reopen it or edit its note)")
	}
	return personOnly("change a SKIPPED campaign step")
}

// campaignSteps is a campaign's steps in order, with their counters.
func (s *service) campaignSteps(ctx context.Context, orgID, campaignID string) ([]CampaignStep, error) {
	rows, err := s.store.ListCampaignSteps(ctx, orgID, campaignID)
	if err != nil {
		return nil, err
	}
	return s.withProgress(ctx, orgID, campaignID, rows)
}

// withProgress is rows as CampaignSteps, each with its kind's counter over
// the campaign's tally.
func (s *service) withProgress(ctx context.Context, orgID, campaignID string, rows []*store.GtmCampaignStep) ([]CampaignStep, error) {
	out := make([]CampaignStep, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	t, err := s.campaignTally(ctx, orgID, campaignID)
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		st := campaignStepFromRow(r)
		st.Progress = stepProgress(st.Kind, t)
		out = append(out, st)
	}
	return out, nil
}

// tally is what a campaign's step counters are derived from: its items by
// format and status, and its contacts by status.
//
// The follow-ups PR (N8) adds what StepKindFollowUp counts here. Nothing
// else changes: counters are never stored.
type tally struct {
	items    []ItemCount
	contacts []ContactCount
}

func (s *service) campaignTally(ctx context.Context, orgID, campaignID string) (tally, error) {
	counts, err := s.store.CampaignItemCounts(ctx, orgID, campaignID)
	if err != nil {
		return tally{}, err
	}
	contacts, err := s.store.CampaignContactCounts(ctx, orgID, campaignID)
	if err != nil {
		return tally{}, err
	}
	return tally{items: counts, contacts: contacts}, nil
}

// contactProgress is the FIND and RESEARCH counters over the campaign's
// contacts, nil while it has none:
//
//   - FIND: every contact in the campaign, a running count ("found").
//   - RESEARCH: those researched or past it (RESEARCHED, DRAFTED, SENT,
//     REPLIED, MEETING) of every one but NOT_A_FIT ("12/40 researched").
func contactProgress(kind CampaignStepKind, t tally) *StepProgress {
	var all, live, researched int
	for _, c := range t.contacts {
		all += c.Count
		if c.Status != ProspectNotAFit {
			live += c.Count
		}
		if prospectRank(c.Status) >= prospectRank(ProspectResearched) {
			researched += c.Count
		}
	}
	switch {
	case all == 0:
		return nil
	case kind == StepKindFind:
		return &StepProgress{Done: all, Unit: "found"}
	}
	return &StepProgress{Done: researched, Total: live, Unit: "researched"}
}

// stepProgress is kind's counter over t, or nil for a kind with none yet.
//
//   - FIND, RESEARCH: the campaign's contacts (contactProgress).
//   - DRAFT: every item of the campaign, a running count ("drafted").
//   - APPROVE: items approved or past it (APPROVED, SCHEDULED, SENT,
//     PUBLISHED) of every item but a PAUSED one.
//   - SEND: SENT of the email-type items but PAUSED ones.
//   - PUBLISH: PUBLISHED of the other items but PAUSED ones.
func stepProgress(kind CampaignStepKind, t tally) *StepProgress {
	if kind == StepKindFind || kind == StepKindResearch {
		return contactProgress(kind, t)
	}
	count := func(keep func(ItemCount) bool) int {
		n := 0
		for _, c := range t.items {
			if keep(c) {
				n += c.Count
			}
		}
		return n
	}
	live := func(c ItemCount) bool { return c.Status != ItemPaused }
	approved := func(c ItemCount) bool {
		return c.Status == ItemApproved || c.Status == ItemScheduled || c.Status == ItemSent || c.Status == ItemPublished
	}
	switch kind {
	case StepKindDraft:
		return &StepProgress{Done: count(func(ItemCount) bool { return true }), Unit: "drafted"}
	case StepKindApprove:
		return &StepProgress{Done: count(approved), Total: count(live), Unit: "approved"}
	case StepKindSend:
		email := func(c ItemCount) bool { return c.Format.EmailType() && live(c) }
		return &StepProgress{
			Done:  count(func(c ItemCount) bool { return email(c) && c.Status == ItemSent }),
			Total: count(email),
			Unit:  "sent",
		}
	case StepKindPublish:
		post := func(c ItemCount) bool { return !c.Format.EmailType() && live(c) }
		return &StepProgress{
			Done:  count(func(c ItemCount) bool { return post(c) && c.Status == ItemPublished }),
			Total: count(post),
			Unit:  "published",
		}
	}
	return nil
}

func campaignStepFromRow(r *store.GtmCampaignStep) CampaignStep {
	return CampaignStep{
		ID:            r.ID,
		OrgID:         r.OrgID,
		CampaignID:    r.CampaignID,
		Position:      r.Position,
		Title:         r.Title,
		DescriptionMD: r.DescriptionMd,
		Kind:          CampaignStepKind(r.Kind),
		Status:        CampaignStepStatus(r.Status),
		Note:          r.Note,
		DoneBy:        r.DoneBy,
		DoneAt:        r.DoneAt,
		Revision:      r.Revision,
		CreatedBy:     r.CreatedBy,
		UpdatedBy:     r.UpdatedBy,
		CreatedAt:     r.CreatedAt,
		UpdatedAt:     r.UpdatedAt,
	}
}

// ActorKindName is an ActorKind as its stored GtmActorKind value name.
type ActorKindName string

// ActorKindName values.
const (
	ActorKindNamePerson ActorKindName = "GTM_ACTOR_KIND_PERSON"
	ActorKindNameAgent  ActorKindName = "GTM_ACTOR_KIND_AGENT"
)

// kindName is a's kind as its stored name.
func (a Actor) kindName() ActorKindName {
	if a.Person() {
		return ActorKindNamePerson
	}
	return ActorKindNameAgent
}

// checkDirectionWriter is who may set or replace a campaign's direction: a
// person always, an agent only while the campaign is DRAFT (status is the
// campaign's, before and after the write). The direction steers every
// linked workflow's next run, so once a campaign is live an agent proposes
// a new one and a person applies it.
func checkDirectionWriter(actor Actor, statuses ...CampaignStatus) error {
	if actor.Person() {
		return nil
	}
	for _, st := range statuses {
		if st != CampaignDraft {
			return personOnly("change the direction of a campaign that is not DRAFT; propose the new direction in the chat for a person to apply")
		}
	}
	return nil
}

// setDirection writes md as row's direction, stamped with who and when.
func setDirection(row *store.GtmCampaign, actor Actor, md string, now time.Time) {
	row.DirectionMd = md
	row.DirectionUpdatedBy = actor.UserID
	row.DirectionUpdatedByKind = string(actor.kindName())
	row.DirectionUpdatedAt = &now
}

// checkDirection is a campaign direction's rule.
func checkDirection(v string) error {
	return checkLen("direction_md", v, 0, MaxDirectionLen)
}
