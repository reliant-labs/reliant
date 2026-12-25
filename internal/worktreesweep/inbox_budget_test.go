// Copyright (c) 2025 Reliant Labs
package worktreesweep

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// crashedJournals gives every owner two recoveries whose worker died, which a
// pass cancels.
type crashedJournals struct {
	store.WorktreeRecoveryExtStore
}

func (crashedJournals) ListWorktreeRecoveries(_ context.Context, owner, _ string) ([]*core.WorktreeRecovery, error) {
	died := time.Now().Add(-time.Hour)
	return []*core.WorktreeRecovery{
		{ID: owner + "-1", OwnerUserID: owner, Phase: "publishing", UpdatedAt: died},
		{ID: owner + "-2", OwnerUserID: owner, Phase: "publishing", UpdatedAt: died},
	}, nil
}

func (crashedJournals) CancelWorktreeRecovery(context.Context, string, string, string) error {
	return nil
}

// slowRefetch takes takes to tell a user, on the bubble's clock, and never
// manages to tell the user called stuck.
type slowRefetch struct {
	takes time.Duration
	told  map[string]int
}

func (r *slowRefetch) EmitUserRefetch(ctx context.Context, userID string, _ core.RefetchType, _ core.RefetchOpts) error {
	if userID == "stuck" {
		<-ctx.Done()
		return ctx.Err()
	}
	<-time.After(r.takes)
	r.told[userID]++
	return nil
}

// A pass with more changes than a request could announce announces them all,
// and an owner who cannot be told costs the others nothing but one send's
// limit, whichever order the pass takes them in.
func TestSweepAnnouncesEveryOwnersChanges(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const others = 50
		rows := newFakeStore("machine")
		rows.connected = []string{} // no machine is asked: only the journals change
		for i := range others {
			id := fmt.Sprintf("wt-%d", i)
			rows.add(id, false, nil)
			rows.rows[id].OwnerUserID = fmt.Sprintf("owner-%d", i)
		}
		rows.add("wt-stuck", false, nil)
		rows.rows["wt-stuck"].OwnerUserID = "stuck"
		updates := &slowRefetch{takes: 100 * time.Millisecond, told: map[string]int{}}
		s := New(rows, nil).WithGitRecovery(InboxRecoveries{WorktreeRecoveryExtStore: crashedJournals{}, inbox: updates}, nil, false)

		start := time.Now()
		require.NoError(t, s.Sweep(context.Background()))
		require.Equal(t, 2*time.Second+2*others*updates.takes, time.Since(start))
		require.Len(t, updates.told, others)
		for owner, n := range updates.told {
			require.Equal(t, 2, n, owner)
		}
	})
}
