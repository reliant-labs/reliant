// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/reliant/internal/store"
)

// Deprecated idea types remain available to v1 clients. The database's
// write-through trigger carries these writes into strategies in the same transaction.
type IdeaKind string
type IdeaStatus string
type IdeaSource string

const (
	IdeaKindProduct     IdeaKind   = "GTM_IDEA_KIND_PRODUCT"
	IdeaKindGTM         IdeaKind   = "GTM_IDEA_KIND_GTM"
	IdeaKindContent     IdeaKind   = "GTM_IDEA_KIND_CONTENT"
	IdeaProposed        IdeaStatus = "GTM_IDEA_STATUS_PROPOSED"
	IdeaAccepted        IdeaStatus = "GTM_IDEA_STATUS_ACCEPTED"
	IdeaDone            IdeaStatus = "GTM_IDEA_STATUS_DONE"
	IdeaRejected        IdeaStatus = "GTM_IDEA_STATUS_REJECTED"
	IdeaSourceAgent     IdeaSource = "GTM_IDEA_SOURCE_AGENT"
	IdeaSourceHuman     IdeaSource = "GTM_IDEA_SOURCE_HUMAN"
	DefaultIdeaPageSize            = 50
	MaxIdeaPageSize                = 200
	MaxCampaignIdeas               = 200
)

type Idea struct {
	ID, OrgID                           string
	Kind                                IdeaKind
	Title, BodyMD                       string
	Evidence                            []Evidence
	Status                              IdeaStatus
	Source                              IdeaSource
	SourceChatID, CreatedBy, CampaignID string
	Revision                            int32
	CreatedAt, UpdatedAt                time.Time
	LibraryKey                          string
	TailorAnswers                       []TailorAnswer
	SuggestedWorkflowMD                 string
}
type ListIdeasInput struct {
	Kind       IdeaKind
	Status     IdeaStatus
	CampaignID *string
	PageSize   int
	PageToken  string
}
type ListIdeasResult struct {
	Ideas         []Idea
	NextPageToken string
}
type GetIdeaInput struct{ ID string }
type CreateIdeaInput struct {
	Kind                   IdeaKind
	Title, BodyMD          string
	Evidence               []Evidence
	CampaignID, LibraryKey string
	TailorAnswers          []TailorAnswer
	SuggestedWorkflowMD    string
}
type UpdateIdeaInput struct {
	ID                     string
	ExpectedRevision       int32
	Kind                   *IdeaKind
	Title, BodyMD          *string
	Evidence               *[]Evidence
	CampaignID, LibraryKey *string
	TailorAnswers          *[]TailorAnswer
	SuggestedWorkflowMD    *string
}
type SetIdeaStatusInput struct {
	ID               string
	ExpectedRevision int32
	Status           IdeaStatus
}
type IdeaFilter struct {
	OrgID         string
	Kind          IdeaKind
	Status        IdeaStatus
	CampaignID    *string
	Limit, Offset int
}

var ideaKinds = []IdeaKind{IdeaKindProduct, IdeaKindGTM, IdeaKindContent}
var ideaStatuses = []IdeaStatus{IdeaProposed, IdeaAccepted, IdeaDone, IdeaRejected}

