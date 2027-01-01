// Copyright (c) 2026 Reliant Labs
package tools

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every command a tool of this package starts by itself goes through
// credsandbox.WrapForFileScope in the function that makes it, and its tool is
// one StartsCommands names. A new one that does neither would run outside what
// the agent's shell is bound to.
func TestCommandsToolsStartAreHeldToTheShellsLimits(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	found := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		require.NoError(t, err)
		for _, decl := range parsed.Decls {
			calls := map[string]bool{}
			ast.Inspect(decl, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok {
					if pkg, ok := sel.X.(*ast.Ident); ok {
						calls[pkg.Name+"."+sel.Sel.Name] = true
					}
				}
				return true
			})
			if !calls["exec.Command"] && !calls["exec.CommandContext"] && !calls["os.StartProcess"] {
				continue
			}
			found++
			assert.True(t, calls["credsandbox.WrapForFileScope"], "%s starts a command without credsandbox.WrapForFileScope", file)
			require.NotEmpty(t, filesTouchingLocalIO[file], "%s starts a command but names no tool in filesTouchingLocalIO", file)
			for _, tool := range filesTouchingLocalIO[file] {
				assert.True(t, StartsCommands(tool), "%s starts commands for %s, which StartsCommands does not name", file, tool)
			}
		}
	}
	assert.Equal(t, 2, found, "the scan found the commands it is meant to guard")
}
