package cli

// A command-scoped cache of `forge kcl eval` children, keyed by everything
// the child is given and the files it reads.
//
// WHY. Each evaluation of an env's KCL is a child process that compiles the
// forge module: ~2-3s of wall clock even for a one-frontend static site. One
// `forge env deploy` evaluated the SAME declaration ~29 times on a static site
// (the capacity pre-flight, the ledger, the build's render, the bundle's
// ledger, shape, recorder, catalog and push base, then all of it again for the
// release bundle, the plan, the promote and the publish), ~70s of a deploy
// whose site built in 40s. Threading one render through those call sites would
// touch dozens of shared signatures; the evaluation is a pure function of its
// inputs within one command, so its bytes are shared instead.
//
// WHAT MAKES A HIT SOUND. The key carries the child's whole argument vector
// (every -D option, the release bindings, the render context and the dev-stack
// selection) and a fingerprint of the project's KCL sources and manifests.
// Sources may import libraries outside deploy/, so coverage is project-wide.
// File-reading builtins, external module dependencies and symlinks have no
// bounded dependency set here: those evaluations bypass the cache. Change a
// covered input mid-command and the next render evaluates afresh.
//
// WHAT IS NEVER CACHED. A render that can change the machine: one that claims
// port blocks (render context "claim"), materializes files (fp.write_file) or
// reports block previews. Those run every time, as before. A failed
// evaluation is not cached either: its next caller retries it.
//
// Bytes, not parsed entities, are shared: every caller parses its own copy, so
// one caller mutating its entity model cannot leak into another's.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"

	"github.com/reliant-labs/forge/internal/dirpath"
)

type kclEvalCacheKey struct{}

// kclEvalCache shares `forge kcl eval` results within one command.
type kclEvalCache struct {
	mu      sync.Mutex
	entries map[string]*kclEvalCacheEntry
}

type kclEvalCacheEntry struct {
	ready chan struct{} // closed once out/stderr are final
	ok    bool          // false: the evaluation failed, the next caller retries
	out   []byte
}

// withKCLEvalCache returns ctx carrying a fresh cache; a ctx that already
// carries one is returned unchanged, so nested scopes share it.
func withKCLEvalCache(ctx context.Context) context.Context {
	if kclEvalCacheFrom(ctx) != nil {
		return ctx
	}
	return context.WithValue(ctx, kclEvalCacheKey{}, &kclEvalCache{entries: map[string]*kclEvalCacheEntry{}})
}

func kclEvalCacheFrom(ctx context.Context) *kclEvalCache {
	if ctx == nil {
		return nil
	}
	c, _ := ctx.Value(kclEvalCacheKey{}).(*kclEvalCache)
	return c
}

// kclEvalCacheable reports whether an evaluation with these child arguments
// is a pure read: no block claim, no materialized file, no preview report.
func kclEvalCacheable(args []string) bool {
	for i, a := range args {
		switch a {
		case "--materialize", "--render-preview-report":
			return false
		case "--render-context":
			if i+1 < len(args) && args[i+1] != "read" {
				return false
			}
		}
	}
	return true
}

// eval returns the cached output for (root, source, args), running run once
// per key. Concurrent callers for one key wait for the first; a caller whose
// ctx ends while waiting returns ctx.Err().
func (c *kclEvalCache) eval(ctx context.Context, root, source string, args []string, run func() ([]byte, error)) ([]byte, error) {
	fp, err := kclInputsFingerprint(root, source)
	if err != nil {
		// Incomplete dependency coverage must never produce a cache hit.
		// Leave input errors to the evaluation to report.
		return run()
	}
	key := fp + "\x00" + strings.Join(args, "\x00")
	for {
		c.mu.Lock()
		e, ok := c.entries[key]
		if !ok {
			e = &kclEvalCacheEntry{ready: make(chan struct{})}
			c.entries[key] = e
			c.mu.Unlock()
			out, err := run()
			c.mu.Lock()
			if err == nil {
				e.ok, e.out = true, out
			} else {
				delete(c.entries, key)
			}
			close(e.ready)
			c.mu.Unlock()
			return out, err
		}
		c.mu.Unlock()
		select {
		case <-e.ready:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if e.ok {
			return e.out, nil
		}
		// The evaluation this caller waited on failed: evaluate again.
	}
}

// Without runtime dependency tracing, importing file makes the read set
// unbounded (aliases, computed paths, glob/exists, and paths outside the project).
// Also exclude file helpers in other modules, such as yaml.decode_file.
// Deliberately accept false positives in comments/strings rather than trying to
// parse KCL or infer a dependency from a literal file.read example.
var kclFileBuiltin = regexp.MustCompile(`\b(file|[A-Za-z_][A-Za-z_0-9]*_file|file_[A-Za-z_0-9]+)\b`)

// kclInputsFingerprint covers local KCL imports anywhere in the project.
// Content hashes also detect rewrites that preserve size and modification time.
// An error means coverage cannot be established, so eval runs without caching.
func kclInputsFingerprint(root, source string) (string, error) {
	rel, err := filepath.Rel(root, source)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("KCL source outside project: %s", source)
	}
	if _, err := os.Stat(source); err != nil {
		return "", err
	}
	h := sha256.New()
	err = dirpath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// WalkDir does not follow symlinks. Even a directory link can hide
		// imported KCL, so do not cache rather than fingerprinting only the link.
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("untracked symlink target: %s", path)
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if filepath.Ext(path) != ".k" && name != "kcl.mod" && name != "kcl.mod.lock" && name != defaultProjectConfigFile {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if filepath.Ext(path) == ".k" && kclFileBuiltin.Match(data) {
			return fmt.Errorf("untracked KCL file builtin: %s", path)
		}
		if name == "kcl.mod" {
			var mod struct {
				Dependencies  map[string]any `toml:"dependencies"`
				ForgeProjects map[string]any `toml:"forge_projects"`
			}
			if _, err := toml.Decode(string(data), &mod); err != nil {
				return err
			}
			if len(mod.Dependencies) != 0 || len(mod.ForgeProjects) != 0 {
				return fmt.Errorf("untracked external KCL dependencies: %s", path)
			}
		}
		digest := sha256.Sum256(data)
		fmt.Fprintf(h, "%s\x00%x\n", path, digest)
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
