// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chatviews"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/untrusted"
)

// TitlePhoneChatActivityName is TitlePhoneChatActivity's name in Temporal.
const TitlePhoneChatActivityName = "TitlePhoneChat"

// What a phone chat is named by: the person's first lines, once there are two
// that say something between them ("Hi." and "Can you hear me?" do not).
const (
	phoneTitleLines    = 8   // how many are read
	phoneTitleLineText = 500 // characters of each
	phoneTitleMinLines = 2
	phoneTitleMinText  = 40 // characters, all lines together
	phoneTitleMaxText  = 60 // characters of the title
)

// TitlePhoneChatInput is the input of TitlePhoneChatActivity.
type TitlePhoneChatInput struct {
	ChatID string `json:"chat_id" reliant:"-"`
	// Placeholder is the title the app started the chat with, the only one
	// that is replaced.
	Placeholder string `json:"placeholder"`
	// Last names the chat by whatever was said, however little.
	Last bool `json:"last,omitempty"`
}

// TitlePhoneChatOutput is the output of TitlePhoneChatActivity.
type TitlePhoneChatOutput struct {
	// Done is false while too little has been said to name the chat.
	Done bool `json:"done"`
}

// PhoneTitleRows reads what a person said in a phone chat and gives the chat its
// title. store.ChatExtStore satisfies it.
type PhoneTitleRows interface {
	ListPhoneChatLines(ctx context.Context, threadID string, limit int) ([]string, error)
	ReplaceChatTitle(ctx context.Context, chatID, from, to string) (bool, error)
}

// TitlePhoneChatActivity names a phone chat by what the person said in it, with
// the request that names an ordinary chat (GenerateTitleActivity): the same
// model, paid for the same way.
type TitlePhoneChatActivity struct {
	titles *GenerateTitleActivity
	rows   PhoneTitleRows
}

// NewTitlePhoneChatActivity names phone chats with titles' model request.
func NewTitlePhoneChatActivity(titles *GenerateTitleActivity, rows PhoneTitleRows) *TitlePhoneChatActivity {
	return &TitlePhoneChatActivity{titles: titles, rows: rows}
}

// Name returns the activity name for registration.
func (a *TitlePhoneChatActivity) Name() string { return TitlePhoneChatActivityName }

// Execute names the chat, or answers that it is too early to.
func (a *TitlePhoneChatActivity) Execute(ctx context.Context, input TitlePhoneChatInput) (TitlePhoneChatOutput, error) {
	done := TitlePhoneChatOutput{Done: true}
	chat, err := chatviews.Of(a.titles.repo).GetChat(ctx, input.ChatID)
	if errors.Is(err, core.ErrChatNotFound) {
		return done, nil // deleted meanwhile
	}
	if err != nil {
		return TitlePhoneChatOutput{}, fmt.Errorf("get phone chat: %w", err)
	}
	if !chat.PhoneChat || chat.Title != input.Placeholder {
		return done, nil
	}
	lines, err := a.rows.ListPhoneChatLines(ctx, chat.MainThreadID(), phoneTitleLines)
	if err != nil {
		return TitlePhoneChatOutput{}, err
	}
	said, enough := phoneTitleSource(lines)
	if said == "" || (!enough && !input.Last) {
		return TitlePhoneChatOutput{Done: input.Last}, nil
	}

	ctx = context.WithValue(ctx, auth.UserIDContextKey, chat.UserID)
	title, err := a.titles.generateTitleForChat(ctx, chat, said)
	var noConsent *personalFundingRefused
	if errors.As(err, &noConsent) {
		// Only the person's own account could pay, and they have not agreed.
		return done, nil
	}
	if err != nil {
		return TitlePhoneChatOutput{}, fmt.Errorf("name phone chat %s: %w", input.ChatID, err)
	}
	if title = untrusted.Line(title, phoneTitleMaxText); title == "" {
		return TitlePhoneChatOutput{}, fmt.Errorf("name phone chat %s: the title was empty", input.ChatID)
	}
	replaced, err := a.rows.ReplaceChatTitle(ctx, chat.ID, input.Placeholder, title)
	if err != nil {
		return TitlePhoneChatOutput{}, err
	}
	if !replaced {
		return done, nil // renamed or deleted while the model was asked
	}
	data, _ := json.Marshal(map[string]string{"chat_id": chat.ID, "title": title})
	if err := a.titles.repo.CreateUserUpdate(ctx, &db.UserUpdate{
		UserID: chat.UserID, ProjectID: &chat.ProjectID, WorktreeID: chat.WorktreeID, ChatID: &chat.ID,
		UpdateType: db.UserUpdateChatTitleChanged, EntityType: db.EntityTypeChat, EntityID: chat.ID, Data: data,
	}); err != nil {
		logging.WarnContext(ctx, "[TitlePhoneChat] Failed to emit chat_title_changed", "error", err, "chatID", chat.ID)
	}
	return done, nil
}

// phoneTitleSource is what the model is given of the person's lines, and whether
// they are enough to name the chat by. Each stays one line and cannot close the
// tag the request quotes it in.
func phoneTitleSource(lines []string) (said string, enough bool) {
	var kept []string
	size := 0
	for _, line := range lines {
		if line = untrusted.Line(line, phoneTitleLineText); line != "" {
			kept = append(kept, line)
			size += utf8.RuneCountInString(line)
		}
	}
	if len(kept) == 0 {
		return "", false
	}
	return "What the person said first on a voice call, as speech recognition heard it:\n" + strings.Join(kept, "\n"),
		len(kept) >= phoneTitleMinLines && size >= phoneTitleMinText
}
