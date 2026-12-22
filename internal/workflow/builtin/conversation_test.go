package builtin_test

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/stretchr/testify/require"
)

// A general chat runs no project agent: no skills, no spawn, nothing
// load_tool may reach, and preloads only tools that run without the user's
// machine. The server caps what is offered (call_llm's generalChatTools); this
// pins what the workflow asks for, and that it can run what it asks for.
func TestConversationHasNoAgentAndOnlyMachineFreeTools(t *testing.T) {
	wf, err := parseBuiltin("conversation.yaml")
	require.NoError(t, err)
	require.Equal(t, "conversation", wf.GetName())
	require.Len(t, wf.GetNodes(), 1)
	loop := model.GetLoopArgs(wf.GetNodes()[0])
	require.NotNil(t, loop)

	types := map[string]string{}
	for _, node := range loop.GetInline().GetNodes() {
		types[node.GetId()] = node.GetType()
	}
	require.Equal(t, map[string]string{"call_llm": "call_llm", "execute_tools": "execute_tools", "compact": "compact"}, types)

	call := loop.GetInline().GetNodes()[0].GetCallLlm()
	require.Nil(t, call.GetSkills())
	tc := call.GetToolsConfig()
	require.NotNil(t, tc)
	preloaded := model.CelStringListValue(tc.GetPreloadedTools())
	require.Equal(t, []string{tools.ToolWebSearch, tools.ToolFetch, tools.ToolReadAttachment,
		tools.ToolSourcegraph, tools.ToolGenerateImage, tools.ToolAskUser}, preloaded)
	for _, name := range preloaded {
		require.False(t, tools.NeedsMachine(name), "%s needs a machine; a general chat has none", name)
	}
	require.Nil(t, tc.GetLoadableTools())
	require.Nil(t, tc.GetSpawn())
	require.Empty(t, tc.GetTools())
}
