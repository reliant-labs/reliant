package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/cliutil"
	"github.com/reliant-labs/forge/internal/runbookcloud"
	"github.com/reliant-labs/forge/internal/runbookgen"
	"github.com/reliant-labs/forge/pkg/runbook"
)

// `forge runbook` reads a project's runbook pages: what to do when something
// goes wrong, bound to the alerts, services and issues it applies to. The
// page format and the binding query are pkg/runbook; the design is
// docs/proposals/runbooks.md. The repo store (docs/runbooks/ and the legacy
// docs/runbook.md) needs no account; each
// page and match carries its store. Signed in, the read verbs also merge the
// project's hosted pages (runbook_hosted.go), each with its trust state, and
// the write verbs edit them.
//
// The --json documents are a contract (semver at major 1): fields are only
// ever added.
func newRunbookCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "runbook",
		Short: "Read the project's runbook pages: what to do when an alert fires or a service fails",
		Long: `Read the project's runbook pages: markdown pages with YAML frontmatter that
say what to do when something goes wrong, each bound to the alerts, services
and issues it applies to.

Pages live in docs/runbooks/ (one file per page). forge generate writes a
default set there: alerts/<id>_gen.md per built-in alert, services/<name>_gen.md
per service and frontend, dependencies/<name>_gen.md per dependency. A project's
older docs/runbook.md is read as one unbound page named "runbook"; 'runbook adopt'
splits it into pages.

Hosted pages live on the control plane: members and agents write them without
a pull request ('runbook new', 'runbook edit'), each revision unreviewed until
a member holding runbooks:review reviews it. Signed in, list, index, show and
resolve include them, with their trust state; signed out, or when the control
plane refuses, they read the repo pages and say so in one line.

How to write and bind a page: 'forge skill load observability/runbooks'.`,
	}
	cmd.AddCommand(newRunbookAdoptCmd())
	cmd.AddCommand(newRunbookLintCmd())
	for _, sub := range []*cobra.Command{
		newRunbookListCmd(), newRunbookIndexCmd(), newRunbookShowCmd(), newRunbookResolveCmd(),
		newRunbookNewCmd(), newRunbookEditCmd(), newRunbookReviewCmd(), newRunbookRevertCmd(), newRunbookLogCmd(), newRunbookExportCmd(),
		newRunbookPromoteCmd(),
	} {
		// Every verb that reaches the hosted store names its control plane.
		sub.Flags().String("cloud-env", "", "Env whose declared control plane holds the hosted pages (default: Reliant cloud)")
		cmd.AddCommand(sub)
	}
	return cmdutil.StrictGroup(cmd)
}

// runbookRoot is the project the runbook verbs read: the nearest forge.yaml,
// or the working directory (-C) for a repo that is not a forge project.
func runbookRoot() (string, error) {
	if root, err := cmdutil.FindProjectRoot(); err != nil || root != "" {
		return root, err
	}
	return cmdutil.ResolutionRoot()
}

// loadRunbooks reads the project's pages.
func loadRunbooks() (string, []runbook.Page, []runbook.Problem, error) {
	root, err := runbookRoot()
	if err != nil {
		return "", nil, nil, err
	}
	pages, problems, err := runbook.LoadRepo(root)
	if problems == nil {
		problems = []runbook.Problem{}
	}
	return root, pages, problems, err
}

// runbookSummary is a page without its body, as the list documents carry it.
type runbookSummary struct {
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Kind        runbook.Kind  `json:"kind"`
	Binds       runbook.Binds `json:"binds"`
	Links       []string      `json:"links"`
	Store       runbook.Store `json:"store"`
	Path        string        `json:"path,omitempty"`
	Generated   bool          `json:"generated"`
	Legacy      bool          `json:"legacy,omitempty"`
	// Trust and Revision are a hosted page's: its current revision's trust
	// state, and that revision's provenance (author, sources, content hash).
	Trust    runbookcloud.Trust     `json:"trust,omitempty"`
	Revision *runbookcloud.Revision `json:"revision,omitempty"`
}

func summarize(p runbook.Page) runbookSummary {
	links := p.AllLinks()
	if links == nil {
		links = []string{}
	}
	return runbookSummary{Name: p.Name, Description: p.Description, Kind: p.Kind, Binds: p.Binds, Links: links,
		Store: p.Store, Path: p.Path, Generated: p.Generated, Legacy: p.Legacy}
}

