// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// makeOwn makes the directories a View's command writes when they are missing,
// from its root down and never through a link (mkdirBeneath).
func (v *View) makeOwn() error {
	for _, k := range v.Keep {
		if !k.Own {
			continue
		}
		for _, root := range v.Roots {
			if k.Path == root || !under(k.Path, root) {
				continue
			}
			if err := mkdirBeneath(root, k.Path); err != nil {
				return fmt.Errorf("making the command's own %s: %w", k.Path, err)
			}
		}
	}
	return nil
}

// viewDir is what the run directory calls the empty directory over Roots[i].
func viewDir(i int) string { return "view" + strconv.Itoa(i) }

// build empties the View's Roots and puts Keep back. Every kept path is opened
// before the first root is covered. A root is covered by a directory of the
// run directory, on disk: a build writes its caches there. What other mounts
// (mounts) show of a root is covered too, with nothing put back.
func (v *View) build(runDir string, mounts []mountInfo) error {
	if runDir == "" {
		return errors.New("`files: own` needs a run directory")
	}
	type held struct {
		Kept
		fd  int
		dir bool
	}
	var kept []held
	defer func() {
		for _, h := range kept {
			_ = unix.Close(h.fd)
		}
	}()
	for _, k := range v.Keep {
		fd, err := openNoLinks(k.Path)
		if errors.Is(err, unix.ENOENT) && !k.Own {
			continue
		}
		if err != nil {
			return fmt.Errorf("opening %s, which the command keeps: %w", k.Path, err)
		}
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			_ = unix.Close(fd)
			return fmt.Errorf("%s: %w", k.Path, err)
		}
		kept = append(kept, held{k, fd, st.Mode&unix.S_IFMT == unix.S_IFDIR})
	}

	for i, root := range v.Roots {
		over := filepath.Join(runDir, viewDir(i))
		if err := os.Mkdir(over, 0o755); err != nil {
			return fmt.Errorf("making an empty %s: %w", root, err)
		}
		if fi, err := os.Lstat(root); err != nil || !fi.IsDir() {
			continue // nothing there, and its parent is not the command's to change
		}
		if err := unix.Mount(over, root, "", unix.MS_BIND, ""); err != nil {
			return fmt.Errorf("emptying %s: %w", root, err)
		}
	}
	private := privateTmpPaths(mounts)
	for _, alias := range v.shownElsewhere(mounts) {
		if under(alias, private...) {
			continue // privateTmp covers it, and carries the command's own directory
		}
		if holdsAny(alias, v.Roots) {
			return fmt.Errorf("%s shows the user's files a second time and holds them too", alias)
		}
		if err := coverEmpty(alias); err != nil {
			return err
		}
		if err := sealCover(alias); err != nil {
			return err
		}
	}

	covers := append([]string(nil), v.Cover...)
	for _, h := range kept {
		for len(covers) > 0 && depthOf(covers[0]) <= depthOf(h.Path) {
			if err := coverEmpty(covers[0]); err != nil {
				return err
			}
			covers = covers[1:]
		}
		if err := h.place(h.fd, h.dir); err != nil {
			return err
		}
	}
	for _, c := range covers {
		if err := coverEmpty(c); err != nil {
			return err
		}
	}
	for _, c := range v.Cover {
		if err := sealCover(c); err != nil {
			return err
		}
	}
	if v.GitConfig != "" {
		if err := writeNew(v.GitConfigPath, v.GitConfig); err != nil {
			return fmt.Errorf("writing the command's git identity: %w", err)
		}
	}
	if err := os.MkdirAll(v.Dir, 0o755); err != nil {
		return fmt.Errorf("making the command's directory %s: %w", v.Dir, err)
	}
	return nil
}

// place binds the path open as fd back to where it was.
func (k Kept) place(fd int, dir bool) error {
	fail := func(err error) error { return fmt.Errorf("keeping %s for the command: %w", k.Path, err) }
	if _, err := os.Lstat(k.Path); err != nil {
		if err := os.MkdirAll(filepath.Dir(k.Path), 0o755); err != nil {
			return fail(err)
		}
		if dir {
			err = os.Mkdir(k.Path, 0o755)
		} else {
			err = writeNew(k.Path, "")
		}
		if err != nil {
			return fail(err)
		}
	}
	if err := unix.Mount("/proc/self/fd/"+strconv.Itoa(fd), k.Path, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return fail(err)
	}
	if k.ReadOnly {
		return makeReadOnly(k.Path)
	}
	return nil
}

func writeNew(path, content string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(content)
	return errors.Join(err, f.Close())
}

