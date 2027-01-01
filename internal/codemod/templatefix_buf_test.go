package codemod

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/templates"
)

func TestTemplateFix_BufBreakingIdempotency(t *testing.T) {
	t.Parallel()
	out, err := templates.CITemplates("github").Render("proto-breaking.yml.tmpl", templates.CIWorkflowData{PermContents: "read"})
	if err != nil {
		t.Fatal(err)
	}
	render := string(out)
	old, _, ok := strings.Cut(render, "      - name: Check directional proto compatibility\n")
	if !ok {
		t.Fatal("missing directional check")
	}
	old = strings.Replace(old, "          # Install buf; the directional check below filters only additive changes.\n          breaking: false", "          breaking: true", 1)
	assertConverges(t, "buf-breaking-idempotency", ".github/workflows/proto-breaking.yml", old, render)
	if got, _, next := rewriteBufBreakingIdempotency("", []byte("custom workflow")); got != nil || next == "" {
		t.Fatal("custom workflow must be left for manual integration")
	}
}

// Ranger's buf.yaml carried its own exception for RPC_SAME_IDEMPOTENCY_LEVEL,
// written before the directional check existed. The fix integrated the check
// and left the exception, which switches the check off for those protos:
// dropping NO_SIDE_EFFECTS from a shipped read there would pass. Ranger
// removed it by hand; the fix now does, byte for byte as Ranger did, in the
// same run that adds the check and in a later one.
func TestTemplateFix_BufBreakingIdempotencyRemovesAHandMadeException(t *testing.T) {
	t.Parallel()
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join("testdata", "bufyaml", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	before, after := read("ranger-before.buf.yaml.txt"), read("ranger-after.buf.yaml.txt")
	out, err := templates.CITemplates("github").Render("proto-breaking.yml.tmpl", templates.CIWorkflowData{PermContents: "read"})
	if err != nil {
		t.Fatal(err)
	}
	withCheck := string(out)
	withoutCheck, _, _ := strings.Cut(withCheck, protoBreakingCheck)
	withoutCheck = strings.Replace(withoutCheck, "          # Install buf; the directional check below filters only additive changes.\n          breaking: false", "          breaking: true", 1)

	for name, wf := range map[string]string{"the run that adds the check": withoutCheck, "a later run": withCheck} {
		dir := t.TempDir()
		tfWrite(t, dir, "go.mod", "module example.com/fx\n\ngo 1.24\n")
		tfWrite(t, dir, protoBreakingRel, wf)
		tfWrite(t, dir, bufYAMLRel, before)
		rep := runFix(t, dir, "buf-breaking-idempotency", true)
		if got := tfRead(t, dir, bufYAMLRel); got != after {
			t.Fatalf("%s: buf.yaml is not what ranger wrote by hand: %s", name, firstDiff(got, after))
		}
		if tfRead(t, dir, protoBreakingRel) != withCheck {
			t.Errorf("%s: the workflow does not carry the check", name)
		}
		if !strings.Contains(strings.Join(rep.Rewrites, "\n"), "buf.yaml: removed the RPC_SAME_IDEMPOTENCY_LEVEL exception (breaking.ignore_only)") {
			t.Errorf("%s: rewrites = %v", name, rep.Rewrites)
		}
		if again := runFix(t, dir, "buf-breaking-idempotency", true); again.Changed() || len(again.Next) > 0 {
			t.Errorf("%s: a second run must change nothing, got %+v", name, again)
		}
	}

	// A workflow the fix cannot integrate (customized) keeps the exception:
	// without the check, it is what lets a NO_SIDE_EFFECTS declaration land.
	dir := t.TempDir()
	tfWrite(t, dir, "go.mod", "module example.com/fx\n\ngo 1.24\n")
	tfWrite(t, dir, protoBreakingRel, "name: our own\n")
	tfWrite(t, dir, bufYAMLRel, before)
	if rep := runFix(t, dir, "buf-breaking-idempotency", true); tfRead(t, dir, bufYAMLRel) != before || len(rep.Next) != 1 {
		t.Errorf("a customized workflow: buf.yaml must stay and the workflow be listed, got %+v", rep)
	}
}

// The exception's other spellings: an except item (the list kept, or removed
// when it was the only item), the sole ignore_only entry (ignore_only goes),
// and a flow-style list, which is listed rather than edited. Unrelated rules
// and entries are kept.
func TestRewriteBufIdempotencyException(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ in, want string }{
		"except item among others": {
			"breaking:\n  use:\n    - FILE\n  except:\n    - FIELD_NO_DELETE\n    # reads gained NO_SIDE_EFFECTS\n    - RPC_SAME_IDEMPOTENCY_LEVEL\n    - ENUM_NO_DELETE\nlint:\n  use:\n    - STANDARD\n",
			"breaking:\n  use:\n    - FILE\n  except:\n    - FIELD_NO_DELETE\n    - ENUM_NO_DELETE\nlint:\n  use:\n    - STANDARD\n",
		},
		"except holding only the rule": {
			"breaking:\n  use:\n    - FILE\n  # buf cannot tell the direction\n  except:\n    - RPC_SAME_IDEMPOTENCY_LEVEL\n\nlint:\n  use:\n    - STANDARD\n",
			"breaking:\n  use:\n    - FILE\n\nlint:\n  use:\n    - STANDARD\n",
		},
		"the sole ignore_only entry": {
			"breaking:\n  use:\n    - FILE\n  ignore_only:\n    RPC_SAME_IDEMPOTENCY_LEVEL:\n      - proto/a.proto\n  ignore:\n    - proto/internal\n",
			"breaking:\n  use:\n    - FILE\n  ignore:\n    - proto/internal\n",
		},
		"not excepted": {"breaking:\n  use:\n    - FILE\n", ""},
		// lint, not breaking: not the check's rule set.
		"a lint mention": {"lint:\n  except:\n    - RPC_SAME_IDEMPOTENCY_LEVEL\nbreaking:\n  use:\n    - FILE\n", ""},
	} {
		got, _, next := rewriteBufIdempotencyException([]byte(tc.in))
		if string(got) != tc.want || next != "" {
			t.Errorf("%s: got %q (next %q), want %q", name, got, next, tc.want)
		}
	}
	if got, _, next := rewriteBufIdempotencyException([]byte("breaking:\n  use: [FILE]\n  except: [FIELD_NO_DELETE, RPC_SAME_IDEMPOTENCY_LEVEL]\n")); got != nil || next == "" {
		t.Errorf("a flow-style except must be listed, got %q next %q", got, next)
	}
}

