package cli

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/internal/releasetimeline"
	"github.com/reliant-labs/forge/pkg/release"
)

// releasesListDoc is the `list --json` document.
type releasesListDoc struct {
	obsout.Head
	Env     string `json:"env"`
	Backend string `json:"backend"`
	// Ledger says WHICH ledger answered: a directory, or a control plane URL.
	Ledger string    `json:"ledger"`
	Since  time.Time `json:"since,omitempty"`
	// Entries are newest first.
	Entries []releasetimeline.Entry `json:"entries"`
	obsout.Page
	// Warnings are reads that failed softly (the activity stream, say): the
	// timeline is still true, but incomplete in the way they name.
	Warnings  []string `json:"warnings,omitempty"`
	Suggested []string `json:"suggested,omitempty"`
}

// entryFields are the selectable paths of one timeline row. Declared once so
// list and at agree on them.
var entryFields = []string{
	"kind", "env", "version", "at", "promotion_id", "bundle_id", "live", "direction",
	"previous_version", "previous_bundle_id", "from_env", "actor", "via", "run_url",
	"note", "targets", "superseded_in_flight",
	"commit_range", "commit_range.from_release", "commit_range.to_release",
	"commit_range.from_commit", "commit_range.to_commit", "commit_range.reverts",
	"commit_range.total", "commit_range.truncated",
	"rollout", "rollout.status", "rollout.duration_s", "rollout.finished_at", "rollout.reason", "rollout.cluster",
	"gates", "gates.name", "gates.status", "gates.phase", "gates.summary", "gates.url",
	"gate_verdict", "health", "health.verdict", "health.detail",
	"component_versions", "component_versions.*",
}

func prefixed(prefix string, fields []string) []string {
	out := make([]string, len(fields))
	for i, f := range fields {
		out[i] = prefix + f
	}
	return out
}

var releasesListSchema = obsout.Schema{
	Name: schemaReleasesList,
	Fields: append([]string{
		"env", "backend", "ledger", "since", "entries", "warnings", "suggested",
		// list's own: show always reads the verdict, at never does.
		"entries.health_lookup",
	}, prefixed("entries.", entryFields)...),
}

// maxHealthLookups bounds what one list asks for. Each verdict is one
// GetReleaseHealth, which the control plane answers with many telemetry
// queries, on the hourly read limit the organization's alert rules share.
const maxHealthLookups = 5

func newEnvReleasesListCmd(deps releasesDeps) *cobra.Command {
	var (
		flags  obsout.Flags
		since  string
		health bool
	)
	cmd := &cobra.Command{
		Use:   "list <env>",
		Short: "The release timeline of an environment, newest first",
		Args:  cobra.ExactArgs(1),
		Long: `List an environment's timeline: promotions (BEHIND marks a rollback), failed and
timed-out deploys, with version, time, who/via, commit range, rollout duration
and gate verdicts.

Health verdicts are read for the newest 5 promotions by default. Each costs
many telemetry queries, on an hourly limit the organization's alert rules share.
Use --health=false for inexpensive polling, even when selecting health fields.
A promotion's
health_lookup says whether its verdict was read, not_read or failed, and the
table says "not read" or "lookup failed": neither means healthy.

--since bounds the window (default 7d): a duration (7d, 36h) or a time
(RFC 3339 or a date). --limit caps the rows; a truncated list says so.

Exit 0 the timeline was read (an empty one is a read), 2 it could not be.

` + releasesListSchema.Help(),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			fields, err := flags.Parsed(releasesListSchema)
			if err != nil {
				return usagef("%v", err)
			}
			doc, err := runReleasesList(cmd.Context(), deps, args[0], since, flags.Limit, health)
			if err != nil {
				return failJSON(cmd, flags, releasesListSchema, err,
					releasesCmd("env", "status", args[0]))
			}
			writeWarnings(cmd.ErrOrStderr(), doc.Warnings)
			if ok, err := flags.Emit(cmd.OutOrStdout(), releasesListSchema, doc, fields); ok || err != nil {
				return err
			}
			renderReleasesList(cmd.OutOrStdout(), doc)
			return nil
		},
	}
	flags.Register(cmd.Flags(), defaultReleasesLimit)
	cmd.Flags().StringVar(&since, "since", "", "window start: a duration ago (7d, 36h) or a time (default 7d)")
	cmd.Flags().BoolVar(&health, "health", true, fmt.Sprintf("read the health verdicts of the newest %d promotions from the control plane (use --health=false for inexpensive polling)", maxHealthLookups))
	return cmd
}

