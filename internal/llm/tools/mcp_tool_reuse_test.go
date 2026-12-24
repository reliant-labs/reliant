package tools

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/mcp"
)

// reportingRuntime is a listingRuntime that says how each server answered, as
// a machine's does.
type reportingRuntime struct {
	*listingRuntime
	failed []string // servers that could not list their tools
}

func (r *reportingRuntime) ListProjectToolsReport(scope string) (map[string][]mcp.Tool, mcp.ListReport, error) {
	listed, err := r.ListProjectTools(scope)
	report := mcp.ListReport{Failed: r.failed}
	for name := range listed {
		report.Answered = append(report.Answered, name)
	}
	slices.Sort(report.Answered)
	return listed, report, err
}

func reusableMachine(user string, scopes ...string) *reportingRuntime {
	rt := &reportingRuntime{listingRuntime: &listingRuntime{identity: "user=" + user}}
	for _, scope := range scopes {
		rt.set(scope, listing(map[string][]string{"github": {"create_issue"}, "docs": {"search"}}))
	}
	return rt
}

// reuseClock is a cache on a clock the test moves.
func reuseClock() (*MCPToolCache, *time.Time) {
	now := time.Unix(1_700_000_000, 0)
	return newMCPToolCache(6*time.Hour, 64, func() time.Time { return now }), &now
}

func reuseFactory(cache *MCPToolCache, scope string) *ToolsFactory {
	return NewToolsFactory(&ToolsOptions{MCPProjectPath: scope, MCPToolCache: cache})
}

func baseReuseKey() MCPReuseKey {
	return MCPReuseKey{
		MachineID: "m1", OrgID: "acme", Session: time.Unix(1_699_999_000, 0),
		Config: "cfg-1", Changed: "stamp-1",
	}
}

func loadedBoth() *mcp.ProjectServerLoadResult {
	return &mcp.ProjectServerLoadResult{LoadedServers: []string{"docs", "github"}}
}

// reuseTurn is one turn: the kept list, else the machine's own answer.
func reuseTurn(f *ToolsFactory, rt MCPRuntime, key MCPReuseKey) MCPToolSet {
	if set, ok := f.ReuseMCPToolSet(rt, key); ok {
		return set
	}
	return f.ListMCPToolSet(context.Background(), rt, loadedBoth(), MCPReuse{
		Key:     key,
		Current: func(context.Context) (MCPReuseKey, bool) { return key, true },
	})
}

func TestMCPToolReuse_ACompleteListServesTheNextFiveMinutes(t *testing.T) {
	cache, now := reuseClock()
	f, rt, key := reuseFactory(cache, "/work/a"), reusableMachine("u1", "/work/a"), baseReuseKey()

	live := reuseTurn(f, rt, key)
	require.Equal(t, MCPToolsLive, live.Source)
	require.Len(t, live.Tools, 2)

	*now = now.Add(mcpToolReuse - time.Second)
	reused := reuseTurn(f, rt, key)
	require.Equal(t, MCPToolsReused, reused.Source)
	require.Equal(t, fingerprint(t, live.Tools), fingerprint(t, reused.Tools), "the provider must see the same tools array")
	require.Equal(t, 1, rt.listings, "the machine was asked again")

	// The five minutes run from the listing, not from its last use.
	*now = now.Add(time.Second)
	require.Equal(t, MCPToolsLive, reuseTurn(f, rt, key).Source)
	require.Equal(t, 2, rt.listings)
}

func TestMCPToolReuse_AnythingTheListDependsOnAsksAgain(t *testing.T) {
	for name, change := range map[string]func(*MCPReuseKey){
		"another machine":        func(k *MCPReuseKey) { k.MachineID = "m2" },
		"another organisation":   func(k *MCPReuseKey) { k.OrgID = "globex" },
		"the machine reconnects": func(k *MCPReuseKey) { k.Session = k.Session.Add(time.Second) },
		"the config changes":     func(k *MCPReuseKey) { k.Config = "cfg-2" },
		"a server is restarted":  func(k *MCPReuseKey) { k.Changed = "stamp-2" },
		"no connection is known": func(k *MCPReuseKey) { k.Session = time.Time{} },
		"no machine is known":    func(k *MCPReuseKey) { k.MachineID = "" },
		"no config is known":     func(k *MCPReuseKey) { k.Config = "" },
	} {
		t.Run(name, func(t *testing.T) {
			cache, _ := reuseClock()
			f, rt, key := reuseFactory(cache, "/work/a"), reusableMachine("u1", "/work/a"), baseReuseKey()
			reuseTurn(f, rt, key)
			require.Equal(t, MCPToolsReused, reuseTurn(f, rt, key).Source, "unchanged, the list is reused or the case proves nothing")

			change(&key)
			require.Equal(t, MCPToolsLive, reuseTurn(f, rt, key).Source)
			require.Equal(t, 2, rt.listings)
		})
	}
}

// An unknown config is not "no change": two turns that both could not tell
// what it is reuse nothing from one another.
func TestMCPToolReuse_AnUnknownConfigReusesNothing(t *testing.T) {
	cache, _ := reuseClock()
	f, rt, key := reuseFactory(cache, "/work/a"), reusableMachine("u1", "/work/a"), baseReuseKey()
	key.Config = ""
	require.Equal(t, MCPToolsLive, reuseTurn(f, rt, key).Source)
	require.Equal(t, MCPToolsLive, reuseTurn(f, rt, key).Source)
	require.Equal(t, 2, rt.listings)
}

