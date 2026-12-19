package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func unstartedFixture() *unstartedStack {
	return &unstartedStack{Env: "dev", Worktree: "rollout-160", Previews: []blockPreview{{Key: "rollout-160", Base: 21040}}}
}

// Only an address on THIS machine at a previewed port is the primary
// checkout's stack; a remote server or another port is not refused.
func TestUnstartedStackPreviewsOnlyLocalPreviewedAddresses(t *testing.T) {
	u := unstartedFixture()
	for dsn, want := range map[string]bool{
		"postgres://u:p@localhost:21040/app":                true,
		"postgres://u:p@127.0.0.1:21040/app":                true,
		"postgres://u:p@host.k3d.internal:21040/app":        true,
		"host=localhost port=21040 dbname=app":              true,
		"postgres://u:p@localhost:21140/app":                false, // this worktree's own block
		"postgres://u:p@localhost:5432/app":                 false,
		"postgres://u:p@db.example.com:21040/app":           false,
		"postgres://u:p@localhost:5432,localhost:21040/app": true,
		"postgres://u:p@db.example.com:5432,db2:21040/app":  false,
		"not a dsn at all ://":                              false,
	} {
		if got := u.previewsDSN(dsn); got != want {
			t.Errorf("previewsDSN(%q) = %v, want %v", dsn, got, want)
		}
	}
	for raw, want := range map[string]bool{
		"http://localhost:21040/":             true,
		"http://api.localhost:21040/":         true,
		"http://API.LOCALHOST.:21040/":        true,
		"http://127.0.0.1:21040/":             true,
		"http://[::1]:21040/":                 true,
		"http://host.k3d.internal:21040/":     true,
		"http://host.docker.internal:21040/":  true,
		"http://localhost/":                   false,
		"http://localhost:8080/":              false,
		"https://api.example.com:21040/":      false,
		"http://localhost.example.com:21040/": false,
		"http://192.0.2.1:21040/":             false,
	} {
		if got := u.previewsURL(raw); got != want {
			t.Errorf("previewsURL(%q) = %v, want %v", raw, got, want)
		}
	}
	var none *unstartedStack
	if none.previewsDSN("postgres://u:p@localhost:21040/app") || none.previewsURL("http://localhost:21040") {
		t.Error("a nil *unstartedStack (the primary checkout, or a started worktree) previews nothing")
	}
}

func TestStackNotStartedErrorSaysWhatToDo(t *testing.T) {
	var err error = unstartedFixture().refusal("its database", "pass --dsn to name a database explicitly")
	var typed *stackNotStartedError
	if !errors.As(err, &typed) {
		t.Fatalf("refusal is not a *stackNotStartedError: %T", err)
	}
	for _, want := range []string{"has not been started", `"rollout-160"`, "21040", "primary checkout", "env up dev", "--dsn"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal must say %q; got: %v", want, err)
		}
	}
}

// The child reports its previews through stdout; the parent reads them back
// into the same record, deduplicated, preserving the rendered bytes.
func TestBlockPreviewReportRoundTrip(t *testing.T) {
	var report bytes.Buffer
	out := []byte("raw output\n\x00")
	child := &blockPreviews{}
	child.add("rollout-160", 21040)
	child.add("rollout-160", 21040)
	child.add("rollout-160", 21050)
	if err := writeBlockPreviewReport(&report, out, child); err != nil {
		t.Fatal(err)
	}
	parent := &blockPreviews{}
	if got, err := readBlockPreviewReport(report.Bytes(), parent); err != nil || !bytes.Equal(got, out) {
		t.Fatalf("output round trip = %q, %v", got, err)
	}
	if got := parent.all(); len(got) != 2 || got[0] != (blockPreview{"rollout-160", 21040}) || got[1] != (blockPreview{"rollout-160", 21050}) {
		t.Fatalf("round trip = %+v", got)
	}

	report.Reset()
	if err := writeBlockPreviewReport(&report, nil, &blockPreviews{}); err != nil {
		t.Fatal(err)
	}
	if _, err := readBlockPreviewReport(report.Bytes(), parent); err != nil || len(parent.all()) != 2 {
		t.Fatalf("an empty report must add nothing: %v %+v", err, parent.all())
	}
}

