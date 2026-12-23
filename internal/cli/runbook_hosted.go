package cli

// The hosted half of `forge runbook`: pages members and agents write live on
// the control plane (controlplane.v1.RunbooksService, through
// internal/runbookcloud), beside the repo pages under docs/runbooks/.
//
// Read verbs (list, index, show, resolve) merge hosted pages in when they can
// and otherwise fall back to repo pages with a one-line note: a project used
// without an account, a signed-out machine and a control plane that refuses
// the credential all still get their repo pages. Write verbs (new, edit,
// review, revert, log, export) need the hosted store and report a refusal
// plainly, with the exit table's codes: 1 the request is wrong (an invalid
// page, a secret in it, no such page), 2 forge could not use the store, 3 a
// compare-and-set lost (the page changed since it was read).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/runbookcloud"
	"github.com/reliant-labs/forge/pkg/runbook"
)

// runbookReadTimeout bounds a read verb's wait for the hosted store: past it
// the verb answers from the repo pages, as it does signed out.
const runbookReadTimeout = 10 * time.Second

// runbookHostedOpen builds the hosted store client: the control plane the
// --cloud-env env declares (Reliant cloud by default, as `forge login`'s and
// the token verbs'), the caller's credential (env var, login or credential
// helper; never a prompt), the organization the credential acts for, and the
// project, forge.yaml's name. A seam so a test points the verbs at a fake
// control plane; TestMain makes it refuse, so no test reaches a real one.
var runbookHostedOpen = func(ctx context.Context, cloudEnv string) (runbookcloud.Client, error) {
	f := cloudTokenFlags{env: cloudEnv}
	ep, cred, err := f.target(ctx, projectDirForKCL())
	if err != nil {
		return runbookcloud.Client{}, err
	}
	client := cloud.NewClient(ep, cred)
	org, err := cloud.ResolveOrganization(ctx, client)
	if err != nil {
		return runbookcloud.Client{}, err
	}
	return runbookcloud.Client{Caller: client, OrgID: org, ProjectID: hostedProjectName()}, nil
}

