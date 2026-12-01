// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/reliant-labs/reliant/internal/store"
)

// Style guides: the org's voice and style as markdown, one guide per scope
// (gtm_style_guides). The org's voice is (ORG, ""); a channel's tone is
// (CHANNEL, channel id); a format's style is (FORMAT, format value name; the
// blog style is LONG_POST's); an angle's is (ANGLE, angle id). Nothing is
// seeded: a person writes them. Only a person writes a guide; an agent reads
// them in the drafting brief (brief.go) and proposes style rules instead
// (a later PR).

// StyleScope is what a style guide applies to.
type StyleScope string

// StyleScope values, broadest first: the order a brief puts them in.
const (
	ScopeOrg     StyleScope = "GTM_STYLE_SCOPE_ORG"
	ScopeChannel StyleScope = "GTM_STYLE_SCOPE_CHANNEL"
	ScopeFormat  StyleScope = "GTM_STYLE_SCOPE_FORMAT"
	ScopeAngle   StyleScope = "GTM_STYLE_SCOPE_ANGLE"
)

// styleScopes is every scope, broadest first.
var styleScopes = []StyleScope{ScopeOrg, ScopeChannel, ScopeFormat, ScopeAngle}

const (
	// MaxGuideLen caps one style guide's markdown.
	MaxGuideLen = 20000
	// MaxStyleGuides caps a GetStyleGuides list: one ORG guide, a guide per
	// channel (MaxChannels), per format and per angle (MaxAngles).
	MaxStyleGuides = 1 + MaxChannels + 8 + MaxAngles
	// maxScopeRefLen caps a scope_ref (an id or a format name).
	maxScopeRefLen = 200
)

// StyleGuide is the org's guide for one scope.
type StyleGuide struct {
	ID        string
	OrgID     string
	Scope     StyleScope
	ScopeRef  string
	GuideMD   string
	Revision  int32
	CreatedBy string
	UpdatedBy string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// GetStyleGuidesInput is the input to Service.GetStyleGuides.
type GetStyleGuidesInput struct {
	// Scope "" is every scope.
	Scope StyleScope
}

// UpdateStyleGuideInput is the input to Service.UpdateStyleGuide.
type UpdateStyleGuideInput struct {
	Scope    StyleScope
	ScopeRef string
	// ExpectedRevision 0 creates the scope's guide.
	ExpectedRevision int32
	GuideMD          string
}

// UpdateStyleGuideResult is the guide as stored, and whether it was created.
type UpdateStyleGuideResult struct {
	Guide   StyleGuide
	Created bool
}

// GetStyleGuides lists the org's guides, broadest scope first.
func (s *service) GetStyleGuides(ctx context.Context, actor Actor, in GetStyleGuidesInput) ([]StyleGuide, error) {
	if err := s.admit(ctx, actor); err != nil {
		return nil, err
	}
	if in.Scope != "" && !slices.Contains(styleScopes, in.Scope) {
		return nil, invalid("scope", "unknown scope")
	}
	rows, err := s.store.ListStyleGuides(ctx, actor.OrgID, in.Scope, MaxStyleGuides)
	if err != nil {
		return nil, err
	}
	out := make([]StyleGuide, 0, len(rows))
	for _, r := range rows {
		out = append(out, styleGuideFromRow(r))
	}
	slices.SortStableFunc(out, func(a, b StyleGuide) int {
		if d := slices.Index(styleScopes, a.Scope) - slices.Index(styleScopes, b.Scope); d != 0 {
			return d
		}
		switch {
		case a.ScopeRef < b.ScopeRef:
			return -1
		case a.ScopeRef > b.ScopeRef:
			return 1
		}
		return 0
	})
	return out, nil
}

// UpdateStyleGuide creates or replaces the org's guide for one scope: a
// person's act.
func (s *service) UpdateStyleGuide(ctx context.Context, actor Actor, in UpdateStyleGuideInput) (UpdateStyleGuideResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return UpdateStyleGuideResult{}, err
	}
	if in.ExpectedRevision < 0 {
		return UpdateStyleGuideResult{}, invalid("expected_revision", "0 or more")
	}
	if err := firstErr(
		checkScopeRef(in.Scope, in.ScopeRef),
		checkLen("guide_md", in.GuideMD, 0, MaxGuideLen),
	); err != nil {
		return UpdateStyleGuideResult{}, err
	}
	if !actor.Person() {
		return UpdateStyleGuideResult{}, personOnly("write a style guide (propose the change to a person instead)")
	}
	var out UpdateStyleGuideResult
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		if err := s.checkScopeTarget(ctx, actor.OrgID, in.Scope, in.ScopeRef); err != nil {
			return err
		}
		now := s.now()
		row, err := s.store.GetStyleGuide(ctx, actor.OrgID, in.Scope, in.ScopeRef)
		switch {
		case errors.Is(err, ErrNotFound):
			if in.ExpectedRevision != 0 {
				return conflict(string(in.Scope)+":"+in.ScopeRef, in.ExpectedRevision, 0)
			}
			row = &store.GtmStyleGuide{
				ID: ulid.Make().String(), OrgID: actor.OrgID, Scope: string(in.Scope), ScopeRef: in.ScopeRef,
				GuideMd: in.GuideMD, Revision: 1, CreatedBy: actor.UserID, UpdatedBy: actor.UserID, CreatedAt: now, UpdatedAt: now,
			}
			if err := s.store.CreateStyleGuide(ctx, row); err != nil {
				return s.writeErr(err, row.ID, 0, func() (int32, error) {
					cur, err := s.store.GetStyleGuide(ctx, actor.OrgID, in.Scope, in.ScopeRef)
					if err != nil {
						return 0, err
					}
					return cur.Revision, nil
				})
			}
			out.Created = true
		case err != nil:
			return err
		case row.Revision != in.ExpectedRevision:
			return conflict(row.ID, in.ExpectedRevision, row.Revision)
		default:
			row.GuideMd, row.UpdatedBy, row.UpdatedAt = in.GuideMD, actor.UserID, now
			if err := s.store.UpdateStyleGuide(ctx, row, in.ExpectedRevision); err != nil {
				return s.writeErr(err, row.ID, in.ExpectedRevision, func() (int32, error) {
					cur, err := s.store.GetStyleGuide(ctx, actor.OrgID, in.Scope, in.ScopeRef)
					if err != nil {
						return 0, err
					}
					return cur.Revision, nil
				})
			}
		}
		stored, err := s.store.GetStyleGuide(ctx, actor.OrgID, in.Scope, in.ScopeRef)
		if err != nil {
			return err
		}
		out.Guide = styleGuideFromRow(stored)
		return nil
	})
	if err != nil {
		return UpdateStyleGuideResult{}, err
	}
	return out, nil
}

