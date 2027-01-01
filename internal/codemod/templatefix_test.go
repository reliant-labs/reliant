package codemod

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/generator"
	"github.com/reliant-labs/forge/internal/templates"
)

// Once each template has its fix, render it, revert the fixed fragment to
// the old shape, and require the codemod to restore it. While the upstream
// template PR is in flight, fixtures exercise the same changes and verify
// that dependent codemods stay inactive.

// runFix runs the named codemod over dir.
func runFix(t *testing.T, dir, name string, write bool) Report {
	t.Helper()
	c, ok := Lookup(name)
	if !ok {
		t.Fatalf("codemod %s is not registered", name)
	}
	if !c.Upgrade || !c.Advise {
		t.Fatalf("template fix %s must be Upgrade and Advise: upgrade applies it, generate names it", name)
	}
	rep, err := c.Run(dir, Options{Write: write})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return rep
}

func tfWrite(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func tfRead(t *testing.T, dir, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// oldify reverts newFrag in render to oldFrag, failing when the template does
// not carry newFrag exactly once (the template moved; update the codemod).
func oldify(t *testing.T, render, newFrag, oldFrag string) string {
	t.Helper()
	if n := strings.Count(render, newFrag); n != 1 {
		t.Fatalf("the template carries the fixed fragment %d times, want 1 — the template changed; update the codemod's copy of it:\n%s", n, newFrag)
	}
	return strings.Replace(render, newFrag, oldFrag, 1)
}

// assertConverges checks the codemod turns old into want at rel, and that a
// second run is a no-op.
func assertConverges(t *testing.T, name, rel, old, want string) {
	t.Helper()
	dir := t.TempDir()
	tfWrite(t, dir, "go.mod", "module example.com/fx\n\ngo 1.24\n")
	tfWrite(t, dir, rel, old)
	dry := runFix(t, dir, name, false)
	if !dry.Changed() || tfRead(t, dir, rel) != old {
		t.Fatalf("dry run: want a planned rewrite and no write, got %+v", dry)
	}
	rep := runFix(t, dir, name, true)
	if len(rep.Rewrites) != 1 || !strings.HasPrefix(rep.Rewrites[0], rel+": ") {
		t.Fatalf("want one rewrite of %s, got %+v", rel, rep)
	}
	if got := tfRead(t, dir, rel); got != want {
		t.Fatalf("the rewrite is not the template's render: %s", firstDiff(got, want))
	}
	if again := runFix(t, dir, name, true); again.Changed() || len(again.Next) > 0 {
		t.Fatalf("a second run must change nothing, got %+v", again)
	}
}

func TestTemplateFix_ObserveChainLogger(t *testing.T) {
	t.Parallel()
	out, err := templates.InternalPkgTemplates().Render("observe_chain.go.tmpl", struct {
		Name, ImportPath, Module, Flavor, LogLevel string
	}{"store", "store", "example.com/fx", "", "slog.LevelDebug"})
	if err != nil {
		t.Fatal(err)
	}
	render := string(out)
	old := render
	if strings.Contains(render, "var logger *slog.Logger") {
		old = oldify(t, render, observeChainNewLogger, observeChainOldLogger)
		assertConverges(t, "observe-chain-logger", "internal/store/observe_chain.go", old, render)
	} else {
		assertDependantFixInactive(t, "observe-chain-logger", "internal/store/observe_chain.go", old)
		out, _, _ := rewriteObserveChainLogger("observe_chain.go", []byte(old))
		if got, want := string(out), oldify(t, old, observeChainOldLogger, observeChainNewLogger); got != want {
			t.Fatalf("unexpected patch: %s", firstDiff(got, want))
		}
	}

	// A seam that calls a method on logger is listed, never made nil.
	dir := t.TempDir()
	tfWrite(t, dir, "go.mod", "module example.com/fx\n\ngo 1.24\n")
	edited := strings.Replace(old, "\treturn observe.NewComponentChain(", "\tlogger.Info(\"chain built\")\n\treturn observe.NewComponentChain(", 1)
	tfWrite(t, dir, "internal/store/observe_chain.go", edited)
	out, _, next := rewriteObserveChainLogger("observe_chain.go", []byte(edited))
	if out != nil || next == "" {
		t.Fatalf("a seam that uses logger must be listed and left alone, got %s", out)
	}
}

func TestTemplateFix_CmdServerConfig(t *testing.T) {
	t.Parallel()
	block := regexp.MustCompile(`(?s)// ServerConfig is the serverkit\.Config.*?\n}\n\n?`)
	for name, data := range map[string]codegen.CmdServerTemplateData{
		"one config": {Module: "example.com/fx", Name: "fx", ConfigFields: codegen.DefaultConfigFieldNames()},
		"root configs it does not read": {Module: "example.com/fx", Name: "fx", ConfigFields: codegen.DefaultConfigFieldNames(),
			ConfigInputs: []codegen.ServeConfigInput{{Name: "RoleConfig", Doc: "the role config"}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := templates.ProjectTemplates().Render("cmd-tree-serve-graph.go.tmpl", data)
			if err != nil {
				t.Fatal(err)
			}
			render := string(out)
			m := block.FindString(render)
			if m == "" {
				t.Fatalf("the serve-graph template has no ServerConfig — update the codemod:\n%s", render)
			}
			// The codemod writes the block followed by one blank line; the
			// template may abut the next comment. Blank lines aside, the
			// result is the render.
			dir := t.TempDir()
			tfWrite(t, dir, "go.mod", "module example.com/fx\n\ngo 1.24\n")
			rel := "cmd/fx/cmd/serve.go"
			// On disk the file is formatted the way the codemod formats
			// what it rewrites.
			render = string(formatForProject(dir, filepath.Join(dir, rel), []byte(render)))
			old := strings.Replace(render, m, "", 1)
			tfWrite(t, dir, rel, old)
			rep := runFix(t, dir, "cmd-server-config", true)
			if !rep.Changed() {
				t.Fatalf("want a rewrite, got %+v", rep)
			}
			if got, want := dropBlankLines(tfRead(t, dir, rel)), dropBlankLines(render); got != want {
				t.Fatalf("the rewrite is not the template's render: %s", firstDiff(got, want))
			}
			if again := runFix(t, dir, "cmd-server-config", true); again.Changed() {
				t.Fatalf("a second run must change nothing, got %+v", again)
			}
		})
	}

	// A serverkitConfig that reads the command's configs is listed, never
	// given a ServerConfig that hands it none: reliant's refuses an empty
	// rootConfigs, and the template's drops the settings they carry.
	out, err := templates.ProjectTemplates().Render("cmd-tree-serve-graph.go.tmpl", codegen.CmdServerTemplateData{
		Module: "example.com/fx", Name: "fx",
		ConfigInputs: []codegen.ServeConfigInput{{Name: "RoleConfig", Doc: "the role config", Fields: map[string]bool{"Port": true}}}})
	if err != nil {
		t.Fatal(err)
	}
	for name, src := range map[string]string{
		"template": block.ReplaceAllString(string(out), ""),
		"reliant": "package cmd\n\nfunc runRoot() {}\n\nfunc serverkitConfig(cfg *config.Config, configs rootConfigs) (serverkit.Config, error) {\n" +
			"\tif c := configs.RoleConfig; c != nil {\n\t\treturn serverkit.Config{Addr: c.Addr}, nil\n\t}\n\treturn serverkit.Config{}, errNoAddr\n}\n",
	} {
		dir := t.TempDir()
		tfWrite(t, dir, "go.mod", "module example.com/fx\n\ngo 1.24\n")
		tfWrite(t, dir, "cmd/fx/cmd/serve.go", src)
		rep := runFix(t, dir, "cmd-server-config", true)
		if rep.Changed() || tfRead(t, dir, "cmd/fx/cmd/serve.go") != src {
			t.Errorf("%s: rewrote a serve.go whose serverkitConfig reads the command's configs: %+v", name, rep)
		}
		if len(rep.Next) != 1 || !strings.Contains(rep.Next[0], "rootConfigs{RoleConfig: role}") {
			t.Errorf("%s: want the edit listed, got %+v", name, rep)
		}
	}

	// A pre-graph serve.go (no runRoot) never had ServerConfig to gain.
	dir := t.TempDir()
	tfWrite(t, dir, "go.mod", "module example.com/fx\n\ngo 1.24\n")
	tfWrite(t, dir, "cmd/fx/cmd/serve.go", "package cmd\n\nfunc serverkitConfig() {}\n")
	if rep := runFix(t, dir, "cmd-server-config", true); rep.Changed() || len(rep.Next) > 0 {
		t.Fatalf("a serve.go without runRoot must be left alone, got %+v", rep)
	}
}

func TestTemplateFix_SkipsSymlinkedParents(t *testing.T) {
	t.Parallel()
	for _, inside := range []bool{false, true} {
		t.Run(fmt.Sprintf("target inside project=%v", inside), func(t *testing.T) {
			dir := t.TempDir()
			target := t.TempDir()
			if inside {
				target = filepath.Join(dir, "owned")
			}
			tfWrite(t, target, "cmd/serve.go", "old")
			if err := os.MkdirAll(filepath.Join(dir, "cmd"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(dir, "cmd", "fx")); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			fix := templateFix{
				candidates: globCandidates("cmd/*/cmd/serve.go"),
				rewrite: func(_ string, _ []byte) ([]byte, string, string) {
					t.Fatal("must not read a candidate through a symlinked parent")
					return []byte("new"), "changed", ""
				},
			}
			for _, write := range []bool{false, true} {
				rep, err := runTemplateFix(dir, Options{Write: write}, fix)
				if err != nil || rep.Changed() || len(rep.Next) != 0 {
					t.Fatalf("symlinked parent must be skipped: %+v, %v", rep, err)
				}
				if got := tfRead(t, target, "cmd/serve.go"); got != "old" {
					t.Fatalf("symlink target changed: %q", got)
				}
			}
		})
	}
}

func dropBlankLines(s string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

func TestTemplateFix_GolangciAppendAssign(t *testing.T) {
	t.Parallel()
	for _, guard := range []string{"", "on"} {
		out, err := templates.ProjectTemplates().Render("golangci.yml.tmpl", struct {
			Module, TypedAccessGuard, LoaderPackage string
		}{"example.com/fx", guard, "pkg/config"})
		if err != nil {
			t.Fatal(err)
		}
		render := string(out)
		// YAML's plain scalar contains one literal backslash, not two.
		if !strings.Contains(render, `- path: _test\.go`) || !golangciTestRule.MatchString(render) {
			t.Fatal("matcher must recognize the rendered _test\\.go exclusion")
		}
		old := render
		if strings.Contains(render, `text: "appendAssign"`) {
			old = oldify(t, render, golangciAppendAssignRule, "")
		} else {
			render = oldify(t, old, "          - gocognit\n", "          - gocognit\n"+golangciAppendAssignRule)
		}
		assertConverges(t, "golangci-append-assign", ".golangci.yml", old, render)
	}
}

func TestTemplateFix_GolangciGovetFindcall(t *testing.T) {
	t.Parallel()
	for _, guard := range []string{"", "on"} {
		out, err := templates.ProjectTemplates().Render("golangci.yml.tmpl", struct {
			Module, TypedAccessGuard, LoaderPackage string
		}{"example.com/fx", guard, "pkg/config"})
		if err != nil {
			t.Fatal(err)
		}
		render := string(out)
		old := oldify(t, render, golangciFindcallItem, "")
		assertConverges(t, "golangci-govet-findcall", ".golangci.yml", old, render)
	}

	const govet = "linters:\n  settings:\n    govet:\n"
	for _, tc := range []struct {
		name, src, want string
		next            bool
	}{
		{
			name: "items at the key's indent, a comment before the next key",
			src:  govet + "      enable-all: true\n      disable:\n      - shadow\n    # revive's rules\n    revive: {}\n",
			want: govet + "      enable-all: true\n      disable:\n      - shadow\n" + reindent(golangciFindcallItem, "        ", "      ") + "    # revive's rules\n    revive: {}\n",
		},
		{
			name: "last line of the file, no trailing newline",
			src:  govet + "      enable-all: true\n      disable:\n        - shadow",
			want: govet + "      enable-all: true\n      disable:\n        - shadow\n" + golangciFindcallItem,
		},
		{
			name: "already disabled",
			src:  govet + "      enable-all: true\n      disable:\n        - findcall\n",
		},
		{
			name: "already disabled, flow style",
			src:  govet + "      enable-all: true\n      disable: [shadow, findcall]\n",
		},
		{
			name: "explicit findcall name",
			src:  govet + "      enable-all: true\n      disable:\n        - shadow\n      settings:\n        findcall:\n          name: Println\n",
		},
		{
			name: "explicit findcall settings with quoted keys and flow mapping",
			src:  govet + "      enable-all: true\n      disable:\n        - shadow\n      'settings': {\"findcall\": {name: Println}}\n",
		},
		{
			name: "explicit findcall settings through alias",
			src:  "analyzers: &analyzers\n  findcall:\n    name: Println\n" + govet + "      enable-all: true\n      disable:\n        - shadow\n      settings: *analyzers\n",
		},
		{
			name: "explicit findcall settings without disable list",
			src:  govet + "      enable-all: true\n      settings:\n        findcall:\n          name: Println\n",
		},
		{
			name: "govet does not enable all",
			src:  govet + "      enable:\n        - nilness\n",
		},
		{
			name: "flow-style list is listed",
			src:  govet + "      enable-all: true\n      disable: [shadow]\n",
			next: true,
		},
		{
			name: "no disable list is listed",
			src:  govet + "      enable-all: true\n    revive: {}\n",
			next: true,
		},
	} {
		out, _, next := rewriteGolangciGovetFindcall(".golangci.yml", []byte(tc.src))
		if got := string(out); got != tc.want {
			t.Errorf("%s: rewrite:\n%s", tc.name, firstDiff(got, tc.want))
		}
		if (next != "") != tc.next {
			t.Errorf("%s: next = %q, want listed=%v", tc.name, next, tc.next)
		}
	}
}

func TestTemplateFix_TaskfileShortSkipSummary(t *testing.T) {
	t.Parallel()
	golden, err := os.ReadFile(filepath.Join("..", "templates", "testdata", "golden", "Taskfile.yml.golden"))
	if err != nil {
		t.Fatal(err)
	}
	render := string(golden)
	old := render
	if strings.Contains(render, taskfileShortNew) {
		old = oldify(t, render, taskfileShortNew, taskfileShortOld)
		assertConverges(t, "taskfile-short-skip-summary", "Taskfile.yml", old, render)
	} else {
		assertDependantFixInactive(t, "taskfile-short-skip-summary", "Taskfile.yml", old)
		out, _, _ := rewriteTaskfileShortSkipSummary("Taskfile.yml", []byte(old))
		if got, want := string(out), oldify(t, old, taskfileShortOld, taskfileShortNew); got != want {
			t.Fatalf("unexpected patch: %s", firstDiff(got, want))
		}
	}

	// An edited test:short command is not the template's: left alone.
	dir := t.TempDir()
	edited := strings.Replace(old, "go test -short -timeout 60s", "go test -short -timeout 90s", 1)
	tfWrite(t, dir, "Taskfile.yml", edited)
	if rep := runFix(t, dir, "taskfile-short-skip-summary", true); rep.Changed() {
		t.Fatalf("an edited test:short must be left alone, got %+v", rep)
	}
}

// A Tier-2 starter that is still an unedited render is left to upgrade's
// template phase, which replaces it whole; a disowned file is the project's
// decision. Neither is rewritten.
func TestTemplateFix_SkipsPristineAndDisownedFiles(t *testing.T) {
	t.Parallel()
	const path = ".golangci.yml"
	const fix = "golangci-append-assign"
	const old = `linters:
  enable:
    - gocritic
  exclusions:
    rules:
      - path: _test\.go
        linters:
          - gocritic
`

	t.Run("pristine", func(t *testing.T) {
		t.Parallel()
		stamped, ok := checksums.Stamp(path, []byte(old))
		if !ok || checksums.Verify(stamped) != checksums.Pristine {
			t.Fatal("could not stamp a pristine .golangci.yml")
		}
		dir := t.TempDir()
		tfWrite(t, dir, path, string(stamped))
		c, _ := Lookup(fix)
		rep, err := c.Run(dir, Options{Write: true, LeavePristineTemplates: true})
		if err != nil || rep.Changed() {
			t.Fatalf("an unedited render belongs to upgrade's template phase, got %+v, %v", rep, err)
		}
		if rep := runFix(t, dir, fix, true); !rep.Changed() {
			t.Fatalf("an explicit fix may patch a pristine template, got %+v", rep)
		}
	})
	t.Run("pristine by its birth record", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		tfWrite(t, dir, path, old)
		checksums.RecordScaffoldWithHash(dir, path, []byte(old))
		c, _ := Lookup(fix)
		rep, err := c.Run(dir, Options{Write: true, LeavePristineTemplates: true})
		if err != nil || rep.Changed() {
			t.Fatalf("patching it would make upgrade read it as edited, got %+v, %v", rep, err)
		}
	})
	t.Run("disowned", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		tfWrite(t, dir, path, old)
		cs, err := checksums.Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		cs.Disowned[path] = checksums.DisownedEntry{Reason: "ours"}
		if err := checksums.Save(dir, cs); err != nil {
			t.Fatal(err)
		}
		if rep := runFix(t, dir, fix, true); rep.Changed() {
			t.Fatalf("a disowned file must be left alone, got %+v", rep)
		}
	})
}

// firstDiff names the first line where got and want differ, with context.
func firstDiff(got, want string) string {
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := 0; i < len(g) || i < len(w); i++ {
		var gl, wl string
		if i < len(g) {
			gl = g[i]
		}
		if i < len(w) {
			wl = w[i]
		}
		if gl != wl {
			lo := max(0, i-3)
			return fmt.Sprintf("line %d:\n--- got\n%s\n--- want\n%s", i+1,
				strings.Join(g[lo:min(len(g), i+4)], "\n"), strings.Join(w[lo:min(len(w), i+4)], "\n"))
		}
	}
	return "equal"
}

func assertDependantFixInactive(t *testing.T, fix, path, old string) {
	t.Helper()
	dir := t.TempDir()
	tfWrite(t, dir, path, old)
	if rep := runFix(t, dir, fix, true); rep.Changed() || len(rep.Next) != 0 || tfRead(t, dir, path) != old {
		t.Fatalf("%s should be inactive in a binary that lacks the scaffold change: %+v", fix, rep)
	}
}

// The hook forge wrote from v1.0.16 to v1.18 becomes today's hook, byte for
// byte. A later render already lets a pushed ref through, and an edited forge
// hook is pre-push-pinned-forge's to list, so it is listed once.
func TestTemplateFix_PrePushPushedRefs(t *testing.T) {
	t.Parallel()
	old := readPrePushRender(t, "v1.0.16")
	const rel = ".githooks/pre-push"
	assertConverges(t, "pre-push-pushed-refs", rel, old, generator.PrePushHook)

	for name, src := range map[string]string{
		"the v1.19.0 render is left":     readPrePushRender(t, "v1.19.0"),
		"an edited forge hook is left":   strings.Replace(old, "set -e\n", "set -e\necho mine\n", 1),
		"the project's own hook is left": "#!/bin/sh\n# our pre-push, which runs forge lint\nexec make lint\n",
		"today's hook is left":           generator.PrePushHook,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			tfWrite(t, dir, rel, src)
			rep := runFix(t, dir, "pre-push-pushed-refs", true)
			if rep.Changed() || len(rep.Next) > 0 || tfRead(t, dir, rel) != src {
				t.Fatalf("must neither rewrite nor list, got %+v", rep)
			}
		})
	}
}

