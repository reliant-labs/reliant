// Copyright (c) 2027 Reliant Labs
package chathold

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
)

type holds struct {
	rows []core.ChatHold
	err  error
}

func (h holds) ListChatHolds(context.Context, string) ([]core.ChatHold, error) { return h.rows, h.err }
func (h holds) ListRunHolds(context.Context, string) ([]core.ChatHold, error)  { return h.rows, h.err }

// A chat is held by any row, whatever it says, and the refusal names the
// reasons that still apply and who can continue.
func TestCheck_WhatHoldsAChat(t *testing.T) {
	t.Parallel()
	deleted := core.ChatHold{Reason: core.ChatHoldProjectDeleted}
	suspended := core.ChatHold{Reason: core.ChatHoldOrgSuspended}
	over := func(h core.ChatHold) core.ChatHold { h.Ended = true; return h }
	for name, tc := range map[string]struct {
		rows  []core.ChatHold
		want  string
		ended bool
	}{
		"one reason": {[]core.ChatHold{deleted},
			"This chat is on hold: its project is scheduled for deletion. Once that has ended, the chat's owner can continue it with a message.", false},
		"two reasons": {[]core.ChatHold{deleted, suspended},
			"This chat is on hold: its project is scheduled for deletion, and its organization is suspended. Once that has ended, the chat's owner can continue it with a message.", false},
		"two reasons, one ended": {[]core.ChatHold{suspended, over(deleted)},
			"This chat is on hold: its organization is suspended. Once that has ended, the chat's owner can continue it with a message.", false},
		"all ended": {[]core.ChatHold{over(deleted), over(suspended)},
			"This chat was on hold and stays paused until its owner sends a message or resumes it.", true},
		"a reason this release does not know": {[]core.ChatHold{{Reason: "some_later_reason"}},
			"This chat is on hold. Once that has ended, the chat's owner can continue it with a message.", false},
		"a known reason and one this release does not know": {[]core.ChatHold{deleted, {Reason: "some_later_reason"}},
			"This chat is on hold: its project is scheduled for deletion, and there is another reason. Once that has ended, the chat's owner can continue it with a message.", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reader := holds{rows: tc.rows}
			for _, err := range []error{
				Check(context.Background(), reader, "chat"), CheckRun(context.Background(), reader, "run"),
			} {
				require.Error(t, err)
				assert.Equal(t, tc.want, err.Error())
				assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
				reason, _ := svcerr.ReasonOf(err)
				assert.Equal(t, errreason.ChatHeld, reason)
				assert.Equal(t, tc.want, svcerr.ToConnect(fmt.Errorf("resume run: %w", err)).Message(), "the client reads the reason however the error was wrapped")
				assert.True(t, Refused(err))
				assert.True(t, Held(err))
				assert.Equal(t, tc.ended, Ended(err))
			}
		})
	}
	assert.NoError(t, Check(context.Background(), holds{}, "chat"))
	assert.NoError(t, CheckRun(context.Background(), holds{}, "run"))
}

// No held chat is the start of another one, and the refusal says so without the
// reason.
func TestCheckCopy_RefusesForEveryReason(t *testing.T) {
	t.Parallel()
	for _, reason := range []string{core.ChatHoldProjectDeleted, core.ChatHoldOrgSuspended, "some_later_reason"} {
		for ended, want := range map[bool][2]string{
			false: {"This chat is on hold and can't be branched.", "This chat is on hold and can't be continued in another project."},
			true: {
				"This chat was on hold and can't be branched until its owner sends a message or resumes it.",
				"This chat was on hold and can't be continued in another project until its owner sends a message or resumes it.",
			},
		} {
			reader := holds{rows: []core.ChatHold{{Reason: reason, Ended: ended}}}
			for i, what := range []string{Branched, ContinuedElsewhere} {
				err := CheckCopy(context.Background(), reader, "chat", what)
				require.Error(t, err)
				assert.Equal(t, want[i], svcerr.ToConnect(err).Message())
				assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
				assert.True(t, Held(err))
			}
		}
	}
	assert.NoError(t, CheckCopy(context.Background(), holds{}, "chat", Branched))
	err := CheckCopy(context.Background(), holds{err: errors.New("connection reset by peer")}, "chat", Branched)
	assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err))
	assert.Equal(t, unreadable, svcerr.ToConnect(err).Message())
}

// What cannot be read is refused, never called a hold, and its cause is not for
// the client.
func TestCheck_UnreadableIsNotHeld(t *testing.T) {
	t.Parallel()
	err := Check(context.Background(), holds{err: errors.New("connection reset by peer")}, "chat")
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err))
	_, hasReason := svcerr.ReasonOf(err)
	assert.False(t, hasReason)
	assert.Equal(t, unreadable, svcerr.ToConnect(err).Message())
	assert.True(t, Refused(err))
	assert.False(t, Held(err))
	assert.False(t, Ended(err))
	assert.False(t, Refused(errors.New("something else")))
}
