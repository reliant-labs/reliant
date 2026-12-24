package codemod

import (
	"strings"
	"testing"
)

const pgoProdMain = `import forge

_bundle = forge.Bundle {
    project = "shop"
    control_plane = forge.ControlPlane {}
}

output = forge.render(_bundle)
`

func TestPGOProdOptIn(t *testing.T) {
	const prod, profile = "deploy/kcl/prod/main.k", "cmd/shop/default.pgo"
	project := func(t *testing.T, files map[string]string) string {
		t.Helper()
		dir := t.TempDir()
		for rel, body := range files {
			tfWrite(t, dir, rel, body)
		}
		return dir
	}

	t.Run("adds the opt-in once, to prod alone", func(t *testing.T) {
		dir := project(t, map[string]string{profile: "x", prod: pgoProdMain, "deploy/kcl/staging/main.k": pgoProdMain})
		if rep := runFix(t, dir, "pgo-prod-opt-in", true); len(rep.Rewrites) != 1 || len(rep.Next) != 0 {
			t.Fatalf("report = %+v", rep)
		}
		if got := tfRead(t, dir, prod); !strings.Contains(got, "    project = \"shop\"\n    # Builds for") ||
			!strings.Contains(got, "\n    "+pgoOptInLine+"\n    control_plane = ") {
			t.Errorf("prod/main.k:\n%s", got)
		}
		if got := tfRead(t, dir, "deploy/kcl/staging/main.k"); got != pgoProdMain {
			t.Errorf("staging/main.k changed:\n%s", got)
		}
		if rep := runFix(t, dir, "pgo-prod-opt-in", true); rep.Changed() || len(rep.Next) != 0 {
			t.Errorf("second run = %+v", rep)
		}
	})

	for name, files := range map[string]map[string]string{
		"no profile is committed": {prod: pgoProdMain},
		"prod turned it off":      {profile: "x", prod: strings.Replace(pgoProdMain, "    control", "    pgo = forge.PGO {enabled = False}\n    control", 1)},
		"a shared helper opts in": {
			profile: "x", prod: "import ..lib.stack as stack\noutput = stack.full({})\n",
			"deploy/kcl/lib/stack.k": "x = forge.Bundle {\n    pgo = forge.PGO {enabled = True}\n}\n",
		},
	} {
		t.Run(name+": nothing to do", func(t *testing.T) {
			if rep := runFix(t, project(t, files), "pgo-prod-opt-in", true); rep.Changed() || len(rep.Next) != 0 {
				t.Errorf("report = %+v", rep)
			}
		})
	}

	t.Run("a bundle built elsewhere is named, not guessed at", func(t *testing.T) {
		dir := project(t, map[string]string{
			profile: "x", prod: "import ..lib.stack as stack\noutput = stack.full({})\n",
			"deploy/kcl/lib/stack.k": "x = forge.Bundle {\n    # pgo = forge.PGO {enabled = True}\n}\n",
		})
		rep := runFix(t, dir, "pgo-prod-opt-in", true)
		if rep.Changed() || len(rep.Next) != 1 || !strings.Contains(rep.Next[0], pgoOptInLine) {
			t.Errorf("report = %+v", rep)
		}
	})
}

func TestTaskfileBuildPGOOff(t *testing.T) {
	const task = "tasks:\n  build:\n    cmds:\n      - go build -trimpath -buildvcs=true {{.DEV_LDFLAGS}} ./...\n" +
		"      - go build -trimpath -buildvcs=true {{.DEV_LDFLAGS}} -o bin/ctl ./cmd/ctl\n      - go build ./...\n"
	dir := t.TempDir()
	tfWrite(t, dir, "Taskfile.yml", task)
	if rep := runFix(t, dir, "taskfile-build-pgo-off", true); rep.Changed() {
		t.Fatalf("rewrote a project with no profile: %+v", rep)
	}
	tfWrite(t, dir, "cmd/shop/default.pgo", "x")
	if rep := runFix(t, dir, "taskfile-build-pgo-off", true); len(rep.Rewrites) != 1 {
		t.Fatalf("report = %+v", rep)
	}
	// Only the scaffolded check build: not one that writes a binary, nor one
	// the project spelled itself.
	want := strings.Replace(task, "true {{.DEV_LDFLAGS}} ./...", "true -pgo=off {{.DEV_LDFLAGS}} ./...", 1)
	if got := tfRead(t, dir, "Taskfile.yml"); got != want {
		t.Errorf("Taskfile.yml:\n%s", got)
	}
	if rep := runFix(t, dir, "taskfile-build-pgo-off", true); rep.Changed() {
		t.Errorf("second run = %+v", rep)
	}
	old := "      - go build -trimpath -buildvcs=true ./...\n"
	if out, _, _ := rewriteTaskfileBuildPGOOff("", []byte(old)); string(out) != "      - go build -trimpath -buildvcs=true -pgo=off ./...\n" {
		t.Errorf("the shape before the dev link flags: %q", out)
	}
}
