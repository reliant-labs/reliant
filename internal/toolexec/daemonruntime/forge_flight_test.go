// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

// forgeRun is one run of the held runner: the test answers it.
type forgeRun struct {
	ctx    context.Context
	answer chan forgeCommandResult
}

// holdForge installs a runner whose runs wait for the test to answer them, or
// for their context to end.
func holdForge(t *testing.T) chan forgeRun {
	t.Helper()
	runs := make(chan forgeRun, 8)
	prev := runForge
	runForge = func(ctx context.Context, _ string, _ []string) (forgeCommandResult, error) {
		r := forgeRun{ctx: ctx, answer: make(chan forgeCommandResult, 1)}
		runs <- r
		select {
		case res := <-r.answer:
			return res, nil
		case <-ctx.Done():
			return forgeCommandResult{}, ctx.Err()
		}
	}
	t.Cleanup(func() { runForge = prev })
	return runs
}

type topologyAnswer struct {
	raw []byte
	err error
}

func askTopology(t *testing.T, ctx context.Context, req forgeTopologyRequest) chan topologyAnswer {
	t.Helper()
	payload, err := json.Marshal(req)
	require.NoError(t, err)
	out := make(chan topologyAnswer, 1)
	go func() {
		raw, err := DefaultRegistry().Handle(ctx, "forge.topology", payload)
		out <- topologyAnswer{raw, err}
	}()
	return out
}

// waitForWaiters waits until n requests wait for one run.
func waitForWaiters(t *testing.T, n int) {
	t.Helper()
	require.Eventually(t, func() bool {
		topologyFlights.mu.Lock()
		defer topologyFlights.mu.Unlock()
		for _, f := range topologyFlights.byKey {
			if f.waiters == n {
				return true
			}
		}
		return false
	}, 10*time.Second, time.Millisecond)
}

func report(body string) forgeCommandResult { return forgeCommandResult{Stdout: []byte(body)} }

func TestForgeTopologySharesARunInFlight(t *testing.T) {
	runs := holdForge(t)
	req := forgeTopologyRequest{ProjectPath: forgeProject(t), OrgID: "org", ProjectID: "p"}
	first := askTopology(t, context.Background(), req)
	run := testkit.Receive(t, "the run", runs)
	second := askTopology(t, context.Background(), req)
	waitForWaiters(t, 2)
	run.answer <- report(`{"envs":["a"]}`)
	a, b := testkit.Receive(t, "the first answer", first), testkit.Receive(t, "the second answer", second)
	require.NoError(t, a.err)
	require.NoError(t, b.err)
	require.JSONEq(t, `{"envs":["a"]}`, string(decodeForgeResponse(t, a.raw).Report))
	require.Equal(t, a.raw, b.raw)
	require.Empty(t, runs, "the second request started its own run")

	// A finished report is not reused.
	third := askTopology(t, context.Background(), req)
	testkit.Receive(t, "a new run", runs).answer <- report(`{"envs":["b"]}`)
	require.JSONEq(t, `{"envs":["b"]}`, string(decodeForgeResponse(t, testkit.Receive(t, "the third answer", third).raw).Report))
}

// Requests that differ in anything forge is given each get their own run, and
// so does one made after a promote or deploy ended.
func TestForgeTopologyDoesNotShareDifferentRequests(t *testing.T) {
	runs := holdForge(t)
	dir := forgeProject(t)
	base := forgeTopologyRequest{ProjectPath: dir, OrgID: "org", ProjectID: "p"}
	other := func(change func(*forgeTopologyRequest)) forgeTopologyRequest {
		r := base
		change(&r)
		return r
	}
	var answers []chan topologyAnswer
	var started []forgeRun
	ask := func(req forgeTopologyRequest) {
		answers = append(answers, askTopology(t, context.Background(), req))
		started = append(started, testkit.Receive(t, "its own run", runs))
	}
	ask(base)
	ask(other(func(r *forgeTopologyRequest) { r.ProjectPath = forgeProject(t) }))
	ask(other(func(r *forgeTopologyRequest) { r.OrgID = "org2" }))
	ask(other(func(r *forgeTopologyRequest) { r.ProjectID = "p2" }))
	ask(other(func(r *forgeTopologyRequest) { r.Verify = true }))
	ask(other(func(r *forgeTopologyRequest) { r.Envs = []string{"prod"} }))
	forgeWrites.Add(1)
	ask(base)
	for i, run := range started {
		run.answer <- report(`{}`)
		require.NoError(t, testkit.Receive(t, "an answer", answers[i]).err)
	}
}

