// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/reliant-labs/reliant/internal/store"
)

// Campaign templates: the steps a campaign starts with (gtm_campaign_templates).
// They are runtime data. An org is given the defaults (DefaultCampaignTemplates)
// on its first template read or use, as channels are seeded, and a person
// edits them from then on; the Go constants below are only that first seed.

// CampaignTemplateSource is where a template came from.
type CampaignTemplateSource string

// CampaignTemplateSource values.
const (
	CampaignTemplateSourceSeed   CampaignTemplateSource = "GTM_CAMPAIGN_TEMPLATE_SOURCE_SEED"
	CampaignTemplateSourcePerson CampaignTemplateSource = "GTM_CAMPAIGN_TEMPLATE_SOURCE_PERSON"
)

// Template keys the seed holds.
const (
	TemplateOutreach = "outreach"
	TemplateBlogPost = "blog-post"
)

const (
	// MaxCampaignTemplates caps an org's templates.
	MaxCampaignTemplates = 100
	// MaxTemplateNameLen caps a template's name.
	MaxTemplateNameLen = 200
)

var templateKey = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// TemplateStep is one step a template starts a campaign with.
type TemplateStep struct {
	Title         string           `json:"title"`
	DescriptionMD string           `json:"description_md,omitempty"`
	Kind          CampaignStepKind `json:"kind"`
}

