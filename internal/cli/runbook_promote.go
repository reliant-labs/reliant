package cli

// `forge runbook promote`: a hosted page graduates to the repo
// (docs/proposals/runbooks.md, section 4, "Promote to repo"). The page is
// written to docs/runbooks/<name>.md, reviewed by the pull request that adds
// it, and only once that pull request has merged is the hosted page archived
// (`promote --archive`), pointing at the repo page. There is no sync between
// the two: until the archive, both pages show.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/runbookcloud"
	"github.com/reliant-labs/forge/internal/vulnscan"
	"github.com/reliant-labs/forge/pkg/runbook"
)

// runbookExec runs git and gh for `promote --pr` and `promote --archive`. A
// seam so a test records the commands instead.
var runbookExec vulnscan.Runner = vulnscan.Exec

// runbookLookPath finds gh for `promote --pr`. A seam for tests.
var runbookLookPath = exec.LookPath

// promotePR is what `promote --pr` did: the branch it committed on, and the
// pull request when gh opened one.
type promotePR struct {
	Branch    string `json:"branch"`
	Base      string `json:"base"`
	Committed bool   `json:"committed"`
	Pushed    bool   `json:"pushed"`
	URL       string `json:"url,omitempty"`
}

// promoteResult is `promote --json`'s document.
type promoteResult struct {
	Name        string             `json:"name"`
	Path        string             `json:"path"`
	Revision    string             `json:"revision"`
	Number      int                `json:"revision_number"`
	Trust       runbookcloud.Trust `json:"trust"`
	ContentHash string             `json:"content_hash"`
	// Overwrote is set when --force replaced a repo page of the same name.
	Overwrote bool `json:"overwrote"`
	// TakesOver is the generated twin (<name>_gen.md) the new page takes
	// over: the next forge generate retires it.
	TakesOver string     `json:"takes_over,omitempty"`
	PR        *promotePR `json:"pr"`
	// Next are the commands still to run, in order.
	Next []string `json:"next"`
}

// promoteArchiveResult is `promote --archive --json`'s document.
type promoteArchiveResult struct {
	Name string            `json:"name"`
	Path string            `json:"path"`
	Note string            `json:"note"`
	Page runbookcloud.Page `json:"page"`
}

