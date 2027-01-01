package regressiontest

import (
	"bytes"
	"fmt"
	"go/format"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/template"
)

// A package in an expression is written «import path|name», so an expression
// can be built without knowing the file it lands in; qualify turns the
// references a finished file holds into names and imports.
const (
	bytesPkg   = "«bytes|bytes»."
	mathPkg    = "«math|math»."
	slicesPkg  = "«slices|slices»."
	stringsPkg = "«strings|strings»."
	contextPkg = "«context|context»."
	errorsPkg  = "«errors|errors»."
	protoPkg   = "«google.golang.org/protobuf/proto|proto»."
	connectPkg = "«connectrpc.com/connect|connect»."
	svcerrPkg  = "«github.com/reliant-labs/forge/pkg/svcerr|svcerr»."
	tddPkg     = "«github.com/reliant-labs/forge/pkg/tdd|tdd»."
	testkitPkg = "«github.com/reliant-labs/forge/pkg/testkit|testkit»."
)

// pkgRef is a package of the project or its dependencies.
type pkgRef struct{ path, name string }

func (p pkgRef) String() string { return "«" + p.path + "|" + p.name + "»" }

var pkgRefRe = regexp.MustCompile(`«([^|»]+)\|([^»]+)»`)

// plain is an expression as a reader of the spec sees it.
func plain(expr string) string { return pkgRefRe.ReplaceAllString(expr, "$2") }

// qualify replaces src's package references with names unique in the file and
// distinct from its variables, and returns the import block's lines.
func qualify(src string) (string, string) {
	names := map[string]string{} // import path → name
	taken := map[string]bool{"t": true, "ctx": true, "svc": true, "err": true}
	var std, other []string
	src = pkgRefRe.ReplaceAllStringFunc(src, func(ref string) string {
		m := pkgRefRe.FindStringSubmatch(ref)
		if n, ok := names[m[1]]; ok {
			return n
		}
		n := m[2]
		for i := 2; taken[n]; i++ {
			n = m[2] + strconv.Itoa(i)
		}
		names[m[1]], taken[n] = n, true
		imp := strconv.Quote(m[1])
		if n != path.Base(m[1]) {
			imp = n + " " + imp
		}
		if first, _, _ := strings.Cut(m[1], "/"); strings.Contains(first, ".") {
			other = append(other, imp)
		} else {
			std = append(std, imp)
		}
		return n
	})
	return src, strings.Join(std, "\n") + "\n\n" + strings.Join(other, "\n") // gofmt sorts each group
}

var testTmpl = template.Must(template.New("").Parse(`
// {{.Func}} calls {{.What}} the way
// production did when it raised issue {{.Spec.IssueID}}. The failure recorded
// there, as tdd.NoServerFault reports one ("-" is not recorded):
//
//	server fault: origin={{or .Spec.Failure.Origin "-"}} type={{or .Spec.Failure.Type "-"}} sqlstate={{or .Spec.Failure.SQLState "-"}}
//
// {{.Spec.Failure.Meaning}}.
//
// Values with a comment are made up. To reproduce the failure, set up what
// telemetry does not hold:
//
{{- range .Missing}}
//   - {{.}}
{{- end}}
//
// Until the test has failed that way, a pass means the failure was not
// reproduced, not that it is fixed. After the fix it passes once the call
// answers with a result or a user error: then assert the right answer, or a fix
// that swallows the error passes too.
func {{.Func}}(t *«testing|testing».T) {
	t.Parallel()

	{{.Setup}}

	{{.Assert}}(t, func() error {
		{{.Call}}
	})
}
`))

// render writes the test of t, called with args.
func render(spec Spec, t *target, args []string, truncated bool) ([]byte, error) {
	what := t.recv + "." + t.method
	if t.procedure != "" {
		what = t.procedure
	}
	var buf bytes.Buffer
	if err := testTmpl.Execute(&buf, map[string]any{
		"Func": "TestRegression_" + shortID(spec.IssueID), "What": what, "Spec": spec,
		"Missing": missing(spec, truncated), "Setup": t.setup, "Assert": tddPkg + "NoServerFault", "Call": t.callExpr(args),
	}); err != nil {
		return nil, fmt.Errorf("write the test: %w", err)
	}
	src, imports := qualify(buf.String())
	out, err := format.Source([]byte("// yours: scaffolded once, never touched again — forge will not overwrite this file\n" +
		"package " + t.pkg.name + "_test\n\nimport (\n" + imports + "\n)\n" + src))
	if err != nil {
		return nil, fmt.Errorf("format the test: %w", err)
	}
	return out, nil
}

// missing lists what the author has to supply.
func missing(spec Spec, truncated bool) []string {
	var out []string
	for _, d := range spec.UnfilledDeps {
		out = append(out, d.String()+", which forge has no test value for")
	}
	if slices.ContainsFunc(spec.Inputs, func(in Input) bool { return in.Recorded == RecordedNothing || in.Recorded == RecordedShape }) {
		out = append(out, "what is in the inputs marked below: production did not record it")
	}
	if truncated {
		out = append(out, "more inputs: the call had more than were recorded")
	}
	return append(out, "the rows and the dependencies' answers the call met")
}

// callExpr is the body of the asserted function.
func (t *target) callExpr(args []string) string {
	var call string
	switch t.shape {
	case shapeConnectV1:
		call = "svc." + t.method + "(ctx, " + connectPkg + "NewRequest(" + args[0] + "))"
	case shapeConnectV2:
		call = tddPkg + "CallV2(ctx, svc." + t.method + ", " + args[0] + ", nil)"
	default:
		if t.takesContext {
			args = append([]string{"ctx,"}, args...)
		}
		call = "svc." + t.method + "()"
		if len(args) > 0 {
			call = "svc." + t.method + "(\n" + strings.Join(args, "\n") + "\n)"
		}
	}
	switch {
	case !t.returnsError:
		return call + "\nreturn nil"
	case t.results == 1:
		return "return " + call
	}
	return strings.Repeat("_, ", t.results-1) + "err := " + call + "\nreturn err"
}
