package codemod

import (
	"fmt"
	"go/ast"
	"go/scanner"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/reliant-labs/forge/internal/checksums"
)

// compositiongraph_stock.go — what forge scaffolded, so the conversion deletes
// nothing else.
//
// Every file the codemod retires is the project's, and nothing recorded what
// forge wrote there. So a declaration is retired only when its code is one of
// the texts forge's templates have rendered, compared token by token (comments
// and layout are not code). A name, or a shape that merely resembles forge's,
// is not enough: a command of the author's own once went that way, unreported.

// anyIdent and anyString stand in a form for the one identifier or string
// literal the template filled in.
const (
	anyIdent  = "ANY_IDENT"
	anyString = "ANY_STRING"
)

// canon is Go source as its tokens: no comments, no layout, no trailing commas.
func canon(src string) string {
	fset := token.NewFileSet()
	var s scanner.Scanner
	s.Init(fset.AddFile("", fset.Base(), len(src)), []byte(src), func(token.Position, string) {}, 0)
	var toks []string
	for {
		_, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		text := tok.String()
		switch {
		case tok == token.SEMICOLON:
			text = ";"
		case lit != "":
			text = lit
		}
		if n := len(toks); (tok == token.RBRACE || tok == token.RPAREN) && n > 0 && (toks[n-1] == "," || toks[n-1] == ";") {
			toks = toks[:n-1]
		}
		toks = append(toks, text)
	}
	if n := len(toks); n > 0 && toks[n-1] == ";" {
		toks = toks[:n-1]
	}
	return strings.Join(toks, " ")
}

// isForm reports whether src is one of forms.
func isForm(src string, forms ...string) bool {
	got := canon(src)
	for _, form := range forms {
		re := regexp.QuoteMeta(canon(form))
		re = strings.ReplaceAll(re, anyIdent, `[\pL_][\pL\pN_]*`)
		re = strings.ReplaceAll(re, anyString, `"(?:[^"\\]|\\.)*"`)
		if regexp.MustCompile(`^(?:` + re + `)$`).MatchString(got) {
			return true
		}
	}
	return false
}

// code is n's source text, without its doc comment.
func code(f *cgFile, n ast.Node) string {
	return string(f.src[f.fset.Position(n.Pos()).Offset:f.fset.Position(n.End()).Offset])
}

// blockSideEffects reports what a file about to be deleted does without
// declaring anything: a blank import, or a `var _ =` that calls something.
// The pgx driver is the one forge imports, and the graph's providers.go does.
func (p *cgPlan) blockSideEffects(f *cgFile) {
	for _, im := range f.ast.Imports {
		if ipath, _ := strconv.Unquote(im.Path.Value); im.Name != nil && im.Name.Name == "_" && ipath != "github.com/jackc/pgx/v5/stdlib" {
			p.block(f, im.Pos(), "%s is imported for its side effects, and this file is retired: import it from a file that stays", ipath)
		}
	}
	for _, d := range f.ast.Decls {
		if !blankVar(d) {
			continue
		}
		ast.Inspect(d, func(n ast.Node) bool {
			if _, ok := n.(*ast.CallExpr); ok {
				p.block(f, d.Pos(), "`%s` runs code, and this file is retired: move it to a file that stays", firstLine(exprString(f, d)))
				return false
			}
			return true
		})
	}
}

// removeGenerated deletes a generated file, once it is known to be forge's own
// render: its embedded hash still matches.
func (p *cgPlan) removeGenerated(rel string) {
	src, err := os.ReadFile(filepath.Join(p.dir, filepath.FromSlash(rel)))
	if err != nil {
		p.blocked = append(p.blocked, fmt.Sprintf("%s: it cannot be read, so the codemod cannot tell whether it is forge's to delete: %v", rel, err))
		return
	}
	if checksums.Verify(src) != checksums.Pristine {
		p.blocked = append(p.blocked, fmt.Sprintf("%s:1: the graph retires this path, and the file is not a forge render (edited, disowned, or written by another tool): move what you need out of it and delete it", rel))
	}
	p.remove(rel, false)
}