func summaries(pages []runbook.Page) []runbookSummary {
	out := make([]runbookSummary, 0, len(pages))
	for _, p := range pages {
		out = append(out, summarize(p))
	}
	return out
}

func writeRunbookJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// writeRunbookProblems names the files that could not be indexed, on stderr
// beside a human view.
func writeRunbookProblems(w io.Writer, problems []runbook.Problem) {
	for _, p := range problems {
		_, _ = fmt.Fprintf(w, "warning: %s: %s\n", p.Path, p.Message)
	}
}

// bindsText is a page's bindings on one line ("alerts=error-rate envs=prod").
func bindsText(b runbook.Binds) string {
	var parts []string
	for _, kv := range []struct {
		key  string
		vals []string
	}{{"alerts", b.Alerts}, {"services", b.Services}, {"issues", b.Issues}, {"envs", b.Envs}} {
		if len(kv.vals) > 0 {
			parts = append(parts, kv.key+"="+strings.Join(kv.vals, ","))
		}
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " ")
}

// storeText is a page's store as the human views print it: "repo", or
// "hosted (unreviewed)".
func storeText(s runbookSummary) string {
	if s.Store == runbook.StoreHosted {
		return fmt.Sprintf("%s (%s)", s.Store, s.Trust)
	}
	return string(s.Store)
}

// mergedSummaries is the repo pages and, when the hosted store answers, the
// hosted ones, in index order.
func mergedSummaries(cmd *cobra.Command, repo []runbook.Page, kind runbook.Kind) ([]runbookSummary, hostedState) {
	out := summaries(repo)
	hosted, state := hostedRead(cmd, func(ctx context.Context, c runbookcloud.Client) ([]runbookcloud.Page, error) {
		return c.ListPages(ctx, runbookcloud.ListOptions{Kind: kind})
	})
	for _, p := range hosted {
		out = append(out, summarizeHosted(p))
	}
	sortSummaries(out)
	return out, state
}

func newRunbookListCmd() *cobra.Command {
	var (
		jsonOut bool
		kind    string
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the project's runbook pages, one per line",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if kind != "" && !runbook.Kind(kind).Valid() {
				return cliutil.UserErr(cmdutil.Name()+" runbook list", fmt.Sprintf("--kind %q is not a page kind", kind), "",
					"use one of: alert, service, dependency, page")
			}
			_, pages, problems, err := loadRunbooks()
			if err != nil {
				return err
			}
			if kind != "" {
				var kept []runbook.Page
				for _, p := range pages {
					if p.Kind == runbook.Kind(kind) {
						kept = append(kept, p)
					}
				}
				pages = kept
			}
			all, hosted := mergedSummaries(cmd, pages, runbook.Kind(kind))
			if jsonOut {
				return writeRunbookJSON(cmd.OutOrStdout(), struct {
					Pages    []runbookSummary  `json:"pages"`
					Problems []runbook.Problem `json:"problems"`
					Hosted   hostedState       `json:"hosted"`
				}{all, problems, hosted})
			}
			writeRunbookProblems(cmd.ErrOrStderr(), problems)
			writeHostedNote(cmd.ErrOrStderr(), hosted)
			if len(all) == 0 {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "No runbook pages in %s/. forge generate writes the default set for a project with observability on.\n", runbook.Dir)
				return nil
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "NAME\tKIND\tSTORE\tPATH\tBINDS")
			for _, p := range all {
				path := p.Path
				if path == "" {
					path = "-"
				}
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", p.Name, p.Kind, storeText(p), path, bindsText(p.Binds))
			}
			return w.Flush()
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Output JSON: {pages, problems, hosted}")
	cmd.Flags().StringVar(&kind, "kind", "", "Only pages of this kind: alert, service, dependency or page")
	return cmd
}