// runbookCtx is cmd's context.
func runbookCtx(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// openHostedRunbooks opens the hosted store for cmd's --cloud-env.
func openHostedRunbooks(ctx context.Context, cmd *cobra.Command) (runbookcloud.Client, error) {
	env := ""
	if f := cmd.Flag("cloud-env"); f != nil {
		env = strings.TrimSpace(f.Value.String())
	}
	return runbookHostedOpen(ctx, env)
}

// hostedState says whether a read document includes hosted pages, and why
// not when it does not.
type hostedState struct {
	Included bool   `json:"included"`
	Note     string `json:"note,omitempty"`
}

// hostedRead runs fn against the hosted store, bounded by
// runbookReadTimeout. Any failure is the fallback, never an error: it is
// reported in the returned state.
func hostedRead[T any](cmd *cobra.Command, fn func(context.Context, runbookcloud.Client) (T, error)) (T, hostedState) {
	return hostedReadWith(runbookCtx(cmd), func(ctx context.Context) (runbookcloud.Client, error) {
		return openHostedRunbooks(ctx, cmd)
	}, fn)
}

// hostedReadWith is hostedRead with the store opened by open: the fallback
// every hosted read shares, `forge runbook`'s and the obs verbs'
// (obs_runbooks.go).
func hostedReadWith[T any](ctx context.Context, open func(context.Context) (runbookcloud.Client, error), fn func(context.Context, runbookcloud.Client) (T, error)) (T, hostedState) {
	ctx, cancel := context.WithTimeout(ctx, runbookReadTimeout)
	defer cancel()
	var zero T
	c, err := open(ctx)
	if err != nil {
		return zero, hostedState{Note: hostedNote(err)}
	}
	v, err := fn(ctx, c)
	if err != nil {
		return zero, hostedState{Note: hostedNote(err)}
	}
	return v, hostedState{Included: true}
}

func hostedNote(err error) string {
	return "hosted runbook pages not included: " + runbookcloud.Why(err)
}

// writeHostedNote prints a read verb's fallback note on stderr, beside a
// human view.
func writeHostedNote(w io.Writer, s hostedState) {
	if !s.Included && s.Note != "" {
		_, _ = fmt.Fprintf(w, "note: %s\n", s.Note)
	}
}

// summarizeHosted is a hosted page as the list documents carry it.
func summarizeHosted(p runbookcloud.Page) runbookSummary {
	s := summarize(p.RunbookPage())
	rev := p.Revision
	rev.Content = ""
	s.Trust, s.Revision = p.Trust(), &rev
	return s
}

// hostedWriteErr maps a write verb's failure onto the exit table, with the
// control plane's own sentence (a secret names its line; an invalid page,
// every problem).
func hostedWriteErr(verb string, err error) error {
	switch runbookcloud.Classify(err) {
	case runbookcloud.ClassConflict:
		return exitCodeError{code: exitConflict, msg: fmt.Sprintf("%s runbook %s: %s", cmdutil.Name(), verb, runbookcloud.ServerMessage(err))}
	case runbookcloud.ClassWrong:
		msg := runbookcloud.ServerMessage(err)
		if runbookcloud.HasReason(err, runbookcloud.ReasonSecret) {
			msg = "refused, nothing was written: " + msg
		}
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook %s: %s", cmdutil.Name(), verb, msg)}
	}
	return exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s runbook %s: cannot use the hosted runbook store: %s", cmdutil.Name(), verb, runbookcloud.Why(err))}
}

// openHostedForWrite opens the hosted store for a write verb, whose failure
// to open is the verb's failure.
func openHostedForWrite(cmd *cobra.Command, verb string) (context.Context, runbookcloud.Client, error) {
	ctx := runbookCtx(cmd)
	c, err := openHostedRunbooks(ctx, cmd)
	if err != nil {
		return ctx, c, hostedWriteErr(verb, err)
	}
	return ctx, c, nil
}

// trustLine is a hosted revision's provenance and trust on one line, as an
// agent reading the page must see it.
func trustLine(name string, r runbookcloud.Revision) string {
	who := r.Author.Email
	if who == "" {
		who = r.Author.UserID
	}
	switch {
	case r.Author.Kind == runbookcloud.AuthorAgent && r.Author.AgentRunID != "":
		who = "agent run " + r.Author.AgentRunID + forWhom(who)
	case r.Author.Kind == runbookcloud.AuthorAgent:
		who = "an agent" + forWhom(who)
	case who == "":
		who = "a member"
	}
	var from []string
	for _, id := range r.Sources.IssueIDs {
		from = append(from, "issue "+id)
	}
	from = append(from, r.Sources.PRURLs...)
	for _, id := range r.Sources.ChatIDs {
		from = append(from, "chat "+id)
	}
	src := ""
	if len(from) > 0 {
		src = " from " + strings.Join(from, ", ")
	}
	head := fmt.Sprintf("hosted page %s, revision %d (%s)", name, r.Number, r.ID)
	if r.Trust == runbookcloud.TrustReviewed && r.Review != nil {
		return fmt.Sprintf("%s: reviewed by %s; written by %s%s", head, r.Review.ReviewerEmail, who, src)
	}
	return fmt.Sprintf("%s: UNREVIEWED, written by %s%s; verify before acting on it", head, who, src)
}

func forWhom(who string) string {
	if who == "" {
		return ""
	}
	return " for " + who
}

// ── new and edit ────────────────────────────────────────────────────────

// runbookWriteFlags are new's and edit's provenance flags.
type runbookWriteFlags struct {
	file, message, agentRun string
	sources                 runbookcloud.Sources
	jsonOut                 bool
}

func (f *runbookWriteFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.file, "file", "", "Read the page from this file ('-' for stdin) instead of opening $EDITOR")
	cmd.Flags().StringVarP(&f.message, "message", "m", "", "Why this revision, for the page's history")
	cmd.Flags().StringSliceVar(&f.sources.IssueIDs, "source-issue", nil, "An issue the revision was written from (repeatable)")
	cmd.Flags().StringSliceVar(&f.sources.TraceIDs, "source-trace", nil, "A trace the revision was written from (repeatable)")
	cmd.Flags().StringSliceVar(&f.sources.PRURLs, "source-pr", nil, "A pull request URL the revision was written from (repeatable)")
	cmd.Flags().StringSliceVar(&f.sources.ChatIDs, "source-chat", nil, "A chat the revision was written from (repeatable)")
	cmd.Flags().StringVar(&f.agentRun, "agent-run", "", "The agent run writing this revision, when an agent is")
	cmd.Flags().BoolVar(&f.jsonOut, "json", false, "Output JSON: {page, warnings}")
}

