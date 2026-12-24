package app

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
)

// needsThePools names the slots compose.go may fill with g.DBPools() (the
// database's lifecycle node) instead of g.ORM(), each with why. A slot is
// "<type>.<field>" for a struct field, "<func>#<n>" for a call's nth argument.
// An entry no slot matches any more fails the test: the list never outlives
// its reason.
var needsThePools = map[string]string{
	"ORMDeps.Pools":      "the ORM node is the client the pools node opened",
	"SessionsDeps.Pools": "the session pool is the pools node's (DirectURL's, or the client's own)",
	"system.Deps.Repo":   "the readiness ping (system.Pinger)",
}

// Every persistence slot compose.go fills is the ORM node, g.ORM(), unless
// needsThePools says why it takes the database's lifecycle node. forge fills
// a field it resolves by type from NewORM, its only producer of a client, but
// a hand-written key is never re-resolved, so a field filled with g.DBPools()
// would reach the pools behind the ORM node's back. The compiler cannot tell;
// this test can.
//
// It reads compose.go's syntax only (no type-check, which builds every
// dependency), so it runs under -short.
func TestPersistenceRolesAreTheORM(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "compose.go", nil, 0)
	require.NoError(t, err)

	var (
		orms int
		seen = map[string]bool{}
		bad  []string
	)
	check := func(slot string, value ast.Expr) {
		switch {
		case isGraphCall(value, "ORM"):
			orms++
		case isGraphCall(value, "DBPools"):
			if _, ok := needsThePools[slot]; ok {
				seen[slot] = true
				return
			}
			bad = append(bad, fmt.Sprintf("%s: %s is filled with g.DBPools(), not g.ORM()", fset.Position(value.Pos()), slot))
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.CompositeLit:
			for _, el := range n.Elts {
				if kv, ok := el.(*ast.KeyValueExpr); ok {
					if key, ok := kv.Key.(*ast.Ident); ok {
						check(slotOwner(n.Type)+"."+key.Name, kv.Value)
					}
				}
			}
		case *ast.CallExpr:
			for i, arg := range n.Args {
				check(fmt.Sprintf("%s#%d", slotOwner(n.Fun), i), arg)
			}
		case *ast.AssignStmt:
			for _, rhs := range n.Rhs {
				if isGraphCall(rhs, "DBPools") {
					bad = append(bad, fmt.Sprintf("%s: a local is the pools node (g.DBPools()): take g.ORM()", fset.Position(rhs.Pos())))
				}
			}
		}
		return true
	})

	sort.Strings(bad)
	require.Empty(t, bad, "every persistence slot compose.go fills is the ORM node")
	// A guard that matched nothing guards nothing: compose.go hands the
	// database to dozens of handlers and providers.
	require.Greater(t, orms, 50, "found too few g.ORM() slots in compose.go: is the lookup still right?")
	for slot, why := range needsThePools {
		require.True(t, seen[slot], "needsThePools[%q] (%s) matches no slot compose.go fills any more: delete it", slot, why)
	}
}

// isGraphCall reports whether e is g.<name>().
func isGraphCall(e ast.Expr, name string) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	g, ok := sel.X.(*ast.Ident)
	return ok && g.Name == "g"
}

// slotOwner names a slot's owner as written: a struct literal's type or a
// called function.
func slotOwner(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return slotOwner(e.X) + "." + e.Sel.Name
	case *ast.IndexExpr:
		return slotOwner(e.X)
	}
	return fmt.Sprintf("%T", e)
}
