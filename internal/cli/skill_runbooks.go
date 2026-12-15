package cli

// Runbook hits in `forge skill search`: a skill teaches a kind of task, a
// runbook records what one project knows, and an agent searching for
// "postgres connections" should find both (docs/proposals/runbooks.md,
// section 9). They are scored as skills are and labelled as runbooks; `skill
// list` and `skill load` are unchanged.

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/runbookcloud"
	"github.com/reliant-labs/forge/pkg/runbook"
)

// runbookSearchResult is one scored runbook page, as `skill search --json`
// carries it in its runbooks list.
type runbookSearchResult struct {
	// Kind is always "runbook": a search hit's label.
	Kind    string             `json:"kind"`
	Score   int                `json:"score"`
	Runbook runbookSearchEntry `json:"runbook"`
}

// runbookSearchEntry is the page a runbook hit names.
type runbookSearchEntry struct {
	Name        string             `json:"name"`
	Description string             `json:"description"`
	PageKind    runbook.Kind       `json:"page_kind"`
	Store       runbook.Store      `json:"store"`
	Path        string             `json:"path,omitempty"`
	Trust       runbookcloud.Trust `json:"trust,omitempty"`
}

// searchRunbooks scores the project's runbook pages against query: its repo
// pages, and its hosted pages when the hosted store answers (signed in). A
// hosted page is scored on its name and description: the index carries no
// body. Outside a project there are none, and nothing here is an error: a
// skill search never fails for a runbook's sake.
func searchRunbooks(cmd *cobra.Command, query string) []runbookSearchResult {
	words := strings.Fields(strings.ToLower(query))
	if len(words) == 0 {
		return nil
	}
	root, err := findProjectRoot()
	if err != nil || root == "" {
		return nil
	}
	pages, _, err := runbook.LoadRepo(root)
	if err != nil {
		pages = nil
	}
	var out []runbookSearchResult
	for _, p := range pages {
		if score := scoreRunbook(words, p.Name, p.Description, p.Body); score > 0 {
			out = append(out, runbookSearchResult{Kind: "runbook", Score: score, Runbook: runbookSearchEntry{
				Name: p.Name, Description: p.Description, PageKind: p.Kind, Store: p.Store, Path: p.Path,
			}})
		}
	}
	hosted, _ := hostedRead(cmd, func(ctx context.Context, c runbookcloud.Client) ([]runbookcloud.Page, error) {
		return c.ListPages(ctx, runbookcloud.ListOptions{})
	})
	for _, p := range hosted {
		if score := scoreRunbook(words, p.Name, p.Description, ""); score > 0 {
			out = append(out, runbookSearchResult{Kind: "runbook", Score: score, Runbook: runbookSearchEntry{
				Name: p.Name, Description: p.Description, PageKind: p.Kind, Store: runbook.StoreHosted, Trust: p.Trust(),
			}})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if out[i].Runbook.Name != out[j].Runbook.Name {
			return out[i].Runbook.Name < out[j].Runbook.Name
		}
		return out[i].Runbook.Store < out[j].Runbook.Store
	})
	return out
}

// scoreRunbook is searchSkillsIn's scoring for a page: a word in the name
// scores 3, in the description 1, in the body 1.
func scoreRunbook(words []string, name, description, body string) int {
	name, description, body = strings.ToLower(name), strings.ToLower(description), strings.ToLower(body)
	score := 0
	for _, w := range words {
		if strings.Contains(name, w) {
			score += 3
		}
		if strings.Contains(description, w) {
			score++
		}
		if body != "" && strings.Contains(body, w) {
			score++
		}
	}
	return score
}

// writeRunbookSearchText is the runbook hits' human view, after the skills'.
func writeRunbookSearchText(out io.Writer, query string, results []runbookSearchResult) error {
	if len(results) == 0 {
		return nil
	}
	_, _ = fmt.Fprintf(out, "\nRunbook pages matching %q:\n\n", query)
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "SCORE\tNAME\tSTORE\tDESCRIPTION")
	for _, r := range results {
		store := string(r.Runbook.Store)
		if r.Runbook.Trust != "" {
			store += " (" + string(r.Runbook.Trust) + ")"
		}
		_, _ = fmt.Fprintf(w, "%d\t%s\t%s\t%s\n", r.Score, r.Runbook.Name, store, r.Runbook.Description)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "\nRead a page with '%s runbook show <name>'.\n", cmdutil.Name())
	return nil
}
