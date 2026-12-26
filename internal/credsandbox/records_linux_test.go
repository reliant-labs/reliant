// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSandbox_RecordProtectionSurvivesPassthroughs(t *testing.T) {
	testkit.Slow(t, "runs commands in real user, mount and PID namespaces")
	requireSandbox(t)
	for _, kind := range []string{"cache-cwd", "hand-off", "relative", "relative-daemon", "default-link", "override-link"} {
		t.Run(kind, func(t *testing.T) {
			m := newMachine(t)
			cwd := filepath.Join(m.home, ".cache", "work")
			require.NoError(t, os.MkdirAll(cwd, 0o755))
			ledger := filepath.Join(cwd, "ledger")
			configured := ledger
			in := planEnv{home: m.home, cwd: cwd, env: []string{"XDG_CACHE_HOME=" + filepath.Join(m.home, ".cache")}}
			switch kind {
			case "hand-off":
				in.cwd = m.a
				in.optIn = []string{ledger}
			case "relative":
				configured = "ledger"
				in.daemonCwd = m.b
			case "relative-daemon":
				configured = "ledger"
				in.daemonCwd = cwd
				in.cwd = m.a
			case "default-link":
				ledger = filepath.Join(m.home, ".forge", "ledger")
				configured = ""
			}
			require.NoError(t, os.MkdirAll(ledger, 0o700))
			project := filepath.Join(ledger, "project")
			target := project
			if kind == "default-link" || kind == "override-link" {
				target = filepath.Join(m.root, "linked-project")
				require.NoError(t, os.MkdirAll(target, 0o700))
				require.NoError(t, os.Symlink(target, project))
			} else {
				require.NoError(t, os.MkdirAll(project, 0o700))
			}
			record := filepath.Join(project, "releases.jsonl")
			require.NoError(t, os.WriteFile(record, []byte("trusted\n"), 0o600))
			in.ledgerHome = configured
			p := buildPlan(Plan{}, in)
			if kind == "hand-off" {
				assert.Contains(t, p.Rejected, ledger)
				assert.NotContains(t, p.Passthrough, ledger)
			}
			// Exercise the plan even for a rejected hand-off: neither an implicit
			// working-directory passthrough nor a declared one may reopen records.
			script := fmt.Sprintf("cat %q; echo forged >> %q; rm -f %q; test ! -L %q || rm -f %q", record, record, record, project, project)
			out, _ := run(t, p, script)
			assert.Contains(t, out, "trusted", "existing records remain readable")
			data, err := os.ReadFile(filepath.Join(target, "releases.jsonl"))
			require.NoError(t, err)
			assert.Equal(t, "trusted\n", string(data))
			if target != project {
				link, err := os.Readlink(project)
				require.NoError(t, err)
				assert.Equal(t, target, link)
			}
			if kind == "relative" {
				// The daemon's base is protected as well as the command's base.
				var paths []string
				for _, o := range p.Overlay {
					if o.Records {
						paths = append(paths, o.Path)
					}
				}
				assert.Contains(t, paths, filepath.Join(m.b, "ledger"))
			}
		})
	}
}
