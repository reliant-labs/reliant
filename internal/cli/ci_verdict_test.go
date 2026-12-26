package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/internal/cigate"
	"github.com/reliant-labs/forge/internal/exitcode"
)

// verdictRepo is a bare remote and a clone of it holding one commit.
func verdictRepo(t *testing.T, files map[string]string) (clone string) {
	t.Helper()
	seed := t.TempDir()
	g := func(dir string, args ...string) {
		gitIn(t, dir, append([]string{"-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false"}, args...)...)
	}
	g(seed, "init", "-q", "-b", "main")
	for rel, body := range files {
		p := filepath.Join(seed, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	g(seed, "add", "-A")
	g(seed, "commit", "-q", "-m", "init")
	bare := filepath.Join(t.TempDir(), "remote.git")
	g(seed, "clone", "-q", "--bare", seed, bare)
	clone = filepath.Join(t.TempDir(), "clone")
	g(seed, "clone", "-q", bare, clone)
	return clone
}

// record then show: found by tree with exit 0, a fail is a verdict too, a
// different definition or exclude set finds nothing (exit 1), and --exclude
// lets a release commit that touched only the excluded paths reuse the
// verdict of the commit it was cut from.
func TestCIVerdict_RecordShowExclude(t *testing.T) {
	ctx := context.Background()
	repo := verdictRepo(t, map[string]string{"main.go": "package main\n", "CHANGELOG.md": "v1\n", "gate.sh": "go test ./...\n"})
	excl := []string{"CHANGELOG.md"}
	flags := func(defs ...string) verdictFlags {
		return verdictFlags{tree: "HEAD", gate: "main", remote: "origin", defs: defs, dir: repo}
	}

	f := flags("@"+filepath.Join(repo, "gate.sh"), "go1.27.4")
	if _, err := runVerdictShow(ctx, f); exitcode.Of(err) != verdictExitNone {
		t.Fatalf("show before any record: exit %d (%v)", exitcode.Of(err), err)
	}
	f.excludes = excl
	rec, err := runVerdictRecord(ctx, f, "fail", "", `{"failures":["unit"]}`, true)
	if err != nil {
		t.Fatal(err)
	}
	if !rec.Pushed || rec.Record.FullTree == "" || rec.Record.FullTree == rec.Record.Tree || len(rec.Record.Excluded) != 1 || rec.Record.Commit == "" {
		t.Fatalf("record = %+v", rec.Record)
	}

	// The release commit: only the excluded path changed.
	if err := os.WriteFile(filepath.Join(repo, "CHANGELOG.md"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "-am", "release v2")
	// Drop the local notes: the verdict must come from the remote.
	gitIn(t, repo, "update-ref", "-d", "refs/notes/forge-ci-verdicts")

	doc, err := runVerdictShow(ctx, f)
	if err != nil {
		t.Fatalf("show with the same excludes on the release commit: %v", err)
	}
	if !doc.Found || doc.Verdict.Result != "fail" || doc.FullTree == "" || string(doc.Verdict.Detail) != `{"failures":["unit"]}` {
		t.Fatalf("show = %+v", doc)
	}
	for name, other := range map[string]verdictFlags{
		"no excludes (pure tree)": flags("@"+filepath.Join(repo, "gate.sh"), "go1.27.4"),
		"another definition": func() verdictFlags {
			o := flags("@"+filepath.Join(repo, "gate.sh"), "go1.28.0")
			o.excludes = excl
			return o
		}(),
		"another exclude set":      func() verdictFlags { o := f; o.excludes = []string{"CHANGELOG.md", "README.md"}; return o }(),
		"another gate of the same": func() verdictFlags { o := f; o.gate = "release"; return o }(),
	} {
		if _, err := runVerdictShow(ctx, other); exitcode.Of(err) != verdictExitNone {
			t.Errorf("%s: exit %d (%v), want %d", name, exitcode.Of(err), err, verdictExitNone)
		}
	}

	// A --commit whose tree is not --tree's is refused; so is a bad --result.
	bad := f
	bad.tree = "HEAD~1"
	if _, err := runVerdictRecord(ctx, bad, "pass", "HEAD", "", false); exitcode.Of(err) != verdictExitError {
		t.Errorf("mismatched --commit: exit %d (%v)", exitcode.Of(err), err)
	}
	if _, err := runVerdictRecord(ctx, f, "green", "", "", false); exitcode.Of(err) != verdictExitError {
		t.Errorf("--result green: exit %d", exitcode.Of(err))
	}
	// A pass recorded later is the verdict show reports.
	if _, err := runVerdictRecord(ctx, f, "pass", "", "", false); err != nil {
		t.Fatal(err)
	}
	if doc, err := runVerdictShow(ctx, f); err != nil || doc.Verdict.Result != "pass" || len(doc.Records) != 2 {
		t.Errorf("after a later pass: %+v, %v", doc.Verdict, err)
	}
}

// --json stamps the head the exit code is read from, also when nothing was
// found.
func TestCIVerdict_JSONHead(t *testing.T) {
	cmd := newCIVerdictShowCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	doc := verdictShowDoc{Gate: "main", Records: []cigate.VerdictRecord{}}
	err := emitVerdict(cmd, true, verdictShowSchema, &doc.Head, &doc, exitCodeError{code: verdictExitNone, verdict: true, msg: "none"}, nil)
	if exitcode.Of(err) != verdictExitNone {
		t.Fatalf("exit %d", exitcode.Of(err))
	}
	var got map[string]any
	if json.Unmarshal(out.Bytes(), &got) != nil || got["schema"] != verdictShowSchema || got["exit_code"] != float64(verdictExitNone) || got["ok"] != false || got["found"] != false {
		t.Fatalf("document = %s", out.String())
	}
}
