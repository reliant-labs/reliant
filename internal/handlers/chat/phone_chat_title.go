// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"strings"
	"time"

	"go.temporal.io/sdk/client"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/workflow"
)

const (
	// phoneTitleStartBudget bounds starting the job, which runs on past the
	// request that caused it.
	phoneTitleStartBudget = 15 * time.Second
	// phoneTitleTimeout is far more than the job ever takes.
	phoneTitleTimeout = time.Hour
)

// phoneTitlePlaceholder reports whether title is one the app gives a phone chat
// itself, rather than one somebody chose.
func phoneTitlePlaceholder(title string) bool {
	return title == "" || strings.HasPrefix(title, core.PhoneChatTitlePrefix)
}

// titlePhoneChat starts the job that names a phone chat by what the person said
// in it (workersetup.TitlePhoneChatWorkflow), after a line of theirs. It does
// nothing for a chat that has a title of its own. The job is one per chat: while
// it runs, a further line joins it, and once the chat is named, or the model has
// been asked core.MaxPhoneChatTitleAsks times, none starts.
//
// Best-effort and detached from the request, as the launcher's title start is:
// a job that does not start leaves the chat its placeholder until the next line.
func (s *Service) titlePhoneChat(ctx context.Context, chat *db.Chat) {
	if !chat.PhoneChat {
		return
	}
	go s.startPhoneChatTitle(context.WithoutCancel(ctx), chat.ID, chat.Title)
}

func (s *Service) startPhoneChatTitle(ctx context.Context, chatID, title string) {
	if !phoneTitlePlaceholder(title) {
		return // named already, by this job or by a person
	}
	ctx, cancel := context.WithTimeout(ctx, phoneTitleStartBudget)
	defer cancel()
	start, err := s.triggerReads().GetTriggerEventByChatID(ctx, chatID)
	if err != nil {
		logging.WarnContext(ctx, "Phone chat title: reading the chat's start failed", "error", err, "chatID", chatID)
		return
	}
	if placeholder, ok := start.Payload[core.PayloadPhoneTitle].(string); !ok || placeholder != title {
		return
	}
	if asks, _ := start.Payload[core.PayloadPhoneTitleAsks].(float64); asks >= core.MaxPhoneChatTitleAsks {
		return // no topic came: it keeps the app's title
	}
	options := client.StartWorkflowOptions{
		ID:                       "title-phone-chat-" + chatID,
		TaskQueue:                workflow.SharedTaskQueue,
		WorkflowExecutionTimeout: phoneTitleTimeout,
	}
	input := core.PhoneChatTitleJob{ChatID: chatID, Placeholder: title}
	if _, err := s.deps.Temporal.ExecuteWorkflow(ctx, options, core.TitlePhoneChatWorkflowName, input); err != nil {
		logging.WarnContext(ctx, "Phone chat title: starting the job failed", "error", err, "chatID", chatID)
	}
}
