// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// Exercise the copyable guide's actual prepare command and gate configuration:
// mocked workflow scenarios cannot catch /tmp disappearing at sandbox creation.
func TestSandbox_PRCIGuidePrepareToGate(t *testing.T) {
	testkit.Slow(t, "reads the guide and runs git worktree preparation and a real Linux sandbox")
	requireSandbox(t)
	raw, err := os.ReadFile("../../docs/guides/workflows/run-ci-and-review-on-your-machines.mdx")
	require.NoError(t, err)
	_, block, ok := strings.Cut(string(raw), "```yaml .reliant/workflows/pr-ci.yaml\n")
	require.True(t, ok)
	block, _, ok = strings.Cut(block, "    ```")
	require.True(t, ok)
	var workflow struct {
		Nodes []struct {
			ID          string `yaml:"id"`
			Command     string `yaml:"command"`
			WorkDir     string `yaml:"work_dir"`
			Credentials string `yaml:"credentials"`
		} `yaml:"nodes"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(block), &workflow))
	commands := map[string]string{}
	gateDir := ""
	for _, node := range workflow.Nodes {
		commands[node.ID] = node.Command
		if node.ID == "gate" {
			gateDir = node.WorkDir
			require.Equal(t, "none", node.Credentials)
		}
	}
	require.NotEmpty(t, commands["prepare"])
	require.Equal(t, "{{ inputs.gate_command }}", commands["gate"])
	require.Equal(t, "{{ nodes.prepare.stdout.trim() }}/src", gateDir)

	// Separate host temp roots reproduce prepare running outside gate's initial
	// checkout. Force /tmp even on hosts whose TMPDIR points elsewhere.
	repo, err := os.MkdirTemp("/tmp", "pr-ci-origin-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(repo) })
	git := func(input string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com")
		cmd.Stdin = strings.NewReader(input)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return strings.TrimSpace(string(out))
	}
	git("", "init", "-q")
	tree := git("", "mktree")
	head := git("", "commit-tree", tree, "-m", "fixture")
	git("", "update-ref", "refs/pull/42/head", head)
	git("", "remote", "add", "origin", repo)
	prepare := exec.Command("bash", "-c", strings.NewReplacer(
		"{{ workflow.id }}", "test", "{{ inputs.pr_number }}", "42", "{{ inputs.head_sha }}", head,
	).Replace(commands["prepare"]))
	prepare.Dir = repo
	prepare.Env = append(os.Environ(), "TMPDIR=/tmp")
	out, err := prepare.Output()
	require.NoError(t, err)
	prepared := strings.TrimSpace(string(out))
	t.Cleanup(func() { _ = os.RemoveAll(prepared) })

	gate := exec.Command("bash", "-c", strings.ReplaceAll(commands["gate"], "{{ inputs.gate_command }}", "pwd -P; echo built > gate-result"))
	gate.Dir = strings.ReplaceAll(gateDir, "{{ nodes.prepare.stdout.trim() }}", prepared)
	gate.Env = []string{"PATH=" + os.Getenv("PATH")} //nolint:forbidigo // the test's own PATH for the command under test
	require.Empty(t, Apply(gate, selfPath(t), Plan{}))
	out, err = gate.CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.Contains(t, string(out), filepath.Join(prepared, "src"))
	result, err := os.ReadFile(filepath.Join(prepared, "src", "gate-result"))
	require.NoError(t, err)
	require.Equal(t, "built\n", string(result))
}
