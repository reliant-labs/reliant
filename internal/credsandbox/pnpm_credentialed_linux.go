// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"os"
	"path/filepath"
	"strings"
)

// pnpm's stores for a CREDENTIALED command (Reliant bug a76f2be8).
//
// A credentials-none command cannot write pnpm's shared store (pnpmStores
// makes it a private overlay), but it can still change the store's files: a
// hard link is the same file under two names, and pnpm hard-links every file
// it installs from the store into node_modules. A credentialed install into a
// checkout the command may write (its worktree, a scratch clone) leaves files
// there that ARE the store's; writing one in place (`>>`, not a replace by
// rename) changes the store's copy, and `touch -r` restores the mtime pnpm's
// integrity check looks at. Every later install linked or copied from that
// store then carries it, the shared checkouts included. No mount layout can
// stop it: the write goes through the checkout's own, writable, mount.
//
// So where the sandbox is in force, a credentialed command never installs
// from the store a sandboxed command can reach through such a link:
//
//   - where every credentials-none command may write anyway (a Reliant
//     worktree, a scratch directory, a plain directory of the home such as
//     ~/code: writableToEverySandbox), it hard-links from the link store,
//     pnpmLinkStoreRel in the credentialed scratch. A write through one of
//     those links changes only files in trees a sandboxed command could
//     write directly, so it reaches nothing new; installs keep linking, and
//     cost no disk;
//   - anywhere else (a shared project checkout, the main checkout behind a
//     linked worktree, the home's hidden directories, outside the home) it
//     copies, from the copy store, pnpmCopyStoreRel. Nothing is ever linked
//     from that store, so no write anywhere can reach it, and what it puts in
//     a shared checkout is what it downloaded.
//
// Both stores are in the credentialed scratch (CredScratchDir), which a
// credentials-none command cannot see, so it cannot plant a file in either or
// a link through which pnpm would write elsewhere. The machine's old store
// (~/.local/share/pnpm/store) is no longer installed from: a node_modules that
// records it is reinstalled from the new store at its next install (pnpm
// purges a node_modules whose store moved), which also removes the links into
// the old store that an older daemon's installs left in it.
//
// The choice is made from the command's working directory, the only place it
// is known; a credentialed command that starts in a worktree and installs in
// a shared checkout links from the link store there. A credentialed command
// trusts the tree it works in, as every credentialed step in a checkout a
// sandboxed command may write does already.

// pnpmLinkStoreRel and pnpmCopyStoreRel are the credentialed commands' pnpm
// stores, under CredScratchDir.
const (
	pnpmLinkStoreRel = "pnpm/link-store"
	pnpmCopyStoreRel = "pnpm/copy-store"
)

// credentialedPnpmEnv is env for a credentialed command started in dir (empty:
// this process's directory), with pnpm's store chosen as above. Wrap calls it
// only where the sandbox is in force and the credentialed scratch is the
// daemon's.
func credentialedPnpmEnv(env []string, dir string) []string {
	home, _ := os.UserHomeDir()
	if dir == "" {
		dir, _ = os.Getwd()
	}
	return credentialedPnpmStoreEnv(env, dir, home, managedProjectsDir, CredScratchDir())
}

func credentialedPnpmStoreEnv(env []string, dir, home, projectsDir, credScratch string) []string {
	if home == "" || credScratch == "" || !filepath.IsAbs(dir) {
		return env
	}
	dir, home, credScratch = canonicalDir(dir), canonicalDir(home), canonicalDir(credScratch)
	if projectsDir != "" {
		projectsDir = canonicalDir(projectsDir)
	}
	if writableToEverySandbox(dir, home, projectsDir) {
		return withPnpmStore(env, filepath.Join(credScratch, pnpmLinkStoreRel))
	}
	env = withPnpmStore(env, filepath.Join(credScratch, pnpmCopyStoreRel))
	// clone-or-copy: a reflink where the filesystem has them (btrfs, XFS),
	// which shares no inode either, else a copy. A setting that already
	// never links is kept.
	switch pnpmSetting(env, "package_import_method") {
	case "clone", "copy", "clone-or-copy":
		return env
	}
	return setPnpmSetting(env, "package_import_method", "clone-or-copy")
}

// writableToEverySandbox reports whether every credentials-none command on
// this machine may write dir (plan.go): a Reliant worktree, a scratch
// directory, or a plain entry of the home, apart from the shared project
// checkouts and the main checkout behind a linked worktree, which are
// read-only to every command but their own.
func writableToEverySandbox(dir, home, projectsDir string) bool {
	rel, err := filepath.Rel(home, dir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	switch {
	case parts[0] == ".reliant":
		// Of the daemon's own tree, only the worktrees and the scratch
		// directories: its config is read-only to the sandbox, and the
		// credentialed scratch hidden from it.
		if len(parts) < 2 || (parts[1] != "worktrees" && parts[1] != "scratch") {
			return false
		}
	case strings.HasPrefix(parts[0], "."):
		// The home's config and caches: what is there is config or a cache
		// the sandbox keeps private, not a checkout of anyone's.
		return false
	}
	if projectsDir != "" && (under(dir, projectsDir) || under(projectsDir, dir)) {
		return false
	}
	if c := checkoutRoot(dir); c != "" && (!under(c, home) || c == home || hasLinkedWorktrees(c)) {
		return false
	}
	return true
}

// hasLinkedWorktrees reports whether checkout is a main checkout that linked
// worktrees share (.git/worktrees has entries): a sandboxed command in one of
// them may not write it (plan.go).
func hasLinkedWorktrees(checkout string) bool {
	entries, err := os.ReadDir(filepath.Join(checkout, ".git", "worktrees"))
	return err == nil && len(entries) > 0
}

// withPnpmStore is env with pnpm's store at store. A node_modules installed
// from another store is reinstalled from this one, which pnpm asks to confirm
// on a terminal (older releases refuse without one,
// ERR_PNPM_ABORTED_REMOVE_MODULES_DIR_NO_TTY): it is told yes, unless the
// command already says something.
func withPnpmStore(env []string, store string) []string {
	env = setPnpmSetting(env, "store_dir", store)
	if pnpmSetting(env, "confirm_modules_purge") == "" {
		env = append(env, "pnpm_config_confirm_modules_purge=false")
	}
	return env
}

// pnpmSetting is the value env gives pnpm's setting name (snake case), from
// pnpm_config_<name>, else npm_config_<name>.
func pnpmSetting(env []string, name string) string {
	if v := envValue(env, "pnpm_config_"+name); v != "" {
		return v
	}
	return envValue(env, "npm_config_"+name)
}

// setPnpmSetting is env with pnpm's setting name set to value: in
// pnpm_config_<name>, and in npm_config_<name> too when env has it, so neither
// spelling names another value.
func setPnpmSetting(env []string, name, value string) []string {
	env = setEnv(env, "pnpm_config_"+name, value)
	if envValue(env, "npm_config_"+name) != "" {
		env = setEnv(env, "npm_config_"+name, value)
	}
	return env
}