// runbookEditor opens path in the user's editor and waits for it. A seam so
// a test edits the file itself.
var runbookEditor = func(cmd *cobra.Command, path string) error {
	editor := strings.TrimSpace(os.Getenv("VISUAL"))
	if editor == "" {
		editor = strings.TrimSpace(os.Getenv("EDITOR"))
	}
	if editor == "" {
		return errors.New("no editor: set $EDITOR, or pass --file <path> (or --file - for stdin)")
	}
	shell, flag := "sh", "-c"
	if runtime.GOOS == "windows" {
		shell, flag = "cmd", "/C"
	}
	c := exec.CommandContext(runbookCtx(cmd), shell, flag, editor+` "$1"`, "sh", path)
	if runtime.GOOS == "windows" {
		c = exec.CommandContext(runbookCtx(cmd), shell, flag, editor+" "+path)
	}
	c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
	return c.Run()
}

// readPageInput is the page a write verb sends: --file, stdin, or what the
// user leaves in $EDITOR after starting from seed. edited is the editor's
// scratch file, kept when the write fails so the edit is never lost.
func readPageInput(cmd *cobra.Command, file, seed string) (content, edited string, err error) {
	switch file {
	case "-":
		b, err := io.ReadAll(cmd.InOrStdin())
		return string(b), "", err
	case "":
	default:
		b, err := os.ReadFile(file)
		return string(b), "", err
	}
	tmp, err := os.CreateTemp("", "forge-runbook-*.md")
	if err != nil {
		return "", "", err
	}
	path := tmp.Name()
	if _, err := tmp.WriteString(seed); err != nil {
		_ = tmp.Close()
		return "", path, err
	}
	if err := tmp.Close(); err != nil {
		return "", path, err
	}
	if err := runbookEditor(cmd, path); err != nil {
		return "", path, err
	}
	b, err := os.ReadFile(path)
	return string(b), path, err
}

// newPageTemplate is what `runbook new` opens the editor on.
const newPageTemplate = `---
name: %s
description: One line, what the index shows
kind: page
binds:
  alerts: []
  services: []
  envs: []
---

# Title

What to check, and what to do.
`

