package serverclient

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestImportGuard enforces §3.5 of the integration MCP backend design and
// TOOL_PLACEMENT.md §4.2: this code runs on the server, so it may never start
// a process. The SDK's mcp package links os/exec itself (CommandTransport),
// so the guard reads this package's own source: it imports only the standard
// library and the MCP Go SDK (no os/exec, nothing of internal/integrations,
// no proto), and names none of the SDK's process or stdio transports.
func TestImportGuard(t *testing.T) {
	const sdk = "github.com/modelcontextprotocol/go-sdk/"
	const self = "github.com/reliant-labs/reliant/internal/mcp/serverclient"
	banned := map[string]bool{"CommandTransport": true, "StdioTransport": true, "IOTransport": true}

	for _, dir := range []string{".", "mcptest"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			t.Fatalf("no Go files in %s", dir)
		}
		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, src, parser.ImportsOnly|parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range f.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				stdlib := !strings.Contains(strings.SplitN(p, "/", 2)[0], ".")
				switch {
				case p == "os/exec":
					t.Errorf("%s imports os/exec: serverclient must never start a process", path)
				case stdlib, strings.HasPrefix(p, sdk), dir == "mcptest" && p == self:
				default:
					t.Errorf("%s imports %q: serverclient imports only the standard library and the MCP Go SDK", path, p)
				}
			}
			full, err := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(full, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && banned[sel.Sel.Name] {
					t.Errorf("%s uses %s: serverclient speaks streamable HTTP only", path, sel.Sel.Name)
				}
				return true
			})
		}
	}
}
