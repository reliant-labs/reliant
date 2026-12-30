// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// A tool call runs on whichever worker picks up the execute_tools activity,
// not necessarily the one whose call_llm hydrated the user's session token.
// An attended run's own token must reach this process, or tools that act as
// the user (list_changes, manage_change) alternate between working and "no
// live sign-in" within one turn.
func TestAttendedRunSharesItsSessionWithThisWorker(t *testing.T) {
	// The cache is process-global: the user id is this test's own.
	chat := &db.Chat{UserID: uuid.NewString()}

	ctx := withRunSession(context.Background(), nil, nil, chat, "")
	_, ok := auth.SessionFor(ctx, chat.UserID)
	assert.False(t, ok, "no run token, nothing offered")

	ctx = withRunSession(context.Background(), nil, nil, chat, "run-token")
	assert.False(t, auth.HasRunSession(ctx))
	got, ok := auth.GetUserJWT(chat.UserID)
	assert.True(t, ok)
	assert.Equal(t, "run-token", got)
}

// A session another run of the same owner left in this process is never an
// unattended run's, nor one's whose attendance cannot be decided. What such a
// run was given itself is used, and shared with nobody.
func TestUnattendedRunHasOnlyItsOwnSession(t *testing.T) {
	scheduled := string(core.TriggerEventKindSchedule)
	started := string(core.TriggerEventKindAgentStartRun)
	for name, tc := range map[string]struct {
		kind     string
		store    *attendanceStore
		attended bool
	}{
		"a trigger's run":                   {scheduled, &attendanceStore{}, false},
		"a run it started":                  {started, &attendanceStore{chats: map[string]*db.Chat{"root": chatOf("root", scheduled, nil)}, parents: map[string]string{"c": "root"}}, false},
		"attendance unreadable":             {scheduled, &attendanceStore{err: errors.New("down")}, false},
		"a trigger's run a person wrote in": {scheduled, &attendanceStore{turns: map[string]time.Time{"c": time.Now()}}, true},
		"a person's chat":                   {string(core.TriggerEventKindChatStart), &attendanceStore{}, true},
	} {
		t.Run(name, func(t *testing.T) {
			chat := chatOf("c", tc.kind, nil)
			chat.UserID = uuid.NewString()
			auth.SetUserJWT(chat.UserID, "left-by-another-run")
			t.Cleanup(func() { auth.SetUserJWT(chat.UserID, "") })

			ctx := withRunSession(context.Background(), tc.store, tc.store, chat, "")
			got, ok := auth.SessionFor(ctx, chat.UserID)
			if tc.attended {
				require.Equal(t, "left-by-another-run", got)
				return
			}
			require.False(t, ok, "got %q", got)

			ctx = withRunSession(context.Background(), tc.store, tc.store, chat, "its-own")
			got, _ = auth.SessionFor(ctx, chat.UserID)
			require.Equal(t, "its-own", got)
			shared, _ := auth.GetUserJWT(chat.UserID)
			require.Equal(t, "left-by-another-run", shared, "its token is not offered to other runs")
		})
	}
}

// With no chat there is nobody to act for.
func TestNoChatHasNoSession(t *testing.T) {
	user := uuid.NewString()
	auth.SetUserJWT(user, "left-by-another-run")
	t.Cleanup(func() { auth.SetUserJWT(user, "") })
	_, ok := auth.SessionFor(withRunSession(context.Background(), nil, nil, nil, "x"), user)
	require.False(t, ok)
}
