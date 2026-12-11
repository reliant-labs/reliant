// Copyright (c) 2026 Reliant Labs

package proctree

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Per-tree Go build cache overlays.
//
// On a cloud machine every Go build reads and writes one shared GOCACHE
// through forge's GOCACHEPROG (`forge cache prog --trusted <dir>`), which
// reads the trusted tier (main's builds) first and writes only $GOCACHE.
// Every agent worktree and scratch clone compiles its own commit, so their
// entries are almost never shared, yet they all landed in the shared cache:
// it filled at ~84-100 GiB an hour (2026-12-01), faster than forge's trim can
// safely remove entries (it may not take one a live build may still read, and
// trimming harder broke builds with "could not import ... no such file").
//
// So a command the daemon runs inside a transient tree, an agent worktree
// (<worktree root>/<project>/<name>) or a chat's scratch tree
// (<scratch root>/<chat>/<agent>, or <scratch root>/<chat> outside an agent's
// directory), builds into that tree's own GOCACHE instead:
// <the shared GOCACHE's parent>/go-build-trees/gotree-<hash>-<name>. Its first
// build is still warm, because the cache prog reads the trusted tier before
// the overlay; what it compiles goes to the overlay, which internal/diskwatch
// removes whole once the tree is gone or has run no command for a day and no
// live process uses it (go-tree-caches, gotreecache.go there). Until then the
// daemon's Go-cache record (diskwatch, gocaches.go) hands it to forge's trim
// like any other cache.
//
// Only when GOCACHEPROG is forge's cache prog, writing $GOCACHE: under the
// plain toolchain an overlay would be a cold cache, every first build a full
// one. A command whose environment chose its own GOCACHE keeps it, and so
// does a credentials-none command (credsandbox), whose sandbox decides what it
// may write. It is off by default; RELIANT_GO_TREE_CACHE=on (DaemonConfig
// go_tree_cache) turns it on. Like the GOTMPDIR roots it never stops a command from starting: any
// failure leaves it on the shared cache.
//
// The file TREE in an overlay names its tree, and its mtime is the overlay's
// last use: every command prepared in the tree touches it.

// GoTreeCachesDirName names the directory beside the shared GOCACHE that
// holds the overlays; GoTreeCachePrefix starts each overlay's name, and
// GoTreeCacheStamp is the file in one naming its tree.
const (
	GoTreeCachesDirName = "go-build-trees"
	GoTreeCachePrefix   = "gotree-"
	GoTreeCacheStamp    = "TREE"
)

// goTreeCacheOn is the go_tree_cache value that turns the overlays on. They
// are off unless it is set (2026-12-10): with forge's in-process test
// typecheck and the merge gate's deduplicated compiles, the shared cache
// alone fills ~12 GiB an hour, well inside what forge's trim holds to its
// budget, while the overlays held ~98 GiB on ovh-build-1 that their reaper
// could not prove unused. One shared cache also hits better.
const goTreeCacheOn = "on"

// goTreeMu orders preparing an overlay against retiring one
// (WithGoTreeCachesLocked): a command prepared while the reclaim judges its
// overlay either touched the stamp first, and the overlay is kept, or makes
// the overlay again after it was moved aside.
var goTreeMu sync.Mutex

// WithGoTreeCachesLocked runs f while no command's overlay is being prepared.
// The reclaim reads an overlay's stamp and moves it aside inside f, so a
// command prepared in that tree meanwhile is never handed a directory about
// to be removed.
func WithGoTreeCachesLocked(f func()) {
	goTreeMu.Lock()
	defer goTreeMu.Unlock()
	f()
}

// goTreePolicy is where the transient trees are; nil is no overlays.
type goTreePolicy struct {
	// worktrees and scratch are the roots, each as given and resolved.
	worktrees, scratch []string
	env                goEnvFiles
}

// newGoTreePolicy is cfg's overlay policy: nil when it is off or names no
// tree roots.
func newGoTreePolicy(cfg Config) *goTreePolicy {
	if !strings.EqualFold(strings.TrimSpace(cfg.GoTreeCache), goTreeCacheOn) {
		return nil
	}
	p := &goTreePolicy{worktrees: rootForms(cfg.WorktreeRoots), scratch: rootForms(cfg.ScratchRoots)}
	if len(p.worktrees) == 0 && len(p.scratch) == 0 {
		return nil
	}
	return p
}

