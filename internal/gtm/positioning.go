// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/reliant-labs/reliant/internal/store"
)

const maxAudienceLen = 200

// GetPositioning returns the org's positioning, revision 0 when none.
func (s *service) GetPositioning(ctx context.Context, actor Actor) (Positioning, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Positioning{}, err
	}
	row, err := s.store.GetPositioning(ctx, actor.OrgID)
	if errors.Is(err, ErrNotFound) {
		return Positioning{OrgID: actor.OrgID}, nil
	}
	if err != nil {
		return Positioning{}, err
	}
	return positioningFromRow(row), nil
}

// UpdatePositioning replaces the org's positioning whole, recording who and
// the revision it becomes. A person and an agent alike may; the caller
// names the revision it read, so nobody's edit is overwritten unseen.
func (s *service) UpdatePositioning(ctx context.Context, actor Actor, in UpdatePositioningInput) (Positioning, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Positioning{}, err
	}
	if in.ExpectedRevision < 0 {
		return Positioning{}, invalid("expected_revision", "0 or more")
	}
	if err := checkLen("positioning_md", in.PositioningMD, 0, MaxBodyLen); err != nil {
		return Positioning{}, err
	}
	if len(in.Audiences) > MaxAudiences {
		return Positioning{}, invalid("audiences", fmt.Sprintf("at most %d", MaxAudiences))
	}
	for _, a := range in.Audiences {
		if err := checkLen("audiences", a, 1, maxAudienceLen); err != nil {
			return Positioning{}, err
		}
	}
	if err := checkBusiness(in.BusinessType, in.BusinessModels); err != nil {
		return Positioning{}, err
	}
	// Only the agent tool, in a chat a person attends, can say the person
	// said yes: no person is present behind an access token (an agent with
	// no chat), so it may not.
	if in.ConfirmedByPerson && !actor.Person() && actor.ChatID == "" {
		return Positioning{}, invalid("confirmed_by_person", "only the agent tool, in a chat the person attends, can say the person said yes; no person is present behind an access token")
	}
	var out Positioning
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		var err error
		out, err = s.writePositioning(ctx, actor, in, 0)
		return err
	})
	return out, err
}

// writePositioning is UpdatePositioning's write, inside the caller's
// transaction: the row at in.ExpectedRevision, replaced whole as actor, and
// the revision it becomes recorded in gtm_positioning_revisions (with
// restoredFrom, 0 for an ordinary write). in is validated.
func (s *service) writePositioning(ctx context.Context, actor Actor, in UpdatePositioningInput, restoredFrom int32) (Positioning, error) {
	models := make([]string, 0, len(in.BusinessModels))
	for _, m := range in.BusinessModels {
		models = append(models, string(m))
	}
	org := actor.OrgID
	confirmed := false
	current := func() (int32, error) {
		cur, err := s.store.GetPositioning(ctx, org)
		if err != nil {
			return 0, err
		}
		return cur.Revision, nil
	}
	row, err := s.store.GetPositioning(ctx, org)
	switch {
	case errors.Is(err, ErrNotFound):
		if in.ExpectedRevision != 0 {
			return Positioning{}, conflict(org, in.ExpectedRevision, 0)
		}
		row = &store.GtmPositioning{OrgID: org, Revision: 1}
	case err != nil:
		return Positioning{}, err
	case row.Revision != in.ExpectedRevision:
		return Positioning{}, conflict(org, in.ExpectedRevision, row.Revision)
	default:
		if !actor.Person() {
			fields, err := s.personWritten(ctx, row, in)
			switch {
			case err != nil:
				return Positioning{}, err
			case len(fields) > 0 && !in.ConfirmedByPerson:
				return Positioning{}, &PersonWrittenError{Fields: fields}
			}
			// The yes is recorded only where it was needed.
			confirmed = len(fields) > 0
		}
		if err := s.recordBaseline(ctx, row); err != nil {
			return Positioning{}, s.writeErr(err, org, in.ExpectedRevision, current)
		}
	}
	row.PositioningMd = in.PositioningMD
	row.Audiences = slices.Clone(in.Audiences)
	row.BusinessType, row.BusinessModels = string(in.BusinessType), models
	row.UpdatedBy = actor.UserID
	row.UpdatedByKind = string(actor.writtenBy())
	row.UpdatedAt = s.now()
	if in.ExpectedRevision == 0 {
		err = s.store.CreatePositioning(ctx, row)
	} else {
		err = s.store.UpdatePositioning(ctx, row, in.ExpectedRevision)
	}
	if err != nil {
		return Positioning{}, s.writeErr(err, org, in.ExpectedRevision, current)
	}
	stored, err := s.store.GetPositioning(ctx, org)
	if err != nil {
		return Positioning{}, err
	}
	rev := &store.GtmPositioningRevision{
		OrgID:             org,
		Revision:          stored.Revision,
		PositioningMd:     stored.PositioningMd,
		Audiences:         slices.Clone(stored.Audiences),
		BusinessType:      stored.BusinessType,
		BusinessModels:    slices.Clone(stored.BusinessModels),
		ActorKind:         string(actor.writtenBy()),
		ActorUserID:       actor.UserID,
		CreatedAt:         stored.UpdatedAt,
		ConfirmedByPerson: confirmed,
	}
	if restoredFrom > 0 {
		rev.RestoredFromRevision = &restoredFrom
	}
	if err := s.store.CreatePositioningRevision(ctx, rev); err != nil {
		return Positioning{}, s.writeErr(err, org, in.ExpectedRevision, current)
	}
	if err := s.store.PrunePositioningRevisions(ctx, org, MaxPositioningRevisions); err != nil {
		return Positioning{}, err
	}
	return positioningFromRow(stored), nil
}

