// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for ChatProject. The generated chat_project_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: chatProjectRepo (a *crud.Repo[ChatProject]) and the
//     package-level GetChatProjectByPK / ListChatProject / CreateChatProject / UpsertChatProject, keyed by
//     the whole composite key (chat_id, project_id), plus UpdateChatProject / DeleteChatProjectByPK
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     ChatProject struct (or your own row type).
//     Placeholders follow the path: bun's `?` off db.Bun() (builders,
//     NewRaw); postgres's $1, $2, … in db.Exec / db.Query / db.QueryRow,
//     which send the SQL as written (`?` there is the jsonb operator).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Each exported func(ctx context.Context, db orm.Context, …) in this file is
// also a method of ChatProjectExtStore (chat_project_ext_store_gen.go, regenerated
// from this file every forge generate), the handle bound: name that in a
// service's Deps — forge wires and mocks it — instead of hand-writing an
// adapter over these functions.
//
// Example (uncomment and adapt):
//
//	func FindChatProjectBy(ctx context.Context, db orm.Context, /* args */) ([]*ChatProject, error) {
//		var rows []*ChatProject
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("daemon_id = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveChatProjects(ctx context.Context, db orm.Context) ([]*ChatProject, error) {
//		return ListChatProject(ctx, db, orm.WhereEq("daemon_id", true))
//	}
//
// A write over many rows is ONE set-based statement, never List then an
// UpdateChatProjectMasked per row (N round trips: it times out at scale). The
// generated UpdateChatProjectWhere(ctx, db, values, fields, filters...) is that
// statement over List's own filters. For one it cannot express, go through
// db.Bun() like any raw query (there is no orm.Ident — name columns in the
// SQL, values as `?` arguments):
//
//	func MoveChatProjects(ctx context.Context, db orm.Context, from, to any) (int64, error) {
//		res, err := db.Bun().NewUpdate().Model((*ChatProject)(nil)).
//			Set("daemon_id = ?", to).
//			Where("daemon_id = ?", from).
//			Exec(ctx)
//		if err != nil {
//			return 0, err
//		}
//		return res.RowsAffected()
//	}
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// ListChatProjectsForChat returns the projects attached to the chat, oldest
// attachment first. The chat's primary project is never among them.
func ListChatProjectsForChat(ctx context.Context, db orm.Context, chatID string) ([]*core.ChatProject, error) {
	rows, err := ListChatProject(ctx, db,
		orm.WhereEq(ChatProjectFieldChatID, chatID),
		orm.WithOrderBy(ChatProjectFieldCreatedAt+", "+ChatProjectFieldProjectID, orm.Asc))
	if err != nil {
		return nil, fmt.Errorf("failed to list the chat's attached projects: %w", err)
	}
	out := make([]*core.ChatProject, len(rows))
	for i, row := range rows {
		out[i] = chatProjectToCore(row)
	}
	return out, nil
}

// LockChatProjects takes the transaction-scoped advisory lock on a chat's
// attached projects, so a count-then-insert (the attachment cap) is not
// raced by another attach. ctx must carry a transaction.
func LockChatProjects(ctx context.Context, db orm.Context, chatID string) error {
	if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "chat-projects:"+chatID); err != nil {
		return fmt.Errorf("failed to lock the chat's attached projects: %w", err)
	}
	return nil
}

// InsertChatProject records an attachment. One that exists already is left
// as it is (its machine and time included), and is not an error.
func InsertChatProject(ctx context.Context, db orm.Context, cp *core.ChatProject) error {
	row := &ChatProject{ChatID: cp.ChatID, ProjectID: cp.ProjectID, DaemonID: cp.DaemonID}
	_, err := db.Bun().NewInsert().Model(row).
		Column(ChatProjectFieldChatID, ChatProjectFieldProjectID, ChatProjectFieldDaemonID).
		On("CONFLICT (chat_id, project_id) DO NOTHING").
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to attach the project to the chat: %w", err)
	}
	return nil
}

