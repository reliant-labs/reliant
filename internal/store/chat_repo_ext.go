// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for Chat. The generated chat_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: chatRepo (a *crud.Repo[Chat]) and the
//     package-level GetChatByID / ListChat / CreateChat / UpdateChat / DeleteChat
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     Chat struct (or your own row type).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Example (uncomment and adapt):
//
//	func FindChatBy(ctx context.Context, db orm.Context, /* args */) ([]*Chat, error) {
//		var rows []*Chat
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("title = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveChats(ctx context.Context, db orm.Context) ([]*Chat, error) {
//		return ListChat(ctx, db, orm.WhereEq("title", true))
//	}
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/crud"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// GetLiveChatIDForWorktree returns one non-archived bound chat, or an empty
// string: bound as its primary's workspace (chats.worktree_id) or as an
// attached project's (chat_projects.worktree_id, a group chat's branch per
// project). Query the base tables by their indexed bindings, never a
// project-sized list.
func GetLiveChatIDForWorktree(ctx context.Context, db orm.Context, worktreeID string) (string, error) {
	var id string
	err := db.Bun().NewRaw(`SELECT id FROM chats WHERE state <> ?1 AND (worktree_id = ?0
    OR id IN (SELECT chat_id FROM chat_projects WHERE worktree_id = ?0)) LIMIT 1`, worktreeID, core.ChatStateArchived).Scan(ctx, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// GetLiveBoundThreadRunForWorktree returns one thread bound to the worktree
// (threads.worktree_id: a sub-agent spawned into it) whose own latest run is
// live — pending, active, or paused awaiting a resume — or nil. A sub-agent
// that finished (completed, failed, cancelled) does not count: its worktree
// is its parent's to clean up. Read the run the thread is bound to via
// UpdateThreadWorkflow: spawn(agent_id=...) resumes an agent as a new run on
// the same thread, so an older row is history regardless of its timestamp.
// It is the sub-agent counterpart of GetLiveChatIDForWorktree, which sees
// bound chats only.
func GetLiveBoundThreadRunForWorktree(ctx context.Context, db orm.Context, worktreeID string) (*core.BoundThreadRun, error) {
	var rows []struct {
		ThreadID    string `bun:"thread_id"`
		ThreadTitle string `bun:"thread_title"`
		ChatID      string `bun:"chat_id"`
		ChatTitle   string `bun:"chat_title"`
		WorkflowID  string `bun:"workflow_id"`
		State       int32  `bun:"state"`
		StopReason  int32  `bun:"stop_reason"`
	}
	err := db.Bun().NewRaw(`SELECT t.id AS thread_id, COALESCE(t.title, '') AS thread_title, t.chat_id, COALESCE(c.title, '') AS chat_title,
	w.id AS workflow_id, w.state, w.stop_reason
FROM threads t
JOIN workflows w ON w.id = t.workflow_id AND w.chat_id = t.chat_id AND w.thread = t.id
LEFT JOIN chats c ON c.id = t.chat_id
WHERE t.worktree_id = ?0 AND (w.state IN (?1, ?2) OR (w.state = ?3 AND w.stop_reason = ?4))
ORDER BY t.created_at DESC, t.id
LIMIT 1`, worktreeID, int32(core.WorkflowStatePending), int32(core.WorkflowStateActive),
		int32(core.WorkflowStateStopped), int32(core.StopReasonPaused)).Scan(ctx, &rows)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("look up sub-agent runs in worktree %s: %w", worktreeID, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	r := rows[0]
	return &core.BoundThreadRun{
		ThreadID:    r.ThreadID,
		ThreadTitle: r.ThreadTitle,
		ChatID:      r.ChatID,
		ChatTitle:   r.ChatTitle,
		WorkflowID:  r.WorkflowID,
		Status:      core.WorkflowStatus{State: core.WorkflowState(r.State), StopReason: core.WorkflowStopReason(r.StopReason)},
	}, nil
}

// ListChatsForWorktree lists userID's chats bound to worktreeID, archived ones
// included, most recently active first, at most limit: as their primary's
// workspace or an attached project's. It reads the base tables by their
// indexed bindings, like GetLiveChatIDForWorktree.
func ListChatsForWorktree(ctx context.Context, db orm.Context, userID, worktreeID string, limit int) ([]core.WorktreeChat, error) {
	var rows []struct {
		ID         string    `bun:"id"`
		Title      string    `bun:"title"`
		State      int32     `bun:"state"`
		LastActive time.Time `bun:"last_active"`
	}
	if err := db.Bun().NewRaw(`SELECT id, title, state, last_active FROM chats
WHERE user_id = ?1 AND (worktree_id = ?0 OR id IN (SELECT chat_id FROM chat_projects WHERE worktree_id = ?0))
ORDER BY last_active DESC, id LIMIT ?2`, worktreeID, userID, limit).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("list chats bound to worktree: %w", err)
	}
	chats := make([]core.WorktreeChat, len(rows))
	for i, row := range rows {
		chats[i] = core.WorktreeChat{ChatID: row.ID, Title: row.Title, State: core.ChatState(row.State), LastActive: row.LastActive}
	}
	return chats, nil
}

// ListWorktreeIDsWithRunningChat reports which of worktreeIDs have a run going
// in them: a run of a chat bound to the worktree, or of a thread bound to it
// (a sub-agent spawned into it) and that thread's own descendants, including
// paused/resumable runs and provider waits that have not reached their resume
// time. It is WorktreeRunActivities' Running, read from the one definition
// (worktreeRunActivitySQL), so the sweep's pre-filter and the row-locked
// archive check can never disagree about what "running" means.
func ListWorktreeIDsWithRunningChat(ctx context.Context, db orm.Context, worktreeIDs []string) (map[string]bool, error) {
	out := make(map[string]bool)
	acts, err := WorktreeRunActivities(ctx, db, worktreeIDs)
	if err != nil {
		return nil, err
	}
	for id, a := range acts {
		if a.Running {
			out[id] = true
		}
	}
	return out, nil
}

// The chats writes (P5b L1b). Reads go through the view — see
// chats_with_activity_repo_ext.go.

// InsertChat stores a new chat with the caller's created_at, updated_at and
// last_active (the generated Create keeps a caller-set timestamp). An unset
// State is IDLE (the column DEFAULT).
func InsertChat(ctx context.Context, db orm.Context, chat *core.Chat) error {
	return withChatWorktreeAdmission(ctx, db, chat.ID, chat.WorktreeID, func(ctx context.Context) error {
		row := chatToRow(chat)
		if err := CreateChat(ctx, db, row); err != nil {
			return fmt.Errorf("failed to create chat: %w", recoveryAdmissionError(err))
		}
		// A chat born shared is recorded as every share is.
		if row.Visibility != nil && row.OrgID != nil {
			if err := CreateShareEvent(ctx, db, &ShareEvent{
				ID: uuid.NewString(), OrgID: *row.OrgID, ResourceKind: string(core.ShareKindChat), ResourceID: chat.ID,
				OwnerUserID: chat.UserID, ActorUserID: chat.UserID, Action: string(core.ShareActionShare), CreatedAt: time.Now().UTC(),
			}); err != nil {
				return fmt.Errorf("failed to record the chat's share: %w", err)
			}
		}
		return StartChatInboxNote(ctx, db, chat.ID)
	})
}

// Parent before child is the common lock order for chat admission and reclaim.
// The SQL trigger is a backstop for other writers, not a handler-only guard.
func withChatWorktreeAdmission(ctx context.Context, db orm.Context, chatID string, worktreeID *string, fn func(context.Context) error) error {
	return recoveryTx(ctx, db, func(ctx context.Context) error {
		// Serialize the binding set before its workspace parents, matching
		// workflow/thread admission triggers. Taking a workspace before this
		// chat row would invert their order and deadlock a concurrent rebind.
		var chatIDs []string
		if err := db.Bun().NewRaw(`SELECT id FROM chats WHERE id=? FOR NO KEY UPDATE`, chatID).Scan(ctx, &chatIDs); err != nil {
			return err
		}
		// A rebind locks old and new parents in the same stable order as the
		// trigger. The trigger still protects against a concurrently moved row.
		//
		// FOR NO KEY UPDATE, as the trigger takes, not FOR UPDATE: it still
		// excludes another admission and the recovery claim's FOR UPDATE,
		// but not the FOR KEY SHARE of a foreign-key check. FOR UPDATE made
		// a user_updates insert for this worktree wait behind every chat
		// admission in it, which deadlocked concurrent StartChats in one
		// worktree against their own activity announcements (see
		// 20261026040257_recovery_admission_no_key_update.up.sql).
		var ids []string
		if err := db.Bun().NewRaw(`SELECT id FROM worktrees WHERE id=? OR id=(SELECT worktree_id FROM chats WHERE id=?) ORDER BY id FOR NO KEY UPDATE`, worktreeID, chatID).Scan(ctx, &ids); err != nil {
			return err
		}
		return fn(ctx)
	})
}

// listPhoneChatLinesSQL reads the first ?1 things a person said or typed in
// thread ?0, oldest first: their messages, without those another agent sent
// under their role, those no one sees, and the two the app writes itself (?2 the
// call's fixed first message, ?3 the start of a request the voice agent relays).
//
// role 1 is MESSAGE_ROLE_USER, block_type 1 CONTENT_BLOCK_TYPE_TEXT and
// display_style 5 DISPLAY_STYLE_TRANSCRIPT, a spoken line.
const listPhoneChatLinesSQL = `
SELECT t.text
FROM messages m
CROSS JOIN LATERAL (
    SELECT COALESCE(string_agg(b.content, ' ' ORDER BY b.position), '') AS text
    FROM message_content_blocks b WHERE b.message_id = m.id AND b.block_type = 1
) t
WHERE m.thread_id = ?0 AND m.role = 1 AND m.sender_thread_id IS NULL
  AND COALESCE(m.display_style, 0) IN (0, 5)
  AND t.text <> '' AND t.text <> ?2 AND NOT starts_with(t.text, ?3)
ORDER BY m.seq LIMIT ?1`

// ListPhoneChatLines returns the first limit things the person said or typed in
// a phone chat's thread, oldest first.
func ListPhoneChatLines(ctx context.Context, db orm.Context, threadID string, limit int) ([]string, error) {
	var lines []string
	if err := db.Bun().NewRaw(listPhoneChatLinesSQL, threadID, limit, core.PhoneChatOpening, core.PhoneChatRequestPrefix).Scan(ctx, &lines); err != nil {
		return nil, fmt.Errorf("failed to list what was said in a phone chat: %w", err)
	}
	return lines, nil
}

// phoneTitleStartSQL is the start event of phone chat ?0, while the chat's naming
// is about the title ?1 the app gave it.
const phoneTitleStartSQL = `(SELECT id FROM trigger_events WHERE chat_id = ?0 AND payload->>'` + core.PayloadPhoneTitle + `' = ?1 ORDER BY created_at, id LIMIT 1)`

const phoneTitleAsksSQL = `COALESCE((payload->>'` + core.PayloadPhoneTitleAsks + `')::int, 0)`

// GetPhoneChatTitleTries returns how a phone chat's naming stands. A chat that
// was not started with the title placeholder has no asks left.
func GetPhoneChatTitleTries(ctx context.Context, db orm.Context, chatID, placeholder string) (core.PhoneChatTitleTries, error) {
	tries := []core.PhoneChatTitleTries{}
	if err := db.Bun().NewRaw(`SELECT `+phoneTitleAsksSQL+` AS asks, COALESCE((payload->>'`+core.PayloadPhoneTitleRead+`')::int, 0) AS read
		FROM trigger_events WHERE id = `+phoneTitleStartSQL, chatID, placeholder).Scan(ctx, &tries); err != nil {
		return core.PhoneChatTitleTries{}, fmt.Errorf("failed to read a phone chat's title tries: %w", err)
	}
	if len(tries) == 0 {
		return core.PhoneChatTitleTries{Asks: core.MaxPhoneChatTitleAsks}, nil
	}
	return tries[0], nil
}

// ClaimPhoneChatTitleAsk counts one more request to name a phone chat, before it
// is made, and reports whether it may be: false once there were
// core.MaxPhoneChatTitleAsks. A request that then fails stays counted, so the
// limit holds whatever happens to it.
func ClaimPhoneChatTitleAsk(ctx context.Context, db orm.Context, chatID, placeholder string) (bool, error) {
	res, err := db.Bun().NewRaw(`UPDATE trigger_events SET payload = jsonb_set(payload, '{`+core.PayloadPhoneTitleAsks+`}', to_jsonb(`+phoneTitleAsksSQL+` + 1))
		WHERE id = `+phoneTitleStartSQL+` AND `+phoneTitleAsksSQL+` < ?2`, chatID, placeholder, core.MaxPhoneChatTitleAsks).Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to claim a phone chat title request: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SetPhoneChatTitleRead records that what was said in a phone chat so far, read
// characters of it, has no topic.
func SetPhoneChatTitleRead(ctx context.Context, db orm.Context, chatID, placeholder string, read int) error {
	if _, err := db.Bun().NewRaw(`UPDATE trigger_events SET payload = jsonb_set(payload, '{`+core.PayloadPhoneTitleRead+`}', to_jsonb(?2::int))
		WHERE id = `+phoneTitleStartSQL, chatID, placeholder, read).Exec(ctx); err != nil {
		return fmt.Errorf("failed to record a phone chat without a topic: %w", err)
	}
	return nil
}

// ReplaceChatTitle gives a chat the title to if its title is still from, and
// reports whether it was. The one statement compares and writes, so a title
// somebody set in the meantime stays. last_active is left alone: a chat does
// not move up the list for being named.
func ReplaceChatTitle(ctx context.Context, db orm.Context, chatID, from, to string) (bool, error) {
	res, err := db.Bun().NewRaw(`UPDATE chats SET title = ?0, updated_at = NOW() WHERE id = ?1 AND title = ?2`, to, chatID, from).Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to replace a chat's title: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// chatUpdateColumns are the columns SaveChat writes; updated_at is stamped
// by the masked update itself.
var chatUpdateColumns = []string{
	ChatFieldTitle, ChatFieldProjectID, ChatFieldWorktreeID, ChatFieldWorkflowName,
	ChatFieldState, ChatFieldWorkflowID, ChatFieldRunID, ChatFieldSelectedPresets,
	ChatFieldLastActive,
}

// SaveChat writes a chat's editable columns and stamps updated_at. A chat
// that does not exist is left alone, as the statement it replaced did. The
// caller holds the row it wrote, so nothing is read back.
func SaveChat(ctx context.Context, db orm.Context, chat *core.Chat) error {
	return withChatWorktreeAdmission(ctx, db, chat.ID, chat.WorktreeID, func(ctx context.Context) error {
		err := UpdateChatMasked(ctx, db, chatToRow(chat), chatUpdateColumns, crud.NoReadBack())
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("failed to update chat: %w", recoveryAdmissionError(err))
		}
		return nil
	})
}

// UpdateChatState moves a chat to state, capturing archivedWorktreeName onto
// it unless one is already recorded (so an archived chat keeps naming its
// worktree after the worktree row is gone), and stamps updated_at and
// last_active with now.
func UpdateChatState(ctx context.Context, db orm.Context, chatID string, state core.ChatState, archivedWorktreeName *string, now time.Time) error {
	var worktreeID *string
	if err := db.Bun().NewRaw(`SELECT worktree_id FROM chats WHERE id=?`, chatID).Scan(ctx, &worktreeID); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return withChatWorktreeAdmission(ctx, db, chatID, worktreeID, func(ctx context.Context) error {
		// Archiving drops what the chat was holding for its machine: a
		// message queued for it, a breaker pause awaiting its reconnect, the
		// waiting-for-machine marker. The delivery sweep skips archived chats
		// already, but a marker left set comes back to life the moment the
		// chat is unarchived, starting a run nobody asked for.
		_, err := db.Bun().NewRaw(`
UPDATE chats
SET state = ?0,
    archived_worktree_name = COALESCE(archived_worktree_name, ?1),
    updated_at = ?2,
    last_active = ?2,
    queued_for_machine_at = CASE WHEN ?0 = ?4 THEN NULL ELSE queued_for_machine_at END,
    paused_for_machine_at = CASE WHEN ?0 = ?4 THEN NULL ELSE paused_for_machine_at END,
    daemon_blocked_at = CASE WHEN ?0 = ?4 THEN NULL ELSE daemon_blocked_at END
WHERE id = ?3`, state, archivedWorktreeName, now, chatID, core.ChatStateArchived).Exec(ctx)
		if err != nil {
			return fmt.Errorf("failed to update chat state: %w", recoveryAdmissionError(err))
		}
		return nil
	})
}

// updateChatUnreadSQL sets the unread flag only where it differs, so a chat
// that already has it is not written, and its row is not locked.
const updateChatUnreadSQL = `
UPDATE chats SET unread = $1, updated_at = NOW()
WHERE id = $2 AND unread IS DISTINCT FROM $1`

// UpdateChatUnread sets the chat's unread flag and stamps updated_at. A chat
// that does not exist, or already has the flag, is left alone.
//
// Leaving a chat that already has it alone is what keeps a turn's parallel
// approvals and questions from queueing on the chats row: each marks the chat
// unread inside its own transaction, and an UPDATE holds the row lock until
// that transaction commits, after its update-counter writes. Under READ
// COMMITTED a writer that finds the flag already committed matches no row and
// takes no lock; one that waited on a writer setting it re-checks the
// committed row and skips it too.
func UpdateChatUnread(ctx context.Context, db orm.Context, chatID string, unread bool) error {
	value := 0
	if unread {
		value = 1
	}
	if _, err := db.Exec(ctx, updateChatUnreadSQL, value, chatID); err != nil {
		return fmt.Errorf("failed to update chat unread: %w", err)
	}
	return nil
}

// updateChatActiveDaemonSQL pins (or clears) the chat's daemon. Pinning a
// daemon puts the chat on a machine, so it ends no-machine in the same write
// (chats_no_machine_has_no_daemon_check). Clearing the daemon never sets
// no_machine: a chat that has had a machine does not become one without. A chat
// with an end user takes no daemon (hasEndUser).
const updateChatActiveDaemonSQL = `
UPDATE chats SET
    active_daemon_id = ?0,
    no_machine = no_machine AND ?0::text IS NULL,
    updated_at = NOW()
WHERE id = ?1 AND (?0::text IS NULL OR end_user_id IS NULL)`

// UpdateChatActiveDaemon pins the chat to daemonID, or clears the pin when it
// is nil. Pinning a chat with an end user is core.ErrEndUserChatNoMachine.
func UpdateChatActiveDaemon(ctx context.Context, db orm.Context, chatID string, daemonID *string) error {
	res, err := db.Bun().NewRaw(updateChatActiveDaemonSQL, daemonID, chatID).Exec(ctx)
	if err != nil || daemonID == nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n > 0 {
		return err
	}
	switch has, err := ChatHasEndUser(ctx, db, chatID); {
	case errors.Is(err, core.ErrChatNotFound):
		return nil
	case err != nil:
		return err
	case has:
		return core.ErrEndUserChatNoMachine
	}
	return nil
}

// ChatMove is a chat's move to another project: the worktree (the new
// project's main checkout) and the machine it runs on there.
type ChatMove struct {
	// UserID owns the chat: the move takes their org lock first
	// (LockUserOrgs), so no backfill stamps between its decision and commit.
	UserID        string
	ChatID        string
	FromProjectID string
	ToProjectID   string
	WorktreeID    string
	// DaemonID pins the chat's machine; nil clears the pin. Pinning one puts a
	// no-machine chat on a machine, as UpdateChatActiveDaemon does.
	DaemonID *string
	// OrgID is the org the move was decided in: the chat's own org, else its
	// project's, else DefaultOrgID. The statement moves the chat only while
	// the chat and the target project still resolve to it, and stamps it on a
	// chat with none, so the backfill cannot later give the moved chat
	// another org. nil decides nothing: neither side had an org yet.
	OrgID *string
	// DefaultOrgID is the caller's default org, what a side with no org
	// resolves to; nil when the decision did not need it.
	DefaultOrgID *string
}

// Chat activities (reliantv1.ChatActivity) a chat may be moved in: IDLE and
// ERROR. Every other one is a run in progress, a question waiting for the
// user, a paused run or a message queued for the chat's machine.
const (
	chatActivityIdle  = 0
	chatActivityError = 3
)

// moveChatToProjectSQL moves the chat only while it is still in the project it
// was read in and its activity, as chats_with_activity derives it, is one a
// move may happen in. The check and the write are one statement, under the
// chat row lock withChatWorktreeAdmission takes (which a workflow's admission
// takes too), so a run cannot start between them. A chat with an end user is
// not moved onto a daemon (hasEndUser). last_active does not move:
// the sidebar orders by it, and moving a chat is not activity in it.
//
// The org is re-decided here too, from the rows as they are now: the chat's
// effective org (its own, else its project's, else the default ?8) must still
// be the target project's (its own, else the default), with NULL compared as
// a value, so "neither side has an org yet" is a decision the statement checks
// like any other, never a bypass. A backfill that stamped one side since the
// handler read them makes the move a no-op. A backfill stamps the projects and
// then the chat in one transaction, and the chat row lock is held here, so it
// has either committed both before this statement's snapshot or is waiting on
// this chat. ?7, when set, is the org the handler decided, and must also still
// hold. The chat is stamped with that org, or the target's, so the backfill
// cannot later give the moved chat another one.
const moveChatToProjectSQL = `
UPDATE chats SET
    project_id = ?0,
    worktree_id = ?1,
    active_daemon_id = ?2,
    no_machine = no_machine AND ?2::text IS NULL,
    org_id = COALESCE(org_id, ?7::text, (SELECT p.org_id FROM projects p WHERE p.id = ?0)),
    -- A chat that followed the old project does not follow the new one: in
    -- the same UPDATE, so the org feed never sees it as the new project's.
    visibility = NULLIF(visibility, 'project'),
    shared_at = CASE WHEN visibility = 'project' THEN NULL ELSE shared_at END,
    updated_at = NOW()
WHERE id = ?3
  AND project_id = ?4
  AND (?2::text IS NULL OR end_user_id IS NULL)
  AND EXISTS (
      SELECT 1 FROM chats_with_activity v
      WHERE v.id = ?3 AND v.activity IN (?5, ?6)
  )
  AND COALESCE(org_id, (SELECT p.org_id FROM projects p WHERE p.id = ?4), ?8::text)
      IS NOT DISTINCT FROM COALESCE((SELECT p.org_id FROM projects p WHERE p.id = ?0), ?8::text)
  AND (?7::text IS NULL
      OR COALESCE(org_id, (SELECT p.org_id FROM projects p WHERE p.id = ?4), ?8::text) = ?7::text)
RETURNING id`

// moveChatPlansSQL moves the chat's plans with it: plans.project_id cascades
// on the project's deletion, so a plan left behind would vanish with the old
// project while its chat lives on in the new one.
const moveChatPlansSQL = `
UPDATE plans SET project_id = ?0
WHERE project_id = ?1
  AND thread_id IN (SELECT id FROM threads WHERE chat_id = ?2)`

// MoveChatToProject moves the chat and its plans to m.ToProjectID. moved is
// false, and nothing is written, when the chat is gone, is no longer in
// m.FromProjectID, or is not idle (or stopped on an error).
func MoveChatToProject(ctx context.Context, db orm.Context, m ChatMove) (moved bool, err error) {
	worktreeID := m.WorktreeID
	err = withChatWorktreeAdmission(ctx, db, m.ChatID, &worktreeID, func(ctx context.Context) error {
		// The statement below re-decides the org IS NOT DISTINCT FROM under
		// the owner's org lock, which is taken before the chat's row lock
		// (org_lock.go) by the caller's transaction (db.MoveChatToProject).
		// Read under the chat's row lock, which the admission above holds.
		followed, err := followingChat(ctx, db, m.ChatID)
		if err != nil {
			return err
		}
		var ids []string
		if err := db.Bun().NewRaw(moveChatToProjectSQL,
			m.ToProjectID, m.WorktreeID, m.DaemonID, m.ChatID, m.FromProjectID,
			chatActivityIdle, chatActivityError, m.OrgID, m.DefaultOrgID,
		).Scan(ctx, &ids); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("failed to move chat: %w", recoveryAdmissionError(err))
		}
		if len(ids) == 0 {
			return nil
		}
		moved = true
		if followed != nil {
			if err := CreateShareEvent(ctx, db, &ShareEvent{
				ID: uuid.NewString(), OrgID: followed.OrgID, ResourceKind: string(core.ShareKindChat), ResourceID: m.ChatID,
				OwnerUserID: followed.UserID, ActorUserID: m.UserID, Action: string(core.ShareActionUnshare), CreatedAt: time.Now().UTC(),
			}); err != nil {
				return fmt.Errorf("share: recording the moved chat made private: %w", err)
			}
		}
		if _, err := db.Bun().NewRaw(moveChatPlansSQL, m.ToProjectID, m.FromProjectID, m.ChatID).Exec(ctx); err != nil {
			return fmt.Errorf("failed to move the chat's plans: %w", err)
		}
		return nil
	})
	return moved, err
}

// pinChatDaemonIfUnsetSQL pins an unpinned chat that is on a machine. A
// no-machine chat has no daemon by constraint, so it is never matched, and
// neither is a chat with an end user. Neither
// updated_at nor last_active moves: choosing where a chat runs is not
// something the user did to it, and the sidebar orders by them.
const pinChatDaemonIfUnsetSQL = `
UPDATE chats SET active_daemon_id = ?0
WHERE id = ?1 AND NOT no_machine AND end_user_id IS NULL AND (active_daemon_id IS NULL OR active_daemon_id = '')
RETURNING user_id, project_id, worktree_id`

// PinnedChat is the chat PinChatDaemonIfUnset pinned.
type PinnedChat struct {
	UserID     string  `bun:"user_id"`
	ProjectID  string  `bun:"project_id"`
	WorktreeID *string `bun:"worktree_id"`
}

// PinChatDaemonIfUnset pins the chat to daemonID only when it has no pin and
// is not a no-machine chat, and returns the pin the row holds afterwards ("" for
// none). pinned is non-nil only when THIS call wrote it, so of two racing
// callers exactly one announces the pin and both return the same machine.
func PinChatDaemonIfUnset(ctx context.Context, db orm.Context, chatID, daemonID string) (stored string, pinned *PinnedChat, err error) {
	var rows []PinnedChat
	if err := db.Bun().NewRaw(pinChatDaemonIfUnsetSQL, daemonID, chatID).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", nil, fmt.Errorf("pinning chat %s to daemon %s: %w", chatID, daemonID, err)
	}
	if len(rows) > 0 {
		return daemonID, &rows[0], nil
	}
	// Not written: the chat already had a pin (a concurrent send won), has no
	// machine by design, or is gone. A second statement, so under READ
	// COMMITTED it reads what the winner committed.
	var existing *string
	err = db.Bun().NewRaw(`SELECT active_daemon_id FROM chats WHERE id = ?0 AND end_user_id IS NULL`, chatID).Scan(ctx, &existing)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", nil, fmt.Errorf("reading chat %s pin: %w", chatID, err)
	}
	if existing == nil {
		return "", nil, nil
	}
	return *existing, nil, nil
}

// UnpinnedChat is a chat UnpinChatsFromDaemon released.
type UnpinnedChat struct {
	ID         string  `bun:"id"`
	UserID     string  `bun:"user_id"`
	ProjectID  string  `bun:"project_id"`
	WorktreeID *string `bun:"worktree_id"`
}

const unpinChatsFromDaemonSQL = `
UPDATE chats SET active_daemon_id = NULL, updated_at = NOW()
WHERE active_daemon_id = ?0
RETURNING id, user_id, project_id, worktree_id`

// UnpinChatsFromDaemon clears every chat's pin to a removed daemon and
// returns the chats it released, so the caller can announce each one.
func UnpinChatsFromDaemon(ctx context.Context, db orm.Context, daemonID string) ([]UnpinnedChat, error) {
	var rows []UnpinnedChat
	if err := db.Bun().NewRaw(unpinChatsFromDaemonSQL, daemonID).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("unpinning chats from removed daemon %s: %w", daemonID, err)
	}
	return rows, nil
}

