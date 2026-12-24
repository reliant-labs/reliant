package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/cigate"
	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/obsout"
)

// Schemas of `forge ci verdict show|record --json`.
const (
	verdictShowSchema   = "forge.ci.verdict.show/v1"
	verdictRecordSchema = "forge.ci.verdict.record/v1"
)

// Exit codes of `forge ci verdict`: show exits 0 when a verdict is recorded,
// 1 when none is, 2 when it could not look.
const (
	verdictExitNone  = 1
	verdictExitError = 2
)

// newCIVerdictCmd builds `forge ci verdict`: whole-gate verdicts shared by
// tree, for a gate script of any shape (a main gate, a release lane, a
// project's own CI) that wants to skip a tree it, or another machine, has
// already judged under the same definition.
func newCIVerdictCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "verdict",
		Short: "Record and look up whole-gate verdicts by git tree, shared across machines in git notes",
		Long: "A gate's verdict depends on the tree it judged and on the gate's definition. When\n" +
			"both are the same, the verdict is too: a commit whose tree was already judged (a\n" +
			"re-run, a merge that changed nothing, the same tree on another machine) needs no\n" +
			"second run. `forge ci verdict` keeps those verdicts in git notes ON THE TREE OBJECT\n" +
			"(" + cigate.DefaultVerdictRef + "), so every clone that fetches the ref can reuse them.\n\n" +
			"  forge ci verdict show   --tree HEAD --gate main --def @scripts/gate.sh --def \"go1.27.4\"\n" +
			"  forge ci verdict record --tree HEAD --gate main --def @scripts/gate.sh --def \"go1.27.4\" \\\n" +
			"                          --result pass --push\n\n" +
			"The key is the tree plus --gate and every --def (a literal, or @file for a file's\n" +
			"content; hashed, in any order). Two rules make a reused verdict sound:\n" +
			"  1. --tree is the tree of the commit judged (a commit or ref resolves to its tree).\n" +
			"  2. --def names EVERYTHING outside the tree the verdict depends on: the gate scripts\n" +
			"     when they live elsewhere, tool and toolchain pins, the runner image. What the tree\n" +
			"     holds (its own scripts, go.mod, forge.yaml's forge pin) its hash already covers.\n" +
			"Both pass and fail are recorded: a deterministic gate's red is as reusable as its green.\n\n" +
			"--exclude <pathspec> (repeatable; default none, pure tree identity) keys the verdict on\n" +
			"the tree with those paths removed, so a release commit that only touched CHANGELOG.md\n" +
			"and version files reuses the verdict of the commit it was cut from. An exclude is a\n" +
			"CLAIM that the gate never reads those paths; forge cannot check it, and the caller owns\n" +
			"it. The exclude list joins the key (a verdict under one set never answers for another),\n" +
			"and the record keeps the full tree and the excluded paths for audit.\n\n" +
			"Trust: whoever can push the notes ref can assert a verdict for any tree. Let only a\n" +
			"trusted gate (main's, a release's) record with --push; everything else reads.\n\n" +
			"Record format: one JSON object per line in the tree's note (schema " + cigate.VerdictSchema + ":\n" +
			"kind, key, gate, tree, commit, result, at, judge {forge, host}, detail), kept\n" +
			"sorted and unique so concurrent writers merge by union (cat_sort_uniq).",
	}
	cmd.AddCommand(newCIVerdictShowCmd(), newCIVerdictRecordCmd())
	return cmdutil.StrictGroup(cmd)
}

// verdictFlags are the flags show and record share.
type verdictFlags struct {
	tree, gate, remote, ref string
	defs, excludes          []string
	json                    bool
	// dir is the repository: resolve sets it to the -C / cwd one when a
	// caller (a test) has not.
	dir string
}