// cobraShell is a command constructor's source with the ServeSpec literal it
// hands Serve replaced by SPEC, and that literal; nil when it hands Serve none,
// or more than one.
func cobraShell(f *cgFile, fd *ast.FuncDecl) (string, *ast.CompositeLit) {
	var specs []*ast.CompositeLit
	ast.Inspect(fd, func(n ast.Node) bool {
		if cl, ok := n.(*ast.CompositeLit); ok && isSelector(cl.Type, "ServeSpec") {
			specs = append(specs, cl)
			return false
		}
		return true
	})
	if len(specs) != 1 {
		return "", nil
	}
	off := func(pos token.Pos) int { return f.fset.Position(pos).Offset }
	return string(f.src[off(fd.Pos()):off(specs[0].Pos())]) + "SPEC" + string(f.src[off(specs[0].End()):off(fd.End())]), specs[0]
}

// groupLong is each group's Long text, around the component's name.
var groupLong = map[string]string{
	"services":  "Run only the %s service: the canonical server pipeline (config, OTel, listener, graceful shutdown) with this service mounted via its TYPED mount method (no string selection). Sibling services are still constructed (cross-service reads stay nil-safe) but their routes are not registered, and this process runs no workers/operators.",
	"workers":   "Run a supervisor process for only the %s worker. No Connect services are mounted and no other workers/operators run; the DI graph still constructs everything so cross-component reads stay nil-safe.",
	"operators": "Run a supervisor process for only the %s operator. No Connect services are mounted and no workers/other operators run; the DI graph still constructs everything so cross-component reads stay nil-safe.",
}

// groupSpecs are the ServeSpecs forge gave a group's command, around the
// component's field name.
var groupSpecs = map[string][]string{
	"services": {
		`cmd.ServeSpec{Mount: mount%s}`,
		`cmd.ServeSpec{Mount: (*app.Components).Mount%s}`,
		`cmd.ServeSpec{Mount: (*app.Components).MountSvc%s}`,
	},
	"workers": {
		`cmd.ServeSpec{Mount: cmd.MountNone, Workers: func(c *app.Components) []serverkit.Worker { return []serverkit.Worker{c.Worker%s()} }}`,
		`cmd.ServeSpec{Mount: cmd.MountNone, Workers: func(c *app.Components) []serverkit.Worker { return []serverkit.Worker{worker%s(c)} }}`,
	},
	"operators": {
		`cmd.ServeSpec{Mount: cmd.MountNone, Operators: func(c *app.Components) []app.OperatorEntry { return []app.OperatorEntry{c.Operator%s()} }}`,
		`cmd.ServeSpec{Mount: cmd.MountNone, Operators: func(c *app.Components) []app.OperatorEntry { return []app.OperatorEntry{operator%s(c)} }}`,
	},
}

// stockGroupCmd reports whether fd is, spec aside, the subcommand forge
// scaffolds into group, and returns the command's name and its spec.
func stockGroupCmd(f *cgFile, fd *ast.FuncDecl, group string) (use string, spec *ast.CompositeLit, ok bool) {
	shell, spec := cobraShell(f, fd)
	if spec == nil {
		return "", nil, false
	}
	ast.Inspect(fd, func(n ast.Node) bool {
		if kv, isKV := n.(*ast.KeyValueExpr); isKV && use == "" && isIdent(kv.Key, "Use") {
			if lit, isLit := kv.Value.(*ast.BasicLit); isLit {
				use, _ = strconv.Unquote(lit.Value)
			}
		}
		return use == ""
	})
	form := fmt.Sprintf(`func %s(deps cmd.Deps) *cobra.Command {
	c := &cobra.Command{
		Use:   %q,
		Short: %q,
		Long:  %q,
		RunE: func(c *cobra.Command, args []string) error {
			deps.Cmd = c
			return cmd.Serve(c.Context(), deps, SPEC)
		},
	}
	config.RegisterFlags(c)
	return c
}`, fd.Name.Name, use, "Run only the "+use+" "+strings.TrimSuffix(group, "s"), fmt.Sprintf(groupLong[group], use))
	return use, spec, use != "" && canon(shell) == canon(form)
}

// stockGroupSpec reports whether spec is the one forge gave the command fd of
// group.
func stockGroupSpec(f *cgFile, fd *ast.FuncDecl, spec *ast.CompositeLit, group string) bool {
	field := strings.TrimSuffix(strings.TrimPrefix(fd.Name.Name, "New"), "Cmd")
	for _, form := range groupSpecs[group] {
		if isForm(code(f, spec), strings.Replace(form, "%s", field, 1)) {
			return true
		}
	}
	return false
}

