package store_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

const (
	keyLease = 2 * time.Minute
	keyTTL   = 24 * time.Hour
)

// keyT0 is the fixtures' clock: data, not the wall clock.
var keyT0 = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

func claimKey(t *testing.T, env *storetest.Env, user, key, hash, gen string, now time.Time) store.RunStartKeyClaim {
	t.Helper()
	got, err := store.ClaimRunStartKey(context.Background(), env.ORM, store.RunStartKeyClaimArgs{
		UserID: user, Key: key, RequestHash: hash, NewGeneration: gen, Now: now, Lease: keyLease, TTL: keyTTL,
	})
	if err != nil {
		t.Fatalf("ClaimRunStartKey: %v", err)
	}
	return got
}

func wantClaim(t *testing.T, got, want store.RunStartKeyClaim) {
	t.Helper()
	if got != want {
		t.Fatalf("claim = %+v, want %+v", got, want)
	}
}

func completeKey(t *testing.T, env *storetest.Env, user, key, gen, runID string) bool {
	t.Helper()
	bound, err := store.CompleteRunStartKey(context.Background(), env.ORM, user, key, gen, runID)
	if err != nil {
		t.Fatalf("CompleteRunStartKey: %v", err)
	}
	return bound
}

func releaseKey(t *testing.T, env *storetest.Env, user, key, gen string) {
	t.Helper()
	if err := store.ReleaseRunStartKey(context.Background(), env.ORM, user, key, gen); err != nil {
		t.Fatalf("ReleaseRunStartKey: %v", err)
	}
}

