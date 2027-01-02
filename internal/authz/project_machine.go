// Copyright (c) 2026 Reliant Labs
package authz

import (
	"context"
	"errors"
	"fmt"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// ErrChatNotProjectOwners is why a chat's work may not use a machine for a
// project (ChatMayUseMachine). Its text is shown to the person as it is.
var ErrChatNotProjectOwners = svcerr.WithClass(
	errors.New("This chat's owner doesn't own this project, so the chat can't use a machine for it. Start a new chat in a project of your own"), //nolint:staticcheck // ST1005: shown to the user verbatim, as a sentence.
	svcerr.ClassUser)

// ChatMayUseMachine is the rule for a chat's work on a machine: its tools,
// machine and workspace act as the chat's owner, and only in a project that
// owner owns. nil when it may, ErrChatNotProjectOwners otherwise.
//
// It is about the chat's owner, never about who sent the message: a member's
// message in a shared chat runs as the owner's. It is asked for the project a
// call runs in, so a chat with several projects loses only the one.
//
// It decides no access: CanWriteProject does that.
//
// Any other error means the question could not be answered: the caller uses no
// machine and does not say the owner doesn't own the project.
func ChatMayUseMachine(_ context.Context, chat *core.Chat, project *core.Project) error {
	if chat != nil && project != nil && chat.UserID != "" && chat.UserID == project.UserID {
		return nil
	}
	return ErrChatNotProjectOwners
}

// ChatAttachments lists the projects attached to a chat beside its primary.
type ChatAttachments interface {
	ListChatProjectsForChat(ctx context.Context, chatID string) ([]*core.ChatProject, error)
}

// ProjectByID reads a project row.
type ProjectByID interface {
	GetProject(ctx context.Context, id string) (*core.Project, error)
}

// ChatMayUseAMachine is ChatMayUseMachine for what is done for a chat as a
// whole: waking, checking or placing its machine. nil when it may use one for
// primary or for any project attached to it, so one refused project does not
// stop the others (each call still asks for its own). attached nil judges the
// chat by its primary.
func ChatMayUseAMachine(ctx context.Context, chat *core.Chat, primary *core.Project, attached ChatAttachments, projects ProjectByID) error {
	refused := ChatMayUseMachine(ctx, chat, primary)
	if !errors.Is(refused, ErrChatNotProjectOwners) || attached == nil || chat == nil {
		return refused
	}
	rows, err := attached.ListChatProjectsForChat(ctx, chat.ID)
	if err != nil {
		return fmt.Errorf("list the projects of chat %s: %w", chat.ID, err)
	}
	for _, row := range rows {
		p, err := projects.GetProject(ctx, row.ProjectID)
		if svcerr.IsNotFound(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read project %s of chat %s: %w", row.ProjectID, chat.ID, err)
		}
		if p.DeleteAfter != nil {
			continue
		}
		if err := ChatMayUseMachine(ctx, chat, p); !errors.Is(err, ErrChatNotProjectOwners) {
			return err
		}
	}
	return refused
}

// ChatMachineRefusedLog is the warning a run that ChatMayUseMachine refused is
// logged under, with ids only.
const ChatMachineRefusedLog = "[ChatMachine] A chat was refused a machine: its owner doesn't own the project"
