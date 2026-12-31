// Copyright (c) 2026 Reliant Labs

package credsandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

// The file tools of a credentials-none agent.
//
// The sandbox limits what the agent's commands see and change. Its file tools
// run in the daemon itself, so they apply the same plan here, on every
// platform:
//
//   - a read is refused where the sandbox makes the path absent (Plan.Hide),
//     and in another process's directory under /proc, which it replaces;
//   - a write is allowed only in the call's own checkouts and working
//     directory, the hand-offs its workflow bound (writable_checkouts), and
//     the chat's scratch directory, and never in what the plan keeps read-only
//     inside those. That is narrower than the sandbox, which leaves the rest
//     of the home writable. The machine's /tmp is not among them: a sandboxed
//     command has a private one.
//
// With `files: own` (FileScope.OwnFiles) a read is also refused outside the
// agent's own files and what its workflow named (View), and it may write only
// its own.
//
// All are judged on the file that was opened, not on the path that was asked
// for, so a symlink leads a tool nowhere its path could not.

// ErrFileScope is the sentinel for a file tool refused by its agent's scope.
var ErrFileScope = errors.New("refused for this agent, which runs with `credentials: none`")

// place is one path a rule names, by its real path and, when it exists, its
// identity: a case-insensitive volume or a second mount of the same disk
// reaches it under another spelling.
type place struct {
	path string
	info os.FileInfo
}

func placeOf(path string) place {
	p := place{path: canonicalDir(path)}
	p.info, _ = os.Stat(p.path)
	return p
}

// chainOf lists the real path and its parents, the path first.
func chainOf(real string) []place {
	var out []place
	for p := real; ; p = filepath.Dir(p) {
		info, _ := os.Stat(p)
		out = append(out, place{path: p, info: info})
		if filepath.Dir(p) == p {
			return out
		}
	}
}

// deepest is the longest of chain's paths that is one of places, or "".
func deepest(chain, places []place) string {
	for _, a := range chain {
		for _, p := range places {
			if a.path == p.path || (a.info != nil && p.info != nil && os.SameFile(a.info, p.info)) {
				return a.path
			}
		}
	}
	return ""
}

// maxLinks is how many symlinks realOf follows; a path through more is one no
// open resolves either.
const maxLinks = 255

// realOf is where path leads: absolute, every symlink on it followed as the
// kernel follows them, one to something that does not exist included (a write
// through it would make the target).
func realOf(path string) string {
	if !filepath.IsAbs(path) {
		wd, _ := os.Getwd()
		path = wd + string(filepath.Separator) + path
	}
	split := func(p string) (string, []string) {
		vol := filepath.VolumeName(p)
		return vol + string(filepath.Separator), strings.FieldsFunc(p[len(vol):], func(r rune) bool { return r < 0x80 && os.IsPathSeparator(uint8(r)) })
	}
	cur, rest := split(path)
	for links := 0; len(rest) > 0; {
		name := rest[0]
		rest = rest[1:]
		switch name {
		case ".":
			continue
		case "..":
			cur = filepath.Dir(cur)
			continue
		}
		next := filepath.Join(cur, name)
		target, err := os.Readlink(next)
		if err != nil || links >= maxLinks {
			cur = next
			continue
		}
		links++
		at, names := split(target)
		if filepath.IsAbs(target) {
			cur = at
		}
		rest = append(names, rest...)
	}
	return canonicalDir(cur)
}

// FileRules is what one call's file tools may read and write.
type FileRules struct {
	hidden []place
	// own are the directories the call may write even inside a read-only one:
	// its checkouts, its hand-offs, the chat's scratch.
	own []place
	// dir is the call's working directory, writable except for what is
	// read-only in it; nil when it is the home or above it.
	dir *place
	// readOnly is what the plan keeps from changing, and carved what the plan makes writable
	// again inside it.
	readOnly, carved []place

	// With `files: own`: absent are the directories that are empty for the
	// call, kept the paths in them it sees all the same, by path only (the
	// sandbox shows them nowhere else), and covered what stays empty in those.
	absent, covered []place
	kept            []string
	// refusal is why the call may touch nothing: its own files cannot be told.
	refusal error
}

// FileRulesFor is the rules for a call with scope s on this machine, in the
// environment a credentials-none command of its would get.
func FileRulesFor(ctx context.Context, s *daemonpolicy.FileScope) *FileRules {
	home, _ := os.UserHomeDir()
	return fileRules(s, home, daemonpolicy.ChildEnv(ctx, nil, daemonpolicy.CredentialsNone))
}