// The exception goes only in a run that leaves the workflow with the check.
// `forge fix buf-breaking-idempotency --scope buf.yaml` on the old scaffold
// used to remove it and keep the old workflow, so every additive
// NO_SIDE_EFFECTS declaration then failed CI; a symlinked workflow, which a
// template fix never rewrites, did the same. Either way buf.yaml now stays.
// Scoped to both files, or with the check already in the workflow, it goes.
func TestTemplateFix_BufBreakingIdempotencyKeepsTheExceptionWhenTheWorkflowStays(t *testing.T) {
	t.Parallel()
	before, err := os.ReadFile(filepath.Join("testdata", "bufyaml", "ranger-before.buf.yaml.txt"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := templates.CITemplates("github").Render("proto-breaking.yml.tmpl", templates.CIWorkflowData{PermContents: "read"})
	if err != nil {
		t.Fatal(err)
	}
	withCheck := string(out)
	oldWF, _, _ := strings.Cut(withCheck, protoBreakingCheck)
	oldWF = strings.Replace(oldWF, "          # Install buf; the directional check below filters only additive changes.\n          breaking: false", "          breaking: true", 1)
	project := func(t *testing.T, wf string) string {
		dir := t.TempDir()
		tfWrite(t, dir, "go.mod", "module example.com/fx\n\ngo 1.24\n")
		tfWrite(t, dir, protoBreakingRel, wf)
		tfWrite(t, dir, bufYAMLRel, string(before))
		return dir
	}
	run := func(t *testing.T, dir string, scope ...string) Report {
		t.Helper()
		sc, err := ParseScope(dir, scope)
		if err != nil {
			t.Fatal(err)
		}
		c, _ := Lookup("buf-breaking-idempotency")
		rep, err := c.Run(dir, Options{Write: true, Scope: sc})
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}

	t.Run("scoped to buf.yaml, old workflow", func(t *testing.T) {
		t.Parallel()
		dir := project(t, oldWF)
		if rep := run(t, dir, bufYAMLRel); rep.Changed() {
			t.Errorf("rewrote %v", rep.Rewrites)
		}
		if tfRead(t, dir, bufYAMLRel) != string(before) || tfRead(t, dir, protoBreakingRel) != oldWF {
			t.Error("buf.yaml lost its exception while the workflow kept the old check")
		}
	})
	t.Run("scoped to buf.yaml, workflow already checked", func(t *testing.T) {
		t.Parallel()
		dir := project(t, withCheck)
		run(t, dir, bufYAMLRel)
		if strings.Contains(tfRead(t, dir, bufYAMLRel), bufIdempotencyRule) {
			t.Error("the exception was kept beside a workflow that has the check")
		}
	})
	t.Run("scoped to both", func(t *testing.T) {
		t.Parallel()
		dir := project(t, oldWF)
		run(t, dir, protoBreakingRel, bufYAMLRel)
		if tfRead(t, dir, protoBreakingRel) != withCheck || strings.Contains(tfRead(t, dir, bufYAMLRel), bufIdempotencyRule) {
			t.Error("a run scoped to both files must rewrite both")
		}
	})
	t.Run("symlinked workflow", func(t *testing.T) {
		t.Parallel()
		dir := project(t, oldWF)
		real := filepath.Join(t.TempDir(), "proto-breaking.yml")
		if err := os.WriteFile(real, []byte(oldWF), 0o644); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, filepath.FromSlash(protoBreakingRel))
		if err := os.Remove(link); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, link); err != nil {
			t.Fatalf("create workflow symlink fixture: %v", err)
		}
		if rep := run(t, dir); rep.Changed() {
			t.Errorf("rewrote %v", rep.Rewrites)
		}
		if tfRead(t, dir, bufYAMLRel) != string(before) {
			t.Error("buf.yaml lost its exception beside a symlinked workflow the fix does not rewrite")
		}
	})
}

