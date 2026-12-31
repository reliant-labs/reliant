package chat

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/daemonchoice"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
)

// ContinueChatInProject copies only settled, visible conversational text into
// a new pending project chat. It never forks a live thread or starts a run.
func (s *Service) ContinueChatInProject(ctx context.Context, req *connect.Request[reliantv1.ContinueChatInProjectRequest]) (*connect.Response[reliantv1.ContinueChatInProjectResponse], error) {
	userID := auth.MustGetUserID(ctx)
	if req.Msg.GetChatId() == "" || req.Msg.GetProjectId() == "" {
		return nil, svcerr.InvalidArgument("chat_id and project_id are required")
	}
	if req.Msg.GetNoMachine() && req.Msg.GetDaemonId() != "" {
		return nil, svcerr.InvalidArgument("no_machine and daemon_id cannot both be set")
	}
	source, err := s.chats().GetChatWithUserCheck(ctx, req.Msg.GetChatId(), userID)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get chat"))
	}
	// A continuation is a person's own project chat: it acts for no end user.
	if authz.ChatEndUser(source) != "" {
		return nil, svcerr.FailedPrecondition("Continuing a chat in a project is not available for a chat that acts for an end user.")
	}
	if !source.GeneralChat {
		return nil, svcerr.FailedPrecondition("only a general chat can be continued in a project")
	}
	if source.State == db.ChatStateArchived || moveBlockedReason(source) != "" {
		return nil, svcerr.FailedPrecondition("finish or stop the chat before continuing it in a project")
	}
	target, err := s.continuationProject(ctx, userID, req.Msg.GetProjectId())
	if err != nil {
		return nil, err
	}
	// General chats have no meaningful project; compare their own org directly.
	org, err := s.moveOrg(ctx, userID, source, &db.Project{}, target)
	if err != nil {
		return nil, err
	}
	if org.crosses {
		return nil, svcerr.FailedPrecondition("that project belongs to another organization")
	}
	var worktreeID *string
	id := req.Msg.GetContinuationId()
	if id == "" {
		id = uuid.NewString()
	} else if _, err := uuid.Parse(id); err != nil {
		return nil, svcerr.InvalidArgument("continuation_id must be a UUID")
	}
	// A retried request returns only the matching continuation, never an
	// unrelated chat whose ID was supplied by the caller.
	if existing, err := s.chats().GetChatWithUserCheck(ctx, id, userID); err == nil {
		if existing.SourceGeneralChatID == nil || *existing.SourceGeneralChatID != source.ID || existing.ProjectID != target.ID {
			return nil, svcerr.FailedPrecondition("continuation_id is already in use")
		}
		return connect.NewResponse(&reliantv1.ContinueChatInProjectResponse{Chat: s.chatToProtoWithSelection(ctx, existing)}), nil
	}
	now := time.Now().UTC()
	workflowName := s.launcher().ResolveDefaultWorkflow(ctx, userID, "")
	chat := &db.Chat{ID: id, UserID: userID, OrgID: optionalString(org.org), Title: source.Title, ProjectID: target.ID, WorktreeID: worktreeID, WorkflowName: &workflowName, State: db.ChatStateIdle, Origin: db.ChatOriginUser, WorkflowID: &id, SourceGeneralChatID: &source.ID, CreatedAt: now, UpdatedAt: now, LastActive: now}
	workflow := &db.Workflow{ID: id, ChatID: id, WorkflowName: workflowName, Thread: id, Status: db.Pending(), CreatedAt: now, OwnerUserID: &userID}
	// All reads, including authorization and orgs, share one serializable
	// snapshot with the new chat. A concurrent send/backfill therefore cannot
	// give the copy a mixture of old and new source data.
	err = s.deps.Repo.RunTx(ctx, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(tx context.Context) error {
		// First, as in a launch: it keeps the copy wholly before or wholly
		// after the deletion of the account (accountpurge).
		//
		// After a wait for that deletion it is the retry that makes this right:
		// the snapshot is as old as this statement, from before the wait, so the
		// reads below still find the chat and the project. The insert then fails
		// on the deleted rows (40001), and the next attempt finds neither.
		if err := s.locks().LockUserOrgsShared(tx, userID); err != nil {
			return err
		}
		current, err := s.chats().GetChatWithUserCheck(tx, source.ID, userID)
		if err != nil {
			return err
		}
		project, err := s.continuationProject(tx, userID, target.ID)
		if err != nil {
			return err
		}
		decision, err := s.moveOrg(tx, userID, current, &db.Project{}, project)
		if err != nil {
			return err
		}
		if !current.GeneralChat || current.State == db.ChatStateArchived || moveBlockedReason(current) != "" || decision.crosses {
			return svcerr.FailedPrecondition("the chat or project changed; try again when the chat is idle")
		}
		worktreeID, err = s.launcher().ResolveChatWorktreeID(tx, project.ID, nil)
		if err != nil {
			return svcerr.WrapOr(err, svcerr.Internal("failed to resolve project checkout"))
		}
		chat.WorktreeID = worktreeID
		chat.OrgID = optionalString(decision.org)
		chat.Title = current.Title
		chat.NoMachine = project.NoCheckout || req.Msg.GetNoMachine()
		if daemonID := req.Msg.GetDaemonId(); daemonID != "" {
			if project.NoCheckout {
				return svcerr.FailedPrecondition("a project without a checkout cannot use a machine")
			}
			if err := daemonchoice.Validate(tx, s.deps.Repo, userID, project.ID, daemonID); err != nil {
				return err
			}
			if chat.WorktreeID != nil {
				if err := s.checkWorkspaceMachine(tx, userID, *chat.WorktreeID, daemonID); err != nil {
					return err
				}
			}
			chat.ActiveDaemonID = &daemonID
		}
		// The complete display history crosses compactions; preserve original
		// chat IDs so inherited history cannot bypass the ownership check.
		messages, err := s.threads.LoadDisplayMessagesWithProvenance(tx, current.MainThreadID())
		if err != nil {
			return err
		}
		ids := make([]string, 0, len(messages))
		for _, m := range messages {
			if m.ChatID != source.ID {
				return svcerr.FailedPrecondition("inherited history cannot be copied")
			}
			if m.IsStreaming {
				return svcerr.FailedPrecondition("wait for the response to finish")
			}
			ids = append(ids, m.ID)
		}
		blocks, err := s.deps.Repo.ListContentBlocksForMessages(tx, ids)
		if err != nil {
			return err
		}
		byMessage := make(map[string][]*db.MessageContentBlock)
		for _, b := range blocks {
			byMessage[b.MessageID] = append(byMessage[b.MessageID], b)
		}
		if err := s.deps.Repo.CreateChat(tx, chat); err != nil {
			return err
		}
		if _, _, _, err := s.threads.CreateWorkflowWithThread(tx, threads.CreateWorkflowWithThreadOpts{Workflow: workflow, ThreadID: id, ChatID: id}); err != nil {
			return err
		}
		for _, m := range messages {
			if m.Role != reliantv1.MessageRole_MESSAGE_ROLE_USER && m.Role != reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT {
				continue
			}
			if m.DisplayStyle != nil && *m.DisplayStyle == reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN {
				continue
			}
			var text strings.Builder
			for _, b := range byMessage[m.ID] {
				if b.BlockType == reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT && b.Content != nil {
					// Atomically saved assistant replies also leave the per-block
					// completion flag unset. The chat activity and message streaming
					// flag checked above determine whether this snapshot is settled.
					text.WriteString(*b.Content)
				}
			}
			if text.Len() == 0 {
				continue
			}
			// A voice call's spoken turn stays TRANSCRIPT in the copy: shown,
			// never the new chat's model input. The new chat's agent has not
			// been given it, so it comes with that agent's first message
			// (internal/spokencontext).
			var style *int32
			if m.TranscriptOnly() {
				transcript := int32(reliantv1.DisplayStyle_DISPLAY_STYLE_TRANSCRIPT)
				style = &transcript
			}
			if _, err := s.deps.Writer.SaveMessageToThread(copiedAuthor(tx, m), id, id, int32(m.Role), text.String(), &id, nil, style); err != nil {
				return err
			}
		}
		note := "This conversation continues a general chat. The preceding text is a snapshot; attachments and tool activity were not copied. The original remains separate."
		hidden := int32(reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN)
		if _, err := s.deps.Writer.SaveMessageToThread(tx, id, id, int32(reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM), note, &id, nil, &hidden); err != nil {
			return err
		}
		data, err := json.Marshal(map[string]interface{}{"chat_id": id, "title": chat.Title, "project_id": target.ID, "worktree_id": worktreeID, "workflow": workflowName, "state": string(chat.State), "created_at": now.Format(time.RFC3339)})
		if err != nil {
			return err
		}
		return s.deps.Repo.CreateUserUpdate(tx, &db.UserUpdate{UserID: userID, ProjectID: &target.ID, WorktreeID: worktreeID, ChatID: &id, UpdateType: db.UserUpdateChatCreated, EntityType: db.EntityTypeChat, EntityID: id, Data: data})
	})
	if err != nil {
		// A concurrent retry may have committed the same ID while this insert
		// was in progress. Only return it after reauthorizing and matching it.
		if existing, lookupErr := s.chats().GetChatWithUserCheck(ctx, id, userID); lookupErr == nil && existing.SourceGeneralChatID != nil && *existing.SourceGeneralChatID == source.ID && existing.ProjectID == target.ID {
			return connect.NewResponse(&reliantv1.ContinueChatInProjectResponse{Chat: s.chatToProtoWithSelection(ctx, existing)}), nil
		}
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to continue chat"))
	}
	result, err := s.chatViews().GetChat(ctx, id)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to load new chat"))
	}
	return connect.NewResponse(&reliantv1.ContinueChatInProjectResponse{Chat: s.chatToProtoWithSelection(ctx, result)}), nil
}

func (s *Service) continuationProject(ctx context.Context, userID, projectID string) (*db.Project, error) {
	project, err := s.ownedProject(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	if project.SystemGeneralChat {
		return nil, svcerr.FailedPrecondition("choose a project to continue this chat")
	}
	return project, nil
}

// copiedAuthor is ctx for saving the copy of m: a chat member's message keeps
// its author, so the member's words never read as the owner's in the new chat.
// Every other copy carries none. Derived per message from the caller's ctx, so
// one message's author cannot reach the next.
//
// A stamped copy is a member's turn as of the copy
// (store.LatestHumanTurnAuthor). Nothing runs in the new chat until its owner
// sends, and that first send is stamped as theirs (startChat), which ends it.
func copiedAuthor(ctx context.Context, m *db.Message) context.Context {
	if m.AuthorUserID == nil || *m.AuthorUserID == "" {
		return db.WithoutMessageAuthor(ctx)
	}
	author := db.MessageAuthor{UserID: *m.AuthorUserID}
	if m.AuthorName != nil {
		author.Name = *m.AuthorName
	}
	return db.WithMessageAuthor(ctx, author)
}
