// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The default plan in a real sandbox: a credentials-none command cannot read
// the vendor CLIs' sign-ins, and nothing is said about them on its stderr.
func TestSandbox_HidesVendorSignIns(t *testing.T) {
	requireSandbox(t)
	home := fakeHome(t)
	signIns := []string{".gemini/oauth_creds.json", ".config/cursor/auth.json", ".cursor/cli-config.json", ".cursor/mcp.json", ".copilot/config.json"}
	for _, rel := range signIns {
		p := filepath.Join(home, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte("signed-in "+rel), 0o600))
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("FORGE_HOME", "")

	for _, dir := range []string{"work", ".cursor/worktrees/app"} {
		t.Run(dir, func(t *testing.T) {
			cwd := filepath.Join(home, dir)
			require.NoError(t, os.MkdirAll(cwd, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(cwd, "a.txt"), []byte("work"), 0o600))
			cmd := exec.Command("bash", "-c", `
for f in `+strings.Join(signIns, " ")+`; do
  cat "$HOME/$f" 2>/dev/null && echo " LEAK $f"
done
cat a.txt`)
			cmd.Dir = cwd
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home} //nolint:forbidigo // the test's own PATH for the command under test
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			require.Empty(t, Apply(cmd, selfPath(t), DefaultPlan()))
			defer Release(cmd)
			require.NoError(t, cmd.Run(), "stdout: %s\nstderr: %s", stdout.String(), stderr.String())

			assert.Equal(t, "work", stdout.String(), "no sign-in is readable, and the working directory is")
			assert.Empty(t, strings.TrimSuffix(stderr.String(), coverageWarning), "no notice")
		})
	}
}

// More tools' sign-in files are absent, and what lies beside them is not: the
// release ledger beside the identity providers' tokens, under the private
// overlay ~/.forge has, and the settings and models of the other tools. forge
// still takes the lock it reads that ledger under, and a local identity
// provider the command starts still writes its own token, for the command alone.
func TestSandbox_HidesToolSignInsAndKeepsWhatIsBesideThem(t *testing.T) {
	testkit.Slow(t, "runs a command in real user, mount and PID namespaces")
	requireSandbox(t)
	m := newMachine(t)
	signIns := []string{
		".gsutil/credstore2", ".ray/auth_token", ".config/helm/registry/config.json",
		".forge/idp/localhost_5432_zitadel/pat.txt", ".config/shopify-cli-kit-nodejs/config.json", ".claude.json",
		".ollama/id_ed25519", ".pki/nssdb/key4.db", ".local/share/pki/nssdb/key4.db", ".bash_history", ".zsh_history",
	}
	beside := []string{".forge/ledger/app/releases.jsonl", ".config/helm/plugins.yaml", ".config/helm/repositories.yaml", ".ollama/models/m", ".local/share/app/settings"}
	for _, rel := range append(append([]string(nil), signIns...), beside...) {
		p := filepath.Join(m.home, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte("content of "+rel+"\n"), 0o600))
	}
	t.Setenv("HOME", m.home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("FORGE_HOME", "")

	p := buildPlan(DefaultPlan(), planEnv{home: m.home, cwd: m.a, env: []string{"HOME=" + m.home}})
	out, code := run(t, p, "cd "+m.home+" && cat "+strings.Join(signIns, " ")+` 2>/dev/null
mkdir .local/share/new && : >>.forge/ledger/app/lock && mkdir -p .forge/idp/new && echo a-token >.forge/idp/new/pat.txt &&
ls .forge/idp && cat .forge/idp/new/pat.txt `+strings.Join(beside, " "))
	assert.Zero(t, code, out)
	assert.DirExists(t, filepath.Join(m.home, ".local/share/new"), "what a command creates in ~/.local/share stays")
	assert.Contains(t, out, "new\na-token\n", "~/.forge/idp starts empty and is the command's own")
	assert.NoDirExists(t, filepath.Join(m.home, ".forge/idp/new"))
	assert.NoFileExists(t, filepath.Join(m.home, ".forge/ledger/app/lock"))
	for _, rel := range signIns {
		assert.NotContains(t, out, "content of "+rel)
		assert.FileExists(t, filepath.Join(m.home, rel))
	}
	for _, rel := range beside {
		assert.Contains(t, out, "content of "+rel)
	}
	assert.Equal(t, 1, strings.Count(out, DeprecatedReadableNotice([]string{filepath.Join(m.home, ".config/helm/repositories.yaml")})),
		"one line on stderr names the file a later release hides")
}