func newRunbookIndexCmd() *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "index",
		Short: "Print the runbook index: every page by kind, with its description and bindings",
		Long: `Print the runbook index: every page grouped by kind, with its one-line
description and its bindings. It is what to read first, to decide which page to
open. The index is computed from the pages each time; it is never a file.
Hosted pages are marked with their trust state.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, pages, problems, err := loadRunbooks()
			if err != nil {
				return err
			}
			all, hosted := mergedSummaries(cmd, pages, "")
			type group struct {
				Kind  runbook.Kind     `json:"kind"`
				Pages []runbookSummary `json:"pages"`
			}
			groups := []group{}
			for _, k := range runbook.Kinds() {
				g := group{Kind: k, Pages: []runbookSummary{}}
				for _, p := range all {
					if p.Kind == k {
						g.Pages = append(g.Pages, p)
					}
				}
				if len(g.Pages) > 0 {
					groups = append(groups, g)
				}
			}
			if jsonOut {
				return writeRunbookJSON(cmd.OutOrStdout(), struct {
					Groups   []group           `json:"groups"`
					Problems []runbook.Problem `json:"problems"`
					Hosted   hostedState       `json:"hosted"`
				}{groups, problems, hosted})
			}
			writeRunbookProblems(cmd.ErrOrStderr(), problems)
			writeHostedNote(cmd.ErrOrStderr(), hosted)
			out := cmd.OutOrStdout()
			if len(groups) == 0 {
				_, _ = fmt.Fprintf(out, "No runbook pages in %s/.\n", runbook.Dir)
				return nil
			}
			titles := map[runbook.Kind]string{runbook.KindAlert: "Alerts", runbook.KindService: "Services", runbook.KindDependency: "Dependencies", runbook.KindPage: "Pages"}
			for i, g := range groups {
				if i > 0 {
					_, _ = fmt.Fprintln(out)
				}
				_, _ = fmt.Fprintf(out, "## %s\n\n", titles[g.Kind])
				for _, p := range g.Pages {
					_, _ = fmt.Fprintf(out, "- %s — %s", p.Name, p.Description)
					if b := bindsText(p.Binds); b != "-" {
						_, _ = fmt.Fprintf(out, " [%s]", b)
					}
					if p.Store == runbook.StoreHosted {
						_, _ = fmt.Fprintf(out, " (%s)", storeText(p))
					}
					_, _ = fmt.Fprintln(out)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Output JSON: {groups: [{kind, pages}], problems, hosted}")
	return cmd
}

func newRunbookShowCmd() *cobra.Command {
	var (
		jsonOut         bool
		store, revision string
	)
	cmd := &cobra.Command{
		Use:   "show <name>",
		Short: "Print one runbook page",
		Long: `Print one runbook page, as its file says, frontmatter included.

A repo page and a hosted page may share a name; both are pages. The repo page
is shown unless --store hosted says otherwise, or there is none. A hosted page
prints its trust state and provenance on stderr, so stdout stays the file:
'show <name> --store hosted > page.md' is a page to edit.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.TrimSuffix(strings.TrimSpace(args[0]), ".md")
			ctxName := cmdutil.Name() + " runbook show " + args[0]
			switch runbook.Store(store) {
			case "", runbook.StoreRepo, runbook.StoreHosted:
			default:
				return cliutil.UserErr(ctxName, fmt.Sprintf("--store %q is not a store", store), "", "use repo or hosted")
			}
			if revision != "" {
				store = string(runbook.StoreHosted)
			}
			root, pages, _, err := loadRunbooks()
			if err != nil {
				return err
			}
			repoPage, inRepo := runbook.Find(pages, name)
			var (
				hostedPage runbookcloud.Page
				inHosted   bool
				hosted     hostedState
			)
			hostedPage, hosted = hostedRead(cmd, func(ctx context.Context, c runbookcloud.Client) (runbookcloud.Page, error) {
				p, err := c.GetPage(ctx, name, revision)
				if runbookcloud.IsNotFound(err) {
					return runbookcloud.Page{}, nil
				}
				return p, err
			})
			inHosted = hostedPage.Name != ""
			useHosted := inHosted && (store == string(runbook.StoreHosted) || (store == "" && !inRepo))
			if !useHosted && (store == string(runbook.StoreHosted) || !inRepo) {
				fix := "run '" + cmdutil.Name() + " runbook list' for the page names"
				if !hosted.Included {
					fix += " (" + hosted.Note + ")"
				}
				what := fmt.Sprintf("no runbook page named %q", name)
				if store == string(runbook.StoreHosted) {
					what = fmt.Sprintf("no hosted runbook page named %q", name)
					if revision != "" {
						what = fmt.Sprintf("no hosted runbook page %q with revision %s", name, revision)
					}
				}
				return cliutil.UserErr(ctxName, what, "", fix)
			}
			var others []runbook.Store
			if useHosted && inRepo {
				others = append(others, runbook.StoreRepo)
			}
			if !useHosted && inHosted {
				others = append(others, runbook.StoreHosted)
			}
			if jsonOut {
				var doc runbookPageDoc
				if useHosted {
					rp := hostedPage.RunbookPage()
					doc = runbookPageDoc{runbookSummary: summarizeHosted(hostedPage), Body: rp.Body}
					doc.Revision = &hostedPage.Revision
				} else {
					doc = runbookPageDoc{runbookSummary: summarize(repoPage), Body: repoPage.Body}
				}
				if others == nil {
					others = []runbook.Store{}
				}
				return writeRunbookJSON(cmd.OutOrStdout(), struct {
					Page        runbookPageDoc  `json:"page"`
					OtherStores []runbook.Store `json:"other_stores"`
					Hosted      hostedState     `json:"hosted"`
				}{doc, others, hosted})
			}
			writeHostedNote(cmd.ErrOrStderr(), hosted)
			for _, o := range others {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "note: a %s page is also named %s (--store %s)\n", o, name, o)
			}
			if useHosted {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "%s\n", trustLine(name, hostedPage.Revision))
				_, err := io.WriteString(cmd.OutOrStdout(), hostedPage.Revision.Content)
				return err
			}
			// A repo page prints as the file says, frontmatter included.
			if repoPage.Path != "" {
				content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(repoPage.Path)))
				if err != nil {
					return err
				}
				_, err = cmd.OutOrStdout().Write(content)
				return err
			}
			content, err := runbook.Marshal(repoPage)
			if err != nil {
				return err
			}
			_, err = cmd.OutOrStdout().Write(content)
			return err
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Output JSON: {page, other_stores, hosted}; a hosted page carries its revision (author, sources, content hash, trust)")
	cmd.Flags().StringVar(&store, "store", "", "Which store's page to show when both have one: repo or hosted")
	cmd.Flags().StringVar(&revision, "revision", "", "An earlier revision of a hosted page")
	return cmd
}

