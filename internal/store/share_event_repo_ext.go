// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for ShareEvent. The generated share_event_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: shareEventRepo (a *crud.Repo[ShareEvent]) and the
//     package-level GetShareEventByID / ListShareEvent / CreateShareEvent / UpdateShareEvent / DeleteShareEvent
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     ShareEvent struct (or your own row type).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Example (uncomment and adapt):
//
//	func FindShareEventBy(ctx context.Context, db orm.Context, /* args */) ([]*ShareEvent, error) {
//		var rows []*ShareEvent
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("org_id = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveShareEvents(ctx context.Context, db orm.Context) ([]*ShareEvent, error) {
//		return ListShareEvent(ctx, db, orm.WhereEq("org_id", true))
//	}
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Read-only sharing (control-plane docs/design/org-sharing.md §2, §9). The
// visibility columns of projects, chats and workflow_drafts are read and
// written only here and decided on only in internal/authz.

// shareTables names the table each shareable kind lives in. The set is
// closed: a kind not here is refused, never interpolated.
var shareTables = map[core.ShareKind]string{
	core.ShareKindProject:  "projects",
	core.ShareKindChat:     "chats",
	core.ShareKindWorkflow: "workflow_drafts",
}

// ApplyShareChange sets one resource's visibility and records the change in
// share_events, as one unit: run it inside a transaction (db.RunTx) so the
// two land together.
//
// The UPDATE applies only while the row still has c.OwnerUserID as its owner
// and c.OrgID as its org, and only when it changes something: a change
// decided on a stale read, a missing row, and a no-op (sharing what is
// shared, clearing what is private) write nothing and record nothing. It
// reports whether the visibility changed. shared_at is stamped with c.At on
// a share and cleared otherwise; nothing else on the row (updated_at,
// last_active, unread) moves, so changing who may read a resource is not
// activity on it.
func ApplyShareChange(ctx context.Context, db orm.Context, c core.ShareChange) (bool, error) {
	var changed bool
	// Joins the caller's transaction. Opened here too so that a project's
	// following chats can never be reset without its change, or it without
	// them.
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		var err error
		changed, err = applyShareChange(ctx, db, c)
		return err
	})
	return changed, err
}

func applyShareChange(ctx context.Context, db orm.Context, c core.ShareChange) (bool, error) {
	table, ok := shareTables[c.Kind]
	if !ok {
		return false, fmt.Errorf("share: unknown resource kind %q", c.Kind)
	}
	switch c.Action {
	case core.ShareActionShare, core.ShareActionUnshare, core.ShareActionAdminUnshare:
	default:
		return false, fmt.Errorf("share: unknown action %q", c.Action)
	}
	if c.Follow && (c.Kind != core.ShareKindChat || c.Action != core.ShareActionShare) {
		return false, fmt.Errorf("share: only sharing a chat can follow its project")
	}
	if c.ResourceID == "" || c.OrgID == "" || c.OwnerUserID == "" || c.ActorUserID == "" {
		return false, fmt.Errorf("share: resource, org, owner and actor are required")
	}
	at := c.At
	if at.IsZero() {
		at = time.Now()
	}
	at = at.UTC()

	// A project's sharing decides who reads the chats that follow it, so they
	// are made private before it changes (makeFollowersPrivate).
	if c.Kind == core.ShareKindProject {
		applies, err := makeFollowersPrivate(ctx, db, c, at)
		if err != nil || !applies {
			return false, err
		}
	}

	q := db.Bun().NewUpdate().TableExpr(table).
		Where("id = ?", c.ResourceID).
		Where("user_id = ?", c.OwnerUserID).
		Where("org_id = ?", c.OrgID)
	switch to := c.To(); {
	case to == core.VisibilityPrivate:
		q = q.Set("visibility = NULL").
			Set("shared_at = NULL").
			Where("visibility IS NOT NULL")
	case c.Kind == core.ShareKindChat:
		// Compared with what is stored, not with who reads it now: sharing a
		// following chat stores 'org', and following a shared one 'project'.
		q = q.Set("visibility = ?", string(to)).
			Set("shared_at = ?", at).
			Where("visibility IS DISTINCT FROM ?", string(to))
	default:
		q = q.Set("visibility = ?", string(to)).
			Set("shared_at = ?", at).
			Where("visibility IS NULL")
	}
	res, err := q.Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("share: setting %s visibility: %w", c.Kind, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, nil
	}
	if err := CreateShareEvent(ctx, db, &ShareEvent{
		ID:           uuid.NewString(),
		OrgID:        c.OrgID,
		ResourceKind: string(c.Kind),
		ResourceID:   c.ResourceID,
		OwnerUserID:  c.OwnerUserID,
		ActorUserID:  c.ActorUserID,
		Action:       string(c.Action),
		CreatedAt:    at,
	}); err != nil {
		return false, fmt.Errorf("share: recording the change: %w", err)
	}
	return true, nil
}

