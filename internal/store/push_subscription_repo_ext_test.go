// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

func pushDevice(id, user, browser string) *core.PushDevice {
	return &core.PushDevice{
		ID: id, UserID: user, Endpoint: "https://push.example/" + browser, P256dh: "p-" + id, Auth: "a-" + id,
		VAPIDPublicKey: "key-1", Label: "Chrome on Android", CreatedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
}

func pushIDs(t *testing.T, env *storetest.Env, user, key string) []string {
	t.Helper()
	devices, err := store.ListPushDevices(context.Background(), env.ORM, user, key)
	require.NoError(t, err)
	ids := []string{}
	for _, d := range devices {
		ids = append(ids, d.ID)
	}
	return ids
}

func TestPushDevices(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	save := func(d *core.PushDevice, limit int) *core.PushDevice {
		t.Helper()
		got, err := store.SavePushDevice(ctx, env.ORM, d, limit)
		require.NoError(t, err)
		return got
	}

	// The same browser again is the same device, with its new keys.
	first := save(pushDevice("d1", "alice", "one"), 2)
	require.Equal(t, "d1", first.ID)
	require.NoError(t, store.MarkPushDeviceSent(ctx, env.ORM, "d1", first.Endpoint, first.CreatedAt.Add(time.Hour)))
	again := save(pushDevice("d1-again", "alice", "one"), 2)
	require.Equal(t, "d1", again.ID)
	require.Equal(t, "p-d1-again", again.P256dh)
	require.NotNil(t, again.LastSentAt)

	// At the limit a known browser still registers; another does not.
	later := pushDevice("d2", "alice", "two")
	later.CreatedAt = later.CreatedAt.Add(time.Minute)
	require.NotNil(t, save(later, 2))
	require.Nil(t, save(pushDevice("d3", "alice", "three"), 2))
	require.NotNil(t, save(pushDevice("d1-more", "alice", "one"), 2))
	require.Equal(t, []string{"d2", "d1"}, pushIDs(t, env, "alice", "key-1"), "newest first")

	// Someone else signing in to that browser takes it over, as a new device
	// that knows nothing of the first person's.
	taken := save(pushDevice("d4", "bob", "one"), 2)
	require.Equal(t, "d4", taken.ID)
	require.Nil(t, taken.LastSentAt)
	require.Equal(t, []string{"d2"}, pushIDs(t, env, "alice", "key-1"))

	// Only one's own device can be removed, and a missing one is no error.
	require.NoError(t, store.RemovePushDevice(ctx, env.ORM, "alice", "d4"))
	require.Equal(t, []string{"d4"}, pushIDs(t, env, "bob", "key-1"))
	require.NoError(t, store.RemovePushDevice(ctx, env.ORM, "bob", "d4"))
	require.NoError(t, store.RemovePushDevice(ctx, env.ORM, "bob", "d4"))
	require.Empty(t, pushIDs(t, env, "bob", "key-1"))

	// After a key change the old devices are not listed, and go with the next
	// registration.
	require.Empty(t, pushIDs(t, env, "alice", "key-2"))
	rekeyed := pushDevice("d5", "alice", "five")
	rekeyed.VAPIDPublicKey = "key-2"
	require.NotNil(t, save(rekeyed, 1), "dead devices do not count towards the limit")
	require.Empty(t, pushIDs(t, env, "alice", "key-1"))
	require.Equal(t, []string{"d5"}, pushIDs(t, env, "alice", "key-2"))
}

// Registrations at the same moment take turns: one takes the last place, and
// the others, which began before it was committed, count it.
func TestSavePushDevice_AtOnceNeverPassTheLimit(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const limit, others = 20, 3
	save := func(ctx context.Context, id string) (*core.PushDevice, error) {
		return store.SavePushDevice(ctx, env.ORM, pushDevice(id, "alice", id), limit)
	}
	for i := range limit - 1 {
		d, err := save(ctx, fmt.Sprintf("d%d", i))
		require.NoError(t, err)
		require.NotNil(t, d)
	}

	saved := make([]*core.PushDevice, others)
	errs := make([]error, others)
	var finished atomic.Int32
	var wg sync.WaitGroup
	require.NoError(t, env.ORM.RunTx(ctx, orm.ReadCommitted, func(tx context.Context) error {
		last, err := save(tx, "last")
		if err != nil || last == nil {
			return fmt.Errorf("the last place was not taken: %w", err)
		}
		for i := range others {
			wg.Go(func() {
				defer finished.Add(1)
				saved[i], errs[i] = save(ctx, fmt.Sprintf("other%d", i))
			})
		}
		// Commit only once each of the others waits its turn, or did not have to.
		testkit.Eventually(t, "the other registrations to wait", func() bool {
			var waiting int32
			if err := env.SQL.QueryRow(`SELECT count(*) FROM pg_stat_activity
				WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
				return false
			}
			return waiting+finished.Load() >= others
		})
		return nil
	}))
	wg.Wait()
	for i := range others {
		require.NoError(t, errs[i])
		require.Nil(t, saved[i])
	}
	require.Len(t, pushIDs(t, env, "alice", "key-1"), limit)
}

func TestPushDevices_NeedAPerson(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	_, err := store.SavePushDevice(ctx, env.ORM, pushDevice("d1", "", "one"), 1)
	require.Error(t, err)
	_, err = store.ListPushDevices(ctx, env.ORM, "", "key-1")
	require.Error(t, err)
	require.Error(t, store.RemovePushDevice(ctx, env.ORM, "", "d1"))
	now := time.Date(2026, 1, 2, 4, 0, 0, 0, time.UTC)
	_, _, err = store.ClaimPushTest(ctx, env.ORM, "", "d1", now, now)
	require.Error(t, err)
}

func TestClaimPushTest(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	_, err := store.SavePushDevice(ctx, env.ORM, pushDevice("d1", "alice", "one"), 5)
	require.NoError(t, err)
	now := time.Date(2026, 1, 2, 4, 0, 0, 0, time.UTC)
	claim := func(user string, at time.Time) (*core.PushDevice, bool) {
		t.Helper()
		d, ok, err := store.ClaimPushTest(ctx, env.ORM, user, "d1", at.Add(-5*time.Second), at)
		require.NoError(t, err)
		return d, ok
	}
	_, ok := claim("bob", now)
	require.False(t, ok, "someone else's device")
	d, ok := claim("alice", now)
	require.True(t, ok)
	require.Equal(t, "d1", d.ID)
	d, ok = claim("alice", now.Add(4*time.Second))
	require.True(t, ok)
	require.Nil(t, d, "too soon")
	d, _ = claim("alice", now.Add(5*time.Second))
	require.NotNil(t, d)
}

// An ended subscription is dropped only while the row is still that one: a
// browser that registered again meanwhile keeps its device.
func TestDropGonePushDevice(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	old, err := store.SavePushDevice(ctx, env.ORM, pushDevice("d1", "alice", "one"), 5)
	require.NoError(t, err)
	fresh, err := store.SavePushDevice(ctx, env.ORM, pushDevice("d2", "alice", "one"), 5)
	require.NoError(t, err)
	require.NoError(t, store.DropGonePushDevice(ctx, env.ORM, old))
	require.Equal(t, []string{"d1"}, pushIDs(t, env, "alice", "key-1"))
	require.NoError(t, store.DropGonePushDevice(ctx, env.ORM, fresh))
	require.Empty(t, pushIDs(t, env, "alice", "key-1"))
}

// Whatever ends the sign-in ends its notifications: the row goes with the
// session.
func TestPushDevice_GoesWithItsSession(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	hash := []byte("lookup-hash")
	mustExec(t, env, `INSERT INTO auth_sessions (id_hash, subject, sealed, created_at, last_seen_at, idle_expires_at, expires_at)
		VALUES ('lookup-hash', 'alice', 'x', now(), now(), now() + interval '1 day', now() + interval '1 day')`)
	bound := pushDevice("d1", "alice", "one")
	bound.SessionIDHash = hash
	got, err := store.SavePushDevice(ctx, env.ORM, bound, 5)
	require.NoError(t, err)
	require.Equal(t, hash, got.SessionIDHash)
	_, err = store.SavePushDevice(ctx, env.ORM, pushDevice("d2", "alice", "two"), 5)
	require.NoError(t, err)

	mustExec(t, env, `DELETE FROM auth_sessions WHERE subject = 'alice'`)
	require.Equal(t, []string{"d2"}, pushIDs(t, env, "alice", "key-1"))

	// A session that ended before the browser registered cannot be bound to.
	_, err = store.SavePushDevice(ctx, env.ORM, bound, 5)
	require.Error(t, err)
}

// An expired sign-in's row stays until the sweep. Its device is neither listed
// nor tested meanwhile, and takes up no place; a live sign-in's, and one bound
// to no session, still are.
func TestPushDevices_ExpiredSignIn(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	for _, s := range []struct{ id, idle, absolute string }{
		{"live", "1 hour", "1 day"},
		{"idle", "-1 hour", "1 day"},
		{"over", "1 hour", "-1 hour"},
	} {
		mustExec(t, env, `INSERT INTO auth_sessions (id_hash, subject, sealed, created_at, last_seen_at, idle_expires_at, expires_at)
			VALUES (convert_to($1, 'UTF8'), 'alice', 'x', now(), now(), now() + $2::interval, now() + $3::interval)`, s.id, s.idle, s.absolute)
		d := pushDevice(s.id, "alice", s.id)
		d.SessionIDHash = []byte("live")
		_, err := store.SavePushDevice(ctx, env.ORM, d, 5)
		require.NoError(t, err)
	}
	_, err := store.SavePushDevice(ctx, env.ORM, pushDevice("unbound", "alice", "unbound"), 5)
	require.NoError(t, err)
	// Bound only now: registering drops the devices of sign-ins already over.
	mustExec(t, env, `UPDATE push_subscriptions SET session_id_hash = convert_to(id, 'UTF8') WHERE id <> 'unbound'`)

	require.Equal(t, []string{"live", "unbound"}, pushIDs(t, env, "alice", "key-1"))
	now := time.Date(2026, 1, 2, 4, 0, 0, 0, time.UTC)
	for id, want := range map[string]bool{"live": true, "unbound": true, "idle": false, "over": false} {
		d, ok, err := store.ClaimPushTest(ctx, env.ORM, "alice", id, now.Add(-5*time.Second), now)
		require.NoError(t, err)
		require.Equal(t, want, ok, id)
		require.Equal(t, want, d != nil, id)
	}

	third, err := store.SavePushDevice(ctx, env.ORM, pushDevice("third", "alice", "third"), 3)
	require.NoError(t, err)
	require.NotNil(t, third, "a device nothing can reach does not count towards the limit")
}
