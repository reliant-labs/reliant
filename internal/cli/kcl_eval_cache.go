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
// selection), what forge itself adds to an evaluation (kclHostInputs), and a
// fingerprint of the KCL and what it reads. Change a covered input mid-command
// and the next render evaluates afresh. The fingerprint is taken again after
// the evaluation: a result is kept only if nothing changed under it.
//
// TWO FINGERPRINTS. kclInputsFingerprint covers the project's KCL sources as
// text and gives up on file-reading builtins, external modules and symlinks.
// Where it does, kclEnvFingerprint (kcl_eval_inputs.go) covers just what the
// env reaches, from KCL's own parse. What only the second one can cover is
// checked before it is trusted: by default those evaluations all still run,
// and a repeat is compared with the first (kclEvalCacheEnv).
//
// WHAT IS NEVER CACHED. A render that can change the machine: one that claims
// port blocks (render context "claim"), materializes files (fp.write_file) or
// reports block previews. Those run every time, as before. A failed
// evaluation is not cached either: its next caller retries it.
//
// Bytes, not parsed entities, are shared: every caller parses its own copy, so
// one caller mutating its entity model cannot leak into another's.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"

	"github.com/reliant-labs/forge/internal/dirpath"
)

// kclEvalCacheEnv overrides what the cache does, for every evaluation:
//
//	off     every evaluation runs, nothing is compared
//	verify  every evaluation runs; a repeat's output is compared with the
//	        first one's, and the fresh output is always the one used
//	on      a repeat is answered from the first
//
// Unset, an evaluation kclInputsFingerprint covers is "on" and one only
// kclEnvFingerprint covers is "verify".
const kclEvalCacheEnv = "FORGE_KCL_EVAL_CACHE"

const (
	kclEvalOff    = "off"
	kclEvalVerify = "verify"
	kclEvalOn     = "on"
)

// kclEvalDifferenceFails makes a difference verify finds an error. Only tests
// set it: the fresh result is right, so no command fails over the comparison.
var kclEvalDifferenceFails = false

type kclEvalCacheKey struct{}

// kclEvalCache shares `forge kcl eval` results within one command.
type kclEvalCache struct {
	mu      sync.Mutex
	entries map[string]*kclEvalCacheEntry
	// first is, in verify mode, the output each key had first.
	first map[string][]byte
	// facts are the parsed .k files, by content.
	facts map[[sha256.Size]byte]*kclFileFacts
	// pinLines are the lines about git-pinned imports already printed.
	pinLines map[string]bool
	stats    kclEvalStats
}