// CampaignTemplate is one of the org's campaign templates.
type CampaignTemplate struct {
	ID            string
	OrgID         string
	Key           string
	Name          string
	DescriptionMD string
	Steps         []TemplateStep
	// DefaultFormats are planned by a campaign created from it that names
	// none.
	DefaultFormats []ItemFormat
	Source         CampaignTemplateSource
	Revision       int32
	CreatedBy      string
	UpdatedBy      string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// ListCampaignTemplatesResult is the result of Service.ListCampaignTemplates.
type ListCampaignTemplatesResult struct {
	// Templates are by key.
	Templates []CampaignTemplate
}

// UpsertCampaignTemplateInput is the input to Service.UpsertCampaignTemplate:
// the whole template.
type UpsertCampaignTemplateInput struct {
	Key string
	// ExpectedRevision 0 creates it; otherwise the revision read.
	ExpectedRevision int32
	Name             string
	DescriptionMD    string
	Steps            []TemplateStep
	DefaultFormats   []ItemFormat
}

// UpsertCampaignTemplateResult is the result of Service.UpsertCampaignTemplate.
type UpsertCampaignTemplateResult struct {
	Template CampaignTemplate
	Created  bool
}

// ApplyCampaignTemplateInput is the input to Service.ApplyCampaignTemplate.
type ApplyCampaignTemplateInput struct {
	CampaignID  string
	TemplateKey string
}

// DefaultCampaignTemplate is one template every org starts with.
type DefaultCampaignTemplate struct {
	Key            string
	Name           string
	DescriptionMD  string
	Steps          []TemplateStep
	DefaultFormats []ItemFormat
}

// defaultCampaignTemplates are what the service seeds for an org with no
// template yet. Generic on purpose: no positioning, voice or facts.
var defaultCampaignTemplates = []DefaultCampaignTemplate{
	{
		Key:            TemplateOutreach,
		Name:           "Outreach",
		DescriptionMD:  "Find the right people, write to each of them, follow up, and learn from what worked.",
		DefaultFormats: []ItemFormat{FormatColdOutreach},
		Steps: []TemplateStep{
			{Title: "Define angle and segments", Kind: StepKindCustom, DescriptionMD: "Who this campaign is for, split into segments, and the angle each segment hears."},
			{Title: "Find target companies", Kind: StepKindFind, DescriptionMD: "Companies that fit each segment."},
			{Title: "Find contacts", Kind: StepKindFind, DescriptionMD: "The right person at each company, with a work email."},
			{Title: "Research each", Kind: StepKindResearch, DescriptionMD: "A short note per contact: what they do, and why this is relevant to them now."},
			{Title: "Draft tailored emails", Kind: StepKindDraft, DescriptionMD: "One email per contact, from the angle and the research."},
			{Title: "Approve or auto-approve", Kind: StepKindApprove, DescriptionMD: "A person approves each email, or an auto-approve rule does."},
			{Title: "Send", Kind: StepKindSend},
			{Title: "Follow up (day 3, day 7)", Kind: StepKindFollowUp, DescriptionMD: "In the same thread, unless they replied."},
			{Title: "Track replies and book meetings", Kind: StepKindTrack},
			{Title: "Sync to CRM", Kind: StepKindCRM},
			{Title: "Review: learn from edits", Kind: StepKindLearn, DescriptionMD: "What people changed in the drafts, and what to do differently next time."},
		},
	},
	{
		Key:            TemplateBlogPost,
		Name:           "Blog post",
		DescriptionMD:  "Write a post, publish it on the site, share it and measure it.",
		DefaultFormats: []ItemFormat{FormatLongPost, FormatShortPost},
		Steps: []TemplateStep{
			{Title: "Outline", Kind: StepKindCustom},
			{Title: "Draft", Kind: StepKindDraft},
			{Title: "Claims check", Kind: StepKindCustom, DescriptionMD: "Every number, price and comparison matches a verified claim."},
			{Title: "Review", Kind: StepKindApprove},
			{Title: "Open the site PR", Kind: StepKindPublish},
			{Title: "Merge", Kind: StepKindPublish},
			{Title: "Record the URL", Kind: StepKindPublish},
			{Title: "Share on Hacker News and Reddit", Kind: StepKindPublish},
			{Title: "Measure", Kind: StepKindTrack},
		},
	},
}

// DefaultCampaignTemplates returns the templates the service seeds for an
// org with no template yet. The result is a copy.
func DefaultCampaignTemplates() []DefaultCampaignTemplate {
	out := make([]DefaultCampaignTemplate, len(defaultCampaignTemplates))
	for i, d := range defaultCampaignTemplates {
		d.Steps = slices.Clone(d.Steps)
		d.DefaultFormats = slices.Clone(d.DefaultFormats)
		out[i] = d
	}
	return out
}

// ensureCampaignTemplates seeds the defaults for an org with no template
// yet. It is idempotent: a second call, or a race, inserts nothing (ON
// CONFLICT).
func (s *service) ensureCampaignTemplates(ctx context.Context, orgID string) error {
	n, err := s.store.CountCampaignTemplates(ctx, orgID)
	if err != nil || n > 0 {
		return err
	}
	now := s.now()
	rows := make([]*store.GtmCampaignTemplate, 0, len(defaultCampaignTemplates))
	for _, d := range defaultCampaignTemplates {
		steps, err := templateStepsJSON(d.Steps)
		if err != nil {
			return err
		}
		rows = append(rows, &store.GtmCampaignTemplate{
			ID:             ulid.Make().String(),
			OrgID:          orgID,
			Key:            d.Key,
			Name:           d.Name,
			DescriptionMd:  d.DescriptionMD,
			Steps:          steps,
			DefaultFormats: formatNames(d.DefaultFormats),
			Source:         string(CampaignTemplateSourceSeed),
			Revision:       1,
			CreatedAt:      now,
			UpdatedAt:      now,
		})
	}
	return s.store.InTx(ctx, func(ctx context.Context) error {
		return s.store.SeedCampaignTemplates(ctx, rows)
	})
}

// ListCampaignTemplates lists the org's templates by key, seeding the
// defaults first.
func (s *service) ListCampaignTemplates(ctx context.Context, actor Actor) (ListCampaignTemplatesResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ListCampaignTemplatesResult{}, err
	}
	if err := s.ensureCampaignTemplates(ctx, actor.OrgID); err != nil {
		return ListCampaignTemplatesResult{}, err
	}
	rows, err := s.store.ListCampaignTemplates(ctx, actor.OrgID, MaxCampaignTemplates)
	if err != nil {
		return ListCampaignTemplatesResult{}, err
	}
	out := make([]CampaignTemplate, 0, len(rows))
	for _, r := range rows {
		t, err := campaignTemplateFromRow(r)
		if err != nil {
			return ListCampaignTemplatesResult{}, err
		}
		out = append(out, t)
	}
	return ListCampaignTemplatesResult{Templates: out}, nil
}

