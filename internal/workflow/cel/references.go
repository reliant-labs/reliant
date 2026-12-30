package wfcel

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"
)

// NamespaceRefs describes how a set of CEL expressions reads one namespace.
type NamespaceRefs struct {
	// Referenced is true when the namespace appears at all.
	Referenced bool
	// Whole is true when the namespace is used other than through a static
	// field select — bare (`inputs`), dynamically indexed (`inputs[k]`), or
	// passed to a function. A caller that needs to ship the namespace's data
	// must then ship all of it.
	Whole bool
	// Fields are the statically selected top-level fields (`inputs.foo`,
	// `inputs.?foo`, `has(inputs.foo)`), sorted and de-duplicated.
	Fields []string
}

// TemplateExpressions returns the CEL expressions inside a {{...}} template.
// A string with no template delimiters is treated as one raw CEL expression
// when rawCEL is true (save_message.condition is written that way), and as a
// literal with no expressions otherwise. A {{ that does not close is an error
// (*TemplateSyntaxError), never an empty result.
func TemplateExpressions(s string, rawCEL bool) ([]string, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil, nil
	}
	matches, err := ScanTemplate(trimmed)
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		if rawCEL {
			return []string{trimmed}, nil
		}
		return nil, nil
	}
	exprs := make([]string, 0, len(matches))
	for _, m := range matches {
		if m.Expr != "" {
			exprs = append(exprs, m.Expr)
		}
	}
	return exprs, nil
}

// parseEnv is the environment expressions are parsed (never checked) in. A
// cel.Env is safe for concurrent use and building one is not free, so it is
// built once.
var parseEnv = sync.OnceValues(func() (*cel.Env, error) {
	env, err := cel.NewEnv(cel.OptionalTypes())
	if err != nil {
		return nil, fmt.Errorf("creating CEL parse env: %w", err)
	}
	return env, nil
})

// references parses expressions for the questions this file answers.
var references = NewParser(parseEnv)

// TemplateReferencesAny reports whether any {{ }} expression in the template
// string s mentions one of namespaces as an identifier. Parsing only, so it
// answers for namespaces the caller has no environment for. A string with no
// template delimiters mentions nothing. A string that does not parse is an
// error, never a "no": the caller is deciding whether an expression can be
// evaluated now, and must not guess about one it could not read.
func TemplateReferencesAny(s string, namespaces []CELNamespace) (bool, error) {
	exprs, err := TemplateExpressions(s, false)
	if err != nil || len(exprs) == 0 {
		return false, err
	}
	wanted := make(map[string]bool, len(namespaces))
	for _, ns := range namespaces {
		wanted[string(ns)] = true
	}
	for _, expr := range exprs {
		parsed, issues, err := references.Parse(expr)
		if err != nil {
			return false, err
		}
		if issues != nil {
			return false, fmt.Errorf("parsing %q: %w", expr, issues.Err())
		}
		found := ast.MatchDescendants(ast.NavigateAST(parsed.NativeRep()), func(e ast.NavigableExpr) bool {
			return e.Kind() == ast.IdentKind && wanted[e.AsIdent()]
		})
		if len(found) > 0 {
			return true, nil
		}
	}
	return false, nil
}

// ReferencesOf parses each expression and reports how it reads namespace.
// Parsing only — no type checking — so it works for any namespace without a
// declared environment. A parse error is returned rather than guessed around:
// a caller deciding what data to ship must not under-ship on an expression it
// could not read.
func ReferencesOf(exprs []string, namespace CELNamespace) (NamespaceRefs, error) {
	var refs NamespaceRefs
	fields := map[string]bool{}
	for _, expr := range exprs {
		parsed, issues, err := references.Parse(expr)
		if err != nil {
			return NamespaceRefs{}, err
		}
		if issues != nil {
			return NamespaceRefs{}, fmt.Errorf("parsing %q: %w", expr, issues.Err())
		}
		root := ast.NavigateAST(parsed.NativeRep())
		idents := ast.MatchDescendants(root, func(e ast.NavigableExpr) bool {
			return e.Kind() == ast.IdentKind && e.AsIdent() == string(namespace)
		})
		for _, ident := range idents {
			refs.Referenced = true
			if field, ok := staticFieldOf(ident); ok {
				fields[field] = true
			} else {
				refs.Whole = true
			}
		}
	}
	for f := range fields {
		refs.Fields = append(refs.Fields, f)
	}
	sort.Strings(refs.Fields)
	return refs, nil
}

