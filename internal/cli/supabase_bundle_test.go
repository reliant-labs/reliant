package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/kcleval"
	"github.com/reliant-labs/forge/internal/kclvendor"
)

func TestSupabaseDeployUsesReleaseBundle(t *testing.T) {
	if testing.Short() {
		t.Skip("evaluates KCL and executes the preset's Python hook; runs in task test")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not on PATH")
	}
	t.Cleanup(kclvendor.SetCacheDirForTest(t.TempDir()))
	project := t.TempDir()
	writeArtifactFixture(t, filepath.Join(project, "deploy/kcl/kcl.mod"), "[package]\nname = \"preset_test\"\nversion = \"0.0.1\"\n[dependencies]\n")
	writeArtifactFixture(t, filepath.Join(project, "deploy/kcl/main.k"), `import forge.platforms.supabase
runtime = supabase.Functions {project_ref = "abcdefghijklmnopqrst", functions = ["hello"], prune = True}
`)
	res, err := kcleval.Eval(kcleval.Request{ProjectDir: project, File: "deploy/kcl/main.k", Selectors: []string{"runtime.deploy"}})
	if err != nil {
		t.Fatal(err)
	}
	var argv []string
	for _, v := range res.Value.([]any) {
		argv = append(argv, v.(string))
	}
	bin := t.TempDir()
	shipped := filepath.Join(t.TempDir(), "shipped")
	// Stand in only for the remote CLI, not the deploy hook. Read exactly the
	// functions the CLI's --workdir points at, and record all its arguments.
	writeArtifactFixture(t, filepath.Join(bin, "supabase"), `#!/usr/bin/env python3
import os
from pathlib import Path
import sys
workdir = Path(sys.argv[sys.argv.index("--workdir") + 1])
assert workdir.resolve() == Path.cwd().resolve()
Path(os.environ["SHIPPED"]).write_text((workdir / "supabase/functions/hello/index.ts").read_text())
Path(os.environ["SHIPPED"] + ".args").write_text("\n".join(sys.argv[1:]))
`)
	if err := os.Chmod(filepath.Join(bin, "supabase"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SHIPPED", shipped)
	writeArtifactFixture(t, filepath.Join(project, "supabase/functions/hello/index.ts"), "NEW CHECKOUT SOURCE")

	bundle := func(name, body string, kind byte) []byte {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		h := &tar.Header{Name: name, Mode: 0o644, Typeflag: kind, Size: int64(len(body))}
		if kind == tar.TypeSymlink {
			h.Linkname, h.Size = body, 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			if _, err := tw.Write([]byte(body)); err != nil {
				t.Fatal(err)
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	recorded := bundle("supabase/functions/hello/index.ts", "RECORDED RELEASE SOURCE", tar.TypeReg)
	integrity := fmt.Sprintf("sha256:%x", sha256.Sum256(recorded))
	for _, tc := range []struct {
		name      string
		data      []byte
		file      bool
		integrity string
		ok        bool
	}{
		{"recorded", recorded, true, integrity, true},
		{"missing", nil, false, integrity, false},
		{"mismatched", []byte("different bytes"), true, integrity, false},
		{"unrecorded", recorded, true, "", false},
		{"traversal", bundle("../escape.ts", "escape", tar.TypeReg), true, "auto", false},
		{"symlink", bundle("supabase/functions", project, tar.TypeSymlink), true, "auto", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.Remove(shipped)
			art := &deploytarget.ExternalArtifact{Version: "old-release", Integrity: tc.integrity}
			if tc.integrity == "auto" {
				art.Integrity = fmt.Sprintf("sha256:%x", sha256.Sum256(tc.data))
			}
			if tc.file {
				art.File = filepath.Join(t.TempDir(), "functions.tgz")
				if err := os.WriteFile(art.File, tc.data, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			var output bytes.Buffer
			hooks := deploytarget.ExternalHooks{Stderr: &output}
			err := hooks.Deploy(context.Background(), deploytarget.ExternalSpec{
				ProjectDir: project, Workload: "edge", Artifact: art,
				Runtime: deploytarget.ExternalRuntime{Deploy: argv},
			}, deploytarget.ExternalStatus{})
			if (err == nil) != tc.ok {
				t.Fatalf("deploy error = %v, want success %t: %s", err, tc.ok, &output)
			}
			got, readErr := os.ReadFile(shipped)
			if !tc.ok {
				if !os.IsNotExist(readErr) {
					t.Fatalf("invalid bundle invoked Supabase: %q, %v", got, readErr)
				}
				return
			}
			if readErr != nil || string(got) != "RECORDED RELEASE SOURCE" {
				t.Fatalf("shipped %q, %v; want only recorded sources", got, readErr)
			}
			args, err := os.ReadFile(shipped + ".args")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(string(args), "functions\ndeploy\nhello\n--project-ref\nabcdefghijklmnopqrst\n--use-api\n--prune\n--workdir\n") {
				t.Fatalf("CLI arguments changed: %s", args)
			}
			wd := strings.Split(string(args), "\n--workdir\n")[1]
			if _, err := os.Stat(wd); !os.IsNotExist(err) {
				t.Errorf("extracted release directory not cleaned up: %v", err)
			}
		})
	}
}
