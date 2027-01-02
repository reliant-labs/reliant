// Copyright (c) 2026 Reliant Labs

package work

import (
	"context"
	"fmt"
	"net/url"
	"slices"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/store"
)

// Comments and links of a task or goal.

// oneSubject checks that a task or a goal is named, not both, and is the
// org's.
func (s *service) oneSubject(ctx context.Context, orgID, taskID, goalID string) (subject, error) {
	if (taskID == "") == (goalID == "") {
		return subject{}, invalid("task_id", "a task or a goal, exactly one")
	}
	return subject{taskID: taskID, goalID: goalID}, s.requireSubject(ctx, orgID, taskID, goalID)
}

// of narrows a query over comments or links to a subject's rows.
func (on subject) of(q *bun.SelectQuery) *bun.SelectQuery {
	if on.taskID != "" {
		return q.Where("task_id = ?", on.taskID)
	}
	return q.Where("goal_id = ?", on.goalID)
}

func commentFrom(r *store.WorkComment) Comment {
	return Comment{
		ID: r.ID, TaskID: deref(r.TaskID), GoalID: deref(r.GoalID), Body: r.Body, CreatedAt: r.CreatedAt,
		Author: Author{Kind: ActorKind(r.AuthorKind), UserID: r.AuthorUserID, WorkflowName: r.AuthorWorkflow},
	}
}

func (s *service) insertComment(ctx context.Context, actor Actor, on subject, body string) (Comment, error) {
	r := &store.WorkComment{
		ID: newID(), OrgID: actor.OrgID, TaskID: nullable(on.taskID), GoalID: nullable(on.goalID), Body: body, CreatedAt: s.now(),
		AuthorKind: string(actor.Kind), AuthorUserID: actor.UserID, AuthorRunID: actor.RunID, AuthorWorkflow: actor.WorkflowName,
	}
	if err := store.CreateWorkComment(ctx, s.deps.DB, r); err != nil {
		return Comment{}, fmt.Errorf("work: comment: %w", err)
	}
	typ := EventTaskCommented
	if on.goalID != "" {
		typ = EventGoalCommented
	}
	return commentFrom(r), s.record(ctx, actor, on, typ, CommentData{CommentID: r.ID})
}

// AddComment implements Service.
func (s *service) AddComment(ctx context.Context, actor Actor, in AddCommentInput) (Comment, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Comment{}, err
	}
	actor = s.named(ctx, actor)
	body, err := checkText("body", in.Body, true, maxComment)
	if err != nil {
		return Comment{}, err
	}
	var out Comment
	err = s.tx(ctx, func(ctx context.Context) error {
		on, err := s.oneSubject(ctx, actor.OrgID, in.TaskID, in.GoalID)
		if err != nil {
			return err
		}
		if !actor.Person() {
			if err := s.lockSubject(ctx, actor.OrgID, on); err != nil {
				return err
			}
			if err := s.roomForComment(ctx, actor, on); err != nil {
				return err
			}
		}
		out, err = s.insertComment(ctx, actor, on, body)
		return err
	})
	return out, err
}

// newestComments is the subject's newest comments, oldest first, and how many
// it has.
func (s *service) newestComments(ctx context.Context, orgID string, on subject) ([]Comment, int32, error) {
	var found []*store.WorkComment
	q := on.of(s.deps.DB.Bun().NewSelect().Model(&found).Where("org_id = ?", orgID))
	total, err := q.OrderExpr("created_at DESC, id DESC").Limit(DefaultPageSize).ScanAndCount(ctx)
	if err != nil {
		return nil, 0, fmt.Errorf("work: list comments: %w", err)
	}
	slices.Reverse(found)
	out := make([]Comment, len(found))
	for i, r := range found {
		out[i] = commentFrom(r)
	}
	return out, int32(total), nil
}

// ListComments implements Service.
func (s *service) ListComments(ctx context.Context, actor Actor, in ListCommentsInput) (CommentPage, error) {
	if err := s.admit(ctx, actor); err != nil {
		return CommentPage{}, err
	}
	p, err := pageOf(in.Page)
	if err != nil {
		return CommentPage{}, err
	}
	on, err := s.oneSubject(ctx, actor.OrgID, in.TaskID, in.GoalID)
	if err != nil {
		return CommentPage{}, err
	}
	var found []*store.WorkComment
	q := on.of(s.deps.DB.Bun().NewSelect().Model(&found).Where("org_id = ?", actor.OrgID))
	if in.CommentID != "" {
		q = q.Where("id = ?", in.CommentID)
	}
	total, err := q.OrderExpr("created_at, id").Limit(p.limit).Offset(p.offset).ScanAndCount(ctx)
	if err != nil {
		return CommentPage{}, fmt.Errorf("work: list comments: %w", err)
	}
	out := CommentPage{Comments: make([]Comment, len(found)), PageResult: p.result(len(found), total)}
	for i, r := range found {
		out.Comments[i] = commentFrom(r)
	}
	return out, nil
}

// linkFrom is a link as the actor sees it. One they may not read says only
// its kind and that it is private.
func (s *service) linkFrom(ctx context.Context, actor Actor, chats *chatReader, r *store.WorkLink) Link {
	out := Link{ID: r.ID, TaskID: deref(r.TaskID), GoalID: deref(r.GoalID), Kind: LinkKind(r.Kind)}
	readable := true
	switch out.Kind {
	case LinkChat:
		readable = chats.mayRead(ctx, r.Ref)
	case LinkRun:
		readable = chats.mayReadRun(ctx, r.Ref)
	}
	if !readable {
		out.Private = true
		return out
	}
	out.Ref, out.URL, out.Title, out.CreatedAt = r.Ref, r.URL, r.Title, r.CreatedAt
	out.CreatedBy = Author{Kind: ActorKind(r.CreatedByKind), UserID: r.CreatedByUserID, WorkflowName: r.CreatedByWorkflow}
	if out.Kind == LinkPullRequest {
		out.Status = s.pullRequestStatus(ctx, actor.UserID, r.Ref)
	}
	return out
}

