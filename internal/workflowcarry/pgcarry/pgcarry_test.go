// Copyright (c) 2026 Reliant Labs

package pgcarry_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/workflowcarry"
	"github.com/reliant-labs/reliant/internal/workflowcarry/pgcarry"
)

// A save and the record of its success commit together: a record that cannot
// be written leaves the carry as it was, and a retry of a committed save
// finds its run's record.
func TestSaveAndRecordIsOneTransaction(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO triggers (id, user_id, project_id, name, kind, workflow) VALUES ('t1', '` + storetest.SeedUserID + `', '` + storetest.SeedProjectID + `', 'weekly', 'schedule', 'wf')`,
		`INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active) VALUES ('c1','c1','` + storetest.SeedProjectID + `','` + storetest.SeedUserID + `',now(),now(),now())`,
		`INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at) VALUES ('run-1','c1','wf','run-1',now()), ('run-2','c1','wf','run-2',now())`,
	} {
		_, err := env.SQL.ExecContext(ctx, q)
		require.NoError(t, err, q)
	}
	st := pgcarry.New(pgcarry.Deps{DB: env.ORM})
	carry := workflowcarry.Stored{Value: map[string]any{"n": 1}, RunStatus: "completed"}

	// The record breaks a CHECK (a note over 1000 characters): nothing is saved.
	bad := workflowcarry.RunRecord{RunID: "run-1", TriggerID: "t1", Outcome: workflowcarry.OutcomeSaved, Note: strings.Repeat("x", 1001)}
	_, err := st.SaveAndRecord(ctx, "t1", "run-1", carry, 0, bad)
	require.Error(t, err)
	cur, err := st.Get(ctx, "t1")
	require.NoError(t, err)
	assert.Zero(t, cur.Revision, "the carry was not saved without its record")
	_, found, err := st.GetRecord(ctx, "run-1")
	require.NoError(t, err)
	assert.False(t, found)

	// Together: the carry at revision 1 and the run's record of it.
	good := workflowcarry.RunRecord{RunID: "run-1", TriggerID: "t1", Outcome: workflowcarry.OutcomeSaved, CarryOut: carry.Value}
	rev, err := st.SaveAndRecord(ctx, "t1", "run-1", carry, 0, good)
	require.NoError(t, err)
	assert.Equal(t, int64(1), rev)
	rec, found, err := st.GetRecord(ctx, "run-1")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, workflowcarry.OutcomeSaved, rec.Outcome)
	assert.Equal(t, int64(1), rec.RevisionOut)

	// The activity retried: the run's record answers, nothing is written.
	a := workflowcarry.New(workflowcarry.Deps{Store: st})
	in := workflowcarry.SaveInput{TriggerID: "t1", RunID: "run-1", Status: "completed", Carry: carry.Value}
	res, err := a.Save(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, workflowcarry.SaveResult{Outcome: workflowcarry.OutcomeSaved, Revision: 1}, res)
	cur, err = st.Get(ctx, "t1")
	require.NoError(t, err)
	assert.Equal(t, int64(1), cur.Revision)

	// Another run that read revision 0 conflicts, and its record says so.
	in.RunID = "run-2"
	res, err = a.Save(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, workflowcarry.OutcomeConflict, res.Outcome)
	rec, found, err = st.GetRecord(ctx, "run-2")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, workflowcarry.OutcomeConflict, rec.Outcome)
}