func ideaFromRow(r *store.GtmIdea) (Idea, error) {
	ev, err := evidenceOf(r.Evidence, "idea "+r.ID)
	if err != nil {
		return Idea{}, err
	}
	answers, err := tailorAnswersOf(r.TailorAnswers, "idea "+r.ID)
	if err != nil {
		return Idea{}, err
	}
	return Idea{ID: r.ID, OrgID: r.OrgID, Kind: IdeaKind(r.Kind), Title: r.Title, BodyMD: r.BodyMd, Evidence: ev, Status: IdeaStatus(r.Status), Source: IdeaSource(r.Source), SourceChatID: r.SourceChatID, CreatedBy: r.CreatedBy, CampaignID: deref(r.CampaignID), Revision: r.Revision, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, LibraryKey: deref(r.LibraryKey), TailorAnswers: answers, SuggestedWorkflowMD: r.SuggestedWorkflowMd}, nil
}
func ideasFromRows(rows []*store.GtmIdea) ([]Idea, error) {
	out := make([]Idea, 0, len(rows))
	for _, r := range rows {
		i, err := ideaFromRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, nil
}
func (s *service) ListIdeas(ctx context.Context, a Actor, in ListIdeasInput) (ListIdeasResult, error) {
	if err := s.admit(ctx, a); err != nil {
		return ListIdeasResult{}, err
	}
	limit, offset, err := page(in.PageSize, in.PageToken, DefaultIdeaPageSize, MaxIdeaPageSize)
	if err != nil {
		return ListIdeasResult{}, err
	}
	if in.Kind != "" && !slices.Contains(ideaKinds, in.Kind) {
		return ListIdeasResult{}, invalid("kind", "unknown kind")
	}
	if in.Status != "" && !slices.Contains(ideaStatuses, in.Status) {
		return ListIdeasResult{}, invalid("status", "unknown status")
	}
	rows, err := s.store.ListIdeas(ctx, IdeaFilter{OrgID: a.OrgID, Kind: in.Kind, Status: in.Status, CampaignID: in.CampaignID, Limit: limit, Offset: offset})
	if err != nil {
		return ListIdeasResult{}, err
	}
	rows, next := nextToken(rows, limit, offset)
	ideas, err := ideasFromRows(rows)
	return ListIdeasResult{Ideas: ideas, NextPageToken: next}, err
}
func (s *service) GetIdea(ctx context.Context, a Actor, in GetIdeaInput) (Idea, error) {
	if err := s.admit(ctx, a); err != nil {
		return Idea{}, err
	}
	if err := checkID("id", in.ID); err != nil {
		return Idea{}, err
	}
	r, err := s.store.GetIdea(ctx, a.OrgID, in.ID)
	if err != nil {
		return Idea{}, s.notFound(ctx, err, "idea", in.ID)
	}
	return ideaFromRow(r)
}
func (s *service) CreateIdea(ctx context.Context, a Actor, in CreateIdeaInput) (Idea, error) {
	if err := s.admit(ctx, a); err != nil {
		return Idea{}, err
	}
	if !slices.Contains(ideaKinds, in.Kind) {
		return Idea{}, invalid("kind", "required")
	}
	if err := firstErr(checkLen("title", in.Title, 1, MaxTitleLen), checkLen("body_md", in.BodyMD, 0, MaxBodyLen), checkEvidence(in.Evidence), checkLibraryFields(in.LibraryKey, in.TailorAnswers, in.SuggestedWorkflowMD)); err != nil {
		return Idea{}, err
	}
	ev, err := evidenceJSON(in.Evidence)
	if err != nil {
		return Idea{}, err
	}
	answers, err := tailorAnswersJSON(in.TailorAnswers)
	if err != nil {
		return Idea{}, err
	}
	source, chat := IdeaSourceHuman, ""
	if !a.Person() {
		source, chat = IdeaSourceAgent, a.ChatID
	}
	now := s.now()
	row := &store.GtmIdea{OrgID: a.OrgID, Kind: string(in.Kind), Title: in.Title, BodyMd: in.BodyMD, Evidence: ev, Status: string(IdeaProposed), Source: string(source), SourceChatID: chat, CreatedBy: a.UserID, CampaignID: strPtrOrNil(in.CampaignID), LibraryKey: strPtrOrNil(in.LibraryKey), TailorAnswers: answers, SuggestedWorkflowMd: in.SuggestedWorkflowMD, Revision: 1, CreatedAt: now, UpdatedAt: now}
	err = s.store.InTx(ctx, func(ctx context.Context) error {
		if err := s.checkCampaignLink(ctx, a.OrgID, in.CampaignID); err != nil {
			return err
		}
		return s.store.CreateIdea(ctx, row)
	})
	if err != nil {
		return Idea{}, err
	}
	return ideaFromRow(row)
}
func (s *service) UpdateIdea(ctx context.Context, a Actor, in UpdateIdeaInput) (Idea, error) {
	if err := s.admit(ctx, a); err != nil {
		return Idea{}, err
	}
	if err := firstErr(checkID("id", in.ID), checkRevision(in.ExpectedRevision)); err != nil {
		return Idea{}, err
	}
	if in.Kind != nil && !slices.Contains(ideaKinds, *in.Kind) {
		return Idea{}, invalid("kind", "unknown kind")
	}
	if in.Title != nil {
		if err := checkLen("title", *in.Title, 1, MaxTitleLen); err != nil {
			return Idea{}, err
		}
	}
	if in.BodyMD != nil {
		if err := checkLen("body_md", *in.BodyMD, 0, MaxBodyLen); err != nil {
			return Idea{}, err
		}
	}
	if in.Evidence != nil {
		if err := checkEvidence(*in.Evidence); err != nil {
			return Idea{}, err
		}
	}
	var key, workflow string
	var answers []TailorAnswer
	if in.LibraryKey != nil {
		key = *in.LibraryKey
	}
	if in.SuggestedWorkflowMD != nil {
		workflow = *in.SuggestedWorkflowMD
	}
	if in.TailorAnswers != nil {
		answers = *in.TailorAnswers
	}
	if err := checkLibraryFields(key, answers, workflow); err != nil {
		return Idea{}, err
	}
	var out Idea
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		r, err := s.store.GetIdea(ctx, a.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "idea", in.ID)
		}
		if r.Revision != in.ExpectedRevision {
			return conflict(in.ID, in.ExpectedRevision, r.Revision)
		}
		if !a.Person() && IdeaStatus(r.Status) != IdeaProposed {
			return personOnly("edit an idea that is no longer proposed")
		}
		if in.Kind != nil {
			r.Kind = string(*in.Kind)
		}
		if in.Title != nil {
			r.Title = *in.Title
		}
		if in.BodyMD != nil {
			r.BodyMd = *in.BodyMD
		}
		if in.Evidence != nil {
			r.Evidence, err = evidenceJSON(*in.Evidence)
			if err != nil {
				return err
			}
		}
		if in.CampaignID != nil {
			if err := s.checkCampaignLink(ctx, a.OrgID, *in.CampaignID); err != nil {
				return err
			}
			r.CampaignID = strPtrOrNil(*in.CampaignID)
		}
		if in.LibraryKey != nil {
			r.LibraryKey = strPtrOrNil(*in.LibraryKey)
		}
		if in.TailorAnswers != nil {
			r.TailorAnswers, err = tailorAnswersJSON(*in.TailorAnswers)
			if err != nil {
				return err
			}
		}
		if in.SuggestedWorkflowMD != nil {
			r.SuggestedWorkflowMd = *in.SuggestedWorkflowMD
		}
		out, err = s.writeIdea(ctx, a.OrgID, r, in.ExpectedRevision)
		return err
	})
	return out, err
}
func (s *service) SetIdeaStatus(ctx context.Context, a Actor, in SetIdeaStatusInput) (Idea, error) {
	if err := s.admit(ctx, a); err != nil {
		return Idea{}, err
	}
	if err := firstErr(checkID("id", in.ID), checkRevision(in.ExpectedRevision)); err != nil {
		return Idea{}, err
	}
	if !slices.Contains(ideaStatuses, in.Status) {
		return Idea{}, invalid("status", "required")
	}
	if !a.Person() && (in.Status == IdeaAccepted || in.Status == IdeaRejected) {
		return Idea{}, personOnly("accept or reject an idea")
	}
	var out Idea
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		r, err := s.store.GetIdea(ctx, a.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "idea", in.ID)
		}
		if r.Revision != in.ExpectedRevision {
			return conflict(in.ID, in.ExpectedRevision, r.Revision)
		}
		if IdeaStatus(r.Status) == in.Status {
			out, err = ideaFromRow(r)
			return err
		}
		if !a.Person() {
			return personOnly("change an idea's status")
		}
		r.Status = string(in.Status)
		out, err = s.writeIdea(ctx, a.OrgID, r, in.ExpectedRevision)
		return err
	})
	return out, err
}
func (s *service) writeIdea(ctx context.Context, orgID string, r *store.GtmIdea, expected int32) (Idea, error) {
	r.UpdatedAt = s.now()
	if err := s.store.UpdateIdea(ctx, r, expected); err != nil {
		return Idea{}, s.writeErr(err, r.ID, expected, func() (int32, error) {
			cur, err := s.store.GetIdea(ctx, orgID, r.ID)
			if err != nil {
				return 0, err
			}
			return cur.Revision, nil
		})
	}
	cur, err := s.store.GetIdea(ctx, orgID, r.ID)
	if err != nil {
		return Idea{}, s.notFound(ctx, err, "idea", r.ID)
	}
	return ideaFromRow(cur)
}
func (s *service) checkIdeaLink(ctx context.Context, orgID, id string) error {
	if id == "" {
		return nil
	}
	if _, err := s.store.GetIdea(ctx, orgID, id); err != nil {
		if errors.Is(err, ErrNotFound) {
			return &LinkError{Field: "idea_id", ID: id}
		}
		return err
	}
	return nil
}
func (p pgStore) ListIdeas(ctx context.Context, f IdeaFilter) ([]*store.GtmIdea, error) {
	opts := []orm.QueryOption{orm.WhereEq(store.GtmIdeaFieldOrgID, f.OrgID)}
	if f.Kind != "" {
		opts = append(opts, orm.WhereEq(store.GtmIdeaFieldKind, string(f.Kind)))
	}
	if f.Status != "" {
		opts = append(opts, orm.WhereEq(store.GtmIdeaFieldStatus, string(f.Status)))
	}
	opts = append(opts, linkFilter(store.GtmIdeaFieldCampaignID, f.CampaignID)...)
	opts = append(opts, newestFirst, pageOpts(f.Limit, f.Offset))
	return store.ListGtmIdea(ctx, p.db, opts...)
}
func (p pgStore) GetIdea(ctx context.Context, orgID, id string) (*store.GtmIdea, error) {
	rows, err := store.ListGtmIdea(ctx, p.db, byOrgID(orgID, id)...)
	return one(rows, err, "gtm idea")
}
func (p pgStore) CreateIdea(ctx context.Context, r *store.GtmIdea) error {
	return classify(store.CreateGtmIdea(ctx, p.db, r), "create gtm idea")
}
func (p pgStore) UpdateIdea(ctx context.Context, r *store.GtmIdea, expected int32) error {
	v := *r
	v.Revision = expected + 1
	cols := []string{store.GtmIdeaFieldKind, store.GtmIdeaFieldTitle, store.GtmIdeaFieldBodyMd, store.GtmIdeaFieldEvidence, store.GtmIdeaFieldStatus, store.GtmIdeaFieldSource, store.GtmIdeaFieldSourceChatID, store.GtmIdeaFieldCampaignID, store.GtmIdeaFieldRevision, store.GtmIdeaFieldLibraryKey, store.GtmIdeaFieldTailorAnswers, store.GtmIdeaFieldSuggestedWorkflowMd}
	n, err := store.UpdateGtmIdeaWhere(ctx, p.db, &v, cols, atRevision(r.OrgID, r.ID, expected)...)
	return updated(n, err, "update gtm idea")
}