func (f *verdictFlags) bind(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVar(&f.tree, "tree", "HEAD", "The tree judged: a commit or ref (its tree), or a tree id")
	fl.StringVar(&f.gate, "gate", "", "The gate's name (required)")
	fl.StringArrayVar(&f.defs, "def", nil, "A part of the gate's definition outside the tree: a literal, or @file for the file's content (repeatable)")
	fl.StringArrayVar(&f.excludes, "exclude", nil, "A git pathspec the gate never reads: the verdict is keyed on the tree without those paths (repeatable; a claim the caller owns)")
	fl.StringVar(&f.remote, "remote", "origin", "The git remote the notes are fetched from (and pushed to); \"\" keeps to the local notes")
	fl.StringVar(&f.ref, "ref", cigate.DefaultVerdictRef, "The notes ref")
	fl.BoolVar(&f.json, "json", false, "Print a JSON document on stdout")
	_ = cmd.MarkFlagRequired("gate")
}

// resolved is a verdict command's inputs, read.
type verdictTarget struct {
	// tree is the key tree: fullTree with the --exclude paths removed.
	dir, tree, fullTree, key string
	notes                    cigate.VerdictNotes
}

func (f *verdictFlags) resolve(ctx context.Context) (verdictTarget, error) {
	var t verdictTarget
	if strings.TrimSpace(f.gate) == "" {
		return t, ciVerdictErr("--gate is empty")
	}
	var err error
	if f.dir == "" {
		if f.dir, err = gitTopLevel(ctx); err != nil {
			return t, err
		}
	}
	dir := f.dir
	t.dir = dir
	if t.fullTree, err = cigate.ResolveTree(ctx, dir, f.tree); err != nil {
		return t, ciVerdictErr(err.Error())
	}
	for _, e := range f.excludes {
		if strings.TrimSpace(e) == "" {
			return t, ciVerdictErr("--exclude is empty")
		}
	}
	if t.tree, err = cigate.ExcludeTree(ctx, dir, t.fullTree, f.excludes); err != nil {
		return t, ciVerdictErr("--exclude: " + err.Error())
	}
	defs := make([][]byte, 0, len(f.defs))
	for _, d := range f.defs {
		b, err := readDef(d)
		if err != nil {
			return t, ciVerdictErr(err.Error())
		}
		defs = append(defs, b)
	}
	t.key = cigate.GateKey(f.gate, defs, f.excludes)
	t.notes = cigate.VerdictNotes{Dir: dir, Remote: f.remote, Ref: f.ref}
	return t, nil
}

// readDef is a --def value: @file reads the file, anything else is literal.
func readDef(d string) ([]byte, error) {
	if p, ok := strings.CutPrefix(d, "@"); ok {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("--def %s: %v", d, err)
		}
		return b, nil
	}
	return []byte(d), nil
}

func gitTopLevel(ctx context.Context) (string, error) {
	c := exec.CommandContext(ctx, "git", "rev-parse", "--show-toplevel")
	if dir, err := cmdutil.ResolutionRoot(); err == nil {
		c.Dir = dir
	}
	out, err := c.Output()
	if err != nil {
		return "", ciVerdictErr("not in a git work tree")
	}
	return strings.TrimSpace(string(out)), nil
}

func ciVerdictErr(msg string) error {
	return exitCodeError{code: verdictExitError, msg: msg}
}

// verdictShowDoc is `forge ci verdict show --json`.
type verdictShowDoc struct {
	obsout.Head
	Found bool `json:"found"`
	// Tree is the key tree; FullTree the judged tree it was derived from,
	// when --exclude removed paths.
	Tree     string `json:"tree,omitempty"`
	FullTree string `json:"full_tree,omitempty"`
	Gate     string `json:"gate"`
	Key      string `json:"key,omitempty"`
	// Verdict is the latest matching record; Records every one, oldest first.
	Verdict *cigate.VerdictRecord  `json:"verdict"`
	Records []cigate.VerdictRecord `json:"records"`
}