// ListPositioningRevisions lists the recorded revisions, newest first.
func (s *service) ListPositioningRevisions(ctx context.Context, actor Actor, in ListPositioningRevisionsInput) (ListPositioningRevisionsResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ListPositioningRevisionsResult{}, err
	}
	limit, offset, err := page(in.PageSize, in.PageToken, DefaultPositioningRevisionPageSize, MaxPositioningRevisionPageSize)
	if err != nil {
		return ListPositioningRevisionsResult{}, err
	}
	rows, err := s.store.ListPositioningRevisions(ctx, actor.OrgID, limit, offset)
	if err != nil {
		return ListPositioningRevisionsResult{}, err
	}
	rows, next := nextToken(rows, limit, offset)
	out := ListPositioningRevisionsResult{Revisions: make([]PositioningRevision, 0, len(rows)), NextPageToken: next}
	for _, r := range rows {
		out.Revisions = append(out.Revisions, positioningRevisionFromRow(r))
	}
	return out, nil
}

// RestorePositioningRevision writes a recorded revision back as a new one:
// a person's act. It never rewinds: the history keeps every revision, and
// a positioning edited since the caller read it is a conflict.
func (s *service) RestorePositioningRevision(ctx context.Context, actor Actor, in RestorePositioningRevisionInput) (Positioning, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Positioning{}, err
	}
	if !actor.Person() {
		return Positioning{}, personOnly("restore an earlier positioning")
	}
	if in.Revision < 1 {
		return Positioning{}, invalid("revision", "required")
	}
	if err := checkRevision(in.ExpectedRevision); err != nil {
		return Positioning{}, err
	}
	var out Positioning
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		rev, err := s.store.GetPositioningRevision(ctx, actor.OrgID, in.Revision)
		if err != nil {
			return s.notFound(ctx, err, "positioning revision", fmt.Sprint(in.Revision))
		}
		r := positioningRevisionFromRow(rev)
		out, err = s.writePositioning(ctx, actor, UpdatePositioningInput{
			ExpectedRevision: in.ExpectedRevision,
			PositioningMD:    r.PositioningMD,
			Audiences:        r.Audiences,
			BusinessType:     r.BusinessType,
			BusinessModels:   r.BusinessModels,
		}, in.Revision)
		return err
	})
	return out, err
}

