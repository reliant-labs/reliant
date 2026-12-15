// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"path"
	"sort"
	"strings"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/models/message"
)

// fullMemoryRepos is the set of repos this turn carries the memory of in
// full: the ones the thread worked in before (recorded) and the ones its
// history shows it working in now. Never nil, so the caller can tell "none
// yet" from "every repo". A failed read or write falls back to what the
// history shows: the turn goes ahead with less memory, never fails.
func (a *CallLLMActivity) fullMemoryRepos(ctx context.Context, chatID, thread string, workedIn []string) []string {
	if workedIn == nil {
		workedIn = []string{}
	}
	if a.memoryRepos == nil || thread == "" {
		return workedIn
	}
	recorded, err := a.memoryRepos.RecordThreadMemoryRepos(ctx, chatID, thread, workedIn)
	if err != nil {
		logging.WarnContext(ctx, "[CallLLM] Could not record the repos this thread works in; using its history alone",
			"chatID", chatID, "thread", thread, "error", err)
		return workedIn
	}
	return unionSorted(recorded, workedIn)
}

func unionSorted(a, b []string) []string {
	set := make(map[string]bool, len(a)+len(b))
	out := make([]string, 0, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, s := range list {
			if !set[s] {
				set[s] = true
				out = append(out, s)
			}
		}
	}
	sort.Strings(out)
	return out
}

// repoPathKeys are the tool parameters that name a file or directory.
var repoPathKeys = map[string]bool{
	"path": true, "paths": true, "file_path": true, "file": true, "files": true, "filename": true,
	"target_file": true, "source_file": true, "notebook_path": true,
	"working_dir": true, "workdir": true, "cwd": true, "dir": true, "directory": true,
}

// repoCommandKeys are the tool parameters holding a shell command line.
var repoCommandKeys = map[string]bool{"command": true, "cmd": true}