// Every hook an earlier forge wrote — the v1.0.16 render and the v1.19.0 one,
// which ran whichever forge was on PATH — becomes today's hook, which lints
// with the forge the project pins; an edited forge hook is listed, and a
// project's own hook is left alone.
func TestTemplateFix_PrePushPinnedForge(t *testing.T) {
	t.Parallel()
	const rel = ".githooks/pre-push"
	for _, since := range []string{"v1.0.16", "v1.19.0"} {
		assertConverges(t, "pre-push-pinned-forge", rel, readPrePushRender(t, since), generator.PrePushHook)
	}

	for name, tc := range map[string]struct {
		src      string
		wantNext bool
	}{
		"an edited forge hook is listed": {src: strings.Replace(readPrePushRender(t, "v1.19.0"), "set -e\n", "set -e\necho mine\n", 1), wantNext: true},
		"the project's own hook is left": {src: "#!/bin/sh\n# our pre-push, which runs forge lint\nexec make lint\n"},
		"today's hook is left":           {src: generator.PrePushHook},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			tfWrite(t, dir, rel, tc.src)
			rep := runFix(t, dir, "pre-push-pinned-forge", true)
			if rep.Changed() || tfRead(t, dir, rel) != tc.src {
				t.Fatalf("must not rewrite, got %+v", rep)
			}
			if got := len(rep.Next) > 0; got != tc.wantNext {
				t.Fatalf("listed = %v, want %v: %+v", got, tc.wantNext, rep.Next)
			}
		})
	}
}

// readPrePushRender is the .githooks/pre-push the forge release since first
// wrote, byte for byte (testdata/githooks).
func readPrePushRender(t *testing.T, since string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "githooks", "pre-push."+since))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
