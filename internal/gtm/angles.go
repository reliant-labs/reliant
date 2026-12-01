// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/store"
)

// Angles: the org's named messaging angles (gtm_angles), each with who it
// speaks to, its key points, do's and don'ts, and its proof facts (claims of
// the registry, gtm_angle_claims). A campaign drafts under one by default
// (gtm_campaign_angles, segment ""), and an item may name its own
// (gtm_items.angle_id).
//
// Who may do what: an agent creates DRAFT angles and edits an angle while it
// is DRAFT, and never changes an angle's status. A person makes an angle
// ACTIVE or ARCHIVED and edits it in any status.

// AngleStatus is where an angle stands.
type AngleStatus string

// AngleStatus values.
const (
	AngleDraft    AngleStatus = "GTM_ANGLE_STATUS_DRAFT"
	AngleActive   AngleStatus = "GTM_ANGLE_STATUS_ACTIVE"
	AngleArchived AngleStatus = "GTM_ANGLE_STATUS_ARCHIVED"
)

// AngleSource is who added an angle.
type AngleSource string

// AngleSource values.
const (
	AngleSourceAgent  AngleSource = "GTM_ANGLE_SOURCE_AGENT"
	AngleSourcePerson AngleSource = "GTM_ANGLE_SOURCE_PERSON"
)

var angleStatuses = []AngleStatus{AngleDraft, AngleActive, AngleArchived}

const (
	// MaxAngles caps an org's angles.
	MaxAngles = 200
	// MaxAngleLines caps each of an angle's key points, do's and don'ts.
	MaxAngleLines = 20
	// MaxAngleLineLen caps one of those lines.
	MaxAngleLineLen = 500
	// MaxAngleProofs caps an angle's proof facts.
	MaxAngleProofs = 20
	// maxAngleNameLen caps an angle's name.
	maxAngleNameLen = 200
)

// angleKeyRE is an angle key's shape, as the table's CHECK.
var angleKeyRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

var (
	// ErrAngleExists is an angle key the org already holds (AlreadyExists).
	ErrAngleExists = svcerr.AlreadyExists("an angle with this key already exists")
	// ErrTooManyAngles is an angle past MaxAngles (ResourceExhausted).
	ErrTooManyAngles = svcerr.ResourceExhausted("the org has the most angles allowed")
	// ErrAngleArchived is an ARCHIVED angle picked as a campaign's default
	// (FailedPrecondition).
	ErrAngleArchived = svcerr.FailedPrecondition("the angle is archived; pick an active or draft angle")
)

// Angle is one messaging angle of the org.
type Angle struct {
	ID         string
	OrgID      string
	Key        string
	Name       string
	AudienceMD string
	KeyPoints  []string
	Dos        []string
	Donts      []string
	Status     AngleStatus
	Source     AngleSource
	// Proofs are its proof facts, in order, as the claims are now.
	Proofs    []AngleProof
	Revision  int32
	CreatedBy string
	UpdatedBy string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// AngleProof is one of an angle's proof facts.
type AngleProof struct {
	ClaimID string
	Text    string
	Status  ClaimStatus
}

// ListAnglesInput is the input to Service.ListAngles.
type ListAnglesInput struct {
	// Status "" is every status.
	Status AngleStatus
}

// GetAngleInput is the input to Service.GetAngle.
type GetAngleInput struct {
	ID string
}

// CreateAngleInput is the input to Service.CreateAngle.
type CreateAngleInput struct {
	Key        string
	Name       string
	AudienceMD string
	KeyPoints  []string
	Dos        []string
	Donts      []string
	// ClaimIDs are the proof facts: claims of the org, each once, in order.
	ClaimIDs []string
	// Status "" is DRAFT; an agent creates DRAFT angles only.
	Status AngleStatus
}

// UpdateAngleInput is the input to Service.UpdateAngle. A nil field is left
// alone; a set list replaces the angle's.
type UpdateAngleInput struct {
	ID               string
	ExpectedRevision int32
	Name             *string
	AudienceMD       *string
	KeyPoints        *[]string
	Dos              *[]string
	Donts            *[]string
	ClaimIDs         *[]string
	Status           *AngleStatus
}

// SetCampaignDefaultAngleInput is the input to
// Service.SetCampaignDefaultAngle. AngleID "" clears the default.
type SetCampaignDefaultAngleInput struct {
	CampaignID string
	AngleID    string
	// ExpectedRevision is the pick's revision read
	// (GetCampaignDefaultAngle); 0 if never set, retained across clearing.
	ExpectedRevision int32
}

// GetCampaignDefaultAngleInput is the input to
// Service.GetCampaignDefaultAngle.
type GetCampaignDefaultAngleInput struct {
	CampaignID string
}

// CampaignDefaultAngle is a campaign's default angle pick: the angle (nil
// for none) and the pick's revision (0 only if never set).
type CampaignDefaultAngle struct {
	CampaignID string
	Angle      *Angle
	Revision   int32
}

// ListAngles lists the org's angles by key, each with its proof facts.
func (s *service) ListAngles(ctx context.Context, actor Actor, in ListAnglesInput) ([]Angle, error) {
	if err := s.admit(ctx, actor); err != nil {
		return nil, err
	}
	if in.Status != "" && !slices.Contains(angleStatuses, in.Status) {
		return nil, invalid("status", "unknown status")
	}
	rows, err := s.store.ListAngles(ctx, actor.OrgID, in.Status, MaxAngles)
	if err != nil {
		return nil, err
	}
	return s.anglesWithProofs(ctx, actor.OrgID, rows)
}

// GetAngle returns one angle with its proof facts.
func (s *service) GetAngle(ctx context.Context, actor Actor, in GetAngleInput) (Angle, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Angle{}, err
	}
	if err := checkID("id", in.ID); err != nil {
		return Angle{}, err
	}
	return s.angle(ctx, actor.OrgID, in.ID)
}