// RemoveChat deletes the chat for good with everything stored under it, its
// approvals included, treating one that does not exist as already deleted.
//
// The output of its background commands goes first, in slices, each its own
// transaction, and the rest in one. So it must not be called inside a
// transaction, which would join every slice into it.
func RemoveChat(ctx context.Context, db orm.Context, id string) error {
	// Not the generated DeleteChat (`DELETE FROM chats`), which failed for
	// most chats that had done any work and left rows behind for the rest:
	//
	//   - approvals.thread_id RESTRICTs threads and approvals has no foreign
	//     key to chats, so the cascade from the chat to its threads was
	//     refused by approvals_thread_id_fkey for any chat that ever raised an
	//     approval, and the chat stayed in the archive for good (2026-12-23).
	//     The fork pointers at the chat's messages RESTRICT them the same way.
	//   - chat_updates, workflows, questions and the other tables keyed by
	//     chat with no foreign key were left with no chat.
	//
	// So it is a project delete's purge of one batch, for one chat
	// (purgeLockedChats in project_delete.go): the chat is locked and
	// tombstoned, what restricts goes before what it points at, and the chat
	// goes last. Its approvals go with it, pending and decided alike, as they
	// do when its project or its owner's account is deleted: they are the
	// chat's own requests, read only through it, and a pending one left
	// behind could never be decided. So do the commands it ran in the
	// background (background_processes) and their output.
	//
	// Unlike a project delete it is one transaction, not bounded batches: one
	// request deletes one chat, and a failure must leave it whole (still
	// archived, to restore or delete again). Only the output of its background
	// commands goes first, in slices of its own: one command may have printed
	// millions of lines, more than a request has time for, and a request that
	// is cut off leaves less of it to the next. It keeps what belongs to
	// something that outlives the chat: an activation's firings
	// (trigger_events), without what they hold of the chat
	// (singleChatPurgeSteps), and configuration history (trigger_changes), the
	// integration write log (integration_writes) and video jobs
	// (video_generation_jobs).
	//
	// chatIndexTx, as for a project's batch: the purge's statements, and the
	// checks its foreign keys run, find the chat's rows by index whatever the
	// planner's statistics expect.
	if err := projectDeleteUntilShort(ctx, db, chatIndexTx, chatOutputSlice, thinChatOutputSQL, id); err != nil {
		return fmt.Errorf("delete chat: thin background_process_output: %w", err)
	}
	return chatIndexTx(ctx, db, func(ctx context.Context) error {
		// FOR UPDATE before anything is deleted, as for a project's batch: a
		// writer in flight is waited for, and a later one finds the tombstone.
		var ids []string
		if err := db.Bun().NewRaw(`SELECT id FROM chats WHERE id = ?0 FOR UPDATE`, id).Scan(ctx, &ids); err != nil {
			return fmt.Errorf("delete chat: lock the chat: %w", err)
		}
		if len(ids) == 0 {
			return nil
		}
		if err := purgeLockedChats(ctx, db, ids, singleChatPurgeSteps...); err != nil {
			return fmt.Errorf("delete chat: %w", err)
		}
		return nil
	})
}