// stockServerCmd is newServerCmd as forge scaffolds it, spec aside.
const stockServerCmd = `func newServerCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "server",
		Args:  cobra.NoArgs,
		Short: "Start the HTTP/Connect server (all services)",
		Long:  "Start the HTTP/Connect server: every service is mounted and all workers/operators run. To run a single service, use its typed subcommand.",
		RunE: func(cmd *cobra.Command, args []string) error {
			deps.Cmd = cmd
			return Serve(cmd.Context(), deps, SPEC)
		},
	}
	config.RegisterFlags(cmd)
	return cmd
}`

// stockProviders are the bodies forge has scaffolded for providers.go's
// functions, by declName. OpenInfra's are built from its template's branches.
var stockProviders = map[string][]string{
	"OpenInfra": openInfraForms(),
	"(Infra).DefaultClient": {`func (i *Infra) DefaultClient() *http.Client {
	return &http.Client{Transport: i.transport(), Timeout: 30 * time.Second}
}`},
	"(Infra).transport": {
		transportForm(`otelhttp.NewTransport(observe.NewRequestIDTransport(http.DefaultTransport))`),
		transportForm(`observe.NewHTTPTransport(http.DefaultTransport)`),
	},
	"openDatabase": {
		`func openDatabase(cfg *config.Config) (*sql.DB, error) {` + openDatabaseDSN + `
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("sql.Open: %w", err)
	}
	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(5 * time.Minute)
	db.SetConnMaxIdleTime(1 * time.Minute)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("db.Ping: %w", err)
	}
	return db, nil
}`,
		`func openDatabase(ctx context.Context, cfg *config.Config) (*sql.DB, error) {` + openDatabaseDSN + `
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("sql.Open: %w", err)
	}
	serverkit.ApplyDBPoolTuning(db, ` + poolTuning + `)
	pingCtx, cancel := context.WithTimeout(ctx, dbConnectTimeout)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("db.PingContext: %w", err)
	}
	return db, nil
}`,
		`func openDatabase(ctx context.Context, cfg *config.Config) (*sql.DB, error) {` + openDatabaseDSN + `
	return serverkit.OpenDB(ctx, "pgx", dsn, ` + poolTuning + `, serverkit.ConnectPolicy{Timeout: cfg.DbConnectTimeout.AsDuration(), Logger: slog.Default()})
}`,
	},
}

const (
	openDatabaseDSN = `
	dsn := cfg.DatabaseUrl
	if dsn == "" {
		slog.Warn("DATABASE_URL is not set, skipping database setup")
		return nil, nil
	}`
	poolTuning = `serverkit.DBPoolTuning{
		MaxOpenConns:    int(cfg.DbMaxOpenConns),
		MaxIdleConns:    int(cfg.DbMaxIdleConns),
		ConnMaxIdleTime: cfg.DbConnMaxIdleTime.AsDuration(),
		ConnMaxLifetime: cfg.DbConnMaxLifetime.AsDuration(),
	}`
)

func transportForm(base string) string {
	return `func (i *Infra) transport() http.RoundTripper {
	i.httpBaseOnce.Do(func() {
		if i.httpBase == nil {
			i.httpBase = ` + base + `
		}
	})
	return i.httpBase
}`
}

func openInfraForms() []string {
	const orm = `
	if db != nil {
		ormClient, err := orm.NewClientWithDB(db, "postgres")
		if err != nil {
			return nil, fmt.Errorf("create ORM client: %w", err)
		}
		infra.ORM = ormClient
	}`
	bodies := []string{"\n_ = ctx"}
	for _, open := range []string{"openDatabase(cfg)", "openDatabase(ctx, cfg)"} {
		db := `
	db, err := ` + open + `
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	infra.DB = db`
		bodies = append(bodies, db, db+orm)
	}
	var forms []string
	for _, transport := range []string{"", "\ninfra.transport()"} {
		for _, body := range bodies {
			forms = append(forms, `func OpenInfra(ctx context.Context, cfg *config.Config, logger *slog.Logger) (*Infra, error) {
	infra := &Infra{Log: logger, Cfg: cfg}`+transport+body+`
	return infra, nil
}`)
		}
	}
	return forms
}

