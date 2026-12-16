// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// The work ledger over a migrated Postgres: a claim, a close, the block at
// the attempt limit, the prospect's view of it, a person's reset, and a
// contact's delete taking its rows.
func TestPGStoreWorkLedger(t *testing.T) {
	now := t0
	svc := New(Deps{Store: NewStore(storetest.New(t).ORM), Gate: allowGate(orgA), Clock: &MockClock{NowFunc: func() time.Time { return now }}})
	c, err := svc.UpsertContact(ctx(), person, UpsertContactInput{Name: "Ann"})
	require.NoError(t, err)
	id := c.Contact.ID
	in := ClaimWorkInput{WorkflowKey: "teardown-outreach", SubjectKind: WorkSubjectContact, SubjectIDs: []string{id, "nope"}, RunID: "run-1", MaxAttempts: 1}

	res, err := svc.ClaimWork(ctx(), agent, in)
	require.NoError(t, err)
	assert.Equal(t, []string{id}, res.Claimed)
	in.RunID = "run-2"
	res, err = svc.ClaimWork(ctx(), agent, in)
	require.NoError(t, err)
	assert.Empty(t, res.Claimed, "run-1 holds it")

	fin, err := svc.FinishWork(ctx(), agent, FinishWorkInput{WorkflowKey: "teardown-outreach", SubjectKind: WorkSubjectContact, RunID: "run-1", MaxAttempts: 1,
		Results: []WorkResult{{SubjectID: id, Outcome: WorkOutcomeFailed, Error: "no public site"}}})
	require.NoError(t, err)
	require.Len(t, fin.Closed, 1)
	assert.Equal(t, WorkBlocked, fin.Closed[0].State)

	got, err := svc.GetContact(ctx(), person, GetContactInput{ID: id})
	require.NoError(t, err)
	require.Len(t, got.WorkAttempts, 1)
	assert.Equal(t, WorkBlocked, got.WorkAttempts[0].State)
	assert.Equal(t, int32(1), got.WorkAttempts[0].Attempts)

	reset := ResetWorkAttemptInput{WorkflowKey: "teardown-outreach", SubjectKind: WorkSubjectContact, SubjectID: id}
	require.NoError(t, svc.ResetWorkAttempt(ctx(), person, reset))
	require.ErrorIs(t, svc.ResetWorkAttempt(ctx(), person, reset), ErrNotFound)

	now = now.Add(time.Hour)
	in.RunID = "run-3"
	res, err = svc.ClaimWork(ctx(), agent, in)
	require.NoError(t, err)
	assert.Equal(t, []string{id}, res.Claimed)
	_, err = svc.DeleteContact(ctx(), person, DeleteContactInput{ID: id})
	require.NoError(t, err)
	reset.SubjectID = id
	require.ErrorIs(t, svc.ResetWorkAttempt(ctx(), person, reset), ErrNotFound, "the delete took its rows")
}

// The unique source key over Postgres: a second contact with a held key is
// AlreadyExists, a duplicate marked before the key became unique stays out
// of it, and a finder's gate sees both.
func TestPGStoreContactSourceKey(t *testing.T) {
	env := storetest.New(t)
	st := NewStore(env.ORM)
	svc := New(Deps{Store: st, Gate: allowGate(orgA)})
	first, err := svc.UpsertContact(ctx(), person, UpsertContactInput{Name: "Ann", Source: SourceApollo, SourceRef: "ap1"})
	require.NoError(t, err)
	_, err = svc.UpsertContact(ctx(), person, UpsertContactInput{Name: "Bo", Source: SourceApollo, SourceRef: "ap1"})
	require.ErrorIs(t, err, ErrContactSourceRefExists)

	// A duplicate from before the key was unique, as 20261216023301 marks it.
	_, err = env.SQL.ExecContext(context.Background(), `INSERT INTO gtm_contacts (id, org_id, name, source, source_ref, created_by, updated_by, source_ref_duplicate_of)
		VALUES ('dup-1', $1, 'Ann again', 'GTM_PROSPECT_SOURCE_APOLLO', 'ap1', 'u', 'u', $2)`, orgA, first.Contact.ID)
	require.NoError(t, err)
	dup, err := svc.GetContact(ctx(), person, GetContactInput{ID: "dup-1"})
	require.NoError(t, err)
	assert.Equal(t, first.Contact.ID, dup.SourceRefDuplicateOf)

	fresh, err := svc.FilterNewProspects(ctx(), agent, FilterNewProspectsInput{Source: SourceApollo, Refs: []string{"ap1", "ap2"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"ap2"}, fresh)

	// An idempotency key is the org's once.
	item := CreateItemInput{Format: FormatShortPost, Title: "Recap", IdempotencyKey: "k1"}
	a, err := svc.CreateItem(ctx(), agent, item)
	require.NoError(t, err)
	b, err := svc.CreateItem(ctx(), agent, item)
	require.NoError(t, err)
	assert.True(t, b.Existing)
	assert.Equal(t, a.ID, b.ID)
}
