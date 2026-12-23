package tools

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/mcp"
)

// REUSING A MACHINE'S TOOL LIST BETWEEN TURNS.
//
// Before every model turn the worker asked the machine to load the project's
// MCP servers, for their status, and for the tools of each, one after another.
// On 2026-12-22 that was 84,329 commands for lists that almost never changed.
//
// A list is reused for mcpToolReuse, and only while nothing that decides it has
// changed (MCPReuseKey). Only a COMPLETE list is kept (incompleteListing): a
// server that is still starting, or failed to, would otherwise stay missing for
// as long as the list is reused. A tool call does not depend on this: running an
// MCP tool loads the project's servers first (toolexec.LocalToolExecutor).

// mcpToolReuse is how long a machine's complete tool list is served without
// asking the machine again.
const mcpToolReuse = 5 * time.Minute

// MCPReuseKey is what a tool list was made under, beyond the project path and
// the runtime's own identity (MCPListIdentity, which names the user). A list is
// reused only by a caller whose key is the same in every field.
type MCPReuseKey struct {
	// MachineID is the machine the list came from, "" when none resolved.
	// Never a selector: "the user's default" can name another machine by the
	// next turn.
	MachineID string
	// OrgID is the org the turn runs for. Its policy is applied to the list on
	// every turn, so a change of policy never waits for the list to expire.
	OrgID string
	// Session is when the machine made the connection it is on; zero when it
	// holds none, and then nothing is reused.
	Session time.Time
	// Config identifies the MCP servers in the config the machine synced; ""
	// when that is not known, and then nothing is reused. A config without
	// servers is known.
	Config string
	// Changed is the user's mcp.ToolsChangedSettingKey, "" when never set.
	Changed string
}

func (k MCPReuseKey) reusable() bool {
	return k.MachineID != "" && !k.Session.IsZero() && k.Config != ""
}

func (k MCPReuseKey) equal(o MCPReuseKey) bool {
	return k.MachineID == o.MachineID && k.OrgID == o.OrgID && k.Session.Equal(o.Session) &&
		k.Config == o.Config && k.Changed == o.Changed
}

// MCPReuse lets a turn's listing be kept for later turns.
type MCPReuse struct {
	// Key is what the turn runs under.
	Key MCPReuseKey
	// Current reads the key again after a listing, false when it cannot. The
	// list is reused only when it still equals Key: one made while a server was
	// being restarted may be the old server's. Nil records nothing.
	Current func(ctx context.Context) (MCPReuseKey, bool)
	// Expect are the servers the machine's synced config says run in every
	// folder of the project. A list without one of them is not kept.
	Expect []string
}

// MCPListReporter is implemented by a runtime that can say how each server
// answered its listing. A list from one that cannot is never reused: what it
// left out is not known.
type MCPListReporter interface {
	ListProjectToolsReport(projectPath string) (map[string][]mcp.Tool, mcp.ListReport, error)
}

// ReuseMCPToolSet returns the tool set kept for this scope, runtime identity
// and key, when there is one younger than mcpToolReuse. The caller then loads
// and lists nothing.
func (f *ToolsFactory) ReuseMCPToolSet(runtime MCPRuntime, key MCPReuseKey) (MCPToolSet, bool) {
	if f == nil || f.mcpProvider == nil || runtime == nil || !key.reusable() {
		return MCPToolSet{}, false
	}
	r := f.mcpProvider.turnRegistry(runtime, key)
	cacheKey, ok := r.cacheKey()
	if !ok {
		return MCPToolSet{}, false
	}
	listed, ok := r.cache.reuse(cacheKey, key)
	if !ok {
		return MCPToolSet{}, false
	}
	adapters, err := r.buildAdaptersFromServerTools(listed)
	if err != nil {
		return MCPToolSet{}, false
	}
	r.tools, r.source = adapters, MCPToolsReused
	return r.toolSet(), true
}

// ListMCPToolSet asks the machine for its tools after the load whose result is
// load. When the machine cannot list, it serves the last good list made for
// the same user, machine, org and folder. A list that was made is recorded for
// that, and for reuse too when it is complete and nothing it depends on moved
// while it was made.
func (f *ToolsFactory) ListMCPToolSet(ctx context.Context, runtime MCPRuntime, load *mcp.ProjectServerLoadResult, reuse MCPReuse) MCPToolSet {
	if f.mcpProvider == nil || runtime == nil {
		return f.GetMCPToolSet(runtime)
	}
	r := f.mcpProvider.turnRegistry(runtime, reuse.Key)
	set := r.GetToolSet()
	key, ok := r.cacheKey()
	if set.Source != MCPToolsLive || !ok || reuse.Current == nil {
		return set
	}
	now, ok := reuse.Current(ctx)
	if !ok || now.MachineID != reuse.Key.MachineID {
		// Which machine answered is not known: "the default machine" may
		// have become another one since the key was read.
		return set
	}
	why := incompleteListing(load, r.report, reuse.Expect)
	if why == "" && !now.equal(reuse.Key) {
		why = "what it depends on changed while it was made"
	}
	if why != "" || !reuse.Key.reusable() {
		logging.DebugContext(ctx, "MCP tool list not reused by later turns", "scope", r.projectPath, "why", why)
		r.cache.put(key, r.listed)
		return set
	}
	r.cache.keep(key, r.listed, reuse.Key)
	return set
}

// incompleteListing says why a listing may lack a server's tools, or "" when
// it is complete.
//
// The load result alone does not say: for a while after a failed start the
// machine reports that server as neither loaded nor failed (mcp.Manager's retry
// cooldown). Its status still names it, the built-in servers included, so any
// server that did not list keeps the list out. The status names the failed
// servers of the machine's other projects too: a list is then asked for again
// rather than trusted.
func incompleteListing(load *mcp.ProjectServerLoadResult, report *mcp.ListReport, expect []string) string {
	switch {
	case load == nil:
		return "the servers were not loaded"
	case report == nil:
		return "the runtime does not say which servers answered"
	case load.HasFailures():
		return "failed to load: " + strings.Join(load.FailedServers, ", ")
	case len(report.Failed) > 0:
		return "did not list their tools: " + strings.Join(report.Failed, ", ")
	}
	for _, name := range slices.Concat(load.LoadedServers, expect) {
		if !slices.Contains(report.Answered, name) {
			return "not running: " + name
		}
	}
	return ""
}
