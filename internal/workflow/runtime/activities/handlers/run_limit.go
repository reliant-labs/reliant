// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"go.temporal.io/sdk/temporal"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
)

// A run started from an end user's run is limited as an end user's own run is,
// in what it may do (authz.RunLimit). Its root load says so for the whole
// execution (RuntimeContext.EndUserRun); these read it from the launch event
// for an activity whose execution loaded without saying.

// launchLimitCacheMax bounds the cache; it starts over when full.
const launchLimitCacheMax = 10000

// A read of the launch event is tried this often, further apart each time, so
// a passing fault does not take an ordinary run's tools.
const (
	launchReadAttempts = 3
	launchReadBackoff  = 100 * time.Millisecond
)

// noLaunchReader is what an activity built without a launch reader says of the
// calls it makes. RegisterAll builds none when there is a database.
const noLaunchReader = "no launch reader: built without a database"

func newLaunchLimits(chats runevents.ChatReader) *launchLimits {
	return &launchLimits{chats: chats, pause: launchReadBackoff}
}

// launchLimits remembers the limit each chat's launch put on it. A launch event
// is written with its chat and its mark never changes, so an answer does not
// expire. A failed read is not remembered, nor the answer for a chat that is
// gone. A nil one remembers nothing and reads no chat.
type launchLimits struct {
	// chats tells a chat with no launch event from one that is gone
	// (runevents.RunEndUserMark).
	chats runevents.ChatReader
	// pause is the wait before a failed read is tried again, times the
	// attempts so far.
	pause time.Duration

	mu    sync.Mutex
	known map[string]authz.RunLimit
}

// launchReadError is a read of the limit that failed. It is always worth
// another attempt, so it does not say what its cause says: an activity's error
// is final when its words read as a refusal.
type launchReadError struct{ cause error }

func (launchReadError) Error() string {
	return "could not read whether this run was started from an end user's run"
}

// Unwrap keeps the cause for errors.Is and errors.As and out of the words: the
// runtime writes an activity's error as what errors.Unwrap reaches, and the
// cause can quote the database.
func (e launchReadError) Unwrap() []error { return []error{e.cause} }

// RetriedByIdentity keeps the runtime from reading the words around it
// (runtime's retriedByIdentity).
func (launchReadError) RetriedByIdentity() {}

// readsChats reports whether l can tell a gone chat from one with no event.
func (l *launchLimits) readsChats() bool { return l != nil && l.chats != nil }

func (l *launchLimits) read(ctx context.Context, events runevents.LaunchEvents, chatID string) (authz.RunLimit, error) {
	// No database has no launch events.
	if events == nil {
		return authz.RunLimit{}, nil
	}
	if chatID == "" {
		return authz.RunLimit{}, noChat()
	}
	var chats runevents.ChatReader
	var backoff time.Duration
	if l != nil {
		chats, backoff = l.chats, l.pause
		l.mu.Lock()
		limit, ok := l.known[chatID]
		l.mu.Unlock()
		if ok {
			return limit, nil
		}
	}
	mark, settled, err := runevents.RunEndUserMark(ctx, events, chats, chatID)
	for attempt := 1; err != nil && attempt < launchReadAttempts; attempt++ {
		select {
		case <-ctx.Done():
			return authz.RunLimit{}, ctx.Err()
		case <-time.After(time.Duration(attempt) * backoff):
		}
		mark, settled, err = runevents.RunEndUserMark(ctx, events, chats, chatID)
	}
	if err != nil {
		slog.WarnContext(ctx, "could not read the chat's launch limit", "chatID", chatID, "error", err)
		return authz.RunLimit{}, launchReadError{cause: err}
	}
	limit := authz.RunLimit{Limited: mark.Marked, EndUserID: mark.EndUserID}
	if l != nil && settled {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.known == nil || len(l.known) >= launchLimitCacheMax {
			l.known = map[string]authz.RunLimit{}
		}
		l.known[chatID] = limit
	}
	return limit, nil
}

// step is rtx with EndUserRun set when the launch of its chat limits it: what
// a step of an execution whose root load did not say goes by.
func (l *launchLimits) step(ctx context.Context, events runevents.LaunchEvents, rtx RuntimeContext) (RuntimeContext, error) {
	if rtx.EndUserRun {
		return rtx, nil
	}
	limit, err := l.read(ctx, events, rtx.ChatID)
	rtx.EndUserRun = limit.Limited
	return rtx, err
}

// context returns ctx saying how to read chatID's launch limit, for what is
// called with it to ask (authz.LimitOf), or that there is none to read.
func (l *launchLimits) context(ctx context.Context, events runevents.LaunchEvents, chatID string) context.Context {
	if events == nil {
		return authz.WithNoLaunch(ctx, noLaunchReader)
	}
	return authz.WithLaunchLimit(ctx, func(ctx context.Context) (authz.RunLimit, error) {
		return l.read(ctx, events, chatID)
	})
}

// noChat is the answer with no chat to read a launch from: nothing says how the
// run was launched, which is not "no limit". It is final, since another attempt
// finds no chat either.
func noChat() error {
	return temporal.NewNonRetryableApplicationError("no chat to read the run's launch from", "TerminalError", authz.ErrLimitNotSaid)
}

// of is authz.LimitOf for chat, reading its launch event from events.
func (l *launchLimits) of(ctx context.Context, events runevents.LaunchEvents, chat *db.Chat) (authz.RunLimit, error) {
	if chat == nil {
		return authz.RunLimit{}, noChat()
	}
	return authz.LimitOf(l.context(ctx, events, chat.ID), chat)
}
