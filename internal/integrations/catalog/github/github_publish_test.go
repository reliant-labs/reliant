// Copyright (c) 2026 Reliant Labs

package github_test

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/catalog"
)

// Opening a pull request with no checkout: ref.create, content.put, then
// pr.create. Request and response shapes are GitHub's (docs.github.com/en/rest/
// git/refs#create-a-reference and repos/contents#create-or-update-file-contents,
// API version 2022-11-28).

const baseSHA = "6dcb09b5b57875f334f61aebed695e2e4193db5e"

func TestRefCreateMakesABranch(t *testing.T) {
	f := newFake(t)
	f.on("POST", "/repos/acme/site/git/refs", jsonReply(201, `{
	  "ref": "refs/heads/blog/launch-week", "node_id": "REF_1",
	  "url": "https://api.github.com/repos/acme/site/git/refs/heads/blog/launch-week",
	  "object": {"type": "commit", "sha": "`+baseSHA+`", "url": "https://api.github.com/repos/acme/site/git/commits/`+baseSHA+`"}}`))
	out := data(t, f.run("ref.create", map[string]any{"owner": "acme", "repo": "site", "branch": "blog/launch-week", "sha": baseSHA}))

	req := f.only()
	assert.Equal(t, "POST", req.Method)
	assert.Equal(t, "/repos/acme/site/git/refs", req.Path)
	assertGitHubHeaders(t, req)
	assert.Equal(t, map[string]any{"ref": "refs/heads/blog/launch-week", "sha": baseSHA}, req.Body, "always a branch: never a tag")
	assert.Equal(t, map[string]any{
		"branch": "blog/launch-week", "ref": "refs/heads/blog/launch-week", "sha": baseSHA,
		"node_id": "REF_1", "html_url": "https://github.com/acme/site/tree/blog/launch-week",
	}, out)
}

// A branch that already exists is a 422 error result, never a silent
// success: a publisher names the branch after what it publishes, so the
// error is how it learns the post already has one.
func TestRefCreateOfAnExistingBranchIsAnError(t *testing.T) {
	f := newFake(t)
	f.on("POST", "/repos/acme/site/git/refs", jsonReply(422, `{"message": "Reference already exists", "status": "422"}`))
	res := f.run("ref.create", map[string]any{"owner": "acme", "repo": "site", "branch": "blog/launch-week", "sha": baseSHA})
	assert.True(t, res.IsError)
	assert.False(t, res.Retryable)
	assert.Contains(t, res.Content, "Reference already exists")
	assert.Equal(t, "POST", f.only().Method, "never update an existing ref with PATCH")
}

func TestRefCreateRefusesForce(t *testing.T) {
	f := newFake(t)
	_, err := f.try("ref.create", map[string]any{
		"owner": "acme", "repo": "site", "branch": "main", "sha": baseSHA, "force": true,
	})
	assert.Error(t, err)
	assert.Empty(t, f.requests(), "force is not a supported input, even on an existing branch")
}

func TestRefCreateRefusesABadBranchOrSha(t *testing.T) {
	f := newFake(t)
	for _, p := range []map[string]any{
		{"owner": "acme", "repo": "site", "branch": "../main", "sha": baseSHA},
		{"owner": "acme", "repo": "site", "branch": "blog//x", "sha": baseSHA},
		{"owner": "acme", "repo": "site", "branch": "/main", "sha": baseSHA},
		{"owner": "acme", "repo": "site", "branch": "blog post", "sha": baseSHA},
		{"owner": "acme", "repo": "site", "branch": "refs/tags/v1", "sha": "main"},
		{"owner": "acme", "repo": "site", "branch": "blog", "sha": "abc"},
	} {
		_, err := f.try("ref.create", p)
		assert.Error(t, err, "%v", p)
	}
	assert.Empty(t, f.requests())
}