func fileRules(s *daemonpolicy.FileScope, home string, env []string) *FileRules {
	r := &FileRules{}
	if s.OwnFiles {
		r.ownFiles(s, home, env)
		return r
	}
	if !filepath.IsAbs(s.Dir) {
		// No working directory: PlanFor would take the daemon's own. Only the
		// scratch directory is left to write.
		r.hidden = hiddenPlaces(DefaultPlan())
		r.addScratch(home, s.ChatID)
		return r
	}
	plan := PlanFor(s.Dir, env, scopeWritable(s))
	r.protect(plan)

	cwd := canonicalDir(s.Dir)
	// The home, or anything above it, is no checkout to write in, though it
	// may be one (a dotfiles repository).
	holdsHome := func(p string) bool { return home != "" && under(canonicalDir(home), p) }
	for _, p := range ownCheckouts(cwd, home) {
		if !holdsHome(p) {
			r.own = append(r.own, placeOf(p))
		}
	}
	if !holdsHome(cwd) {
		d := placeOf(cwd)
		r.dir = &d
	}
	for _, w := range scopeWritable(s).Paths {
		// One the plan rejects also keeps the agent's commands from running
		// (Wrap).
		if w = canonicalDir(w); !under(w, plan.Rejected...) {
			r.own = append(r.own, placeOf(w))
		}
	}
	r.addScratch(home, s.ChatID)
	return r
}

// protect takes from plan what it hides and what it keeps read-only.
func (r *FileRules) protect(plan Plan) {
	r.hidden = hiddenPlaces(plan)
	// A sealed path is one the sandbox lets no command create for real.
	for _, p := range append(append(append([]string(nil), plan.ReadOnly...), plan.Seal...), plan.Conflicts...) {
		r.readOnly = append(r.readOnly, placeOf(p))
	}
	for _, p := range plan.Writable {
		r.carved = append(r.carved, placeOf(p))
	}
}

// ownFiles is the rules of a call with `files: own`: what a command of the same
// agent sees and may write.
func (r *FileRules) ownFiles(s *daemonpolicy.FileScope, home string, env []string) {
	at := *s
	if !filepath.IsAbs(at.Dir) {
		// No working directory: only its scratch is left.
		at.Dir = agentScratch(home, s.ChatID, s.ThreadID)
	}
	if at.Dir == "" {
		r.refusal = fmt.Errorf("%w: with `files: own` it needs a directory of its own, and this call has none", ErrFileScope)
		return
	}
	plan := PlanFor(at.Dir, env, scopeWritable(&at))
	if refusal := plan.ownFilesRefusal(); refusal != "" {
		r.refusal = fmt.Errorf("%w: %s", ErrFileScope, refusal)
		return
	}
	absent, own, err := plan.View.absentElsewhere()
	if err != nil {
		r.refusal = fmt.Errorf("%w: `files: own` cannot be provided on this machine: %w", ErrFileScope, err)
		return
	}
	r.protect(plan)
	for _, p := range append(absent, plan.View.Roots...) {
		r.absent = append(r.absent, placeOf(p))
	}
	for _, p := range plan.View.Cover {
		r.covered = append(r.covered, placeOf(p))
	}
	for _, k := range plan.View.Keep {
		r.kept = append(r.kept, k.Path)
		switch {
		case k.ReadOnly:
			r.readOnly = append(r.readOnly, place{path: k.Path}) // also inside its own checkout
		case k.Own && !under(k.Path, plan.Rejected...):
			r.own = append(r.own, place{path: k.Path})
		}
	}
	for _, p := range own {
		r.kept, r.own = append(r.kept, p), append(r.own, place{path: p})
	}
	// A directory of its own that is in none of those: /opt, a container's
	// /workspace.
	if dir := placeOf(at.Dir); dir.path != "/" && !holdsAny(dir.path, plan.View.Roots) && deepest(chainOf(dir.path), r.absent) == "" {
		r.dir = &dir
	}
}

// missing reports whether the path of chain is none of the files a call with
// `files: own` sees.
func (r *FileRules) missing(chain []place) bool {
	if r.refusal != nil {
		return true
	}
	kept := ""
	for _, a := range chain {
		if slices.Contains(r.kept, a.path) {
			kept = a.path
			break
		}
	}
	// The deepest of them says: a directory in /tmp that is the command's own
	// may hold one that is empty, which may hold a kept one again.
	return len(deepest(chain, r.absent)) > len(kept) || len(deepest(chain, r.covered)) > len(kept)
}