// ReadsOnly reports whether every expression takes its values from literals,
// workflow.id, workflow.name and the inputs fields allowed reports, and from
// nothing else: no dynamic read of inputs and nothing that does not parse. A
// name a comprehension binds is not a namespace.
func ReadsOnly(exprs []string, allowed func(field string) bool) bool {
	for _, expr := range exprs {
		parsed, issues, err := references.Parse(expr)
		if err != nil || issues != nil {
			return false
		}
		root := ast.NavigateAST(parsed.NativeRep())
		bound := map[string]bool{}
		for _, e := range ast.MatchDescendants(root, ast.KindMatcher(ast.ComprehensionKind)) {
			c := e.AsComprehension()
			for _, name := range []string{c.IterVar(), c.IterVar2(), c.AccuVar()} {
				// A bound name that hides a namespace is not told apart from it.
				if name == string(CELNodes) || name == string(CELTrigger) || name == string(CELIter) || name == string(CELOutputs) {
					return false
				}
				bound[name] = true
			}
		}
		for _, ident := range ast.MatchDescendants(root, ast.KindMatcher(ast.IdentKind)) {
			switch name := ident.AsIdent(); {
			case name == string(CELInputs):
				if field, ok := staticFieldOf(ident); !ok || !allowed(field) {
					return false
				}
			case name == string(CELWorkflow):
				// Its other fields include copies of inputs (workflow.inputs,
				// .prompt, .mode).
				if field, ok := staticFieldOf(ident); !ok || field != "id" && field != "name" {
					return false
				}
			case bound[name]:
			default:
				return false
			}
		}
	}
	return true
}

// staticFieldOf reports the field an identifier is statically selected by:
// `ns.field` (including the has() macro, which parses to a test-only select)
// or the optional select `ns.?field`.
func staticFieldOf(ident ast.NavigableExpr) (string, bool) {
	parent, ok := ident.Parent()
	if !ok {
		return "", false
	}
	switch parent.Kind() {
	case ast.SelectKind:
		sel := parent.AsSelect()
		if sel.Operand().ID() == ident.ID() {
			return sel.FieldName(), true
		}
	case ast.CallKind:
		call := parent.AsCall()
		args := call.Args()
		if call.FunctionName() == operators.OptSelect && len(args) == 2 &&
			args[0].ID() == ident.ID() && args[1].Kind() == ast.LiteralKind {
			if s, ok := args[1].AsLiteral().(types.String); ok {
				return string(s), true
			}
		}
	}
	return "", false
}

// dispatchNamespaces are the namespaces a save_message reads whose values are
// fixed when its node is dispatched: the request carries them, and trigger,
// failure and run are read from its inputs.
var dispatchNamespaces = map[string]bool{
	string(CELInputs):   true,
	string(CELWorkflow): true,
	string(CELIter):     true,
	string(CELTrigger):  true,
	string(CELFailure):  true,
	string(CELRun):      true,
}

// settledFunctions are the named functions whose result depends on their
// arguments alone. now() is the counterexample; a function not listed here is
// taken to be like it.
var settledFunctions = map[string]bool{
	"size": true, "contains": true, "startsWith": true, "endsWith": true, "matches": true,
}

// SettledAtDispatch reports whether every expression has the same value when
// its node is dispatched as when the node's save_message is evaluated: it names
// only dispatchNamespaces and calls only operators and settledFunctions.
// Anything else, a comprehension's variables included, is not settled. An
// expression that does not parse is an error, never a "yes".
func SettledAtDispatch(exprs []string) (bool, error) {
	for _, expr := range exprs {
		parsed, issues, err := references.Parse(expr)
		if err != nil {
			return false, err
		}
		if issues != nil {
			return false, fmt.Errorf("parsing %q: %w", expr, issues.Err())
		}
		unsettled := ast.MatchDescendants(ast.NavigateAST(parsed.NativeRep()), func(e ast.NavigableExpr) bool {
			switch e.Kind() {
			case ast.IdentKind:
				return !dispatchNamespaces[e.AsIdent()]
			case ast.CallKind:
				name := e.AsCall().FunctionName()
				_, operator := operators.FindReverse(name)
				return !operator && !settledFunctions[name]
			}
			return false
		})
		if len(unsettled) > 0 {
			return false, nil
		}
	}
	return true, nil
}
