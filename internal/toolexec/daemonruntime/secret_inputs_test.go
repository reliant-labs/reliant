// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/reliant/internal/secretexec"
)

func TestSecretInterpreterInputs(t *testing.T) {
	for _, interpreter := range []string{"python3.11", "python3.12", "node"} {
		t.Run(interpreter, func(t *testing.T) {
			dir := t.TempDir()
			// The classifier must not depend on which interpreter versions the host installed.
			executable := writeScript(t, dir, interpreter, "true")
			script := writeScript(t, dir, "use.py", "approved")
			preload := writeScript(t, dir, "preload.js", "approved")
			argv := []string{executable, script}
			if interpreter == "node" {
				argv = []string{executable, "--require", preload, script}
			}
			before, err := preparedFiles(argv, dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{script, preload} {
				if interpreter != "node" && path == preload {
					continue
				}
				if err := os.WriteFile(path, []byte("changed"), 0o700); err != nil {
					t.Fatal(err)
				}
				after, err := preparedFiles(argv, dir)
				if err != nil {
					t.Fatal(err)
				}
				if secretexec.FilesDigest(before) == secretexec.FilesDigest(after) {
					t.Fatalf("mutation of %s left approval digest unchanged", filepath.Base(path))
				}
				before = after
			}
		})
	}
	for _, argv := range [][]string{
		{"python3.12", "-m", "module"}, {"python3", "-X", "option", "script.py"},
		{"node", "--require"}, {"node", "--require", "module", "script.js"},
		{"node", "--require=preload.js", "script.js"}, {"ruby", "script.rb"}, {"sh", "-"},
	} {
		if _, err := secretExecInputs(argv); err == nil {
			t.Fatalf("ambiguous invocation accepted: %q", argv)
		}
	}
}