func (s *service) links(ctx context.Context, actor Actor, on subject) ([]Link, error) {
	found, err := rows[store.WorkLink](ctx, s.deps.DB, func(q *bun.SelectQuery) *bun.SelectQuery {
		return on.of(q.Where("org_id = ?", actor.OrgID)).OrderExpr("created_at, id")
	})
	if err != nil {
		return nil, err
	}
	chats := s.chatReader(actor)
	out := make([]Link, len(found))
	for i, r := range found {
		out[i] = s.linkFrom(ctx, actor, chats, r)
	}
	return out, nil
}

// checkWebURL accepts only an http(s) URL: the web renders it as a link.
func checkWebURL(field, v string) error {
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return invalid(field, "an http or https URL")
	}
	return nil
}

// checkLinkTarget checks that the actor may point at what the link names.
func (s *service) checkLinkTarget(ctx context.Context, actor Actor, kind LinkKind, ref string) error {
	switch kind {
	case LinkChat:
		if !s.chatReader(actor).mayRead(ctx, ref) {
			return svcerr.NotFound("chat")
		}
	case LinkRun:
		if !s.chatReader(actor).mayReadRun(ctx, ref) {
			return svcerr.NotFound("run")
		}
	case LinkTask:
		return s.requireSubject(ctx, actor.OrgID, ref, "")
	case LinkPullRequest:
		if _, _, ok := parsePullRequest(ref); !ok {
			return invalid("ref", "a pull request as owner/name#number")
		}
	case LinkURL:
		return checkWebURL("ref", ref)
	}
	return nil
}

// AddLink implements Service.
func (s *service) AddLink(ctx context.Context, actor Actor, in AddLinkInput) (Link, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Link{}, err
	}
	actor = s.named(ctx, actor)
	if !slices.Contains(AllLinkKinds, in.Kind) {
		return Link{}, invalid("kind", "not a link kind")
	}
	ref, err := checkText("ref", in.Ref, true, 2048)
	if err != nil {
		return Link{}, err
	}
	address, err := checkText("url", in.URL, false, 2048)
	if err != nil {
		return Link{}, err
	}
	if address != "" {
		if err := checkWebURL("url", address); err != nil {
			return Link{}, err
		}
	}
	title, err := checkText("title", in.Title, false, 300)
	if err != nil {
		return Link{}, err
	}
	var out Link
	err = s.tx(ctx, func(ctx context.Context) error {
		on, err := s.oneSubject(ctx, actor.OrgID, in.TaskID, in.GoalID)
		if err != nil {
			return err
		}
		if err := s.checkLinkTarget(ctx, actor, in.Kind, ref); err != nil {
			return err
		}
		if err := s.lockSubject(ctx, actor.OrgID, on); err != nil {
			return err
		}
		id := newID()
		// ON CONFLICT DO NOTHING, so the same link added twice is the one
		// that is there.
		if _, err := s.deps.DB.Exec(ctx, `INSERT INTO work_links
			(id, org_id, task_id, goal_id, kind, ref, url, title, created_by_kind, created_by_user_id, created_by_run_id, created_by_workflow, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13) ON CONFLICT DO NOTHING`,
			id, actor.OrgID, nullable(on.taskID), nullable(on.goalID), string(in.Kind), ref, address, title,
			string(actor.Kind), actor.UserID, actor.RunID, actor.WorkflowName, s.now()); err != nil {
			return fmt.Errorf("work: add link: %w", err)
		}
		found, err := rows[store.WorkLink](ctx, s.deps.DB, func(q *bun.SelectQuery) *bun.SelectQuery {
			return on.of(q.Where("org_id = ?", actor.OrgID)).Where("kind = ?", string(in.Kind)).Where("ref = ?", ref)
		})
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return fmt.Errorf("work: the link just added is not there")
		}
		out = s.linkFrom(ctx, actor, s.chatReader(actor), found[0])
		if found[0].ID != id {
			return nil
		}
		if err := s.checkLinkCount(ctx, actor, on); err != nil {
			return err
		}
		typ := EventTaskLinked
		if on.goalID != "" {
			typ = EventGoalLinked
		}
		return s.record(ctx, actor, on, typ, linkData(in.Kind, ref))
	})
	return out, err
}

// RemoveLink implements Service.
func (s *service) RemoveLink(ctx context.Context, actor Actor, linkID string) error {
	if err := s.admit(ctx, actor); err != nil {
		return err
	}
	actor = s.named(ctx, actor)
	return s.tx(ctx, func(ctx context.Context) error {
		r, err := row[store.WorkLink](ctx, s.deps.DB, actor.OrgID, linkID, "link", "UPDATE")
		if err != nil {
			return err
		}
		if err := store.DeleteWorkLink(ctx, s.deps.DB, r.ID); err != nil {
			return fmt.Errorf("work: remove link: %w", err)
		}
		on, typ := onTask(deref(r.TaskID)), EventTaskUnlinked
		if r.GoalID != nil {
			on, typ = onGoal(*r.GoalID), EventGoalUnlinked
		}
		return s.record(ctx, actor, on, typ, linkData(LinkKind(r.Kind), r.Ref))
	})
}
