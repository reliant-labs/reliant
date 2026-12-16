// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"encoding/base64"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/temporal/signaltest"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

// The doorbell of the owner's input to a running run hands the run the
// owner's current sign-in, so tools that act as the user keep working after
// the session the run started with expired. Anyone else's input hands it
// nothing.
func TestNotifyThreadWake_CarriesOnlyTheOwnersSession(t *testing.T) {
	t.Parallel()
	owner, member := "owner-"+uuid.NewString(), "member-"+uuid.NewString()
	enc := base64.RawURLEncoding.EncodeToString
	ownerJWT := enc([]byte(`{"alg":"none"}`)) + "." + enc([]byte(fmt.Sprintf(`{"sub":%q,"exp":%d}`, owner, time.Now().Add(time.Hour).Unix()))) + ".sig"
	auth.SetUserJWT(owner, ownerJWT)
	auth.SetUserJWT(member, "member-session")
	chat := &db.Chat{ID: uuid.NewString(), UserID: owner}

	wake := func(caller string) v2.ThreadWakeSignal {
		t.Helper()
		tc := &signaltest.Recorder{}
		s := &Service{deps: Deps{Temporal: tc}}
		ctx := context.WithValue(context.Background(), auth.UserIDContextKey, caller)
		require.NoError(t, s.notifyThreadWake(ctx, chat, chat.ID, threadwake.ReasonMailbox))
		require.Len(t, tc.Signals, 1)
		sig, ok := tc.Signals[0].Arg.(v2.ThreadWakeSignal)
		require.True(t, ok)
		return sig
	}

	assert.Equal(t, ownerJWT, wake(owner).UserJWT, "the owner's message refreshes the run's sign-in")
	assert.Empty(t, wake(member).UserJWT, "another person's message hands the run no session, theirs or the owner's")
}

// Resume on a chat whose run is not paused, and "Retry now", send a capacity
// wake; pressed by the owner, it hands the run their current sign-in too.
func TestResumeWholeChat_CarriesOnlyTheOwnersSession(t *testing.T) {
	t.Parallel()
	owner, member := "owner-"+uuid.NewString(), "member-"+uuid.NewString()
	enc := base64.RawURLEncoding.EncodeToString
	ownerJWT := enc([]byte(`{"alg":"none"}`)) + "." + enc([]byte(fmt.Sprintf(`{"sub":%q,"exp":%d}`, owner, time.Now().Add(time.Hour).Unix()))) + ".sig"
	auth.SetUserJWT(owner, ownerJWT)
	auth.SetUserJWT(member, "member-session")
	workflowID := uuid.NewString()
	chat := &db.Chat{ID: workflowID, UserID: owner, WorkflowID: &workflowID}

	wake := func(caller string) v2.CapacityWakeSignal {
		t.Helper()
		tc := &signaltest.Recorder{}
		s := &Service{deps: Deps{Temporal: tc}}
		ctx := context.WithValue(context.Background(), auth.UserIDContextKey, caller)
		require.NoError(t, s.resumeWholeChat(ctx, chat))
		require.Len(t, tc.Signals, 1)
		assert.Equal(t, v2.CapacityWakeSignalName, tc.Signals[0].Name)
		sig, ok := tc.Signals[0].Arg.(v2.CapacityWakeSignal)
		require.True(t, ok)
		assert.True(t, sig.AllStopped)
		return sig
	}

	assert.Equal(t, ownerJWT, wake(owner).UserJWT)
	assert.Empty(t, wake(member).UserJWT)
}