// reposWorkedIn returns the nested repos (keys of the project's repo
// memories) a thread works in, sorted: the repo its working directory is
// inside, and every repo one of its tool calls named (a `repo` parameter, by
// repo name or path) or reached (a path parameter under the repo, or a path
// under it in a shell command). It reads only what the history holds; an
// over-match costs a repo's memory in tokens, never a wrong answer.
func reposWorkedIn(history []message.Message, memoryKeys []string, repos []*core.Repo, projectPath, checkoutPath, workingDir string) []string {
	m := newRepoMatcher(memoryKeys, repos, projectPath, checkoutPath, workingDir)
	if len(m.keys) == 0 {
		return []string{}
	}
	found := map[string]bool{}
	if k, ok := m.absolute(workingDir); ok {
		found[k] = true
	}
	for i := range history {
		for _, tc := range history[i].ToolCalls() {
			var input any
			if json.Unmarshal([]byte(tc.Input), &input) != nil {
				continue
			}
			m.walk("", input, found)
		}
	}
	out := make([]string, 0, len(found))
	for k := range found {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

type repoMatcher struct {
	// keys are the repos' relative paths, "/"-separated, longest first so a
	// nested repo wins over the repo that contains it.
	keys []string
	// original maps a normalized key back to the repo memory's own key.
	original map[string]string
	// names maps a repo's name (the `repo` parameter's value) to its key.
	names        map[string]string
	projectPath  string
	checkoutPath string // effective checkout root, not a tool's subdirectory
	workingDir   string
}

func newRepoMatcher(memoryKeys []string, repos []*core.Repo, projectPath, checkoutPath, workingDir string) repoMatcher {
	m := repoMatcher{
		original: map[string]string{}, names: map[string]string{},
		projectPath:  path.Clean(normalizeSlashes(projectPath)),
		checkoutPath: path.Clean(normalizeSlashes(checkoutPath)),
		workingDir:   path.Clean(normalizeSlashes(workingDir)),
	}
	if checkoutPath == "" {
		m.checkoutPath = m.projectPath
	}
	if workingDir == "" {
		m.workingDir = m.checkoutPath
	}
	for _, k := range memoryKeys {
		n := normalizeSlashes(k)
		n = strings.Trim(path.Clean(n), "/")
		if n == "" || n == "." {
			continue
		}
		m.keys = append(m.keys, n)
		m.original[n] = k
	}
	sort.Slice(m.keys, func(i, j int) bool {
		if len(m.keys[i]) != len(m.keys[j]) {
			return len(m.keys[i]) > len(m.keys[j])
		}
		return m.keys[i] < m.keys[j]
	})
	for _, r := range repos {
		if r == nil || r.Name == "" {
			continue
		}
		if k, ok := m.relative(r.RelativePath); ok {
			m.names[r.Name] = k
		}
	}
	return m
}

func normalizeSlashes(p string) string { return strings.ReplaceAll(p, `\`, "/") }

func (m repoMatcher) walk(key string, v any, found map[string]bool) {
	switch val := v.(type) {
	case map[string]any:
		for k, child := range val {
			m.walk(k, child, found)
		}
	case []any:
		for _, child := range val {
			m.walk(key, child, found)
		}
	case string:
		switch {
		case key == "repo":
			if k, ok := m.names[val]; ok {
				found[k] = true
			} else if k, ok := m.relative(val); ok {
				found[k] = true
			}
		case repoPathKeys[key]:
			if k, ok := m.anyPath(val); ok {
				found[k] = true
			}
		case repoCommandKeys[key]:
			m.command(val, found)
		}
	}
}

// command finds repos in a shell command line: a path under one (absolute,
// or relative with a slash after the repo), or a bare repo after `cd`,
// `pushd` or `-C` (git -C <repo>). A bare word elsewhere is not a path: the
// `forge` in `reliant forge lint` is a command, not the forge repo.
func (m repoMatcher) command(cmd string, found map[string]bool) {
	tokens := strings.FieldsFunc(cmd, func(r rune) bool {
		switch r {
		case ' ', '\t', '\n', '\r', ';', '&', '|', '(', ')', '<', '>', '\'', '"', '`', '=':
			return true
		}
		return false
	})
	for i, t := range tokens {
		t = normalizeSlashes(t)
		isPath := strings.Contains(t, "/")
		if i > 0 {
			switch tokens[i-1] {
			case "cd", "pushd", "-C":
				isPath = true
			}
		}
		if isPath {
			if k, ok := m.anyPath(t); ok {
				found[k] = true
			}
		}
	}
}

func (m repoMatcher) anyPath(p string) (string, bool) {
	p = normalizeSlashes(strings.TrimSpace(p))
	if p == "" {
		return "", false
	}
	if strings.HasPrefix(p, "/") || (len(p) > 2 && p[1] == ':') {
		return m.absolute(p)
	}
	return m.absolute(path.Join(m.workingDir, p))
}

// absolute matches repository roots in both the main and effective checkouts.
func (m repoMatcher) absolute(p string) (string, bool) {
	p = normalizeSlashes(p)
	if p == "" {
		return "", false
	}
	p = path.Clean(p)
	for _, k := range m.keys {
		for _, checkout := range []string{m.projectPath, m.checkoutPath} {
			root := path.Join(checkout, k)
			if p == root || strings.HasPrefix(p, root+"/") {
				return m.original[k], true
			}
		}
	}
	return "", false
}

// relative matches a path relative to the project root: the repo itself or
// anything under it.
func (m repoMatcher) relative(p string) (string, bool) {
	p = strings.TrimPrefix(normalizeSlashes(strings.TrimSpace(p)), "./")
	if p == "" {
		return "", false
	}
	p = path.Clean(p)
	for _, k := range m.keys {
		if p == k || strings.HasPrefix(p, k+"/") {
			return m.original[k], true
		}
	}
	return "", false
}
