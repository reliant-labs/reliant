package lint

import (
	"os"
	"path/filepath"
	"testing"
)

// The lint used to pass in a project whose directory is a symlink: it walked
// the link, and no file.
func TestCallerPathsThroughALink(t *testing.T) {
	root := t.TempDir()
	src := "package zz\n\nimport (\n\t\"path/filepath\"\n\t\"runtime\"\n)\n\nfunc dir() string {\n\t_, file, _, _ := runtime.Caller(0)\n\treturn filepath.Join(filepath.Dir(file), \"testdata\")\n}\n"
	if err := os.WriteFile(filepath.Join(root, "zz.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	for _, dir := range []string{root, link} {
		findings, err := collectCallerPathFindings(dir)
		if err != nil || len(findings) != 1 || findings[0].File != "zz.go" {
			t.Errorf("collectCallerPathFindings(%s) = %+v, %v; want the one in zz.go", dir, findings, err)
		}
	}
}