// CreateAngle adds an angle; an agent's is a DRAFT.
func (s *service) CreateAngle(ctx context.Context, actor Actor, in CreateAngleInput) (Angle, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Angle{}, err
	}
	status := in.Status
	if status == "" {
		status = AngleDraft
	}
	if !angleKeyRE.MatchString(in.Key) {
		return Angle{}, invalid("key", "a slug: lowercase letters, digits and dashes, at most 64")
	}
	if err := firstErr(
		checkLen("name", in.Name, 1, maxAngleNameLen),
		checkLen("audience_md", in.AudienceMD, 0, MaxShortTextLen),
		checkAngleLines("key_points", in.KeyPoints),
		checkAngleLines("dos", in.Dos),
		checkAngleLines("donts", in.Donts),
		checkClaimIDs(in.ClaimIDs),
	); err != nil {
		return Angle{}, err
	}
	if !slices.Contains(angleStatuses, status) {
		return Angle{}, invalid("status", "unknown status")
	}
	source := AngleSourcePerson
	if !actor.Person() {
		if status != AngleDraft {
			return Angle{}, personOnly("create an angle that is not a draft")
		}
		source = AngleSourceAgent
	}
	var out Angle
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		n, err := s.store.CountAngles(ctx, actor.OrgID)
		if err != nil {
			return err
		}
		if n >= MaxAngles {
			return ErrTooManyAngles
		}
		if err := s.checkClaimsHeld(ctx, actor.OrgID, in.ClaimIDs); err != nil {
			return err
		}
		now := s.now()
		row := &store.GtmAngle{
			ID: ulid.Make().String(), OrgID: actor.OrgID, Key: in.Key, Name: in.Name, AudienceMd: in.AudienceMD,
			KeyPoints: nonNil(in.KeyPoints), Dos: nonNil(in.Dos), Donts: nonNil(in.Donts),
			Status: string(status), Source: string(source), Revision: 1,
			CreatedBy: actor.UserID, UpdatedBy: actor.UserID, CreatedAt: now, UpdatedAt: now,
		}
		if err := s.store.CreateAngle(ctx, row); err != nil {
			return err
		}
		if err := s.store.ReplaceAngleClaims(ctx, actor.OrgID, row.ID, angleClaimRows(actor, row.ID, in.ClaimIDs, now)); err != nil {
			return err
		}
		out, err = s.angle(ctx, actor.OrgID, row.ID)
		return err
	})
	if err != nil {
		return Angle{}, err
	}
	return out, nil
}

