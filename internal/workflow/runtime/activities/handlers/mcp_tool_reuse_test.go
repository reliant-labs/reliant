// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/mcp"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// mcpReuseStore answers the three reads a turn's reuse key is made from.
type mcpReuseStore struct {
	CallLLMStore
	daemons     []*db.Daemon
	attached    []*db.DaemonAttachment
	settings    []*db.Setting
	attachedErr error
	settingsErr error
}

func (s *mcpReuseStore) ListDaemonsByUserID(context.Context, string) ([]*db.Daemon, error) {
	return s.daemons, nil
}

func (s *mcpReuseStore) ListFreshDaemonAttachmentsForUser(context.Context, string, time.Duration) ([]*db.DaemonAttachment, error) {
	return s.attached, s.attachedErr
}

func (s *mcpReuseStore) ListSettingsByKey(context.Context, string, string) ([]*db.Setting, error) {
	return s.settings, s.settingsErr
}

// mcpReuseTurns takes turns of one chat on one connected machine.
type mcpReuseTurns struct {
	t       *testing.T
	store   *mcpReuseStore
	router  *mcpMachineRouter
	act     *CallLLMActivity
	factory *tools.ToolsFactory
	chat    *db.Chat
	cfg     *projectconfig.Config
}

func newMCPReuseTurns(t *testing.T) *mcpReuseTurns {
	t.Helper()
	router := newMCPMachineRouter(map[string][]string{"docs": {"search"}})
	st := &mcpReuseStore{
		daemons: []*db.Daemon{{ID: testMachine}},
		attached: []*db.DaemonAttachment{
			{DaemonID: testMachine, AttachedAt: time.Unix(1_700_000_000, 0)},
			{DaemonID: "machine-2", AttachedAt: time.Unix(1_700_000_500, 0)},
		},
	}
	return &mcpReuseTurns{
		t: t, store: st, router: router,
		act:     &CallLLMActivity{repo: st, machines: router, mcpBinder: toolexec.NewDaemonMCPContextBinder(router)},
		factory: tools.NewToolsFactory(&tools.ToolsOptions{MCPProjectPath: "/work/a"}),
		chat:    &db.Chat{ID: "chat-1", UserID: "user-1"},
		cfg:     &projectconfig.Config{MCPServers: map[string]projectconfig.MCPServer{"docs": {Command: "npx", Enabled: true}}},
	}
}

func (m *mcpReuseTurns) turn() tools.MCPToolSet {
	m.t.Helper()
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, m.chat.UserID)
	runtime := m.act.mcpRuntimeFromContext(ctx)
	require.NotNil(m.t, runtime)
	set, _ := m.act.turnMCPTools(ctx, m.factory, runtime, m.chat, "/work/a", m.cfg)
	return set
}

// Each of these can change the tools a machine lists, or leaves it unknown
// whether something did: the turn asks.
func TestTurnMCPTools_AsksTheMachineAgain(t *testing.T) {
	stamp := func(value string) *db.Setting {
		return &db.Setting{Key: mcp.ToolsChangedSettingKey, Value: value}
	}
	for name, change := range map[string]func(*mcpReuseTurns){
		"the machine reconnected": func(m *mcpReuseTurns) {
			m.store.attached[0].AttachedAt = m.store.attached[0].AttachedAt.Add(time.Second)
		},
		"a server was restarted in Settings": func(m *mcpReuseTurns) { m.store.settings = []*db.Setting{stamp("later")} },
		"the machine's MCP config changed": func(m *mcpReuseTurns) {
			m.cfg = &projectconfig.Config{MCPServers: map[string]projectconfig.MCPServer{"docs": {Command: "uvx", Enabled: true}}}
		},
		"the default machine is another one": func(m *mcpReuseTurns) { m.router.machine = "machine-2" },
		"the chat runs for another organisation": func(m *mcpReuseTurns) {
			org := "acme"
			m.chat.OrgID = &org
		},
		"the machine holds no connection":  func(m *mcpReuseTurns) { m.store.attached = nil },
		"the connection could not be read": func(m *mcpReuseTurns) { m.store.attachedErr = errors.New("db down") },
		"the restart stamp was not read":   func(m *mcpReuseTurns) { m.store.settingsErr = errors.New("db down") },
	} {
		t.Run(name, func(t *testing.T) {
			m := newMCPReuseTurns(t)
			require.Equal(t, tools.MCPToolsLive, m.turn().Source)
			require.Equal(t, tools.MCPToolsReused, m.turn().Source, "unchanged, the list is reused or the case proves nothing")
			m.router.sent()

			change(m)
			require.Equal(t, tools.MCPToolsLive, m.turn().Source)
			require.Equal(t, 1, m.router.sent()["mcp.ensure_loaded"])
		})
	}
}

// A server that failed to start, a built-in one included, is in no load result
// while the machine waits to retry it; only the status names it. The turn after
// it starts must offer its tools.
func TestTurnMCPTools_AFailedBuiltInServerKeepsTheListFromBeingReused(t *testing.T) {
	m := newMCPReuseTurns(t)
	m.router.broken = []string{"chrome-devtools"}
	first := m.turn()
	require.Equal(t, tools.MCPToolsLive, first.Source)
	require.Equal(t, []string{"mcp__docs__search"}, toolNames(first.Tools))

	m.router.broken = nil
	m.router.servers["chrome-devtools"] = []string{"new_page"}
	require.Contains(t, toolNames(m.turn().Tools), "mcp__chrome-devtools__new_page")
}