// A list that may lack a server's tools is not kept, or that server would stay
// missing for as long as the list is reused. It still stands in for a listing
// that fails, as before.
func TestMCPToolReuse_AnIncompleteListIsAskedForAgain(t *testing.T) {
	key := baseReuseKey()
	same := func(context.Context) (MCPReuseKey, bool) { return key, true }
	for name, tc := range map[string]struct {
		load    *mcp.ProjectServerLoadResult
		failed  []string
		expect  []string
		current func(context.Context) (MCPReuseKey, bool)
	}{
		"the load failed":                            {load: &mcp.ProjectServerLoadResult{FailedServers: []string{"tickets"}}, current: same},
		"nothing was loaded":                         {current: same},
		"a server, built in or not, failed to start": {load: loadedBoth(), failed: []string{"chrome-devtools"}, current: same},
		"a loaded server did not answer":             {load: &mcp.ProjectServerLoadResult{LoadedServers: []string{"docs", "github", "tickets"}}, current: same},
		"a configured server is not running":         {load: loadedBoth(), expect: []string{"tickets"}, current: same},
		"a server was restarted meanwhile": {load: loadedBoth(), current: func(context.Context) (MCPReuseKey, bool) {
			k := key
			k.Changed = "stamp-2"
			return k, true
		}},
	} {
		t.Run(name, func(t *testing.T) {
			cache, _ := reuseClock()
			f, rt := reuseFactory(cache, "/work/a"), reusableMachine("u1", "/work/a")
			rt.failed = tc.failed
			reuse := MCPReuse{Key: key, Current: tc.current, Expect: tc.expect}
			require.Equal(t, MCPToolsLive, f.ListMCPToolSet(context.Background(), rt, tc.load, reuse).Source)

			_, ok := f.ReuseMCPToolSet(rt, key)
			require.False(t, ok, "an incomplete list was kept for later turns")

			rt.fail(errSuspended)
			stale := f.ListMCPToolSet(context.Background(), rt, tc.load, reuse)
			require.Equal(t, MCPToolsStale, stale.Source)
			require.Len(t, stale.Tools, 2)
		})
	}

	t.Run("a runtime that cannot say who answered", func(t *testing.T) {
		cache, _ := reuseClock()
		f, rt := reuseFactory(cache, "/work/a"), reusableMachine("u1", "/work/a").listingRuntime
		require.Equal(t, MCPToolsLive, reuseTurn(f, rt, key).Source)
		require.Equal(t, MCPToolsLive, reuseTurn(f, rt, key).Source)
	})
}

// "The default machine" can become another one while the first one lists: which
// of them answered is then not known, and the list is recorded for neither.
func TestMCPToolReuse_AListFromAnUnknownMachineIsNotRecorded(t *testing.T) {
	cache, _ := reuseClock()
	f, rt, key := reuseFactory(cache, "/work/a"), reusableMachine("u1", "/work/a"), baseReuseKey()
	moved := key
	moved.MachineID = "m2"
	reuse := MCPReuse{Key: key, Current: func(context.Context) (MCPReuseKey, bool) { return moved, true }}

	require.Equal(t, MCPToolsLive, f.ListMCPToolSet(context.Background(), rt, loadedBoth(), reuse).Source)
	require.Zero(t, cache.len())
}

// Neither a reused list nor the last good one ever crosses to another user,
// organisation, machine or folder.
func TestMCPToolReuse_AListNeverServesAnotherCaller(t *testing.T) {
	for name, tc := range map[string]struct {
		user, scope string
		change      func(*MCPReuseKey)
	}{
		"another user":         {user: "u2", scope: "/work/a", change: func(*MCPReuseKey) {}},
		"another organisation": {user: "u1", scope: "/work/a", change: func(k *MCPReuseKey) { k.OrgID = "globex" }},
		"another machine":      {user: "u1", scope: "/work/a", change: func(k *MCPReuseKey) { k.MachineID = "m2" }},
		"another folder":       {user: "u1", scope: "/work/b", change: func(*MCPReuseKey) {}},
	} {
		t.Run(name, func(t *testing.T) {
			cache, _ := reuseClock()
			key := baseReuseKey()
			mine := reuseFactory(cache, "/work/a")
			require.Equal(t, MCPToolsLive, reuseTurn(mine, reusableMachine("u1", "/work/a"), key).Source)

			theirs, rt := reuseFactory(cache, tc.scope), reusableMachine(tc.user, tc.scope)
			tc.change(&key)
			rt.fail(errSuspended)
			got := reuseTurn(theirs, rt, key)
			require.Equal(t, MCPToolsNone, got.Source)
			require.Empty(t, got.Tools)
		})
	}
}

// A sleeping machine holds no connection, so nothing is reused for it, but its
// last good list still serves.
func TestMCPToolReuse_ASleepingMachineServesItsLastGoodList(t *testing.T) {
	cache, now := reuseClock()
	f, rt, key := reuseFactory(cache, "/work/a"), reusableMachine("u1", "/work/a"), baseReuseKey()
	live := reuseTurn(f, rt, key)

	*now = now.Add(time.Hour)
	rt.fail(errSuspended)
	key.Session = time.Time{}
	stale := reuseTurn(f, rt, key)
	require.Equal(t, MCPToolsStale, stale.Source)
	require.Equal(t, time.Hour, stale.StaleAge)
	require.Equal(t, fingerprint(t, live.Tools), fingerprint(t, stale.Tools))
}
