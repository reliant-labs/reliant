// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/rctx"
)

type requestRecordingDaemon struct {
	daemon.Client
	reqs []daemon.RunCommandRequest
}

func (d *requestRecordingDaemon) RunCommand(_ context.Context, req *daemon.RunCommandRequest) (*daemon.CommandResult, error) {
	d.reqs = append(d.reqs, *req)
	return &daemon.CommandResult{}, nil
}

func (d *requestRecordingDaemon) StartBackground(_ context.Context, req *daemon.RunCommandRequest) (string, error) {
	d.reqs = append(d.reqs, *req)
	return "proc-1", nil
}

func runShellParams(t *testing.T, p ShellParams) (*requestRecordingDaemon, ToolResponse) {
	t.Helper()
	d := &requestRecordingDaemon{}
	tc := &rctx.ToolContext{Context: context.Background(), ChatID: "chat-1", Project: &rctx.Project{ID: "p", Checkout: "/work/p"}, Daemon: d}
	resp, err := (&shellTool{}).Execute(tc, p)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	return d, resp
}

func TestShellTool_CredentialsNoneReachesTheDaemon(t *testing.T) {
	for _, bg := range []bool{false, true} {
		d, resp := runShellParams(t, ShellParams{Command: "git push", Credentials: "none", RunInBackground: bg,
			Env: map[string]string{"GH_TOKEN": "ghp_from_params", "KEEP": "1"}})
		if resp.IsError || len(d.reqs) != 1 {
			t.Fatalf("background=%v: resp=%+v reqs=%d", bg, resp, len(d.reqs))
		}
		req := d.reqs[0]
		if req.Credentials != "none" {
			t.Errorf("background=%v: Credentials = %q, want none", bg, req.Credentials)
		}
		// A daemon that predates the field applies env and ignores Credentials:
		// the neutral assignments must already be in it, and a caller's own
		// GH_TOKEN must not survive into it.
		if v, ok := req.Env["GH_TOKEN"]; !ok || v != "" {
			t.Errorf("background=%v: env GH_TOKEN = %q (set=%v), want an explicit empty value", bg, v, ok)
		}
		if req.Env["GIT_TERMINAL_PROMPT"] != "0" || req.Env["KEEP"] != "1" {
			t.Errorf("background=%v: env = %v", bg, req.Env)
		}
		raw, _ := json.Marshal(req)
		if strings.Contains(string(raw), "ghp_from_params") {
			t.Errorf("background=%v: the caller's token went onto the wire: %s", bg, raw)
		}
	}
}

// The run's CPU weight (server-built, rctx.CPUWeight) reaches the daemon with
// the command, foreground and background, for its cgroup; a call whose run
// declared none sends none.
func TestShellTool_SendsTheRunsCPUWeight(t *testing.T) {
	for _, bg := range []bool{false, true} {
		d := &requestRecordingDaemon{}
		tc := &rctx.ToolContext{Context: context.Background(), ChatID: "chat-1", Project: &rctx.Project{ID: "p", Checkout: "/work/p"}, Daemon: d, CPUWeight: 600}
		if _, err := (&shellTool{}).Execute(tc, ShellParams{Command: "ls", RunInBackground: bg}); err != nil {
			t.Fatal(err)
		}
		if len(d.reqs) != 1 || d.reqs[0].CPUWeight != 600 {
			t.Fatalf("background=%v: requests %+v, want one with cpu weight 600", bg, d.reqs)
		}
	}
	d, _ := runShellParams(t, ShellParams{Command: "ls"})
	raw, _ := json.Marshal(d.reqs[0])
	if strings.Contains(string(raw), `"cpu_weight"`) {
		t.Fatalf("a call whose run declared no weight sent one: %s", raw)
	}
}