// A machine that refuses because it is cleaning up a workspace: the turn goes
// on with the last good list, and so do the turns of the next seconds, which
// send nothing.
func TestTurnMCPTools_ABusyMachineServesItsLastGoodList(t *testing.T) {
	m := newMCPReuseTurns(t)
	live := m.turn()
	m.router.sent()

	m.store.settings = []*db.Setting{{Key: mcp.ToolsChangedSettingKey, Value: "later"}} // so that the turn asks
	m.router.refuse = toolexec.DaemonReportedFailure("mcp.ensure_loaded", toolexec.ErrRecoveryFinalizing.Error())
	for range 3 {
		set := m.turn()
		require.Equal(t, tools.MCPToolsStale, set.Source)
		require.Equal(t, hashTools(live.Tools), hashTools(set.Tools))
	}
	require.Equal(t, map[string]int{"mcp.ensure_loaded": 1}, m.router.sent())
}

// No router resolves a sleeping machine. Its record still says which one it
// is, so its last good list serves, and never another machine's.
func TestTurnMCPTools_ASleepingMachineServesItsLastGoodList(t *testing.T) {
	m := newMCPReuseTurns(t)
	live := m.turn()

	m.store.attached = nil
	m.router.resolveErr = toolexec.ErrDaemonSuspended
	m.router.refuse = toolexec.ErrDaemonSuspended
	set := m.turn()
	require.Equal(t, tools.MCPToolsStale, set.Source)
	require.Equal(t, hashTools(live.Tools), hashTools(set.Tools))

	m.store.daemons = []*db.Daemon{{ID: testMachine}, {ID: "machine-2"}} // which of them sleeps is not known
	require.Equal(t, tools.MCPToolsNone, m.turn().Source)
}

func TestMCPToolsChanged_ReadsOnlyTheUsersOwnStamp(t *testing.T) {
	project := "p-1"
	st := &mcpReuseStore{settings: []*db.Setting{
		{Key: "mcp.toolsXchangedXat", Value: "another key the pattern matches"},
		{Key: mcp.ToolsChangedSettingKey, ProjectID: &project, Value: "a project's"},
	}}
	act := &CallLLMActivity{repo: st}
	got, err := act.mcpToolsChanged(context.Background(), "user-1")
	require.NoError(t, err)
	assert.Empty(t, got)

	st.settings = append(st.settings, &db.Setting{Key: mcp.ToolsChangedSettingKey, Value: "2026-12-23T20:00:00Z"})
	got, err = act.mcpToolsChanged(context.Background(), "user-1")
	require.NoError(t, err)
	assert.Equal(t, "2026-12-23T20:00:00Z", got)
}

func TestMCPConfigFingerprint(t *testing.T) {
	of := func(s projectconfig.MCPServer) string {
		return mcpConfigFingerprint(&projectconfig.Config{MCPServers: map[string]projectconfig.MCPServer{"docs": s}})
	}
	env := []string{"B=2", "A=1"}
	base := projectconfig.MCPServer{Command: "npx", Env: env, Enabled: true}

	assert.Equal(t, of(base), of(projectconfig.MCPServer{Command: "npx", Env: []string{"A=1", "B=2"}, Enabled: true}),
		"the environment is parsed from a map, in any order")
	assert.Equal(t, []string{"B=2", "A=1"}, env, "the config itself must not be reordered")
	assert.NotEqual(t, of(base), of(projectconfig.MCPServer{Command: "npx", Env: []string{"A=1", "B=3"}, Enabled: true}))
	assert.NotEqual(t, of(base), of(projectconfig.MCPServer{Command: "npx", Env: env}), "a server switched off")
	assert.NotContains(t, of(projectconfig.MCPServer{Env: []string{"TOKEN=secret"}}), "secret")
	assert.NotEqual(t, of(projectconfig.MCPServer{Env: []string{"A=1", "A=2"}}), of(projectconfig.MCPServer{Env: []string{"A=2", "A=1"}}),
		"the later of two entries for one name counts")

	none := mcpConfigFingerprint(&projectconfig.Config{})
	assert.NotEmpty(t, none, "a config without servers is known")
	assert.Equal(t, none, mcpConfigFingerprint(&projectconfig.Config{MCPServers: map[string]projectconfig.MCPServer{}}))
	assert.NotEqual(t, none, of(base))
	assert.Empty(t, mcpConfigFingerprint(nil), "a config that is not known")
}

// Every field of a server's config decides which tools it offers, or whether it
// runs. One the fingerprint left out (json:"-", unexported) would be edited
// without any agent noticing, so a new field fails here until it is covered.
func TestMCPConfigFingerprint_CoversEveryFieldOfAServer(t *testing.T) {
	of := func(s projectconfig.MCPServer) string {
		return mcpConfigFingerprint(&projectconfig.Config{MCPServers: map[string]projectconfig.MCPServer{"docs": s}})
	}
	typ := reflect.TypeFor[projectconfig.MCPServer]()
	for i := range typ.NumField() {
		field := typ.Field(i)
		require.True(t, field.IsExported(), "%s is not marshalled", field.Name)
		var server projectconfig.MCPServer
		v := reflect.ValueOf(&server).Elem().Field(i)
		switch v.Kind() {
		case reflect.String:
			v.SetString("x")
		case reflect.Bool:
			v.SetBool(true)
		case reflect.Slice:
			v.Set(reflect.ValueOf([]string{"x"}))
		case reflect.Map:
			v.Set(reflect.ValueOf(map[string]string{"x": "y"}))
		default:
			t.Fatalf("%s is a %s: give it a value here", field.Name, v.Kind())
		}
		assert.NotEqual(t, of(projectconfig.MCPServer{}), of(server), "%s is not in the fingerprint", field.Name)
	}
}