func newCIVerdictShowCmd() *cobra.Command {
	var f verdictFlags
	cmd := &cobra.Command{
		Use:   "show",
		Short: "Print the latest verdict recorded for a tree and gate definition (exit 0 found, 1 none, 2 error)",
		Long: "Fetches the notes ref from --remote, then prints the latest verdict recorded on the\n" +
			"tree under this --gate and --def set, as one line:\n\n" +
			"  <pass|fail> <commit> @<host> <recorded at, RFC 3339>\n\n" +
			"Exit codes: 0 a verdict is recorded (pass or fail: read the first word), 1 none is,\n" +
			"2 it could not look (not a git repository, an unreadable --def, a failed fetch).\n" +
			"--json prints a " + verdictShowSchema + " document instead: found, tree, gate, key,\n" +
			"verdict (the latest record, or null) and records (every match, oldest first).",
		Example: "  if v=$(forge ci verdict show --gate main --def @ci/gate.sh); then\n" +
			"    echo \"already judged: $v\"; [ \"${v%% *}\" = pass ]; exit\n" +
			"  fi",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			doc, err := runVerdictShow(cmd.Context(), f)
			return emitVerdict(cmd, f.json, verdictShowSchema, &doc.Head, &doc, err, func(w io.Writer) {
				if doc.Verdict != nil {
					r := doc.Verdict
					fmt.Fprintf(w, "%s %s @%s %s\n", r.Result, orDash(r.Commit), orDash(r.Judge.Host), r.At.Format(time.RFC3339))
				}
			})
		},
	}
	f.bind(cmd)
	return cmd
}

func runVerdictShow(ctx context.Context, f verdictFlags) (verdictShowDoc, error) {
	doc := verdictShowDoc{Gate: f.gate, Records: []cigate.VerdictRecord{}}
	t, err := f.resolve(ctx)
	if err != nil {
		return doc, err
	}
	doc.Tree, doc.Key = t.tree, t.key
	if t.fullTree != t.tree {
		doc.FullTree = t.fullTree
	}
	if err := t.notes.Fetch(ctx); err != nil && !errors.Is(err, cigate.ErrNoRemoteVerdicts) {
		return doc, ciVerdictErr(fmt.Sprintf("fetch %s from %s: %v", t.notes.Ref, t.notes.Remote, err))
	}
	recs, err := t.notes.Read(ctx, t.tree)
	if err != nil {
		return doc, ciVerdictErr(err.Error())
	}
	for _, r := range recs {
		if r.Kind == cigate.VerdictKindGate && r.Key == t.key {
			doc.Records = append(doc.Records, r)
		}
	}
	if len(doc.Records) == 0 {
		return doc, exitCodeError{code: verdictExitNone, verdict: true,
			msg: fmt.Sprintf("no verdict recorded for gate %q on tree %s under this definition", f.gate, shortTreeID(t.tree))}
	}
	latest := doc.Records[len(doc.Records)-1]
	doc.Found, doc.Verdict = true, &latest
	return doc, nil
}

// verdictRecordDoc is `forge ci verdict record --json`.
type verdictRecordDoc struct {
	obsout.Head
	Record *cigate.VerdictRecord `json:"record"`
	// Pushed is true when --push published it.
	Pushed bool `json:"pushed"`
}

func newCIVerdictRecordCmd() *cobra.Command {
	var (
		f                      verdictFlags
		result, commit, detail string
		push                   bool
	)
	cmd := &cobra.Command{
		Use:   "record",
		Short: "Record a gate's pass or fail on a tree in the notes, and with --push publish it",
		Long: "Adds one " + cigate.VerdictSchema + " record to the tree's note in the local notes ref;\n" +
			"--push then publishes the ref to --remote, merging a concurrent writer's notes by\n" +
			"union and retrying. Record only what the gate judged on exactly this tree: --tree\n" +
			"must be the judged commit's tree (give the commit), and --def everything outside the\n" +
			"tree the verdict depends on. Only a trusted gate should --push.\n\n" +
			"--commit defaults to --tree when that is a commit. --detail attaches your own JSON\n" +
			"(a literal or @file: the gate's steps and failures).\n\n" +
			"Exit codes: 0 recorded (and pushed), 2 it could not be.",
		Example: "  forge ci verdict record --tree \"$sha\" --gate main --def @ci/gate.sh \\\n" +
			"    --result \"$([ $rc = 0 ] && echo pass || echo fail)\" --detail @note.json --push",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			doc, err := runVerdictRecord(cmd.Context(), f, result, commit, detail, push)
			return emitVerdict(cmd, f.json, verdictRecordSchema, &doc.Head, &doc, err, func(w io.Writer) {
				if doc.Record != nil {
					where := "locally"
					if doc.Pushed {
						where = "and pushed to " + f.remote
					}
					fmt.Fprintf(w, "recorded %s for gate %q on tree %s %s\n", doc.Record.Result, f.gate, shortTreeID(doc.Record.Tree), where)
				}
			})
		},
	}
	f.bind(cmd)
	cmd.Flags().StringVar(&result, "result", "", "The verdict: pass or fail (required)")
	cmd.Flags().StringVar(&commit, "commit", "", "The commit judged (default: --tree, when it names a commit)")
	cmd.Flags().StringVar(&detail, "detail", "", "JSON to attach: a literal, or @file")
	cmd.Flags().BoolVar(&push, "push", false, "Publish the notes ref to --remote")
	_ = cmd.MarkFlagRequired("result")
	return cmd
}