func runReleasesList(ctx context.Context, deps releasesDeps, env, sinceFlag string, limit int, health bool) (releasesListDoc, error) {
	if limit < 0 || limit > maxReleasesLimit {
		return releasesListDoc{}, usagef("--limit must be between 1 and %d, got %d", maxReleasesLimit, limit)
	}
	now := deps.now()
	since, err := parseSince(sinceFlag, now)
	if err != nil {
		return releasesListDoc{}, usagef("--since: %v", err)
	}
	if since.IsZero() {
		since = now.Add(-defaultReleasesSince).UTC()
	}
	b, err := deps.open(ctx, env)
	if err != nil {
		return releasesListDoc{}, err
	}
	data, err := b.Source.Load(ctx, env, since)
	if err != nil {
		return releasesListDoc{}, releasesError("read the release timeline of "+env, err)
	}
	tl := releasetimeline.Assemble(data, since, limit)
	attachHealth(ctx, b, env, health, &tl, &data)

	doc := releasesListDoc{
		Env: env, Backend: b.Name, Ledger: b.Ledger, Since: since,
		Entries: tl.Entries, Warnings: data.Warnings,
	}
	if doc.Entries == nil {
		doc.Entries = []releasetimeline.Entry{}
	}
	doc.Page = obsout.Page{Truncated: tl.Truncated}
	doc.Suggested = suggestFromList(env, doc, since)
	doc.Stamp(schemaReleasesList, nil)
	return doc, nil
}

// attachHealth marks every promotion row with whether its verdict was read
// and, when asked, reads the newest ones from the control plane. Best effort
// and bounded: a control plane that predates the RPC, or a credential without
// obs:read, stops at the first refusal and leaves rows without a verdict,
// which reads as "unknown" and never as healthy. The reason is a warning, said
// once.
func attachHealth(ctx context.Context, b releasesBackend, env string, ask bool, tl *releasetimeline.Timeline, data *releasetimeline.Data) {
	if ask && b.Cloud == nil {
		data.Warnings = append(data.Warnings, "no health verdicts: this environment's ledger is on this machine, and only a control plane's list has them; judge the current release with "+releasesCmd("obs", "check", env))
		ask = false
	}
	verdicts := map[string]releasetimeline.Health{}
	n := 0
	for i := range tl.Entries {
		e := &tl.Entries[i]
		if e.Kind != releasetimeline.KindPromotion {
			continue
		}
		e.HealthLookup = releasetimeline.HealthNotRead
		if !ask || e.PromotionID == "" || n == maxHealthLookups {
			continue
		}
		n++
		h, err := releasetimeline.ReleaseHealth(ctx, *b.Cloud, env, e.PromotionID)
		if err != nil {
			e.HealthLookup = releasetimeline.HealthLookupFailed
			data.Warnings = append(data.Warnings, fmt.Sprintf("no health verdicts: %v", err))
			ask = false
			continue
		}
		e.HealthLookup = releasetimeline.HealthRead
		verdicts[e.PromotionID] = h
	}
	tl.AttachHealth(verdicts)
}

// suggestFromList offers up to three next commands: look at the newest
// failure, else the newest rollback, else the live release.
func suggestFromList(env string, doc releasesListDoc, since time.Time) []string {
	var failed, behind, live string
	for _, e := range doc.Entries {
		ref := e.PromotionID
		if ref == "" {
			ref = e.Version
		}
		switch {
		case e.Kind == releasetimeline.KindFailedDeploy && failed == "" && e.Version != "":
			failed = releasesCmd("env", "releases", "show", env, ref)
		case e.Direction == releasetimeline.DirBehind && behind == "":
			behind = releasesCmd("env", "releases", "show", env, ref)
		case e.Live && live == "":
			live = releasesCmd("env", "releases", "show", env, ref)
		}
	}
	var more string
	if doc.Truncated {
		more = releasesCmd("env", "releases", "list", env, "--since", since.UTC().Format(time.RFC3339), "--limit", fmt.Sprint(maxReleasesLimit))
	}
	return obsout.Suggest(failed, behind, live, more)
}

func renderReleasesList(w io.Writer, doc releasesListDoc) {
	fmt.Fprintf(w, "Release timeline of %s  (%s: %s)\n\n", doc.Env, doc.Backend, doc.Ledger)
	if len(doc.Entries) == 0 {
		fmt.Fprintf(w, "no releases since %s — this environment has not been promoted in the window (try --since 90d)\n", doc.Since.Format(time.RFC3339))
		return
	}
	rows := make([][]string, 0, len(doc.Entries))
	for _, e := range doc.Entries {
		rows = append(rows, []string{
			e.At.UTC().Format("2006-01-02 15:04:05Z"), releaseLabel(e), entryWhat(e),
			whoVia(e), rangeLabel(e), rolloutLabel(e), gateLabel(e), healthLabel(e),
		})
	}
	obsout.Table(w, []string{"AT", "RELEASE", "WHAT", "WHO", "COMMITS", "ROLLOUT", "GATES", "HEALTH"}, rows, 40)
	if doc.Truncated {
		fmt.Fprintf(w, "\nmore rows exist than shown: raise --limit or widen --since\n")
	}
	if note := healthNote(doc); note != "" {
		fmt.Fprintf(w, "\n%s\n", note)
	}
	if len(doc.Suggested) > 0 {
		fmt.Fprintf(w, "\nnext:\n")
		for _, s := range doc.Suggested {
			fmt.Fprintf(w, "  %s\n", s)
		}
	}
}

