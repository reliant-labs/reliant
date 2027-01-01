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

func TestVercelDeployUsesReleaseBundle(t *testing.T) {
	if testing.Short() {
		t.Skip("evaluates KCL and executes the preset's Python hook; runs in task test")
	}
	if err := exec.Command("python3", "-c", "import tarfile; tarfile.data_filter").Run(); err != nil {
		t.Skip("python3 with tarfile's data filter not on PATH")
	}
	t.Cleanup(kclvendor.SetCacheDirForTest(t.TempDir()))
	project := t.TempDir()
	writeArtifactFixture(t, filepath.Join(project, "deploy/kcl/kcl.mod"), "[package]\nname = \"preset_test\"\nversion = \"0.0.1\"\n[dependencies]\n")
	writeArtifactFixture(t, filepath.Join(project, "deploy/kcl/main.k"), `import forge.platforms.vercel
runtime = vercel.Project {org_id = "team_AbC123", project_id = "prj_XyZ789"}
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
	// prebuilt output in the directory it runs in (through the bundle's own
	// function symlink), and record its arguments and project identity.
	writeArtifactFixture(t, filepath.Join(bin, "vercel"), `#!/usr/bin/env python3
import os
from pathlib import Path
import sys
output = Path.cwd() / ".vercel/output"
Path(os.environ["SHIPPED"]).write_text((output / "static/index.html").read_text())
Path(os.environ["SHIPPED"] + ".args").write_text("\n".join(sys.argv[1:] + [os.environ["VERCEL_ORG_ID"], os.environ["VERCEL_PROJECT_ID"], str(Path.cwd())]))
assert (output / "functions/b.func/index.js").read_text() == "shared"
`)
	if err := os.Chmod(filepath.Join(bin, "vercel"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SHIPPED", shipped)
	t.Setenv("VERCEL_ORG_ID", "team_from_ci")
	writeArtifactFixture(t, filepath.Join(project, ".vercel/output/static/index.html"), "NEW CHECKOUT OUTPUT")
	writeArtifactFixture(t, filepath.Join(project, ".vercel/output/config.json"), `{"version":3}`)

	type entry struct {
		name, body string
		kind       byte
	}
	bundle := func(entries ...entry) []byte {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		for _, e := range entries {
			h := &tar.Header{Name: e.name, Mode: 0o644, Typeflag: e.kind, Size: int64(len(e.body))}
			if e.kind == tar.TypeDir {
				h.Mode, h.Size = 0o755, 0
			}
			if e.kind == tar.TypeSymlink {
				h.Linkname, h.Size = e.body, 0
			}
			if err := tw.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
			if h.Size > 0 {
				if _, err := tw.Write([]byte(e.body)); err != nil {
					t.Fatal(err)
				}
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
	config := entry{".vercel/output/config.json", `{"version":3}`, tar.TypeReg}
	page := entry{".vercel/output/static/index.html", "RECORDED RELEASE OUTPUT", tar.TypeReg}
	// vercel build links functions that share a bundle to one directory.
	shared := []entry{
		{".vercel/output/functions/a.func/index.js", "shared", tar.TypeReg},
		{".vercel/output/functions/b.func", "a.func", tar.TypeSymlink},
	}
	recorded := bundle(append([]entry{config, page}, shared...)...)
	integrity := fmt.Sprintf("sha256:%x", sha256.Sum256(recorded))
	for _, tc := range []struct {
		name      string
		data      []byte
		file      bool
		integrity string
		ok        bool
		refusal   string
	}{
		{"recorded", recorded, true, integrity, true, ""},
		{"missing", nil, false, integrity, false, "requires the integrity-verified release bundle"},
		{"mismatched", []byte("different bytes"), true, integrity, false, "integrity mismatch"},
		{"unrecorded", recorded, true, "", false, "integrity mismatch"},
		{"traversal", bundle(config, page, entry{"../escape.html", "escape", tar.TypeReg}), true, "auto", false, "Unsafe entry"},
		{"absolute symlink", bundle(config, entry{".vercel/output/static", project, tar.TypeSymlink}), true, "auto", false, "Unsafe entry"},
		{"escaping symlink", bundle(config, entry{".vercel/output/static", "../../..", tar.TypeSymlink}), true, "auto", false, "Unsafe entry"},
		{"no build output", bundle(entry{"static/index.html", "not a Build Output API directory", tar.TypeReg}), true, "auto", false, "must contain .vercel/output"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.Remove(shipped)
			art := &deploytarget.ExternalArtifact{Version: "old-release", Integrity: tc.integrity}
			if tc.integrity == "auto" {
				art.Integrity = fmt.Sprintf("sha256:%x", sha256.Sum256(tc.data))
			}
			if tc.file {
				art.File = filepath.Join(t.TempDir(), "vercel-output.tgz")
				if err := os.WriteFile(art.File, tc.data, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			var output bytes.Buffer
			hooks := deploytarget.ExternalHooks{Stderr: &output}
			err := hooks.Deploy(context.Background(), deploytarget.ExternalSpec{
				ProjectDir: project, Workload: "web", Artifact: art,
				Runtime: deploytarget.ExternalRuntime{Deploy: argv},
			}, deploytarget.ExternalStatus{})
			if (err == nil) != tc.ok {
				t.Fatalf("deploy error = %v, want success %t: %s", err, tc.ok, &output)
			}
			got, readErr := os.ReadFile(shipped)
			if !tc.ok {
				if !os.IsNotExist(readErr) {
					t.Fatalf("invalid bundle invoked Vercel: %q, %v", got, readErr)
				}
				if !strings.Contains(output.String(), tc.refusal) {
					t.Fatalf("deploy refused with %q, want it to name %q", &output, tc.refusal)
				}
				return
			}
			if readErr != nil || string(got) != "RECORDED RELEASE OUTPUT" {
				t.Fatalf("shipped %q, %v; want only the recorded output", got, readErr)
			}
			args, err := os.ReadFile(shipped + ".args")
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(string(args), "\n")
			if want := []string{"deploy", "--prebuilt", "--prod", "team_AbC123", "prj_XyZ789"}; strings.Join(lines[:len(lines)-1], "\n") != strings.Join(want, "\n") {
				t.Fatalf("CLI arguments and project identity changed: %q, want %q", lines[:len(lines)-1], want)
			}
			if _, err := os.Stat(lines[len(lines)-1]); !os.IsNotExist(err) {
				t.Errorf("extracted release directory not cleaned up: %v", err)
			}
		})
	}
}
