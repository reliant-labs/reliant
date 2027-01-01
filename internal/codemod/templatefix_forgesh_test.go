package codemod

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/templates"
)

// forgeScript is scripts/forge.sh as a fix writes it: the project template,
// stamped as upgrade stamps the Tier-2 files it writes.
func forgeScript(t *testing.T) string {
	t.Helper()
	body, err := templates.ProjectTemplates().Get(forgeScriptTemplate)
	if err != nil {
		t.Fatal(err)
	}
	stamped, ok := checksums.Stamp(ForgeScriptPath, body)
	if !ok {
		t.Fatal("scripts/forge.sh is not stampable")
	}
	return string(stamped)
}

// assertConvergesWithScript checks name turns old into want at rel, adds
// scripts/forge.sh beside it (or leaves one that is there alone), and that a
// second run is a no-op.
func assertConvergesWithScript(t *testing.T, name, rel, old, want string, haveScript bool) {
	t.Helper()
	dir := t.TempDir()
	tfWrite(t, dir, rel, old)
	if haveScript {
		tfWrite(t, dir, ForgeScriptPath, "# the project's own\n")
	}
	dry := runFix(t, dir, name, false)
	if !dry.Changed() || tfRead(t, dir, rel) != old {
		t.Fatalf("dry run: want a planned rewrite and no write, got %+v", dry)
	}
	if _, err := os.Stat(filepath.Join(dir, ForgeScriptPath)); !haveScript && !os.IsNotExist(err) {
		t.Fatalf("a dry run must not write %s", ForgeScriptPath)
	}
	rep := runFix(t, dir, name, true)
	wantRewrites := 2
	if haveScript {
		wantRewrites = 1
	}
	if len(rep.Rewrites) != wantRewrites || !strings.HasPrefix(rep.Rewrites[0], rel+": ") {
		t.Fatalf("want %d rewrites starting with %s, got %+v", wantRewrites, rel, rep)
	}
	if got := tfRead(t, dir, rel); got != want {
		t.Fatalf("the rewrite is not the template's render: %s", firstDiff(got, want))
	}
	script := tfRead(t, dir, ForgeScriptPath)
	if haveScript {
		if script != "# the project's own\n" {
			t.Fatalf("an existing %s must be left alone", ForgeScriptPath)
		}
	} else if script != forgeScript(t) {
		t.Fatalf("%s is not the template: %s", ForgeScriptPath, firstDiff(script, forgeScript(t)))
	} else if checksums.Verify([]byte(script)) != checksums.Pristine {
		t.Fatalf("%s must carry a verifying forge:hash marker, so upgrade keeps it current", ForgeScriptPath)
	}
	if again := runFix(t, dir, name, true); again.Changed() || len(again.Next) > 0 {
		t.Fatalf("a second run must change nothing, got %+v", again)
	}
}

// Each Taskfile template's FORGE, reverted to `go run …@{{$pin}}` with the
// comment it had, is restored byte for byte, and scripts/forge.sh is added.
func TestTemplateFix_TaskfileForgeReleaseBinary(t *testing.T) {
	t.Parallel()
	golden, err := os.ReadFile(filepath.Join("..", "templates", "testdata", "golden", "Taskfile.yml.golden"))
	if err != nil {
		t.Fatal(err)
	}
	renders := map[string]string{"Taskfile.yml.tmpl": string(golden)}
	for _, name := range []string{"Taskfile.cli.yml.tmpl", "Taskfile.library.yml.tmpl"} {
		out, err := templates.ProjectTemplates().Render(name, map[string]any{"Name": "fx", "Module": "example.com/fx"})
		if err != nil {
			t.Fatal(err)
		}
		renders[name] = string(out)
	}
	for name, render := range renders {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			old := oldify(t, render, taskfileForgeRelease, taskfileForgeGoRun)
			old = oldify(t, old, taskfileCaptureQuoted, taskfileCaptureLegacy)
			quoted, _, _ := rewriteTaskfileForgeReleaseBinary("Taskfile.yml", []byte(oldify(t, render, taskfileCaptureQuoted, taskfileCaptureLegacy)))
			if string(quoted) != render {
				t.Fatal("an existing launcher must also get the CAPTURE quoting fix")
			}
			reverted := false
			for _, c := range taskfileForgeComments {
				if strings.Contains(old, c[1]) {
					old = oldify(t, old, c[1], c[0])
					reverted = true
				}
			}
			if !reverted {
				t.Fatal("the template's FORGE comment is none the fix knows; update taskfileForgeComments")
			}
			assertConvergesWithScript(t, "taskfile-forge-release-binary", "Taskfile.yml", old, render, false)
			assertConvergesWithScript(t, "taskfile-forge-release-binary", "Taskfile.yml", old, render, true)

			// An edited comment is kept; FORGE still moves.
			edited := strings.Replace(old, "and then reuses the cached executable.", "and then reuses the cached binary.", 1)
			out, _, _ := rewriteTaskfileForgeReleaseBinary("Taskfile.yml", []byte(edited))
			if !strings.Contains(string(out), taskfileForgeRelease) || !strings.Contains(string(out), "reuses the cached binary.") {
				t.Fatalf("an edited comment must be kept while FORGE moves:\n%s", out)
			}
		})
	}

	// A FORGE whose go run branch was edited is listed, not rewritten.
	dir := t.TempDir()
	edited := strings.Replace(oldify(t, string(golden), taskfileForgeRelease, taskfileForgeGoRun), "forge@{{$pin}}{{end}}'", "forge@{{$pin}} --quiet{{end}}'", 1)
	tfWrite(t, dir, "Taskfile.yml", edited)
	rep := runFix(t, dir, "taskfile-forge-release-binary", true)
	if rep.Changed() || len(rep.Next) != 1 || tfRead(t, dir, "Taskfile.yml") != edited {
		t.Fatalf("an edited FORGE must be listed and left alone, got %+v", rep)
	}
	if _, err := os.Stat(filepath.Join(dir, ForgeScriptPath)); !os.IsNotExist(err) {
		t.Fatalf("no rewrite, so no %s", ForgeScriptPath)
	}
}

