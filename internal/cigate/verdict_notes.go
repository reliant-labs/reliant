package cigate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Shared verdicts live in git notes attached to TREE objects, so any clone
// that can fetch the notes ref can reuse a verdict another machine earned on
// the same tree — the same commit, or any commit with that tree (a rebase that
// changed nothing, a squash merge of an already-judged branch head).
//
// One note per tree holds one JSON object per line (VerdictSchema). Lines are
// kept sorted and unique, so two writers' notes merge by union: `git notes
// merge -s cat_sort_uniq`, which is how Push folds in a concurrent writer
// before retrying.
//
// Trust: whoever can push the notes ref can assert a PASS for any tree. Read
// shared verdicts only from a ref that just the trusted gate (main's, a
// release's) publishes to.

// VerdictSchema names one shared verdict record.
const VerdictSchema = "forge.ci.verdict/v1"

// DefaultVerdictRef is the notes ref shared verdicts are kept in.
const DefaultVerdictRef = "refs/notes/forge-ci-verdicts"

// Kinds of a VerdictRecord.
const (
	// VerdictKindCheck is one `forge ci gate` check's PASS.
	VerdictKindCheck = "check"
	// VerdictKindGate is a whole gate's pass or fail (`forge ci verdict`).
	VerdictKindGate = "gate"
)

// Results of a VerdictRecord.
const (
	VerdictResultPass = "pass"
	VerdictResultFail = "fail"
)

// VerdictRecord is one line of a tree's note.
type VerdictRecord struct {
	Schema string `json:"schema"`
	// Kind is check or gate.
	Kind string `json:"kind"`
	// Key is what the verdict was judged under: the check's portable key, or
	// the gate's definition key (GateKey). A lookup matches it exactly.
	Key string `json:"key"`
	// Check names a check record's row; Gate a gate record's gate.
	Check string `json:"check,omitempty"`
	Gate  string `json:"gate,omitempty"`
	// Tree is the tree the verdict is keyed on, Commit the commit judged.
	// With excludes (a gate record's --exclude), Tree is the judged tree
	// with the Excluded pathspecs removed, and FullTree the judged tree.
	Tree     string   `json:"tree"`
	FullTree string   `json:"full_tree,omitempty"`
	Excluded []string `json:"excluded,omitempty"`
	Commit   string   `json:"commit,omitempty"`
	// Result is pass or fail (a check record is always pass).
	Result string    `json:"result"`
	At     time.Time `json:"at"`
	Judge  Judge     `json:"judge"`
	// Detail is the recorder's own JSON (a gate's note: its steps, failures).
	Detail json.RawMessage `json:"detail,omitempty"`
}

// Judge says who judged: the forge that ran, the project's Go toolchain, the
// host.
type Judge struct {
	Forge string `json:"forge,omitempty"`
	Go    string `json:"go,omitempty"`
	Host  string `json:"host,omitempty"`
}

// GateKey is a whole gate's definition key: its name, the hash of every
// definition value (the gate's scripts, the tool pins it runs), in any order,
// and the pathspecs excluded from the keyed tree (ExcludeTree), so a verdict
// recorded under one exclude set never answers for another. Everything the
// verdict depends on that the tree does not hold must be a definition value,
// or a verdict answers for a gate that has since changed.
func GateKey(gate string, defs [][]byte, excludes []string) string {
	sums := make([]string, 0, len(defs))
	for _, d := range defs {
		s := sha256.Sum256(d)
		sums = append(sums, hex.EncodeToString(s[:]))
	}
	sort.Strings(sums)
	h := sha256.New()
	fmt.Fprintf(h, "forge-ci-gate-verdict v1\ngate=%s\n", gate)
	for _, s := range sums {
		fmt.Fprintf(h, "def=%s\n", s)
	}
	ex := append([]string(nil), excludes...)
	sort.Strings(ex)
	for _, e := range ex {
		fmt.Fprintf(h, "exclude=%s\n", e)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ExcludeTree is tree with the paths pathspecs match removed, written to the
// repository's object store: the key of a gate verdict whose caller claims
// the gate never reads those paths (a release commit's CHANGELOG and version
// bumps). It reads tree into a temporary index, removes the paths there and
// writes the result, so neither the work tree nor the real index is touched.
// No pathspecs returns tree itself. tree must exist in the repository.
func ExcludeTree(ctx context.Context, dir, tree string, pathspecs []string) (string, error) {
	if len(pathspecs) == 0 {
		return tree, nil
	}
	tmp, err := os.MkdirTemp("", "forge-verdict-index-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	env := append(os.Environ(), "GIT_INDEX_FILE="+filepath.Join(tmp, "index"))
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir, cmd.Env = dir, env
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(stderr.String()))
		}
		return strings.TrimSpace(stdout.String()), nil
	}
	if _, err := run("read-tree", tree); err != nil {
		return "", fmt.Errorf("the tree %s is not in this repository (fetch the commit first): %w", tree, err)
	}
	if _, err := run(append([]string{"rm", "--cached", "-r", "-q", "-f", "--ignore-unmatch", "--"}, pathspecs...)...); err != nil {
		return "", err
	}
	return run("write-tree")
}

