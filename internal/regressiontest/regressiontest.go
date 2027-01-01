// Package regressiontest turns a production issue into the skeleton of a Go
// test: which handler or component to call, a request of the recorded shape,
// and the assertion that the call must not end in a server fault. It is what
// `forge scaffold regression-test` runs.
//
// NOTHING RECORDED IS COPIED. Telemetry holds customer data (an ID, an error
// message), and anyone with a public ingest key can write to it, so a recorded
// string is only ever matched, never printed:
//
//   - every name in the test (package, method, field, enum constant) is read
//     from the project's own Go types, which the recorded name merely selects;
//   - every value is synthetic, of the recorded shape (sanitize.go);
//   - of the error, only its Go type, its SQLSTATE and the function it came
//     from survive (failure.go). Its text never does.
//
// The same holds for the errors this package returns.
//
//forge:exclude-contract: one function over data and the project's source; the CLI calls it directly and there is nothing to substitute
package regressiontest

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/obsbackend"
)

// Kinds of target.
const (
	KindRPC       = "rpc"
	KindComponent = "component"
)

// Spec is what the test was generated from, sanitized.
type Spec struct {
	IssueID string  `json:"issue_id"`
	Target  Target  `json:"target"`
	Failure Failure `json:"failure"`
	// Inputs are the call's arguments: a component's parameters, or the
	// fields of an rpc's request.
	Inputs []Input `json:"inputs"`
	// FailedDependencies are the dependencies whose failure the target
	// turned into a server fault; the test's mocks fail the same way.
	FailedDependencies []FailedDependency `json:"failed_dependencies,omitempty"`
	// UnfilledDeps are the Deps fields forge has no test value for.
	UnfilledDeps []UnfilledDep `json:"unfilled_deps,omitempty"`
}

// Target is the call the test makes.
type Target struct {
	Kind string `json:"kind"`
	// Package is its import path, Function "<Type>.<Method>" in it.
	Package   string `json:"package"`
	Function  string `json:"function"`
	Procedure string `json:"procedure,omitempty"`
}

// Failure is what production recorded of the error, "" where it did not: the
// three facts tdd.NoServerFault prints when the test reproduces it.
type Failure struct {
	Origin   string `json:"origin,omitempty"`
	Type     string `json:"type,omitempty"`
	SQLState string `json:"sqlstate,omitempty"`
	// Match is how much a test that fails with these same facts proves.
	Match string `json:"match"`
}

// How much a failure with the recorded facts proves.
const (
	// MatchStrong: the function it came from was recorded, and a SQLSTATE or
	// a type that says more than "an error".
	MatchStrong = "strong"
	// MatchWeak: less was recorded, and another failure can have the same.
	MatchWeak = "weak"
	// MatchNone: nothing was recorded to compare a failure with.
	MatchNone = "none"
)

// Meaning is Match in a sentence.
func (f Failure) Meaning() string {
	switch f.Match {
	case MatchStrong:
		return "strong match: a failure with this line has the recorded function and error"
	case MatchWeak:
		return "weak match: another failure can print this line too, so compare the error itself with the issue's"
	}
	return "no match possible: production recorded none of this, so compare the error itself with the issue's"
}

// How much of an input was recorded.
const (
	// RecordedValue: the test uses the recorded value (a small number, a
	// bool, an enum).
	RecordedValue = "value"
	// RecordedPlaceholder: a value was recorded, and the test uses a
	// synthetic one of the same form.
	RecordedPlaceholder = "placeholder"
	// RecordedShape: only a length, a count or a type was recorded.
	RecordedShape = "shape"
	// RecordedNothing: the input is unknown, and the test uses a zero value.
	RecordedNothing = "nothing"
)

// Input is one argument: the Go expression the test passes, and how much of
// it production recorded.
type Input struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Recorded string `json:"recorded"`
}

// FailedDependency is a failing call the target made, by its Deps field.
type FailedDependency struct {
	Field  string `json:"field"`
	Method string `json:"method"`
	// Class is the svcerr class of its error.
	Class string `json:"class"`
}

// UnfilledDep is a Deps field the author supplies: until then the test stops
// with "not set up yet", which is not the "server fault" of a reproduced one.
type UnfilledDep struct {
	Field string `json:"field"`
	// Type is its Go type, as the Deps struct declares it.
	Type string `json:"type"`
}

func (d UnfilledDep) String() string { return "Deps." + d.Field + " (" + d.Type + ")" }

// File is a generated test.
type File struct {
	// Path is project-relative.
	Path    string
	Content []byte
}

var issueIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

// Generate builds the regression test of issue for the project at root, from
// the trace of its newest event (empty when that is gone). It writes nothing.
func Generate(root string, issue obsbackend.GetIssueResult, trace obsbackend.TraceResult) (Spec, File, error) {
	id := issue.Issue.ID
	if !issueIDRe.MatchString(id) {
		return Spec{}, File{}, fmt.Errorf("the issue has no usable id")
	}
	module, err := codegen.GetModulePath(root)
	if err != nil {
		return Spec{}, File{}, fmt.Errorf("read the project's module path: %w", err)
	}
	t, c, err := firstTestable(root, module, locate(module, issue, trace))
	if err != nil {
		return Spec{}, File{}, err
	}
	return generate(id, module, issue, t, c)
}

// generate is Generate once the target is known: a pure function of what was
// recorded, but for the declarations it looks up.
func generate(id, module string, issue obsbackend.GetIssueResult, t *target, c call) (Spec, File, error) {
	args, inputs := build(t, c.args)
	spec := Spec{
		IssueID: id, Failure: failureOf(t.decls, module, issue, c), Inputs: inputs, FailedDependencies: t.failed, UnfilledDeps: t.unfilled,
		Target: Target{Kind: t.kind, Package: t.pkg.path, Function: t.recv + "." + t.method, Procedure: t.procedure},
	}
	content, err := render(spec, t, args, c.args != nil && c.args.Truncated)
	if err != nil {
		return Spec{}, File{}, err
	}
	return spec, File{Path: t.dir + "/regression_" + shortID(id) + "_test.go", Content: content}, nil
}

// firstTestable resolves the first call a test can make. The deepest is often
// a component forge cannot construct, whose caller it can.
func firstTestable(root, module string, calls []call) (*target, call, error) {
	first := errNoTarget
	for i, c := range calls {
		t, err := resolve(root, module, c)
		if err == nil {
			return t, c, nil
		}
		if i == 0 || errors.Is(first, errNotInCheckout) {
			first = err
		}
	}
	return nil, call{}, first
}

// shortID is the 8 characters that name an issue's test: of a hosted issue's
// UUID, or of a local issue's fingerprint, whose prefix is the grouping's.
func shortID(id string) string {
	if prefix, rest, ok := strings.Cut(id, "-"); ok && strings.HasSuffix(prefix, "fp1") {
		id = rest
	}
	id = strings.ToLower(strings.ReplaceAll(id, "-", ""))
	return id[:min(8, len(id))]
}