// ListDeletedChats lists those of chatIDs that were deleted for good. A chat
// that never existed is not one of them. It reads the tombstones the purges
// write (purged_chats), which name no owner: the caller learns only that an id
// it already holds is gone.
func ListDeletedChats(ctx context.Context, db orm.Context, chatIDs []string) ([]string, error) {
	var ids []string
	if err := db.Bun().NewRaw(`SELECT chat_id FROM purged_chats WHERE chat_id = ANY(?0::text[])`, pgdialect.Array(chatIDs)).Scan(ctx, &ids); err != nil {
		return nil, fmt.Errorf("failed to list deleted chats: %w", err)
	}
	return ids, nil
}

// chatOutputSlice is how many lines of background output one transaction of
// RemoveChat removes.
const chatOutputSlice = 50_000

// thinChatOutputSQL removes up to ?1 lines the background commands of chat ?0
// printed.
const thinChatOutputSQL = `
DELETE FROM background_process_output WHERE id = ANY(ARRAY(
    SELECT id FROM background_process_output
    WHERE process_id = ANY(ARRAY(SELECT id FROM background_processes WHERE chat_id = ?0)) LIMIT ?1))`

// setChatAdoptedSQL is idempotent: adopting an adopted chat keeps its original
// adopted_at, and clearing an un-adopted one is a no-op. Scoped to the owner;
// zero rows means the chat is not the caller's (or does not exist).
const setChatAdoptedSQL = `
UPDATE chats SET
    adopted_at = CASE WHEN ?0::boolean THEN COALESCE(adopted_at, NOW()) ELSE NULL END,
    updated_at = NOW()
WHERE id = ?1 AND user_id = ?2`