// UpsertCampaignTemplate creates or replaces a template whole: a person's
// act.
func (s *service) UpsertCampaignTemplate(ctx context.Context, actor Actor, in UpsertCampaignTemplateInput) (UpsertCampaignTemplateResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return UpsertCampaignTemplateResult{}, err
	}
	if !actor.Person() {
		return UpsertCampaignTemplateResult{}, personOnly("change a campaign template")
	}
	if in.ExpectedRevision < 0 {
		return UpsertCampaignTemplateResult{}, invalid("expected_revision", "0 to create, else the revision read")
	}
	if err := firstErr(
		checkTemplateKey(in.Key),
		checkLen("name", in.Name, 1, MaxTemplateNameLen),
		checkLen("description_md", in.DescriptionMD, 0, MaxShortTextLen),
		checkTemplateSteps(in.Steps),
		checkFormatsOnce("default_formats", in.DefaultFormats),
	); err != nil {
		return UpsertCampaignTemplateResult{}, err
	}
	steps, err := templateStepsJSON(in.Steps)
	if err != nil {
		return UpsertCampaignTemplateResult{}, err
	}
	var out UpsertCampaignTemplateResult
	err = s.store.InTx(ctx, func(ctx context.Context) error {
		// The defaults first, so a key they take is a conflict now rather
		// than a seed that silently skips it later.
		if err := s.ensureCampaignTemplates(ctx, actor.OrgID); err != nil {
			return err
		}
		now := s.now()
		row, err := s.store.GetCampaignTemplateByKey(ctx, actor.OrgID, in.Key)
		switch {
		case errors.Is(err, ErrNotFound):
			if in.ExpectedRevision != 0 {
				return s.notFound(ctx, err, "campaign template", in.Key)
			}
			n, err := s.store.CountCampaignTemplates(ctx, actor.OrgID)
			if err != nil {
				return err
			}
			if n >= MaxCampaignTemplates {
				return ErrTooManyTemplates
			}
			row = &store.GtmCampaignTemplate{
				ID:        ulid.Make().String(),
				OrgID:     actor.OrgID,
				Key:       in.Key,
				Source:    string(CampaignTemplateSourcePerson),
				Revision:  1,
				CreatedBy: actor.UserID,
				CreatedAt: now,
			}
			setTemplateFields(row, in, steps, actor.UserID, now)
			if err := s.store.CreateCampaignTemplate(ctx, row); err != nil {
				return err
			}
			out.Created = true
		case err != nil:
			return err
		default:
			if row.Revision != in.ExpectedRevision {
				return conflict(row.ID, in.ExpectedRevision, row.Revision)
			}
			setTemplateFields(row, in, steps, actor.UserID, now)
			if err := s.store.UpdateCampaignTemplate(ctx, row, in.ExpectedRevision); err != nil {
				return s.writeErr(err, row.ID, in.ExpectedRevision, func() (int32, error) {
					cur, err := s.store.GetCampaignTemplateByKey(ctx, actor.OrgID, in.Key)
					if err != nil {
						return 0, err
					}
					return cur.Revision, nil
				})
			}
		}
		stored, err := s.store.GetCampaignTemplateByKey(ctx, actor.OrgID, in.Key)
		if err != nil {
			return s.notFound(ctx, err, "campaign template", in.Key)
		}
		out.Template, err = campaignTemplateFromRow(stored)
		return err
	})
	if err != nil {
		return UpsertCampaignTemplateResult{}, err
	}
	return out, nil
}

func setTemplateFields(row *store.GtmCampaignTemplate, in UpsertCampaignTemplateInput, steps json.RawMessage, userID string, now time.Time) {
	row.Name = in.Name
	row.DescriptionMd = in.DescriptionMD
	row.Steps = steps
	row.DefaultFormats = formatNames(in.DefaultFormats)
	row.UpdatedBy = userID
	row.UpdatedAt = now
}

// ApplyCampaignTemplate gives a campaign with no steps the template's steps.
func (s *service) ApplyCampaignTemplate(ctx context.Context, actor Actor, in ApplyCampaignTemplateInput) ([]CampaignStep, error) {
	if err := s.admit(ctx, actor); err != nil {
		return nil, err
	}
	if err := firstErr(checkID("campaign_id", in.CampaignID), checkTemplateKey(in.TemplateKey)); err != nil {
		return nil, err
	}
	var out []CampaignStep
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		if _, err := s.store.GetCampaign(ctx, actor.OrgID, in.CampaignID); err != nil {
			return s.notFound(ctx, err, "campaign", in.CampaignID)
		}
		tpl, err := s.templateForApply(ctx, actor.OrgID, in.TemplateKey)
		if err != nil {
			return err
		}
		if err := s.applyTemplateSteps(ctx, actor, in.CampaignID, tpl); err != nil {
			return err
		}
		out, err = s.campaignSteps(ctx, actor.OrgID, in.CampaignID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// templateForApply is the org's template key, seeding the defaults first; a
// key the org does not hold is a *LinkError (NotFound).
func (s *service) templateForApply(ctx context.Context, orgID, key string) (CampaignTemplate, error) {
	if err := s.ensureCampaignTemplates(ctx, orgID); err != nil {
		return CampaignTemplate{}, err
	}
	row, err := s.store.GetCampaignTemplateByKey(ctx, orgID, key)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return CampaignTemplate{}, &LinkError{Field: "template_key", ID: key}
		}
		return CampaignTemplate{}, err
	}
	return campaignTemplateFromRow(row)
}