// checkScopeRef is a scope and its ref's shape: ORG has none, FORMAT names a
// format, CHANNEL and ANGLE an id.
func checkScopeRef(scope StyleScope, ref string) error {
	switch scope {
	case ScopeOrg:
		if ref != "" {
			return invalid("scope_ref", "empty for the org's voice")
		}
	case ScopeFormat:
		if !slices.Contains(itemFormats, ItemFormat(ref)) {
			return invalid("scope_ref", "a format value name, e.g. GTM_ITEM_FORMAT_LONG_POST")
		}
	case ScopeChannel, ScopeAngle:
		if err := checkID("scope_ref", ref); err != nil {
			return err
		}
		return checkLen("scope_ref", ref, 1, maxScopeRefLen)
	default:
		return invalid("scope", "unknown scope")
	}
	return nil
}

// checkScopeTarget is a CHANNEL or ANGLE guide's ref checked against the
// org: one it does not hold is a *LinkError.
func (s *service) checkScopeTarget(ctx context.Context, orgID string, scope StyleScope, ref string) error {
	var err error
	switch scope {
	case ScopeChannel:
		_, err = s.store.GetChannel(ctx, orgID, ref)
	case ScopeAngle:
		_, err = s.store.GetAngle(ctx, orgID, ref)
	default:
		return nil
	}
	if errors.Is(err, ErrNotFound) {
		return &LinkError{Field: "scope_ref", ID: ref}
	}
	return err
}

func styleGuideFromRow(r *store.GtmStyleGuide) StyleGuide {
	return StyleGuide{
		ID:        r.ID,
		OrgID:     r.OrgID,
		Scope:     StyleScope(r.Scope),
		ScopeRef:  r.ScopeRef,
		GuideMD:   r.GuideMd,
		Revision:  r.Revision,
		CreatedBy: r.CreatedBy,
		UpdatedBy: r.UpdatedBy,
		CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
	}
}