func newRunbookNewCmd() *cobra.Command {
	var f runbookWriteFlags
	cmd := &cobra.Command{
		Use:   "new [name]",
		Short: "Create a hosted runbook page (--file, or $EDITOR)",
		Long: `Create a hosted runbook page: a page stored on the control plane, written
without a pull request. Its revision is unreviewed until a member holding
runbooks:review reviews it ('runbook review').

The page is a file like a repo page: YAML frontmatter (name, description, kind,
binds, links), then markdown. Pass it with --file (or --file - for stdin), or
edit it in $EDITOR, starting from a template named [name].

The control plane refuses a page holding anything shaped like a credential,
naming the line: name where a secret lives instead.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			seedName := "notes/new-page"
			if len(args) == 1 {
				seedName = strings.TrimSuffix(strings.TrimSpace(args[0]), ".md")
			}
			content, edited, err := readPageInput(cmd, f.file, fmt.Sprintf(newPageTemplate, seedName))
			if err != nil {
				return err
			}
			p, err := runbook.Parse([]byte(content))
			if err != nil {
				return keptEdit(exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook new: the page is not valid: %v", cmdutil.Name(), err)}, edited)
			}
			if len(args) == 1 && p.Name != seedName {
				return keptEdit(exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook new %s: the page's frontmatter names %q", cmdutil.Name(), seedName, p.Name)}, edited)
			}
			ctx, c, err := openHostedForWrite(cmd, "new")
			if err != nil {
				return keptEdit(err, edited)
			}
			page, warnings, err := c.PutPage(ctx, runbookcloud.PutRequest{Content: content, Message: f.message, Sources: f.sources, AgentRunID: f.agentRun})
			if err != nil {
				werr := hostedWriteErr("new", err)
				var ce *cloud.Error
				if errors.As(err, &ce) && ce.Code == cloud.CodeAlreadyExists {
					werr = exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook new: a hosted page named %q already exists; change it with '%s runbook edit %s'", cmdutil.Name(), p.Name, cmdutil.Name(), p.Name)}
				}
				return keptEdit(werr, edited)
			}
			removeEdit(edited)
			return writeRunbookWrite(cmd, f.jsonOut, "Created", page, warnings)
		},
	}
	f.register(cmd)
	return cmd
}

func newRunbookEditCmd() *cobra.Command {
	var (
		f    runbookWriteFlags
		base string
	)
	cmd := &cobra.Command{
		Use:   "edit <name>",
		Short: "Write a new revision of a hosted runbook page (--file, or $EDITOR)",
		Long: `Write a new revision of a hosted runbook page. The new revision is unreviewed.

With $EDITOR, the editor opens on the page's current revision. With --file, the
file is the new page; --base names the revision it was edited from (the
revision 'runbook show <name> --store hosted --json' printed), else the current
one is assumed.

The write is compare-and-set: when the page changed since that revision, it is
refused (exit 3) and nothing is written. Re-read the page, apply the edit to
it, and write again. A page's name never changes; a repo page is changed by a
pull request, not here.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.TrimSuffix(strings.TrimSpace(args[0]), ".md")
			ctx, c, err := openHostedForWrite(cmd, "edit")
			if err != nil {
				return err
			}
			cur, err := c.GetPage(ctx, name, "")
			if runbookcloud.IsNotFound(err) {
				return exitCodeError{code: exitWrong, msg: hostedNotFoundMsg("edit", name)}
			}
			if err != nil {
				return hostedWriteErr("edit", err)
			}
			if base == "" {
				base = cur.Revision.ID
			}
			content, edited, err := readPageInput(cmd, f.file, cur.Revision.Content)
			if err != nil {
				return err
			}
			if f.file == "" && content == cur.Revision.Content {
				removeEdit(edited)
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "No changes to %s; nothing written.\n", name)
				return nil
			}
			p, err := runbook.Parse([]byte(content))
			if err != nil {
				return keptEdit(exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook edit %s: the page is not valid: %v", cmdutil.Name(), name, err)}, edited)
			}
			if p.Name != name {
				return keptEdit(exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook edit %s: the page's frontmatter names %q; a page's name never changes (create a new page with '%s runbook new')", cmdutil.Name(), name, p.Name, cmdutil.Name())}, edited)
			}
			page, warnings, err := c.PutPage(ctx, runbookcloud.PutRequest{Content: content, BaseRevisionID: base, Message: f.message, Sources: f.sources, AgentRunID: f.agentRun})
			if runbookcloud.HasReason(err, runbookcloud.ReasonRevisionConflict) {
				return keptEdit(exitCodeError{code: exitConflict, msg: conflictMsg(name, base, edited, f.file, runbookcloud.ServerMessage(err))}, edited)
			}
			if err != nil {
				return keptEdit(hostedWriteErr("edit", err), edited)
			}
			removeEdit(edited)
			return writeRunbookWrite(cmd, f.jsonOut, "Wrote", page, warnings)
		},
	}
	f.register(cmd)
	cmd.Flags().StringVar(&base, "base", "", "The revision the edit was made from (default: the page's current revision)")
	return cmd
}

