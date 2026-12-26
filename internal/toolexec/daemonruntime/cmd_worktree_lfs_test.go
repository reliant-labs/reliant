// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"
)

func TestPushBranch_LFSBeforeRefs(t *testing.T) {
	testkit.Slow(t, "pushes LFS history between real git repositories")
	for _, tc := range []struct {
		name, config, history    string
		missing, fail, wantError bool
	}{
		{name: "upload"},
		{name: "upload failure", fail: true, wantError: true},
		{name: "missing executable", missing: true, wantError: true},
		{name: "custom transfer", config: "lfs.customtransfer.repo.path", wantError: true},
		{name: "standalone transfer", config: "lfs.standalonetransferagent", wantError: true},
		{name: "extension", config: "lfs.extension.repo.clean", wantError: true},
		{name: "removed attributes", history: "removed", missing: true, wantError: true},
		{name: "pointer without attributes", history: "pointer", missing: true, wantError: true},
		{name: "non HEAD branch", history: "other", missing: true, wantError: true},
		{name: "no LFS needs no executable", history: "plain", missing: true},
		{name: "LFS documentation needs no executable", history: "docs", missing: true},
		{name: "oid text is not a pointer", history: "oid", missing: true},
		{name: "nested attributes", history: "nested", missing: true, wantError: true},
		{name: "merge upload", history: "merge"},
		{name: "merge missing executable", history: "merge", missing: true, wantError: true},
		{name: "merge attributes missing executable", history: "merge-attributes", missing: true, wantError: true},
		{name: "merge pointer upload", history: "merge-pointer"},
		{name: "merge pointer missing executable", history: "merge-pointer", missing: true, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := buildBaseRepos(t)
			before := r.run(r.origin, "rev-parse", "refs/heads/main")
			merge := tc.history == "merge" || tc.history == "merge-pointer" || tc.history == "merge-attributes"
			if merge {
				r.run(r.clone, "switch", "-c", "side")
				r.run(r.clone, "commit", "--allow-empty", "-m", "side")
				r.run(r.clone, "switch", "main")
				r.run(r.clone, "commit", "--allow-empty", "-m", "main")
				r.run(r.clone, "merge", "--no-ff", "--no-commit", "side")
			}
			if tc.history != "plain" {
				name, content := ".gitattributes", "*.bin filter=lfs diff=lfs merge=lfs -text\n"
				switch tc.history {
				case "pointer", "merge-pointer":
					name, content = "file.bin", "version https://git-lfs.github.com/spec/v1\noid sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\nsize 1\n"
				case "docs":
					name, content = "README.md", "Track large files with *.bin filter=lfs diff=lfs merge=lfs -text\n"
				case "oid":
					name, content = "README.md", "oid sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n"
				case "nested":
					name = "nested/.gitattributes"
					require.NoError(t, os.MkdirAll(filepath.Join(r.clone, "nested"), 0o755))
				}
				require.NoError(t, os.WriteFile(filepath.Join(r.clone, name), []byte(content), 0o644))
				r.run(r.clone, "add", name)
				if tc.history == "merge" {
					require.NoError(t, os.WriteFile(filepath.Join(r.clone, "file.bin"), []byte("version https://git-lfs.github.com/spec/v1\noid sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\nsize 1\n"), 0o644))
					r.run(r.clone, "-c", "filter.lfs.process=", "-c", "filter.lfs.clean=", "-c", "filter.lfs.required=false", "add", "file.bin")
				}
				r.run(r.clone, "commit", "-m", "LFS history")
				if tc.history == "removed" {
					r.run(r.clone, "rm", name)
					r.run(r.clone, "commit", "-m", "remove attributes")
				}
			} else {
				r.run(r.clone, "commit", "--allow-empty", "-m", "ordinary history")
			}
			target := r.run(r.clone, "rev-parse", "main")
			if tc.history == "other" {
				r.run(r.clone, "switch", "-c", "unrelated", before)
			}
			marker := filepath.Join(t.TempDir(), "uploaded")
			aliasMarker := filepath.Join(t.TempDir(), "alias")
			r.run(r.clone, "config", "alias.lfs", "!echo alias > '"+aliasMarker+"'")
			if tc.config != "" {
				r.run(r.clone, "config", tc.config, "repo-program")
			}
			// A deterministic git-lfs stand-in checks the publication boundary. It
			// accepts only the normal push argv, and refuses if refs moved first.
			bin := t.TempDir()
			git, err := exec.LookPath("git")
			require.NoError(t, err)
			require.NoError(t, os.Symlink(git, filepath.Join(bin, "git")))
			if !tc.missing {
				script := "#!/bin/sh\n[ \"$*\" = 'push origin main' ] || exit 11\n" +
					"[ \"$(git --git-dir='" + r.origin + "' rev-parse refs/heads/main)\" = '" + before + "' ] || exit 12\n" +
					"[ \"$(git config core.hooksPath)\" = /dev/null ] || exit 13\n"
				if tc.fail {
					script += "exit 1\n"
				} else {
					script += "echo uploaded > '" + marker + "'\n"
				}
				require.NoError(t, os.WriteFile(filepath.Join(bin, "git-lfs"), []byte(script), 0o755))
			}
			t.Setenv("PATH", bin)
			out, err := pushBranch(context.Background(), r.clone, "main")
			require.NoFileExists(t, aliasMarker)
			if tc.wantError {
				require.Error(t, err, out)
				require.Equal(t, before, r.run(r.origin, "rev-parse", "refs/heads/main"))
				require.NoFileExists(t, marker)
			} else {
				require.NoError(t, err, out)
				require.Equal(t, target, r.run(r.origin, "rev-parse", "refs/heads/main"))
				if tc.history != "plain" && tc.history != "docs" && tc.history != "oid" {
					require.FileExists(t, marker)
				}
			}
		})
	}
}
