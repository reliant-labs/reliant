// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/reliant-labs/reliant/internal/logging"
)

// topologyFlights shares one forge run between the identical forge.topology
// requests that are waiting at the same time (two tabs, two people, a
// reconnect that asks again). A run renders every environment's KCL, seconds
// of CPU each.
//
// Only a run in flight is shared; a finished report is never reused. Its
// inputs cannot all be named: KCL may read any file, and a hosted
// environment's releases and binding are the control plane's.
var topologyFlights forgeFlights

// forgeWrites counts the promotes and deploys this daemon has run. It is part
// of a flight's key, so a request made after one ended never joins a run that
// may have read the state before it.
var forgeWrites atomic.Int64

// forgeFlightKey is what makes two invocations the same: everything the daemon
// hands the forge child.
func forgeFlightKey(ctx context.Context, inv forgeInvocation) string {
	return strings.Join(append([]string{
		strconv.FormatInt(forgeWrites.Load(), 10),
		filepath.Clean(inv.ProjectPath), forgeOrgOf(ctx), forgeProjectOf(ctx),
	}, inv.Args...), "\x00")
}

// forgeFlights is singleflight with callers that can leave: a run goes on for
// as long as one caller waits for it, and stops with the last.
type forgeFlights struct {
	mu    sync.Mutex
	byKey map[string]*forgeFlight
}

type forgeFlight struct {
	waiters int // guarded by forgeFlights.mu
	cancel  context.CancelFunc

	done  chan struct{} // closed once reply and err are set
	reply []byte
	err   error
}

// do returns run's result, the caller's own copy, and whether it joined a run
// another caller started. When ctx ends first it returns ctx's error; the last
// caller to leave stops the run and waits for it to end, so no forge outlives
// the commands that asked for it.
func (f *forgeFlights) do(ctx context.Context, key string, run func(context.Context) ([]byte, error)) ([]byte, bool, error) {
	f.mu.Lock()
	flight, joined := f.byKey[key]
	if !joined {
		// Not under the first caller's deadline or cancel: others may join.
		runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		flight = &forgeFlight{cancel: cancel, done: make(chan struct{})}
		if f.byKey == nil {
			f.byKey = map[string]*forgeFlight{}
		}
		f.byKey[key] = flight
		go f.run(runCtx, key, flight, run)
	}
	flight.waiters++
	f.mu.Unlock()

	select {
	case <-flight.done:
		return bytes.Clone(flight.reply), joined, flight.err
	case <-ctx.Done():
	}

	f.mu.Lock()
	flight.waiters--
	last := flight.waiters == 0
	if last {
		f.forget(key, flight)
	}
	f.mu.Unlock()
	if last {
		flight.cancel()
		<-flight.done
	}
	return nil, joined, ctx.Err()
}

func (f *forgeFlights) run(ctx context.Context, key string, flight *forgeFlight, run func(context.Context) ([]byte, error)) {
	defer func() {
		// The command registry recovers a handler's panic; this goroutine is
		// outside it, and a panic here would take the daemon down.
		if rec := recover(); rec != nil {
			logging.ErrorContext(ctx, "shared forge run panicked", "panic", fmt.Sprint(rec), "stack", string(debug.Stack()))
			flight.reply, flight.err = nil, fmt.Errorf("forge run failed internally: %v", rec)
		}
		f.mu.Lock()
		f.forget(key, flight)
		f.mu.Unlock()
		close(flight.done)
		flight.cancel()
	}()
	flight.reply, flight.err = run(ctx)
}

// forget stops flight being joined. f.mu is held.
func (f *forgeFlights) forget(key string, flight *forgeFlight) {
	if f.byKey[key] == flight {
		delete(f.byKey, key)
	}
}