// GetPositioningAuthorship returns the positioning, who last changed each
// field, and its latest revisions.
func (s *service) GetPositioningAuthorship(ctx context.Context, actor Actor, in GetPositioningAuthorshipInput) (PositioningAuthorship, error) {
	if err := s.admit(ctx, actor); err != nil {
		return PositioningAuthorship{}, err
	}
	recent := in.Recent
	switch {
	case recent < 0 || recent > MaxRecentPositioningRevisions:
		return PositioningAuthorship{}, invalid("recent", fmt.Sprintf("0 to %d", MaxRecentPositioningRevisions))
	case recent == 0:
		recent = DefaultRecentPositioningRevisions
	}
	row, err := s.store.GetPositioning(ctx, actor.OrgID)
	if errors.Is(err, ErrNotFound) {
		out := PositioningAuthorship{Positioning: Positioning{OrgID: actor.OrgID}}
		for _, f := range PositioningFields {
			out.Fields = append(out.Fields, FieldAuthor{Field: f, Empty: true})
		}
		return out, nil
	}
	if err != nil {
		return PositioningAuthorship{}, err
	}
	h, err := s.loadHistory(ctx, row, recent)
	if err != nil {
		return PositioningAuthorship{}, err
	}
	out := PositioningAuthorship{Positioning: positioningFromRow(row), Fields: h.authors()}
	for i := range min(recent, len(h.revs)) {
		if !h.revs[i].recorded {
			continue
		}
		out.Recent = append(out.Recent, RevisionChange{PositioningRevision: h.revs[i].PositioningRevision, Changed: h.changed(i)})
	}
	return out, nil
}

// maxAuthorshipScan bounds how far back the history is read to attribute
// the fields: a field unchanged for longer reads as a person's.
const maxAuthorshipScan = 500

// history is the positioning's revisions, newest first, as far back as was
// read; the first is the current row's.
type history struct {
	revs []historyRev
}

type historyRev struct {
	PositioningRevision
	// recorded is a row of gtm_positioning_revisions; false for the
	// current row standing in for a revision written before the history.
	recorded bool
}

// loadHistory reads the revisions until every field's last change is
// found (and at least recent of them are read), the history ends, or
// maxAuthorshipScan.
func (s *service) loadHistory(ctx context.Context, row *store.GtmPositioning, recent int) (history, error) {
	var h history
	for offset := 0; offset < maxAuthorshipScan; offset += MaxPositioningRevisionPageSize {
		rows, err := s.store.ListPositioningRevisions(ctx, row.OrgID, MaxPositioningRevisionPageSize, offset)
		if err != nil {
			return history{}, err
		}
		for _, r := range rows {
			h.revs = append(h.revs, historyRev{PositioningRevision: positioningRevisionFromRow(r), recorded: true})
		}
		if len(rows) < MaxPositioningRevisionPageSize || (len(h.revs) >= recent && h.resolved()) {
			break
		}
	}
	if len(h.revs) == 0 || h.revs[0].Revision != row.Revision {
		// An old server may write without history and leave a stale agent
		// kind. An unrecorded current revision is always person-owned.
		p := positioningFromRow(row)
		cur := historyRev{PositioningRevision: PositioningRevision{
			Revision: p.Revision, PositioningMD: p.PositioningMD, Audiences: p.Audiences,
			BusinessType: p.BusinessType, BusinessModels: p.BusinessModels,
			ActorKind: WrittenByPerson, ActorUserID: p.UpdatedBy, CreatedAt: p.UpdatedAt,
		}}
		h.revs = append([]historyRev{cur}, h.revs...)
	}
	return h, nil
}

// differs reports whether field f differs between a and b.
func differs(f PositioningField, a, b *PositioningRevision) bool {
	switch f {
	case FieldPositioningMD:
		return a.PositioningMD != b.PositioningMD
	case FieldAudiences:
		return !slices.Equal(a.Audiences, b.Audiences)
	case FieldBusinessType:
		return a.BusinessType != b.BusinessType
	default:
		return !slices.Equal(a.BusinessModels, b.BusinessModels)
	}
}

// emptyField reports whether field f of r holds nothing.
func emptyField(f PositioningField, r *PositioningRevision) bool {
	switch f {
	case FieldPositioningMD:
		return strings.TrimSpace(r.PositioningMD) == ""
	case FieldAudiences:
		return len(r.Audiences) == 0
	case FieldBusinessType:
		return r.BusinessType == ""
	default:
		return len(r.BusinessModels) == 0
	}
}

// before is the revision before revs[i], when it was read.
func (h history) before(i int) *PositioningRevision {
	if i+1 < len(h.revs) && h.revs[i+1].Revision == h.revs[i].Revision-1 {
		return &h.revs[i+1].PositioningRevision
	}
	return nil
}

// changed is the fields revs[i] changed: nil when the revision before it
// was not read, every non-empty field for revision 1.
func (h history) changed(i int) []PositioningField {
	r := &h.revs[i].PositioningRevision
	prev := h.before(i)
	if prev == nil && r.Revision != 1 {
		return nil
	}
	out := []PositioningField{}
	for _, f := range PositioningFields {
		if (prev == nil && !emptyField(f, r)) || (prev != nil && differs(f, r, prev)) {
			out = append(out, f)
		}
	}
	return out
}

