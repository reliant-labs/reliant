// Copyright (c) 2026 Reliant Labs

package connections

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// stallingSink answers nothing while stalled: a write ends only with its
// context, as one to a hung database does. Like a database it refuses a
// context that has ended.
type stallingSink struct {
	fakeSink
	stalled atomic.Bool
	entered atomic.Int32
}

func (s *stallingSink) AppendConnectionEvent(ctx context.Context, ev core.ConnectionEvent) error {
	s.entered.Add(1)
	if s.stalled.Load() {
		<-ctx.Done()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.fakeSink.AppendConnectionEvent(ctx, ev)
}

func (s *stallingSink) GetLiveConnection(ctx context.Context, id string) (*core.Connection, error) {
	org := "org-1"
	return &core.Connection{ID: id, OwnerKind: core.ConnectionOwnerOrg, OrgID: &org}, ctx.Err()
}

type everyonesOrg struct{}

func (everyonesOrg) IsMember(ctx context.Context, _, _ string) (bool, bool, error) {
	return true, true, ctx.Err()
}

// A hung database holds the background writes only until their deadline; then
// refusals are recorded again.
func TestRefusals_AStalledWriteEndsAtItsDeadlineAndFreesItsSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sink := &stallingSink{}
		sink.stalled.Store(true)
		r := newRefusals(sink)
		refuse := func(user string) {
			r.notGranted(context.Background(), actor{userID: user}, grantsConn(), core.ConnectionEvent{})
		}
		for i := range maxRefusalsInFlight + 1 {
			refuse(fmt.Sprintf("user-%d", i))
		}
		synctest.Wait()
		require.EqualValues(t, maxRefusalsInFlight, sink.entered.Load(), "every slot is taken and the next refusal is dropped")

		start := time.Now()
		r.writing.Wait()
		require.Equal(t, auditInsertTimeout, time.Since(start), "the writes end at their deadline")
		require.Empty(t, sink.rows)

		sink.stalled.Store(false)
		refuse("dana")
		r.writing.Wait()
		require.Len(t, sink.rows, 1, "the next refusal is recorded")
	})
}

// A refused host reads the same whether or not its row was written, and the
// write keeps its deadline.
func TestApply_AStalledDeniedWriteEndsAtItsDeadlineAndChangesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sink := &stallingSink{}
		auth := &markerAuth{}
		r := resolvedFor(sink, grantsConn(), auth, "api.example.com")
		want := r.Apply(newReq(t, http.MethodGet, "https://evil.example/"))
		require.Error(t, want)
		require.Len(t, sink.rows, 1)

		sink.stalled.Store(true)
		start := time.Now()
		got := r.Apply(newReq(t, http.MethodGet, "https://evil.example/"))
		require.Equal(t, auditInsertTimeout, time.Since(start))
		require.Equal(t, want, got)
		require.Len(t, sink.rows, 1)
		require.Zero(t, auth.applied, "nothing is sent")
	})
}

// A caller who is gone does not take the record of the refusal with them.
func TestRefusals_ARefusalWhoseRequestWasCancelledIsRecorded(t *testing.T) {
	ctx, cancel := context.WithCancel(authz.WithMembership(context.Background(), everyonesOrg{}))
	cancel()
	dana := actor{userID: "dana"}
	for reason, refuse := range map[string]func(*stallingSink){
		core.ConnectionReasonNotGranted: func(sink *stallingSink) {
			r := newRefusals(sink)
			r.notGranted(ctx, dana, grantsConn(), core.ConnectionEvent{})
			r.writing.Wait()
		},
		core.ConnectionReasonOutsideOrg: func(sink *stallingSink) {
			r := newRefusals(sink)
			r.notFound(ctx, dana, "conn-1", core.ConnectionEvent{})
			r.writing.Wait()
		},
		core.ConnectionReasonHostNotAllowed: func(sink *stallingSink) {
			req := newReq(t, http.MethodGet, "https://evil.example/").WithContext(ctx)
			require.Error(t, resolvedFor(sink, grantsConn(), &markerAuth{}, "api.example.com").Apply(req))
		},
	} {
		sink := &stallingSink{}
		refuse(sink)
		require.Len(t, sink.rows, 1, reason)
		require.Equal(t, reason, sink.rows[0].Reason)
	}
}
