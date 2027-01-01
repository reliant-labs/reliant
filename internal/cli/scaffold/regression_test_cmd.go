// File: internal/cli/scaffold/regression_test_cmd.go
//
// `forge scaffold regression-test <issue-id> <env>` writes the skeleton of a
// test that reproduces a production issue. internal/regressiontest builds it;
// this file reads the issue, writes the file and reports.

package scaffold

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/cli/factory"
	"github.com/reliant-labs/forge/internal/cliutil"
	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/internal/regressiontest"
)

// regressionTestSchema has no field list: the command takes no --fields.
var regressionTestSchema = obsout.Schema{Name: "forge.scaffold.regression-test/v1"}

type regressionTestDoc struct {
	obsout.Head
	// File is the test it wrote, project-relative.
	File string `json:"file"`
	regressiontest.Spec
}

func newRegressionTestCmd(f *factory.Factory) *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "regression-test <issue-id> <env>",
		Short: "Scaffold a Go test from a production issue: the failing call, with made-up values of the recorded shape",
		Long: `Write the skeleton of a test that reproduces an error issue of <env>
(forge obs issues <env>), as regression_<issue>_test.go beside the code.

It reads the issue's newest event and its trace, picks the deepest failing rpc
handler or component this project can construct, and writes the call: the
generated harness or mocks, a request of the recorded shape, a dependency that
failed in production failing again, and the assertion that the call must not
end in a server fault or a panic (tdd.NoServerFault).

No recorded text is written or printed. An ID becomes a placeholder, a string
filler of its length, a number over 1000 another of as many digits; small
numbers, bools and enums are kept. Of the error, only its Go type, SQLSTATE and
the function it came from are.

It is a skeleton. Telemetry holds no database rows, no text and no answers of
dependencies, so run it, and add what it lists until it fails the way
production did. An rpc handler's failure or a panic may have been recorded
without its arguments: the test then says so.

Until the test has failed that way, a pass means "not reproduced", not "fixed".
How much a failure with the recorded facts proves is failure.match: strong when
the function and a telling error type or SQLSTATE were recorded, weak when less
was, none when nothing was.

Go handlers (unary rpcs) and components only. An existing file is never
overwritten.

Examples:
  forge scaffold regression-test 7f3a91c2 prod
  forge scaffold regression-test 7f3a91c2 prod --json

JSON schema forge.scaffold.regression-test/v1: ok, exit_code and error; file
(the test it wrote), issue_id, target{kind,package,function,procedure},
failure{origin,type,sqlstate,match}, inputs[]{name,value,recorded} with recorded
one of value, placeholder, shape or nothing,
failed_dependencies[]{field,method,class} and
unfilled_deps[]{field,type}, the Deps fields to supply.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			doc, err := runRegressionTest(cmd, f, args[0], args[1])
			out := cmd.OutOrStdout()
			if jsonOut {
				var v any = doc
				if err != nil {
					v = obsout.Failed(regressionTestSchema.Name, err)
				}
				return errors.Join(err, regressionTestSchema.Write(out, v, nil))
			}
			if err == nil {
				reportRegressionTest(cmd, doc)
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print what the test was generated from as one JSON document (the test is still written)")
	return cmd
}

func runRegressionTest(cmd *cobra.Command, f *factory.Factory, id, env string) (regressionTestDoc, error) {
	const label = "forge scaffold regression-test"
	var doc regressionTestDoc
	root, err := projectRoot()
	if err != nil {
		return doc, err
	}
	issue, trace, err := f.ReadIssue(cmd, id, env)
	if err != nil {
		return doc, err
	}
	spec, file, err := regressiontest.Generate(root, issue, trace)
	if err != nil {
		return doc, fmt.Errorf("%s: %w", label, err)
	}
	target := filepath.Join(root, filepath.FromSlash(file.Path))
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return doc, cliutil.UserErr(label, "the issue's test already exists and is yours; it was not changed", file.Path,
			"edit it, or delete it to scaffold it again")
	}
	if err := atomicfile.WriteFile(target, file.Content, 0o644); err != nil {
		return doc, cliutil.WrapUserErr(label, "write the test", file.Path, "verify the directory is writable", err)
	}
	doc = regressionTestDoc{File: file.Path, Spec: spec}
	doc.Stamp(regressionTestSchema.Name, nil)
	return doc, nil
}

func reportRegressionTest(cmd *cobra.Command, doc regressionTestDoc) {
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "✅ Created %s\n", doc.File)
	fmt.Fprintf(out, "   calls %s.%s\n", path.Base(doc.Target.Package), doc.Target.Function)
	var unknown []string
	for _, in := range doc.Inputs {
		if in.Recorded == regressiontest.RecordedNothing {
			unknown = append(unknown, in.Name)
		}
	}
	if len(unknown) > 0 {
		fmt.Fprintf(out, "   inputs production did not record: %s\n", strings.Join(unknown, ", "))
	}
	if len(doc.UnfilledDeps) > 0 {
		fmt.Fprintln(out, "   dependencies to supply; until then the test stops with \"not set up yet\":")
		for _, d := range doc.UnfilledDeps {
			fmt.Fprintf(out, "     %s\n", d)
		}
	}
	fmt.Fprintf(out, "   recorded failure: %s\n", doc.Failure.Meaning())
	base := strings.TrimSuffix(strings.TrimPrefix(path.Base(doc.File), "regression_"), "_test.go")
	fmt.Fprintf(out, "   Run it: go test ./%s -run TestRegression_%s\n", path.Dir(doc.File), base)
	fmt.Fprintln(out, "   A pass before it has failed with the recorded failure means \"not reproduced\", not \"fixed\".")
}
