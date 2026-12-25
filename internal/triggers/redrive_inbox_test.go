// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// expiredFirings is the event rows of a pass that finds these expired.
type expiredFirings struct {
	store.TriggerEventExtStore
	events []*core.TriggerEvent
}

func (e expiredFirings) ExpirePendingTriggerCapacityEvents(context.Context, time.Time, string, int) ([]*core.TriggerEvent, error) {
	return e.events, nil
}

// expiringRepo is a redrive's repository whose expiry is Stores' own, with the
// announcements it makes.
type expiringRepo struct {
	*capacityRedriveRepo
	stores Stores
}

func (r expiringRepo) ExpirePendingTriggerCapacityEvents(ctx context.Context, recordedBefore time.Time, detail string, limit int) ([]*core.TriggerEvent, error) {
	return r.stores.ExpirePendingTriggerCapacityEvents(ctx, recordedBefore, detail, limit)
}

// slowRefetch takes takes to tell a user, on the bubble's clock, and never
// manages to tell one whose name starts with "stuck".
type slowRefetch struct {
	takes time.Duration
	told  []string
}

func (r *slowRefetch) EmitUserRefetch(ctx context.Context, userID string, _ core.RefetchType, _ core.RefetchOpts) error {
	if strings.HasPrefix(userID, "stuck") {
		<-ctx.Done()
		return ctx.Err()
	}
	<-time.After(r.takes)
	r.told = append(r.told, userID)
	return nil
}

// A pass tells every owner of an expired firing although one of them cannot be
// told; and when nobody can, it goes on to its starts in time for the next
// pass's tick.
func TestRedriveAnnouncesExpiredFiringsWithinItsBudget(t *testing.T) {
	t.Parallel()
	owners := func(prefix string, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("%s-%d", prefix, i)
		}
		return out
	}
	healthy := owners("owner", 50)
	for name, tc := range map[string]struct {
		owners, told []string
		want         time.Duration
	}{
		"one stuck owner": {append([]string{"stuck"}, healthy...), healthy, 2*time.Second + 50*100*time.Millisecond},
		"nobody answers":  {owners("stuck", redriveBatch), nil, redriveInterval / 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				triggerID := "activation"
				var expired []*core.TriggerEvent
				for _, owner := range tc.owners {
					expired = append(expired, &core.TriggerEvent{ID: "ev-" + owner, TriggerID: &triggerID, UserID: owner,
						Kind: core.TriggerEventKindIntegration, Outcome: core.TriggerEventFailed})
				}
				waiting := &core.TriggerEvent{ID: "waiting", TriggerID: &triggerID, Kind: core.TriggerEventKindIntegration, DedupeKey: "waiting",
					Outcome: core.TriggerEventPending, CreatedAt: time.Now().Add(-time.Hour)}
				updates := &slowRefetch{takes: 100 * time.Millisecond}
				repo := expiringRepo{
					capacityRedriveRepo: &capacityRedriveRepo{events: []*core.TriggerEvent{waiting}},
					stores:              Stores{CapacityStores: CapacityStores{events: expiredFirings{events: expired}}, inbox: updates},
				}
				starter := &recordingStarter{}

				start := time.Now()
				require.NoError(t, NewRedriver(repo, starter, "").RedriveOnce(context.Background()))
				require.Equal(t, tc.want, time.Since(start))
				require.Equal(t, tc.told, updates.told)
				require.Len(t, starter.snapshot(), 1, "the waiting event is still fired")
			})
		})
	}
}
