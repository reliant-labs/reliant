package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// connections.allowed_hosts and connections.access_mode are written when a
// connection is created and never again: the hosts a credential was pinned to
// are the hosts it keeps, and a connection does not move between access modes
// by any code path (only an operator, by hand, restores "owner").
//
// The schema marks both forge:immutable, which keeps the generated full-row
// update off them, but a masked or set-based update can still name them:
// UpdateConnectionMasked(row, ["access_mode"]) rewrites access_mode, and so
// does the generic repo underneath it with a mask of the caller's choosing.
// So no hand-written code may reach a writer of them. There is no database
// trigger on purpose: the manual roll-forward to "owner" must keep working.
//
// The rules, for every non-test, non-generated Go file under internal, cmd,
// pkg and tools:
//
//  1. The generated names of the connection writers (UpdateConnectionMasked,
//     UpdateConnectionWhere) and the generated repo variable (connectionRepo)
//     are not referenced. Generated files are those with a "Code generated"
//     header AND a _gen.go name.
//  2. The generic repo is not built or held: no crud.NewRepo[...], no
//     crud.Owned*, no crud.Repo, however the type argument is spelled (an
//     alias of Connection included), and no ".UpdateMasked" or ".UpdateWhere"
//     method call on anything.
//  3. The strings "access_mode" and "allowed_hosts" (whole, or assembled from
//     literals) appear nowhere but in connection_repo_ext.go, which builds the
//     row at creation. Elsewhere only a longer SQL fragment that reads them
//     (a WHERE clause) is allowed; one that updates them is not.
//  4. The column constants (ConnectionFieldAccessMode, ConnectionFieldAllowedHosts)
//     are named only in connection_repo_ext.go, and never as the argument of
//     a Set.
//  5. Strings are compared in lower case, so Set("ACCESS_MODE = 'owner'") is
//     caught; literal pieces assembled in one expression or call ("access_" +
//     "mode", fmt.Sprintf("%s_%s", "allowed", "hosts"), strings.Join of
//     literals) are read as the name they make.
//  6. An insert's On(... DO UPDATE) whose chain names the Connection model or
//     the connections table is a write of every column: bun's appendSetExcluded
//     sets them all and ignores skipupdate. Only connection_repo_ext.go may.
//  7. "Generated" means forge's exact header line AND a _gen.go name. A file
//     with any other header is scanned like hand-written code.
//
// testdata/connection_writer_bypasses holds each known bypass; the test below
// asserts the checker flags every one, so loosening a rule fails here first.
func TestConnectionHostsAndModeAreNeverWritten(t *testing.T) {
	t.Parallel()

	repo := root(t)
	fset := token.NewFileSet()
	var findings []string
	for _, dir := range connectionWriterRoots {
		err := filepath.WalkDir(filepath.Join(repo, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || d.Name() == "node_modules" || d.Name() == "vendor" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, _ := filepath.Rel(repo, path)
			got, err := scanConnectionWriters(fset, path, filepath.ToSlash(rel), nil)
			findings = append(findings, got...)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range findings {
		t.Errorf("%s. connections.allowed_hosts and access_mode are written once, at creation, and never updated (see this test's doc comment).", f)
	}
}

// connectionWriterRoots are the directories of the root module that hold
// hand-written Go. (sdk/go is its own module and cannot reach the store.)
var connectionWriterRoots = []string{"internal", "cmd", "pkg", "tools"}

// Each .go.txt file (not Go: it is not meant to compile) under
// testdata/connection_writer_bypasses is one known way to
// write the columns; the checker must flag all of them. clean.go is code the
// checker must leave alone.
func TestConnectionWriterGuardFlagsEveryKnownBypass(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(root(t), "internal", "architecture", "testdata", "connection_writer_bypasses")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{ // file -> findings at least
		"mask_via_repo.go":             1,
		"alias_of_connection.go":       1,
		"caller_chosen_mask.go":        1,
		"generated_writer.go":          1,
		"owned_update.go":              1,
		"aliased_import.go":            1,
		"dot_import.go":                1,
		"held_repo_type.go":            1,
		"update_where.go":              1,
		"literal_column.go":            2,
		"assembled_literal.go":         1,
		"raw_sql.go":                   1,
		"set_constant.go":              1,
		"column_constant.go":           1,
		"fake_generated.go":            1,
		"upper_case_set.go":            1,
		"upper_case_sql.go":            1,
		"upsert_do_update.go":          1,
		"upsert_held_query.go":         1,
		"upsert_table_name.go":         1,
		"sprintf_pieces.go":            1,
		"join_pieces.go":               1,
		"constant_pair.go":             1,
		"header_without_gen_suffix.go": 1,
		"header_lookalike_gen.go":      1,
	}
	seen := map[string]bool{}
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go.txt") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".txt")
		seen[name] = true
		// The fixtures are scanned as if they were ordinary hand-written
		// files in the store package.
		scanAs := "internal/store/" + name
		if name == "header_lookalike_gen.go" || name == "forge_header_gen.go" {
			scanAs = "internal/store/" + strings.TrimSuffix(name, ".go") + ".go" // ends in _gen.go
		}
		got, err := scanConnectionWriters(fset, filepath.Join(dir, e.Name()), scanAs, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if name == "clean.go" || name == "forge_header_gen.go" {
			if len(got) != 0 {
				t.Errorf("%s must pass, got %v", name, got)
			}
			continue
		}
		min, known := want[name]
		if !known {
			t.Errorf("%s is a fixture with no expectation: add it to the table", name)
			continue
		}
		if len(got) < min {
			t.Errorf("%s: want at least %d finding(s), got %v", name, min, got)
		}
	}
	var missing []string
	for name := range want {
		if !seen[name] {
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("fixtures missing from testdata/connection_writer_bypasses: %v", missing)
	}
	for _, must := range []string{"clean.go", "forge_header_gen.go"} {
		if !seen[must] {
			t.Errorf("%s fixture is missing", must)
		}
	}

	// The one file that may build the row is exempt from rules 3 and 4, and
	// from nothing else.
	allowed, err := scanConnectionWriters(fset, filepath.Join(dir, "literal_column.go.txt"), connectionRowBuilder, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(allowed) != 0 {
		t.Errorf("%s may name the columns, got %v", connectionRowBuilder, allowed)
	}
	still, err := scanConnectionWriters(fset, filepath.Join(dir, "mask_via_repo.go.txt"), connectionRowBuilder, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(still) == 0 {
		t.Errorf("%s may name the columns but still may not use the generic repo", connectionRowBuilder)
	}

	if roots := strings.Join(connectionWriterRoots, ","); roots != "internal,cmd,pkg,tools" {
		t.Errorf("the walk must cover internal, cmd, pkg and tools, got %s", roots)
	}
	for _, r := range connectionWriterRoots {
		if _, err := os.Stat(filepath.Join(root(t), r)); err != nil {
			t.Errorf("walk root %s: %v", r, err)
		}
	}
}

const (
	forgeGeneratedHeader = "// Code generated by forge. DO NOT EDIT."
	connectionRowBuilder = "internal/store/connection_repo_ext.go"
	crudImportPath       = "github.com/reliant-labs/forge/pkg/crud"
)

var (
	bannedWriterIdents = map[string]bool{
		"UpdateConnectionMasked": true,
		"UpdateConnectionWhere":  true,
		"connectionRepo":         true,
	}
	bannedRepoMethods = map[string]bool{"UpdateMasked": true, "UpdateWhere": true}
	columnConstants   = map[string]bool{
		"ConnectionFieldAccessMode":   true,
		"ConnectionFieldAllowedHosts": true,
	}
	columnNames   = map[string]bool{"accessmode": true, "allowedhosts": true} // squashed
	setterNames   = map[string]bool{"Set": true, "SetColumn": true}
	updatesColumn = regexp.MustCompile(`(?is)\bupdate\b.*\b(access_mode|allowed_hosts)\b`)
)

// scanConnectionWriters returns one finding ("file:line what") per use of a
// writer of the two columns in the Go file at path, which the report names rel.
// src is the file's content, or nil to read path. A generated file (header and
// _gen.go name) has no findings.
func scanConnectionWriters(fset *token.FileSet, path, rel string, src any) ([]string, error) {
	file, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution|parser.ParseComments)
	if err != nil {
		return nil, err
	}
	if strings.HasSuffix(rel, "_gen.go") {
		for _, cg := range file.Comments {
			if cg.Pos() >= file.Package {
				break
			}
			for _, c := range cg.List {
				if c.Text == forgeGeneratedHeader {
					return nil, nil
				}
			}
		}
	}

	var out []string
	report := func(pos token.Pos, what string) {
		out = append(out, rel+":"+strconv.Itoa(fset.Position(pos).Line)+" "+what)
	}
	mayNameColumns := rel == connectionRowBuilder

	crudNames := map[string]bool{}
	for _, imp := range file.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); p != crudImportPath {
			continue
		}
		switch {
		case imp.Name == nil:
			crudNames["crud"] = true
		case imp.Name.Name == ".":
			report(imp.Pos(), "dot-imports the generic repo package, which hides crud.NewRepo from this check")
		case imp.Name.Name != "_":
			crudNames[imp.Name.Name] = true
		}
	}

	namesConnectionType := false
	ast.Inspect(file, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && (id.Name == "Connection" || id.Name == "connectionFromCore") {
			namesConnectionType = true
		}
		return !namesConnectionType
	})

	var walk func(n ast.Node, inSetter bool)
	walk = func(root ast.Node, inSetter bool) {
		ast.Inspect(root, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				if setterNames[connCalleeName(n.Fun)] {
					for _, a := range n.Args {
						walk(a, true)
					}
					return false
				}
				if !mayNameColumns {
					if connCalleeName(n.Fun) == "On" && onDoesUpdate(n) && chainNamesConnection(n, namesConnectionType) {
						report(n.Pos(), "has On(... DO UPDATE) on the connection model: an upsert sets every column and ignores skipupdate")
					}
					if what := assembledColumn(n.Args); what != "" {
						report(n.Pos(), "assembles the name "+what+" from literal pieces")
					}
				}
			case *ast.SelectorExpr:
				if id, ok := n.X.(*ast.Ident); ok && crudNames[id.Name] &&
					(n.Sel.Name == "NewRepo" || n.Sel.Name == "Repo" || strings.HasPrefix(n.Sel.Name, "Owned")) {
					report(n.Pos(), "uses crud."+n.Sel.Name+", the generic repo that can write any column under a caller-chosen mask")
				}
				if bannedRepoMethods[n.Sel.Name] {
					report(n.Sel.Pos(), "calls ."+n.Sel.Name+", a masked write of any column")
				}
			case *ast.Ident:
				if bannedWriterIdents[n.Name] {
					report(n.Pos(), "references "+n.Name)
				}
				if columnConstants[n.Name] && (inSetter || !mayNameColumns) {
					report(n.Pos(), "references "+n.Name)
				}
			case *ast.CompositeLit:
				if !mayNameColumns {
					if what := assembledColumn(n.Elts); what != "" {
						report(n.Pos(), "assembles the name "+what+" from literal pieces")
					}
				}
			case *ast.BinaryExpr:
				if s, ok := foldStrings(n); ok {
					checkString(s, n.Pos(), inSetter, mayNameColumns, report)
					return false
				}
			case *ast.BasicLit:
				if n.Kind == token.STRING {
					if s, err := strconv.Unquote(n.Value); err == nil {
						checkString(s, n.Pos(), inSetter, mayNameColumns, report)
					}
				}
			}
			return true
		})
	}
	walk(file, false)
	return out, nil
}