// SetChatAdopted adopts or un-adopts a chat owned by userID, reporting whether
// the chat exists and is the user's.
func SetChatAdopted(ctx context.Context, db orm.Context, chatID, userID string, adopted bool) (bool, error) {
	res, err := db.Bun().NewRaw(setChatAdoptedSQL, adopted, chatID, userID).Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to set chat adoption: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// SetChatDaemonBlocked sets or clears the daemon-pending marker and reports
// whether the stored value changed, so callers emit chat_activity_changed on
// transitions and not on every tool call.
//
// It runs on every tool call, so it is the raw passthrough with bound $N
// parameters: bun would format the arguments into the text, a new prepared
// statement per chat under pgx's statement cache (internal/db/SCHEMA.md).
func SetChatDaemonBlocked(ctx context.Context, db orm.Context, chatID string, blocked bool) (bool, error) {
	res, err := db.Exec(ctx, `
UPDATE chats SET
    daemon_blocked_at = CASE WHEN $1::boolean THEN NOW() ELSE NULL END
WHERE id = $2
  AND (daemon_blocked_at IS NOT NULL) IS DISTINCT FROM $1::boolean`, blocked, chatID)
	if err != nil {
		return false, fmt.Errorf("failed to set chat daemon-blocked marker: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// findNoMachineBranchesSQL is the live chats of ?1 with no machine whose root
// thread forks another thread at one of the messages ?0, newest first.
const findNoMachineBranchesSQL = `
SELECT c.id
FROM threads t
JOIN chats c ON c.id = t.chat_id AND c.workflow_id = t.id
WHERE t.fork_at_message_id = ANY(?0::text[])
  AND c.user_id = ?1
  AND c.no_machine
  AND c.state IS DISTINCT FROM ?2
ORDER BY c.created_at DESC, c.id DESC`

// FindNoMachineBranches returns the ids of userID's branches with no machine
// forked at one of forkPointIDs, newest first. An archived branch does not
// count: its owner put it away.
func FindNoMachineBranches(ctx context.Context, db orm.Context, userID string, forkPointIDs []string) ([]string, error) {
	var ids []string
	if err := db.Bun().NewRaw(findNoMachineBranchesSQL, pgdialect.Array(forkPointIDs), userID, core.ChatStateArchived).Scan(ctx, &ids); err != nil {
		return nil, fmt.Errorf("failed to find the chat's branches with no machine: %w", err)
	}
	return ids, nil
}

// setChatQueuedForMachineSQL sets or clears the queued-for-machine marker,
// matching a row only when the value actually changes: clearing is how a
// deliverer CLAIMS the queued message, so of two that race exactly one sees
// the row change.
const setChatQueuedForMachineSQL = `
UPDATE chats SET
    queued_for_machine_at = CASE WHEN ?0::boolean THEN NOW() ELSE NULL END
WHERE id = ?1
  AND (queued_for_machine_at IS NOT NULL) IS DISTINCT FROM ?0::boolean`

// SetChatQueuedForMachine sets or clears the queued-for-machine marker and
// reports whether the stored value changed.
func SetChatQueuedForMachine(ctx context.Context, db orm.Context, chatID string, queued bool) (bool, error) {
	res, err := db.Bun().NewRaw(setChatQueuedForMachineSQL, queued, chatID).Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to set chat queued-for-machine marker: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// queueChatForMachineSQL sets the queued-for-machine marker (keeping the
// time of a marker already set) and records the machine the message waits
// for, matching a row only when either changes. ?1 is NULL when the run named
// no machine.
const queueChatForMachineSQL = `
UPDATE chats SET
    queued_for_machine_at = COALESCE(queued_for_machine_at, NOW()),
    queued_for_machine_selector = ?1::jsonb
WHERE id = ?0
  AND (queued_for_machine_at IS NULL OR queued_for_machine_selector IS DISTINCT FROM ?1::jsonb)`

// QueueChatForMachine sets the queued-for-machine marker with the machine
// the message waits for, and reports whether the stored row changed.
// SetChatQueuedForMachine's clear leaves the machine in place: it is read
// only while the marker is set, so a deliverer that claims the message and
// then puts it back (ContinueQueued's requeue) keeps it.
func QueueChatForMachine(ctx context.Context, db orm.Context, chatID string, machine *core.QueuedMachine) (bool, error) {
	var selector *string
	if machine != nil {
		raw, err := json.Marshal(machine)
		if err != nil {
			return false, fmt.Errorf("encode the machine a queued message waits for: %w", err)
		}
		s := string(raw)
		selector = &s
	}
	res, err := db.Bun().NewRaw(queueChatForMachineSQL, chatID, selector).Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to queue chat for its machine: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// setChatRunIDSQL records the Temporal run currently executing a chat's root
// workflow. It only touches the chat whose root workflow it is, and only when
// the id changes, so the write a run makes at every start is free when nothing
// moved.
const setChatRunIDSQL = `
UPDATE chats SET run_id = ?0, updated_at = NOW()
WHERE id = ?1
  AND (workflow_id IS NULL OR workflow_id = ?2)
  AND run_id IS DISTINCT FROM ?0`

// SetChatRunID records runID as the chat's current run of workflowID and
// reports whether the stored value changed.
func SetChatRunID(ctx context.Context, db orm.Context, chatID, workflowID, runID string) (bool, error) {
	res, err := db.Bun().NewRaw(setChatRunIDSQL, runID, chatID, workflowID).Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to record chat run id: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// setChatPausedForMachineSQL sets or clears the paused-for-machine marker: the
// chat's run was paused by the daemon-offline breaker (not by the user). Like
// the queued marker, clearing is a claim: of two resumers that race exactly
// one sees the row change.
const setChatPausedForMachineSQL = `
UPDATE chats SET
    paused_for_machine_at = CASE WHEN ?0::boolean THEN NOW() ELSE NULL END
WHERE id = ?1
  AND (paused_for_machine_at IS NOT NULL) IS DISTINCT FROM ?0::boolean`

// SetChatPausedForMachine sets or clears the paused-for-machine marker and
// reports whether the stored value changed.
func SetChatPausedForMachine(ctx context.Context, db orm.Context, chatID string, paused bool) (bool, error) {
	res, err := db.Bun().NewRaw(setChatPausedForMachineSQL, paused, chatID).Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to set chat paused-for-machine marker: %w", err)
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// listChatsQueuedForMachineSQL lists chats holding a message queued for their
// machine, oldest first. An empty user id lists every user's (the delivery
// sweep); otherwise one user's (a machine of theirs just connected).
// Archived and held chats are left alone.
const listChatsQueuedForMachineSQL = `
SELECT id, user_id, active_daemon_id, queued_for_machine_at, queued_for_machine_selector
FROM chats
WHERE queued_for_machine_at IS NOT NULL
  AND end_user_id IS NULL
  AND state IS DISTINCT FROM 3
  AND NOT EXISTS (SELECT 1 FROM chat_holds h WHERE h.chat_id = chats.id)
  AND (?0::text = '' OR user_id = ?0::text)
ORDER BY queued_for_machine_at ASC, id ASC
LIMIT ?1`

// ListChatsQueuedForMachine lists up to limit chats holding a message queued
// for their machine.
func ListChatsQueuedForMachine(ctx context.Context, db orm.Context, userID string, limit int) ([]core.QueuedForMachineChat, error) {
	var rows []struct {
		ID                 string    `bun:"id"`
		UserID             string    `bun:"user_id"`
		ActiveDaemonID     *string   `bun:"active_daemon_id"`
		QueuedForMachineAt time.Time `bun:"queued_for_machine_at"`
		Selector           *string   `bun:"queued_for_machine_selector"`
	}
	if err := db.Bun().NewRaw(listChatsQueuedForMachineSQL, userID, limit).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to list chats queued for their machine: %w", err)
	}
	chats := make([]core.QueuedForMachineChat, len(rows))
	for i, row := range rows {
		chats[i] = core.QueuedForMachineChat{
			ChatID:         row.ID,
			UserID:         row.UserID,
			ActiveDaemonID: row.ActiveDaemonID,
			QueuedAt:       row.QueuedForMachineAt,
		}
		if row.Selector != nil {
			var machine core.QueuedMachine
			// A selector that does not decode leaves Machine nil: delivery
			// falls back to the chat's pinned machine, as before the column.
			if err := json.Unmarshal([]byte(*row.Selector), &machine); err == nil {
				chats[i].Machine = &machine
			}
		}
	}
	return chats, nil
}

// listChatsPausedForMachineSQL lists chats whose root run the daemon-offline
// breaker paused and nothing has resumed, oldest first. The root run must
// still read paused (STOPPED/PAUSED): a marker left behind by a run that
// ended since is not a chat to resume. An empty user id lists every user's
// (the sweep); otherwise one user's (a machine of theirs just connected).
// Archived and held chats are left alone.
const listChatsPausedForMachineSQL = `
SELECT c.id, c.user_id, c.workflow_id, c.active_daemon_id, c.paused_for_machine_at
FROM chats c
JOIN workflows w ON w.id = c.workflow_id
WHERE c.paused_for_machine_at IS NOT NULL
  AND c.end_user_id IS NULL
  AND c.state IS DISTINCT FROM 3
  AND w.state = 3 AND w.stop_reason = 3
  AND NOT EXISTS (SELECT 1 FROM chat_holds h WHERE h.chat_id = c.id)
  AND (?0::text = '' OR c.user_id = ?0::text)
ORDER BY c.paused_for_machine_at ASC, c.id ASC
LIMIT ?1`

// ListChatsPausedForMachine lists up to limit chats the breaker paused.
func ListChatsPausedForMachine(ctx context.Context, db orm.Context, userID string, limit int) ([]core.PausedForMachineChat, error) {
	var rows []struct {
		ID                 string    `bun:"id"`
		UserID             string    `bun:"user_id"`
		WorkflowID         string    `bun:"workflow_id"`
		ActiveDaemonID     *string   `bun:"active_daemon_id"`
		PausedForMachineAt time.Time `bun:"paused_for_machine_at"`
	}
	if err := db.Bun().NewRaw(listChatsPausedForMachineSQL, userID, limit).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to list chats paused for their machine: %w", err)
	}
	chats := make([]core.PausedForMachineChat, len(rows))
	for i, row := range rows {
		chats[i] = core.PausedForMachineChat{
			ChatID:         row.ID,
			UserID:         row.UserID,
			WorkflowID:     row.WorkflowID,
			ActiveDaemonID: row.ActiveDaemonID,
			PausedAt:       row.PausedForMachineAt,
		}
	}
	return chats, nil
}

// listChatsWaitingForMachineSQL lists one user's chats whose root run is live
// (ACTIVE) and parked waiting for a machine (the daemon-pending marker): the
// runs to tell when one of the user's machines connects.
const listChatsWaitingForMachineSQL = `
SELECT c.id, c.workflow_id
FROM chats c
JOIN workflows w ON w.id = c.workflow_id
WHERE c.user_id = ?0::text
  AND c.daemon_blocked_at IS NOT NULL
  AND w.state = 2`

// ListChatsWaitingForMachine lists a user's chats whose live root run is
// parked waiting for a machine.
func ListChatsWaitingForMachine(ctx context.Context, db orm.Context, userID string) ([]core.WaitingForMachineRun, error) {
	var rows []struct {
		ID         string `bun:"id"`
		WorkflowID string `bun:"workflow_id"`
	}
	if err := db.Bun().NewRaw(listChatsWaitingForMachineSQL, userID).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("failed to list chats waiting for their machine: %w", err)
	}
	runs := make([]core.WaitingForMachineRun, len(rows))
	for i, row := range rows {
		runs[i] = core.WaitingForMachineRun{ChatID: row.ID, WorkflowID: row.WorkflowID}
	}
	return runs, nil
}

// GetChatRow reads a chat's own row (core.ChatRow) from the chats table, by
// primary key: no activity view. A missing chat is core.ErrChatNotFound.
func GetChatRow(ctx context.Context, db orm.Context, id string) (*core.ChatRow, error) {
	row, err := GetChatByID(ctx, db, id)
	if errors.Is(err, orm.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", core.ErrChatNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get chat: %w", err)
	}
	project, err := readChatProject(ctx, db, row.ProjectID)
	if err != nil {
		return nil, err
	}
	return chatRowToCore(row, project), nil
}

// ListChatRowsByID is GetChatRow for each of ids that exists, by id, in two
// statements.
func ListChatRowsByID(ctx context.Context, db orm.Context, ids []string) (map[string]*core.ChatRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := ListChat(ctx, db, orm.WhereIn(ChatFieldID, ids))
	if err != nil {
		return nil, fmt.Errorf("failed to list chats: %w", err)
	}
	projectIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		projectIDs = append(projectIDs, row.ProjectID)
	}
	projects, err := readChatProjects(ctx, db, projectIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*core.ChatRow, len(rows))
	for _, row := range rows {
		out[row.ID] = chatRowToCore(row, projects[row.ProjectID])
	}
	return out, nil
}

func chatRowToCore(row *Chat, project chatProject) *core.ChatRow {
	out := &core.ChatRow{
		GeneralChat:    row.GeneralChat,
		ID:             row.ID,
		Title:          row.Title,
		ProjectID:      row.ProjectID,
		UserID:         row.UserID,
		OrgID:          row.OrgID,
		WorkflowID:     row.WorkflowID,
		WorkflowName:   row.WorkflowName,
		RunID:          row.RunID,
		WorktreeID:     row.WorktreeID,
		ActiveDaemonID: row.ActiveDaemonID,
		Unread:         row.Unread != 0,
		NoMachine:      row.NoMachine,
		AdoptedAt:      row.AdoptedAt,
		CreatedAt:      row.CreatedAt,
		UpdatedAt:      row.UpdatedAt,
		LastActive:     row.LastActive,
		Visibility:     visibilityOf(row.Visibility),
		SharedAt:       row.SharedAt,
		EndUserID:      row.EndUserID,
		EngineAppID:    row.EngineAppID,
	}
	if row.State != nil {
		out.State = *row.State
	}
	if hasEndUser(out.EndUserID) {
		out.NoMachine, out.ActiveDaemonID = true, nil
	}
	out.ProjectDeleted, out.ProjectVisibility, out.ProjectOrgID = project.deleted, project.visibility, project.orgID
	return out
}

// GetChatRowWithUserCheck is GetChatRow for userID's chat only: any
// other chat is core.ErrChatNotFound, exactly like one that does not exist, so
// a chat id is not an existence oracle across users.
func GetChatRowWithUserCheck(ctx context.Context, db orm.Context, id, userID string) (*core.ChatRow, error) {
	chat, err := GetChatRow(ctx, db, id)
	if err != nil {
		return nil, err
	}
	if chat.UserID != userID {
		return nil, fmt.Errorf("%w: %s", core.ErrChatNotFound, id)
	}
	return chat, nil
}

// chatToRow maps a core.Chat onto the chats row its writes take. An unset
// state is IDLE: nil leaves the column to its DEFAULT on insert, and an update
// writes IDLE explicitly, as the statements these replaced did.
func chatToRow(chat *core.Chat) *Chat {
	state := chat.State
	if state == core.ChatStateUnspecified {
		state = core.ChatStateIdle
	}
	// A chat nobody classified stores NULL, never a guess: chats_with_activity
	// then reads its origin from its launch event (chat_origin_of_launch_kind),
	// so an unclassified run stays out of the chat list. The launcher and
	// BranchChat, the creators of chats, always name it.
	var origin *core.ChatOrigin
	if chat.Origin != core.ChatOriginUnspecified {
		o := chat.Origin
		origin = &o
	}
	row := &Chat{
		ID:              chat.ID,
		Title:           chat.Title,
		ProjectID:       chat.ProjectID,
		UserID:          chat.UserID,
		OrgID:           chat.OrgID,
		State:           &state,
		WorkflowID:      chat.WorkflowID,
		RunID:           chat.RunID,
		CreatedAt:       chat.CreatedAt,
		UpdatedAt:       chat.UpdatedAt,
		LastActive:      chat.LastActive,
		WorktreeID:      chat.WorktreeID,
		WorkflowName:    chat.WorkflowName,
		SelectedPresets: chatPresetsToColumn(chat.SelectedPresets),
		ActiveDaemonID:  chat.ActiveDaemonID,
		NoMachine:       chat.NoMachine,
		MachinePoolID:   chat.MachinePoolID,
		Origin:          origin,
		// Insert only: chatUpdateColumns never names app_name, so a chat's
		// app tag is fixed at creation.
		AppName: chat.AppName,
		// Insert only, like app_name: the group a chat was started on.
		ProjectGroupID: chat.ProjectGroupID,
		GeneralChat:    chat.GeneralChat,
		// Insert only, like app_name: whether a call started the chat.
		PhoneChat: chat.PhoneChat,
		// Insert only: a new chat may follow its project
		// (authz.NewChatVisibility). Changing it later is the share rpcs'.
		Visibility: visibilityColumn(chat.Visibility),
		SharedAt:   chat.SharedAt,
		// Insert only: set on a branch, from what it was branched from.
		HistoryUnattended: chat.HistoryUnattended,
		// Insert only, like app_name: the Engine end user the chat was
		// started for (internal/endusers). An end-user session reaches only
		// its own end user's chats (internal/authz).
		EndUserID:           chat.EndUserID,
		SourceGeneralChatID: chat.SourceGeneralChatID,
		// Insert only: the Engine app that started the chat (attribution).
		EngineAppID: chat.EngineAppID,
	}
	if hasEndUser(row.EndUserID) {
		row.NoMachine, row.ActiveDaemonID, row.MachinePoolID = true, nil, nil
	}
	return row
}

// visibilityColumn is v as stored: private is NULL.
func visibilityColumn(v core.Visibility) *string {
	if v == core.VisibilityPrivate {
		return nil
	}
	s := string(v)
	return &s
}

// hasEndUser reports whether a chat was started for an Engine end user: any
// stored id counts, as in this file's SQL (end_user_id IS NOT NULL). Such a
// chat has no machine: it is read and written that way whatever asked, so
// everything that asks a chat where to run gets the same answer. end_user_id is
// written with the row and never cleared, so the answer does not change.
func hasEndUser(endUserID *string) bool {
	return endUserID != nil
}

// chatHasEndUserSQL answers ChatHasEndUser.
const chatHasEndUserSQL = `SELECT end_user_id IS NOT NULL FROM chats WHERE id = ?0`

// ChatHasEndUser reports whether chatID was started for an Engine end user. A
// chat that does not exist is core.ErrChatNotFound, never "no".
func ChatHasEndUser(ctx context.Context, db orm.Context, chatID string) (bool, error) {
	var has bool
	err := db.Bun().NewRaw(chatHasEndUserSQL, chatID).Scan(ctx, &has)
	if errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("%w: %s", core.ErrChatNotFound, chatID)
	}
	if err != nil {
		return false, fmt.Errorf("read whether chat %s has an end user: %w", chatID, err)
	}
	return has, nil
}

// chatPresetsToColumn encodes selected presets for chats.selected_presets; no
// presets is NULL.
func chatPresetsToColumn(m map[string]string) *string {
	if len(m) == 0 {
		return nil
	}
	data, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	s := string(data)
	return &s
}

// ChatOriginCount is how many chats one person has of one origin.
type ChatOriginCount struct {
	UserID string `bun:"user_id"`
	// Origin is a core.ChatOrigin; 0 for a chat that records none.
	Origin int32 `bun:"origin"`
	Chats  int64 `bun:"chats"`
}

// CountChatsByUserAndOrigin counts the chats userIDs created in [from, to), by
// who started them. Someone with none is absent.
func CountChatsByUserAndOrigin(ctx context.Context, db orm.Context, userIDs []string, from, to time.Time) ([]ChatOriginCount, error) {
	if len(userIDs) == 0 {
		return nil, nil
	}
	var rows []ChatOriginCount
	err := db.Bun().NewRaw(`SELECT user_id, COALESCE(origin, 0) AS origin, count(*) AS chats
		FROM chats
		WHERE user_id IN (?) AND created_at >= ? AND created_at < ?
		GROUP BY 1, 2 ORDER BY 1, 2`, bun.List(userIDs), from.UTC(), to.UTC()).Scan(ctx, &rows)
	return rows, err
}

// ChatExtra carries fields on Chat that are NOT columns — computed
// values, transient state, anything derived rather than stored. Chat is
// embedded on ChatExtra (see chat_orm.go), so a field added here is a field on
// every Chat value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type ChatExtra struct {
}

// RecordChatPersonTurn records that userID, a person, sent a message into chatID now
// (chat_person_turns): from this turn on its calls are attended (org-provider-accounts §11.1).
func RecordChatPersonTurn(ctx context.Context, db orm.Context, chatID, userID string, at time.Time) error {
	_, err := db.Bun().NewRaw(`INSERT INTO chat_person_turns (chat_id, user_id, at) VALUES (?0, ?1, ?2)
		ON CONFLICT (chat_id) DO UPDATE SET user_id = EXCLUDED.user_id, at = EXCLUDED.at`,
		chatID, userID, at.UTC()).Exec(ctx)
	if err != nil {
		return fmt.Errorf("record a person's turn in the chat: %w", err)
	}
	return nil
}

// ChatPersonTurnAt returns when a person last sent a message into chatID, nil when nobody has.
func ChatPersonTurnAt(ctx context.Context, db orm.Context, chatID string) (*time.Time, error) {
	var at []time.Time
	if err := db.Bun().NewRaw(`SELECT at FROM chat_person_turns WHERE chat_id = ?`, chatID).Scan(ctx, &at); err != nil {
		return nil, fmt.Errorf("read a person's turn in the chat: %w", err)
	}
	if len(at) == 0 {
		return nil, nil
	}
	t := at[0].UTC()
	return &t, nil
}

// ReleaseEndedChatHolds ends the hold on chatID if every reason for it has
// ended, and leaves it alone while one still applies. The chat's owner
// continuing the chat calls it. ended_at is asked of the deleted row itself
// too: a reason that applies again meanwhile updates its row, and only that
// condition is checked again against the updated one.
func ReleaseEndedChatHolds(ctx context.Context, db orm.Context, chatID string) error {
	if _, err := db.Bun().NewRaw(`
DELETE FROM chat_holds WHERE chat_id = ?0 AND ended_at IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM chat_holds h WHERE h.chat_id = ?0 AND h.ended_at IS NULL)`, chatID).Exec(ctx); err != nil {
		return fmt.Errorf("failed to release the chat: %w", err)
	}
	return nil
}

// heldRunLiveSQL is whether the workflow w of the chat c, whose root workflow is
// root.id, reads pending or running. A root that waits for its first start does
// not count: Temporal has no run to pause, and a pause sent to it would end it.
// A start under way has its run recorded moments later.
const heldRunLiveSQL = `(w.state = 2 OR (w.state = 1 AND (w.id <> root.id OR COALESCE(c.run_id, '') <> '')))`

// ListHeldLiveChats lists the held chats with something that reads pending or
// running (heldRunLiveSQL): chatID alone when it is named, and every one when
// it is "".
func ListHeldLiveChats(ctx context.Context, db orm.Context, chatID string) ([]core.HeldLiveChat, error) {
	var rows []struct {
		ChatID      string     `bun:"chat_id"`
		UserID      string     `bun:"user_id"`
		WorkflowID  string     `bun:"workflow_id"`
		RunID       string     `bun:"run_id"`
		RootLive    bool       `bun:"root_live"`
		Lasting     bool       `bun:"lasting"`
		PauseSent   *time.Time `bun:"pause_sent"`
		Overdue     bool       `bun:"overdue"`
		SendSettled bool       `bun:"send_settled"`
	}
	if err := db.Bun().NewRaw(`
SELECT c.id AS chat_id, c.user_id, root.id AS workflow_id, COALESCE(c.run_id, '') AS run_id,
  EXISTS (SELECT 1 FROM workflows w WHERE w.id = root.id AND `+heldRunLiveSQL+`) AS root_live,
  held.lasting, held.pause_sent, held.since < now() - interval '10 minutes' AS overdue,
  COALESCE(held.pause_sent < now() - interval '1 minute', true) AS send_settled
FROM (SELECT chat_id, bool_or(ended_at IS NULL) AS lasting, max(pause_sent_at) AS pause_sent,
        COALESCE(min(created_at) FILTER (WHERE ended_at IS NULL), max(ended_at)) AS since
      FROM chat_holds WHERE ?0::text = '' OR chat_id = ?0::text GROUP BY chat_id) held
JOIN chats c ON c.id = held.chat_id
CROSS JOIN LATERAL (SELECT COALESCE(NULLIF(c.workflow_id, ''), c.id) AS id) root
WHERE EXISTS (SELECT 1 FROM workflows w WHERE w.chat_id = c.id AND `+heldRunLiveSQL+`)
ORDER BY c.id`, chatID).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list the held chats that still run: %w", err)
	}
	out := make([]core.HeldLiveChat, len(rows))
	for i, r := range rows {
		out[i] = core.HeldLiveChat{ChatID: r.ChatID, UserID: r.UserID, WorkflowID: r.WorkflowID, RunID: r.RunID,
			RootLive: r.RootLive, Lasting: r.Lasting, Overdue: r.Overdue, SendSettled: r.SendSettled}
		if r.PauseSent != nil {
			out[i].PauseSent = r.PauseSent.UTC()
		}
	}
	return out, nil
}
