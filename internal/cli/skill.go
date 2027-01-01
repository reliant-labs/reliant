package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/cliutil"
	pkgskills "github.com/reliant-labs/forge/pkg/skills"
)

// entryPointSkillPath is the skill that orients a reader before they pick
// from the rest — the synthetic "forge" parent (skills/forge/SKILL.md).
// TestSkillListNamesTheEntryPoint pins that it still ships.
const entryPointSkillPath = "forge"

func newSkillCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skill",
		Short: "Manage Forge skills — conventions and playbooks for LLM agents",
	}
	cmd.AddCommand(newSkillListCmd())
	cmd.AddCommand(newSkillLoadCmd())
	cmd.AddCommand(newSkillSearchCmd())
	return cmdutil.StrictGroup(cmd)
}

func newSkillListCmd() *cobra.Command {
	var (
		jsonOut           bool
		includeMigrations bool
		all               bool
		withBodies        bool
	)
	cmd := &cobra.Command{
		Use:   "list [group]",
		Short: "List available skills (forge-shipped, project, and user-global)",
		Args:  cobra.MaximumNArgs(1),
		Long: `List available skills (forge-shipped, project, and user-global).

The default view is GROUPED and fits on one screen: the start-here skills
first, then one row per skill group with its sub-skills collapsed into a
'+N' count. Every collapsed sub-skill is still loadable by its exact path
('forge skill load db/seeding'). Pass --all for the exhaustive flat table, or a
group name ('forge skill list observability') for that group's parent and every
sub-skill, each with its full path and description.

In a directory with no forge.yaml (an existing app, any language), the skills
that declare 'applies: any' come first, as APPLIES TO YOUR REPO: the ones that
work there as it is, led by 'adopt'.

'forge skill search <keyword>' is usually faster than reading either view —
it scores paths, keywords, descriptions and BODIES, so it finds skills whose
title never mentions your term.

One-time migration playbooks (relevance: migration — the skills under
migrations/) are hidden by default; they only matter while crossing a
specific forge version transition. Pass --include-migrations to list
them, or use 'forge project upgrade list' to see the migrations that actually
apply to this project's pinned forge_version.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			skills, err := listSkills()
			if err != nil {
				return err
			}
			if !includeMigrations {
				skills = filterDefaultRelevance(skills)
			}
			if len(args) == 1 {
				if skills = skillsInGroup(skills, args[0]); len(skills) == 0 {
					return cliutil.UserErr(fmt.Sprintf("forge skill list %s", args[0]),
						fmt.Sprintf("no skill or group named %q", args[0]), "",
						"run 'forge skill list' to see the groups, or 'forge skill search <keyword>' to find a skill")
				}
				all = true
			}
			// --json is the sub-agent contract: a flat array of every
			// skill, unchanged by the grouping the human-facing view does.
			if jsonOut && withBodies {
				return writeSkillsWithBodiesJSON(cmd.OutOrStdout(), skills)
			}
			if jsonOut {
				return writeSkillsJSON(cmd.OutOrStdout(), skills)
			}
			root, _ := findProjectRoot()
			return writeSkillListText(cmd.OutOrStdout(), skills, all, root != "")
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Output JSON instead of a tab-separated table")
	cmd.Flags().BoolVar(&all, "all", false, "Print the exhaustive flat table (every sub-skill, full descriptions) instead of the grouped view")
	cmd.Flags().BoolVar(&includeMigrations, "include-migrations", false, "Include one-time migration skills (relevance: migration) in the listing")
	cmd.Flags().BoolVar(&withBodies, "with-bodies", false, "With --json: carry each skill's body, exactly as skill load prints it (one call for a whole catalog)")
	return cmd
}

// writeSkillListText is `skill list`'s human view of skills: grouped, or the
// flat table with all. The hosted MCP skill_list tool renders through it too.
func writeSkillListText(out io.Writer, skills []skillMeta, all, inProject bool) error {
	if !all {
		return writeGroupedSkillsFor(out, skills, inProject)
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "PATH\tSCOPE\tNAME\tDESCRIPTION")
	entryPoint := false
	for _, s := range skills {
		if s.Path == entryPointSkillPath {
			entryPoint = true
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", s.Path, s.Scope, s.Name, s.Description)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	// An alphabetical table has no "read this one first", and the
	// entry-point skill is exactly the one a reader needs before
	// choosing from the other ninety. Name it, when it is here.
	if entryPoint {
		_, _ = fmt.Fprintf(out,
			"\nStart with `%s skill load %s` — it names the commands that print forge's whole surface.\n",
			cmdutil.Name(), entryPointSkillPath)
	}
	return nil
}

// skillsInGroup keeps the skill at group and everything that collapses into it
// in the grouped listing: path children ("observability/query") and name
// siblings ("api-rest" under "api").
func skillsInGroup(skills []skillMeta, group string) []skillMeta {
	group = strings.TrimSuffix(strings.TrimPrefix(group, "forge/"), "/")
	var out []skillMeta
	for _, s := range skills {
		if s.Path == group || strings.HasPrefix(s.Path, group+"/") || strings.HasPrefix(s.Path, group+"-") {
			out = append(out, s)
		}
	}
	return out
}

func newSkillLoadCmd() *cobra.Command {
	var window skillLoadWindow
	cmd := &cobra.Command{
		Use:   "load <name>",
		Short: "Print a skill's content to stdout (resolves user > project > forge)",
		Example: `  forge skill load api --section "Domain sentinels"
  forge skill load contracts --regex 'mock|contract' -i --context 2`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("section") && strings.TrimSpace(window.section) == "" {
				return cliutil.UserErrf(cmd.CommandPath(), "--section needs a non-empty heading")
			}
			if window.pattern == "" && (cmd.Flags().Changed("regex") || cmd.Flags().Changed("context") || cmd.Flags().Changed("ignore-case")) {
				return cliutil.UserErrf(cmd.CommandPath(), "--regex needs a non-empty expression when using --regex, --context, or --ignore-case")
			}
			name := args[0]
			// Allow both "db" and "forge/db"
			name = strings.TrimPrefix(name, "forge/")

			// The SAME renderer harness consumers call (cli.RenderSkill),
			// so what this prints and what a harness injects cannot drift.
			root, _ := findProjectRoot()
			content, err := RenderSkillContentAt(root, name, SkillAudienceAll, Name())
			if err != nil {
				return cliutil.UserErr(fmt.Sprintf("forge skill load %s", name),
					fmt.Sprintf("skill %q not found", name),
					"",
					"run 'forge skill list' to see available skills, or 'forge skill search <keyword>' to find one")
			}

			content, err = window.selectFromSkill(content)
			if err != nil {
				return cliutil.UserErrf(cmd.CommandPath(), "%v", err)
			}
			_, err = cmd.OutOrStdout().Write(content)
			return err
		},
	}
	cmd.Flags().StringVar(&window.section, "section", "", "print one Markdown heading and its content (exact or unique partial heading)")
	cmd.Flags().StringVar(&window.pattern, "regex", "", "print only matching lines, numbered; may be combined with --section")
	cmd.Flags().BoolVarP(&window.ignoreCase, "ignore-case", "i", false, "match --regex case-insensitively")
	cmd.Flags().IntVar(&window.contextLines, "context", 0, "print this many lines of context on each side of a --regex match")
	return cmd
}

// newSkillSearchCmd implements `forge skill search "<query>"`. The scoring
// began as a port of reliant's skill tool (path/name = 3, description = 1,
// body = 1, summed across query words); searchSkillsIn adds keywords, stop
// words and the migration-note demotion on top.
func newSkillSearchCmd() *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "search <query>",
		Short: "Search skills, and the project's runbook pages, by keyword (path/name/keywords=3, desc/body=1)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			query := args[0]
			results, err := searchSkills(query)
			if err != nil {
				return err
			}
			runbooks := searchRunbooks(cmd, query)
			if jsonOut {
				return writeSearchJSON(cmd.OutOrStdout(), query, results, runbooks)
			}
			if err := writeSkillSearchText(cmd.OutOrStdout(), query, results); err != nil {
				return err
			}
			return writeRunbookSearchText(cmd.OutOrStdout(), query, runbooks)
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Output JSON instead of a tab-separated table")
	return cmd
}

// skillSearchResult is one scored skill.
type skillSearchResult struct {
	Skill skillMeta `json:"-"`
	Score int       `json:"score"`
	// demoted ranks a migration note after every live skill
	// (searchSkillsIn); it never changes Score.
	demoted bool
}

// searchSkills runs the reliant-ported word-scoring algorithm across all
// skills (forge + project + user). Returns results with score > 0, sorted
// by score desc then path asc.
//
// Migration skills (relevance: migration) ARE searchable: a keyword query
// is an explicit, intent-carrying request — the opposite of the passive
// listing pollution the default-relevance filter exists to prevent.
func searchSkills(query string) ([]skillSearchResult, error) {
	skills, err := listSkills()
	if err != nil {
		return nil, err
	}
	return searchSkillsIn(skills, query), nil
}

// writeSkillSearchText is `skill search`'s human view of results.
func writeSkillSearchText(out io.Writer, query string, results []skillSearchResult) error {
	if len(results) == 0 {
		_, _ = fmt.Fprintf(out, "No skills found matching query: %s\n", query)
		return nil
	}
	_, _ = fmt.Fprintf(out, "Skills matching %q:\n\n", query)
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "SCORE\tPATH\tSCOPE\tDESCRIPTION")
	for _, r := range results {
		_, _ = fmt.Fprintf(w, "%d\t%s\t%s\t%s\n", r.Score, r.Skill.Path, r.Skill.Scope, r.Skill.Description)
	}
	return w.Flush()
}

// searchSkillsIn scores skills against query (searchSkills over a given set)
// with skills.Search, forge's public scorer, so a host that ranks skills with
// it (reliant's skill tool) ranks them exactly as this command does. Its doc
// holds the rules: path/name/keywords 3, description 1, body 1, stop words
// dropped, migration notes ranked last unless the query asks about an upgrade.
func searchSkillsIn(skills []skillMeta, query string) []skillSearchResult {
	var live []skillMeta
	var entries []pkgskills.SearchEntry
	for _, s := range skills {
		if s.AliasOf != "" {
			continue // a former name: the skill it names is scored under its own path
		}
		body := skillSearchBody(s) // cached for shipped skills; empty on a read error
		live = append(live, s)
		entries = append(entries, pkgskills.SearchEntry{
			Path:        s.Path,
			Name:        s.Name,
			Description: s.Description,
			Keywords:    s.Keywords,
			Body:        body,
			Relevance:   string(s.Relevance),
		})
	}
	hits := pkgskills.Search(entries, query)
	if len(hits) == 0 {
		return nil
	}
	results := make([]skillSearchResult, 0, len(hits))
	for _, h := range hits {
		results = append(results, skillSearchResult{Skill: live[h.Index], Score: h.Score, demoted: h.Demoted})
	}
	return results
}

// skillSearchStopWords are dropped from a search query: words that carry no
// topic and, matched as substrings, hit nearly every skill.
var skillSearchStopWords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true, "as": true, "at": true, "be": true,
	"by": true, "can": true, "did": true, "do": true, "does": true, "for": true, "from": true,
	"how": true, "i": true, "if": true, "in": true, "is": true, "it": true, "me": true,
	"my": true, "of": true, "on": true, "or": true, "our": true, "should": true, "the": true,
	"this": true, "to": true, "use": true, "we": true, "what": true, "when": true, "where": true,
	"which": true, "why": true, "with": true, "you": true, "your": true,
}

// skillQueryWords is the lower-cased query split into words, stop words
// dropped unless nothing else is left.
func skillQueryWords(query string) []string {
	all := strings.Fields(strings.ToLower(query))
	var words []string
	for _, w := range all {
		if !skillSearchStopWords[w] {
			words = append(words, w)
		}
	}
	if len(words) == 0 {
		return all
	}
	return words
}

// skillSearchBody is a skill's body lower-cased for search, "" when it
// cannot be read. A forge-shipped body is the binary's own embedded file and
// cannot change during a process, so it is lower-cased once: a search reads
// every skill's body, and a process that searches more than once (the hosted
// MCP server, a test of many queries) paid that each time.
func skillSearchBody(s skillMeta) string {
	if s.Scope == SkillScopeForge {
		if v, ok := shippedSearchBodies.Load(s.Path); ok {
			return v.(string)
		}
	}
	body, err := s.Body()
	if err != nil || len(body) == 0 {
		return ""
	}
	lower := strings.ToLower(string(body))
	if s.Scope == SkillScopeForge {
		shippedSearchBodies.Store(s.Path, lower)
	}
	return lower
}

var shippedSearchBodies sync.Map // forge-shipped skill path -> lower-cased body

// listSkills returns all available skills (forge-shipped + project + user),
// sorted alphabetically by path. The project root is discovered by walking
// upward from the cwd; see [listSkillsAt] for explicit-root callers.
func listSkills() ([]skillMeta, error) {
	root, _ := findProjectRoot()
	return listSkillsAt(root)
}

// findProjectRoot forwards to cmdutil.FindProjectRoot — the shared home so the
// dir-nested command groups (backlog, ...) reach it without importing
// internal/cli. The forwarder keeps the unexported name working for the flat
// command files in this package (api, friction, skill, upgrade_migrations)
// without rewriting their call sites.
func findProjectRoot() (string, error) { return cmdutil.FindProjectRoot() }

// jsonSkill is the JSON shape emitted by `skill list --json` and inside
// `skill search --json`. Keep field tags stable — sub-agents parse this.
type jsonSkill struct {
	Path        string         `json:"path"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Scope       SkillScope     `json:"scope"`
	Emit        SkillEmit      `json:"emit,omitempty"`
	Relevance   SkillRelevance `json:"relevance,omitempty"`
	Applies     SkillApplies   `json:"applies,omitempty"`
	// AliasOf: Path is a renamed skill's former name, and this is its
	// current path. Loading Path still works.
	AliasOf string `json:"alias_of,omitempty"`
	// Keywords: the frontmatter `keywords:` search phrases, when declared.
	Keywords []string `json:"keywords,omitempty"`
}

func toJSONSkill(s skillMeta) jsonSkill {
	return jsonSkill{Path: s.Path, Name: s.Name, Description: s.Description, Scope: s.Scope, Emit: s.Emit, Relevance: s.Relevance, Applies: s.Applies, AliasOf: s.AliasOf, Keywords: s.Keywords}
}

func writeSkillsJSON(w interface{ Write([]byte) (int, error) }, skills []skillMeta) error {
	out := make([]jsonSkill, 0, len(skills))
	for _, s := range skills {
		out = append(out, toJSONSkill(s))
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// writeSearchJSON is `skill search --json`: results stays skills only (each
// labelled kind "skill"), and runbooks holds the runbook pages (kind
// "runbook") beside them, so a reader of results is unchanged.
func writeSearchJSON(w interface{ Write([]byte) (int, error) }, query string, results []skillSearchResult, runbooks []runbookSearchResult) error {
	type jsonResult struct {
		Kind  string    `json:"kind"`
		Score int       `json:"score"`
		Skill jsonSkill `json:"skill"`
	}
	out := struct {
		Query    string                `json:"query"`
		Results  []jsonResult          `json:"results"`
		Runbooks []runbookSearchResult `json:"runbooks"`
	}{Query: query, Results: make([]jsonResult, 0, len(results)), Runbooks: runbooks}
	if out.Runbooks == nil {
		out.Runbooks = []runbookSearchResult{}
	}
	for _, r := range results {
		out.Results = append(out.Results, jsonResult{Kind: "skill", Score: r.Score, Skill: toJSONSkill(r.Skill)})
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// writeSkillsWithBodiesJSON is writeSkillsJSON with each skill's body, as
// `skill load <path>` prints it: the same renderer, project root and command
// name. A host that mirrors a forge's whole catalog (reliant reading the
// project's pinned forge) reads it in one call rather than one per skill.
func writeSkillsWithBodiesJSON(w interface{ Write([]byte) (int, error) }, skills []skillMeta) error {
	type withBody struct {
		jsonSkill
		Body string `json:"body"`
	}
	root, _ := findProjectRoot()
	out := make([]withBody, 0, len(skills))
	for _, s := range skills {
		body, err := RenderSkillContentAt(root, s.Path, SkillAudienceAll, Name())
		if err != nil {
			return fmt.Errorf("render skill %q: %w", s.Path, err)
		}
		out = append(out, withBody{jsonSkill: toJSONSkill(s), Body: string(body)})
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