func checkString(s string, pos token.Pos, inSetter, mayNameColumns bool, report func(token.Pos, string)) {
	ls := strings.ToLower(s)
	if updatesColumn.MatchString(ls) {
		report(pos, "has SQL that updates one of the columns")
	}
	if inSetter && (strings.Contains(ls, "access_mode") || strings.Contains(ls, "allowed_hosts")) {
		report(pos, "sets one of the columns")
	}
	if !mayNameColumns && columnNames[squash(ls)] {
		report(pos, "names the column "+strconv.Quote(strings.TrimSpace(s))+" on its own, as an update would")
	}
}

// squash is s in lower case without the characters a name is split on, so
// "Access Mode", "access-mode" and "ACCESS_MODE" are one name.
func squash(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '_', ' ', '-', '.', '\t':
			return -1
		}
		return r
	}, strings.ToLower(s))
}

// onDoesUpdate reports an On(...) call whose literal text has DO UPDATE.
func onDoesUpdate(call *ast.CallExpr) bool {
	for _, a := range call.Args {
		if s, ok := foldStrings(a); ok && strings.Contains(strings.ToLower(s), "do update") {
			return true
		}
	}
	return false
}

// chainNamesConnection reports whether the insert chain that call ends names
// the connection model or table: a Model or Table argument mentioning the
// Connection type or the "connections" table. A chain whose model is not
// visible (a variable, or a query held in one) counts when the file names the
// Connection type, because nothing then says it is another table.
func chainNamesConnection(call *ast.CallExpr, fileNamesConnection bool) bool {
	var e ast.Expr = call
	sawModel := false
	for {
		c, ok := e.(*ast.CallExpr)
		if !ok {
			break
		}
		sel, ok := c.Fun.(*ast.SelectorExpr)
		if !ok {
			break
		}
		if sel.Sel.Name == "Model" || sel.Sel.Name == "Table" || sel.Sel.Name == "TableExpr" {
			for _, a := range c.Args {
				if mentionsConnection(a) {
					return true
				}
				// A model that shows its type ((*Chat)(nil), &Chat{}, a table
				// name) is decisive; a variable's type is not visible here.
				if showsType(a) {
					sawModel = true
				}
			}
		}
		e = sel.X
	}
	return !sawModel && fileNamesConnection
}

