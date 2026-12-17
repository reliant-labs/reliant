// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// contacts saves n web contacts for orgA and returns their ids.
func (f *fixture) contacts(t *testing.T, names ...string) []string {
	t.Helper()
	var ids []string
	for _, n := range names {
		c, err := f.svc.UpsertContact(ctx(), person, UpsertContactInput{Name: n})
		require.NoError(t, err)
		ids = append(ids, c.Contact.ID)
	}
	return ids
}

func claimIn(runID string, ids ...string) ClaimWorkInput {
	return ClaimWorkInput{WorkflowKey: "teardown-outreach", SubjectKind: WorkSubjectContact, SubjectIDs: ids, RunID: runID}
}

func finishIn(runID string, results ...WorkResult) FinishWorkInput {
	return FinishWorkInput{WorkflowKey: "teardown-outreach", SubjectKind: WorkSubjectContact, RunID: runID, Results: results}
}

func skipReasons(res ClaimWorkResult) map[string]string {
	out := map[string]string{}
	for _, s := range res.Skipped {
		out[s.SubjectID] = s.Reason
	}
	return out
}

// A claim takes each eligible subject once across runs: another run's live
// claim is skipped, a retried claim by the same run is the same claim, and
// an unknown id is not_found.
func TestClaimWork(t *testing.T) {
	f := newFixture(t)
	ids := f.contacts(t, "Ann", "Bo", "Cy")

	res, err := f.svc.ClaimWork(ctx(), agent, ClaimWorkInput{WorkflowKey: "teardown-outreach", SubjectKind: WorkSubjectContact, SubjectIDs: append(ids, "nope"), RunID: "run-1", Max: 2})
	require.NoError(t, err)
	assert.Equal(t, ids[:2], res.Claimed)
	assert.Equal(t, map[string]string{ids[2]: WorkSkipOverMax, "nope": WorkSkipNotFound}, skipReasons(res))

	again, err := f.svc.ClaimWork(ctx(), agent, claimIn("run-1", ids[0]))
	require.NoError(t, err)
	assert.Equal(t, []string{ids[0]}, again.Claimed, "the same run's claim, asked again")
	assert.Equal(t, int32(1), f.store.work[workKey(orgA, "teardown-outreach", WorkSubjectContact, ids[0])].Attempts, "no second attempt")

	other, err := f.svc.ClaimWork(ctx(), agent, claimIn("run-2", ids...))
	require.NoError(t, err)
	assert.Equal(t, []string{ids[2]}, other.Claimed)
	assert.Equal(t, WorkSkipLeased, skipReasons(other)[ids[0]])

	// Another workflow's ledger is its own.
	fu, err := f.svc.ClaimWork(ctx(), agent, ClaimWorkInput{WorkflowKey: "rebuild-outreach", SubjectKind: WorkSubjectContact, SubjectIDs: ids, RunID: "run-3"})
	require.NoError(t, err)
	assert.Equal(t, ids, fu.Claimed)

	for name, in := range map[string]ClaimWorkInput{
		"no run":       {WorkflowKey: "teardown-outreach", SubjectKind: WorkSubjectContact, SubjectIDs: ids},
		"a bad key":    {WorkflowKey: "Teardown Outreach", SubjectKind: WorkSubjectContact, SubjectIDs: ids, RunID: "r"},
		"no subjects":  {WorkflowKey: "teardown-outreach", SubjectKind: WorkSubjectContact, RunID: "r"},
		"a bad kind":   {WorkflowKey: "teardown-outreach", SubjectKind: "x", SubjectIDs: ids, RunID: "r"},
		"twice":        {WorkflowKey: "teardown-outreach", SubjectKind: WorkSubjectContact, SubjectIDs: []string{ids[0], ids[0]}, RunID: "r"},
		"a long lease": {WorkflowKey: "teardown-outreach", SubjectKind: WorkSubjectContact, SubjectIDs: ids, RunID: "r", Lease: 8 * 24 * time.Hour},
	} {
		_, err := f.svc.ClaimWork(ctx(), agent, in)
		assert.Error(t, err, name)
	}
}

