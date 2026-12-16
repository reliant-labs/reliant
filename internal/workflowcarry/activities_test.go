// Copyright (c) 2026 Reliant Labs

package workflowcarry

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type memStore struct {
	cur     Stored
	records []RunRecord
}

func (m *memStore) Get(context.Context, string) (Stored, error) { return m.cur, nil }

func (m *memStore) Save(_ context.Context, _, runID string, c Stored, expected int64) (int64, error) {
	if m.cur.Revision != expected {
		return 0, ErrConflict
	}
	c.Revision = expected + 1
	c.RunID = runID
	m.cur = c
	return c.Revision, nil
}

func (m *memStore) Record(_ context.Context, r RunRecord) error {
	m.records = append(m.records, r)
	return nil
}

// A run reads nothing from a carry saved under another carry_version, or
// reset; it still reads the revision it must save against.
func TestSnapshotOf(t *testing.T) {
	at := time.Date(2026, 12, 14, 13, 0, 0, 0, time.UTC)
	cur := Stored{Value: map[string]any{"n": 1}, Revision: 4, CarryVersion: "v1", RunID: "r1", RunStatus: "completed", FinishedAt: &at}
	got := SnapshotOf(cur, "v1")
	assert.True(t, got.Present)
	assert.Equal(t, int64(4), got.Revision)
	assert.Equal(t, "r1", got.RunID)
	other := SnapshotOf(cur, "v2")
	assert.False(t, other.Present)
	assert.Equal(t, int64(4), other.Revision)
	cur.RunID = ""
	assert.False(t, SnapshotOf(cur, "v1").Present, "a reset")
	assert.False(t, SnapshotOf(Stored{}, "").Present)
}

// A save compares and sets; a stale one is a conflict, a failed template
// or a carry over the caps is an error; each is recorded, none fails.
func TestSave(t *testing.T) {
	st := &memStore{}
	a := New(Deps{Store: st})
	in := SaveInput{TriggerID: "t1", RunID: "r1", Status: "completed", Carry: map[string]any{"n": 1}}
	res, err := a.Save(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, SaveResult{Outcome: OutcomeSaved, Revision: 1}, res)

	res, err = a.Save(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, OutcomeConflict, res.Outcome)

	in.ExpectedRevision, in.EvalError = 1, "carry.n did not evaluate: no such key"
	res, err = a.Save(context.Background(), in)
	require.NoError(t, err)
	assert.Equal(t, OutcomeError, res.Outcome)
	assert.Contains(t, res.Note, "no such key")
	assert.Equal(t, int64(1), st.cur.Revision, "the stored carry is kept")

	in.EvalError = ""
	in.Carry = map[string]any{"big": strings.Repeat("x", MaxBytes)}
	res, _ = a.Save(context.Background(), in)
	assert.Equal(t, OutcomeError, res.Outcome)
	assert.Contains(t, res.Note, "bytes of JSON")
	in.Carry = map[string]any{}
	for i := 0; i <= MaxKeys; i++ {
		in.Carry[strings.Repeat("k", i+1)] = i
	}
	res, _ = a.Save(context.Background(), in)
	assert.Contains(t, res.Note, "keys, at most 50")
	require.Len(t, st.records, 5)
	assert.Nil(t, st.records[2].CarryOut, "an error records no carry out")
}

// A worker built without the carry's Store fails each activity with
// ErrNoStore rather than panicking.
func TestActivitiesWithoutAStore(t *testing.T) {
	svc := New(Deps{})
	_, err := svc.Snapshot(context.Background(), SnapshotInput{TriggerID: "t1"})
	require.ErrorIs(t, err, ErrNoStore)
	_, err = svc.Save(context.Background(), SaveInput{TriggerID: "t1", RunID: "r1"})
	require.ErrorIs(t, err, ErrNoStore)
}