func newRunbookPromoteCmd() *cobra.Command {
	var (
		revision, branch          string
		force, pr, archive, jsonO bool
	)
	cmd := &cobra.Command{
		Use:   "promote <name>",
		Short: "Write a hosted runbook page into docs/runbooks/, to land by pull request",
		Long: `Write a hosted runbook page into the repo, as docs/runbooks/<name>.md, so it
becomes part of the reviewed baseline: the pull request that adds it is its
review. The page is written in the repo's page format; trust, authorship and
sources stay on the control plane.

A repo page of the same name is never replaced without --force. A generated
page of that name (<name>_gen.md) is taken over: the new file is the project's
own copy, and the next 'forge generate' retires the generated twin.

With --pr, promote commits the page on its own branch and, when gh is
installed, pushes it and opens the pull request; without gh it prints the
commands. Only the page is committed.

The hosted page stays live until the pull request merges. Then, from a checkout
whose origin default branch has the page, archive it:

  forge runbook promote --archive <name>

which archives the hosted page with a note pointing at the repo page.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.TrimSuffix(strings.TrimSpace(args[0]), ".md")
			if !runbook.ValidName(name) {
				return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook promote: %q is not a page name", cmdutil.Name(), name)}
			}
			if archive {
				if pr || force || revision != "" || branch != "" {
					return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook promote --archive: archives only; --pr, --force, --revision and --branch belong to the promotion itself", cmdutil.Name())}
				}
				return runRunbookPromoteArchive(cmd, name, jsonO)
			}
			if branch != "" && !pr {
				return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook promote: --branch names the branch --pr commits on; add --pr", cmdutil.Name())}
			}
			return runRunbookPromote(cmd, name, revision, branch, force, pr, jsonO)
		},
	}
	cmd.Flags().StringVar(&revision, "revision", "", "Promote this revision of the hosted page (default: its current one)")
	cmd.Flags().BoolVar(&force, "force", false, "Replace a repo page of the same name")
	cmd.Flags().BoolVar(&pr, "pr", false, "Commit the page on a new branch and open a pull request with gh")
	cmd.Flags().StringVar(&branch, "branch", "", "The branch --pr commits on (default: forge/runbook-promote/<name>)")
	cmd.Flags().BoolVar(&archive, "archive", false, "After the pull request merged: archive the hosted page, pointing at the repo page")
	cmd.Flags().BoolVar(&jsonO, "json", false, "Output JSON: {name, path, revision, revision_number, trust, content_hash, overwrote, takes_over, pr, next}; with --archive {name, path, note, page}")
	return cmd
}

func runRunbookPromote(cmd *cobra.Command, name, revision, branch string, force, pr, jsonOut bool) error {
	n := cmdutil.Name()
	root, err := runbookRoot()
	if err != nil {
		return err
	}
	pages, problems, err := runbook.LoadRepo(root)
	if err != nil {
		return err
	}
	target := runbook.PathForName(name)
	res := promoteResult{Name: name, Next: []string{}}
	if existing, ok := runbook.Find(pages, name); ok {
		switch {
		case existing.Generated:
			res.TakesOver = existing.Path
		case !force:
			where := existing.Path
			if where == "" {
				where = runbook.LegacyFile
			}
			return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook promote %s: the repo already has a page named %q (%s); nothing was written. Change that page by pull request, or pass --force to replace it with the hosted page", n, name, name, where)}
		default:
			res.Overwrote = true
			if !existing.Legacy && existing.Path != "" {
				target = existing.Path
			}
		}
	}
	// A file at the target that did not index (it failed to parse) is still a
	// file promote would clobber.
	if !res.Overwrote && !force {
		for _, p := range problems {
			if p.Path == target {
				return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook promote %s: %s exists (and does not parse: %s); nothing was written. Fix or remove it, or pass --force", n, name, target, p.Message)}
			}
		}
	}
	if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(target))); err == nil && !res.Overwrote && !force {
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook promote %s: %s exists; nothing was written (--force replaces it)", n, name, target)}
	}

	ctx, c, err := openHostedForWrite(cmd, "promote")
	if err != nil {
		return err
	}
	hp, err := c.GetPage(ctx, name, revision)
	if runbookcloud.IsNotFound(err) {
		msg := hostedNotFoundMsg("promote", name)
		if revision != "" {
			msg = fmt.Sprintf("%s runbook promote: no hosted page %q with revision %s", n, name, revision)
		}
		return exitCodeError{code: exitWrong, msg: msg}
	}
	if err != nil {
		return hostedWriteErr("promote", err)
	}
	content, err := promotedRevisionContent(name, hp.Revision.Content, hp.Revision.ID)
	if err != nil {
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook promote %s: the hosted revision %s is not a page forge can write: %v", n, name, hp.Revision.ID, err)}
	}
	abs := filepath.Join(root, filepath.FromSlash(target))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	if err := atomicfile.WriteFile(abs, content, 0o644); err != nil {
		return err
	}
	res.Path, res.Revision, res.Number, res.Trust, res.ContentHash = target, hp.Revision.ID, hp.Revision.Number, hp.Trust(), hp.Revision.ContentHash

	title := "docs(runbooks): promote " + name + " to the repo"
	if pr {
		if branch == "" {
			branch = "forge/runbook-promote/" + promoteBranchSlug(name)
		}
		res.PR, err = promoteOpenPR(ctx, root, target, branch, title, promotePRBody(res))
		if err != nil {
			return err
		}
		if res.PR.URL == "" {
			res.Next = append(res.Next,
				"git push -u origin "+branch,
				fmt.Sprintf("gh pr create --base %s --head %s --title %q --fill", res.PR.Base, branch, title))
		}
	} else {
		res.Next = append(res.Next,
			fmt.Sprintf("git add %s && git commit -m %q -- %s", target, title, target),
			"open a pull request with it (or rerun with --pr)")
	}
	res.Next = append(res.Next, fmt.Sprintf("after the pull request merges: %s runbook promote --archive %s", n, name))

	if jsonOut {
		return writeRunbookJSON(cmd.OutOrStdout(), res)
	}
	out := cmd.OutOrStdout()
	_, _ = fmt.Fprintf(out, "Wrote %s from hosted page %s, revision %d (%s), %s.\n", target, name, res.Number, res.Revision, res.Trust)
	if res.Overwrote {
		_, _ = fmt.Fprintf(out, "It replaced the repo page of that name (--force).\n")
	}
	if res.TakesOver != "" {
		_, _ = fmt.Fprintf(out, "It takes over the generated %s: the next '%s generate' retires it.\n", res.TakesOver, n)
	}
	if res.Trust != runbookcloud.TrustReviewed {
		_, _ = fmt.Fprintf(out, "The hosted revision is unreviewed: the pull request is its review, so read it as one.\n")
	}
	if res.PR != nil {
		if res.PR.URL != "" {
			_, _ = fmt.Fprintf(out, "Opened %s (branch %s).\n", res.PR.URL, res.PR.Branch)
		} else {
			_, _ = fmt.Fprintf(out, "Committed on %s; gh is not installed, so open the pull request yourself:\n", res.PR.Branch)
		}
	} else {
		_, _ = fmt.Fprintf(out, "Next: commit it and open a pull request:\n")
	}
	for _, s := range res.Next {
		_, _ = fmt.Fprintf(out, "  %s\n", s)
	}
	return nil
}

// promotedContent is the hosted revision as the repo file: parsed, checked
// to be the page name, and rendered by runbook.Marshal. A page copied from a
// generated one loses forge's banner and hash lines, which would make the
// owned copy read as a hand-edited generated file.
func promotedContent(name, hosted string) ([]byte, error) {
	p, err := runbook.Parse([]byte(hosted))
	if err != nil {
		return nil, err
	}
	if p.Name != name {
		return nil, fmt.Errorf("its frontmatter names %q", p.Name)
	}
	p.Body = string(dropGeneratedBanner(checksums.StripMarker([]byte(p.Body))))
	return runbook.Marshal(p)
}

// The revision marker binds the repo representation to the exact hosted revision,
// including when a later revision happens to contain the same advice.
func promotedRevisionContent(name, hosted, revision string) ([]byte, error) {
	content, err := promotedContent(name, hosted)
	if err != nil {
		return nil, err
	}
	return append(content, []byte(fmt.Sprintf("\n<!-- forge:hosted-revision=%s -->\n", revision))...), nil
}

func dropGeneratedBanner(b []byte) []byte {
	var out []byte
	for _, line := range bytes.SplitAfter(b, []byte("\n")) {
		if bytes.Contains(line, []byte("Code generated by forge")) {
			continue
		}
		out = append(out, line...)
	}
	return out
}

var branchUnsafe = regexp.MustCompile(`[^a-z0-9._/-]+`)

func promoteBranchSlug(name string) string {
	return strings.Trim(branchUnsafe.ReplaceAllString(strings.ToLower(name), "-"), "-/.")
}

// promotionBase requires a fetched origin default branch; a checkout file or
// the caller's HEAD is never evidence of the PR's base or of shipment.
func promotionBase(ctx context.Context, root string) (string, error) {
	out, err := runCapture(ctx, runbookExec, root, "git", "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD")
	base := strings.TrimSpace(out)
	if err == nil && strings.HasPrefix(base, "refs/remotes/origin/") && base != "refs/remotes/origin/HEAD" {
		_, err = runCapture(ctx, runbookExec, root, "git", "rev-parse", "--verify", base+"^{commit}")
		if err == nil {
			return base, nil
		}
	}
	return "", fmt.Errorf("cannot verify origin's default branch (%v); run 'git fetch origin' and 'git remote set-head origin --auto' first", err)
}

// promoteOpenPR starts at the explicit base in an isolated worktree so the
// caller's commits, index and working tree cannot enter the promotion PR.
func promoteOpenPR(ctx context.Context, root, path, branch, title, body string) (*promotePR, error) {
	n := cmdutil.Name()
	pr := &promotePR{Branch: branch}
	base, err := promotionBase(ctx, root)
	if err != nil {
		return pr, err
	}
	pr.Base = strings.TrimPrefix(base, "refs/remotes/origin/")
	content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
	if err != nil {
		return pr, err
	}
	// Paths are project-relative, but the isolated worktree starts at the
	// repository root. Preserve the project prefix for nested Forge projects.
	prefix, err := runCapture(ctx, runbookExec, root, "git", "rev-parse", "--show-prefix")
	if err != nil {
		return pr, err
	}
	path = filepath.ToSlash(filepath.Join(strings.TrimSuffix(prefix, "\n"), filepath.FromSlash(path)))
	tmp, err := os.MkdirTemp("", "forge-runbook-promote-*")
	if err != nil {
		return pr, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	worktree := filepath.Join(tmp, "worktree")
	if _, err := runCapture(ctx, runbookExec, root, "git", "worktree", "add", "-b", branch, worktree, base); err != nil {
		return pr, err
	}
	defer func() {
		_, _ = runCapture(context.WithoutCancel(ctx), runbookExec, root, "git", "worktree", "remove", "--force", worktree)
	}()
	abs := filepath.Join(worktree, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return pr, err
	}
	if err := atomicfile.WriteFile(abs, content, 0o644); err != nil {
		return pr, err
	}
	for _, argv := range [][]string{
		{"git", "add", "--", path},
		{"git", "commit", "-m", title, "-m", body, "--", path},
	} {
		if _, err := runCapture(ctx, runbookExec, worktree, argv[0], argv[1:]...); err != nil {
			return pr, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s runbook promote --pr: %s is written, but %v", n, path, err)}
		}
	}
	pr.Committed = true
	if _, err := runbookLookPath("gh"); err != nil {
		return pr, nil
	}
	if _, err := runCapture(ctx, runbookExec, root, "git", "push", "-u", "origin", branch); err != nil {
		return pr, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s runbook promote --pr: the page is committed on %s, but the push failed: %v", n, branch, err)}
	}
	pr.Pushed = true
	out, err := runCapture(ctx, runbookExec, root, "gh", "pr", "create", "--base", pr.Base, "--head", branch, "--title", title, "--body", body)
	if err != nil {
		return pr, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s runbook promote --pr: %s is pushed, but gh pr create failed: %v", n, branch, err)}
	}
	if lines := nonEmptyLines(out); len(lines) > 0 {
		pr.URL = strings.TrimSpace(lines[len(lines)-1])
	}
	return pr, nil
}

func promotePRBody(r promoteResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Promotes the hosted runbook page `%s` (revision %d, `%s`, %s) into the repo as `%s`.\n\n", r.Name, r.Number, r.Revision, r.Trust, r.Path)
	if r.Trust != runbookcloud.TrustReviewed {
		b.WriteString("The hosted revision is **unreviewed**: this pull request is its review.\n\n")
	}
	if r.TakesOver != "" {
		fmt.Fprintf(&b, "It takes over the generated `%s`, which the next `forge generate` retires.\n\n", r.TakesOver)
	}
	fmt.Fprintf(&b, "After this merges, archive the hosted page: `%s runbook promote --archive %s`.\n", cmdutil.Name(), r.Name)
	return b.String()
}

// runRunbookPromoteArchive archives a promoted hosted page, once its repo page has
// shipped: the exact current hosted revision must be on origin's default
// branch, as last fetched.
func runRunbookPromoteArchive(cmd *cobra.Command, name string, jsonOut bool) error {
	n := cmdutil.Name()
	root, err := runbookRoot()
	if err != nil {
		return err
	}
	ctx, c, err := openHostedForWrite(cmd, "promote --archive")
	if err != nil {
		return err
	}
	hp, err := c.GetPage(ctx, name, "")
	if err != nil {
		return hostedWriteErr("promote --archive", err)
	}
	content, err := promotedRevisionContent(name, hp.Revision.Content, hp.Revision.ID)
	if err != nil {
		return err
	}
	path, err := shippedRepoPage(ctx, root, name, content)
	if err != nil {
		return err
	}
	note := "promoted to " + path
	page, err := c.ArchivePage(ctx, name, note)
	if runbookcloud.IsNotFound(err) {
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook promote --archive: no live hosted page named %q (already archived, or never hosted)", n, name)}
	}
	if err != nil {
		return hostedWriteErr("promote --archive", err)
	}
	if jsonOut {
		return writeRunbookJSON(cmd.OutOrStdout(), promoteArchiveResult{Name: name, Path: path, Note: note, Page: page})
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Archived hosted page %s: %s.\n", name, note)
	return nil
}

// shippedRepoPage is the repo file of the hand-written page name, refusing
// when it has not shipped.
func shippedRepoPage(ctx context.Context, root, name string, content []byte) (string, error) {
	n := cmdutil.Name()
	pages, _, err := runbook.LoadRepo(root)
	if err != nil {
		return "", err
	}
	p, ok := runbook.Find(pages, name)
	if !ok || p.Generated || p.Legacy || p.Path == "" {
		return "", exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook promote --archive %s: the repo has no page %q yet; nothing was archived. Promote it ('%s runbook promote %s --pr') and archive after the pull request merges", n, name, name, n, name)}
	}
	base, err := promotionBase(ctx, root)
	if err != nil {
		return "", exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook promote --archive: nothing was archived: %v", n, err)}
	}
	shipped, err := runCapture(ctx, runbookExec, root, "git", "show", base+":./"+p.Path)
	if err == nil && bytes.Equal([]byte(shipped), content) {
		return p.Path, nil
	}
	return "", exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s runbook promote --archive %s: %s is not on origin's default branch yet; nothing was archived. Archive after its pull request merges (run 'git fetch' first)", n, name, p.Path)}
}
