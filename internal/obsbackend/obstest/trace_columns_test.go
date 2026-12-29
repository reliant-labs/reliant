package obstest

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestTraceQueriesReadOnlyColumnsOlderTablesHave: the ClickHouse exporter
// creates otel_traces once (CREATE TABLE IF NOT EXISTS) and never alters it.
// v0.167.0 added ScopeAttributes and the ALIAS columns ResourceAttributeItems
// and SpanAttributeItems, so a project whose table an older collector created
// has none of them, while exporter_schema.sql (v0.167.0's shape) has all three.
// A query naming one would pass every test here and fail on that project's
// database. A legitimate otel_logs read of ScopeAttributes (that table has
// had it for longer) should narrow this check to otel_traces, not drop it.
func TestTraceQueriesReadOnlyColumnsOlderTablesHave(t *testing.T) {
	testkit.Slow(t, "reads every source file under pkg, internal and kcl")
	newer := []string{"ScopeAttributes", "ResourceAttributeItems", "SpanAttributeItems"}
	root := filepath.Join("..", "..", "..")
	for _, top := range []string{"pkg", "internal", "kcl"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if n := d.Name(); n == "testdata" || n == "node_modules" || (n != "." && n != ".." && strings.HasPrefix(n, ".")) {
					return filepath.SkipDir
				}
				return nil
			}
			switch filepath.Ext(path) {
			case ".go", ".sql", ".k", ".tmpl":
			default:
				return nil
			}
			if strings.HasSuffix(path, "_test.go") || filepath.Base(path) == "exporter_schema.sql" {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for _, col := range newer {
				if strings.Contains(string(b), col) {
					t.Errorf("%s names %s, a column otel_traces tables created before collector-contrib v0.167.0 lack: read the columns both shapes share", path, col)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
