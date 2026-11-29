// Copyright (c) 2026 Reliant Labs

// Package pnpmstore keeps the machine's pnpm stores linkable.
//
// pnpm installs a package once, into its content-addressable store, and
// hard-links each file of it into every project's node_modules. It writes a
// store file through the umask of the install that fetched the package first,
// and it links a file only when the store's mode is the one the current
// install would give it: a file an install under umask 077 put there (0600)
// is COPIED into node_modules by every later install under umask 022, for as
// long as the store keeps it. On two build machines a third of the store was
// 0600, and every worktree paid for a private copy of those packages.
//
// So the daemon resets the files of every store it knows to the mode its own
// commands install with: 0644, or 0755 for an executable, less the daemon's
// umask. A store file is a package's published content, addressed by its
// hash; only its read and execute bits change, never its content.
//
//forge:exclude-contract: a filesystem maintenance pass over files the daemon's user owns; there is no second implementation to substitute
package pnpmstore

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/logging"
)

// StoreDirName is the store pnpm makes at the root of a mount it cannot
// hard-link to its home store from (internal/credsandbox points a sandboxed
// command at it).
const StoreDirName = ".pnpm-store"

// Stores are the pnpm store directories of this user (store roots, holding
// v<N>/files): the one the environment names, pnpm's default under the data
// directory, and the per-mount store at each of roots. Paths that do not exist
// are left out.
func Stores(home string, env []string, roots ...string) []string {
	var cands []string
	for _, k := range []string{"pnpm_config_store_dir", "npm_config_store_dir", "PNPM_STORE_DIR"} {
		if v := envValue(env, k); filepath.IsAbs(v) {
			cands = append(cands, v)
		}
	}
	data := envValue(env, "XDG_DATA_HOME")
	if !filepath.IsAbs(data) && home != "" {
		data = filepath.Join(home, ".local", "share")
	}
	if data != "" {
		cands = append(cands, filepath.Join(data, "pnpm", "store"))
	}
	for _, r := range roots {
		if filepath.IsAbs(r) {
			cands = append(cands, filepath.Join(r, StoreDirName))
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, c := range cands {
		c = filepath.Clean(c)
		if seen[c] {
			continue
		}
		seen[c] = true
		if fi, err := os.Stat(c); err == nil && fi.IsDir() {
			out = append(out, c)
		}
	}
	return out
}

// Result is what one pass over a store changed.
type Result struct {
	// Fixed is how many files had their mode reset.
	Fixed int
	// NewestFixed is the newest modification time among them: when the
	// install that wrote them ran, for whoever looks for it.
	NewestFixed time.Time
}

// Normalize resets every file under store's v<N>/files directories to
// WantMode(mode, umask). It follows no link and changes no content; a file it
// cannot change (another user's) is skipped.
func Normalize(ctx context.Context, store string, umask fs.FileMode) (Result, error) {
	var res Result
	versions, err := os.ReadDir(store)
	if err != nil {
		return res, err
	}
	for _, v := range versions {
		if !v.IsDir() || !strings.HasPrefix(v.Name(), "v") {
			continue
		}
		files := filepath.Join(store, v.Name(), "files")
		err := filepath.WalkDir(files, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil //nolint:nilerr // an unreadable entry is skipped, never fatal
			}
			if ctx.Err() != nil {
				return fs.SkipAll
			}
			if !d.Type().IsRegular() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil //nolint:nilerr // gone since the listing
			}
			want := WantMode(info.Mode().Perm(), umask)
			if info.Mode().Perm() == want || !owned(info) {
				return nil
			}
			if os.Chmod(p, want) == nil {
				res.Fixed++
				if info.ModTime().After(res.NewestFixed) {
					res.NewestFixed = info.ModTime()
				}
			}
			return nil
		})
		if err != nil && ctx.Err() == nil {
			return res, err
		}
	}
	return res, ctx.Err()
}

// WantMode is the mode a store file with mode has when an install under umask
// writes it: 0644, or 0755 when any execute bit is set, less umask.
func WantMode(mode, umask fs.FileMode) fs.FileMode {
	want := fs.FileMode(0o644)
	if mode&0o111 != 0 {
		want = 0o755
	}
	return want &^ umask
}

// Interval is how often Run passes over the stores, and firstDelay how long
// after the daemon starts the first pass runs.
const (
	Interval   = time.Hour
	firstDelay = 2 * time.Minute
)

// Run passes over the stores (Stores, with roots) every Interval until ctx is
// done.
func Run(ctx context.Context, roots ...string) {
	home, _ := os.UserHomeDir()
	umask := Umask()
	timer := time.NewTimer(firstDelay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		for _, s := range Stores(home, os.Environ(), roots...) { //nolint:forbidigo // the daemon's own environment names the store its commands use
			res, err := Normalize(ctx, s, umask)
			if err != nil && ctx.Err() == nil {
				logging.WarnContext(ctx, "[pnpmstore] Could not check the store's file modes", "store", s, "error", err)
			}
			if res.Fixed > 0 {
				logging.InfoContext(ctx, "[pnpmstore] Reset store files an install under a narrower umask wrote, so installs hard-link them again",
					"store", s, "files", res.Fixed, "newest_written", res.NewestFixed.UTC().Format(time.RFC3339), "umask", fmt.Sprintf("%#o", uint32(umask)))
			}
		}
		timer.Reset(Interval)
	}
}

func envValue(env []string, name string) string {
	v := ""
	for _, kv := range env {
		if k, val, ok := strings.Cut(kv, "="); ok && k == name {
			v = val
		}
	}
	return strings.TrimSpace(v)
}
