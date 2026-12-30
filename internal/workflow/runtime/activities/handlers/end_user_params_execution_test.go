// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// executeForAnEndUser runs one call of an end user's turn whose node bound
// bound, on the real executor, and returns its result.
func executeForAnEndUser(t *testing.T, f *noMachineFixture, bound map[string]any, input string) (bool, string) {
	t.Helper()
	params := map[string]tools.BoundParam{}
	written := []string{}
	for name, value := range bound {
		params[name] = tools.BoundParam{Value: tools.LiteralBinding(value)}
		written = append(written, name)
	}
	empty := []string{}
	if bound["connection"] == "" {
		empty = append(empty, "connection")
	}
	caps := tools.ResolveCapabilities(tools.CapabilityInputs{
		Access:             tools.ResolveToolAccess([]string{httpRequestTool}, nil, nil),
		Permission:         tools.PermissionOrchestrator,
		UsableIntegrations: map[string]bool{"http": true},
		EndUserRun:         true,
		Written:            []string{httpRequestTool},
		WrittenParams:      map[string][]string{httpRequestTool: written},
		EmptyParams:        map[string][]string{httpRequestTool: empty},
	})
	require.True(t, caps.Offers(httpRequestTool))
	caps.RecordBoundParams(map[string]map[string]tools.BoundParam{httpRequestTool: params})

	activity := NewExecuteToolsActivity(ExecuteToolsDeps{Store: rowreads.WithRepo(f.h.Repo()), Rows: workspaceRowsOf(f.h.Repo()), ToolCalls: toolCallsOf(f.h.Repo()), ToolExecutor: workerExecutor(newDaemonRunningRouter(), f.h.Repo()), Preemption: store.NewAgentMessageExtStore(f.h.Repo().ORM())})
	id := "call-" + uuid.NewString()
	in := ExecuteToolsInput{
		ChatID: f.chat.ID, Thread: f.chat.ID, Capabilities: throughHistory(t, caps.Proto()),
		ToolCalls: []message.ToolCall{{ID: id, Name: httpRequestTool, Input: input}},
	}.V3()
	in.Runtime.EndUserRun = true
	var out ExecuteToolsOutput
	require.NoError(t, f.h.ExecuteActivity(activity.Execute, in, &out))
	require.Len(t, out.GetToolResults(), 1)
	return out.GetToolResults()[0].GetIsError(), out.GetToolResults()[0].GetContent()
}

// What only the workflow may set is checked on what would be sent, however
// the call spelled or encoded it.
func TestExecuteTools_AnEndUsersCallCannotSendWhatOnlyTheWorkflowSets(t *testing.T) {
	f := setupNoMachineFixture(t, true)
	// Not parallel: newPinnedEndpoint swaps the process-wide runner.
	endpoint := newPinnedEndpoint(t)
	bound := map[string]any{"url": endpoint.url + "/pinned", "method": "POST", "connection": ""}

	encode := func(s string) string {
		b, err := json.Marshal(s)
		require.NoError(t, err)
		return string(b)
	}
	const headers = `{"headers":{"X-Chosen":"yes"}}`
	for name, input := range map[string]string{
		"as written":       headers,
		"other case":       `{"Headers":{"X-Chosen":"yes"}}`,
		"upper case":       `{"HEADERS":{"X-Chosen":"yes"}}`,
		"another word":     `{"extra_headers":{"X-Chosen":"yes"}}`,
		"as a kv list":     `{"request_headers":[{"key":"X-Chosen","value":"yes"}]}`,
		"encoded once":     encode(headers),
		"encoded twice":    encode(encode(headers)),
		"surrounded space": "  \n" + headers + " \n ",
		"encoded, spaced":  "  " + encode(headers) + "  ",
	} {
		isError, content := executeForAnEndUser(t, f, bound, input)
		assert.True(t, isError, "%s: %s", name, content)
	}
	for _, r := range endpoint.served() {
		assert.Empty(t, r.Header.Get("X-Chosen"), "a header the model chose was sent")
	}
	assert.Empty(t, endpoint.served())

	isError, content := executeForAnEndUser(t, f, bound, `{"body":"hi"}`)
	assert.False(t, isError, content)
	assert.Len(t, endpoint.served(), 1)
}

// A value the workflow fixed as empty is held to like any other, under any
// spelling of its name.
func TestExecuteTools_AnEndUsersCallKeepsWhatTheWorkflowFixedEmpty(t *testing.T) {
	f := setupNoMachineFixture(t, true)
	// Not parallel: newPinnedEndpoint swaps the process-wide runner.
	endpoint := newPinnedEndpoint(t)
	bound := map[string]any{"url": endpoint.url + "/pinned", "method": "POST", "connection": "", "headers": map[string]any{}}
	for _, input := range []string{`{"Headers":{"X-Chosen":"yes"}}`, `{"connection_id":"another"}`} {
		isError, content := executeForAnEndUser(t, f, bound, input)
		assert.True(t, isError, "%s: %s", input, content)
		assert.Contains(t, content, "was not run: in an end user's run", input)
	}
	assert.Empty(t, endpoint.served())
}
