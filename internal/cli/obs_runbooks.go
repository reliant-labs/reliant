package cli

// The "runbooks" section of `forge obs issue` and `forge obs alerts check`:
// the pages bound to what the verb reports, by the one binding query every
// consumer runs (pkg/runbook.Resolve; docs/proposals/runbooks.md, section 6).

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/runbook"
)

// obsRunbookDoc is one runbook page a verb shows. THE FIELD SET IS THE
// CONTRACT the console and agents read (`runbooks: [{name, description,
// store, path, on}]`), and hosted pages will join the same list with store
// "hosted" and an empty path: a field may be added, never renamed.
type obsRunbookDoc struct {
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Store       runbook.Store `json:"store"`
	// Path is a repo page's file, relative to the project root; "" for a
	// hosted page.
	Path string `json:"path"`
	// On are the query keys the page matched: "alert", "service", "issue".
	On []string `json:"on"`
}

// runbookResolver returns the pages bound to q, most specific first, and a
// note (to stderr and the document) when some could not be read. It never
// fails the verb: runbooks are context, not the answer.
type runbookResolver func(ctx context.Context, errOut io.Writer, q runbook.Query) []obsRunbookDoc

// checkoutRunbooks resolves q against the repo pages of this checkout
// (docs/runbooks/ and the legacy docs/runbook.md).
func checkoutRunbooks(_ context.Context, errOut io.Writer, q runbook.Query) []obsRunbookDoc {
	return resolveRunbooksIn(projectDirForKCL(), errOut, q)
}

func resolveRunbooksIn(projectDir string, errOut io.Writer, q runbook.Query) []obsRunbookDoc {
	out := []obsRunbookDoc{}
	if q.Empty() {
		return out
	}
	pages, problems, err := runbook.LoadRepo(projectDir)
	if err != nil {
		fmt.Fprintf(errOut, "note: runbook pages unavailable: %v\n", err)
		return out
	}
	if len(problems) > 0 {
		fmt.Fprintf(errOut, "note: %d runbook page(s) could not be read and are not listed; `%s runbook list` names them\n", len(problems), Name())
	}
	// HOSTED PAGES JOIN HERE (runbooks rollout slice 4): the control plane's
	// matches for q (RunbooksService.ResolvePages) are appended after these,
	// with store "hosted" and an empty path. obsRunbookDoc does not change.
	for _, m := range runbook.Resolve(pages, q) {
		out = append(out, obsRunbookDoc{Name: m.Page.Name, Description: m.Page.Description, Store: m.Page.Store, Path: m.Page.Path, On: m.On})
	}
	return out
}

// issueRunbooks are the pages bound to issue in env: by its ID or its
// fingerprint (a page may bind either), or by its service.
func issueRunbooks(ctx context.Context, resolve runbookResolver, errOut io.Writer, issue obsbackend.Issue, env string) []obsRunbookDoc {
	out := resolve(ctx, errOut, runbook.Query{Issue: issue.ID, Service: issue.Service, Env: env})
	if fp := issue.Fingerprint; fp != "" && !strings.EqualFold(fp, issue.ID) {
		for _, r := range resolve(ctx, io.Discard, runbook.Query{Issue: fp, Env: env}) {
			i := slices.IndexFunc(out, func(o obsRunbookDoc) bool { return o.Name == r.Name })
			switch {
			case i < 0:
				out = append(out, r)
			case !slices.Contains(out[i].On, "issue"):
				out[i].On = append(slices.Clone(out[i].On), "issue")
				slices.SortStableFunc(out[i].On, func(a, b string) int { return queryKeyRank(a) - queryKeyRank(b) })
			}
		}
	}
	return out
}

// queryKeyRank orders the keys of a match's On as runbook.Resolve does.
func queryKeyRank(k string) int {
	return slices.Index([]string{"alert", "service", "issue"}, k)
}

// runbookWhere is how a text view names where a page is.
func runbookWhere(r obsRunbookDoc) string {
	if r.Path != "" {
		return r.Path
	}
	return string(r.Store)
}

// renderRunbooks writes the text "runbooks:" section, nothing when empty.
func renderRunbooks(w io.Writer, runbooks []obsRunbookDoc) {
	if len(runbooks) == 0 {
		return
	}
	fmt.Fprintln(w, "\nrunbooks:")
	for _, r := range runbooks {
		fmt.Fprintf(w, "  %s  %s\n    %s\n", r.Name, runbookWhere(r), r.Description)
	}
}