// UpdateAngle edits an angle. An agent edits DRAFT angles only and keeps
// them DRAFT.
func (s *service) UpdateAngle(ctx context.Context, actor Actor, in UpdateAngleInput) (Angle, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Angle{}, err
	}
	if err := firstErr(checkID("id", in.ID), checkRevision(in.ExpectedRevision)); err != nil {
		return Angle{}, err
	}
	var checks []error
	if in.Name != nil {
		checks = append(checks, checkLen("name", *in.Name, 1, maxAngleNameLen))
	}
	if in.AudienceMD != nil {
		checks = append(checks, checkLen("audience_md", *in.AudienceMD, 0, MaxShortTextLen))
	}
	if in.KeyPoints != nil {
		checks = append(checks, checkAngleLines("key_points", *in.KeyPoints))
	}
	if in.Dos != nil {
		checks = append(checks, checkAngleLines("dos", *in.Dos))
	}
	if in.Donts != nil {
		checks = append(checks, checkAngleLines("donts", *in.Donts))
	}
	if in.ClaimIDs != nil {
		checks = append(checks, checkClaimIDs(*in.ClaimIDs))
	}
	if in.Status != nil && !slices.Contains(angleStatuses, *in.Status) {
		checks = append(checks, invalid("status", "unknown status"))
	}
	if err := firstErr(checks...); err != nil {
		return Angle{}, err
	}
	if !actor.Person() && in.Status != nil && *in.Status != AngleDraft {
		return Angle{}, personOnly("make an angle " + statusName(string(*in.Status), "GTM_ANGLE_STATUS_"))
	}
	var out Angle
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		row, err := s.store.GetAngle(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "angle", in.ID)
		}
		if !actor.Person() && AngleStatus(row.Status) != AngleDraft {
			return personOnly("change an angle that is " + statusName(row.Status, "GTM_ANGLE_STATUS_"))
		}
		if row.Revision != in.ExpectedRevision {
			return conflict(in.ID, in.ExpectedRevision, row.Revision)
		}
		now := s.now()
		if in.Name != nil {
			row.Name = *in.Name
		}
		if in.AudienceMD != nil {
			row.AudienceMd = *in.AudienceMD
		}
		if in.KeyPoints != nil {
			row.KeyPoints = nonNil(*in.KeyPoints)
		}
		if in.Dos != nil {
			row.Dos = nonNil(*in.Dos)
		}
		if in.Donts != nil {
			row.Donts = nonNil(*in.Donts)
		}
		if in.Status != nil {
			row.Status = string(*in.Status)
		}
		row.UpdatedBy, row.UpdatedAt = actor.UserID, now
		if err := s.store.UpdateAngle(ctx, row, in.ExpectedRevision); err != nil {
			return s.writeErr(err, in.ID, in.ExpectedRevision, func() (int32, error) {
				cur, err := s.store.GetAngle(ctx, actor.OrgID, in.ID)
				if err != nil {
					return 0, err
				}
				return cur.Revision, nil
			})
		}
		if in.ClaimIDs != nil {
			if err := s.checkClaimsHeld(ctx, actor.OrgID, *in.ClaimIDs); err != nil {
				return err
			}
			if err := s.store.ReplaceAngleClaims(ctx, actor.OrgID, in.ID, angleClaimRows(actor, in.ID, *in.ClaimIDs, now)); err != nil {
				return err
			}
		}
		out, err = s.angle(ctx, actor.OrgID, in.ID)
		return err
	})
	if err != nil {
		return Angle{}, err
	}
	return out, nil
}

// GetCampaignDefaultAngle returns a campaign's default angle and the pick's
// revision.
func (s *service) GetCampaignDefaultAngle(ctx context.Context, actor Actor, in GetCampaignDefaultAngleInput) (CampaignDefaultAngle, error) {
	if err := s.admit(ctx, actor); err != nil {
		return CampaignDefaultAngle{}, err
	}
	if err := checkID("campaign_id", in.CampaignID); err != nil {
		return CampaignDefaultAngle{}, err
	}
	if _, err := s.store.GetCampaign(ctx, actor.OrgID, in.CampaignID); err != nil {
		return CampaignDefaultAngle{}, s.notFound(ctx, err, "campaign", in.CampaignID)
	}
	out := CampaignDefaultAngle{CampaignID: in.CampaignID}
	pick, err := s.store.GetCampaignAngle(ctx, actor.OrgID, in.CampaignID, defaultSegment)
	switch {
	case errors.Is(err, ErrNotFound):
		return out, nil
	case err != nil:
		return CampaignDefaultAngle{}, err
	}
	out.Revision = pick.Revision
	if pick.Cleared {
		return out, nil
	}
	a, err := s.angle(ctx, actor.OrgID, pick.AngleID)
	if err != nil {
		return CampaignDefaultAngle{}, err
	}
	out.Angle, out.Revision = &a, pick.Revision
	return out, nil
}