// shownElsewhere is where else, outside the Roots, mounts show a root or part
// of one: the whole disk mounted a second time, or a directory of a root
// bound to another place.
func (v *View) shownElsewhere(mounts []mountInfo) []string {
	out := aliasPaths(v.Roots, mounts)
	for _, root := range v.Roots {
		m, ok := owningMount(root, mounts)
		if !ok {
			continue
		}
		inFS := filepath.Join(m.root, strings.TrimPrefix(root, strings.TrimSuffix(m.mountPoint, "/")))
		for _, o := range mounts {
			if o.devMajMin == m.devMajMin && under(o.root, inFS) {
				out = append(out, o.mountPoint)
			}
		}
	}
	return filterPaths(dedupe(out), func(p string) bool { return !under(p, v.Roots...) })
}

// privateTmpPaths is every path of the directories a command has its own of.
func privateTmpPaths(mounts []mountInfo) []string {
	var out []string
	for _, t := range privateTmpTargets(mounts) {
		out = append(out, t.targets...)
	}
	return out
}

// absentElsewhere is what a command with this View does not see outside its
// Roots, and its own directory in there, for the file tools, which run without
// the sandbox: they would read the machine's /tmp where the command has its own.
func (v *View) absentElsewhere() (absent, own []string, err error) {
	mounts, err := readMounts()
	if err != nil {
		return nil, nil, err
	}
	for _, t := range privateTmpTargets(mounts) {
		if name := ownTmpDir(t.targets[0], canonicalDir(os.TempDir()), v.Dir); name != "" {
			own = append(own, filepath.Join(t.targets[0], name))
		}
	}
	return append(v.shownElsewhere(mounts), privateTmpPaths(mounts)...), own, nil
}

const coverFlags = unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC

// coverEmpty puts an empty directory over dir, if there is one. sealCover makes
// it read-only, once what is kept inside it is in place.
func coverEmpty(dir string) error {
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return nil
	}
	if err := unix.Mount("tmpfs", dir, "tmpfs", coverFlags, "size=64k,mode=0755"); err != nil {
		return fmt.Errorf("covering %s: %w", dir, err)
	}
	return nil
}

func sealCover(dir string) error {
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return nil
	}
	if err := unix.Mount("", dir, "", unix.MS_REMOUNT|unix.MS_BIND|unix.MS_RDONLY|coverFlags, ""); err != nil {
		return fmt.Errorf("making the empty %s read-only: %w", dir, err)
	}
	return nil
}

// openNoLinks opens path, a real one, following no link on the way: one put in
// place of a directory since the plan was made fails.
func openNoLinks(path string) (int, error) {
	fd, err := unix.Open("/", unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	names := strings.FieldsFunc(path, func(r rune) bool { return r == '/' })
	for i, name := range names {
		flags := unix.O_PATH | unix.O_NOFOLLOW | unix.O_CLOEXEC
		if i < len(names)-1 {
			flags |= unix.O_DIRECTORY // a link is none: ENOTDIR
		}
		next, err := unix.Openat(fd, name, flags, 0)
		_ = unix.Close(fd)
		if err != nil {
			return -1, err
		}
		fd = next
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT == unix.S_IFLNK {
		_ = unix.Close(fd)
		return -1, errors.Join(err, unix.ELOOP)
	}
	return fd, nil
}

// report tells the command, on its stderr, what the View kept from it: the git
// directory that is not its checkout's, before it starts.
func (v *View) report() {
	if v.Foreign != "" {
		fmt.Fprintf(os.Stderr, "credsandbox: this checkout names the git directory %s, which does not name this checkout, so git does not work here. "+
			"`git worktree repair` from that repository, or a fresh checkout, fixes it.\n", v.Foreign)
	}
}

// reportDiscarded tells the command what it wrote in the user's cache
// directories outside its own files, and what a missing path may mean when the
// command failed.
func (v *View) reportDiscarded(runDir string, code int) {
	placed := map[string]bool{}
	for _, k := range v.Keep {
		placed[k.Path] = true
	}
	for i, root := range v.Roots {
		over := filepath.Join(runDir, viewDir(i))
		for _, cache := range v.Caches {
			rel, err := filepath.Rel(root, cache)
			if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
				continue
			}
			n, first := 0, ""
			_ = filepath.WalkDir(filepath.Join(over, rel), func(path string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				at, _ := filepath.Rel(over, path)
				if at = filepath.Join(root, at); placed[at] {
					return nil
				}
				if n == 0 {
					first = at
				}
				n++
				return nil
			})
			if n > 0 {
				fmt.Fprintf(os.Stderr, "credsandbox: discarded %d file(s) this command wrote under %s (%s, ...): with `files: own` only its own files last. "+
					"A run node keeps a directory there by naming it in writable_checkouts.\n", n, cache, first)
			}
		}
	}
	if code != 0 {
		_, _ = os.Stderr.WriteString(ownFilesNotice)
	}
}
