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
	"github.com/reliant-labs/forge/internal/runbookcloud"
	"github.com/reliant-labs/forge/pkg/runbook"
)

// obsRunbookDoc is one runbook page a verb shows. THE FIELD SET IS THE
// CONTRACT the console and agents read (`runbooks: [{name, description,
// store, path, on, trust}]`): a field may be added, never renamed. Repo pages
// come first, then hosted ones (store "hosted", an empty path, and a trust).
type obsRunbookDoc struct {
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Store       runbook.Store `json:"store"`
	// Path is a repo page's file, relative to the project root; "" for a
	// hosted page.
	Path string `json:"path"`
	// On are the query keys the page matched: "alert", "service", "issue".
	On []string `json:"on"`
	// Trust is a hosted page's current revision's trust state: "reviewed",
	// or "unreviewed" (verify it before acting on it). Absent for a repo
	// page, which its pull request reviewed.
	Trust runbookcloud.Trust `json:"trust,omitempty"`
}

// runbookResolver returns the pages bound to q, most specific first, and a
// note (to stderr) when some could not be read. It never fails the verb:
// runbooks are context, not the answer. One resolver serves one verb run.
type runbookResolver func(ctx context.Context, errOut io.Writer, q runbook.Query) []obsRunbookDoc

// checkoutRunbooks is the resolver of a verb run in a checkout: q against
// this checkout's repo pages (docs/runbooks/ and the legacy docs/runbook.md),
// then against the project's hosted pages, from the store `forge runbook
// resolve` reads without --cloud-env. Signed out, refused, or on a control
// plane that does not serve runbooks, it answers from the repo pages, with
// one note.
func checkoutRunbooks() runbookResolver {
	hosted := &hostedRunbooks{open: func(ctx context.Context) (runbookcloud.Client, error) {
		c, err := runbookHostedOpen(ctx, "")
		if err == nil {
			c.ProjectID = obsProjectName() // honours `forge obs --project`
		}
		return c, err
	}}
	return func(ctx context.Context, errOut io.Writer, q runbook.Query) []obsRunbookDoc {
		return append(resolveRunbooksIn(projectDirForKCL(), errOut, q), hosted.resolve(ctx, errOut, q)...)
	}
}

// hostedRunbooks is the hosted half of one verb run's resolver. It opens the
// store once; after a read fails (no credential, a refusal, a control plane
// without RunbooksService, a timeout) it stops asking, so a verb resolving
// many queries (`forge obs alerts check`, one per rule) waits at most once.
type hostedRunbooks struct {
	open func(context.Context) (runbookcloud.Client, error)

	opened  bool
	client  runbookcloud.Client
	openErr error
	down    bool
}

// resolve is q's hosted pages, reviewed before unreviewed (the order the
// control plane answers in, kept whatever a server sends), or none, with
// the read verbs' note, when the store cannot be used.
func (h *hostedRunbooks) resolve(ctx context.Context, errOut io.Writer, q runbook.Query) []obsRunbookDoc {
	if h.down || q.Empty() {
		return []obsRunbookDoc{}
	}
	res, state := hostedReadWith(ctx, h.openOnce, func(ctx context.Context, c runbookcloud.Client) ([]runbookcloud.Resolved, error) {
		return c.ResolvePages(ctx, q)
	})
	if !state.Included {
		h.down = true
		writeHostedNote(errOut, state)
		return []obsRunbookDoc{}
	}
	out := make([]obsRunbookDoc, 0, len(res))
	for _, r := range res {
		out = append(out, obsRunbookDoc{Name: r.Page.Name, Description: r.Page.Description, Store: runbook.StoreHosted, On: r.Matched, Trust: r.Page.Trust()})
	}
	slices.SortStableFunc(out, func(a, b obsRunbookDoc) int { return trustRank(a.Trust) - trustRank(b.Trust) })
	return out
}

func (h *hostedRunbooks) openOnce(ctx context.Context) (runbookcloud.Client, error) {
	if !h.opened {
		h.opened = true
		h.client, h.openErr = h.open(ctx)
	}
	return h.client, h.openErr
}

func trustRank(t runbookcloud.Trust) int {
	if t == runbookcloud.TrustReviewed {
		return 0
	}
	return 1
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
	for _, m := range runbook.Resolve(pages, q) {
		out = append(out, obsRunbookDoc{Name: m.Page.Name, Description: m.Page.Description, Store: m.Page.Store, Path: m.Page.Path, On: m.On})
	}
	return out
}

// issueRunbooks are the pages bound to issue in env: by its ID or its
// fingerprint (a page may bind either), or by its service. A page is one
// entry per store: a hosted page may share a repo page's name.
func issueRunbooks(ctx context.Context, resolve runbookResolver, errOut io.Writer, issue obsbackend.Issue, env string) []obsRunbookDoc {
	out := resolve(ctx, errOut, runbook.Query{Issue: issue.ID, Service: issue.Service, Env: env})
	if fp := issue.Fingerprint; fp != "" && !strings.EqualFold(fp, issue.ID) {
		for _, r := range resolve(ctx, io.Discard, runbook.Query{Issue: fp, Env: env}) {
			i := slices.IndexFunc(out, func(o obsRunbookDoc) bool { return o.Name == r.Name && o.Store == r.Store })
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

// runbookWhere is how a text view names where a page is, marking a hosted
// page no member has reviewed.
func runbookWhere(r obsRunbookDoc) string {
	switch {
	case r.Path != "":
		return r.Path
	case r.Store == runbook.StoreHosted && r.Trust != runbookcloud.TrustReviewed:
		return string(r.Store) + " (unreviewed)"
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