// SetCampaignDefaultAngle sets or clears the angle a campaign's items are
// drafted under when they name none, at the pick's revision read. An agent
// may only while the campaign is a DRAFT (setting it up); once the campaign
// is past that, the angle its drafts follow is a person's call.
func (s *service) SetCampaignDefaultAngle(ctx context.Context, actor Actor, in SetCampaignDefaultAngleInput) (CampaignDefaultAngle, error) {
	if err := s.admit(ctx, actor); err != nil {
		return CampaignDefaultAngle{}, err
	}
	if err := checkID("campaign_id", in.CampaignID); err != nil {
		return CampaignDefaultAngle{}, err
	}
	if in.ExpectedRevision < 0 {
		return CampaignDefaultAngle{}, invalid("expected_revision", "0 or more")
	}
	out := CampaignDefaultAngle{CampaignID: in.CampaignID}
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		c, err := s.store.GetCampaign(ctx, actor.OrgID, in.CampaignID)
		if err != nil {
			return s.notFound(ctx, err, "campaign", in.CampaignID)
		}
		if !actor.Person() && CampaignStatus(c.Status) != CampaignDraft {
			return personOnly("change the default angle of a campaign that is " + statusName(c.Status, "GTM_CAMPAIGN_STATUS_") +
				" (propose the change, and a person applies it)")
		}
		pick, err := s.store.GetCampaignAngle(ctx, actor.OrgID, in.CampaignID, defaultSegment)
		switch {
		case errors.Is(err, ErrNotFound):
			pick = nil
		case err != nil:
			return err
		}
		var current int32
		if pick != nil {
			current = pick.Revision
		}
		if current != in.ExpectedRevision {
			return conflict(in.CampaignID, in.ExpectedRevision, current)
		}
		revision := func() (int32, error) {
			cur, err := s.store.GetCampaignAngle(ctx, actor.OrgID, in.CampaignID, defaultSegment)
			if errors.Is(err, ErrNotFound) {
				return 0, nil
			}
			if err != nil {
				return 0, err
			}
			return cur.Revision, nil
		}
		if in.AngleID == "" {
			if pick == nil {
				return nil
			}
			pick.Cleared, pick.UpdatedBy, pick.UpdatedAt = true, actor.UserID, s.now()
			if err := s.store.UpdateCampaignAngle(ctx, pick, in.ExpectedRevision); err != nil {
				return s.writeErr(err, in.CampaignID, in.ExpectedRevision, revision)
			}
			out.Revision = in.ExpectedRevision + 1
			return nil
		}
		row, err := s.store.GetAngle(ctx, actor.OrgID, in.AngleID)
		if errors.Is(err, ErrNotFound) {
			return &LinkError{Field: "angle_id", ID: in.AngleID}
		}
		if err != nil {
			return err
		}
		if AngleStatus(row.Status) == AngleArchived {
			return ErrAngleArchived
		}
		now := s.now()
		if pick == nil {
			err = s.store.CreateCampaignAngle(ctx, &store.GtmCampaignAngle{
				ID: ulid.Make().String(), OrgID: actor.OrgID, CampaignID: in.CampaignID, Segment: defaultSegment,
				AngleID: in.AngleID, Revision: 1, CreatedBy: actor.UserID, UpdatedBy: actor.UserID, CreatedAt: now, UpdatedAt: now,
			})
		} else {
			pick.AngleID, pick.Cleared, pick.UpdatedBy, pick.UpdatedAt = in.AngleID, false, actor.UserID, now
			err = s.store.UpdateCampaignAngle(ctx, pick, in.ExpectedRevision)
		}
		if err != nil {
			return s.writeErr(err, in.CampaignID, in.ExpectedRevision, revision)
		}
		a, err := s.angle(ctx, actor.OrgID, in.AngleID)
		if err != nil {
			return err
		}
		out.Angle, out.Revision = &a, in.ExpectedRevision+1
		return nil
	})
	if err != nil {
		return CampaignDefaultAngle{}, err
	}
	return out, nil
}

// defaultSegment is a campaign's default angle's segment. Per-segment picks
// (gtm_contacts.segment) come with prospects; the table already holds them.
const defaultSegment = ""

// campaignDefaultAngleID is the id of a campaign's default angle, "" for
// none.
func (s *service) campaignDefaultAngleID(ctx context.Context, orgID, campaignID string) (string, error) {
	row, err := s.store.GetCampaignAngle(ctx, orgID, campaignID, defaultSegment)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if row.Cleared {
		return "", nil
	}
	return row.AngleID, nil
}

