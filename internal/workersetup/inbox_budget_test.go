// Copyright (c) 2025 Reliant Labs
package workersetup

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/interceptor"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// stuckRefetcher holds every send until its context ends.
type stuckRefetcher struct{}

func (stuckRefetcher) EmitUserRefetch(ctx context.Context, _ string, _ core.RefetchType, _ core.RefetchOpts) error {
	<-ctx.Done()
	return ctx.Err()
}

// announcingActivity announces this many changes.
type announcingActivity struct {
	interceptor.ActivityInboundInterceptorBase
	announcements int
}

func (a *announcingActivity) ExecuteActivity(ctx context.Context, _ *interceptor.ExecuteActivityInput) (interface{}, error) {
	for range a.announcements {
		chatupdates.AnnounceInbox(ctx, stuckRefetcher{}, "user-1", "test", "item")
	}
	return "done", nil
}

// An activity that announces many changes waits as long as one that announces
// one, and still succeeds.
func TestInboxBudgetsBoundAnActivitysAnnouncements(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		wait := func(announcements int) time.Duration {
			start := time.Now()
			a := (&inboxBudgets{}).InterceptActivity(context.Background(), &announcingActivity{announcements: announcements})
			out, err := a.ExecuteActivity(context.Background(), &interceptor.ExecuteActivityInput{})
			require.NoError(t, err)
			require.Equal(t, "done", out)
			return time.Since(start)
		}
		one := wait(1)
		require.Positive(t, one)
		require.Equal(t, one, wait(56))
	})
}
