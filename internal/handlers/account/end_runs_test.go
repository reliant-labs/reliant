// Copyright (c) 2026 Reliant Labs
package account

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/pkg/config"
)

// accountRuns are an account's open runs: a run stays open until it is
// terminated.
type accountRuns struct {
	mu   sync.Mutex
	open []string
	// startsLate opens once the first run was ended.
	startsLate string
	// fail and hang are the runs whose terminate fails, or never answers.
	fail, hang map[string]bool
	listErr    error
	ended      []string
	now, most  int
}

func (r *accountRuns) OpenHistoricalForDelete(context.Context, []string) ([]string, error) {
	return nil, nil
}

func (r *accountRuns) ListOpenAccountRuns(context.Context, string) ([]core.OpenRun, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []core.OpenRun
	for _, id := range r.open {
		out = append(out, core.OpenRun{ChatID: "chat-of-" + id, WorkflowID: id})
	}
	return out, r.listErr
}

func (r *accountRuns) TerminateForDelete(ctx context.Context, id string) error {
	r.mu.Lock()
	r.now++
	r.most = max(r.most, r.now)
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.now--
		r.mu.Unlock()
	}()
	if r.hang[id] {
		<-ctx.Done()
		return ctx.Err()
	}
	time.Sleep(time.Millisecond)
	if r.fail[id] {
		return errors.New("test: Temporal is unavailable")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ended = append(r.ended, id)
	r.open = slices.DeleteFunc(r.open, func(open string) bool { return open == id })
	if r.startsLate != "" {
		r.open, r.startsLate = append(r.open, r.startsLate), ""
	}
	return nil
}

func newServiceWithRuns(t *testing.T, runs *accountRuns, purger Purger, cp ControlPlane) *Service {
	t.Helper()
	return NewTestAccount(t, WithAccountDeps(Deps{
		Logger: testkit.Logger(t), Config: config.Defaults(),
		Purger: purger, OpenRuns: runs, Runs: runs, ControlPlane: cp,
	}))
}

func deleteWithRuns(t *testing.T, runs *accountRuns, purger Purger, cp ControlPlane) error {
	t.Helper()
	_, err := newServiceWithRuns(t, runs, purger, cp).
		DeleteAccount(accountAuthedCtx("u-runs", "owner@example.com"), deleteReq("owner@example.com"))
	return err
}

// platformCall is a control plane that notes which runs were still open when it
// was told to delete the account, and lets one start while it does.
type platformCall struct {
	stubControlPlane
	runs        *accountRuns
	open        []string
	startsLater string
}

func (p *platformCall) DeleteCurrentUserAccount(ctx context.Context, jwt string) (*controlplane.AccountDeletionResult, error) {
	p.open = slices.Clone(p.runs.open)
	if p.startsLater != "" {
		p.runs.open = append(p.runs.open, p.startsLater)
	}
	return p.stubControlPlane.DeleteCurrentUserAccount(ctx, jwt)
}

// The runs end before the platform account goes, and those that start until
// then end before their rows do.
func TestDeleteAccount_EndsTheRunsThenThePlatformAccountThenTheData(t *testing.T) {
	runs := &accountRuns{open: []string{"run-1", "run-2"}, startsLate: "run-late"}
	cp := &platformCall{runs: runs, startsLater: "run-later"}
	var openAtPurge []string
	purger := &scriptedPurger{cancel: func() { openAtPurge = slices.Clone(runs.open) }}

	require.NoError(t, deleteWithRuns(t, runs, purger, cp))

	assert.Equal(t, 1, cp.calls)
	assert.Empty(t, cp.open)
	assert.Len(t, purger.calls, 1)
	assert.Empty(t, openAtPurge)
	assert.ElementsMatch(t, []string{"run-1", "run-2", "run-late", "run-later"}, runs.ended)
}

// So do the runs of an account with no platform account, or none any more.
func TestDeleteAccount_EndsTheRunsWithoutAPlatformAccount(t *testing.T) {
	for name, cp := range map[string]ControlPlane{
		"it was deleted already":    &stubControlPlane{quoteErr: deletedAccountRefusal(true)},
		"there is no control plane": nil,
	} {
		t.Run(name, func(t *testing.T) {
			runs := &accountRuns{open: []string{"run-1"}}
			var openAtPurge []string
			purger := &scriptedPurger{cancel: func() { openAtPurge = slices.Clone(runs.open) }}

			require.NoError(t, deleteWithRuns(t, runs, purger, cp))

			assert.Equal(t, []string{"run-1"}, runs.ended)
			assert.Len(t, purger.calls, 1)
			assert.Empty(t, openAtPurge)
		})
	}
}

// A deletion the control plane would refuse, or does not answer for, leaves the
// runs working.
func TestDeleteAccount_ARefusalStopsNoRun(t *testing.T) {
	for name, cp := range map[string]*stubControlPlane{
		"a paid subscription":      {blockers: []controlplane.AccountDeletionBlocker{{Detail: "cancel your subscription first"}}},
		"the call failed":          {quoteErr: errors.New("control plane unreachable")},
		"a deletion not confirmed": {quoteErr: deletedAccountRefusal(false)},
	} {
		t.Run(name, func(t *testing.T) {
			runs, purger := &accountRuns{open: []string{"run-1"}}, &scriptedPurger{}

			require.Error(t, deleteWithRuns(t, runs, purger, cp))

			assert.Empty(t, runs.ended)
			assert.Zero(t, cp.calls)
			assert.Empty(t, purger.calls)
		})
	}
}

