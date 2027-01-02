package handlers

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	cfgpkg "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/stretchr/testify/require"
)

func TestGeneralConversationPromptIgnoresProjectAndOverride(t *testing.T) {
	a := &CallLLMActivity{}
	override := "PRIVATE_PRESET_PROMPT"
	prompts := a.getSystemPrompts(&db.Chat{GeneralChat: true}, "/private/project", "/private/worktree", &cfgpkg.Config{GlobalMemoryMD: "PRIVATE_MEMORY"}, []*core.Repo{{Name: "PRIVATE_REPO"}}, &override, true, false)
	require.Equal(t, []string{"You are Reliant, a helpful conversational assistant."}, prompts)
}
