// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
)

// sourceStore is a run row's workflow source, and a store whose writes can
// be made to fail.
type sourceStore struct {
	*MockWorkflowStatusStore
	row      *db.RunWorkflowSource
	failFrom int // writes numbered from this one (1-based) fail; 0: none fail
	writes   int
	readErr  error
}

func (s *sourceStore) RecordRunWorkflowSource(_ context.Context, _ string, src db.RunWorkflowSource) (bool, error) {
	s.writes++
	if s.failFrom > 0 && s.writes >= s.failFrom {
		return false, errors.New("store down")
	}
	s.row = &src
	return true, nil
}

func (s *sourceStore) GetRunWorkflowSource(context.Context, string) (*db.RunWorkflowSource, error) {
	return s.row, s.readErr
}

// A run's source is recorded best-effort, except that an approved closure
// digest must not outlive the definitions it was computed from: when the
// write that replaces it fails, the digest is cleared, and when that cannot
// be done either, the activity fails so it retries.
func TestWorkflowStatus_RecordWorkflowSourceNeverLeavesAStaleDigest(t *testing.T) {
	t.Parallel()
	input := func(digest string) WorkflowStatusInput {
		return WorkflowStatusInput{WorkflowID: "run", Status: "started", WorkflowSource: &db.RunWorkflowSource{
			CatalogPin: "pin2", Root: db.RunRootDefinition{Ref: "release", Source: "user", ClosureDigest: digest},
		}}
	}
	old := func() *db.RunWorkflowSource {
		return &db.RunWorkflowSource{CatalogPin: "pin1", Root: db.RunRootDefinition{Ref: "release", Source: "user", ClosureDigest: "wfc1:old"}}
	}
	record := func(s *sourceStore, in WorkflowStatusInput) error {
		return (&WorkflowStatusActivity{repo: s}).recordWorkflowSource(context.Background(), in)
	}

	t.Run("healthy store replaces it", func(t *testing.T) {
		s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, row: old()}
		require.NoError(t, record(s, input("wfc1:new")))
		assert.Equal(t, "wfc1:new", s.row.Root.ClosureDigest)
	})

	t.Run("failed write of a different digest clears the old one", func(t *testing.T) {
		// The first write fails, the clearing write succeeds.
		s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, row: old()}
		s.failFrom = 1
		failOnce := &onceFailing{sourceStore: s}
		require.NoError(t, (&WorkflowStatusActivity{repo: failOnce}).recordWorkflowSource(context.Background(), input("wfc1:new")))
		assert.Empty(t, s.row.Root.ClosureDigest, "the stale digest is gone")
		assert.Equal(t, "pin2", s.row.CatalogPin)
	})

	t.Run("failed write of an empty digest clears the old one", func(t *testing.T) {
		s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, row: old()}
		failOnce := &onceFailing{sourceStore: s}
		require.NoError(t, (&WorkflowStatusActivity{repo: failOnce}).recordWorkflowSource(context.Background(), input("")))
		assert.Empty(t, s.row.Root.ClosureDigest)
	})

	t.Run("a store that cannot even clear fails the activity", func(t *testing.T) {
		s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, row: old(), failFrom: 1}
		err := record(s, input("wfc1:new"))
		require.Error(t, err)
		assert.Equal(t, "wfc1:old", s.row.Root.ClosureDigest, "nothing was written, so the activity must retry")
	})

	t.Run("an unreadable row fails the activity", func(t *testing.T) {
		s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, row: old(), failFrom: 1, readErr: errors.New("read down")}
		require.Error(t, record(s, input("wfc1:new")))
	})

	t.Run("failed write that changes nothing is let through", func(t *testing.T) {
		same := func(s *sourceStore) { s.row = old() }
		for name, digest := range map[string]string{"same digest": "wfc1:old"} {
			s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, failFrom: 1}
			same(s)
			require.NoError(t, record(s, input(digest)), name)
		}
		// No digest on the row: nothing to go stale.
		s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, failFrom: 1}
		require.NoError(t, record(s, input("wfc1:new")))
		s = &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, failFrom: 1, row: &db.RunWorkflowSource{Root: db.RunRootDefinition{Ref: "release"}}}
		require.NoError(t, record(s, input("wfc1:new")))
	})
}

// onceFailing fails the first write only.
type onceFailing struct{ *sourceStore }

func (o *onceFailing) RecordRunWorkflowSource(ctx context.Context, id string, src db.RunWorkflowSource) (bool, error) {
	o.writes++
	if o.writes == 1 {
		return false, errors.New("store down")
	}
	o.row = &src
	return true, nil
}