// VerdictNotes is the notes store of one repository.
type VerdictNotes struct {
	// Dir is a directory in the repository (git runs there).
	Dir string
	// Remote is the remote shared verdicts are fetched from and pushed to;
	// "" keeps to the local notes ref.
	Remote string
	// Ref is the notes ref; "" is DefaultVerdictRef. A short name expands as
	// `git notes --ref` expands it (forge-ci-verdicts → refs/notes/…).
	Ref string
}

// NotesRef is the full ref name git gives a `--ref` value.
func NotesRef(ref string) string {
	switch {
	case ref == "":
		return DefaultVerdictRef
	case strings.HasPrefix(ref, "refs/notes/"):
		return ref
	case strings.HasPrefix(ref, "notes/"):
		return "refs/" + ref
	default:
		return "refs/notes/" + ref
	}
}

func (n VerdictNotes) ref() string { return NotesRef(n.Ref) }

// trackingRef holds the remote's notes as last fetched. It is a notes ref
// itself, so `git notes --ref` reads and merges it.
func (n VerdictNotes) trackingRef() string {
	return "refs/notes/forge-remotes/" + n.Remote + "/" + strings.TrimPrefix(n.ref(), "refs/notes/")
}

// ErrNoRemoteVerdicts is a fetch of a notes ref the remote does not have yet.
var ErrNoRemoteVerdicts = errors.New("the remote has no verdicts yet")

func (n VerdictNotes) git(ctx context.Context, stdin []byte, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = n.Dir
	if len(args) > 2 && args[0] == "notes" && (args[2] == "add" || args[2] == "merge") {
		cmd.Env = append(os.Environ(), identityEnv(ctx, n.Dir)...)
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), fmt.Errorf("git %s: %s", args[0], msg)
	}
	return stdout.String(), nil
}

// identityEnv names a committer for the notes commits when git has none
// configured (a CI job under `env -i`): a notes commit needs one, and its
// value carries no meaning.
func identityEnv(ctx context.Context, dir string) []string {
	cmd := exec.CommandContext(ctx, "git", "var", "GIT_COMMITTER_IDENT")
	cmd.Dir = dir
	if cmd.Run() == nil {
		return nil
	}
	return []string{
		"GIT_AUTHOR_NAME=forge ci", "GIT_AUTHOR_EMAIL=forge-ci@localhost",
		"GIT_COMMITTER_NAME=forge ci", "GIT_COMMITTER_EMAIL=forge-ci@localhost",
	}
}

