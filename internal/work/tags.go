// Copyright (c) 2026 Reliant Labs

package work

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/store"
)

func (s *service) tags(ctx context.Context, orgID string) ([]*store.WorkTag, error) {
	return rows[store.WorkTag](ctx, s.deps.DB, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("org_id = ?", orgID).OrderExpr("lower(name), id")
	})
}

func tagTree(all []*store.WorkTag) tree {
	out := tree{}
	for _, t := range all {
		out[t.ID] = deref(t.ParentTagID)
	}
	return out
}

// tagSubtree is the org's tag id and its descendants.
func (s *service) tagSubtree(ctx context.Context, orgID, id string) ([]string, error) {
	all, err := s.tags(ctx, orgID)
	if err != nil {
		return nil, err
	}
	t := tagTree(all)
	if _, ok := t[id]; !ok {
		return nil, svcerr.NotFound("tag")
	}
	return t.subtree(id), nil
}

// requireTags refuses an id that is not a tag of the org.
func (s *service) requireTags(ctx context.Context, orgID string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	n, err := store.CountWorkTag(ctx, s.deps.DB, orm.WhereEq(store.WorkTagFieldOrgID, orgID), orm.WhereIn(store.WorkTagFieldID, ids))
	if err != nil {
		return fmt.Errorf("work: check tags: %w", err)
	}
	if int(n) != len(ids) {
		return svcerr.NotFound("tag")
	}
	return nil
}

func tagFrom(r *store.WorkTag) Tag {
	return Tag{ID: r.ID, Name: r.Name, ParentTagID: deref(r.ParentTagID), Color: r.Color}
}

func tagData(r *store.WorkTag) TagData {
	return TagData{TagID: r.ID, Name: r.Name, ParentTagID: deref(r.ParentTagID)}
}

func tagWriteErr(err error) error {
	if orm.IsUniqueViolation(err) {
		return refuse(ErrDuplicate, "a tag with that name is already there")
	}
	return err
}

// ListTags implements Service.
func (s *service) ListTags(ctx context.Context, actor Actor) ([]Tag, error) {
	if err := s.admit(ctx, actor); err != nil {
		return nil, err
	}
	all, err := s.tags(ctx, actor.OrgID)
	if err != nil {
		return nil, err
	}
	out := make([]Tag, len(all))
	for i, r := range all {
		out[i] = tagFrom(r)
	}
	return out, nil
}

// CreateTag implements Service.
func (s *service) CreateTag(ctx context.Context, actor Actor, in CreateTagInput) (Tag, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Tag{}, err
	}
	actor = s.named(ctx, actor)
	name, err := checkText("name", in.Name, true, maxName)
	if err != nil {
		return Tag{}, err
	}
	color, err := checkText("color", in.Color, false, 32)
	if err != nil {
		return Tag{}, err
	}
	var out Tag
	err = s.tx(ctx, func(ctx context.Context) error {
		if err := s.lockBoard(ctx, actor.OrgID); err != nil {
			return err
		}
		all, err := s.tags(ctx, actor.OrgID)
		if err != nil {
			return err
		}
		if limit := limitFor(actor, MaxTags); len(all) >= limit {
			return full(actor, fmt.Sprintf("The organization has %d tags, the most it may hold", limit),
				"Remove one to add another.", "use an existing tag.")
		}
		id := newID()
		if err := tagTree(all).reparent(id, in.ParentTagID, "tag"); err != nil {
			return err
		}
		now := s.now()
		r := &store.WorkTag{ID: id, OrgID: actor.OrgID, Name: name, ParentTagID: nullable(in.ParentTagID), Color: color, CreatedAt: now, UpdatedAt: now}
		if err := store.CreateWorkTag(ctx, s.deps.DB, r); err != nil {
			return tagWriteErr(err)
		}
		out = tagFrom(r)
		return s.record(ctx, actor, subject{}, EventTagCreated, tagData(r))
	})
	return out, err
}

// UpdateTag implements Service.
func (s *service) UpdateTag(ctx context.Context, actor Actor, in UpdateTagInput) (Tag, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Tag{}, err
	}
	actor = s.named(ctx, actor)
	var name, color string
	var err error
	if in.Name != nil {
		if name, err = checkText("name", *in.Name, true, maxName); err != nil {
			return Tag{}, err
		}
	}
	if in.Color != nil {
		if color, err = checkText("color", *in.Color, false, 32); err != nil {
			return Tag{}, err
		}
	}
	var out Tag
	err = s.tx(ctx, func(ctx context.Context) error {
		if err := s.lockBoard(ctx, actor.OrgID); err != nil {
			return err
		}
		r, err := row[store.WorkTag](ctx, s.deps.DB, actor.OrgID, in.TagID, "tag", "")
		if err != nil {
			return err
		}
		if in.ParentTagID != nil {
			all, err := s.tags(ctx, actor.OrgID)
			if err != nil {
				return err
			}
			if err := tagTree(all).reparent(r.ID, *in.ParentTagID, "tag"); err != nil {
				return err
			}
			r.ParentTagID = nullable(*in.ParentTagID)
		}
		if in.Name != nil {
			r.Name = name
		}
		if in.Color != nil {
			r.Color = color
		}
		if err := store.UpdateWorkTagMasked(ctx, s.deps.DB, r, []string{store.WorkTagFieldName, store.WorkTagFieldParentTagID, store.WorkTagFieldColor}); err != nil {
			return tagWriteErr(err)
		}
		out = tagFrom(r)
		return s.record(ctx, actor, subject{}, EventTagUpdated, tagData(r))
	})
	return out, err
}

// DeleteTag implements Service.
func (s *service) DeleteTag(ctx context.Context, actor Actor, tagID string) error {
	if err := s.admit(ctx, actor); err != nil {
		return err
	}
	actor = s.named(ctx, actor)
	return s.tx(ctx, func(ctx context.Context) error {
		if err := s.lockBoard(ctx, actor.OrgID); err != nil {
			return err
		}
		r, err := row[store.WorkTag](ctx, s.deps.DB, actor.OrgID, tagID, "tag", "")
		if err != nil {
			return err
		}
		children, err := store.CountWorkTag(ctx, s.deps.DB, orm.WhereEq(store.WorkTagFieldOrgID, actor.OrgID), orm.WhereEq(store.WorkTagFieldParentTagID, tagID))
		if err != nil {
			return err
		}
		if children > 0 {
			return refuse(ErrConflict, "the tag has tags under it; move or delete those first")
		}
		if err := store.DeleteWorkTag(ctx, s.deps.DB, r.ID); err != nil {
			return fmt.Errorf("work: delete tag: %w", err)
		}
		return s.record(ctx, actor, subject{}, EventTagDeleted, tagData(r))
	})
}