// DONE rests a subject for its retry delay and resets its count; three
// failures in a row block it, and only a person's reset lets it be claimed
// again. A run closes only what it holds.
func TestFinishWorkBlocksAfterMaxAttempts(t *testing.T) {
	f := newFixture(t)
	ids := f.contacts(t, "Ann", "Bo")
	ann, bo := ids[0], ids[1]

	_, err := f.svc.ClaimWork(ctx(), agent, claimIn("run-1", ann, bo))
	require.NoError(t, err)
	res, err := f.svc.FinishWork(ctx(), agent, finishIn("run-1",
		WorkResult{SubjectID: ann, Outcome: WorkOutcomeDone, RetryAfter: 60 * 24 * time.Hour},
		WorkResult{SubjectID: bo, Outcome: WorkOutcomeFailed, Error: "the run failed at verify"},
	))
	require.NoError(t, err)
	require.Len(t, res.Closed, 2)
	assert.Equal(t, WorkDone, res.Closed[0].State)
	assert.Equal(t, int32(0), res.Closed[0].Attempts)
	assert.Equal(t, WorkFailed, res.Closed[1].State)

	// Ann rests 60 days; Bo is claimed again at once.
	f.advance(24 * time.Hour)
	res2, err := f.svc.ClaimWork(ctx(), agent, claimIn("run-2", ann, bo))
	require.NoError(t, err)
	assert.Equal(t, []string{bo}, res2.Claimed)
	assert.Equal(t, WorkSkipNotEligible, skipReasons(res2)[ann])

	// A run that never closes its claim: the claim lapses, and the next
	// claim counts it (attempt 3).
	f.advance(DefaultWorkLease + time.Minute)
	res3, err := f.svc.ClaimWork(ctx(), agent, claimIn("run-3", bo))
	require.NoError(t, err)
	assert.Equal(t, []string{bo}, res3.Claimed)
	row := f.store.work[workKey(orgA, "teardown-outreach", WorkSubjectContact, bo)]
	assert.Equal(t, int32(3), row.Attempts)
	assert.Equal(t, workLapsedError, row.LastError)

	// run-2's late close is not its to make any more.
	late, err := f.svc.FinishWork(ctx(), agent, finishIn("run-2", WorkResult{SubjectID: bo, Outcome: WorkOutcomeDone}))
	require.NoError(t, err)
	assert.Equal(t, []string{bo}, late.NotClaimed)

	blocked, err := f.svc.FinishWork(ctx(), agent, finishIn("run-3", WorkResult{SubjectID: bo, Outcome: WorkOutcomeFailed, Error: "no public site"}))
	require.NoError(t, err)
	assert.Equal(t, WorkBlocked, blocked.Closed[0].State)

	f.advance(365 * 24 * time.Hour)
	res4, err := f.svc.ClaimWork(ctx(), agent, claimIn("run-4", bo))
	require.NoError(t, err)
	assert.Empty(t, res4.Claimed)
	assert.Equal(t, WorkSkipBlocked, skipReasons(res4)[bo])

	// The prospect shows it.
	c, err := f.svc.GetContact(ctx(), person, GetContactInput{ID: bo})
	require.NoError(t, err)
	require.Len(t, c.WorkAttempts, 1)
	assert.Equal(t, WorkBlocked, c.WorkAttempts[0].State)
	assert.Equal(t, "no public site", c.WorkAttempts[0].LastError)

	// Unblocking is a person's.
	reset := ResetWorkAttemptInput{WorkflowKey: "teardown-outreach", SubjectKind: WorkSubjectContact, SubjectID: bo}
	require.ErrorIs(t, f.svc.ResetWorkAttempt(ctx(), agent, reset), ErrPersonOnly)
	require.NoError(t, f.svc.ResetWorkAttempt(ctx(), person, reset))
	require.ErrorIs(t, f.svc.ResetWorkAttempt(ctx(), person, reset), ErrNotFound)
	res5, err := f.svc.ClaimWork(ctx(), agent, claimIn("run-5", bo))
	require.NoError(t, err)
	assert.Equal(t, []string{bo}, res5.Claimed)
}

// A lapsed claim at the attempt limit is blocked by the next claim.
func TestClaimWorkBlocksALapsedClaimAtTheLimit(t *testing.T) {
	f := newFixture(t)
	id := f.contacts(t, "Ann")[0]
	in := claimIn("run-1", id)
	in.MaxAttempts = 1
	_, err := f.svc.ClaimWork(ctx(), agent, in)
	require.NoError(t, err)
	f.advance(DefaultWorkLease + time.Minute)
	in.RunID = "run-2"
	res, err := f.svc.ClaimWork(ctx(), agent, in)
	require.NoError(t, err)
	assert.Empty(t, res.Claimed)
	assert.Equal(t, WorkSkipBlocked, skipReasons(res)[id])
	assert.Equal(t, string(WorkBlocked), f.store.work[workKey(orgA, "teardown-outreach", WorkSubjectContact, id)].State)
}

// Deleting a contact deletes its ledger rows.
func TestDeleteContactDeletesItsWorkAttempts(t *testing.T) {
	f := newFixture(t)
	id := f.contacts(t, "Ann")[0]
	_, err := f.svc.ClaimWork(ctx(), agent, claimIn("run-1", id))
	require.NoError(t, err)
	_, err = f.svc.DeleteContact(ctx(), person, DeleteContactInput{ID: id})
	require.NoError(t, err)
	assert.Empty(t, f.store.work)
}

