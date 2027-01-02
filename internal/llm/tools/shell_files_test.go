// Copyright (c) 2026 Reliant Labs

package tools

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// What a call with `files: own` reads besides its own files comes from the
// workflow, never from the model.
func TestShellTool_FilesOwn(t *testing.T) {
	scratch := credsandbox.AgentScratch("chat-1", "agent-1")
	require.NotEmpty(t, scratch)
	for name, c := range map[string]struct {
		runStep bool
		bound   []string
		want    *credsandbox.OwnFiles
	}{
		"a model's call": {want: &credsandbox.OwnFiles{Scratch: scratch}},
		"bound":          {bound: []string{"files", "readable"}, want: &credsandbox.OwnFiles{Scratch: scratch, Readable: []string{"/data"}}},
		"a run step":     {runStep: true, want: &credsandbox.OwnFiles{Readable: []string{"/data"}}},
	} {
		t.Run(name, func(t *testing.T) {
			d := &timingOutDaemon{}
			tc := &rctx.ToolContext{Context: context.Background(), ChatID: "chat-1", Thread: "agent-1", RunStep: c.runStep, BoundParams: c.bound,
				Project: &rctx.Project{ID: "p", Checkout: "/work/p"}, Daemon: d}
			_, err := NewShellTool(ShellPlatformUnix).Run(tc, ToolCall{ID: "call-1", Name: ShellToolName,
				Input: `{"command":"ls","credentials":"none","files":"own","readable":["/data"]}`})
			require.NoError(t, err)
			require.NotEmpty(t, d.reqs)
			assert.Equal(t, c.want, d.reqs[0].OwnFiles)
			assert.Equal(t, c.want, d.reqs[0].SandboxWritable().Files, "and reaches the sandbox")
		})
	}
	for _, p := range []ShellParams{{Command: "ls", Files: "own"}, {Command: "ls", Credentials: "none", Files: "mine"}} {
		d, resp := runShellParams(t, p)
		assert.True(t, resp.IsError, "%+v", p)
		assert.Empty(t, d.reqs, "%+v", p)
	}
	d, _ := runShellParams(t, ShellParams{Command: "ls", Credentials: "none", Readable: []string{"/data"}})
	assert.Nil(t, d.reqs[0].OwnFiles, "readable alone changes nothing")
}

func TestRemoteClient_RefusesOwnFiles(t *testing.T) {
	c := daemon.NewRemoteClient(nil, "u")
	req := &daemon.RunCommandRequest{Command: "ls", Credentials: "none", OwnFiles: &credsandbox.OwnFiles{}}
	_, err := c.RunCommand(context.Background(), req)
	assert.ErrorContains(t, err, "files: own")
	_, err = c.StartBackground(context.Background(), daemon.WithCredentialsNone(req))
	assert.ErrorContains(t, err, "files: own")
}