// showsType reports an argument that names its own type or table.
func showsType(e ast.Expr) bool {
	shown := false
	ast.Inspect(e, func(n ast.Node) bool {
		switch n.(type) {
		case *ast.CompositeLit, *ast.StarExpr, *ast.BasicLit:
			shown = true
		}
		return !shown
	})
	return shown
}

func mentionsConnection(e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Ident:
			if n.Name == "Connection" || n.Name == "connectionFromCore" {
				found = true
			}
		case *ast.BasicLit:
			if n.Kind == token.STRING {
				if s, err := strconv.Unquote(n.Value); err == nil {
					if f := strings.Fields(strings.ToLower(s)); len(f) > 0 && f[0] == "connections" {
						found = true
					}
				}
			}
		}
		return !found
	})
	return found
}

// assembledColumn returns the column name that the string literals among
// exprs (a call's arguments, a composite literal's elements) spell when taken
// as separate pieces: "access" and "mode", "allowed" and "hosts". A literal
// holding the whole name is checkString's business.
func assembledColumn(exprs []ast.Expr) string {
	pieces := map[string]bool{}
	var collect func(e ast.Expr)
	collect = func(e ast.Expr) {
		if s, ok := foldStrings(e); ok {
			pieces[squash(s)] = true
			return
		}
		if c, ok := e.(*ast.CompositeLit); ok {
			for _, el := range c.Elts {
				collect(el)
			}
		}
	}
	for _, e := range exprs {
		collect(e)
	}
	switch {
	case pieces["access"] && pieces["mode"]:
		return "access_mode"
	case pieces["allowed"] && pieces["hosts"]:
		return "allowed_hosts"
	}
	return ""
}

// foldStrings is the value of an expression made only of string literals
// joined by +, so "access_" + "mode" is read as what it is.
func foldStrings(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(e.Value)
		return s, err == nil
	case *ast.ParenExpr:
		return foldStrings(e.X)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		l, ok := foldStrings(e.X)
		if !ok {
			return "", false
		}
		r, ok := foldStrings(e.Y)
		return l + r, ok
	}
	return "", false
}

func connCalleeName(fun ast.Expr) string {
	switch f := fun.(type) {
	case *ast.SelectorExpr:
		return f.Sel.Name
	case *ast.Ident:
		return f.Name
	case *ast.IndexExpr:
		return connCalleeName(f.X)
	}
	return ""
}