// A CHAT THAT FOLLOWS ITS PROJECT (chats.visibility 'project') is stored so
// only while every project of it, its own and the attached ones, is shared
// with its org. Whatever ends that stores the chat private in the same
// transaction (never behind the chat_follow switch), so sharing a project
// never reveals a chat that was already there.

// followingChatsOfSQL locks, in id order, the following chats that have
// project ?0 as their own or an attached one.
const followingChatsOfSQL = `
SELECT id FROM chats
WHERE id IN (SELECT id FROM chats WHERE project_id = ?0
             UNION SELECT chat_id FROM chat_projects WHERE project_id = ?0)
  AND visibility = 'project'
ORDER BY id FOR NO KEY UPDATE`

// makeChatsPrivateSQL stores private each chat of ?0 that follows its
// project, recording each in share_events as ?2 by ?1 (empty: its owner).
const makeChatsPrivateSQL = `
WITH cleared AS (
    UPDATE chats SET visibility = NULL, shared_at = NULL
    WHERE id IN (?0) AND visibility = 'project'
    RETURNING id, org_id, user_id
)
INSERT INTO share_events (id, org_id, resource_kind, resource_id, owner_user_id, actor_user_id, action, created_at)
SELECT gen_random_uuid()::text, org_id, 'chat', id, user_id, COALESCE(NULLIF(?1, ''), user_id), ?2, ?3
FROM cleared`

// makeChatsPrivate stores private those of chatIDs that follow their project,
// and reports how many did.
func makeChatsPrivate(ctx context.Context, db orm.Context, chatIDs []string, actorUserID string, action core.ShareAction, at time.Time) (int64, error) {
	if len(chatIDs) == 0 {
		return 0, nil
	}
	res, err := db.Bun().NewRaw(makeChatsPrivateSQL, bun.List(chatIDs), actorUserID, string(action), at.UTC()).Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("share: making following chats private: %w", err)
	}
	return res.RowsAffected()
}

// makeFollowingChatsPrivate stores private every following chat that has
// projectID as its own or an attached project, and reports how many. It runs
// in the caller's transaction, which already holds the project's row lock.
func makeFollowingChatsPrivate(ctx context.Context, db orm.Context, projectID, actorUserID string, action core.ShareAction, at time.Time) (int64, error) {
	var ids []string
	if err := db.Bun().NewRaw(followingChatsOfSQL, projectID).Scan(ctx, &ids); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("share: locking following chats: %w", err)
	}
	return makeChatsPrivate(ctx, db, ids, actorUserID, action, at)
}

