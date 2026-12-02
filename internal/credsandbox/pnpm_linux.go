// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// pnpm's store, on the command's own mount.
//
// pnpm installs a package once, into its store, and hard-links every file of
// it into each project's node_modules. link(2) refuses to cross a mount point
// (EXDEV) even within one filesystem, and the sandbox makes mount points: it
// hides the credentials in the home and in ~/.reliant by rebuilding those
// directories, so each of their entries (~/.local, ~/projects,
// ~/.reliant/worktrees, ~/.reliant/scratch) is a bind mount of its own. A
// store named in the environment (a cloud workspace sets
// pnpm_config_store_dir=~/.local/share/pnpm/store for every command) is then
// on another mount from every checkout, and pnpm silently COPIES every file of
// every package into node_modules: on one build machine, tens of GiB of
// private copies beside a store of a few.
//
// So when the store the environment names is on another mount of the same
// filesystem as the command's working directory, the command is pointed at the
// store at the root of its own mount instead: <mount>/.pnpm-store, the one
// pnpm itself picks there when nothing names a store. Every worktree shares
// one (~/.reliant/worktrees/.pnpm-store), every scratch directory another, so
// each install after the first on that mount links rather than copies.
//
// Left alone: a store on the command's own mount (it links already), one on
// another filesystem (nothing ever linked there), a mount that is read-only,
// not the user's, or a checkout itself (the store would sit in its working
// tree, as untracked files), and an environment that names no store (pnpm
// then makes the same choice by itself).
//
// The shared store is private to the command besides (pnpmStores): an overlay,
// a filesystem of its own, so the command could not link from it or add to it
// for a later run anyway. It is judged by the filesystem the overlay covers,
// so the command is moved onto its own mount's store just as before, and the
// overlay costs no copies. A credentialed command installs from stores of its
// own, which no write through a hard link can reach
// (pnpm_credentialed_linux.go).

// pnpmStoreDirName is the store pnpm makes at the root of a mount when it
// cannot hard-link to the one in its home directory.
const pnpmStoreDirName = ".pnpm-store"

// pnpmStoreEnv is env with pnpm's store moved onto dir's mount when the store
// it names is on another mount of the same filesystem (see above). mounts is
// the sandbox's mount table, as the command will see it, and private the
// directories it sees through a private overlay.
func pnpmStoreEnv(env []string, dir string, mounts []mountInfo, private []string) []string {
	name, store := "", ""
	for _, v := range pnpmStoreVars {
		if s := envValue(env, v); s != "" {
			name, store = v, s
			break
		}
	}
	if store == "" || !filepath.IsAbs(store) || !filepath.IsAbs(dir) {
		return env
	}
	root, ok := pnpmStoreRoot(canonicalDir(store), canonicalDir(dir), mounts, private)
	if !ok {
		return env
	}
	next := filepath.Join(root, pnpmStoreDirName)
	for _, v := range pnpmStoreVars {
		if envValue(env, v) != "" {
			env = setEnv(env, v, next)
		}
	}
	// node_modules installed from the other store records it, and pnpm
	// removes and reinstalls a node_modules whose store moved. Without a
	// terminal to confirm that on, older pnpm releases refuse instead
	// (ERR_PNPM_ABORTED_REMOVE_MODULES_DIR_NO_TTY): say yes for them, unless
	// the command already says something.
	prefix := strings.TrimSuffix(name, "store_dir")
	if envValue(env, "pnpm_config_confirm_modules_purge") == "" && envValue(env, "npm_config_confirm_modules_purge") == "" {
		env = append(env, prefix+"confirm_modules_purge=false")
	}
	return env
}

// pnpmStoreRoot is the root of dir's mount, where pnpm's store belongs when
// store is on another mount of the same filesystem, or false when the store
// stays where it is.
func pnpmStoreRoot(store, dir string, mounts []mountInfo, private []string) (string, bool) {
	sm, ok := owningMount(store, mounts)
	if !ok {
		return "", false
	}
	// A private store's files are on the filesystem its overlay covers: the
	// mount the overlay is mounted on.
	disk := sm
	if under(store, private...) {
		for _, m := range mounts {
			if m.id == sm.parent && m.id != "" {
				disk = m
			}
		}
	}
	dm, ok := owningMount(dir, mounts)
	if !ok || dm.mountPoint == sm.mountPoint || dm.devMajMin != disk.devMajMin {
		return "", false
	}
	root := dm.mountPoint
	if root == "/" || hasMountOption(dm.options, "ro") {
		return "", false
	}
	if _, err := os.Lstat(filepath.Join(root, ".git")); err == nil {
		return "", false
	}
	fi, err := os.Stat(root)
	if err != nil || !fi.IsDir() {
		return "", false
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
		return "", false
	}
	return root, true
}

func hasMountOption(options, want string) bool {
	for _, o := range strings.Split(options, ",") {
		if o == want {
			return true
		}
	}
	return false
}