// angle is the org's angle id with its proof facts; a missing one is the
// bare ErrNotFound.
func (s *service) angle(ctx context.Context, orgID, id string) (Angle, error) {
	row, err := s.store.GetAngle(ctx, orgID, id)
	if err != nil {
		return Angle{}, s.notFound(ctx, err, "angle", id)
	}
	out, err := s.anglesWithProofs(ctx, orgID, []*store.GtmAngle{row})
	if err != nil {
		return Angle{}, err
	}
	return out[0], nil
}

// anglesWithProofs is rows as Angles, each with its proof facts in order.
func (s *service) anglesWithProofs(ctx context.Context, orgID string, rows []*store.GtmAngle) ([]Angle, error) {
	out := make([]Angle, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	links, err := s.store.ListAngleClaims(ctx, orgID, ids)
	if err != nil {
		return nil, err
	}
	claimIDs := make([]string, 0, len(links))
	for _, l := range links {
		claimIDs = append(claimIDs, l.ClaimID)
	}
	claims, err := s.store.ListClaimsByID(ctx, orgID, claimIDs)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*store.GtmClaim, len(claims))
	for _, c := range claims {
		byID[c.ID] = c
	}
	proofs := map[string][]AngleProof{}
	for _, l := range links {
		if c, ok := byID[l.ClaimID]; ok {
			proofs[l.AngleID] = append(proofs[l.AngleID], AngleProof{ClaimID: c.ID, Text: c.Text, Status: ClaimStatus(c.Status)})
		}
	}
	for _, r := range rows {
		a := angleFromRow(r)
		a.Proofs = proofs[r.ID]
		out = append(out, a)
	}
	return out, nil
}

// checkClaimsHeld is every id a claim of the org: one it does not hold is a
// *LinkError.
func (s *service) checkClaimsHeld(ctx context.Context, orgID string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.store.ListClaimsByID(ctx, orgID, ids)
	if err != nil {
		return err
	}
	held := make(map[string]bool, len(rows))
	for _, r := range rows {
		held[r.ID] = true
	}
	for _, id := range ids {
		if !held[id] {
			return &LinkError{Field: "claim_ids", ID: id}
		}
	}
	return nil
}

func checkAngleLines(field string, lines []string) error {
	if len(lines) > MaxAngleLines {
		return invalid(field, fmt.Sprintf("at most %d", MaxAngleLines))
	}
	for _, l := range lines {
		if err := checkLen(field, l, 1, MaxAngleLineLen); err != nil {
			return err
		}
	}
	return nil
}

func checkClaimIDs(ids []string) error {
	if len(ids) > MaxAngleProofs {
		return invalid("claim_ids", fmt.Sprintf("at most %d", MaxAngleProofs))
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			return invalid("claim_ids", "an empty id")
		}
		if seen[id] {
			return invalid("claim_ids", fmt.Sprintf("%q twice", id))
		}
		seen[id] = true
	}
	return nil
}

func angleClaimRows(actor Actor, angleID string, claimIDs []string, now time.Time) []*store.GtmAngleClaim {
	rows := make([]*store.GtmAngleClaim, 0, len(claimIDs))
	for i, id := range claimIDs {
		rows = append(rows, &store.GtmAngleClaim{
			ID: ulid.Make().String(), OrgID: actor.OrgID, AngleID: angleID, ClaimID: id,
			Position:  int32(i + 1), //nolint:gosec // at most MaxAngleProofs
			CreatedBy: actor.UserID, CreatedAt: now,
		})
	}
	return rows
}

func angleFromRow(r *store.GtmAngle) Angle {
	return Angle{
		ID:         r.ID,
		OrgID:      r.OrgID,
		Key:        r.Key,
		Name:       r.Name,
		AudienceMD: r.AudienceMd,
		KeyPoints:  slices.Clone(r.KeyPoints),
		Dos:        slices.Clone(r.Dos),
		Donts:      slices.Clone(r.Donts),
		Status:     AngleStatus(r.Status),
		Source:     AngleSource(r.Source),
		Revision:   r.Revision,
		CreatedBy:  r.CreatedBy,
		UpdatedBy:  r.UpdatedBy,
		CreatedAt:  r.CreatedAt,
		UpdatedAt:  r.UpdatedAt,
	}
}
