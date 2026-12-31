// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"fmt"
	"sync"
	"time"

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

func newLaunchLimits() *launchLimits { return &launchLimits{pause: launchReadBackoff} }

// launchLimits remembers the limit each chat's launch put on it. A launch event
// is written with its chat and its mark never changes, so an answer does not
// expire. A failed read is not remembered. A nil one remembers nothing.
type launchLimits struct {
	// pause is the wait before a failed read is tried again, times the
	// attempts so far.
	pause time.Duration

	mu    sync.Mutex
	known map[string]authz.RunLimit
}

func (l *launchLimits) read(ctx context.Context, events runevents.LaunchEvents, chatID string) (authz.RunLimit, error) {
	// No database has no launch events, and no chat no launch.
	if events == nil || chatID == "" {
		return authz.RunLimit{}, nil
	}
	if l != nil {
		l.mu.Lock()
		limit, ok := l.known[chatID]
		l.mu.Unlock()
		if ok {
			return limit, nil
		}
	}
	mark, err := runevents.LaunchEndUserMark(ctx, events, chatID)
	for attempt := 1; err != nil && attempt < launchReadAttempts; attempt++ {
		var pause time.Duration
		if l != nil {
			pause = time.Duration(attempt) * l.pause
		}
		select {
		case <-ctx.Done():
			return authz.RunLimit{}, ctx.Err()
		case <-time.After(pause):
		}
		mark, err = runevents.LaunchEndUserMark(ctx, events, chatID)
	}
	if err != nil {
		return authz.RunLimit{}, fmt.Errorf("read whether this run was started from an end user's run: %w", err)
	}
	limit := authz.RunLimit{Limited: mark.Marked, EndUserID: mark.EndUserID}
	if l != nil {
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
// called with it to ask (authz.LimitOf).
func (l *launchLimits) context(ctx context.Context, events runevents.LaunchEvents, chatID string) context.Context {
	if events == nil || chatID == "" {
		return ctx
	}
	return authz.WithLaunchLimit(ctx, func(ctx context.Context) (authz.RunLimit, error) {
		return l.read(ctx, events, chatID)
	})
}

// of is authz.LimitOf for chat, reading its launch event from events.
func (l *launchLimits) of(ctx context.Context, events runevents.LaunchEvents, chat *db.Chat) (authz.RunLimit, error) {
	if chat == nil {
		return authz.RunLimit{}, nil
	}
	return authz.LimitOf(l.context(ctx, events, chat.ID), chat)
}