// kclEvalStats is what the summary line reports.
type kclEvalStats struct {
	asked, ran, same, different int
	uncached                    map[string]int // reason -> evaluations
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
	return context.WithValue(ctx, kclEvalCacheKey{}, &kclEvalCache{
		entries:  map[string]*kclEvalCacheEntry{},
		first:    map[string][]byte{},
		facts:    map[[sha256.Size]byte]*kclFileFacts{},
		pinLines: map[string]bool{},
		stats:    kclEvalStats{uncached: map[string]int{}},
	})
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

// fingerprint is the key of one evaluation's inputs as they are now, and the
// mode its result is used in. An error says why it cannot be shared.
func (c *kclEvalCache) fingerprint(ctx context.Context, root, source string) (key, mode string, err error) {
	key, err = kclInputsFingerprint(root, source)
	mode = kclEvalOn
	if err != nil {
		mode = kclEvalVerify
		if key, err = kclEnvFingerprint(ctx, root, source, c.factsOf, c.logPin); err != nil {
			return "", "", err
		}
	}
	return key + "\x00" + kclHostInputs(root, source), mode, nil
}

// factsOf is kclFactsOf, once per content.
func (c *kclEvalCache) factsOf(src string) (*kclFileFacts, error) {
	sum := sha256.Sum256([]byte(src))
	c.mu.Lock()
	f := c.facts[sum]
	c.mu.Unlock()
	if f != nil {
		return f, nil
	}
	f, err := kclFactsOf(src)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.facts[sum] = f
	c.mu.Unlock()
	return f, nil
}

// logPin prints what resolving a git-pinned import reports, each line once per
// command. The fingerprint is the first to need a pin, so the evaluation finds
// it cached and says nothing about a fetch.
func (c *kclEvalCache) logPin(line string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.pinLines[line] {
		c.pinLines[line] = true
		fmt.Fprintln(os.Stderr, line)
	}
}

func (c *kclEvalCache) count(add func(*kclEvalStats)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	add(&c.stats)
}

// uncached runs an evaluation that is not shared, and notes why.
func (c *kclEvalCache) uncached(why string, run func() ([]byte, error)) ([]byte, error) {
	c.count(func(s *kclEvalStats) { s.asked++; s.ran++; s.uncached[why]++ })
	return run()
}

// eval returns the output for (root, source, args). In "on" mode run runs
// once per key: concurrent callers for one key wait for the first, and a
// caller whose ctx ends while waiting returns ctx.Err().
func (c *kclEvalCache) eval(ctx context.Context, root, source string, args []string, run func() ([]byte, error)) ([]byte, error) {
	override := os.Getenv(kclEvalCacheEnv)
	switch override {
	case "", kclEvalVerify, kclEvalOn:
	case kclEvalOff:
		return c.uncached(kclEvalCacheEnv+"=off", run)
	default:
		return nil, fmt.Errorf("%s=%q: use off, verify or on", kclEvalCacheEnv, override)
	}
	fp, mode, err := c.fingerprint(ctx, root, source)
	if err != nil {
		// Incomplete dependency coverage must never produce a cache hit.
		// Leave input errors to the evaluation to report.
		return c.uncached(err.Error(), run)
	}
	if override != "" {
		mode = override
	}
	// unchanged: nothing the key covers moved while the evaluation ran.
	unchanged := func() bool {
		now, _, err := c.fingerprint(ctx, root, source)
		return err == nil && now == fp
	}
	key := fp + "\x00" + strings.Join(args, "\x00")
	c.count(func(s *kclEvalStats) { s.asked++ })
	if mode == kclEvalVerify {
		return c.verify(ctx, key, unchanged, run)
	}
	for {
		c.mu.Lock()
		e, ok := c.entries[key]
		if !ok {
			e = &kclEvalCacheEntry{ready: make(chan struct{})}
			c.entries[key] = e
			c.stats.ran++
			c.mu.Unlock()
			out, err := run()
			keep := err == nil && unchanged()
			c.mu.Lock()
			if keep {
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
		// The evaluation this caller waited on failed, or its inputs changed
		// under it: evaluate again.
	}
}

// verify evaluates, and compares the output with the first one of the same
// key. The caller always gets the fresh output.
func (c *kclEvalCache) verify(ctx context.Context, key string, unchanged func() bool, run func() ([]byte, error)) ([]byte, error) {
	c.count(func(s *kclEvalStats) { s.ran++ })
	out, err := run()
	if err != nil || !unchanged() {
		return out, err
	}
	c.mu.Lock()
	first, repeat := c.first[key]
	switch {
	case !repeat:
		c.first[key] = out
	case bytes.Equal(first, out):
		c.stats.same++
	default:
		c.stats.different++
	}
	c.mu.Unlock()
	if !repeat || bytes.Equal(first, out) {
		return out, nil
	}
	_, phase := deployAttemptFrom(ctx).progress()
	if phase == "" {
		phase = "unknown"
	}
	diff := fmt.Sprintf("KCL evaluation cache: two evaluations with the same inputs differ (phase %s, sha256 %x and %x)",
		phase, sha256.Sum256(first), sha256.Sum256(out))
	if kclEvalDifferenceFails {
		return nil, errors.New(diff)
	}
	fmt.Fprintln(os.Stderr, "warning: "+diff+". The new result is used. Please report this: forge report-bug")
	return out, nil
}

// summary is the command's evaluations in one line, "" when there were none.
func (c *kclEvalCache) summary() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.stats
	if s.asked == 0 {
		return ""
	}
	line := fmt.Sprintf("KCL evaluations: %d asked for, %d run", s.asked, s.ran)
	if s.same+s.different > 0 {
		line += fmt.Sprintf("; %d repeats compared, %d differ", s.same+s.different, s.different)
	}
	if len(s.uncached) > 0 {
		var why []string
		for reason, n := range s.uncached {
			why = append(why, fmt.Sprintf("%d because %s", n, reason))
		}
		slices.Sort(why)
		line += "; not cacheable: " + strings.Join(why, ", ")
	}
	return line
}

// Without runtime dependency tracing, importing file makes the read set
// unbounded (aliases, computed paths, glob/exists, and paths outside the project).
// Also exclude file helpers in other modules, such as yaml.decode_file.
// Deliberately accept false positives in comments/strings rather than trying to
// parse KCL or infer a dependency from a literal file.read example.
// crypto's file hashes read a file under any name the module is imported as.
// The clock, crypto.uuid and a DNS lookup are inputs no key can hold.
//
// kcl_plugin.forge's resolve_port stays shared, although it looks for a free
// port. A port the store has is in the key (kclHostInputs). For a name without
// one, a command is meant to use one answer throughout (kclplugin's
// PortResolver), and only sharing gives it that across children. This rule also
// reads every env's KCL: a dev env that calls it would end the sharing for prod.
// kclEnvFingerprint does refuse it, because verify would report two answers.
var kclFileBuiltin = regexp.MustCompile(`\b(file|[A-Za-z_][A-Za-z_0-9]*_file|file_[A-Za-z_0-9]+|file(md5|sha|blake)[0-9]*)\b|\bimport\s+datetime\b|\.\s*(uuid|fqdn)\b`)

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
