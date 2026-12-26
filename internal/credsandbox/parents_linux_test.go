// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// parentsHomeEnv names the fixture to the re-executed half of the nested test.
const parentsHomeEnv = "CREDSANDBOX_TEST_PARENTS_HOME"

// moveScript tries to rename each directory and to put another in its place.
func moveScript(dirs ...string) string {
	var b strings.Builder
	for _, d := range dirs {
		b.WriteString(`if out=$(mv -T '` + d + `' '` + d + `.moved' 2>&1); then echo "MOVED ` + d + `"; mkdir -p '` + d + `'; else echo "KEPT ` + d + `: $out"; fi` + "\n")
	}
	return b.String()
}

func assertKept(t *testing.T, out string, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		assert.Contains(t, out, "KEPT "+d+": ")
		assert.NotContains(t, out, "MOVED "+d+"\n")
		assert.NoDirExists(t, d+".moved")
	}
	assert.Equal(t, len(dirs), strings.Count(out, "Device or resource busy"), "refused by the kernel, not by a mistake here:\n%s", out)
}

// A read-only checkout is a mount point and stays at its path. So must the
// directories above it, which hold more than the checkout and stay writable.
func TestSandbox_DirectoriesAboveAReadOnlyCheckoutStayInPlace(t *testing.T) {
	requireSandbox(t)
	m := newMachine(t)
	team := filepath.Join(m.multi, "team")
	repo := filepath.Join(team, "c")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".git"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "README"), []byte("shared"), 0o644))
	env := []string{"PATH=/usr/bin:/bin", "HOME=" + m.home}
	plan := m.plan(m.wt, env)
	require.Contains(t, plan.ReadOnly, repo)

	out := runIn(t, &plan, m.wt, env, moveScript(repo, team, m.multi, m.projects)+`
echo x > '`+m.multi+`/new' && mv '`+m.multi+`/new' '`+m.multi+`/renamed' && mkdir '`+team+`/newdir' && echo STILL-WRITABLE
mv '`+m.multi+`/renamed' '`+team+`/across' && echo MOVED-ACROSS-BY-COPY
ln '`+team+`/across' '`+m.multi+`/linked' 2>&1 || echo NO-LINK-ACROSS`)
	assertKept(t, out, repo, team, m.multi, m.projects)
	assert.Contains(t, out, "STILL-WRITABLE")
	assert.Contains(t, out, "MOVED-ACROSS-BY-COPY")
	assert.Contains(t, out, "NO-LINK-ACROSS", "the price: they are mounts of their own")
	assert.FileExists(t, filepath.Join(team, "across"), "what the command writes beside a checkout is real")
	got, err := os.ReadFile(filepath.Join(repo, "README"))
	require.NoError(t, err)
	assert.Equal(t, "shared", string(got))
}

// A protected path reached through a linked directory: what the link leads to
// stays in place. A link cannot be a mount point, so the link itself does not.
func TestSandbox_TheTargetOfALinkedDirectoryStaysInPlace(t *testing.T) {
	requireSandbox(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	group, work := filepath.Join(root, "disk", "group"), filepath.Join(root, "work")
	require.NoError(t, os.MkdirAll(filepath.Join(group, "repo"), 0o755))
	require.NoError(t, os.MkdirAll(work, 0o755))
	link := filepath.Join(root, "group")
	require.NoError(t, os.Symlink(group, link))

	out := runIn(t, &Plan{ReadOnly: []string{filepath.Join(link, "repo")}}, work, []string{"PATH=/usr/bin:/bin"},
		moveScript(group, filepath.Dir(group)))
	assertKept(t, out, group, filepath.Dir(group))
}

func TestSandbox_AMissingDirectoryAboveAProtectedPathIsSkipped(t *testing.T) {
	requireSandbox(t)
	root := t.TempDir()
	work := filepath.Join(root, "work")
	require.NoError(t, os.MkdirAll(work, 0o755))
	out := runIn(t, &Plan{ReadOnly: []string{filepath.Join(root, "none", "group", "repo")}}, work, []string{"PATH=/usr/bin:/bin"}, "echo ran")
	assert.Contains(t, out, "ran")
	assert.NoDirExists(t, filepath.Join(root, "none"))
}

func TestSandbox_DirectoriesStayInPlaceInANestedSandbox(t *testing.T) {
	if home := os.Getenv(parentsHomeEnv); home != "" {
		requireSandbox(t)
		out := runIn(t, parentsPlan(home), filepath.Join(home, "work"), []string{"PATH=/usr/bin:/bin"}, "echo INNER; "+moveScript(filepath.Join(home, "group")))
		t.Log(out)
		return
	}
	requireSandbox(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	group, empty := filepath.Join(home, "group"), filepath.Join(home, "work", "empty")
	require.NoError(t, os.MkdirAll(filepath.Join(group, "repo"), 0o755))
	require.NoError(t, os.MkdirAll(empty, 0o755)) // for TestMain's check of what tests leave
	// The outer sandbox's /tmp is private, and go test builds this binary there.
	self, err := os.ReadFile(selfPath(t))
	require.NoError(t, err)
	bin := filepath.Join(home, "work", "credsandbox.test")
	require.NoError(t, os.WriteFile(bin, self, 0o755))

	cmd := exec.Command(bin, "-test.v", "-test.run=^"+t.Name()+"$")
	cmd.Dir = empty
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, parentsHomeEnv + "=" + home, RequiredEnv + "=" + os.Getenv(RequiredEnv)}
	require.Empty(t, Apply(cmd, selfPath(t), *parentsPlan(home)))
	b, err := cmd.CombinedOutput()
	out := string(b)
	require.NoError(t, err, "%s", out)
	if strings.Contains(out, "--- SKIP") {
		t.Skipf("skipped inside the outer sandbox:\n%s", out)
	}
	assert.Contains(t, out, "INNER")
	assertKept(t, out, group)
}

func parentsPlan(home string) *Plan {
	return &Plan{ReadOnly: []string{filepath.Join(home, "group", "repo")}}
}

func TestParentsOf_IsEveryDirectoryAboveWhatExists(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	a, b := filepath.Join(root, "g", "a"), filepath.Join(root, "g", "b")
	require.NoError(t, os.MkdirAll(a, 0o755))
	require.NoError(t, os.MkdirAll(b, 0o755))
	got := parentsOf([]string{a, b, filepath.Join(root, "none", "c")})
	require.GreaterOrEqual(t, len(got), 3)
	assert.Equal(t, []string{filepath.Join(root, "g"), root, filepath.Dir(root)}, got[:3])
	assert.NotContains(t, got, filepath.Join(root, "none"))
	assert.NotContains(t, got, "/")
}
