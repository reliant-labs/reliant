// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/reliant-labs/reliant/internal/forgetest"
)

// recipeActions parses the post-deploy recipe's exit-code bullets out of the
// live capabilities guide, so the scenario below branches on what agents are
// actually told, not on a copy.
func recipeActions(t *testing.T) map[int]string {
	t.Helper()
	bullet := regexp.MustCompile(`(?m)^- \*\*(\d+):\*\*\s*(.*(?:\n  .*)*)`)
	out := map[int]string{}
	for _, m := range bullet.FindAllStringSubmatch(reliantCapabilities, -1) {
		code := 0
		for _, c := range m[1] {
			code = code*10 + int(c-'0')
		}
		out[code] = strings.Join(strings.Fields(m[2]), " ")
	}
	return out
}

// An agent session reads forge's document, takes exit_code from it, and acts on
// the recipe's bullet for that code. Canned documents have forge's real shape
// (schema forge.obs.check/v1).
func TestPostDeployRecipe_BranchesOnExitCode(t *testing.T) {
	actions := recipeActions(t)
	for code, want := range map[int]string{
		0: "done",
		1: "suggested[]",
		2: "not proven good",
		8: "Check again later",
	} {
		got, ok := actions[code]
		if !ok || !strings.Contains(got, want) {
			t.Errorf("exit %d: recipe bullet = %q, want it to say %q", code, got, want)
		}
	}
	if !strings.Contains(actions[2], `never "passed"`) {
		t.Error(`exit 2 must say it is never reported as "passed"`)
	}
	// forge's obs check puts low traffic on exit 2 — a closed window, final
	// for the promotion — and keeps 8 for a --wait timeout. Guidance that
	// read 8 as "not enough data yet" had agents misread a quiet site's 2
	// (forge bug report 07d1d05f).
	if !strings.Contains(actions[2], "low_traffic") || !strings.Contains(actions[2], "do not poll") {
		t.Errorf("exit 2 must say low traffic lands there and is final: %q", actions[2])
	}
	// A quiet release is answered at once with a serving check: the
	// recipe reads it, so an agent reports a verified live release rather
	// than waiting out or re-running the check.
	if !strings.Contains(actions[2], "serving.state") || !strings.Contains(actions[1], "not_serving") {
		t.Errorf("exits 1 and 2 must read serving.state: %q / %q", actions[1], actions[2])
	}
	if !strings.Contains(actions[8], "--wait") || strings.Contains(strings.ToLower(actions[8]), "not enough data") {
		t.Errorf("exit 8 is the --wait timeout, not low traffic: %q", actions[8])
	}
	for _, doc := range []string{
		`{"schema":"forge.obs.check/v1","ok":true,"exit_code":0,"findings":[],"suggested":[]}`,
		`{"schema":"forge.obs.check/v1","ok":false,"exit_code":1,"findings":[{"code":"new_issue"}],"suggested":["forge obs issue abc"]}`,
		`{"schema":"forge.obs.check/v1","ok":false,"exit_code":2,"findings":[],"suggested":[]}`,
		`{"schema":"forge.obs.check/v1","ok":false,"exit_code":8,"findings":[],"suggested":[]}`,
	} {
		var parsed struct {
			ExitCode int `json:"exit_code"`
		}
		if err := json.Unmarshal([]byte(doc), &parsed); err != nil {
			t.Fatal(err)
		}
		if actions[parsed.ExitCode] == "" {
			t.Errorf("document with exit_code %d has no recipe branch", parsed.ExitCode)
		}
	}
}

// With a real forge, the document an agent branches on carries the fields the
// recipe reads, even when forge cannot look (no environment here). It is the
// pinned forge even in this temp dir, outside the project: forgetest never
// returns a `reliant forge` that would run reliant's built-in forge there.
func TestPostDeployRecipe_RealForgeDocumentHasTheBranchedFields(t *testing.T) {
	forge := forgetest.Pinned(t)
	cmd := forge.Command(t.Context(), "obs", "check", "dev", "--json")
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "FORGE_CREDENTIAL_HELPER=")
	out, _ := cmd.Output() // a non-zero exit is the point; the document is on stdout
	var doc struct {
		Schema    string   `json:"schema"`
		ExitCode  *int     `json:"exit_code"`
		Suggested []string `json:"suggested"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("not a JSON document: %v\n%s", err, out)
	}
	if doc.Schema != "forge.obs.check/v1" || doc.ExitCode == nil {
		t.Fatalf("document = %+v, want schema forge.obs.check/v1 and an exit_code", doc)
	}
	if actions := recipeActions(t); actions[*doc.ExitCode] == "" {
		t.Errorf("exit_code %d has no recipe branch", *doc.ExitCode)
	}
}
