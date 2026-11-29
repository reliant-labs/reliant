package daemonruntime

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/reliant/internal/toolexec"
)

// While a recovery lease is held anywhere on the machine, a command that names
// a path conflicts only with a lease over an overlapping path. Commands whose
// path is missing stay unknown-scope and are refused (fail closed).
func TestPathNamingCommandsAreAdmittedByTheirPathNotMachineWide(t *testing.T) {
	root := t.TempDir()
	leased := filepath.Join(root, "a", "worktree")
	other := filepath.Join(root, "b", "checkout")

	cases := []struct {
		name    string
		command string
		payload func(path string) string
	}{
		{"repo.discover", "repo.discover", func(p string) string { return `{"path":"` + p + `","max_depth":3,"forge_apps":true}` }},
		{"git.clone", "git.clone", func(p string) string {
			return `{"repo":"https://example.com/x.git","branch":"main","path":"` + p + `"}`
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gate := newTestRecoveryGate()
			lease, err := gate.acquire([]string{leased})
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Release()

			begin := func(payload string) (func(), error) {
				return gate.begin(recoveryCommandPaths(tc.command, []byte(payload)))
			}

			release, err := begin(tc.payload(other))
			if err != nil {
				t.Fatalf("%s on an unrelated path was refused during a lease elsewhere: %v", tc.command, err)
			}
			release()

			for _, overlapping := range []string{leased, filepath.Join(leased, "sub"), filepath.Dir(leased)} {
				if release, err := begin(tc.payload(overlapping)); !errors.Is(err, toolexec.ErrRecoveryFinalizing) {
					if err == nil {
						release()
					}
					t.Fatalf("%s on %s overlaps the lease on %s and must be refused, got %v", tc.command, overlapping, leased, err)
				}
			}

			for _, unscoped := range []string{`{"path":""}`, `{}`, `not json`} {
				if release, err := begin(unscoped); !errors.Is(err, toolexec.ErrRecoveryFinalizing) {
					if err == nil {
						release()
					}
					t.Fatalf("%s with payload %q has no usable path and must stay unknown-scope (refused), got %v", tc.command, unscoped, err)
				}
			}
		})
	}
}

// These write beyond the one path they name (a linked worktree's shared git
// dir) or delete a whole checkout, so they stay refused during any lease.
func TestOtherGitCommandsStayUnknownScope(t *testing.T) {
	for _, name := range []string{"git.pull", "git.reclone", "git.remove", "git.teardown_status"} {
		if got := recoveryCommandPaths(name, []byte(`{"path":"/a/b","op_id":"op-1"}`)); got != nil {
			t.Fatalf("%s scope = %v, want unknown", name, got)
		}
	}
}