// AttachChatProject records cp, unless it is the chat's primary or attached
// already (then nothing changes). A chat with core.MaxChatProjects
// attachments is refused with core.ErrTooManyChatProjects. The count and the
// insert run under the chat's attachment lock, in a transaction of their own
// unless ctx already carries one, so two attaches cannot both pass the cap.
func AttachChatProject(ctx context.Context, db orm.Context, cp *core.ChatProject) error {
	if cp == nil || cp.ChatID == "" || cp.ProjectID == "" {
		return fmt.Errorf("chat ID and project ID are required")
	}
	// READ COMMITTED: lock the chat row before checking its current primary.
	// MoveChatToProject takes the same row lock and removes the destination's
	// attachment in its transaction, so neither ordering can leave a primary
	// project attached. Take this before the attachment cap's advisory lock.
	return db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		// The project row before the chat row, as an unshare takes them: the
		// project cannot stop being shared between this read and the commit.
		shared, err := LockSharedProjects(ctx, db, []string{cp.ProjectID})
		if err != nil {
			return err
		}
		var primary string
		if err := db.QueryRow(ctx, `SELECT project_id FROM chats WHERE id = $1 FOR UPDATE`, cp.ChatID).Scan(&primary); err != nil {
			return fmt.Errorf("lock the chat before attaching a project: %w", err)
		}
		if primary == cp.ProjectID {
			return nil
		}
		// A chat that follows its project stays so only while every project of
		// it is shared with its org.
		if err := privateUnlessShared(ctx, db, cp.ChatID, shared); err != nil {
			return err
		}
		if err := LockChatProjects(ctx, db, cp.ChatID); err != nil {
			return err
		}
		existing, err := ListChatProjectsForChat(ctx, db, cp.ChatID)
		if err != nil {
			return err
		}
		for _, e := range existing {
			if e.ProjectID == cp.ProjectID {
				return nil
			}
		}
		if len(existing) >= core.MaxChatProjects {
			return core.ErrTooManyChatProjects
		}
		return InsertChatProject(ctx, db, cp)
	})
}

// privateUnlessShared stores the chat private, if it follows its project,
// unless the project being attached is shared with the chat's org. shared is
// that project when it is shared (LockSharedProjects), else empty.
func privateUnlessShared(ctx context.Context, db orm.Context, chatID string, shared []*core.Project) error {
	var chatOrg *string
	if err := db.QueryRow(ctx, `SELECT org_id FROM chats WHERE id = $1`, chatID).Scan(&chatOrg); err != nil {
		return fmt.Errorf("read the chat's organization: %w", err)
	}
	if len(shared) == 1 && shared[0].DeleteAfter == nil && chatOrg != nil && shared[0].OrgID != nil && *chatOrg == *shared[0].OrgID {
		return nil
	}
	_, err := makeChatsPrivate(ctx, db, []string{chatID}, "", core.ShareActionUnshare, time.Now())
	return err
}

// DeleteChatProject removes an attachment; none is not an error.
func DeleteChatProject(ctx context.Context, db orm.Context, chatID, projectID string) error {
	if err := DeleteChatProjectByPK(ctx, db, chatID, projectID); err != nil && !errors.Is(err, orm.ErrNoRows) {
		return fmt.Errorf("failed to detach the project from the chat: %w", err)
	}
	return nil
}

// CopyChatProjects gives toChatID every attachment fromChatID has, with the
// same machine (a branch of a chat works in the same projects). Attachments
// toChatID has already are kept.
func CopyChatProjects(ctx context.Context, db orm.Context, fromChatID, toChatID string) error {
	_, err := db.Bun().NewRaw(`INSERT INTO chat_projects (chat_id, project_id, daemon_id)
SELECT ?1, project_id, daemon_id FROM chat_projects WHERE chat_id = ?0
ON CONFLICT (chat_id, project_id) DO NOTHING`, fromChatID, toChatID).Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to copy the chat's attached projects: %w", err)
	}
	return nil
}

