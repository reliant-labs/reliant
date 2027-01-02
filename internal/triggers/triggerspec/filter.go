// Copyright (c) 2025 Reliant Labs
package triggerspec

import (
	"fmt"
	"strings"

	"cel.dev/cel-go/cel"

	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
)

// A trigger's filter is a CEL bool over the `trigger` root — the SAME root,
// built by the same code (runtime.TriggerInfo.CELValue), that every node of
// the launched run sees. So `trigger.payload.data.issue.number` means one
// thing whether it is written in a filter or in a node's template: an author
// can move a condition from one to the other without translating it.
//
// The expression is a raw CEL expression, not a {{ }} template: a filter is
// all expression, and braces would only add a second way to spell it.

// FilterError reports a filter that cannot run. Handlers map it to
// InvalidArgument.
type FilterError struct {
	Expr   string
	Reason string
}

func (e *FilterError) Error() string { return "filter: " + e.Reason }

// Filter is a compiled filter. The zero value (from an empty expression)
// matches everything.
type Filter struct {
	expr    string
	program cel.Program
}

// triggerEnv is the environment for everything evaluated BEFORE a run
// exists — filters, the inputs mapping and the prompt: only `trigger` (the
// event, with `trigger.activation` under it). inputs, nodes and workflow
// would be empty there, and accepting them would let an expression compile
// that can only ever see blanks.
func triggerEnv() (*cel.Env, error) {
	return wfcel.NewEnv(triggerEnvConfig(wfcel.CELTrigger))
}

// compileExpr returns expr compiled over `trigger`, from wfcel's cache when it
// has been compiled before: a list compiles every activation's expressions on
// every request. A program holds no event, so callers share one.
func compileExpr(expr string) (*wfcel.CompiledExpr, *cel.Issues, error) {
	return wfcel.Compile(triggerEnvConfig(wfcel.CELTrigger), expr)
}

// checkExpr reports why expr does not compile over `trigger`. An expression
// that compiles but cannot be planned passes: evaluating it reports that.
func checkExpr(expr string) error {
	_, issues, _ := compileExpr(expr)
	if issues == nil {
		return nil
	}
	return issues.Err()
}

// triggerEnvConfig is the one configuration every trigger expression is
// compiled in; a Shape uses it too, so typing `trigger` is the only
// difference between checking an expression and running it.
func triggerEnvConfig(namespaces ...wfcel.CELNamespace) wfcel.CELEnvConfig {
	return wfcel.CELEnvConfig{
		Namespaces:             namespaces,
		IncludeStdLib:          true,
		IncludeCustomFunctions: true,
	}
}

// CompileFilter validates expr and prepares it for evaluation. An empty or
// blank expression is the match-everything filter.
func CompileFilter(expr string) (*Filter, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return &Filter{}, nil
	}
	if strings.Contains(expr, "{{") {
		return nil, &FilterError{Expr: expr, Reason: "write the CEL expression without {{ }}: a filter is an expression, not a template"}
	}
	if _, err := triggerEnv(); err != nil {
		return nil, fmt.Errorf("build filter environment: %w", err)
	}
	compiled, issues, err := compileExpr(expr)
	if issues != nil && issues.Err() != nil {
		return nil, &FilterError{Expr: expr, Reason: issues.Err().Error()}
	}
	if err != nil {
		return nil, &FilterError{Expr: expr, Reason: err.Error()}
	}
	// The trigger root is dynamic, so a field read type-checks as dyn; only
	// an expression whose result is statically not a bool can be rejected
	// here. Anything else is checked at evaluation — or, where the source's
	// payload is declared, by workflow validation against a Shape.
	if out := compiled.AST.OutputType(); out != cel.BoolType && out != cel.DynType {
		return nil, &FilterError{Expr: expr, Reason: fmt.Sprintf("must evaluate to a bool, not %s", out)}
	}
	return &Filter{expr: expr, program: compiled.Program}, nil
}

// Expr is the filter's source.
func (f *Filter) Expr() string {
	if f == nil {
		return ""
	}
	return f.expr
}

// MatchScope evaluates the filter against an event and its activation. An
// evaluation error — a key the payload lacks, a non-bool result — is
// returned, not folded into false: "this event is not for me" and "my filter
// no longer fits the payload" must be told apart on the recorded firing.
func (f *Filter) MatchScope(scope Scope) (bool, error) {
	if f == nil || f.program == nil {
		return true, nil
	}
	out, _, err := f.program.Eval(scope.Vars())
	if err != nil {
		return false, &FilterError{Expr: f.expr, Reason: err.Error()}
	}
	hit, ok := out.Value().(bool)
	if !ok {
		return false, &FilterError{Expr: f.expr, Reason: fmt.Sprintf("evaluated to %T, not a bool", out.Value())}
	}
	return hit, nil
}