// applyTemplateSteps inserts tpl's steps, all TODO, into a campaign that has
// none (ErrCampaignHasSteps otherwise). It runs inside the caller's
// transaction.
func (s *service) applyTemplateSteps(ctx context.Context, actor Actor, campaignID string, tpl CampaignTemplate) error {
	n, err := s.store.CountCampaignSteps(ctx, actor.OrgID, campaignID)
	if err != nil {
		return err
	}
	if n > 0 {
		return ErrCampaignHasSteps
	}
	now := s.now()
	rows := make([]*store.GtmCampaignStep, 0, len(tpl.Steps))
	for i, st := range tpl.Steps {
		rows = append(rows, &store.GtmCampaignStep{
			ID:            ulid.Make().String(),
			OrgID:         actor.OrgID,
			CampaignID:    campaignID,
			Position:      int32(i + 1), //nolint:gosec // at most MaxCampaignSteps
			Title:         st.Title,
			DescriptionMd: st.DescriptionMD,
			Kind:          string(st.Kind),
			Status:        string(StepTodo),
			Revision:      1,
			CreatedBy:     actor.UserID,
			UpdatedBy:     actor.UserID,
			CreatedAt:     now,
			UpdatedAt:     now,
		})
	}
	return s.store.CreateCampaignSteps(ctx, rows)
}

func checkTemplateKey(key string) error {
	if !templateKey.MatchString(key) {
		return invalid("template_key", "a slug: lowercase letters, digits and '-', 1 to 64, starting with a letter or digit")
	}
	return nil
}

func checkTemplateSteps(steps []TemplateStep) error {
	if len(steps) == 0 || len(steps) > MaxCampaignSteps {
		return invalid("steps", fmt.Sprintf("1 to %d", MaxCampaignSteps))
	}
	for _, st := range steps {
		if err := firstErr(
			checkLen("steps.title", st.Title, 1, MaxTitleLen),
			checkLen("steps.description_md", st.DescriptionMD, 0, MaxShortTextLen),
		); err != nil {
			return err
		}
		if !slices.Contains(stepKinds, st.Kind) {
			return invalid("steps.kind", "a known step kind")
		}
	}
	return nil
}

func checkFormatsOnce(field string, formats []ItemFormat) error {
	seen := map[ItemFormat]bool{}
	for _, f := range formats {
		if !slices.Contains(itemFormats, f) || seen[f] {
			return invalid(field, "each a known format, once")
		}
		seen[f] = true
	}
	return nil
}

func templateStepsJSON(steps []TemplateStep) (json.RawMessage, error) {
	b, err := json.Marshal(steps)
	if err != nil {
		return nil, fmt.Errorf("encode template steps: %w", err)
	}
	return b, nil
}

func campaignTemplateFromRow(r *store.GtmCampaignTemplate) (CampaignTemplate, error) {
	var steps []TemplateStep
	if err := json.Unmarshal(r.Steps, &steps); err != nil {
		return CampaignTemplate{}, fmt.Errorf("decode gtm campaign template %s steps: %w", r.ID, err)
	}
	return CampaignTemplate{
		ID:             r.ID,
		OrgID:          r.OrgID,
		Key:            r.Key,
		Name:           r.Name,
		DescriptionMD:  r.DescriptionMd,
		Steps:          steps,
		DefaultFormats: formatsOf(r.DefaultFormats),
		Source:         CampaignTemplateSource(r.Source),
		Revision:       r.Revision,
		CreatedBy:      r.CreatedBy,
		UpdatedBy:      r.UpdatedBy,
		CreatedAt:      r.CreatedAt,
		UpdatedAt:      r.UpdatedAt,
	}, nil
}