func TestContentPutCreatesAFileOnABranch(t *testing.T) {
	post := "---\ntitle: Launch wéek\n---\n\nToday we ship.\n"
	f := newFake(t)
	f.on("PUT", "/repos/acme/site/contents/content/blog/launch-week.md", jsonReply(201, `{
	  "content": {"name": "launch-week.md", "path": "content/blog/launch-week.md",
	    "sha": "95b966ae1c166bd92f8ae7d1c313e738c731dfc3", "size": 40,
	    "html_url": "https://github.com/acme/site/blob/blog/launch-week/content/blog/launch-week.md"},
	  "commit": {"sha": "7638417db6d59f3c431d3e1f261cc637155684cd", "node_id": "C_1",
	    "html_url": "https://github.com/acme/site/commit/7638417db6d59f3c431d3e1f261cc637155684cd",
	    "message": "Add the launch week post"}}`))
	out := data(t, f.run("content.put", map[string]any{
		"owner": "acme", "repo": "site", "path": "content/blog/launch-week.md",
		"content": post, "message": "Add the launch week post", "branch": "blog/launch-week",
	}))

	req := f.only()
	assert.Equal(t, "PUT", req.Method)
	assert.Equal(t, "/repos/acme/site/contents/content%2Fblog%2Flaunch-week.md", req.Path, "the path is one escaped segment; GitHub decodes %2F")
	assertGitHubHeaders(t, req)
	assert.Equal(t, map[string]any{
		"message": "Add the launch week post",
		"content": base64.StdEncoding.EncodeToString([]byte(post)),
		"branch":  "blog/launch-week",
	}, req.Body, "no sha for a new file")
	assert.Equal(t, map[string]any{
		"path": "content/blog/launch-week.md", "sha": "95b966ae1c166bd92f8ae7d1c313e738c731dfc3",
		"html_url":   "https://github.com/acme/site/blob/blog/launch-week/content/blog/launch-week.md",
		"commit_sha": "7638417db6d59f3c431d3e1f261cc637155684cd",
		"commit_url": "https://github.com/acme/site/commit/7638417db6d59f3c431d3e1f261cc637155684cd",
		"node_id":    "C_1",
		"created":    true,
	}, out)
}

func TestContentPutReplacesAFileBySha(t *testing.T) {
	f := newFake(t)
	f.on("PUT", "/repos/acme/site/contents/README.md", jsonReply(200, `{
	  "content": {"path": "README.md", "sha": "aaaa1c166bd92f8ae7d1c313e738c731dfc3aaaa", "html_url": "https://github.com/acme/site/blob/main/README.md"},
	  "commit": {"sha": "bbbb17db6d59f3c431d3e1f261cc637155684cd0", "html_url": "https://github.com/acme/site/commit/bbbb"}}`))
	out := data(t, f.run("content.put", map[string]any{
		"owner": "acme", "repo": "site", "path": "README.md", "content": "",
		"message": "Empty it", "sha": "95b966ae1c166bd92f8ae7d1c313e738c731dfc3",
	}))
	req := f.only()
	assert.Equal(t, map[string]any{"message": "Empty it", "content": "", "sha": "95b966ae1c166bd92f8ae7d1c313e738c731dfc3"}, req.Body)
	assert.Equal(t, false, out["created"])
	assert.Equal(t, "aaaa1c166bd92f8ae7d1c313e738c731dfc3aaaa", out["sha"])
}

// A stale sha is a conflict: not retryable, and the message says what to do.
func TestContentPutConflictIsNotRetryable(t *testing.T) {
	f := newFake(t)
	f.on("PUT", "/repos/acme/site/contents/README.md", jsonReply(409, `{"message": "README.md does not match 95b966ae", "status": "409"}`))
	res := f.run("content.put", map[string]any{
		"owner": "acme", "repo": "site", "path": "README.md", "content": "x", "message": "m", "sha": "95b966ae1c166bd92f8ae7d1c313e738c731dfc3",
	})
	assert.True(t, res.IsError)
	assert.False(t, res.Retryable)
	assert.Contains(t, res.Content, "does not match")
	assert.Contains(t, res.Content, "current sha")
}

func TestContentPutRefusesTraversal(t *testing.T) {
	f := newFake(t)
	for _, path := range []string{"..", "../etc/passwd", "blog/../../x", "/abs", "blog//x", "blog/", ""} {
		_, err := f.try("content.put", map[string]any{"owner": "acme", "repo": "site", "path": path, "content": "x", "message": "m"})
		assert.Error(t, err, "%q", path)
	}
	assert.Empty(t, f.requests())
}

// Writing is a workflow step, never an agent tool: an agent drafts, a step
// with the run's inputs commits.
func TestRepositoryWritesAreNotAgentTools(t *testing.T) {
	resolved, err := catalog.MustBuiltin().Resolve("github/user.get@1")
	require.NoError(t, err)
	for _, a := range resolved.Manifest.GetActions() {
		switch a.GetId() {
		case "ref.create", "content.put":
			assert.True(t, a.GetMutates(), a.GetId())
			assert.False(t, a.GetTool().GetExpose(), "%s is workflow-only", a.GetId())
		}
	}
}
