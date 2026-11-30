// Copyright (c) 2025 Reliant Labs
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The renderer's release build runs when what only the bundler reads
// changed: #2829's supabase-js bump (package.json + pnpm-lock.yaml) imported
// `node:module`, passed vitest and tsc -b, and failed the release gate's
// webbuild (reliant#2850).
func TestWebBuildRunsWhenTheBundlersInputsChange(t *testing.T) {
	for _, tc := range []struct {
		path string
		want bool
		why  string
	}{
		{"frontends/web/package.json", true, "dependencies changed"},
		{"frontends/web/pnpm-lock.yaml", true, "dependencies changed"},
		{"frontends/web/pnpm-workspace.yaml", true, "dependencies changed"},
		{"sdk/ts/package.json", true, "dependencies changed"},
		{"package-lock.json", true, "root Node manifest"},
		{"frontends/web/vite.config.ts", true, "the renderer's release build reads it"},
		{"frontends/web/vite-plugin-csp.ts", true, "the renderer's release build reads it"},
		{"frontends/web/index.html", true, "the renderer's release build reads it"},
		{"some-new-top-level-thing/x.dat", true, "some-new-top-level-thing/x.dat"},
		// Sources are tsc -b's and vitest's; the bundle of a source change is
		// the release gate's.
		{"frontends/web/src/lib/leaf.ts", false, ""},
		{"frontends/web/demo.html", false, ""},
		{"internal/leaf/leaf.go", false, ""},
		{"electron/package.json", false, ""},
	} {
		t.Run(tc.path, func(t *testing.T) {
			pl := classify(tc.path)
			if pl.WebBuild.Full != tc.want {
				t.Fatalf("web-build full = %v, want %v (reasons %v)", pl.WebBuild.Full, tc.want, pl.WebBuild.Reasons)
			}
			if tc.want && !strings.Contains(strings.Join(pl.WebBuild.Reasons, "; "), tc.why) {
				t.Fatalf("reasons %v do not say %q", pl.WebBuild.Reasons, tc.why)
			}
		})
	}
}

func TestRunnerBuildsTheRendererWhenSelected(t *testing.T) {
	pl := classify("frontends/web/pnpm-lock.yaml")
	r := &runner{root: "/repo"}
	var build *step
	for _, s := range r.steps(pl, laneSet(defaultLanes)) {
		if s.name == "renderer release build" {
			build = &s
		}
	}
	if build == nil {
		t.Fatal("no renderer release build step")
	}
	if build.dir != "/repo" || strings.Join(build.argv, " ") != "scripts/web-release-build.sh" {
		t.Fatalf("web-build step = %+v", *build)
	}
	for _, s := range r.steps(pl, laneSet("go,web,electron")) {
		if s.name == build.name {
			t.Fatal("the release build ran with its lane disabled (the merge gate runs it as its own phase)")
		}
	}
}

// A selected release build that never ran fails the gate, by name.
func TestSelectedWebBuildIsObliged(t *testing.T) {
	pl := &Plan{Files: []FileReport{{Path: "frontends/web/pnpm-lock.yaml"}}, WebBuild: WebBuildPlan{LaneFull: selected("dependencies changed")}}
	rows := map[string]int{"plan": 0, "build": 0, "test": 0, "typecheck": 0, "lint": 0}
	dir := gateDir(t, pl, rows)
	if code, _ := verify(t, dir); code == 0 || !strings.Contains(verdict(t, dir), "webbuild never completed") {
		t.Fatalf("a selected web build with no row passed: %q", verdict(t, dir))
	}
	rows["webbuild"] = 0
	if code, v := verify(t, gateDir(t, pl, rows)); code != 0 {
		t.Fatalf("a completed web build failed: %q", v)
	}
}

// merge-gate.sh reads the plan's web_build lane and runs the phase gate-verify
// obliges under the same name, with frontends/web installed for it.
func TestMergeGateRunsTheSelectedWebBuild(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "merge-gate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	for _, want := range []string{
		`webbuild=$(j '.web_build.full // false')`,
		`[ "$webbuild" = true ]; then need+=(frontends/web); fi`,
		`phase webbuild scripts/web-release-build.sh`,
		`web-build $webbuild;`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("merge-gate.sh has no %q", want)
		}
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "scripts", "web-release-build.sh")); err != nil {
		t.Fatal(err)
	}
}