// scopeWritable is what the agent's shell is declared to write, absolute.
func scopeWritable(s *daemonpolicy.FileScope) Writable {
	w := Writable{HandOffsOnly: true}
	if s.OwnFiles {
		w.Files = &OwnFiles{Readable: s.Readable, Scratch: AgentScratch(s.ChatID, s.ThreadID)}
	}
	for _, p := range s.WritableCheckouts {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(s.Dir, p)
		}
		w.Paths = append(w.Paths, p)
	}
	return w
}

// addScratch adds ~/.reliant/scratch/<chat>, where the agent's prompt sends
// it. The last two names are not resolved, so a link put in place of the
// chat's directory is not followed out of it.
func (r *FileRules) addScratch(home, chatID string) {
	if home == "" || chatID == "" || chatID == "." || chatID == ".." || strings.ContainsAny(chatID, `/\`) {
		return
	}
	r.own = append(r.own, place{path: filepath.Join(canonicalDir(filepath.Join(home, ".reliant")), "scratch", chatID)})
}

func hiddenPlaces(plan Plan) []place {
	var out []place
	for _, h := range plan.Hide {
		p := placeOf(h)
		if p.info != nil && p.info.Mode()&os.ModeCharDevice != 0 {
			continue // the null device, over what the host hid itself
		}
		out = append(out, p)
	}
	return out
}

func (r *FileRules) hides(chain []place) bool {
	return deepest(chain, r.hidden) != "" || inProcess(chain[0].path)
}

// inProcess reports whether real is in a process's directory under /proc: the
// environment and memory of the daemon and every command on the machine.
func inProcess(real string) bool {
	rest, ok := strings.CutPrefix(real, "/proc/")
	pid, _, _ := strings.Cut(rest, "/")
	_, err := strconv.Atoi(pid)
	return ok && err == nil
}

// writableRoot is the directory that makes the path of chain writable, or "".
func (r *FileRules) writableRoot(chain []place) string {
	if r.hides(chain) || r.missing(chain) {
		return ""
	}
	own := deepest(chain, r.own)
	if ro := deepest(chain, r.readOnly); ro != "" &&
		len(own) < len(ro) && len(deepest(chain, r.carved)) < len(ro) {
		return ""
	}
	if own == "" && r.dir != nil {
		return deepest(chain, []place{*r.dir})
	}
	return own
}

// CheckRead refuses a path the call may not read.
func (r *FileRules) CheckRead(path string) error {
	return r.readable(path, chainOf(realOf(path)))
}

// readable refuses path, which really is chain's, when the call may not read it.
func (r *FileRules) readable(path string, chain []place) error {
	switch {
	case r.refusal != nil:
		return r.refusal
	case r.missing(chain):
		return ownReadRefusal(path)
	case r.hides(chain):
		return readRefusal(path)
	}
	return nil
}

// CheckReadTree is CheckRead for everything under path too.
func (r *FileRules) CheckReadTree(path string) error {
	if err := r.CheckRead(path); err != nil {
		return err
	}
	root := []place{placeOf(realOf(path))}
	for _, h := range r.hidden {
		if h.info != nil && deepest(chainOf(h.path), root) != "" {
			return readRefusal(path)
		}
	}
	for _, a := range append(append([]place(nil), r.absent...), r.covered...) {
		if a.info != nil && deepest(chainOf(a.path), root) != "" {
			return ownReadRefusal(path)
		}
	}
	return nil
}

// CheckRewrite refuses a file that exists and that Target and Open would.
func (r *FileRules) CheckRewrite(path string) error {
	t, err := r.Target(path)
	if err != nil {
		return err
	}
	defer t.Close()
	f, err := t.Open()
	if err != nil {
		return err
	}
	return f.Close()
}

// CheckWrite refuses a path the call may not write.
func (r *FileRules) CheckWrite(path string) error {
	if real := realOf(path); r.writableRoot(chainOf(real)) == "" {
		return r.writeRefusal(path, real)
	}
	return nil
}

func readRefusal(path string) error {
	return fmt.Errorf("%w: %s holds credentials, which its tools do not read. Work without it", ErrFileScope, path)
}

// ownReadRefusal is the refusal of a path outside the agent's own files. It
// does not say whether there is anything.
func ownReadRefusal(path string) error {
	return fmt.Errorf("%w: it sees only its own files (`files: own`), and %s is not one of them. "+
		"Work without it, or say that the workflow has to name it in `readable`", ErrFileScope, path)
}

// writeRefusal says where the call may write, so that the model goes there
// instead of trying again.
func (r *FileRules) writeRefusal(path, real string) error {
	if r.refusal != nil {
		return r.refusal
	}
	var places []string
	if r.dir != nil {
		places = append(places, r.dir.path)
	}
	for _, p := range r.own {
		places = append(places, p.path)
	}
	where := "It may write nowhere on this machine"
	if places = dedupe(places); len(places) > 0 {
		where = "It may write in " + strings.Join(places, ", ") + " (except files that are read-only there); use one of those"
	}
	at := path
	if real != filepath.Clean(path) {
		at += " (really " + real + ")"
	}
	return fmt.Errorf("%w: it may not write %s, and trying again will not change that. %s", ErrFileScope, at, where)
}

// OpenRead opens path for reading. The caller reads the file it returns and
// never opens the path again.
func (r *FileRules) OpenRead(path string) (*os.File, error) {
	// Before the open too, so that a hidden path that does not exist is
	// refused like one that does.
	if err := r.CheckRead(path); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	real, err := openedPath(f, path)
	if err == nil {
		err = r.readable(path, chainOf(real))
	}
	if err == nil {
		var info os.FileInfo
		info, err = f.Stat()
		// A regular file's other name may be inside a hidden directory.
		// Judge the held file, not just its allowed pathname.
		if err == nil && info.Mode().IsRegular() && hasOtherLinks(f) {
			err = fmt.Errorf("%w: %s is hard-linked, so another name could be inside a credential store", ErrFileScope, path)
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// openedPath is where f, opened by path, really is.
func openedPath(f *os.File, path string) (string, error) {
	real := realOf(path)
	if runtime.GOOS == "linux" {
		if p, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(int(f.Fd()))); err == nil && filepath.IsAbs(p) {
			real = p
		}
	}
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	if ri, err := os.Stat(real); err != nil || !os.SameFile(fi, ri) {
		return "", fmt.Errorf("%w: %s changed while it was opened", ErrFileScope, path)
	}
	return real, nil
}

// WriteTarget is a path the call may write, held by the directory that allows
// it: nothing done through it leaves that directory (os.Root).
type WriteTarget struct {
	rules *FileRules
	path  string
	root  *os.Root
	rel   string
}

// Target is path as something to write, or the refusal.
func (r *FileRules) Target(path string) (*WriteTarget, error) {
	real := realOf(path)
	dir := r.writableRoot(chainOf(real))
	if dir == "" {
		return nil, r.writeRefusal(path, real)
	}
	rel, err := filepath.Rel(dir, real)
	if err != nil {
		return nil, r.writeRefusal(path, real)
	}
	// The scratch directory or a hand-off may not exist yet.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	// The directory opened is the one that was judged, not a link put in its
	// place since.
	held, err := root.Open(".")
	if err == nil {
		var at string
		if at, err = openedPath(held, dir); err == nil && at != dir {
			err = r.writeRefusal(path, at)
		}
		_ = held.Close()
	}
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	return &WriteTarget{rules: r, path: path, root: root, rel: rel}, nil
}

// Close releases the directory.
func (t *WriteTarget) Close() { _ = t.root.Close() }

// MkdirAll makes the target a directory, with its parents.
func (t *WriteTarget) MkdirAll() error {
	dir, err := t.makeDirs(t.rel)
	if err != nil {
		return err
	}
	return dir.Close()
}

// directoryPath authorizes the directory actually held, not a pathname that
// another process can replace with a link before the next operation.
func (t *WriteTarget) directoryPath(dir *os.Root) (string, error) {
	f, err := dir.Open(".")
	if err != nil {
		return "", err
	}
	defer f.Close()
	real, err := openedPath(f, dir.Name())
	if err == nil && t.rules.writableRoot(chainOf(real)) == "" {
		err = t.rules.writeRefusal(t.path, real)
	}
	return real, err
}

// makeDirs walks one component at a time. Each mutation is relative to a held,
// authorized parent; a symlink swapped into a previously checked ancestor can
// neither redirect that mutation nor bypass the read-only descendants of root.
// The caller owns the returned directory.
func (t *WriteTarget) makeDirs(rel string) (*os.Root, error) {
	dir, err := t.root.OpenRoot(".")
	if err != nil {
		return nil, err
	}
	for _, name := range strings.Split(rel, string(filepath.Separator)) {
		if name == "." || name == "" {
			continue
		}
		at, err := t.directoryPath(dir)
		if err != nil {
			_ = dir.Close()
			return nil, err
		}
		next, err := dir.OpenRoot(name)
		if errors.Is(err, os.ErrNotExist) {
			// Check the prospective child too: a protected subtree may not
			// exist yet. Mkdir never follows a link installed at name.
			if err = t.rules.CheckWrite(filepath.Join(at, name)); err == nil {
				err = dir.Mkdir(name, 0o755)
				if err == nil || errors.Is(err, os.ErrExist) {
					next, err = dir.OpenRoot(name)
				}
			}
		}
		_ = dir.Close()
		if err != nil {
			return nil, err
		}
		dir = next
	}
	if _, err := t.directoryPath(dir); err != nil {
		_ = dir.Close()
		return nil, err
	}
	return dir, nil
}

// Create makes the target and its parents and opens it for writing. It fails
// with fs.ErrExist where something is there.
func (t *WriteTarget) Create() (*os.File, error) {
	dir, err := t.makeDirs(filepath.Dir(t.rel))
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	name := filepath.Base(t.rel)
	at, err := t.directoryPath(dir)
	if err != nil {
		return nil, err
	}
	if err := t.rules.CheckWrite(filepath.Join(at, name)); err != nil {
		return nil, err
	}
	return t.openAt(dir, name, os.O_CREATE|os.O_EXCL)
}

// Open opens the target, a file that exists, for reading and writing. Its
// content is untouched.
func (t *WriteTarget) Open() (*os.File, error) { return t.open(0) }

func (t *WriteTarget) open(flag int) (*os.File, error) {
	return t.openAt(t.root, t.rel, flag)
}

func (t *WriteTarget) openAt(dir *os.Root, name string, flag int) (*os.File, error) {
	f, err := dir.OpenFile(name, os.O_RDWR|flag, 0o644)
	if err != nil {
		return nil, err
	}
	// A link put on the way since Target looked can still lead to something
	// read-only inside the directory.
	fi, err := f.Stat()
	if err == nil && !fi.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a regular file", t.path)
	}
	if err == nil && hasOtherLinks(f) {
		err = fmt.Errorf("%w: %s is hard-linked, so a write to it could change a file somewhere else. "+
			"To edit it, first replace it with a copy of its own in the shell (cp it to a new name, then mv that over it)", ErrFileScope, t.path)
	}
	if err == nil {
		var real string
		if real, err = openedPath(f, t.path); err == nil && t.rules.writableRoot(chainOf(real)) == "" {
			err = t.rules.writeRefusal(t.path, real)
		}
	}
	if err != nil {
		_ = f.Close()
		if flag&os.O_CREATE != 0 {
			_ = dir.Remove(name)
		}
		return nil, err
	}
	return f, nil
}

// Remove removes the target, for a caller whose write to the file it had just
// created failed.
func (t *WriteTarget) Remove() { _ = t.root.Remove(t.rel) }

// WrapForFileScope is Wrap, with `credentials: none` and its environment, for a
// command a tool starts by itself on behalf of an agent whose scope is on ctx
// (WrapNoNetwork where its shell has no network); without a scope cmd is left
// alone. Call Release once cmd has started.
func WrapForFileScope(ctx context.Context, cmd *exec.Cmd) error {
	s := daemonpolicy.FileScopeFromContext(ctx)
	if s == nil {
		return nil
	}
	cmd.Env = daemonpolicy.ChildEnv(ctx, nil, daemonpolicy.CredentialsNone)
	wrap := Wrap
	if s.NoNetwork {
		wrap = WrapNoNetwork
	}
	if refusal := wrap(cmd, daemonpolicy.CredentialsNone, scopeWritable(s)); refusal != "" {
		return errors.New(refusal)
	}
	return nil
}

// OpenFileRead returns the authorized handle, never a path to reopen.
func OpenFileRead(ctx context.Context, path string) (*os.File, error) {
	if s := daemonpolicy.FileScopeFromContext(ctx); s != nil {
		return FileRulesFor(ctx, s).OpenRead(path)
	}
	return os.Open(path)
}

// CheckFileRead is CheckRead under the scope on ctx, for a tool that opens
// files itself. nil when ctx carries none.
func CheckFileRead(ctx context.Context, path string) error {
	s := daemonpolicy.FileScopeFromContext(ctx)
	if s == nil {
		return nil
	}
	return FileRulesFor(ctx, s).CheckRead(path)
}

// CheckFileWalk is CheckFileRead for a tool that reads everything under path:
// with `files: own`, a directory that holds files the agent does not see is
// refused too.
func CheckFileWalk(ctx context.Context, path string) error {
	if s := daemonpolicy.FileScopeFromContext(ctx); s != nil && s.OwnFiles {
		return FileRulesFor(ctx, s).CheckReadTree(path)
	}
	return CheckFileRead(ctx, path)
}

// CheckFileWrite is CheckFileRead for a write.
func CheckFileWrite(ctx context.Context, path string) error {
	s := daemonpolicy.FileScopeFromContext(ctx)
	if s == nil {
		return nil
	}
	return FileRulesFor(ctx, s).CheckWrite(path)
}
