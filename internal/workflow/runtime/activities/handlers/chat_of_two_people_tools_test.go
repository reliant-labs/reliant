// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/nomachine"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// dispatched records what reached the executor, by tool name.
type dispatched struct {
	mu       sync.Mutex
	requests map[string]*toolexec.ToolRequest
	marked   []string
}

func (d *dispatched) ExecuteTool(ctx context.Context, req *toolexec.ToolRequest) (*toolexec.ToolResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.requests[req.ToolName] = req
	if nomachine.Is(ctx) {
		d.marked = append(d.marked, req.ToolName)
	}
	return &toolexec.ToolResult{Success: true, Content: "ran"}, nil
}

func (d *dispatched) Close() error { return nil }

// callAll runs one call to each tool on thread, past the check of what the
// turn was offered, and returns what was dispatched and each call's answer.
func (f *multiProjectChat) callAll(t *testing.T, thread string, names []string) (*dispatched, map[string]string) {
	t.Helper()
	executor := &dispatched{requests: map[string]*toolexec.ToolRequest{}}
	act := NewExecuteToolsActivity(rowreads.WithRepo(f.h.Repo()), workspaceRowsOf(f.h.Repo()), toolCallsOf(f.h.Repo()), executor).
		WithChatProjects(store.NewChatProjectExtStore(f.h.Repo().ORM()))
	answers := make([]string, len(names))
	fn := func(ctx context.Context) error {
		var calls errgroup.Group
		calls.SetLimit(8)
		for i, name := range names {
			calls.Go(func() error {
				answers[i] = act.executeSingleTool(ctx, nil, f.chat, thread, name, `{}`, "toolu_"+uuid.NewString(), "act", "run", 1, f.primaryDir, nil).Content
				return nil
			})
		}
		return calls.Wait()
	}
	env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.RegisterActivity(fn)
	_, err := env.ExecuteActivity(fn)
	require.NoError(t, err)
	byName := map[string]string{}
	for i, name := range names {
		byName[name] = answers[i]
	}
	return executor, byName
}

// Every tool there is, called in a project the chat's owner doesn't own, is
// refused or runs with the refusal: none reaches the owner's machine.
func TestChatOfTwoPeople_EveryToolIsRefusedOrCarriesTheRefusal(t *testing.T) {
	testkit.Slow(t, "calls every registered tool against pgtest's Postgres, twice")
	t.Parallel()
	names := []string{"mcp__chrome-devtools__new_page", "no_such_tool"}
	for _, def := range tools.GetToolRegistry() {
		names = append(names, def.Name)
	}
	why := authz.ErrChatNotProjectOwners.Error()

	t.Run("not the owner's", func(t *testing.T) {
		t.Parallel()
		f := newMultiProjectChat(t)
		setProjectOwner(t, rowreads.WithRepo(f.h.Repo()), f.project, otherPerson)
		got, answers := f.callAll(t, f.chat, names)
		for _, name := range names {
			req := got.requests[name]
			if tools.NeedsMachine(name) {
				assert.Nil(t, req, name)
				assert.Contains(t, answers[name], why, name)
				continue
			}
			if assert.NotNil(t, req, "%s runs on the server: %s", name, answers[name]) {
				assert.Equal(t, why, req.MachineRefused, name)
			}
		}
		// A run it starts is judged by its own project.
		assert.Empty(t, got.marked)
	})

	t.Run("the owner's", func(t *testing.T) {
		t.Parallel()
		f := newMultiProjectChat(t)
		got, answers := f.callAll(t, f.chat, names)
		for _, name := range names {
			if assert.NotNil(t, got.requests[name], "%s: %s", name, answers[name]) {
				assert.Empty(t, got.requests[name].MachineRefused, name)
			}
		}
	})
}

// A sub-agent at home in an attached project is judged by that one, and one
// whose home is another person's uses no machine for the primary instead.
func TestChatOfTwoPeople_ASubAgentsToolsAreJudgedByItsOwnProject(t *testing.T) {
	t.Parallel()
	why := authz.ErrChatNotProjectOwners.Error()
	for name, tc := range map[string]struct {
		others         func(f *multiProjectChat) string
		root, subAgent string
	}{
		"the primary is another's":  {func(f *multiProjectChat) string { return f.project }, why, ""},
		"the attached is another's": {func(f *multiProjectChat) string { return f.api.ID }, "", "the chat's owner has no confirmed access to the project of this agent's workspace"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newMultiProjectChat(t)
			f.worktreeOf(t, f.api.ID, "only-api", "feat/o", t.TempDir())
			spawned := f.spawnIn(t, "only-api", "")
			require.Empty(t, spawned.Refusal)
			setProjectOwner(t, rowreads.WithRepo(f.h.Repo()), tc.others(f), otherPerson)

			for thread, want := range map[string]string{f.chat: tc.root, spawned.ThreadID: tc.subAgent} {
				got, answers := f.callAll(t, thread, []string{tools.ToolFetch})
				if assert.NotNil(t, got.requests[tools.ToolFetch], answers) {
					if want == "" {
						assert.Empty(t, got.requests[tools.ToolFetch].MachineRefused)
					}
					assert.Contains(t, got.requests[tools.ToolFetch].MachineRefused, want)
				}
			}
		})
	}
}