// web-release-build.sh keeps its bundle in WEB_RELEASE_BUILD_DIST when it is
// set (control-plane's PR check serves it to Playwright instead of building the
// renderer twice), and leaves nothing behind when it is not. The script is read
// here and run from a copy, with npx and node stubbed: the test reads every
// input itself, so Go's test cache sees a change to it.
func TestWebReleaseBuildKeepsTheBundleInAGivenDist(t *testing.T) {
	script, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "web-release-build.sh"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for _, d := range []string{"scripts", "frontends/web", "bin", "tmp"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(rel, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, rel), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("scripts/web-release-build.sh", string(script))
	// npx vite build ... --outDir DIR: writes DIR/index.html. node verify-bundle.mjs --dist DIR: records DIR, exits VERIFY_RC.
	write("bin/npx", "#!/bin/sh\nwhile [ $# -gt 0 ]; do [ \"$1\" = --outDir ] && { mkdir -p \"$2\"; echo bundle >\"$2/index.html\"; }; shift; done\n")
	write("bin/node", "#!/bin/sh\nwhile [ $# -gt 0 ]; do [ \"$1\" = --dist ] && echo \"$2\" >>\"$VERIFIED\"; shift; done\nexit ${VERIFY_RC:-0}\n")
	run := func(env ...string) error {
		cmd := exec.Command("bash", filepath.Join(root, "scripts", "web-release-build.sh"))
		cmd.Dir = filepath.Join(root, "frontends", "web")
		cmd.Env = append(os.Environ(), append([]string{
			"PATH=" + filepath.Join(root, "bin") + string(os.PathListSeparator) + os.Getenv("PATH"),
			"TMPDIR=" + filepath.Join(root, "tmp"), "VERIFIED=" + filepath.Join(root, "verified"),
		}, env...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Logf("%s", out)
		}
		return err
	}

	dist := filepath.Join(root, "kept", "dist")
	if err := run("WEB_RELEASE_BUILD_DIST=" + dist); err != nil {
		t.Fatalf("with WEB_RELEASE_BUILD_DIST: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dist, "index.html")); err != nil {
		t.Fatalf("the bundle is not kept in WEB_RELEASE_BUILD_DIST: %v", err)
	}
	// A relative dist is the caller's, not frontends/web's.
	cmd := exec.Command("bash", "-c", `cd "$1" && WEB_RELEASE_BUILD_DIST=rel/dist PATH="$2:$PATH" TMPDIR="$3" VERIFIED="$4" bash "$5"`, "_",
		root, filepath.Join(root, "bin"), filepath.Join(root, "tmp"), filepath.Join(root, "verified"), filepath.Join(root, "scripts", "web-release-build.sh"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("relative WEB_RELEASE_BUILD_DIST: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(root, "rel", "dist", "index.html")); err != nil {
		t.Fatalf("a relative WEB_RELEASE_BUILD_DIST is not resolved against the caller's directory: %v", err)
	}
	// A failed verification still keeps the bundle, and still fails.
	if err := os.RemoveAll(dist); err != nil {
		t.Fatal(err)
	}
	if err := run("WEB_RELEASE_BUILD_DIST="+dist, "VERIFY_RC=1"); err == nil {
		t.Fatal("a failed verify-bundle.mjs must fail the script")
	}
	if _, err := os.Stat(filepath.Join(dist, "index.html")); err != nil {
		t.Fatalf("the bundle of a failed verification is not kept: %v", err)
	}
	// Unset: a temporary directory, verified, then removed.
	if err := run(); err != nil {
		t.Fatalf("without WEB_RELEASE_BUILD_DIST: %v", err)
	}
	left, err := os.ReadDir(filepath.Join(root, "tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Fatalf("without WEB_RELEASE_BUILD_DIST the build leaves %d entries in TMPDIR", len(left))
	}
	verified, err := os.ReadFile(filepath.Join(root, "verified"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(verified)), "\n")
	if len(lines) != 4 || lines[0] != dist || !strings.HasPrefix(lines[3], filepath.Join(root, "tmp", "web-release-build.")) {
		t.Fatalf("verify-bundle.mjs judged %q, want the kept dist first and a temporary one last", lines)
	}
}
