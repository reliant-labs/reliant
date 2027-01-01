package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/releasekey"
)

func TestRecordAppendsTheKeysTheTreeDeclares(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, filepath.FromSlash(releasekey.LedgerFile))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	const before = "# written by the release\nlint-rule old-rule v1.49.0\n"
	if err := os.WriteFile(path, []byte(before), 0o644); err != nil {
		t.Fatal(err)
	}
	read := func() string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	var out bytes.Buffer
	if err := record(root, "v1.50.0", nil, &out); err != nil || read() != before {
		t.Fatalf("nothing to record: err=%v, ledger:\n%s", err, read())
	}
	keys := []releasekey.Key{{Kind: releasekey.LintRule, ID: "new-rule"}, {Kind: releasekey.Codemod, ID: "new-fix"}}
	if err := record(root, "v1.50.0", keys, &out); err != nil {
		t.Fatal(err)
	}
	after := before + "lint-rule new-rule v1.50.0\ncodemod new-fix v1.50.0\n"
	if read() != after {
		t.Errorf("ledger:\n%s\nwant:\n%s", read(), after)
	}
	if !strings.Contains(out.String(), "codemod new-fix ships in v1.50.0") {
		t.Errorf("the run does not name what it recorded:\n%s", out.String())
	}
	if err := record(root, "v1.51.0", keys, &out); err == nil || read() != after {
		t.Errorf("a shipped key was recorded again: err=%v, ledger:\n%s", err, read())
	}
}