func runVerdictRecord(ctx context.Context, f verdictFlags, result, commit, detail string, push bool) (verdictRecordDoc, error) {
	var doc verdictRecordDoc
	if result != cigate.VerdictResultPass && result != cigate.VerdictResultFail {
		return doc, ciVerdictErr(fmt.Sprintf("--result %q: use pass or fail", result))
	}
	if push && f.remote == "" {
		return doc, ciVerdictErr("--push needs a --remote")
	}
	t, err := f.resolve(ctx)
	if err != nil {
		return doc, err
	}
	if commit == "" {
		commit = gitCommitOf(ctx, t.dir, f.tree)
	} else {
		full := gitCommitOf(ctx, t.dir, commit)
		if full != "" {
			if tree, _ := cigate.ResolveTree(ctx, t.dir, full); tree != t.fullTree {
				return doc, ciVerdictErr(fmt.Sprintf("--commit %s has tree %s, not %s: a verdict is recorded on the tree of the commit judged", commit, shortTreeID(tree), shortTreeID(t.fullTree)))
			}
			commit = full
		}
	}
	var raw json.RawMessage
	if detail != "" {
		b, err := readDef(detail)
		if err != nil {
			return doc, ciVerdictErr(strings.Replace(err.Error(), "--def", "--detail", 1))
		}
		if !json.Valid(b) {
			return doc, ciVerdictErr("--detail is not JSON")
		}
		raw = json.RawMessage(compactJSON(b))
	}
	judge, _ := buildinfo.SharedIdentity()
	if judge == "" {
		judge = buildinfo.Identity()
	}
	host, _ := os.Hostname()
	rec := cigate.VerdictRecord{
		Kind: cigate.VerdictKindGate, Key: t.key, Gate: f.gate, Commit: commit,
		Result: result, At: time.Now().UTC(), Judge: cigate.Judge{Forge: judge, Host: host}, Detail: raw,
	}
	if t.fullTree != t.tree {
		rec.FullTree, rec.Excluded = t.fullTree, f.excludes
	}
	if err := t.notes.Add(ctx, t.tree, []cigate.VerdictRecord{rec}); err != nil {
		return doc, ciVerdictErr(err.Error())
	}
	rec.Schema, rec.Tree = cigate.VerdictSchema, t.tree
	doc.Record = &rec
	if push {
		if err := t.notes.Push(ctx); err != nil {
			return doc, ciVerdictErr(fmt.Sprintf("recorded locally, but the push to %s failed: %v", f.remote, err))
		}
		doc.Pushed = true
	}
	return doc, nil
}

// emitVerdict prints a verdict command's result: the document under --json
// (always, also on error), else the text line; the error keeps the exit code.
func emitVerdict(cmd *cobra.Command, asJSON bool, schema string, head *obsout.Head, doc any, err error, text func(io.Writer)) error {
	if !asJSON {
		text(cmd.OutOrStdout())
		return err
	}
	head.Stamp(schema, err)
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	if encErr := enc.Encode(doc); encErr != nil && err == nil {
		return encErr
	}
	return err
}

// gitCommitOf is the full commit rev names, or "" when it names none.
func gitCommitOf(ctx context.Context, dir, rev string) string {
	c := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "--quiet", rev+"^{commit}")
	c.Dir = dir
	out, err := c.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func compactJSON(b []byte) []byte {
	var buf bytes.Buffer
	if json.Compact(&buf, b) != nil {
		return b
	}
	return buf.Bytes()
}

func shortTreeID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