// Fetch copies the remote's notes ref to the tracking ref. A remote that has
// no verdicts yet is not an error.
func (n VerdictNotes) Fetch(ctx context.Context) error {
	if n.Remote == "" {
		return nil
	}
	_, err := n.git(ctx, nil, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", n.Remote, "+"+n.ref()+":"+n.trackingRef())
	if err != nil && strings.Contains(err.Error(), "couldn't find remote ref") {
		_, _ = n.git(ctx, nil, "update-ref", "-d", n.trackingRef())
		return ErrNoRemoteVerdicts
	}
	return err
}

// Read is every record on tree, in the local notes and (with a remote) in
// what was last fetched. Lines this forge cannot read (another schema, a
// later version's) are skipped.
func (n VerdictNotes) Read(ctx context.Context, tree string) ([]VerdictRecord, error) {
	refs := []string{n.ref()}
	if n.Remote != "" {
		refs = append(refs, n.trackingRef())
	}
	seen := map[string]bool{}
	var out []VerdictRecord
	for _, ref := range refs {
		lines, err := n.noteLines(ctx, ref, tree)
		if err != nil {
			return nil, err
		}
		for _, line := range lines {
			if seen[line] {
				continue
			}
			seen[line] = true
			var rec VerdictRecord
			if json.Unmarshal([]byte(line), &rec) != nil || rec.Schema != VerdictSchema || rec.Tree != tree {
				continue
			}
			out = append(out, rec)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}

// noteLines is the non-empty lines of tree's note in ref; none when either
// does not exist.
func (n VerdictNotes) noteLines(ctx context.Context, ref, tree string) ([]string, error) {
	if _, err := n.git(ctx, nil, "rev-parse", "--verify", "--quiet", ref); err != nil {
		return nil, nil
	}
	out, err := n.git(ctx, nil, "notes", "--ref="+ref, "show", tree)
	if err != nil {
		if strings.Contains(err.Error(), "no note found") {
			return nil, nil
		}
		return nil, err
	}
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	return lines, nil
}

// Add writes recs into tree's note in the local notes ref, keeping the lines
// already there. The tree object need not exist locally.
func (n VerdictNotes) Add(ctx context.Context, tree string, recs []VerdictRecord) error {
	if len(recs) == 0 {
		return nil
	}
	var add []string
	for _, rec := range recs {
		rec.Schema, rec.Tree = VerdictSchema, tree
		line, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		add = append(add, string(line))
	}
	var err error
	for attempt := 0; attempt < 5; attempt++ {
		if err = n.addOnce(ctx, tree, add); err == nil || !strings.Contains(err.Error(), "lock") {
			return err
		}
		backoff(ctx, attempt)
	}
	return err
}

func (n VerdictNotes) addOnce(ctx context.Context, tree string, add []string) error {
	lines, err := n.noteLines(ctx, n.ref(), tree)
	if err != nil {
		return err
	}
	set := map[string]bool{}
	for _, l := range append(lines, add...) {
		set[l] = true
	}
	all := make([]string, 0, len(set))
	for l := range set {
		all = append(all, l)
	}
	// Sorted and unique: what cat_sort_uniq makes of a merge, so a note reads
	// the same however its lines arrived.
	sort.Strings(all)
	_, err = n.git(ctx, []byte(strings.Join(all, "\n")+"\n"), "notes", "--ref="+n.ref(), "add", "-f", "-F", "-", tree)
	return err
}

// Push publishes the local notes ref to the remote. A concurrent writer's
// push makes ours non-fast-forward: then fetch, merge theirs into ours by
// union and push again, a few times.
func (n VerdictNotes) Push(ctx context.Context) error {
	if n.Remote == "" {
		return errors.New("no remote to push verdicts to")
	}
	var err error
	for attempt := 0; attempt < 8; attempt++ {
		if attempt > 0 {
			backoff(ctx, attempt)
		}
		if merr := n.mergeRemote(ctx); merr != nil {
			return merr
		}
		_, err = n.git(ctx, nil, "push", "--quiet", "--no-verify", n.Remote, n.ref()+":"+n.ref())
		if err == nil || !rejected(err) {
			return err
		}
	}
	return fmt.Errorf("gave up after 8 attempts: %w", err)
}

// mergeRemote fetches the remote's notes and folds them into the local ref.
func (n VerdictNotes) mergeRemote(ctx context.Context) error {
	switch err := n.Fetch(ctx); {
	case errors.Is(err, ErrNoRemoteVerdicts):
		return nil
	case err != nil:
		return err
	}
	_, err := n.git(ctx, nil, "notes", "--ref="+n.ref(), "merge", "--quiet", "-s", "cat_sort_uniq", n.trackingRef())
	return err
}

func rejected(err error) bool {
	msg := err.Error()
	for _, s := range []string{"rejected", "non-fast-forward", "fetch first", "cannot lock ref", "failed to update ref", "stale info"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// backoff sleeps a jittered, growing interval (attempt 0 is ~50ms).
func backoff(ctx context.Context, attempt int) {
	d := time.Duration(50*(1<<min(attempt, 5))) * time.Millisecond
	d += time.Duration(rand.Int64N(int64(d)))
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

// ResolveTree is the tree id of a tree-ish (a commit, a ref, a tree). A full
// object id this repository does not have is taken as a tree id as given, so
// a caller can name a tree it never fetched.
func ResolveTree(ctx context.Context, dir, treeish string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "--quiet", treeish+"^{tree}")
	cmd.Dir = dir
	if out, err := cmd.Output(); err == nil {
		return strings.TrimSpace(string(out)), nil
	}
	if isObjectID(treeish) {
		return strings.ToLower(treeish), nil
	}
	return "", fmt.Errorf("%q names no tree in this repository", treeish)
}

func isObjectID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