func TestBlockPreviewReportRejectsFilesystemPaths(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing.json")
	original := []byte("do not replace")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{path, filepath.Join(t.TempDir(), "new.json")} {
		err := runKCLEval(&cobra.Command{}, "unused.k", kclEvalFlags{
			processRooted: true, renderEnv: "dev", renderContext: "inspect", previewReport: target,
		})
		if err == nil || !strings.Contains(err.Error(), "filesystem paths are not accepted") {
			t.Fatalf("report path %q: %v", target, err)
		}
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("existing file changed: %q, %v", got, err)
	}
}

// `forge dev cluster urls` refuses a previewed URL; `forge dev cluster status` reports it.
func TestDevURLsAndStatusOnUnstartedWorktree(t *testing.T) {
	u := unstartedFixture()
	previewed := []IngressURL{{Route: "api", URL: "http://localhost:21040/"}}
	var typed *stackNotStartedError
	if err := refusePreviewedURLs(u, previewed); !errors.As(err, &typed) {
		t.Fatalf("dev urls on a previewed port = %v, want the refusal", err)
	}
	if err := refusePreviewedURLs(nil, previewed); err != nil {
		t.Fatalf("the primary checkout prints its URLs as before: %v", err)
	}
	if err := refusePreviewedURLs(u, []IngressURL{{Route: "api", URL: "http://localhost:8080/"}}); err != nil {
		t.Fatalf("a fixed-port URL is not refused: %v", err)
	}
	if err := refusePreviewedURLs(u, []IngressURL{{Route: "api", URL: "https://api.example.com:21040/"}}); err != nil {
		t.Fatalf("a remote URL at a previewed port is not refused: %v", err)
	}

	rows := []ingressURLEntry{{Route: "api", URL: "http://localhost:21040/"}, {Route: "web", URL: "http://localhost:8080/"}}
	kept, notice := withoutPreviewedIngress(rows, u)
	if len(kept) != 1 || kept[0].Route != "web" || !strings.Contains(notice, "has not been started") {
		t.Fatalf("dev status = %+v, %q; want only the fixed-port route and a notice", kept, notice)
	}
	if kept, notice := withoutPreviewedIngress(rows, nil); len(kept) != 2 || notice != "" {
		t.Fatalf("the primary checkout's status is unchanged: %+v, %q", kept, notice)
	}
}

func TestEnvExecPreviewedValue(t *testing.T) {
	u := unstartedFixture()
	if got := previewedValue(u, map[string]string{"API_URL": "https://api.example.com:21040/"}); got != "" {
		t.Errorf("a remote workload URL at a previewed port is not refused, got %q", got)
	}
	if got := previewedValue(u, map[string]string{"PORT": "8080", "DATABASE_URL": "postgres://u:p@localhost:21040/app", "NAME": "x"}); got != "DATABASE_URL" {
		t.Errorf("previewedValue = %q, want DATABASE_URL", got)
	}
	for dsn, want := range map[string]string{
		"host=localhost port=21040 dbname=app":                     "DATABASE_URL",
		"host=localhost port=5432 dbname=app":                      "",
		"host=db.example.com port=21040 dbname=app":                "",
		"host=db.example.com,localhost port=5432,21040 dbname=app": "DATABASE_URL",
	} {
		if got := previewedValue(u, map[string]string{"DATABASE_URL": dsn}); got != want {
			t.Errorf("previewedValue(%q) = %q, want %q", dsn, got, want)
		}
	}
	if got := previewedValue(u, map[string]string{"PORT": "21040"}); got != "PORT" {
		t.Errorf("previewedValue = %q, want PORT", got)
	}
	if got := previewedValue(u, map[string]string{"PORT": "8080", "DATABASE_URL": "postgres://u:p@localhost:5432/app"}); got != "" {
		t.Errorf("previewedValue = %q, want none", got)
	}
	if got := previewedValue(nil, map[string]string{"PORT": "21040"}); got != "" {
		t.Errorf("a nil *unstartedStack refuses nothing, got %q", got)
	}
}