// The run's CPU tier (server-built, rctx.CPUTier) reaches the daemon the same
// way; a call whose run has none sends none.
func TestShellTool_SendsTheRunsCPUTier(t *testing.T) {
	for _, bg := range []bool{false, true} {
		d := &requestRecordingDaemon{}
		tc := &rctx.ToolContext{Context: context.Background(), ChatID: "chat-1", Project: &rctx.Project{ID: "p", Checkout: "/work/p"}, Daemon: d, CPUTier: "pr"}
		if _, err := (&shellTool{}).Execute(tc, ShellParams{Command: "ls", RunInBackground: bg}); err != nil {
			t.Fatal(err)
		}
		if len(d.reqs) != 1 || d.reqs[0].CPUTier != "pr" {
			t.Fatalf("background=%v: requests %+v, want one with cpu tier pr", bg, d.reqs)
		}
	}
	d, _ := runShellParams(t, ShellParams{Command: "ls"})
	raw, _ := json.Marshal(d.reqs[0])
	if strings.Contains(string(raw), `"cpu_tier"`) {
		t.Fatalf("a call whose run has no tier sent one: %s", raw)
	}
}

func TestShellTool_DefaultSendsNoCredentialsSetting(t *testing.T) {
	d, _ := runShellParams(t, ShellParams{Command: "ls", Env: map[string]string{"A": "b"}})
	// The caller's env, plus the chat the command runs for (ChatIDEnv) and
	// its project (ProjectIDEnv).
	if got := d.reqs[0]; got.Credentials != "" || len(got.Env) != 3 || got.Env["A"] != "b" || got.Env[ChatIDEnv] == "" || got.Env[ProjectIDEnv] == "" {
		t.Fatalf("the default request changed: %+v", got)
	}
}

// Every command a chat runs names the chat's project in RELIANT_PROJECT_ID,
// in the foreground and the background and with credentials none alike: it
// is not a credential, and forge records it as the source of what it ships.
func TestShellTool_ChatEnvironmentNamesTheProject(t *testing.T) {
	for _, tc := range []struct {
		name string
		p    ShellParams
	}{
		{"foreground", ShellParams{Command: "reliant forge env deploy prod"}},
		{"background", ShellParams{Command: "reliant forge env deploy prod", RunInBackground: true}},
		{"credentials none", ShellParams{Command: "reliant forge env deploy prod", Credentials: "none"}},
	} {
		d, resp := runShellParams(t, tc.p)
		if resp.IsError || len(d.reqs) != 1 {
			t.Fatalf("%s: resp=%+v reqs=%d", tc.name, resp, len(d.reqs))
		}
		if got := d.reqs[0].Env[ProjectIDEnv]; got != "p" {
			t.Errorf("%s: %s = %q, want the chat's project id %q", tc.name, ProjectIDEnv, got, "p")
		}
		if got := d.reqs[0].Env[ChatIDEnv]; got != "chat-1" {
			t.Errorf("%s: %s = %q, want chat-1", tc.name, ChatIDEnv, got)
		}
	}
}

func TestShellTool_UnknownCredentialsIsRefused(t *testing.T) {
	d, resp := runShellParams(t, ShellParams{Command: "git push", Credentials: "nne"})
	if !resp.IsError || len(d.reqs) != 0 {
		t.Fatalf("a typo must refuse the command, not run it with credentials: resp=%+v reqs=%d", resp, len(d.reqs))
	}
}

// The model is never shown `credentials` when a workflow binds it, and cannot
// override it.
func TestShellTool_CredentialsIsBindable(t *testing.T) {
	tool := NewShellTool(ShellPlatformUnknown)
	bound, err := BindTool(tool, Bindings{"credentials": LiteralBinding("none")})
	if err != nil {
		t.Fatalf("binding credentials: %v", err)
	}
	if strings.Contains(string(mustSchema(t, bound)), `"credentials"`) {
		t.Fatal("a bound credentials parameter is still in the schema the model sees")
	}
	if _, err := ApplyBindings("shell", `{"command":"ls","credentials":"inherit"}`, bound.(BindableTool).Bindings()); err == nil {
		t.Fatal("a call that overrides a bound credentials must be refused")
	}
	merged, err := ApplyBindings("shell", `{"command":"ls"}`, bound.(BindableTool).Bindings())
	if err != nil || !strings.Contains(merged, `"credentials":"none"`) {
		t.Fatalf("bound value was not merged: %q, %v", merged, err)
	}
}

func mustSchema(t *testing.T, tool Tool) []byte {
	t.Helper()
	raw, err := json.Marshal(tool.ParamSchema())
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
