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

	// A duplicate from before the key was unique, as 20261217015845 marks it.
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

// Two admitted orgs over one Postgres: neither reaches the other's ledger,
// source keys or idempotency keys. org-b's calls name org-a's ids and keys
// and find nothing of org-a's; org-a's rows are untouched after each.
func TestPGStoreWorkLedgerTenantIsolation(t *testing.T) {
	env := storetest.New(t)
	svc := New(Deps{Store: NewStore(env.ORM), Gate: allowGate(orgA, orgB), Clock: &MockClock{NowFunc: func() time.Time { return t0 }}})
	personB := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}
	agentB := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorAgent, ChatID: "chat-b"}

	a, err := svc.UpsertContact(ctx(), person, UpsertContactInput{Name: "Ann", Source: SourceApollo, SourceRef: "ap1"})
	require.NoError(t, err)
	idA := a.Contact.ID
	claimA := ClaimWorkInput{WorkflowKey: "teardown-outreach", SubjectKind: WorkSubjectContact, SubjectIDs: []string{idA}, RunID: "run-a", MaxAttempts: 1}
	res, err := svc.ClaimWork(ctx(), agent, claimA)
	require.NoError(t, err)
	require.Equal(t, []string{idA}, res.Claimed)

	// A claim naming another org's subject skips it as not found.
	claimB := claimA
	claimB.RunID = "run-b"
	res, err = svc.ClaimWork(ctx(), agentB, claimB)
	require.NoError(t, err)
	assert.Empty(t, res.Claimed)
	assert.Equal(t, []WorkSkip{{SubjectID: idA, Reason: WorkSkipNotFound}}, res.Skipped)

	// Finishing or resetting another org's row touches nothing.
	fin, err := svc.FinishWork(ctx(), agentB, FinishWorkInput{WorkflowKey: "teardown-outreach", SubjectKind: WorkSubjectContact, RunID: "run-a", MaxAttempts: 1,
		Results: []WorkResult{{SubjectID: idA, Outcome: WorkOutcomeFailed, Error: "b says so"}}})
	require.NoError(t, err)
	assert.Empty(t, fin.Closed)
	assert.Equal(t, []string{idA}, fin.NotClaimed)
	reset := ResetWorkAttemptInput{WorkflowKey: "teardown-outreach", SubjectKind: WorkSubjectContact, SubjectID: idA}
	require.ErrorIs(t, svc.ResetWorkAttempt(ctx(), personB, reset), ErrNotFound)
	_, err = svc.GetContact(ctx(), personB, GetContactInput{ID: idA})
	require.ErrorIs(t, err, ErrNotFound, "org-b cannot read org-a's contact or its ledger")
	got, err := svc.GetContact(ctx(), person, GetContactInput{ID: idA})
	require.NoError(t, err)
	require.Len(t, got.WorkAttempts, 1)
	assert.Equal(t, WorkClaimed, got.WorkAttempts[0].State, "org-a's claim stands")
	assert.Equal(t, "run-a", got.WorkAttempts[0].LastRunID)

	// An org the gate does not admit reaches nothing, as if GTM were absent.
	outsider := Actor{UserID: "u-c", OrgID: "org-c", Kind: ActorPerson}
	require.ErrorIs(t, svc.ResetWorkAttempt(ctx(), outsider, reset), ErrNotFound)
	_, err = svc.ClaimWork(ctx(), Actor{UserID: "u-c", OrgID: "org-c", Kind: ActorAgent, ChatID: "chat-c"}, claimA)
	require.ErrorIs(t, err, ErrNotFound)

	// Only a person resets, and only in its own org.
	require.ErrorIs(t, svc.ResetWorkAttempt(ctx(), agent, reset), ErrPersonOnly)
	require.NoError(t, svc.ResetWorkAttempt(ctx(), person, reset))

	// The same source key is each org's own.
	fresh, err := svc.FilterNewProspects(ctx(), agentB, FilterNewProspectsInput{Source: SourceApollo, Refs: []string{"ap1"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"ap1"}, fresh, "org-a holding ap1 does not hide it from org-b")
	b, err := svc.UpsertContact(ctx(), personB, UpsertContactInput{Name: "Ann at B", Source: SourceApollo, SourceRef: "ap1"})
	require.NoError(t, err)
	assert.NotEqual(t, idA, b.Contact.ID)

	// The same idempotency key is each org's own item.
	item := CreateItemInput{Format: FormatShortPost, Title: "Recap", IdempotencyKey: "k1"}
	itemA, err := svc.CreateItem(ctx(), agent, item)
	require.NoError(t, err)
	itemB, err := svc.CreateItem(ctx(), agentB, item)
	require.NoError(t, err)
	assert.False(t, itemB.Existing, "org-a's key is not org-b's item")
	assert.NotEqual(t, itemA.ID, itemB.ID)
	again, err := svc.CreateItem(ctx(), agentB, item)
	require.NoError(t, err)
	assert.True(t, again.Existing)
	assert.Equal(t, itemB.ID, again.ID)
}
