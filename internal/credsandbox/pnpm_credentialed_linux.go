// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"os"
	"path/filepath"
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
// So where the sandbox is in force, every credentialed install uses
// clone-or-copy from a store in the credentialed scratch (CredScratchDir).
// Nothing is ever linked from that store, and a credentials-none command
// cannot see it or plant a link there. The policy cannot depend on the shell's
// initial directory: pnpm --dir/-C, workspace installs and shell cd can all
// select a different destination, including a protected shared checkout.
//
// The machine's old store (~/.local/share/pnpm/store), and the former
// credentialed link store, are no longer installed from: a node_modules that
// records either is reinstalled from the copy store at its next install (pnpm
// purges a node_modules whose store moved), removing those old hard links.

// pnpmCopyStoreRel is the credentialed commands' pnpm store, under CredScratchDir.
const pnpmCopyStoreRel = "pnpm/copy-store"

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

func credentialedPnpmStoreEnv(env []string, dir, home, _ string, credScratch string) []string {
	if home == "" || credScratch == "" || !filepath.IsAbs(dir) {
		return env
	}
	credScratch = canonicalDir(credScratch)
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
