package codemod

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/templates"
)

// An edited Vite eslint config gains the exemption once, only in a frontend
// that has the component; one without the old list is told what to add.
func TestTemplateFix_ViteESLintFilterToolbar(t *testing.T) {
	t.Parallel()
	const name, config = "vite-eslint-filter-toolbar", "frontends/web/eslint.config.mjs"
	raw, err := templates.FrontendTemplates().Get("vite-spa/eslint.config.mjs")
	if err != nil {
		t.Fatal(err)
	}
	fixed := "// Edited by the project.\n" + string(raw)
	old := oldify(t, fixed, viteESLintExemptNew, viteESLintExemptOld)
	project := func(t *testing.T, body string, installed bool) string {
		t.Helper()
		dir := t.TempDir()
		tfWrite(t, dir, "frontends/web/package.json", "{}\n")
		tfWrite(t, dir, "frontends/web/vite.config.ts", "export default {}\n")
		tfWrite(t, dir, config, body)
		if installed {
			tfWrite(t, dir, "frontends/web/"+viteFilterToolbar, "export {};\n")
		}
		return dir
	}

	dir := project(t, old, true)
	if rep := runFix(t, dir, name, true); len(rep.Rewrites) != 1 || len(rep.Next) != 0 {
		t.Fatalf("rewrites = %v, next = %v, want the config rewritten", rep.Rewrites, rep.Next)
	}
	if got := tfRead(t, dir, config); got != fixed {
		t.Errorf("rewritten config:\n%s\nwant:\n%s", got, fixed)
	}
	if rep := runFix(t, dir, name, true); len(rep.Rewrites) != 0 {
		t.Errorf("a second run rewrote again: %v", rep.Rewrites)
	}

	if rep := runFix(t, project(t, old, false), name, true); len(rep.Rewrites)+len(rep.Next) != 0 {
		t.Errorf("a frontend without the component: rewrites = %v, next = %v, want none", rep.Rewrites, rep.Next)
	}
	custom := strings.Replace(old, viteESLintExemptOld, `files: ["src/other.tsx"],`, 1)
	if rep := runFix(t, project(t, custom, true), name, true); len(rep.Rewrites) != 0 || len(rep.Next) != 1 {
		t.Errorf("an unrecognised list: rewrites = %v, next = %v, want one instruction", rep.Rewrites, rep.Next)
	}
}
