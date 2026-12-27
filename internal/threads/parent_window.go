package threads

import (
	"context"
	"fmt"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
)

// parentWindow reads the window cw continues from. Every walk of a window
// chain takes its next window here. A branch's first window continues from one
// in the chat it was taken from: that chat has the same owner, or the walk
// ends with an error rather than with a shorter history.
//
// A nil window with no error is the end of the chain: the chat the branch was
// taken from has been deleted, its windows with it (store's chatPurgeSteps),
// and the branch goes on with what is its own. Only the missing row says so. A
// read that failed is an error, or a brief fault would cost a branch its
// history without a word. So is a missing window under a compaction, whose
// parent is in the same thread and goes only when the thread does.
//
// Compaction stays on the thread and reads nothing more. A fork costs one read
// by key, and only one that crosses chats reads the two chats.
func (s *Service) parentWindow(ctx context.Context, cw *db.ContextWindow) (*db.ContextWindow, error) {
	parent, err := s.repo.GetContextWindow(ctx, *cw.ParentContextWindowID)
	if err != nil {
		if cw.CompactionSummaryMessageID == nil && isMissingRow(err) {
			logging.InfoContext(ctx, "[Fork] The chat this thread was branched from is gone; its history starts at the branch",
				"threadID", cw.ThreadID, "cwID", cw.ID, "parentContextWindowID", *cw.ParentContextWindowID)
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get parent CW %s: %w", *cw.ParentContextWindowID, err)
	}
	if parent.ThreadID == cw.ThreadID {
		return parent, nil
	}
	thread, parentChatID, err := s.repo.GetThreadWithParent(ctx, cw.ThreadID)
	if err != nil {
		return nil, fmt.Errorf("failed to get thread %s: %w", cw.ThreadID, err)
	}
	if thread.ParentThreadID == nil || *thread.ParentThreadID != parent.ThreadID || parentChatID == nil {
		parentThread, err := s.repo.GetThread(ctx, parent.ThreadID)
		if err != nil {
			return nil, fmt.Errorf("failed to get thread %s: %w", parent.ThreadID, err)
		}
		parentChatID = &parentThread.ChatID
	}
	if err := s.requireInheritable(ctx, thread.ChatID, *parentChatID); err != nil {
		return nil, err
	}
	return parent, nil
}

// inChat refuses a thread of another chat than chatID.
func inChat(thread *db.Thread, chatID string) error {
	if thread != nil && thread.ChatID != chatID {
		return fmt.Errorf("thread %s not found in chat %s", thread.ID, chatID)
	}
	return nil
}

// requireInheritable is store.RequireInheritable over the service's repository.
func (s *Service) requireInheritable(ctx context.Context, chatID, parentChatID string) error {
	if chatID == parentChatID {
		return nil
	}
	chat, err := s.repo.GetChat(ctx, chatID)
	if err != nil {
		return fmt.Errorf("failed to get chat %s: %w", chatID, err)
	}
	parent, err := s.repo.GetChat(ctx, parentChatID)
	if err != nil {
		return fmt.Errorf("failed to get chat %s: %w", parentChatID, err)
	}
	if !authz.SameChatOwner(chat, parent) {
		return store.ErrInheritedHistoryRefused
	}
	return nil
}
