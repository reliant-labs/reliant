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

// needsTheRepository names the slots compose.go may fill with g.Database()
// (the *db.Repo) instead of g.ORM(), each with why. A slot is "<type>.<field>"
// for a struct field, "<func>#<n>" for a call's nth argument. An entry no slot
// matches any more fails the test: the list never outlives its reason.
var needsTheRepository = map[string]string{
	// catalogreads.DB: the publishing reads key their column cache by the
	// pool (BunDB) and ask it whether ctx is in a transaction (InTx), which
	// orm.Context does not carry.
	"rowreads.Publishing#0":         poolReads,
	"catalogpin.Publishing#0":       poolReads,
	"pipelinestore.Publishing#0":    poolReads,
	"connectionGrants#0":            poolReads,
	"pipelineGrants#0":              poolReads,
	"secretRequests#0":              poolReads,
	"AgentRunsDeps.DB":              poolReads,
	"HTTPRoutesDeps.DB":             poolReads,
	"MachineControllerDeps.DB":      poolReads,
	"MergeQueueDeps.DB":             poolReads,
	"PauseServiceDeps.DB":           poolReads,
	"RecordDueScannerDeps.DB":       poolReads,
	"RunLauncherDeps.DB":            poolReads,
	"RunLifecycleDeps.DB":           poolReads,
	"TriggerDeliveryRelayDeps.DB":   poolReads,
	"TriggerInboundDeps.DB":         poolReads,
	"TriggerReconcilerDeps.DB":      poolReads,
	"WorkerChatDeps.DB":             poolReads,
	"WorkerRunDeps.DB":              poolReads,
	"WorkerTriggerDeps.DB":          poolReads,
	"WorkflowReconcilerDeps.DB":     poolReads,
	"WorktreeSweepDeps.DB":          poolReads,
	"catalogpin.Deps.DB":            "catalogpin.DB asks the pool whether ctx is in a transaction (InTx)",
	"SignInSessionsDeps.DB":         "the sign-in session store runs on the *sql.DB pool",
	"system.Deps.Repo":              "the readiness ping (system.Pinger)",
	"ORMDeps.Repo":                  "the ORM node is the client inside the repository",
	"APIToolsFactoryDeps.DB":        "tools.FactoryOptions.Repo is still a *db.Repo",
	"WorkerToolsFactoryDeps.DB":     "tools.FactoryOptions.Repo is still a *db.Repo",
	"OrgPolicyAttendanceDeps.Store": "tools.ChatsPublishing still takes a *db.Repo",
	"TemporalWorkerDeps.DB":         "workersetup.Config.Database is still a *db.Repo",
}

const poolReads = "catalogreads.DB: the reads key their column cache by the pool and check InTx"

// Every persistence slot compose.go fills is the ORM node, g.ORM(), unless
// needsTheRepository says why it takes the repository. The graph's
// persistence role is forge's orm.Context: forge fills a field it resolves by
// type from NewORM, its only producer, but a hand-written key is never
// re-resolved, and *db.Repo satisfies orm.Context too, so a field filled with
// g.Database() compiles and keeps the repository facade alive where nothing
// needs it. The compiler cannot tell; this test can.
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
		case isGraphCall(value, "Database"), isDatabaseORM(value):
			if _, ok := needsTheRepository[slot]; ok {
				seen[slot] = true
				return
			}
			bad = append(bad, fmt.Sprintf("%s: %s is filled with %s, not g.ORM()", fset.Position(value.Pos()), slot, exprString(value)))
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
				if isGraphCall(rhs, "Database") || isDatabaseORM(rhs) {
					bad = append(bad, fmt.Sprintf("%s: a local is the repository (g.Database()): take g.ORM()", fset.Position(rhs.Pos())))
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
	for slot, why := range needsTheRepository {
		require.True(t, seen[slot], "needsTheRepository[%q] (%s) matches no slot compose.go fills any more: delete it", slot, why)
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

// exprString is g.Database() or g.Database().ORM(), as written.
func exprString(e ast.Expr) string {
	if isDatabaseORM(e) {
		return "g.Database().ORM()"
	}
	return "g.Database()"
}

// isDatabaseORM reports whether e is g.Database().ORM().
func isDatabaseORM(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "ORM" && isGraphCall(sel.X, "Database")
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