// makeFollowersPrivate is what a project's share change does to the following
// chats before the project changes: it locks the project row and, when the
// change applies to it (ApplyShareChange's own predicate), stores them
// private. On an unshare that is what the org feed reports. On a share there
// is none to lose; one left behind (a race, an older release) must not be
// revealed by the share. applies is false when the change would write
// nothing.
func makeFollowersPrivate(ctx context.Context, db orm.Context, c core.ShareChange, at time.Time) (applies bool, err error) {
	shared, action := "IS NOT NULL", c.Action
	if c.To() != core.VisibilityPrivate {
		shared, action = "IS NULL", core.ShareActionUnshare
	}
	var ids []string
	if err := db.Bun().NewRaw("SELECT id FROM projects WHERE id = ?0 AND user_id = ?1 AND org_id = ?2 AND visibility "+shared+" FOR NO KEY UPDATE",
		c.ResourceID, c.OwnerUserID, c.OrgID).Scan(ctx, &ids); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("share: locking the project: %w", err)
	}
	if len(ids) == 0 {
		return false, nil
	}
	if _, err := makeFollowingChatsPrivate(ctx, db, c.ResourceID, c.ActorUserID, action, at); err != nil {
		return false, err
	}
	return true, nil
}

// LockSharedProjects reads those of projectIDs that are shared, holding their
// rows FOR SHARE until ctx's transaction ends, so none can stop being shared
// between that read and a chat being stored as following it. A project that is
// private or gone is left out and not locked: a chat of it stays private,
// which needs no lock. It runs in a transaction, before any chat lock.
func LockSharedProjects(ctx context.Context, db orm.Context, projectIDs []string) ([]*core.Project, error) {
	if len(projectIDs) == 0 {
		return nil, nil
	}
	var rows []*Project
	if err := db.Bun().NewSelect().Model(&rows).Where("id IN (?)", bun.List(projectIDs)).
		Where("visibility = ?", string(core.VisibilityOrg)).
		OrderExpr("id").For("SHARE").Scan(ctx); err != nil {
		return nil, fmt.Errorf("share: locking the chat's projects: %w", err)
	}
	out := make([]*core.Project, len(rows))
	for i, row := range rows {
		out[i] = projectToCore(row)
	}
	return out, nil
}

// chatProjectIDsSQL is each chat of ?0 with each of its projects, its own and
// the attached ones.
const chatProjectIDsSQL = `
SELECT id AS chat_id, project_id FROM chats WHERE id IN (?0)
UNION ALL SELECT chat_id, project_id FROM chat_projects WHERE chat_id IN (?0)`

// LockChatsForAccess locks, for a transaction that changes chats' access,
// their shared projects (LockSharedProjects) and then the chats in id order,
// before the first write: a change's org-feed row lock is never held while
// another chat's row is waited for. It returns every project id of each chat
// as it is under those locks, and the shared projects it holds: a chat may be
// set to follow only when all of its ids are among them.
func LockChatsForAccess(ctx context.Context, db orm.Context, chatIDs []string) (map[string][]string, []*core.Project, error) {
	if len(chatIDs) == 0 {
		return map[string][]string{}, nil, nil
	}
	type chatProject struct {
		ChatID    string `bun:"chat_id"`
		ProjectID string `bun:"project_id"`
	}
	read := func() ([]chatProject, error) {
		var rows []chatProject
		if err := db.Bun().NewRaw(chatProjectIDsSQL, bun.List(chatIDs)).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("share: reading the chats' projects: %w", err)
		}
		return rows, nil
	}
	before, err := read()
	if err != nil {
		return nil, nil, err
	}
	projectIDs := make([]string, len(before))
	for i, r := range before {
		projectIDs[i] = r.ProjectID
	}
	shared, err := LockSharedProjects(ctx, db, projectIDs)
	if err != nil {
		return nil, nil, err
	}
	if _, err := db.Bun().NewRaw(`SELECT id FROM chats WHERE id IN (?0) ORDER BY id FOR NO KEY UPDATE`, bun.List(chatIDs)).Exec(ctx); err != nil {
		return nil, nil, fmt.Errorf("share: locking the chats: %w", err)
	}
	// Read again, in a statement of its own: it sees a move or attach that
	// committed while the locks were waited for.
	after, err := read()
	if err != nil {
		return nil, nil, err
	}
	out := make(map[string][]string, len(chatIDs))
	for _, r := range after {
		out[r.ChatID] = append(out[r.ChatID], r.ProjectID)
	}
	return out, shared, nil
}

