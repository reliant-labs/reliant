// Copyright (c) 2026 Reliant Labs

package toolexec

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/rctx"
)

func TestProcessScopeOf(t *testing.T) {
	tc := rctx.NewToolContext(context.Background(), "chat-1", "0", &rctx.Project{ID: "p", Checkout: "/p"}, &rctx.WorktreeInfo{Path: "/w"})
	assert.Equal(t, &daemonpolicy.ProcessScope{ChatID: "chat-1", ThreadID: "0", Dirs: []string{"/w"}}, processScopeOf(tc))
	tc.GroupFolder = "/g"
	assert.Equal(t, &daemonpolicy.ProcessScope{ChatID: "chat-1", ThreadID: "0", Dirs: []string{"/w", "/g"}}, processScopeOf(tc))

	limited := tc.WithContext(daemonpolicy.WithFileScope(context.Background(), &daemonpolicy.FileScope{ChatID: "chat-1"}))
	assert.Equal(t, &daemonpolicy.ProcessScope{ChatID: "chat-1", ThreadID: "0", Dirs: []string{"/w", "/g"}, OwnOnly: true}, processScopeOf(limited), "an agent bound to credentials: none")

	assert.Nil(t, processScopeOf(rctx.NewToolContext(context.Background(), "", "0", nil, nil)), "a call of no chat")
}
