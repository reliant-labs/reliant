package codemod

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/templates"
)

// The template, reverted to the root-only patterns, converges back to it byte
// for byte.
func TestTemplateFix_DockerignoreNested(t *testing.T) {
	t.Parallel()
	src, err := templates.ProjectTemplates().Get(".dockerignore")
	if err != nil {
		t.Fatal(err)
	}
	render := string(src)
	old := oldify(t, render, dockerignoreEnvNew, dockerignoreEnvOld)
	old = oldify(t, old, dockerignoreFrontendNew, dockerignoreFrontendOld)
	assertConverges(t, "dockerignore-nested", ".dockerignore", old, render)
}

func TestRewriteDockerignoreNestedLeavesEditedSections(t *testing.T) {
	t.Parallel()
	// One section edited: the other is rewritten and the edit is listed.
	edited := dockerignoreEnvOld + "\n# Frontend\nnode_modules/\nout/\n"
	out, _, next := rewriteDockerignoreNested(".dockerignore", []byte(edited))
	if want := dockerignoreEnvNew + "\n# Frontend\nnode_modules/\nout/\n"; string(out) != want {
		t.Errorf("rewrite = %q, want %q", out, want)
	}
	if !strings.Contains(next, "**/node_modules/") {
		t.Errorf("the edited section is not listed: %q", next)
	}
	// A project's own file, and one that already reaches below the root.
	for _, src := range []string{
		"node_modules/\n.env\n",
		"# Frontend\n**/node_modules\n",
	} {
		if out, _, next := rewriteDockerignoreNested(".dockerignore", []byte(src)); out != nil || next != "" {
			t.Errorf("%q: rewritten to %q (next %q)", src, out, next)
		}
	}
}

func TestDockerfileInstructionsContinuationWhitespace(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		src, want string
	}{
		{"COPY frontends/web/ou\\\nt /srv/web\n", "COPY frontends/web/out /srv/web"},
		{"ADD frontends/web/out \\\n/srv/web\n", "ADD frontends/web/out /srv/web"},
		{"COPY\\\n  frontends/web/out /srv/web\n", "COPY  frontends/web/out /srv/web"},
		{"COPY frontends/web/ou\\\n  t /srv/web\n", "COPY frontends/web/ou  t /srv/web"},
	} {
		got := dockerfileInstructions(tc.src)
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("instructions(%q) = %q, want [%q]", tc.src, got, tc.want)
		}
	}
}

// A Dockerfile that copies an excluded directory from the build context keeps
// its .dockerignore; a copy from another stage does not count.
func TestTemplateFix_DockerignoreNestedKeepsWhatTheDockerfileCopies(t *testing.T) {
	t.Parallel()
	const old = dockerignoreEnvOld + "\n" + dockerignoreFrontendOld
	for _, tc := range []struct {
		dockerfile string
		rewritten  bool
	}{
		{"FROM alpine\nCOPY frontends/web/out /srv/web\n", false},
		{"FROM alpine\nCOPY --chown=app secrets/ /secrets/\n", false},
		{"FROM alpine\nCOPY \\\n  frontends/web/out /srv/web\n", false},
		{"FROM alpine\nCOPY frontends/web/ou\\\nt /srv/web\n", false},
		{"FROM alpine\nADD frontends/web/ou\\\nt /srv/web\n", false},
		{"FROM alpine\nCOPY frontends/web/node_mod\\\nules /srv/web\n", false},
		{"FROM alpine\nADD secrets/production/.en\\\nv /srv/env\n", false},
		{"FROM alpine\nCOPY [\"frontends/web/ou\\\nt\", \"/srv/web\"]\n", false},
		{"# escape=`\nFROM alpine\nADD frontends/web/ou`\nt /srv/web\n", false},
		{"FROM alpine\nCOPY frontends/web/ou\\\n# keep joining the source\n\nt /srv/web\n", false},
		{"FROM alpine\nCOPY --fr\\\nom=web /src/out /srv/web\n", true},
		{"FROM alpine\nADD --chown=app \\\r\n  # the built site\r\n\r\n  frontends/web/out \\\r\n  /srv/web\r\n", false},
		{"FROM alpine\ncopy [\"frontends/web/out\", \"/srv/web\"]\n", false},
		{"# escape=`\nFROM alpine\nCOPY `\n  frontends/web/out /srv/web\n", false},
		{"# escape=`\nFROM alpine\nWORKDIR C:\\\nCOPY frontends/web/out /srv/web\n", false},
		{"FROM alpine\nCOPY --from=web /src/out /srv/web\nCOPY . .\n", true},
		{"FROM alpine\nCOPY --chown=app \\\n  --from=web \\\n  /src/out /srv/web\n", true},
		{"FROM alpine\nRUN build \\\n  copy out\n", true},
		{"FROM alpine\nCOPY internal/checkout ./internal/checkout\n", true},
	} {
		dir := t.TempDir()
		tfWrite(t, dir, "Dockerfile", tc.dockerfile)
		tfWrite(t, dir, ".dockerignore", old)
		rep := runFix(t, dir, "dockerignore-nested", true)
		if rep.Changed() != tc.rewritten || (len(rep.Next) == 0) != tc.rewritten {
			t.Errorf("%q: rewritten = %v, listed %v", tc.dockerfile, rep.Changed(), rep.Next)
		}
	}
}
