package builtin_test

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/stretchr/testify/require"
)

func TestConversationHasNoAgentOrTools(t *testing.T) {
	wf, err := parseBuiltin("conversation.yaml")
	require.NoError(t, err)
	require.Equal(t, "conversation", wf.GetName())
	require.Len(t, wf.GetNodes(), 1)
	loop := model.GetLoopArgs(wf.GetNodes()[0])
	require.NotNil(t, loop)
	require.Len(t, loop.GetInline().GetNodes(), 1)
	call := loop.GetInline().GetNodes()[0]
	require.Equal(t, "call_llm", call.GetType())
	require.Nil(t, call.GetCallLlm().GetToolsConfig())
	require.Nil(t, call.GetCallLlm().GetSkills())
}