// rootForms is each absolute root as given and as resolved, once each. A root
// that does not exist yet is resolved through its parent.
func rootForms(roots []string) []string {
	var out []string
	add := func(r string) {
		for _, have := range out {
			if have == r {
				return
			}
		}
		out = append(out, r)
	}
	for _, r := range roots {
		if !filepath.IsAbs(r) {
			continue
		}
		r = filepath.Clean(r)
		add(r)
		if res, err := filepath.EvalSymlinks(r); err == nil {
			add(res)
		} else if parent, err := filepath.EvalSymlinks(filepath.Dir(r)); err == nil {
			add(filepath.Join(parent, filepath.Base(r)))
		}
	}
	return out
}

// treeOf is the transient tree dir lies in, resolved: <worktree
// root>/<project>/<name>, <scratch root>/<chat>/<agent>, or <scratch
// root>/<chat> for a directory of the chat's that is not an agent's.
func (p *goTreePolicy) treeOf(dir string) (string, bool) {
	if !filepath.IsAbs(dir) {
		return "", false
	}
	dir = filepath.Clean(dir)
	if res, err := filepath.EvalSymlinks(dir); err == nil {
		dir = res
	}
	for _, root := range p.worktrees {
		if parts := partsBelow(root, dir); len(parts) >= 2 {
			return filepath.Join(root, parts[0], parts[1]), true
		}
	}
	for _, root := range p.scratch {
		parts := partsBelow(root, dir)
		switch {
		case len(parts) >= 2 && isAgentID(parts[1]):
			return filepath.Join(root, parts[0], parts[1]), true
		case len(parts) >= 1:
			return filepath.Join(root, parts[0]), true
		}
	}
	return "", false
}

// partsBelow is dir's path elements below root; nil when dir is not below it
// or the first two name hidden entries (a trash or state directory, never a
// tree).
func partsBelow(root, dir string) []string {
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return nil
	}
	parts := strings.Split(rel, string(filepath.Separator))
	for i := 0; i < len(parts) && i < 2; i++ {
		if strings.HasPrefix(parts[i], ".") {
			return nil
		}
	}
	return parts
}

// isAgentID reports whether name has the shape of an agent (thread) id, a
// UUID: what a sub-agent's scratch directory is named.
func isAgentID(name string) bool {
	if len(name) != 36 {
		return false
	}
	for i, c := range name {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !isHexDigit(c) {
				return false
			}
		}
	}
	return true
}

func isHexDigit(c rune) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

// isNameByte reports whether c may stand in an overlay's name as it is.
func isNameByte(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '-' || c == '_' || c == '.'
}

// goTreeCacheKey is tree's overlay's name: a hash of its path, so the same
// tree always gets the same overlay and different trees different ones, and
// its last element, so a person can tell which tree it is.
func goTreeCacheKey(tree string) string {
	sum := sha256.Sum256([]byte(tree))
	name := []byte(filepath.Base(tree))
	for i, c := range name {
		if !isNameByte(c) {
			name[i] = '_'
		}
	}
	if len(name) > 40 {
		name = name[:40]
	}
	if len(name) == 0 || name[0] == '.' {
		name = append([]byte("t"), name...)
	}
	return GoTreeCachePrefix + hex.EncodeToString(sum[:6]) + "-" + string(name)
}

// overlayDir is the overlay a command with environment env, run in dir,
// builds into, and its tree; ok is false when it gets none. daemonCache is
// the daemon's own GOCACHE ("" when unset).
func (p *goTreePolicy) overlayDir(env []string, dir, daemonCache string) (overlay, tree string, ok bool) {
	if p == nil {
		return "", "", false
	}
	if tree, ok = p.treeOf(dir); !ok {
		return "", "", false
	}
	file := p.env.read(goEnvFilePath(env))
	prog := lastEnv(env, "GOCACHEPROG")
	if prog == "" {
		prog = file["GOCACHEPROG"]
	}
	if !isForgeCacheProg(prog) {
		return "", "", false
	}
	// A command whose environment chose a cache of its own keeps it.
	cache := lastEnv(env, "GOCACHE")
	if cache != "" && cache != daemonCache {
		return "", "", false
	}
	if cache == "" {
		cache = file["GOCACHE"]
	}
	if cache == "" {
		cache = defaultGoCache(env)
	}
	if cache == "" || cache == "off" || !filepath.IsAbs(cache) {
		return "", "", false
	}
	return filepath.Join(GoTreeCachesDir(cache), goTreeCacheKey(tree)), tree, true
}