// releaseLabel is the RELEASE column: the version with the component
// versions it ships, "v1.59.1-rc.1 (reliant v1.60.0)", and "(live)" on the
// env's current binding.
func releaseLabel(e releasetimeline.Entry) string {
	if e.Version == "" {
		return "-"
	}
	label := release.VersionLabel(e.Version, e.ComponentVersions)
	if e.Live {
		return label + " (live)"
	}
	return label
}

// entryWhat names the row: a rollback is said in capitals, because it is the
// row somebody is looking for.
func entryWhat(e releasetimeline.Entry) string {
	if e.Kind == releasetimeline.KindFailedDeploy {
		if e.Rollout != nil && e.Rollout.Status == releasetimeline.StatusTimedOut {
			return "DEPLOY TIMED OUT"
		}
		return "DEPLOY FAILED"
	}
	switch e.Direction {
	case releasetimeline.DirBehind:
		return "ROLLBACK (behind " + e.PreviousVersion + ")"
	case releasetimeline.DirAhead:
		return "promote (from " + e.PreviousVersion + ")"
	case releasetimeline.DirSame:
		if len(e.Targets) > 0 {
			return "redeploy " + strings.Join(e.Targets, ",")
		}
		return "re-promote"
	case releasetimeline.DirInitial:
		return "first promote"
	}
	return "promote"
}

func whoVia(e releasetimeline.Entry) string {
	switch {
	case e.Actor != "" && e.Via != "":
		return e.Actor + " via " + e.Via
	case e.Actor != "":
		return e.Actor
	case e.Via != "":
		return "via " + e.Via
	}
	return "-"
}

func rangeLabel(e releasetimeline.Entry) string {
	r := e.Range
	switch {
	case r == nil:
		return "-"
	case r.Total > 0 && r.Truncated:
		return fmt.Sprintf("%d+", r.Total)
	case r.Total > 0:
		return fmt.Sprint(r.Total)
	case r.Truncated:
		return "?"
	}
	return "0"
}

func rolloutLabel(e releasetimeline.Entry) string {
	r := e.Rollout
	if r == nil {
		return "-"
	}
	if r.DurationSeconds > 0 {
		return r.Status + " " + (time.Duration(r.DurationSeconds) * time.Second).String()
	}
	return r.Status
}

func gateLabel(e releasetimeline.Entry) string {
	if e.GateVerdict == "" {
		return "-"
	}
	return fmt.Sprintf("%s (%d)%s", e.GateVerdict, len(e.Gates), undeterminedGates(e))
}

// undeterminedGates is what a gate verdict adds for the checks that determined
// nothing and over which a rollback was let in: ", 1 check not determined".
func undeterminedGates(e releasetimeline.Entry) string {
	n := 0
	for _, g := range e.Gates {
		if g.Undetermined {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return ", " + notDetermined(n)
}

// healthLabel is the HEALTH column. "-" is a row that has no verdict of its
// own (a failed deploy); a promotion whose verdict is missing says why.
func healthLabel(e releasetimeline.Entry) string {
	switch {
	case e.Health != nil:
		return e.Health.Verdict
	case e.HealthLookup == releasetimeline.HealthLookupFailed:
		return "lookup failed"
	case e.HealthLookup == releasetimeline.HealthNotRead:
		return "not read"
	}
	return "-"
}

// healthNote says under the table why rows read "not read" and what reads
// them. Empty when nothing is missing, when a lookup failed (the warning says
// why) and for a machine ledger, whose list has no verdicts to read.
func healthNote(doc releasesListDoc) string {
	has := map[string]bool{}
	for _, e := range doc.Entries {
		has[e.HealthLookup] = true
	}
	switch {
	case doc.Backend != backendCloud || !has[releasetimeline.HealthNotRead] || has[releasetimeline.HealthLookupFailed]:
		return ""
	case has[releasetimeline.HealthRead]:
		return fmt.Sprintf("health was read for the newest %d promotions only; for another: %s <version>", maxHealthLookups, releasesCmd("env", "releases", "show", doc.Env))
	}
	return fmt.Sprintf("health was not read: --health reads it for the newest %d promotions", maxHealthLookups)
}
