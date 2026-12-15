// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/models/message"
)

func toolCallTurn(calls ...string) message.Message {
	m := message.Message{Role: message.Assistant}
	for _, input := range calls {
		m.Parts = append(m.Parts, message.ToolCall{ID: "c", Name: "tool", Input: input})
	}
	return m
}

var scopeKeys = []string{"control-plane", "forge", "landing-page", "reliant", "status"}

var scopeRepos = []*core.Repo{
	{Name: "control-plane", RelativePath: "control-plane"},
	{Name: "forge", RelativePath: "forge"},
	{Name: "landing-page", RelativePath: "landing-page"},
	{Name: "reliant", RelativePath: "reliant"},
	{Name: "status", RelativePath: "status"},
}

// A thread works in the repo its working directory is inside, and in every
// repo its tool calls named or reached: by `repo`, by a path, or in a shell
// command.
func TestReposWorkedIn(t *testing.T) {
	t.Parallel()
	const root = "/home/u/projects/acme"

	cases := []struct {
		name       string
		workingDir string
		history    []message.Message
		want       []string
	}{
		{"nothing yet", root, nil, []string{}},
		{"working directory inside a repo", root + "/reliant", nil, []string{"reliant"}},
		{"a worktree of the whole project, inside a repo", "/wt/feature/forge", nil, []string{"forge"}},
		{"repo parameter by name", root, []message.Message{toolCallTurn(`{"repo":"control-plane","command":"go build ./..."}`)}, []string{"control-plane"}},
		{"absolute file path", root, []message.Message{toolCallTurn(`{"file_path":"` + root + `/forge/internal/x.go"}`)}, []string{"forge"}},
		{"relative path", root, []message.Message{toolCallTurn(`{"path":"status/src/app.tsx"}`)}, []string{"status"}},
		{"sibling file from a repo", root + "/reliant", []message.Message{toolCallTurn(`{"file_path":"../forge/reliant.md"}`)}, []string{"forge", "reliant"}},
		{"sibling cd from a repo", root + "/reliant", []message.Message{toolCallTurn(`{"command":"cd ../forge && go test ./..."}`)}, []string{"forge", "reliant"}},
		{"sibling git -C from a repo", root + "/reliant", []message.Message{toolCallTurn(`{"command":"git -C ../forge status"}`)}, []string{"forge", "reliant"}},
		{"sibling command path from a repo", root + "/reliant", []message.Message{toolCallTurn(`{"command":"cat ../forge/reliant.md"}`)}, []string{"forge", "reliant"}},
		{"repo selector stays project relative", root + "/reliant", []message.Message{toolCallTurn(`{"repo":"forge","command":"go test ./..."}`)}, []string{"forge", "reliant"}},
		{"repo path selector stays project relative", root + "/reliant", []message.Message{toolCallTurn(`{"repo":"forge/internal"}`)}, []string{"forge", "reliant"}},
		{"path inside current repo is not a sibling", root + "/reliant", []message.Message{toolCallTurn(`{"path":"forge/reliant.md"}`)}, []string{"reliant"}},
		{"parent path outside the project", root + "/reliant", []message.Message{toolCallTurn(`{"file_path":"../../forge/reliant.md"}`)}, []string{"reliant"}},
		{"cd in a shell command", root, []message.Message{toolCallTurn(`{"command":"cd landing-page && npm test"}`)}, []string{"landing-page"}},
		{"git -C", root, []message.Message{toolCallTurn(`{"command":"git -C reliant status"}`)}, []string{"reliant"}},
		{"a path in a shell command", root, []message.Message{toolCallTurn(`{"command":"rg -n foo forge/internal/cli | head"}`)}, []string{"forge"}},
		{"a CLI named like a repo is not the repo", root, []message.Message{toolCallTurn(`{"command":"reliant forge lint --quiet"}`)}, []string{}},
		{"a path outside the project", root, []message.Message{toolCallTurn(`{"file_path":"/etc/forge/x"}`)}, []string{}},
		{"nested objects and lists", root, []message.Message{toolCallTurn(`{"edits":[{"file_path":"reliant/a.go"},{"file_path":"forge/b.go"}]}`)}, []string{"forge", "reliant"}},
		{"unparseable input is skipped", root, []message.Message{toolCallTurn(`{not json`)}, []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			workingDir := tc.workingDir
			checkoutPath := root
			if workingDir != root && !strings.HasPrefix(workingDir, root) {
				checkoutPath = "/wt/feature"
			}
			got := reposWorkedIn(tc.history, scopeKeys, scopeRepos, root, checkoutPath, workingDir)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestReposWorkedIn_Worktree(t *testing.T) {
	t.Parallel()
	for _, input := range []string{
		`{"file_path":"forge/reliant.md"}`,
		`{"file_path":"/wt/feature/forge/reliant.md"}`,
		`{"file_path":"/p/forge/reliant.md"}`,
	} {
		got := reposWorkedIn([]message.Message{toolCallTurn(input)},
			scopeKeys, scopeRepos, "/p", "/wt/feature", "/wt/feature")
		assert.Equal(t, []string{"forge"}, got, input)
	}
	got := reposWorkedIn([]message.Message{toolCallTurn(`{"file_path":"../forge/reliant.md"}`)},
		scopeKeys, scopeRepos, "/p", "/wt/feature", "/wt/feature/reliant")
	assert.Equal(t, []string{"forge", "reliant"}, got)

	got = reposWorkedIn([]message.Message{toolCallTurn(`{"file_path":"forge/reliant.md"}`)},
		scopeKeys, scopeRepos, "/p", "/wt/feature", "/wt/feature/reliant")
	assert.Equal(t, []string{"reliant"}, got, "tool working directory is not a checkout root")
}

// A repo nested in another wins over the repo that contains it.
func TestReposWorkedIn_NestedRepoWins(t *testing.T) {
	t.Parallel()
	got := reposWorkedIn([]message.Message{toolCallTurn(`{"path":"apps/web/src/x.ts"}`)},
		[]string{"apps", "apps/web"}, nil, "/p", "/p", "/p")
	assert.Equal(t, []string{"apps/web"}, got)
}

type fakeMemoryRepos struct {
	recorded []string
	err      error
}

func (f *fakeMemoryRepos) RecordThreadMemoryRepos(_ context.Context, _, _ string, repos []string) ([]string, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.recorded = unionSorted(f.recorded, repos)
	return f.recorded, nil
}

// The full set is what the thread worked in before and what it works in now;
// a failed record falls back to the history, never fails the turn.
func TestFullMemoryRepos(t *testing.T) {
	t.Parallel()
	store := &fakeMemoryRepos{}
	a := &CallLLMActivity{memoryRepos: store}
	ctx := context.Background()

	assert.Equal(t, []string{"reliant"}, a.fullMemoryRepos(ctx, "chat", "thread", []string{"reliant"}))
	assert.Equal(t, []string{"forge", "reliant"}, a.fullMemoryRepos(ctx, "chat", "thread", []string{"forge"}),
		"a repo worked in once stays full after the history stops showing it (compaction)")
	assert.Equal(t, []string{"forge", "reliant"}, a.fullMemoryRepos(ctx, "chat", "thread", nil))

	store.err = errors.New("db down")
	assert.Equal(t, []string{"status"}, a.fullMemoryRepos(ctx, "chat", "thread", []string{"status"}))
	assert.NotNil(t, (&CallLLMActivity{}).fullMemoryRepos(ctx, "chat", "thread", nil),
		"never nil: nil means every repo in full")
}
