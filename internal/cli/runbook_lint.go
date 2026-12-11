package cli

import (
	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cli/lint"
)

func init() {
	// The runbooks lint lane judges a page's rpcs, tables and workloads
	// against `forge project shapes`, which this package owns. Installed at
	// init, like the gate writer (gate_producers.go), so every entry point
	// that builds the command tree gets it.
	lint.SetProjectSymbols(projectSymbolsForLint)
}

// projectSymbolsForLint is collectShapes as the lint package reads it.
func projectSymbolsForLint(projectDir string) []lint.ProjectSymbol {
	shapes := collectShapes(projectDir)
	out := make([]lint.ProjectSymbol, 0, len(shapes))
	for _, s := range shapes {
		out = append(out, lint.ProjectSymbol{Kind: s.Kind, Name: s.Name})
	}
	return out
}

// newRunbookLintCmd is `forge runbook lint`: the runbooks lane of forge lint,
// alone.
func newRunbookLintCmd() *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "lint",
		Short: "Check the runbook pages against the project: stale commands, rpcs, alerts, bindings",
		Long: `Check the project's runbook pages (docs/runbooks/ and docs/runbook.md) against
the project itself, locally and offline. It is the runbooks lane of forge lint
(forge lint --runbooks), run alone, with the same verdict, exit code and --json
document.

It fails on a page that cannot be indexed, a frontmatter key the page format
does not have ("bind:"), a binds.alerts or binds.services value that names no
alert or service of the project, and a name in the body that does not exist: a
forge command line, an rpc of a declared service, a dashboard file, or a code
span a noun gives a kind ("the ` + "`orders`" + ` table", "alert ` + "`CheckoutSlow`" + `"). The
rules are new, so they warn until the release after the one that shipped them
(lint.rules in forge.yaml grades them like any lint rule).

As info, it lists links to pages no file has and pages with no binding that no
page links to. Generated *_gen.md pages are forge's own and are not judged; a
hand-edit to one is generate's drift check.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root, err := runbookRoot()
			if err != nil {
				return err
			}
			return lint.RunRunbookLint(cmd, root, jsonOut)
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Print forge lint's --json document")
	return cmd
}