// Once the runs have ended, a platform deletion that fails says so.
func TestDeleteAccount_AFailedPlatformDeletionSaysTheRunsWereStopped(t *testing.T) {
	for name, cp := range map[string]*stubControlPlane{
		"the call failed":      {err: errors.New("control plane unreachable")},
		"the refund is open":   {err: connect.NewError(connect.CodeUnavailable, errors.New("refund outcome unknown"))},
		"it refuses after all": {blockers: []controlplane.AccountDeletionBlocker{{Detail: "Cancel it first."}}, lateBlockers: true},
	} {
		t.Run(name, func(t *testing.T) {
			purger := &scriptedPurger{}

			err := deleteWithRuns(t, &accountRuns{open: []string{"run-1"}}, purger, cp)

			require.ErrorContains(t, err, "uns in progress may have been stopped")
			assert.Equal(t, 1, cp.calls)
			assert.Empty(t, purger.calls)
		})
	}
}

// While one run is not known to have ended, nothing is deleted, the platform
// account included. The others are ended all the same, and trying again
// finishes the deletion.
func TestDeleteAccount_ARunThatDoesNotEndKeepsTheAccountUntilARetry(t *testing.T) {
	runs := &accountRuns{open: []string{"run-1", "run-stuck", "run-2"}, fail: map[string]bool{"run-stuck": true}}
	purger, cp := &scriptedPurger{}, &stubControlPlane{}

	err := deleteWithRuns(t, runs, purger, cp)

	require.ErrorContains(t, err, "nothing was deleted, but runs in progress may have been stopped, please try again")
	assert.NotContains(t, err.Error(), "Temporal")
	assert.Zero(t, cp.calls)
	assert.Empty(t, purger.calls)
	assert.ElementsMatch(t, []string{"run-1", "run-2"}, runs.ended)

	runs.fail = nil
	require.NoError(t, deleteWithRuns(t, runs, purger, cp))
	assert.ElementsMatch(t, []string{"run-1", "run-2", "run-stuck"}, runs.ended)
	assert.Equal(t, 1, cp.calls)
	assert.Len(t, purger.calls, 1)
}

// With the platform account gone, a run that does not end no longer keeps the
// data.
func TestDeleteAccount_ALateRunThatDoesNotEndDoesNotKeepTheData(t *testing.T) {
	runs := &accountRuns{fail: map[string]bool{"run-later": true}}
	purger := &scriptedPurger{}

	require.NoError(t, deleteWithRuns(t, runs, purger, &platformCall{runs: runs, startsLater: "run-later"}))

	assert.Len(t, purger.calls, 1)
}

// The platform deletion starts only while it and the purge still fit.
func TestDeleteAccount_StartsNoPlatformDeletionItMayNotFinish(t *testing.T) {
	const budget = 14 * time.Second
	for name, tc := range map[string]struct {
		previewTakes time.Duration
		deleted      int
	}{
		"just enough time left": {budget - platformDeletionReserve, 1},
		"too little left":       {budget - platformDeletionReserve + time.Millisecond, 0},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				purger, cp := &scriptedPurger{}, &stubControlPlane{previewTakes: tc.previewTakes}
				svc := newServiceWithRuns(t, &accountRuns{}, purger, cp)
				ctx, cancel := context.WithTimeout(accountAuthedCtx("u-runs", "owner@example.com"), budget)
				defer cancel()

				_, err := svc.DeleteAccount(ctx, deleteReq("owner@example.com"))

				if tc.deleted == 0 {
					require.ErrorContains(t, err, "please try again")
					assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err))
				} else {
					require.NoError(t, err)
				}
				assert.Equal(t, tc.deleted, cp.calls)
				assert.Len(t, purger.calls, tc.deleted)
			})
		})
	}
}

func TestDeleteAccount_RunsThatCannotBeListedKeepTheData(t *testing.T) {
	purger := &scriptedPurger{}

	err := deleteWithRuns(t, &accountRuns{listErr: errors.New("database away")}, purger, nil)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "nothing was deleted, but runs in progress may have been stopped")
	assert.Empty(t, purger.calls)
}

// Ending the runs takes at most its own share of the request's time, a few at
// once.
func TestEndRuns_IsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runs := &accountRuns{hang: map[string]bool{"run-0": true}}
		for i := range 5 * endRunsConcurrency {
			runs.open = append(runs.open, fmt.Sprintf("run-%d", i))
		}
		svc := newServiceWithRuns(t, runs, &scriptedPurger{}, nil)
		start := time.Now()

		err := svc.endRuns(t.Context(), "u-runs", endRunsBudget)

		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.True(t, strings.HasPrefix(err.Error(), "1 of 40 open runs did not end"), err.Error())
		assert.Equal(t, endRunsBudget, time.Since(start))
		assert.Equal(t, endRunsConcurrency, runs.most)
		assert.Len(t, runs.ended, 5*endRunsConcurrency-1)
	})
}