// One caller giving up leaves the run to the others, whichever started it.
func TestForgeTopologyCallerLeavingKeepsTheRun(t *testing.T) {
	runs := holdForge(t)
	req := forgeTopologyRequest{ProjectPath: forgeProject(t)}
	ctx, cancel := context.WithCancel(context.Background())
	first := askTopology(t, ctx, req)
	run := testkit.Receive(t, "the run", runs)
	second := askTopology(t, context.Background(), req)
	waitForWaiters(t, 2)
	cancel()
	left := testkit.Receive(t, "the answer of the caller that left", first)
	require.ErrorContains(t, left.err, forgeCommandTimedOutPrefix)
	require.NoError(t, run.ctx.Err(), "the run was stopped under the second caller")
	run.answer <- report(`{"envs":[]}`)
	require.NoError(t, testkit.Receive(t, "the second answer", second).err)
}

// The last caller to leave stops the run, and a later request starts afresh.
func TestForgeTopologyLastCallerStopsTheRun(t *testing.T) {
	runs := holdForge(t)
	req := forgeTopologyRequest{ProjectPath: forgeProject(t)}
	ctx, cancel := context.WithCancel(context.Background())
	first := askTopology(t, ctx, req)
	run := testkit.Receive(t, "the run", runs)
	cancel()
	require.Error(t, testkit.Receive(t, "the answer", first).err)
	require.Error(t, run.ctx.Err(), "forge outlived the only request for it")

	again := askTopology(t, context.Background(), req)
	testkit.Receive(t, "a new run", runs).answer <- report(`{}`)
	require.NoError(t, testkit.Receive(t, "the new answer", again).err)
}

func TestForgeFlightsForgetAFailureAndAPanic(t *testing.T) {
	t.Parallel()
	var f forgeFlights
	_, _, err := f.do(context.Background(), "k", func(context.Context) ([]byte, error) { return nil, errors.New("no kcl") })
	require.EqualError(t, err, "no kcl")
	_, _, err = f.do(context.Background(), "k", func(context.Context) ([]byte, error) { panic("boom") })
	require.ErrorContains(t, err, "boom")
	got, joined, err := f.do(context.Background(), "k", func(context.Context) ([]byte, error) { return []byte("ok"), nil })
	require.NoError(t, err)
	require.False(t, joined)
	require.Equal(t, "ok", string(got))
	require.Empty(t, f.byKey)
}

// A promote and a deploy job each count as a write once forge has run.
func TestForgeWritesCountPromotesAndDeploys(t *testing.T) {
	before := forgeWrites.Load()
	prev := runForgeDeploy
	runForgeDeploy = func(context.Context, string, []string) (forgeCommandResult, error) { return report(`{}`), nil }
	t.Cleanup(func() { runForgeDeploy = prev })
	job := &forgeDeployJob{projectPath: t.TempDir(), status: forgeDeployJobStatusRunning}
	startForgeDeployJob(job, nil)
	require.Eventually(t, func() bool { return !job.running() }, 10*time.Second, time.Millisecond)
	require.Equal(t, before+1, forgeWrites.Load())

	stubForgeSequence(t,
		report(promotePlanJSON("staging", "v1.5.15", "v1.3.0", true, true, false, "ahead")),
		report(promotePlanJSON("staging", "v1.5.15", "v1.3.0", true, false, true, "ahead")))
	_, err := handle(t, "forge.promote_apply", map[string]any{
		"project_path": forgeProject(t), "env": "staging", "release": "v1.5.15",
		"expected_current_release": "v1.3.0", "approve_digest": testPromoteDigest,
	})
	require.NoError(t, err)
	require.Equal(t, before+2, forgeWrites.Load())
}

func TestForgeFlightKeySeparatesItsParts(t *testing.T) {
	t.Parallel()
	key := func(org, project string) string {
		ctx, err := bindForgeScope(context.Background(), org, project)
		require.NoError(t, err)
		return strings.SplitN(forgeFlightKey(ctx, forgeInvocation{ProjectPath: "/p"}), "\x00", 2)[1]
	}
	require.NotEqual(t, key("a", ""), key("", "a"))
	require.Equal(t, key("a", "b"), key(" a ", "b"))
}