func TestNormalizeSourceRef(t *testing.T) {
	for in, want := range map[string]string{
		"  apollo-123 ":                      "apollo-123",
		"https://Example.COM/Grants/":        "https://example.com/Grants",
		"HTTPS://example.com:443/a#frag":     "https://example.com/a",
		"http://example.com:8080/a/?x=1":     "http://example.com:8080/a?x=1",
		"https://user@example.com/":          "https://example.com",
		"web:acme.com:ann lee":               "web:acme.com:ann lee",
		"https://example.com/" + long(250):   "sha256:",
		"not a url https://example.com/path": "not a url https://example.com/path",
	} {
		got := NormalizeSourceRef(in)
		if want == "sha256:" {
			assert.Regexp(t, `^sha256:[0-9a-f]{64}$`, got)
			continue
		}
		assert.Equal(t, want, got, in)
	}
}

func long(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = 'a'
	}
	return string(b)
}

// A finder's gate: the refs the org holds, in either spelling, are dropped;
// the rest come back as given, once each, in order.
func TestFilterNewProspects(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.SaveProspects(ctx(), agent, SaveProspectsInput{Rows: []ProspectRow{
		{Contact: &ProspectContactInput{Name: "Grant A"}, Source: SourceWeb, SourceRef: "https://Example.com/grant-a/"},
		{Contact: &ProspectContactInput{Name: "Ann"}, Source: SourceApollo, SourceRef: "ap1"},
	}})
	require.NoError(t, err)
	fresh, err := f.svc.FilterNewProspects(ctx(), agent, FilterNewProspectsInput{Source: SourceWeb, Refs: []string{
		"https://example.com/grant-a", "https://example.com/grant-b", "", "https://example.com/grant-b", "ap1",
	}})
	require.NoError(t, err)
	assert.Equal(t, []string{"https://example.com/grant-b", "ap1"}, fresh, "ap1 is an Apollo key, not a web one")
	fresh, err = f.svc.FilterNewProspects(ctx(), agent, FilterNewProspectsInput{Source: SourceApollo, Refs: []string{"ap1", "ap2"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"ap2"}, fresh)
}

// The source key is unique: a batch row whose key another person holds is
// saved without it, rather than taking it; a direct upsert of a held key is
// AlreadyExists; a URL key is stored in one spelling, and found in another.
func TestProspectSourceKeyUnique(t *testing.T) {
	f := newFixture(t)
	res, err := f.svc.SaveProspects(ctx(), agent, SaveProspectsInput{Rows: []ProspectRow{
		{Contact: &ProspectContactInput{Name: "Ann", Email: "ann@acme.com"}, Source: SourceApollo, SourceRef: "ap1"},
		{Contact: &ProspectContactInput{Name: "Bo", Email: "bo@acme.com"}, Source: SourceApollo, SourceRef: "ap1"},
		{Contact: &ProspectContactInput{Name: "Grant"}, Source: SourceWeb, SourceRef: "https://Example.com/g/"},
	}})
	require.NoError(t, err)
	require.Len(t, res.Rows, 3)
	bo, err := f.svc.GetContact(ctx(), person, GetContactInput{ID: res.Rows[1].ContactID})
	require.NoError(t, err)
	assert.Equal(t, "", bo.SourceRef, "ap1 is Ann's")
	grant, err := f.svc.GetContact(ctx(), person, GetContactInput{ID: res.Rows[2].ContactID})
	require.NoError(t, err)
	assert.Equal(t, "https://example.com/g", grant.SourceRef)

	again, err := f.svc.SaveProspects(ctx(), agent, SaveProspectsInput{Rows: []ProspectRow{
		{Contact: &ProspectContactInput{Name: "Grant"}, Source: SourceWeb, SourceRef: "https://example.com/g#top"},
	}})
	require.NoError(t, err)
	assert.Equal(t, grant.ID, again.Rows[0].ContactID)
	assert.Equal(t, OutcomeUnchanged, again.Rows[0].Outcome)

	_, err = f.svc.UpsertContact(ctx(), person, UpsertContactInput{Name: "Cy", Source: SourceApollo, SourceRef: "ap1"})
	require.ErrorIs(t, err, ErrContactSourceRefExists)
}

// An item saved with an idempotency key the org holds comes back, and
// nothing is saved.
func TestCreateItemIdempotencyKey(t *testing.T) {
	f := newFixture(t)
	in := CreateItemInput{Format: FormatShortPost, Title: "Recap", BodyMD: "Hello.", IdempotencyKey: "event-follow-up:e1:recap"}
	first, err := f.svc.CreateItem(ctx(), agent, in)
	require.NoError(t, err)
	assert.False(t, first.Existing)
	assert.Equal(t, "event-follow-up:e1:recap", first.IdempotencyKey)
	in.Title = "Recap, retried"
	second, err := f.svc.CreateItem(ctx(), agent, in)
	require.NoError(t, err)
	assert.True(t, second.Existing)
	assert.Equal(t, first.ID, second.ID)
	assert.Equal(t, "Recap", second.Title)
	assert.Len(t, f.store.items, 1)

	in.IdempotencyKey = long(201)
	_, err = f.svc.CreateItem(ctx(), agent, in)
	require.Error(t, err)
}