// runbookPageDoc is one page with its body.
type runbookPageDoc struct {
	runbookSummary
	Body string `json:"body"`
}

// runbookMatch is one resolved page.
type runbookMatch struct {
	runbookSummary
	On []string `json:"on"`
	// Body is a hosted page's body: resolve carries it so an agent reads the
	// page, with its trust state, without a second call. A repo page's is on
	// disk ('runbook show').
	Body string `json:"body,omitempty"`
}

// mergeMatches orders a resolve's repo and hosted matches together: those
// matching more of the query first, then by how far each is vouched for
// (storeOrder), a team's own page before a generated one, then kind and name.
func mergeMatches(repo []runbook.Match, hosted []runbookcloud.Resolved) []runbookMatch {
	out := make([]runbookMatch, 0, len(repo)+len(hosted))
	for _, m := range repo {
		out = append(out, runbookMatch{runbookSummary: summarize(m.Page), On: m.On})
	}
	for _, r := range hosted {
		out = append(out, runbookMatch{runbookSummary: summarizeHosted(r.Page), On: r.Matched, Body: r.Page.RunbookPage().Body})
	}
	slices.SortStableFunc(out, func(a, b runbookMatch) int {
		if d := len(b.On) - len(a.On); d != 0 {
			return d
		}
		if d := storeOrder(a.runbookSummary) - storeOrder(b.runbookSummary); d != 0 {
			return d
		}
		if a.Generated != b.Generated {
			if a.Generated {
				return 1
			}
			return -1
		}
		if d := runbookKindRank(a.Kind) - runbookKindRank(b.Kind); d != 0 {
			return d
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

func newRunbookResolveCmd() *cobra.Command {
	var (
		jsonOut bool
		q       runbook.Query
	)
	cmd := &cobra.Command{
		Use:   "resolve",
		Short: "List the runbook pages bound to an alert, a service or an issue",
		Long: `List the runbook pages bound to an alert, a service or an issue, most specific
first: pages matching more of the query, then repo pages and reviewed hosted
pages before unreviewed ones, then a team's own page before a generated one.
--env narrows the result to pages that apply in that env; on its own it selects
nothing.

  forge runbook resolve --alert error-rate --service orders --env prod

--alert takes a rule ID (error-rate) or a rule name (ServiceErrorRateHigh);
--issue an issue ID or fingerprint, or (for repo pages) a prefix of at least 6
characters. Nothing bound is not an error: the result is empty. An unreviewed
hosted page may be wrong: verify it before acting on it.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if q.Empty() {
				return cliutil.UserErr(cmdutil.Name()+" runbook resolve", "nothing to resolve", "",
					"pass at least one of --alert, --service or --issue")
			}
			_, pages, problems, err := loadRunbooks()
			if err != nil {
				return err
			}
			hostedRes, hosted := hostedRead(cmd, func(ctx context.Context, c runbookcloud.Client) ([]runbookcloud.Resolved, error) {
				return c.ResolvePages(ctx, q)
			})
			matches := mergeMatches(runbook.Resolve(pages, q), hostedRes)
			if jsonOut {
				return writeRunbookJSON(cmd.OutOrStdout(), struct {
					Query    runbook.Query     `json:"query"`
					Matches  []runbookMatch    `json:"matches"`
					Problems []runbook.Problem `json:"problems"`
					Hosted   hostedState       `json:"hosted"`
				}{q, matches, problems, hosted})
			}
			writeRunbookProblems(cmd.ErrOrStderr(), problems)
			writeHostedNote(cmd.ErrOrStderr(), hosted)
			out := cmd.OutOrStdout()
			if len(matches) == 0 {
				_, _ = fmt.Fprintln(out, "No runbook page is bound to that.")
				return nil
			}
			w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(w, "NAME\tON\tSTORE\tPATH\tDESCRIPTION")
			for _, m := range matches {
				path := m.Path
				if path == "" {
					path = "-"
				}
				_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", m.Name, strings.Join(m.On, ","), storeText(m.runbookSummary), path, m.Description)
			}
			if err := w.Flush(); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "\nRead one with '%s runbook show <name>'.\n", cmdutil.Name())
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Output JSON: {query, matches, problems, hosted}")
	cmd.Flags().StringVar(&q.Alert, "alert", "", "An alert rule ID or name")
	cmd.Flags().StringVar(&q.Service, "service", "", "A service.name, or a frontend's name")
	cmd.Flags().StringVar(&q.Issue, "issue", "", "An issue ID or fingerprint (or a prefix of 6+ characters)")
	cmd.Flags().StringVar(&q.Env, "env", "", "Only pages that apply in this env")
	return cmd
}

func newRunbookAdoptCmd() *cobra.Command {
	var jsonOut, dryRun bool
	cmd := &cobra.Command{
		Use:   "adopt",
		Short: "Split the project's docs/runbook.md into pages under docs/runbooks/",
		Long: `Split the project's docs/runbook.md into pages under docs/runbooks/.

Each "##" section becomes a page; a "###" section about built-in alerts becomes
an alert page bound to them, alerts/<id>-notes, beside the generated
alerts/<id> page. A section still word for word what forge scaffolded is left
out: the generated pages say it, and stay current. adopt never overwrites a
file and never changes or deletes docs/runbook.md: review the new pages, then
delete it yourself.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			root, err := runbookRoot()
			if err != nil {
				return err
			}
			project := filepath.Base(root)
			if cfg, err := loadProjectConfigFrom(filepath.Join(root, "forge.yaml")); err == nil && cfg.Name != "" {
				project = cfg.Name
			}
			res, err := runbookgen.Adopt(root, project, dryRun)
			if errors.Is(err, runbookgen.ErrNoLegacyRunbook) {
				return cliutil.UserErr(cmdutil.Name()+" runbook adopt", "this project has no "+runbook.LegacyFile, "",
					"nothing to adopt: its runbook pages are in "+runbook.Dir+"/ ('"+cmdutil.Name()+" runbook list')")
			}
			if err != nil {
				return err
			}
			if jsonOut {
				return writeRunbookJSON(cmd.OutOrStdout(), res)
			}
			out := cmd.OutOrStdout()
			verb := "Wrote"
			if dryRun {
				verb = "Would write"
			}
			for _, p := range res.Written {
				_, _ = fmt.Fprintf(out, "%s %s (%s)\n", verb, p.Path, p.Kind)
			}
			for _, s := range res.Skipped {
				_, _ = fmt.Fprintf(out, "Skipped %q: %s\n", s.Section, s.Reason)
			}
			if len(res.Written) == 0 {
				_, _ = fmt.Fprintf(out, "Nothing to adopt from %s.\n", res.Source)
				return nil
			}
			if !dryRun {
				_, _ = fmt.Fprintf(out, "\n%s is unchanged. Review the new pages, then delete it when you are done with it.\n", res.Source)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Output JSON: {source, written, skipped, dry_run}")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Print what would be written, and write nothing")
	return cmd
}
