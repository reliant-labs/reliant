package securityreport

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// Supabase Edge Functions with inline npm: imports and no deno.lock: syft
// sees none of their packages, so the scan must say they went unscanned
// rather than pass silently. A deno.lock above them clears the note.
func TestUnlockedDenoImports(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"backend/functions/a/index.ts":      `import postgres from "npm:postgres@3.4.5";` + "\nDeno.serve(() => new Response());\n",
		"backend/functions/b/index.ts":      `import { createClient } from "npm:@supabase/supabase-js@2.45.4";` + "\nconst m = await import(\"jsr:@std/http\");\n",
		"backend/functions/_shared/http.ts": `export const json = (b: unknown) => new Response(JSON.stringify(b));` + "\n",
		"web/node_modules/x/index.js":       `import y from "https://esm.sh/y";` + "\n",
		"web/src/app.ts":                    `import { z } from "./z.ts";` + "\n",
	})
	note := UnlockedDenoImports(root)
	for _, want := range []string{"2 Deno source file(s)", "backend/functions/a/index.ts", "3 package specifier(s)", "NOT scanned", "deno.lock"} {
		if !strings.Contains(note, want) {
			t.Errorf("note lacks %q: %s", want, note)
		}
	}
	if strings.Contains(note, "node_modules") {
		t.Errorf("note counts node_modules: %s", note)
	}
	writeTree(t, root, map[string]string{"backend/deno.lock": "{}"})
	if note := UnlockedDenoImports(root); note != "" {
		t.Errorf("a deno.lock above the functions still notes: %s", note)
	}
}

// The text report prints every suggested fix, not only the first: for a
// secret the second is how to mark a false positive (a test fixture), and
// --json was the only place it showed.
func TestWriteTextPrintsEveryFix(t *testing.T) {
	r := &Report{Dir: ".", Findings: []Finding{{
		Kind: KindSecret, Action: ActionBlock, Summary: "generic-api-key at test/fixture.json:8",
		Suggested: []Suggestion{{Text: "revoke the credential"}, {Text: "not a secret (a test fixture): add it to .gitleaksignore"}},
	}}}
	r.Finalize()
	var b strings.Builder
	WriteText(&b, r)
	if !strings.Contains(b.String(), "fix: revoke the credential") || !strings.Contains(b.String(), " or: not a secret (a test fixture)") {
		t.Fatalf("text report:\n%s", b.String())
	}
}