// author is who last changed field f, as far as the history read says.
func (h history) author(f PositioningField) (FieldAuthor, bool) {
	for i := range h.revs {
		r := &h.revs[i].PositioningRevision
		prev := h.before(i)
		switch {
		case prev != nil && !differs(f, r, prev):
			continue
		case prev != nil || r.Revision == 1 || r.ActorKind != WrittenByAgent:
			// It changed f; or it created the positioning; or the
			// revision before it was not read and it is a person's, who
			// owns f either way.
			return FieldAuthor{Field: f, Kind: r.ActorKind, UserID: r.ActorUserID, Revision: r.Revision, At: r.CreatedAt}, true
		default:
			// An agent's revision whose predecessor was not read: it may
			// not have touched f, so f reads as a person's.
			return FieldAuthor{Field: f, Kind: WrittenByPerson}, false
		}
	}
	return FieldAuthor{Field: f, Kind: WrittenByPerson}, false
}

// resolved reports whether every field's last change is in the history read.
func (h history) resolved() bool {
	for _, f := range PositioningFields {
		if _, ok := h.author(f); !ok {
			return false
		}
	}
	return true
}

// authors is each field's FieldAuthor, in PositioningFields order.
func (h history) authors() []FieldAuthor {
	out := make([]FieldAuthor, 0, len(PositioningFields))
	for _, f := range PositioningFields {
		a, _ := h.author(f)
		if a.Kind == "" {
			a.Kind = WrittenByPerson
		}
		a.Empty = emptyField(f, &h.revs[0].PositioningRevision)
		out = append(out, a)
	}
	return out
}

// personWritten is the non-empty fields a person last wrote that an
// agent's write, in, over row would change: the agent proposes that change
// to the person and writes it with ConfirmedByPerson once they say yes. An
// empty field, and one an agent last wrote, it may write freely.
func (s *service) personWritten(ctx context.Context, row *store.GtmPositioning, in UpdatePositioningInput) ([]PositioningField, error) {
	h, err := s.loadHistory(ctx, row, 0)
	if err != nil {
		return nil, err
	}
	next := PositioningRevision{PositioningMD: in.PositioningMD, Audiences: in.Audiences, BusinessType: in.BusinessType, BusinessModels: in.BusinessModels}
	var refused []PositioningField
	for _, a := range h.authors() {
		if !a.Empty && a.Kind == WrittenByPerson && differs(a.Field, &next, &h.revs[0].PositioningRevision) {
			refused = append(refused, a.Field)
		}
	}
	return refused, nil
}

// recordBaseline records row, the revision a write replaces, when it was
// written before the history began, so the history holds what the write
// changed (and the diff a person reviews starts from it).
func (s *service) recordBaseline(ctx context.Context, row *store.GtmPositioning) error {
	_, err := s.store.GetPositioningRevision(ctx, row.OrgID, row.Revision)
	if !errors.Is(err, ErrNotFound) || row.UpdatedBy == "" {
		return err
	}
	// Missing history means an old writer may have left stale authorship.
	kind := string(WrittenByPerson)
	return s.store.CreatePositioningRevision(ctx, &store.GtmPositioningRevision{
		OrgID:          row.OrgID,
		Revision:       row.Revision,
		PositioningMd:  row.PositioningMd,
		Audiences:      slices.Clone(row.Audiences),
		BusinessType:   row.BusinessType,
		BusinessModels: slices.Clone(row.BusinessModels),
		ActorKind:      kind,
		ActorUserID:    row.UpdatedBy,
		CreatedAt:      row.UpdatedAt,
	})
}

// checkBusiness is the profile rule: a known business type or none, and
// known business models, each once.
func checkBusiness(t BusinessType, models []BusinessModel) error {
	if t != "" && !slices.Contains(businessTypes, t) {
		return invalid("business_type", "unknown business type")
	}
	seen := map[BusinessModel]bool{}
	for _, m := range models {
		if !slices.Contains(businessModels, m) {
			return invalid("business_models", fmt.Sprintf("unknown business model %q", m))
		}
		if seen[m] {
			return invalid("business_models", fmt.Sprintf("%q twice", m))
		}
		seen[m] = true
	}
	return nil
}