// BindChatBranch makes worktreeID the chat's branch workspace for projectID:
// chats.worktree_id when projectID is the chat's primary, its chat_projects
// row's worktree_id when it is attached. A chat that has a live branch
// workspace there already keeps it — unless it is stale, the one the caller
// found unusable (archived) and is replacing — so two calls racing to make
// one bind the first, and the loser learns which. It returns the binding in
// force afterwards. A project that is neither the primary nor attached is
// core.ErrChatProjectNotFound.
//
// It is admitted like any chat binding (withChatWorktreeAdmission; the
// recovery_chat_admission and recovery_chat_project_admission triggers): the
// chat row first, then the worktrees.
func BindChatBranch(ctx context.Context, db orm.Context, chatID, projectID, worktreeID, stale string) (string, error) {
	if chatID == "" || projectID == "" || worktreeID == "" {
		return "", fmt.Errorf("chat ID, project ID and worktree ID are required")
	}
	bound := ""
	err := withChatWorktreeAdmission(ctx, db, chatID, &worktreeID, func(ctx context.Context) error {
		var chat []struct {
			ProjectID  string  `bun:"project_id"`
			WorktreeID *string `bun:"worktree_id"`
			Live       bool    `bun:"live"`
		}
		if err := db.Bun().NewRaw(`SELECT c.project_id, c.worktree_id, COALESCE(NOT w.is_main AND w.deleted_at IS NULL, false) AS live
FROM chats c LEFT JOIN worktrees w ON w.id = c.worktree_id WHERE c.id = ?`, chatID).Scan(ctx, &chat); err != nil {
			return fmt.Errorf("read the chat's workspace: %w", err)
		}
		if len(chat) == 0 {
			return core.ErrChatNotFound
		}
		if chat[0].ProjectID == projectID {
			if cur := chat[0].WorktreeID; cur != nil && chat[0].Live && *cur != stale {
				bound = *cur
				return nil
			}
			if _, err := db.Exec(ctx, `UPDATE chats SET worktree_id = $1, updated_at = NOW() WHERE id = $2`, worktreeID, chatID); err != nil {
				return fmt.Errorf("bind the chat's branch workspace: %w", err)
			}
			bound = worktreeID
			return nil
		}
		var attached []struct {
			WorktreeID *string `bun:"worktree_id"`
			Live       bool    `bun:"live"`
		}
		if err := db.Bun().NewRaw(`SELECT cp.worktree_id, COALESCE(w.deleted_at IS NULL, false) AS live
FROM chat_projects cp LEFT JOIN worktrees w ON w.id = cp.worktree_id WHERE cp.chat_id = ? AND cp.project_id = ?`, chatID, projectID).Scan(ctx, &attached); err != nil {
			return fmt.Errorf("read the chat's workspace for the project: %w", err)
		}
		if len(attached) == 0 {
			return core.ErrChatProjectNotFound
		}
		if cur := attached[0].WorktreeID; cur != nil && attached[0].Live && *cur != stale {
			bound = *cur
			return nil
		}
		if _, err := db.Exec(ctx, `UPDATE chat_projects SET worktree_id = $1 WHERE chat_id = $2 AND project_id = $3`, worktreeID, chatID, projectID); err != nil {
			return fmt.Errorf("bind the chat's branch workspace for the project: %w", err)
		}
		bound = worktreeID
		return nil
	})
	if err != nil {
		return "", err
	}
	return bound, nil
}

func chatProjectToCore(row *ChatProject) *core.ChatProject {
	return &core.ChatProject{
		ChatID:     row.ChatID,
		ProjectID:  row.ProjectID,
		DaemonID:   row.DaemonID,
		WorktreeID: row.WorktreeID,
		CreatedAt:  row.CreatedAt,
	}
}

// ChatProjectExtra carries fields on ChatProject that are NOT columns — computed
// values, transient state, anything derived rather than stored. ChatProject is
// embedded on ChatProjectExtra (see chat_project_orm.go), so a field added here is a field on
// every ChatProject value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type ChatProjectExtra struct {
}
