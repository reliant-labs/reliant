// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// moveToConn2 points the poll env's trigger at a second connection of the
// same owner.
func moveToConn2(repo *pollRepo, trigger *core.Trigger) {
	repo.accounts["conn-2"] = &core.Connection{ID: "conn-2", UserID: trigger.UserID, IntegrationID: "feed", Status: core.ConnectionStatusActive}
	conn := "conn-2"
	repo.triggers[trigger.ID].ConnectionID = &conn
}

// A per-connection cursor is a position in one account: a trigger moved to
// another connection takes a fresh baseline there and fires nothing for what
// that account already held, then fires what arrives after.
func TestPollOfATriggerMovedToAnotherMailboxStartsFromABaselineThere(t *testing.T) {
	repo, trigger, poller, _, p := newPollEnv(t)
	p.pollers = fakePollers{"feed": mailboxPoller{poller}}
	ctx := context.Background()
	out, err := p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)
	require.True(t, out.Baseline)
	reg, err := repo.GetTriggerRegistration(ctx, trigger.ID)
	require.NoError(t, err)
	assert.Equal(t, "conn-1", reg.RegistrationID, "the cursor records the connection it was taken through")

	moveToConn2(repo, trigger)
	poller.add(PollItem{ID: "already-there", Type: "item.created"})
	out, err = p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)
	assert.True(t, out.Baseline, "the old mailbox's position means nothing in the new one")
	assert.Zero(t, out.Accepted)
	assert.Equal(t, "", poller.last.Cursor, "the poller was asked for a baseline")
	reg, err = repo.GetTriggerRegistration(ctx, trigger.ID)
	require.NoError(t, err)
	assert.Equal(t, "conn-2", reg.RegistrationID)
	assert.Equal(t, "1", reg.Cursor)

	poller.add(PollItem{ID: "new", Type: "item.created"})
	out, err = p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)
	assert.Equal(t, 1, out.Accepted)
	events := repo.eventsFor(trigger.ID)
	require.Len(t, events, 1)
	assert.Equal(t, trigger.ID+":new", events[0].DedupeKey)
}

// A poller that does not declare its cursor per connection (reliant_cloud's
// is a position in each project's feed) keeps it across a move: nothing that
// arrived in between is dropped.
func TestPollKeepsACursorThatIsNotPerConnectionWhenTheConnectionChanges(t *testing.T) {
	repo, trigger, poller, _, p := newPollEnv(t)
	ctx := context.Background()
	_, err := p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)

	moveToConn2(repo, trigger)
	poller.add(PollItem{ID: "alert", Type: "item.created"})
	out, err := p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)
	assert.False(t, out.Baseline)
	assert.Equal(t, 1, out.Accepted, "the alert between the two polls still fires")
	reg, err := repo.GetTriggerRegistration(ctx, trigger.ID)
	require.NoError(t, err)
	assert.Equal(t, "conn-2", reg.RegistrationID)
}

// Every registration stored before this release names no connection. On
// upgrade it is resumed from its cursor, not reset, and adopts the
// connection it is polled through.
func TestPollResumesACursorStoredBeforeItsConnectionWasRecorded(t *testing.T) {
	repo, trigger, poller, _, p := newPollEnv(t)
	p.pollers = fakePollers{"feed": mailboxPoller{poller}}
	ctx := context.Background()
	poller.add(PollItem{ID: "seen", Type: "item.created"})
	poller.add(PollItem{ID: "since-last-poll", Type: "item.created"})
	repo.regs[trigger.ID] = &core.TriggerRegistration{TriggerID: trigger.ID, Provider: "feed", Cursor: "1", Status: core.TriggerRegistrationActive}

	out, err := p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)
	assert.False(t, out.Baseline, "an upgrade must not re-baseline a live trigger")
	assert.Equal(t, 1, out.Accepted)
	assert.Equal(t, "1", poller.last.Cursor)
	reg, err := repo.GetTriggerRegistration(ctx, trigger.ID)
	require.NoError(t, err)
	assert.Equal(t, "conn-1", reg.RegistrationID)
	assert.Equal(t, "2", reg.Cursor)
}

// A connection that is reconnected keeps its id, so its trigger resumes from
// its cursor: mail that arrived while it needed reconnecting fires.
func TestPollResumesFromItsCursorAfterTheSameConnectionIsReconnected(t *testing.T) {
	repo, trigger, poller, _, p := newPollEnv(t)
	p.pollers = fakePollers{"feed": mailboxPoller{poller}}
	ctx := context.Background()
	_, err := p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)

	repo.accounts["conn-1"].Status = core.ConnectionStatusNeedsReauth
	out, err := p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)
	require.True(t, out.Skipped)
	poller.add(PollItem{ID: "while-disconnected", Type: "item.created"})

	repo.accounts["conn-1"].Status = core.ConnectionStatusActive
	out, err = p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)
	assert.False(t, out.Baseline)
	assert.Equal(t, 1, out.Accepted)
}
