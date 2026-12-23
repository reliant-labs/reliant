// Copyright (c) 2026 Reliant Labs
package triggerspec

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"cel.dev/cel-go/cel"
	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"

	"github.com/reliant-labs/reliant/internal/machinepreflight"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
)

// A workflow's `placement: {min_free_disk: ..., disk_per_run: ...}` asks for
// disk on the machine pool member a run is placed on. disk_per_run is a size;
// min_free_disk is a size, or a raw CEL expression over the `trigger` root
// that yields one, evaluated when a firing asks for a member:
//
//	placement: {min_free_disk: "'urgent' in trigger.payload.labels ? '30GiB' : '100GiB'"}

// DiskSizeHint is the shape a placement disk size takes, for errors.
const DiskSizeHint = `a size with a unit, such as "100GiB" or "500MB"`

// maxDiskSize bounds a placement disk size: past a pebibyte it is a mistake,
// and sums of them stay far from overflowing.
const maxDiskSize uint64 = 1 << 50

// diskLiteral matches what is meant as a size rather than an expression.
var diskLiteral = regexp.MustCompile(`^[+-]?[0-9][0-9.]*\s*[A-Za-z]*$`)

// ParseDiskSize parses a literal placement disk size: more than 0, and with a
// unit, because a bare number is bytes to a parser and GiB to its author.
func ParseDiskSize(s string) (uint64, error) {
	n, err := parseDiskSize(s)
	if err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, errors.New("must be more than 0; leave it out to ask for no disk")
	}
	return n, nil
}

func parseDiskSize(s string) (uint64, error) {
	s = strings.TrimSpace(s)
	n, err := machinepreflight.ParseSize(s)
	if err != nil {
		return 0, fmt.Errorf("must be %s: %w", DiskSizeHint, err)
	}
	if n > 0 && strings.TrimLeft(s, "0123456789.") == "" {
		return 0, fmt.Errorf("must be %s, not %q: a number alone has no unit", DiskSizeHint, s)
	}
	if n > maxDiskSize {
		return 0, fmt.Errorf("%q is more than %s", s, machinepreflight.FormatBytes(maxDiskSize))
	}
	return n, nil
}

// MinFreeDisk is a compiled placement.min_free_disk. The zero value (from an
// empty string) asks for none.
type MinFreeDisk struct {
	bytes   uint64
	program cel.Program
}

// CompileMinFreeDisk validates value, a size or an expression, and prepares it.
func CompileMinFreeDisk(value string) (*MinFreeDisk, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return &MinFreeDisk{}, nil
	}
	if diskLiteral.MatchString(value) {
		n, err := ParseDiskSize(value)
		return &MinFreeDisk{bytes: n}, err
	}
	if strings.Contains(value, "{{") {
		return nil, errors.New("write the CEL expression without {{ }}: min_free_disk is an expression, not a template")
	}
	env, err := triggerEnv()
	if err != nil {
		return nil, fmt.Errorf("build environment: %w", err)
	}
	ast, issues := env.Compile(value)
	if issues != nil && issues.Err() != nil {
		return nil, issues.Err()
	}
	switch out := ast.OutputType(); out {
	case cel.StringType, cel.DynType:
	default:
		return nil, fmt.Errorf("must evaluate to %s, not %s", DiskSizeHint, out)
	}
	if err := checkSizeResults(ast.NativeRep().Expr()); err != nil {
		return nil, err
	}
	program, err := env.Program(ast, wfcel.ProgramOptions()...)
	if err != nil {
		return nil, err
	}
	return &MinFreeDisk{program: program}, nil
}

// checkSizeResults refuses an expression that would yield a string literal
// that is no size: it follows the results of ?: and cel.bind, so a typo in
// one branch is an error when the workflow is saved, not a run placed with no
// requirement later.
func checkSizeResults(e celast.Expr) error {
	switch e.Kind() {
	case celast.LiteralKind:
		if s, ok := e.AsLiteral().Value().(string); ok {
			_, err := parseDiskSize(s)
			return err
		}
	case celast.ComprehensionKind:
		return checkSizeResults(e.AsComprehension().Result())
	case celast.CallKind:
		if c := e.AsCall(); c.FunctionName() == operators.Conditional && len(c.Args()) == 3 {
			return errors.Join(checkSizeResults(c.Args()[1]), checkSizeResults(c.Args()[2]))
		}
	}
	return nil
}

// Literal is the size when it needs no firing to be known; ok is false for an
// expression.
func (d *MinFreeDisk) Literal() (bytes uint64, ok bool) {
	if d == nil {
		return 0, true
	}
	return d.bytes, d.program == nil
}

// Evaluate is the free disk a firing asks for, in bytes; an expression
// yielding '0' asks for none.
func (d *MinFreeDisk) Evaluate(scope Scope) (uint64, error) {
	if n, ok := d.Literal(); ok {
		return n, nil
	}
	out, _, err := d.program.Eval(scope.Vars())
	if err != nil {
		return 0, fmt.Errorf("min_free_disk: %w", err)
	}
	s, ok := out.Value().(string)
	if !ok {
		return 0, fmt.Errorf("min_free_disk evaluated to %T, not %s", out.Value(), DiskSizeHint)
	}
	n, err := parseDiskSize(s)
	if err != nil {
		return 0, fmt.Errorf("min_free_disk %w", err)
	}
	return n, nil
}