// Every branch of the claim's state machine, in the order a key lives through
// them.
func TestClaimRunStartKey_StateMachine(t *testing.T) {
	t.Parallel()
	const user, key = "user-a", "nightly-1"
	proceed := func(gen string) store.RunStartKeyClaim {
		return store.RunStartKeyClaim{Outcome: store.RunStartKeyProceed, Generation: gen}
	}

	t.Run("a new key proceeds under the new generation", func(t *testing.T) {
		t.Parallel()
		env := storetest.New(t)
		wantClaim(t, claimKey(t, env, user, key, "h1", "g1", keyT0), proceed("g1"))
	})

	t.Run("a leased key is in flight for the same request and a conflict for another", func(t *testing.T) {
		t.Parallel()
		env := storetest.New(t)
		claimKey(t, env, user, key, "h1", "g1", keyT0)
		wantClaim(t, claimKey(t, env, user, key, "h1", "g2", keyT0.Add(time.Minute)),
			store.RunStartKeyClaim{Outcome: store.RunStartKeyInFlight})
		wantClaim(t, claimKey(t, env, user, key, "h2", "g2", keyT0.Add(time.Minute)),
			store.RunStartKeyClaim{Outcome: store.RunStartKeyConflict})
	})

	t.Run("a bound key replays for the same request and conflicts with its run for another", func(t *testing.T) {
		t.Parallel()
		env := storetest.New(t)
		claimKey(t, env, user, key, "h1", "g1", keyT0)
		if !completeKey(t, env, user, key, "g1", "run-1") {
			t.Fatal("CompleteRunStartKey did not bind the key")
		}
		later := keyT0.Add(keyTTL - time.Second)
		wantClaim(t, claimKey(t, env, user, key, "h1", "g2", later),
			store.RunStartKeyClaim{Outcome: store.RunStartKeyReplay, RunID: "run-1"})
		wantClaim(t, claimKey(t, env, user, key, "h2", "g2", later),
			store.RunStartKeyClaim{Outcome: store.RunStartKeyConflict, RunID: "run-1"})
	})

	t.Run("a released key is re-taken under the same generation by the same request", func(t *testing.T) {
		t.Parallel()
		env := storetest.New(t)
		claimKey(t, env, user, key, "h1", "g1", keyT0)
		releaseKey(t, env, user, key, "g1")
		wantClaim(t, claimKey(t, env, user, key, "h1", "g2", keyT0.Add(time.Second)), proceed("g1"))
		// And it is leased again: a third call is in flight.
		wantClaim(t, claimKey(t, env, user, key, "h1", "g3", keyT0.Add(2*time.Second)),
			store.RunStartKeyClaim{Outcome: store.RunStartKeyInFlight})
	})

	t.Run("a crashed start's lease runs out and the same request re-takes its generation", func(t *testing.T) {
		t.Parallel()
		env := storetest.New(t)
		claimKey(t, env, user, key, "h1", "g1", keyT0)
		wantClaim(t, claimKey(t, env, user, key, "h2", "other", keyT0.Add(keyLease)),
			store.RunStartKeyClaim{Outcome: store.RunStartKeyConflict})
		// Even TTL expiry must not erase an uncertain committed start.
		wantClaim(t, claimKey(t, env, user, key, "h2", "other", keyT0.Add(keyTTL)),
			store.RunStartKeyClaim{Outcome: store.RunStartKeyConflict})
<<<<<<< HEAD
		wantClaim(t, claimKey(t, env, user, key, "h1", "g2", keyT0.Add(keyTTL)), proceed("g1"))
=======
		wantClaim(t, claimKey(t, env, user, key, "h1", "g2", keyT0.Add(keyTTL)),
			store.RunStartKeyClaim{Outcome: store.RunStartKeyProceed, Generation: "g1", Recovering: true})
>>>>>>> origin/main
		if !completeKey(t, env, user, key, "g1", "run-accepted") {
			t.Fatal("recovery could not bind the original generation")
		}
	})

	t.Run("an unbound, unleased key is rebound by a different request", func(t *testing.T) {
		t.Parallel()
		env := storetest.New(t)
		claimKey(t, env, user, key, "h1", "g1", keyT0)
		releaseKey(t, env, user, key, "g1")
		wantClaim(t, claimKey(t, env, user, key, "h2", "g2", keyT0.Add(time.Second)), proceed("g2"))
		// The first request is now the different one.
		wantClaim(t, claimKey(t, env, user, key, "h1", "g3", keyT0.Add(2*time.Second)),
			store.RunStartKeyClaim{Outcome: store.RunStartKeyConflict})
		// The old generation can neither bind nor release the rebound key.
		if completeKey(t, env, user, key, "g1", "run-stale") {
			t.Fatal("a stale generation bound the rebound key")
		}
		releaseKey(t, env, user, key, "g1")
		wantClaim(t, claimKey(t, env, user, key, "h2", "g4", keyT0.Add(3*time.Second)),
			store.RunStartKeyClaim{Outcome: store.RunStartKeyInFlight})
	})

	t.Run("an expired key is rebound, even by the same request", func(t *testing.T) {
		t.Parallel()
		env := storetest.New(t)
		claimKey(t, env, user, key, "h1", "g1", keyT0)
		completeKey(t, env, user, key, "g1", "run-1")
		expired := keyT0.Add(keyTTL)
		wantClaim(t, claimKey(t, env, user, key, "h1", "g2", expired), proceed("g2"))
		// Bound afresh: the old run is forgotten.
		completeKey(t, env, user, key, "g2", "run-2")
		wantClaim(t, claimKey(t, env, user, key, "h1", "g3", expired.Add(time.Second)),
			store.RunStartKeyClaim{Outcome: store.RunStartKeyReplay, RunID: "run-2"})
	})

	t.Run("an expired key is not rebound while a start still leases it", func(t *testing.T) {
		t.Parallel()
		env := storetest.New(t)
		claimKey(t, env, user, key, "h1", "g1", keyT0)
		releaseKey(t, env, user, key, "g1")
		// Re-taken just before the window ends; the lease outlives it.
		retaken := keyT0.Add(keyTTL - time.Second)
		wantClaim(t, claimKey(t, env, user, key, "h1", "g2", retaken), proceed("g1"))
		wantClaim(t, claimKey(t, env, user, key, "h2", "g3", retaken.Add(time.Minute)),
			store.RunStartKeyClaim{Outcome: store.RunStartKeyConflict})
	})

	t.Run("a bound key cannot be bound again", func(t *testing.T) {
		t.Parallel()
		env := storetest.New(t)
		claimKey(t, env, user, key, "h1", "g1", keyT0)
		completeKey(t, env, user, key, "g1", "run-1")
		if completeKey(t, env, user, key, "g1", "run-other") {
			t.Fatal("a second Complete rebound the key")
		}
		wantClaim(t, claimKey(t, env, user, key, "h1", "g2", keyT0.Add(time.Second)),
			store.RunStartKeyClaim{Outcome: store.RunStartKeyReplay, RunID: "run-1"})
	})

	t.Run("keys are per caller", func(t *testing.T) {
		t.Parallel()
		env := storetest.New(t)
		claimKey(t, env, user, key, "h1", "g1", keyT0)
		completeKey(t, env, user, key, "g1", "run-1")
		wantClaim(t, claimKey(t, env, "user-b", key, "h2", "g2", keyT0), proceed("g2"))
	})
}