// GoTreeCachesDir is where the overlays of the shared Go build cache shared
// live: go-build-trees beside it.
func GoTreeCachesDir(shared string) string {
	return filepath.Join(filepath.Dir(filepath.Clean(shared)), GoTreeCachesDirName)
}

// DaemonGoTreeCachesDir is GoTreeCachesDir of the daemon's own shared Go
// build cache (its GOCACHE, else its go env file's, else the toolchain's
// default); "" when it has none.
func DaemonGoTreeCachesDir() string {
	env := os.Environ() //nolint:forbidigo // the daemon's own Go toolchain environment (GOCACHE, GOENV, HOME), the one its commands inherit; not this daemon's config
	cache := lastEnv(env, "GOCACHE")
	if cache == "" {
		var files goEnvFiles
		cache = files.read(goEnvFilePath(env))["GOCACHE"]
	}
	if cache == "" {
		cache = defaultGoCache(env)
	}
	if cache == "" || cache == "off" || !filepath.IsAbs(cache) {
		return ""
	}
	return GoTreeCachesDir(cache)
}

// isForgeCacheProg reports whether a GOCACHEPROG value runs forge's cache
// prog writing $GOCACHE: `forge cache prog` (any path to forge, or `reliant
// forge`) with no --overlay of its own, which would write elsewhere.
func isForgeCacheProg(prog string) bool {
	f := strings.Fields(prog)
	found := false
	for i := 0; i+2 < len(f); i++ {
		if filepath.Base(f[i]) == "forge" && f[i+1] == "cache" && f[i+2] == "prog" {
			found = true
			break
		}
	}
	if !found {
		return false
	}
	for _, a := range f {
		if a == "--overlay" || a == "-overlay" || strings.HasPrefix(a, "--overlay=") || strings.HasPrefix(a, "-overlay=") {
			return false
		}
	}
	return true
}

// lastEnv is key's value in env, the last one as os/exec passes it; "" when
// unset or empty (the go command reads an empty variable as unset).
func lastEnv(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(env[i], key+"="); ok {
			return v
		}
	}
	return ""
}

// goEnvFilePath is the go env file a go command with environment env reads:
// GOENV, else <XDG_CONFIG_HOME or HOME/.config>/go/env; "" for none.
func goEnvFilePath(env []string) string {
	switch v := lastEnv(env, "GOENV"); {
	case v == "off":
		return ""
	case v != "":
		return v
	}
	if x := lastEnv(env, "XDG_CONFIG_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "go", "env")
	}
	if h := lastEnv(env, "HOME"); filepath.IsAbs(h) {
		return filepath.Join(h, ".config", "go", "env")
	}
	return ""
}

// defaultGoCache is the toolchain's default GOCACHE for environment env on
// Linux: <XDG_CACHE_HOME or HOME/.cache>/go-build.
func defaultGoCache(env []string) string {
	if x := lastEnv(env, "XDG_CACHE_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "go-build")
	}
	if h := lastEnv(env, "HOME"); filepath.IsAbs(h) {
		return filepath.Join(h, ".cache", "go-build")
	}
	return ""
}

// goEnvFiles parses go env files, each once per change: Prepare runs for
// every command, and running `go env` for each would cost a process.
type goEnvFiles struct {
	mu    sync.Mutex
	files map[string]goEnvFile
}

type goEnvFile struct {
	mtime time.Time
	size  int64
	vars  map[string]string
}

// read is the variables the go env file at path sets; nil when there is none
// or it cannot be read.
func (c *goEnvFiles) read(path string) map[string]string {
	if path == "" {
		return nil
	}
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if f, ok := c.files[path]; ok && f.mtime.Equal(fi.ModTime()) && f.size == fi.Size() {
		return f.vars
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	vars := parseGoEnvFile(b)
	if c.files == nil {
		c.files = map[string]goEnvFile{}
	}
	c.files[path] = goEnvFile{mtime: fi.ModTime(), size: fi.Size(), vars: vars}
	return vars
}

// parseGoEnvFile reads a go env file as the go command does: KEY=VALUE
// lines, the last of a key winning, anything else ignored.
func parseGoEnvFile(b []byte) map[string]string {
	vars := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSuffix(line, "\r")
		k, v, ok := strings.Cut(line, "=")
		if !ok || k == "" || k[0] < 'A' || k[0] > 'Z' {
			continue
		}
		vars[k] = v
	}
	return vars
}