// A rule written as a block scalar spans lines the line-wise edit does not
// see: deleting only `- >-` left the rule's text as a continuation of
// FIELD_NO_DELETE, which still parses (as the rule "FIELD_NO_DELETE
// RPC_SAME_IDEMPOTENCY_LEVEL"). It is listed, never edited, and the
// semantic check refuses any edit that changes an unrelated value.
func TestRewriteBufIdempotencyException_RefusesAMultilineItem(t *testing.T) {
	t.Parallel()
	for name, src := range map[string]string{
		"folded":  "breaking:\n  use:\n    - FILE\n  except:\n    - FIELD_NO_DELETE\n    - >-\n      RPC_SAME_IDEMPOTENCY_LEVEL\n",
		"literal": "breaking:\n  use:\n    - FILE\n  except:\n    - FIELD_NO_DELETE\n    - |-\n      RPC_SAME_IDEMPOTENCY_LEVEL\n",
	} {
		if out, _, next := rewriteBufIdempotencyException([]byte(src)); out != nil || next == "" {
			t.Errorf("%s: want it listed and left alone, got %q (next %q)", name, out, next)
		}
	}
	const before = "breaking:\n  except:\n    - FIELD_NO_DELETE\n    - >-\n      RPC_SAME_IDEMPOTENCY_LEVEL\n"
	const bad = "breaking:\n  except:\n    - FIELD_NO_DELETE\n      RPC_SAME_IDEMPOTENCY_LEVEL\n"
	if bufExceptionRemovedOnly([]byte(before), []byte(bad)) {
		t.Error("an edit that folded the rule into FIELD_NO_DELETE passed the check")
	}
	if !bufExceptionRemovedOnly([]byte(before), []byte("breaking:\n  except:\n    - FIELD_NO_DELETE\n")) {
		t.Error("removing exactly the rule failed the check")
	}
}