// N claims of one key at once: exactly one proceeds, and every other sees it
// in flight.
func TestClaimRunStartKey_ConcurrentClaimsProceedOnce(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	const n = 16
	var (
		wg      sync.WaitGroup
		start   = make(chan struct{})
		results = make([]store.RunStartKeyClaim, n)
		errs    = make([]error, n)
	)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results[i], errs[i] = store.ClaimRunStartKey(context.Background(), env.ORM, store.RunStartKeyClaimArgs{
				UserID: "user-a", Key: "race", RequestHash: "h1", NewGeneration: fmt.Sprintf("g%d", i),
				Now: keyT0, Lease: keyLease, TTL: keyTTL,
			})
		}()
	}
	close(start)
	wg.Wait()

	proceeded := 0
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("claim %d: %v", i, errs[i])
		}
		switch results[i].Outcome {
		case store.RunStartKeyProceed:
			proceeded++
		case store.RunStartKeyInFlight:
		default:
			t.Errorf("claim %d = %+v, want proceed or in_flight", i, results[i])
		}
	}
	if proceeded != 1 {
		t.Fatalf("%d claims proceeded, want exactly 1", proceeded)
	}
}

// The prune deletes only keys whose window ended and that no start leases.
func TestPruneRunStartKeys(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	old := keyT0
	now := old.Add(keyTTL + 30*time.Second)
	claimKey(t, env, "user-a", "old-bound", "h", "g1", old)
	completeKey(t, env, "user-a", "old-bound", "g1", "run-1")
	claimKey(t, env, "user-a", "old-released", "h", "g2", old)
	releaseKey(t, env, "user-a", "old-released", "g2")
	claimKey(t, env, "user-a", "fresh", "h", "g3", now)
	// Bound before the window ended, but re-taken just before it did: its
	// lease still runs at now.
	claimKey(t, env, "user-a", "old-leased", "h", "g4", old)
	releaseKey(t, env, "user-a", "old-leased", "g4")
	wantClaim(t, claimKey(t, env, "user-a", "old-leased", "h", "g5", old.Add(keyTTL-time.Second)),
		store.RunStartKeyClaim{Outcome: store.RunStartKeyProceed, Generation: "g4"})

	n, err := store.PruneRunStartKeys(context.Background(), env.ORM, now.Add(-keyTTL), now, 100)
	if err != nil {
		t.Fatalf("PruneRunStartKeys: %v", err)
	}
	if n != 2 {
		t.Fatalf("pruned %d keys, want 2", n)
	}
	var left []string
	rows, err := env.SQL.Query(`SELECT idempotency_key FROM run_start_idempotency_keys ORDER BY idempotency_key`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		left = append(left, k)
	}
	if fmt.Sprint(left) != "[fresh old-leased]" {
		t.Fatalf("keys left = %v, want [fresh old-leased]", left)
	}
}
