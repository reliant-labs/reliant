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