// conflictMsg says that a write lost a compare-and-set, and how to re-base.
func conflictMsg(name, base, edited, file, server string) string {
	n := cmdutil.Name()
	yours := file
	if edited != "" {
		yours = edited
	}
	return fmt.Sprintf("%s runbook edit %s: the page changed since revision %s, which this edit was made from; nothing was written (%s)\n"+
		"re-base: read the current page with '%s runbook show %s --store hosted > current.md' (its history: '%s runbook log --page %s'),\n"+
		"apply your change from %s to it, then '%s runbook edit %s --file current.md'",
		n, name, base, server, n, name, n, name, yours, n, name)
}

func hostedNotFoundMsg(verb, name string) string {
	return fmt.Sprintf("%s runbook %s: no hosted page named %q (a repo page is changed by a pull request; '%s runbook list' shows each page's store)", cmdutil.Name(), verb, name, cmdutil.Name())
}

// keptEdit names the editor's scratch file in a failed write's error, so the
// edit is not lost.
func keptEdit(err error, edited string) error {
	if edited == "" {
		return err
	}
	note := "\nyour edit is kept in " + edited
	var ece exitCodeError
	if errors.As(err, &ece) {
		ece.msg += note
		return ece
	}
	return fmt.Errorf("%w%s", err, note)
}

func removeEdit(edited string) {
	if edited != "" {
		_ = os.Remove(edited)
	}
}

// writeRunbookWrite reports a written revision.
func writeRunbookWrite(cmd *cobra.Command, jsonOut bool, verb string, page runbookcloud.Page, warnings []runbookcloud.Warning) error {
	if warnings == nil {
		warnings = []runbookcloud.Warning{}
	}
	if jsonOut {
		return writeRunbookJSON(cmd.OutOrStdout(), struct {
			Page     runbookcloud.Page      `json:"page"`
			Warnings []runbookcloud.Warning `json:"warnings"`
		}{page, warnings})
	}
	out := cmd.OutOrStdout()
	_, _ = fmt.Fprintf(out, "%s %s, revision %d (%s), %s.\n", verb, page.Name, page.Revision.Number, page.Revision.ID, page.Trust())
	for _, w := range warnings {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s (%s)\n", w.Message, w.Code)
	}
	if page.Trust() == runbookcloud.TrustUnreviewed {
		_, _ = fmt.Fprintf(out, "A member holding runbooks:review reviews it with '%s runbook review %s'.\n", cmdutil.Name(), page.Name)
	}
	return nil
}

// ── review, revert, log ─────────────────────────────────────────────────