// stockLifecycle reports whether d is a declaration forge scaffolds into
// lifecycle.go: the operator bridge, an accessor, or an aggregate of them.
func stockLifecycle(f *cgFile, d ast.Decl) bool {
	src := code(f, d)
	fd, isFunc := d.(*ast.FuncDecl)
	if !isFunc {
		return isForm(src,
			`type OperatorEntry struct {
	Name             string
	AddToScheme      func(*runtime.Scheme) error
	SetupWithManager func(ctrl.Manager) error
}`,
			`type operatorMarker struct{ name string }`)
	}
	switch name := fd.Name.Name; declName(d) {
	case "(operatorMarker).Name":
		return isForm(src, `func (m operatorMarker) Name() string { return m.name }`)
	case "(OperatorEntry).Marker":
		return isForm(src, `func (e OperatorEntry) Marker() serverkit.Operator { return operatorMarker{name: e.Name} }`)
	case "HasOperators":
		return isForm(src, `func HasOperators(c *Components) bool { return len(c.AllOperators()) > 0 }`)
	case "RunOperators":
		return isForm(src, runOperatorsForm("lifecyclekit"), runOperatorsForm("operatorkit"))
	case "(Components).AllWorkers":
		return stockAggregate(src, fd, "AllWorkers", "serverkit.Worker")
	case "(Components).AllOperators":
		return stockAggregate(src, fd, "AllOperators", "OperatorEntry")
	default:
		if recvType(fd) != "Components" {
			return false
		}
		if field, ok := strings.CutPrefix(name, "Worker"); ok {
			return isForm(src, `func (c *Components) Worker`+field+`() serverkit.Worker { return lifecyclekit.WrapWorker(`+anyString+`, c.`+field+`) }`)
		}
		if field, ok := strings.CutPrefix(name, "Operator"); ok {
			return isForm(src, `func (c *Components) Operator`+field+`() OperatorEntry {
	return OperatorEntry{Name: `+anyString+`, AddToScheme: `+anyIdent+`.AddToScheme, SetupWithManager: c.`+field+`.SetupWithManager}
}`)
		}
		return false
	}
}

func runOperatorsForm(kit string) string {
	return strings.ReplaceAll(`func RunOperators(ctx context.Context, logger *slog.Logger, healthProbeAddr string, ops []OperatorEntry) error {
	controllers := make([]KIT.Controller, 0, len(ops))
	for _, op := range ops {
		controllers = append(controllers, KIT.Controller{
			Name:             op.Name,
			AddToScheme:      op.AddToScheme,
			SetupWithManager: op.SetupWithManager,
		})
	}
	return KIT.Run(ctx, logger, KIT.Options{
		LeaderElectionID:       `+anyString+`,
		HealthProbeBindAddress: healthProbeAddr,
	}, controllers)
}`, "KIT", kit)
}

// stockAggregate reports whether src is AllWorkers / AllOperators as forge
// writes it: nothing, or a plain list of accessors.
func stockAggregate(src string, fd *ast.FuncDecl, name, elem string) bool {
	entries := 0
	ast.Inspect(fd, func(n ast.Node) bool {
		if cl, ok := n.(*ast.CompositeLit); ok {
			entries = len(cl.Elts)
			return false
		}
		return true
	})
	head := `func (c *Components) ` + name + `() []` + elem + ` {`
	return isForm(src,
		head+"\n_ = c\nreturn nil\n}",
		head+"\nreturn []"+elem+"{"+strings.Repeat("c."+anyIdent+"(), ", entries)+"}\n}")
}

// stockGuard reports whether st is the check forge writes after a fallible
// construction, the only `if` compose.go may lose.
func stockGuard(st ast.Stmt, f *cgFile) bool {
	return isForm(code(f, st), `if err != nil { return nil, fmt.Errorf(`+anyString+`, err) }`, `if err != nil { return nil, err }`)
}

// isGroupCtor reports whether e names a constructor of a retired command
// group's package (`services.NewTasksCmd`), as main.go hands to cmd.Execute.
func (p *cgPlan) isGroupCtor(file *ast.File, e ast.Expr) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && path.Dir(importPathOf(file, pkg.Name)) == p.module+"/"+p.tree && contains(groupDirs, path.Base(importPathOf(file, pkg.Name)))
}

// importPathOf is the path file imports as name, "" when it does not.
func importPathOf(file *ast.File, name string) string {
	for _, im := range file.Imports {
		ipath, _ := strconv.Unquote(im.Path.Value)
		if im.Name != nil && im.Name.Name == name || im.Name == nil && path.Base(ipath) == name {
			return ipath
		}
	}
	return ""
}