// followingChat is the chat's org and owner while it follows its project, nil
// otherwise.
func followingChat(ctx context.Context, db orm.Context, chatID string) (*followingChatRow, error) {
	var rows []followingChatRow
	if err := db.Bun().NewRaw(`SELECT org_id, user_id FROM chats WHERE id = ?0 AND visibility = 'project'`, chatID).
		Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("share: reading the chat's access: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return &rows[0], nil
}

type followingChatRow struct {
	OrgID  string `bun:"org_id"`
	UserID string `bun:"user_id"`
}

// ListShareEvents lists the visibility changes recorded for one resource,
// newest first: its share history.
func ListShareEvents(ctx context.Context, db orm.Context, kind core.ShareKind, resourceID string) ([]*core.ShareEvent, error) {
	rows, err := ListShareEvent(ctx, db,
		orm.WhereEq(ShareEventFieldResourceKind, string(kind)),
		orm.WhereEq(ShareEventFieldResourceID, resourceID),
		orm.WithOrderBy(ShareEventFieldCreatedAt, orm.Desc))
	if err != nil {
		return nil, fmt.Errorf("listing share events: %w", err)
	}
	out := make([]*core.ShareEvent, len(rows))
	for i, r := range rows {
		out[i] = &core.ShareEvent{
			ID: r.ID, OrgID: r.OrgID, Kind: core.ShareKind(r.ResourceKind), ResourceID: r.ResourceID,
			OwnerUserID: r.OwnerUserID, ActorUserID: r.ActorUserID, Action: core.ShareAction(r.Action), CreatedAt: r.CreatedAt,
		}
		if r.TargetUserID != nil {
			out[i].TargetUserID = *r.TargetUserID
		}
		if r.Role != nil {
			out[i].Role = core.ChatMemberRole(*r.Role)
		}
	}
	return out, nil
}

// ListSharedChats lists the chats of f.OrgID shared with the org or with
// f.ViewerUserID, most recently active first, leaving out f.ViewerUserID's own
// (those are in their own list) and archived chats: those their owners shared,
// those that follow a project shared with the org, and those that follow a
// project the viewer was named on (whereChatShared). It is a
// visibility predicate, not a decision: the caller still passes each row
// through authz (a viewer must be a live member of the org). Every row carries
// its project's sharing. An empty org or viewer lists nothing.
func ListSharedChats(ctx context.Context, db orm.Context, f core.SharedChatFilters) ([]*core.Chat, error) {
	if f.OrgID == "" || f.ViewerUserID == "" {
		return []*core.Chat{}, nil
	}
	rows, err := ListChatsWithActivity(ctx, db, sharedChatsOptions(f)...)
	if err != nil {
		return nil, fmt.Errorf("failed to list shared chats: %w", err)
	}
	return withChatProjects(ctx, db, chatsFromView(rows), nil)
}

// whereChatShared keeps the chats of orgID that viewerUserID may read without
// a grant on the chat itself: shared by their owner, following a project
// shared with that org, or following a project of that org that is the
// viewer's (its user_id) or names them. The list's org_id predicate is what
// makes the chat's org and the project's one.
//
// The IN stands beside the rule, not in it: it is the predicate of
// chats_shared_or_following_by_org, which the planner must be able to prove.
func whereChatShared(orgID, viewerUserID string) orm.QueryOption {
	return func(q *bun.SelectQuery) {
		visibility := bun.Ident(ChatsWithActivityFieldVisibility)
		project := bun.Ident(ChatsWithActivityFieldProjectID)
		q.Where("? IN ('org', 'project')", visibility).
			Where(`(? = 'org' OR EXISTS (SELECT 1 FROM projects sp WHERE sp.id = ? AND sp.org_id = ? AND (sp.visibility = 'org'
				OR sp.user_id = ? OR EXISTS (SELECT 1 FROM project_members pm WHERE pm.project_id = sp.id AND pm.user_id = ?))))`,
				visibility, project, orgID, viewerUserID, viewerUserID)
	}
}

// whereProjectShared keeps the projects viewerUserID may read as a viewer:
// shared with their org, or naming them. The list's org_id predicate bounds
// both. The named ids are an array so that each arm has its own index
// (projects_shared_by_org, the primary key).
func whereProjectShared(viewerUserID string) orm.QueryOption {
	return func(q *bun.SelectQuery) {
		q.Where("(visibility = 'org' OR id = ANY(ARRAY(SELECT project_id FROM project_members WHERE user_id = ?)))", viewerUserID)
	}
}

// sharedChatsOptions is ListSharedChats' query.
func sharedChatsOptions(f core.SharedChatFilters) []orm.QueryOption {
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	opts := []orm.QueryOption{
		orm.WhereEq(ChatsWithActivityFieldOrgID, f.OrgID),
		whereChatShared(f.OrgID, f.ViewerUserID),
		orm.WhereNotEq(ChatsWithActivityFieldUserID, f.ViewerUserID),
		orm.WhereNotEq(ChatsWithActivityFieldState, core.ChatStateArchived),
		whereProjectLive(ChatsWithActivityFieldProjectID),
	}
	if projects := f.Projects(); len(projects) > 0 {
		opts = append(opts, whereProjectIn(ChatsWithActivityFieldProjectID, projects))
	}
	if f.AppName != nil {
		opts = append(opts, orm.WhereEq(ChatsWithActivityFieldAppName, *f.AppName))
	}
	opts = append(opts,
		orm.WithOrderBy(ChatsWithActivityFieldLastActive, orm.Desc),
		orm.WithOrderBy(ChatsWithActivityFieldID, orm.Asc),
		orm.WithLimit(limit))
	if f.Offset > 0 {
		opts = append(opts, orm.WithOffset(f.Offset))
	}
	return opts
}

// ListSharedProjects lists the projects of f.OrgID their owners shared with
// the org or named f.ViewerUserID on, most recently active first, leaving out
// f.ViewerUserID's own. Like
// ListSharedChats it is a visibility predicate; the caller decides each row
// through authz. An empty org or viewer lists nothing.
func ListSharedProjects(ctx context.Context, db orm.Context, f core.SharedProjectFilters) ([]*core.Project, error) {
	if f.OrgID == "" || f.ViewerUserID == "" {
		return []*core.Project{}, nil
	}
	rows, err := ListProject(ctx, db, sharedProjectsOptions(f)...)
	if err != nil {
		return nil, fmt.Errorf("failed to list shared projects: %w", err)
	}
	out := make([]*core.Project, len(rows))
	for i, row := range rows {
		out[i] = projectToCore(row)
	}
	return out, nil
}

// sharedProjectsOptions is ListSharedProjects' query.
func sharedProjectsOptions(f core.SharedProjectFilters) []orm.QueryOption {
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	return []orm.QueryOption{
		orm.WhereEq(ProjectFieldOrgID, f.OrgID),
		whereProjectShared(f.ViewerUserID),
		orm.WhereNotEq(ProjectFieldUserID, f.ViewerUserID),
		orm.WhereIsNull(ProjectFieldDeleteAfter),
		orm.WhereIsNull(ProjectFieldKind), // never an Engine app project
		orm.WithOrderBy(ProjectFieldLastActive, orm.Desc),
		orm.WithOrderBy(ProjectFieldID, orm.Asc),
		orm.WithLimit(limit),
		orm.WithOffset(f.Offset),
	}
}

// ProjectCandidates selects the projects of one org a viewer may be able to
// read, for a caller that decides each one through authz: the viewer's own,
// those shared with the org (visibility 'org') and those naming the viewer,
// never one scheduled for deletion. OrgID "" (a deployment without orgs) selects the viewer's own
// projects that have no org.
type ProjectCandidates struct {
	OrgID        string
	ViewerUserID string
	// AnyTag narrows to projects carrying at least one of these tags
	// (tags && AnyTag, the GIN index). Empty: every project with a tag.
	AnyTag []string
}

// ListTaggedProjectCandidates lists all of f's candidates that carry a tag
// (any of f.AnyTag when set), most recently active first. A visibility
// predicate: the caller decides each row (authz.ReadProjectAccess). No limit:
// tag-rule membership and tag counts must cover the complete matching set.
func ListTaggedProjectCandidates(ctx context.Context, db orm.Context, f ProjectCandidates) ([]*core.Project, error) {
	if f.ViewerUserID == "" {
		return []*core.Project{}, nil
	}
	var rows []*Project
	// Never an Engine app's hidden app project (projects.kind).
	q := db.Bun().NewSelect().Model(&rows).Where("delete_after IS NULL").Where("kind IS NULL")
	if f.OrgID == "" {
		q = q.Where("org_id IS NULL AND user_id = ?", f.ViewerUserID)
	} else {
		q = q.Where("org_id = ?", f.OrgID).
			WhereGroup(" AND ", func(sq *bun.SelectQuery) *bun.SelectQuery {
				return sq.Where("user_id = ?", f.ViewerUserID).WhereOr("visibility = ?", string(core.VisibilityOrg)).
					WhereOr("id = ANY(ARRAY(SELECT project_id FROM project_members WHERE user_id = ?))", f.ViewerUserID)
			})
	}
	if len(f.AnyTag) > 0 {
		q = q.Where("tags && ?", pgdialect.Array(f.AnyTag))
	} else {
		q = q.Where("cardinality(tags) > 0")
	}
	if err := q.OrderExpr("last_active DESC, id").Scan(ctx); err != nil {
		return nil, fmt.Errorf("list tagged projects: %w", err)
	}
	out := make([]*core.Project, len(rows))
	for i, row := range rows {
		out[i] = projectToCore(row)
	}
	return out, nil
}

// ListSharedWorkflowDrafts lists the saved workflows of f.OrgID their owners
// shared with the org, most recently shared first, leaving out
// f.ViewerUserID's own and those their owner hid (is_hidden: retired from
// their own pickers, so not offered to the team either). Like ListSharedChats
// it is a visibility predicate; the caller decides each row through authz.
// An empty org or viewer lists nothing.
func ListSharedWorkflowDrafts(ctx context.Context, db orm.Context, f core.SharedWorkflowDraftFilters) ([]*core.WorkflowDraft, error) {
	if f.OrgID == "" || f.ViewerUserID == "" {
		return []*core.WorkflowDraft{}, nil
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	rows, err := ListWorkflowDraft(ctx, db,
		orm.WhereEq(WorkflowDraftFieldOrgID, f.OrgID),
		orm.WhereEq(WorkflowDraftFieldVisibility, string(core.VisibilityOrg)),
		orm.WhereNotEq(WorkflowDraftFieldUserID, f.ViewerUserID),
		orm.WhereEq(WorkflowDraftFieldIsHidden, false),
		orm.WithOrderBy(WorkflowDraftFieldSharedAt, orm.Desc),
		orm.WithOrderBy(WorkflowDraftFieldID, orm.Asc),
		orm.WithLimit(limit),
		orm.WithOffset(f.Offset))
	if err != nil {
		return nil, fmt.Errorf("failed to list shared workflow drafts: %w", err)
	}
	out := make([]*core.WorkflowDraft, len(rows))
	for i, row := range rows {
		out[i] = workflowDraftToCore(row)
	}
	return out, nil
}

// visibilityOf maps a nullable visibility column onto core.Visibility (NULL
// is private).
func visibilityOf(col *string) core.Visibility {
	if col == nil {
		return core.VisibilityPrivate
	}
	return core.Visibility(*col)
}

// ShareEventExtra carries fields on ShareEvent that are NOT columns — computed
// values, transient state, anything derived rather than stored. ShareEvent is
// embedded on ShareEventExtra (see share_event_orm.go), so a field added here is a field on
// every ShareEvent value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type ShareEventExtra struct {
}