func newRunbookReviewCmd() *cobra.Command {
	var (
		revision, hash string
		jsonOut        bool
	)
	cmd := &cobra.Command{
		Use:   "review <name>",
		Short: "Mark a hosted page's revision reviewed: the team vouches for exactly this content",
		Long: `Mark a hosted page's revision reviewed, by you. The review pins the revision's
content hash, so any later edit is unreviewed again. Read the revision first
('runbook show <name> --store hosted --json'), then supply --revision with the
revision ID you read or --hash with its content hash. At least one is required,
so a review never defaults to unseen content.

Reviewing needs a person holding runbooks:review; an agent's credential cannot.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.TrimSuffix(strings.TrimSpace(args[0]), ".md")
			if strings.TrimSpace(revision) == "" && strings.TrimSpace(hash) == "" {
				return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook review %s: supply --revision or --hash from the content you read with 'runbook show %s --store hosted --json'; nothing was reviewed", cmdutil.Name(), name, name)}
			}
			ctx, c, err := openHostedForWrite(cmd, "review")
			if err != nil {
				return err
			}
			p, err := c.GetPage(ctx, name, revision)
			if runbookcloud.IsNotFound(err) {
				return exitCodeError{code: exitWrong, msg: hostedNotFoundMsg("review", name)}
			}
			if err != nil {
				return hostedWriteErr("review", err)
			}
			if hash == "" {
				hash = p.Revision.ContentHash
			}
			page, rev, err := c.ReviewRevision(ctx, p.Revision.ID, hash)
			if err != nil {
				return hostedWriteErr("review", err)
			}
			if jsonOut {
				return writeRunbookJSON(cmd.OutOrStdout(), struct {
					Page     runbookcloud.Page     `json:"page"`
					Revision runbookcloud.Revision `json:"revision"`
				}{page, rev})
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Reviewed %s, revision %d (%s), %s.\n", name, rev.Number, rev.ID, rev.ContentHash)
			if page.Revision.ID != "" && page.Revision.ID != rev.ID {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "The page's current revision is %d (%s), %s.\n", page.Revision.Number, page.Revision.ID, page.Trust())
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&revision, "revision", "", "The revision you read (required unless --hash is supplied)")
	cmd.Flags().StringVar(&hash, "hash", "", "The content hash you read (default: the revision's own)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Output JSON: {page, revision}")
	return cmd
}

func newRunbookRevertCmd() *cobra.Command {
	var (
		to, message string
		jsonOut     bool
	)
	cmd := &cobra.Command{
		Use:   "revert <name> --to <revision>",
		Short: "Make an earlier revision of a hosted page current again",
		Long: `Make an earlier revision of a hosted page current again, as a new revision. A
revert to a reviewed revision keeps its review: the content is the one the
reviewer pinned. 'runbook log --page <name>' and 'runbook show <name> --store
hosted --json' name the revisions.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.TrimSuffix(strings.TrimSpace(args[0]), ".md")
			if strings.TrimSpace(to) == "" {
				return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook revert %s: name the revision to restore with --to", cmdutil.Name(), name)}
			}
			ctx, c, err := openHostedForWrite(cmd, "revert")
			if err != nil {
				return err
			}
			cur, err := c.GetPage(ctx, name, "")
			if runbookcloud.IsNotFound(err) {
				return exitCodeError{code: exitWrong, msg: hostedNotFoundMsg("revert", name)}
			}
			if err != nil {
				return hostedWriteErr("revert", err)
			}
			page, err := c.RevertPage(ctx, name, to, cur.Revision.ID, message)
			if err != nil {
				return hostedWriteErr("revert", err)
			}
			return writeRunbookWrite(cmd, jsonOut, "Reverted", page, nil)
		},
	}
	cmd.Flags().StringVar(&to, "to", "", "The revision whose content becomes current again")
	cmd.Flags().StringVarP(&message, "message", "m", "", "Why, for the page's history")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Output JSON: {page, warnings}")
	return cmd
}

func newRunbookLogCmd() *cobra.Command {
	var (
		page    string
		limit   int
		jsonOut bool
	)
	cmd := &cobra.Command{
		Use:   "log",
		Short: "Print the project's hosted runbook log, newest first",
		Long: `Print the project's hosted runbook log, newest first: one line per create,
edit, review, revert and archive, in a fixed form that greps:

  [2026-12-07T14:02Z] edit | issue 4f2a91 | alerts/error-rate`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if limit < 1 {
				return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook log: --limit must be at least 1", cmdutil.Name())}
			}
			ctx, c, err := openHostedForWrite(cmd, "log")
			if err != nil {
				return err
			}
			entries, err := c.ListLog(ctx, strings.TrimSuffix(strings.TrimSpace(page), ".md"), limit)
			if err != nil {
				return hostedWriteErr("log", err)
			}
			if entries == nil {
				entries = []runbookcloud.LogEntry{}
			}
			if jsonOut {
				return writeRunbookJSON(cmd.OutOrStdout(), struct {
					Entries []runbookcloud.LogEntry `json:"entries"`
				}{entries})
			}
			if len(entries) == 0 {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "The hosted runbook log is empty.")
				return nil
			}
			for _, e := range entries {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), e.Line)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&page, "page", "", "Only entries naming this page")
	cmd.Flags().IntVar(&limit, "limit", 50, "At most this many entries")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Output JSON: {entries}")
	return cmd
}

