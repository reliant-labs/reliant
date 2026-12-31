// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// mcpMachineRouter is the user's machine as far as its MCP servers go: it
// answers the three commands a turn sends for them and counts each.
type mcpMachineRouter struct {
	toolexec.DaemonRouter

	mu         sync.Mutex
	machine    string
	resolveErr error
	refuse     error               // the answer to every MCP command, when set
	servers    map[string][]string // server -> the tools it lists
	broken     []string            // servers that failed to start: in the status, in no load result
	commands   map[string]int
}

func newMCPMachineRouter(servers map[string][]string) *mcpMachineRouter {
	return &mcpMachineRouter{machine: testMachine, servers: servers, commands: map[string]int{}}
}

func (r *mcpMachineRouter) ResolveDaemonID(context.Context, string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.machine, r.resolveErr
}

func (r *mcpMachineRouter) SendDaemonCommandToDaemon(ctx context.Context, userID, _ string, command string, payload []byte, timeoutMs int32) ([]byte, error) {
	return r.SendDaemonCommand(ctx, userID, command, payload, timeoutMs)
}

func (r *mcpMachineRouter) SendDaemonCommand(_ context.Context, _ string, command string, payload []byte, _ int32) ([]byte, error) {
	if !strings.HasPrefix(command, "mcp.") {
		return nil, errors.New("unexpected command " + command)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.commands[command]++
	if r.refuse != nil {
		return nil, r.refuse
	}
	running := slices.Sorted(maps.Keys(r.servers))
	switch command {
	case "mcp.ensure_loaded":
		return json.Marshal(map[string]any{"loaded_servers": running, "failed_servers": []string{}})
	case "mcp.server_status":
		var entries []map[string]string
		for _, name := range slices.Concat(running, r.broken) {
			entries = append(entries, map[string]string{"name": name})
		}
		return json.Marshal(map[string]any{"servers": entries})
	case "mcp.list_tools":
		var req struct {
			ServerName string `json:"server_name"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		if slices.Contains(r.broken, req.ServerName) {
			return json.Marshal(map[string]string{"error": "server failed to start"})
		}
		listed := []map[string]any{}
		for _, name := range r.servers[req.ServerName] {
			listed = append(listed, map[string]any{"name": name, "description": "does " + name, "inputSchema": map[string]any{"type": "object"}})
		}
		return json.Marshal(map[string]any{"tools": listed})
	}
	return nil, errors.New("unexpected command " + command)
}

// sent is how often each command was sent since the last call.
func (r *mcpMachineRouter) sent() map[string]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.commands
	r.commands = map[string]int{}
	return out
}

// mcpConfigProvider is the config the machine synced.
type mcpConfigProvider struct{ cfg *projectconfig.Config }

func (p *mcpConfigProvider) GetProjectConfig(context.Context, projectconfig.ProjectRef) (*projectconfig.Config, error) {
	return p.cfg, nil
}

// Every model turn used to ask the machine to load its MCP servers, for their
// status, and for each server's tools, before the request went out. Turns
// within minutes of one another now ask once, and send the provider the same
// tools array; a machine that has reconnected is asked again.
func TestCallLLM_TurnsWithinMinutesAskTheMachineForItsMCPToolsOnce(t *testing.T) {
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()

	ctx := context.Background()
	userID := "user-" + uuid.NewString()
	project := h.CreateTestProjectWithPath(ctx, "project-"+uuid.NewString(), userID, "/tmp/project-mcp-reuse")
	chat := h.CreateTestChat(ctx, "chat-"+uuid.NewString(), project.ID, project.UserID)
	h.CreateTestUserMessageWithText(ctx, chat.ID, chat.ID, "use the tools")

	attached := time.Now().UTC().Add(-time.Minute)
	connect := func(at time.Time) {
		t.Helper()
		require.NoError(t, rowreads.Of(h.Repo()).UpsertDaemonAttachment(ctx, &db.DaemonAttachment{
			DaemonID: testMachine, UserID: userID, Source: db.DaemonAttachmentSourceInbound, AttachedAt: at,
		}))
	}
	connect(attached)

	router := newMCPMachineRouter(map[string][]string{"docs": {"search"}, "tickets": {"create", "list"}})
	driver := &toolsRecordingDriver{}
	threadService := threads.New(threads.Deps{
		Repo:         rowreads.WithRepo(h.Repo()),
		Chats:        &chataccess.MockService{},
		Messages:     store.NewMessageExtStore(h.Repo().ORM()),
		Senders:      store.NewThreadExtStore(h.Repo().ORM()),
		Signaler:     &threads.MockTemporalSignaler{},
		ToolCanceler: &threads.MockToolCanceler{},
	})
	activity := NewCallLLMActivity(CallLLMDeps{
		Store:        catalogpintest.Repo(t, h.Repo()),
		Mailbox:      store.NewAgentMessageExtStore(h.Repo().ORM()),
		Threads:      threadService,
		Spawns:       store.NewToolCallExtStore(h.Repo().ORM()),
		ToolsFactory: tools.NewToolsFactory(&tools.ToolsOptions{Repo: h.Repo().ORM()}),
		ConfigProvider: &mcpConfigProvider{cfg: &projectconfig.Config{MCPServers: map[string]projectconfig.MCPServer{
			"docs": {Command: "npx", Enabled: true},
		}}},
		DriverResolver: func(context.Context, string, models.Preferences, ...llm.DriverOption) (llm.Driver, error) {
			return driver, nil
		},
		MCPBinder: toolexec.NewDaemonMCPContextBinder(router),
	}).WithDaemonRouter(router)

	input := mcpToolsCallLLMInput(chat.ID, []string{"view", "mcp__docs__*", "mcp__tickets__*"})
	runTurn := func() {
		t.Helper()
		var out CallLLMOutput
		require.NoError(t, h.ExecuteActivity(activity.Execute, input, &out))
		saveTextOnlyAssistantMessage(t, h, chat.ID, chat.ID, "done")
		h.CreateTestUserMessageWithText(ctx, chat.ID, chat.ID, "continue")
	}
	oneAsk := map[string]int{"mcp.ensure_loaded": 1, "mcp.server_status": 1, "mcp.list_tools": 2}

	runTurn()
	require.Equal(t, oneAsk, router.sent())
	runTurn()
	require.Empty(t, router.sent(), "the second turn asked the machine again")

	require.Len(t, driver.requests, 2)
	require.Contains(t, requestToolNames(driver.requests[0]), "mcp__tickets__create", "turn 1 must have the MCP tools or the test proves nothing")
	require.Equal(t, requestToolNames(driver.requests[0]), requestToolNames(driver.requests[1]))
	require.Equal(t, hashTools(driver.requests[0]), hashTools(driver.requests[1]), "a reused list must leave the tools array as it was")

	connect(attached.Add(30 * time.Second))
	runTurn()
	require.Equal(t, oneAsk, router.sent(), "the machine reconnected and was not asked again")
}
