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

// A trigger whose poller resumes from the present (Gmail's) forgets its
// cursor in the poll its pause asks for, so its resume takes a fresh baseline:
// what arrived while it was paused never fires, and what arrives after does.
func TestPollOfAPausedTriggerForgetsItsCursorSoItsResumeStartsFromThePresent(t *testing.T) {
	repo, trigger, poller, _, p := newPollEnv(t)
	p.pollers = fakePollers{"feed": mailboxPoller{poller}}
	ctx := context.Background()
	_, err := p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)

	repo.triggers[trigger.ID].Enabled = false
	out, err := p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)
	assert.True(t, out.Skipped)
	reg, err := repo.GetTriggerRegistration(ctx, trigger.ID)
	require.NoError(t, err)
	assert.Empty(t, reg.Cursor, "the paused trigger forgot its place")
	assert.Equal(t, "conn-1", reg.RegistrationID)
	poller.add(PollItem{ID: "while-paused", Type: "item.created"})

	repo.triggers[trigger.ID].Enabled = true
	out, err = p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)
	assert.True(t, out.Baseline, "the resume starts from the present")
	poller.add(PollItem{ID: "after-resume", Type: "item.created"})
	_, err = p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)
	events := repo.eventsFor(trigger.ID)
	require.Len(t, events, 1)
	assert.Equal(t, trigger.ID+":after-resume", events[0].DedupeKey)
}

// A poller that does not resume from the present (reliant_cloud's) keeps its
// cursor through a pause: what arrived meanwhile fires on resume.
func TestPollOfAPausedTriggerKeepsACursorItResumesFrom(t *testing.T) {
	repo, trigger, poller, _, p := newPollEnv(t)
	ctx := context.Background()
	_, err := p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)

	repo.triggers[trigger.ID].Enabled = false
	out, err := p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)
	assert.True(t, out.Skipped)
	poller.add(PollItem{ID: "alert-while-paused", Type: "item.created"})

	repo.triggers[trigger.ID].Enabled = true
	out, err = p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)
	assert.False(t, out.Baseline)
	assert.Equal(t, 1, out.Accepted, "no alert is dropped by a pause")
}

// resumedOnReread is a repository whose trigger is resumed between the
// paused poll's first read and its re-read.
type resumedOnReread struct {
	*pollRepo
	reads int
}

func (r *resumedOnReread) GetTrigger(ctx context.Context, id string) (*core.Trigger, error) {
	r.reads++
	if r.reads == 2 {
		r.triggers[id].Enabled = true
	}
	return r.pollRepo.GetTrigger(ctx, id)
}

// A trigger resumed while its paused poll forgot the cursor may have had its
// resume's Sync read the old cursor and ask for no baseline. The paused poll
// then takes the baseline itself, so the trigger is never left without one
// until its next interval.
func TestPollOfAPausedTriggerResumedMeanwhileTakesTheBaseline(t *testing.T) {
	repo, trigger, poller, starter, p := newPollEnv(t)
	ctx := context.Background()
	p.pollers = fakePollers{"feed": mailboxPoller{poller}}
	_, err := p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)
	poller.add(PollItem{ID: "while-paused", Type: "item.created"})

	repo.triggers[trigger.ID].Enabled = false
	resuming := &resumedOnReread{pollRepo: repo}
	p = NewTriggerPoller(resuming, fakePollers{"feed": mailboxPoller{poller}}, NewIntake(resuming, starter, ""), &fakeCreds{cred: fakeCred{id: "conn-1"}})
	out, err := p.Poll(ctx, PollInput{TriggerID: trigger.ID})
	require.NoError(t, err)
	assert.True(t, out.Baseline)
	reg, err := repo.GetTriggerRegistration(ctx, trigger.ID)
	require.NoError(t, err)
	assert.Equal(t, "1", reg.Cursor)
	assert.Empty(t, repo.eventsFor(trigger.ID))
}