// ── export ──────────────────────────────────────────────────────────────

func newRunbookExportCmd() *cobra.Command {
	var force, jsonOut bool
	cmd := &cobra.Command{
		Use:   "export <dir>",
		Short: "Write every hosted page to a directory, in the repo's page format",
		Long: `Write every hosted page's current revision to <dir>/<name>.md, the file a repo
page holds: export to docs/runbooks to move pages into the repo (then delete
nothing until the pull request merges). Trust, authorship and sources are not
frontmatter and are not written.

An existing file is never overwritten without --force; without it, export
writes nothing and names the files in the way.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir := args[0]
			ctx, c, err := openHostedForWrite(cmd, "export")
			if err != nil {
				return err
			}
			listed, err := c.ListPages(ctx, runbookcloud.ListOptions{})
			if err != nil {
				return hostedWriteErr("export", err)
			}
			type exported struct {
				Name     string             `json:"name"`
				Path     string             `json:"path"`
				Revision string             `json:"revision"`
				Trust    runbookcloud.Trust `json:"trust"`
				content  string
			}
			var (
				files []exported
				taken []string
			)
			for _, lp := range listed {
				if !runbook.ValidName(lp.Name) {
					return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook export: hosted page name %q is not a path forge can write", cmdutil.Name(), lp.Name)}
				}
				p, err := c.GetPage(ctx, lp.Name, "")
				if err != nil {
					return hostedWriteErr("export", err)
				}
				path := filepath.Join(dir, filepath.FromSlash(p.Name)+".md")
				if _, err := os.Stat(path); err == nil && !force {
					taken = append(taken, path)
				}
				files = append(files, exported{Name: p.Name, Path: path, Revision: p.Revision.ID, Trust: p.Trust(), content: p.Revision.Content})
			}
			if len(taken) > 0 {
				return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook export: nothing written, these files exist (--force overwrites them):\n  %s", cmdutil.Name(), strings.Join(taken, "\n  "))}
			}
			for _, f := range files {
				if err := os.MkdirAll(filepath.Dir(f.Path), 0o755); err != nil {
					return err
				}
				if err := atomicfile.WriteFile(f.Path, []byte(f.content), 0o644); err != nil {
					return err
				}
			}
			if files == nil {
				files = []exported{}
			}
			if jsonOut {
				return writeRunbookJSON(cmd.OutOrStdout(), struct {
					Dir     string     `json:"dir"`
					Written []exported `json:"written"`
				}{dir, files})
			}
			if len(files) == 0 {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "No hosted runbook pages to export.")
				return nil
			}
			for _, f := range files {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Wrote %s (revision %s, %s)\n", f.Path, f.Revision, f.Trust)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite files that exist")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Output JSON: {dir, written}")
	return cmd
}

// ── merged reads ────────────────────────────────────────────────────────

// runbookKindRank orders kinds as runbook.Kinds() lists them.
func runbookKindRank(k runbook.Kind) int {
	if i := slices.Index(runbook.Kinds(), k); i >= 0 {
		return i
	}
	return len(runbook.Kinds())
}

// sortSummaries orders a merged index: by kind, then name, a repo page before
// a hosted page of the same name.
func sortSummaries(s []runbookSummary) {
	slices.SortStableFunc(s, func(a, b runbookSummary) int {
		if d := runbookKindRank(a.Kind) - runbookKindRank(b.Kind); d != 0 {
			return d
		}
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return storeOrder(a) - storeOrder(b)
	})
}

// storeOrder ranks a page by how far it is vouched for: a repo page (reviewed
// by the pull request that merged it), then a reviewed hosted revision, then
// an unreviewed one.
func storeOrder(s runbookSummary) int {
	switch {
	case s.Store != runbook.StoreHosted:
		return 0
	case s.Trust == runbookcloud.TrustReviewed:
		return 1
	}
	return 2
}