func TestEnsureForgeScriptRefusesSymlinkedParent(t *testing.T) {
	t.Parallel()
	root, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "scripts")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, write := range []bool{false, true} {
		if _, err := EnsureForgeScript(root, write); err == nil || !strings.Contains(err.Error(), "symlinked parent") {
			t.Fatalf("write=%v: want refusal of symlinked parent, got %v", write, err)
		}
		if _, err := os.Stat(filepath.Join(outside, "forge.sh")); !os.IsNotExist(err) {
			t.Fatalf("write=%v: companion must not be created outside project: %v", write, err)
		}
	}
}

// Every scaffolded workflow's install line, reverted to the `go install` it
// had, is restored byte for byte, at each indent and each occurrence.
func TestTemplateFix_CIForgeReleaseBinary(t *testing.T) {
	t.Parallel()
	release := strings.Split(strings.TrimSuffix(templates.InstallForgeRelease, "\n"), "\n")
	indented := func(indent string) string {
		lines := make([]string, len(release))
		for i, l := range release {
			lines[i] = indent + l
		}
		return strings.Join(lines, "\n") + "\n"
	}
	for _, golden := range []string{"ci_full.yml", "ci_minimal.yml", "deploy.yml", "build-images.yml", "build-images_hosted.yml"} {
		t.Run(golden, func(t *testing.T) {
			t.Parallel()
			body, err := os.ReadFile(filepath.Join("..", "templates", "testdata", "golden", golden+".golden"))
			if err != nil {
				t.Fatal(err)
			}
			render := string(body)
			const indent = "          "
			if !strings.Contains(render, indented(indent)) {
				t.Fatalf("%s does not install forge through scripts/forge.sh at the workflow's step indent", golden)
			}
			old := strings.ReplaceAll(render, indented(indent), indent+templates.InstallForgeLegacyLine+"\n")
			assertConvergesWithScript(t, "ci-forge-release-binary", ".github/workflows/"+golden, old, render, false)
		})
	}
}

// Today's scripts/forge.sh with its download check reverted is restored byte
// for byte; an edited download is listed, and a checked one left alone.
func TestTemplateFix_ForgeScriptFailedDownload(t *testing.T) {
	t.Parallel()
	const name = "forge-script-failed-download"
	body, err := templates.ProjectTemplates().Get(forgeScriptTemplate)
	if err != nil {
		t.Fatal(err)
	}
	want := string(body)
	old := oldify(t, want, forgeScriptFetchChecked, forgeScriptFetchUnchecked)
	dir := t.TempDir()
	tfWrite(t, dir, ForgeScriptPath, old)
	if rep := runFix(t, dir, name, true); len(rep.Rewrites) != 1 || len(rep.Next) != 0 {
		t.Fatalf("want one rewrite, got %+v", rep)
	}
	if got := tfRead(t, dir, ForgeScriptPath); got != want {
		t.Fatalf("the rewrite is not the template: %s", firstDiff(got, want))
	}
	if rep := runFix(t, dir, name, true); rep.Changed() || len(rep.Next) != 0 {
		t.Fatalf("a second run must change nothing, got %+v", rep)
	}

	edited := strings.Replace(old, "--retry 3", "--retry 5", 1)
	tfWrite(t, dir, ForgeScriptPath, edited)
	if rep := runFix(t, dir, name, true); rep.Changed() || len(rep.Next) != 1 || tfRead(t, dir, ForgeScriptPath) != edited {
		t.Fatalf("an edited download must be listed, not rewritten, got %+v", rep)
	}
}
