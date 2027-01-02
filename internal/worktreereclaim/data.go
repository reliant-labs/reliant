// Copyright (c) 2025 Reliant Labs
package worktreereclaim

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// This is forge's worktree policy (forge/internal/storage/worktrees.go,
// DefaultWorktreeRebuildable and the never-list), copied rather than shared so
// reliant and forge agree on what an ignored file in a worktree is worth
// without importing each other. Keep the two in step. Reliant is ahead of forge
// on forge's own .forge/tmp and .forge/generate-cache.json, the .tools/
// convention, the checkout's tmp/, generated files and copies of the source
// checkout's files (dataWalk), which forge should adopt.

// defaultRebuildable lists ignored paths that a build recreates. An entry is
// one or more path segments (globs allowed per segment) matched anywhere in the
// ignored path, or, with a leading "/", only from the checkout's root.
var defaultRebuildable = []string{
	"node_modules", "dist", "bin", ".gocache", ".next", ".next-prod", ".turbo",
	"coverage", "coverage.out", "*.tsbuildinfo", "next-env.d.ts",
	"test-results", "playwright-report", "__pycache__", ".DS_Store",
	// A second Playwright config's outputDir and HTML report (reliant's
	// visual suite: frontends/web/playwright.visual.config.ts). Playwright
	// empties its outputDir at the start of every run and rewrites the
	// report, and the baselines live in the tracked __screenshots__/, so
	// both are one run's output. Holding them kept every workspace that had
	// run the visual suite (2026-11-22: 6 of 37 finished workspaces on one
	// machine). "playwright-report-*" is a name only Playwright writes;
	// test-results-* is not, so only the visual suite's is named.
	"playwright-report-*", "test-results-visual",
	"kcl.mod.lock", "go.work", "go.work.sum",
	".forge/generating-build", ".forge/forge.lock", ".forge/render",
	".forge/logs", ".forge/workspace-base.tag",
	// forge's own scratch and its generate fixed-point cache.
	".forge/tmp", ".forge/generate-cache.json",
	// What every `forge generate` writes beside its output and the next one
	// rewrites: each generate hook's log, the frontend fixture markers, the
	// go-tool memo, the failed run's preserved snapshot (removed by the next
	// successful run) and the proto descriptor. Holding them held nearly
	// every forge checkout that had ever run generate (2026-11-07: 85 of 470
	// live worktrees on one machine).
	".forge/generate-hooks", ".forge/fixtures", ".forge/generate-memo.json",
	".forge/failed-generate", "/gen/forge_descriptor",
	// Which absent scaffolds forge told this checkout about; a lost copy is
	// seeded again from git. Written by most forge commands, it held 7
	// archived workspaces (4 GiB) on one machine on 2026-12-24.
	".forge/scaffolded-absent.json",
	// A frontend's dev runtime document, which `forge env up` writes per
	// machine (forge's commitpolicy: never committed).
	"/frontends/*/public/config.js",
	// forge's build/push state records (one JSON file per env or service) and
	// the temp files its atomic writes leave behind when interrupted.
	".forge/state", ".forge/.forge-tmp-*",
	// Non-JS build and tool caches, the same additions forge is making.
	"target", ".venv", "venv", ".pytest_cache", ".mypy_cache", ".ruff_cache", ".gradle",
	// Pinned tools a project installs into its checkout (bin, stamps, tmp,
	// pre-commit's hook clones): `task tools` puts them back.
	"/.tools",
	// The checkout's scratch directory. A git repository inside it is still a
	// nested repository (see toolClone), and data under it is still data
	// (dataWalk looks inside).
	"/tmp",
	// Build output under its other names (a second Vite outDir such as
	// frontends/web/dist-demo, Vite's cache, Go test binaries), forge's test
	// runs (.forge/tests/runs/<id>/: one run's capture, rewritten by the
	// next) and the lock files beside forge's state documents. Holding them
	// as data kept 126 worktrees on one machine (2026-11-28); the owner
	// counts them as rebuildable.
	"dist-*", ".vite", "out", "build", "*.test",
	".forge/tests", ".forge/*.lock",
}

// neverRebuildable are paths that hold application data. They hold a worktree
// no matter what else is allowed.
var neverRebuildable = []string{
	"data", ".env", ".env.*", ".forge/hostinfra", "*.db", "*.sqlite", "secrets",
	// The local record of each `forge db query`.
	".forge/audit",
}

// toolOnlyDirs are the rebuildable directories dataWalk does not look inside:
// only a tool puts files there, and a never-listed name in one is the tool's
// own, not anybody's data.
var toolOnlyDirs = []string{
	// Installed packages, which ship their own data/ and .env, and are too
	// many to read.
	"node_modules", ".venv", "venv", "/.tools/pre-commit",
	// Caches a tool keeps for itself. Next copies the project's .env into
	// .next/standalone.
	".gocache", ".gradle", ".turbo", ".vite", ".next", ".next-prod",
	"__pycache__", ".pytest_cache", ".mypy_cache", ".ruff_cache",
	// Playwright's HTML report keeps its attachments in data/.
	"playwright-report", "playwright-report-*",
	// Directories named after the project's proto packages.
	"/gen/forge_descriptor",
}

const maxDataNames = 20

// maxDataEntries bounds how many directory entries one dataWalk reads; past it
// the checkout is held as not checked. It is the retirement inventory's bound
// (maxRetirementEntries), which counts more, so the walk never holds a
// checkout for its size that the inventory would accept. A variable for tests.
var maxDataEntries = 500_000

// maxCompareBytes bounds the size of an ignored file compared byte for byte
// with its copy in the source checkout. A larger one holds the worktree.
const maxCompareBytes int64 = 64 << 20

// dataWalk finds the ignored paths of one checkout that are the user's data:
// what removing the checkout would lose. An ignored path is NOT data when
//
//   - a build recreates it (rebuildablePath). A rebuildable directory is still
//     looked inside, because git reports a wholly ignored one (tmp/) as one
//     entry: what the never-list names in it is data. toolOnlyDirs are not;
//   - it is a regular file whose first line carries the generated-code marker
//     ("Code generated ... DO NOT EDIT."), and the never-list does not name
//     it: a tool wrote it from inputs that outlive the worktree;
//   - it is a regular file byte-identical to the same path in the source
//     checkout (the repository's main working tree): a copy of a file that
//     exists elsewhere, which is how a worktree gets its .env or dev secrets.
//     This one applies to never-listed paths too, because nothing is lost.
//     A file that differs from the source's, even only by being older, is
//     data: it may hold a credential the source no longer has. The one
//     exception is secrets/dev.yaml, compared by value (devSecrets);
//   - it is inside another checkout, which is classified on its own.
//
// Judging these during the walk, not after it, matters: the walk stops at
// maxDataNames entries, and entries filtered out afterwards could fill the cap
// and hide real data behind them.
type dataWalk struct {
	checkout string
	nested   []string
	// source finds the source checkout ("" when there is none). It is asked
	// only when a file needs comparing, and once: most walks never need it,
	// and every git process a pass starts is budgeted.
	source func() string
	out    []string
	// entries counts the directory entries read, up to maxDataEntries, and
	// unchecked says what the walk could not look at, if anything.
	entries   int
	unchecked string
	// seen holds every path already judged. git lists both a directory and
	// the ignored files inside it when the directory is only partly ignored
	// (secrets/ and secrets/dev.yaml), and descending into the directory
	// reaches the file a second time.
	seen map[string]bool
}

// newDataWalk returns a walk of checkout whose source checkout is looked up
// on first use.
func newDataWalk(ctx context.Context, checkout string, nested []string) *dataWalk {
	return &dataWalk{checkout: checkout, nested: nested, seen: map[string]bool{}, source: sync.OnceValue(func() string { return sourceCheckout(ctx, checkout) })}
}

// visit judges one ignored path. git collapses a directory holding only
// ignored files into one entry (web/ for web/node_modules/), which would hide
// an allowlisted child, so an unmatched directory is judged by its contents.
// A rebuildable directory is read only for the never-listed names in it, and
// walking stops at toolOnlyDirs, so node_modules is never traversed. A symlink
// is an entry, never followed.
func (d *dataWalk) visit(rel string) {
	if len(d.out) >= maxDataNames || d.unchecked != "" {
		return
	}
	rebuildable := rebuildablePath(rel)
	if rebuildable && (!strings.HasSuffix(rel, "/") || toolOnly(rel)) {
		return
	}
	key := strings.TrimSuffix(rel, "/")
	if d.seen[key] {
		return
	}
	d.seen[key] = true
	// The reclaim tombstone is the daemon's own, and goes with the
	// checkout it marks (tombstone.go).
	if key == tombstoneRel {
		return
	}
	full := filepath.Join(d.checkout, filepath.FromSlash(rel))
	for _, n := range d.nested {
		if samePath(full, n) || within(n, full) {
			return
		}
	}
	info, err := os.Lstat(full)
	if rebuildable && err != nil {
		d.unchecked = rel + " cannot be read"
		return
	}
	if err != nil {
		d.out = append(d.out, rel)
		return
	}
	if !info.IsDir() {
		if info.Mode().IsRegular() && ((!neverListed(rel) && generatedFile(full)) || d.copyInSource(rel, full, info)) {
			return
		}
		d.out = append(d.out, rel)
		return
	}
	children, err := os.ReadDir(full)
	if rebuildable && err != nil {
		d.unchecked = rel + " cannot be read"
		return
	}
	// An empty directory holds nothing to lose. Only a never-listed one (an
	// empty secrets/) holds, as it does in the retirement inventory.
	if !rebuildable && (err != nil || len(children) == 0 && neverListed(rel)) {
		d.out = append(d.out, rel)
		return
	}
	if d.entries += len(children); d.entries > maxDataEntries {
		d.unchecked = fmt.Sprintf("there are more than %d, counted up to %s", maxDataEntries, rel)
		return
	}
	for _, child := range children {
		name := key + "/" + child.Name()
		if child.IsDir() {
			name += "/"
		} else if rebuildable && !neverListed(name) {
			continue // in a rebuildable directory, so rebuildable
		}
		d.visit(name)
	}
}

// copyInSource reports whether the source checkout covers this file
// (sourceCovers).
func (d *dataWalk) copyInSource(rel, full string, info os.FileInfo) bool {
	if info.Size() > maxCompareBytes || d.source == nil {
		return false
	}
	f, err := os.Open(full)
	if err != nil {
		return false
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(opened, info) {
		return false
	}
	return sourceCovers(d.source(), d.checkout, rel, f)
}

// sourceCovers reports whether source, the source checkout of checkout ("" when
// there is none), holds a separate copy of the open regular file have, which is
// at rel in checkout, such that removing have loses nothing: a byte-identical
// file at the same path, or for secrets/dev.yaml one holding every value have
// holds (devSecrets). The copy must be reached with no symlink at any component
// below the source checkout's root (openSourceCopy: a symlinked directory there
// could lead back into this checkout, into another one being removed, or out to
// an unrelated file) and must not be this very file reached another way. The
// classifier (dataWalk) and the retirement inventory both judge with
// it, so a copy the one calls not data is one the other may delete.
func sourceCovers(source, checkout, rel string, have *os.File) bool {
	if source == "" {
		return false
	}
	info, err := have.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxCompareBytes {
		return false
	}
	// The copy is opened without following a symlink at any component, so
	// the descriptor judged is the file at source/rel itself: a path checked
	// for confinement and then opened again could be redirected in between.
	// A source path through a symlink is not a copy, wherever it leads.
	if within(checkout, filepath.Join(source, filepath.FromSlash(rel))) {
		return false
	}
	sf, err := openSourceCopy(source, rel)
	if err != nil {
		return false
	}
	defer sf.Close()
	si, err := sf.Stat()
	if err != nil || !si.Mode().IsRegular() || si.Size() > maxCompareBytes || os.SameFile(si, info) {
		return false
	}
	// Read both from the start, past the size the stat saw, so a file that
	// grew since is compared whole.
	from := func(f *os.File) io.Reader { return io.NewSectionReader(f, 0, maxCompareBytes+1) }
	if si.Size() == info.Size() && sameContent(from(have), from(sf)) {
		return true
	}
	return devSecrets(rel) && yamlReaderValuesIn(from(have), from(sf))
}

// devSecrets reports whether rel is a dev secrets file: secrets/dev.yaml, where
// every developer's copy is the same handful of keys. What it holds that the
// source's copy lacks is the only thing removal could lose; reordering, comments
// and whitespace lose nothing.
func devSecrets(rel string) bool {
	return matchesRun(splitSegments(rel), "secrets/dev.yaml")
}

// yamlValuesIn reports whether every non-empty value in the YAML file `have` is
// also in the YAML file `other` at the same key path. A file that does not parse
// is not covered: the caller then holds the worktree.
func yamlValuesIn(have, other string) bool {
	a, err := os.Open(have)
	if err != nil {
		return false
	}
	defer a.Close()
	b, err := os.Open(other)
	if err != nil {
		return false
	}
	defer b.Close()
	return yamlReaderValuesIn(a, b)
}

// yamlReaderValuesIn is yamlValuesIn over the two documents' contents.
func yamlReaderValuesIn(have, other io.Reader) bool {
	a, ok := yamlLeaves(have)
	if !ok {
		return false
	}
	b, ok := yamlLeaves(other)
	if !ok {
		return false
	}
	for path, v := range a {
		if v != "" && b[path] != v {
			return false
		}
	}
	return true
}

// yamlLeaves flattens a YAML document to its scalar leaves, keyed by key path
// (list items by index). Anchors and aliases are resolved by the parser. A
// document over maxCompareBytes is not read.
func yamlLeaves(r io.Reader) (map[string]string, bool) {
	b, err := io.ReadAll(io.LimitReader(r, maxCompareBytes+1))
	if err != nil || int64(len(b)) > maxCompareBytes {
		return nil, false
	}
	var doc any
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, false
	}
	out := map[string]string{}
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		switch t := v.(type) {
		case map[string]any:
			for k, c := range t {
				walk(prefix+"/"+k, c)
			}
		case []any:
			for i, c := range t {
				walk(fmt.Sprintf("%s/[%d]", prefix, i), c)
			}
		case nil:
			out[prefix] = ""
		default:
			out[prefix] = fmt.Sprint(t)
		}
	}
	walk("", doc)
	return out, true
}

// sameBytes reports whether two files have identical contents. Any read error
// is "not the same".
func sameBytes(a, b string) bool {
	fa, err := os.Open(a)
	if err != nil {
		return false
	}
	defer fa.Close()
	fb, err := os.Open(b)
	if err != nil {
		return false
	}
	defer fb.Close()
	return sameContent(fa, fb)
}

// sameContent reports whether two readers yield identical bytes. Any read
// error is "not the same".
func sameContent(a, b io.Reader) bool {
	ba, bb := make([]byte, 64<<10), make([]byte, 64<<10)
	for {
		na, ea := io.ReadFull(a, ba)
		nb, eb := io.ReadFull(b, bb)
		if na != nb || !bytes.Equal(ba[:na], bb[:nb]) {
			return false
		}
		if ea != nil || eb != nil {
			return atEOF(ea) && atEOF(eb)
		}
	}
}

func atEOF(err error) bool { return err == io.EOF || err == io.ErrUnexpectedEOF }

// generatedMarker is the first line of a file a tool generated, in any comment
// syntax: the convention of https://go.dev/s/generatedcode, which forge and
// most code generators follow ("// Code generated by forge. DO NOT EDIT.").
var generatedMarker = regexp.MustCompile(`^\s*(//|#|--|;|/\*|<!--)\s*Code generated .*DO NOT EDIT\.`)

// generatedFile reports whether the file's first line is the generated-code
// marker.
func generatedFile(full string) bool {
	f, err := os.Open(full)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	line, _, _ := strings.Cut(string(head[:n]), "\n")
	return generatedMarker.MatchString(line)
}

// sourceCheckout is the main working tree of the repository a linked worktree
// belongs to, or "" when it has none (a bare repository) or git cannot say.
func sourceCheckout(ctx context.Context, checkout string) string {
	common, err := commonDir(ctx, checkout)
	if err != nil {
		return ""
	}
	out, err := git(ctx, "", nil, "--git-dir="+common, "worktree", "list", "--porcelain")
	if err != nil {
		return ""
	}
	first, _, _ := strings.Cut(out, "\n\n")
	root := ""
	for _, line := range strings.Split(first, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			root = strings.TrimPrefix(line, "worktree ")
		case line == "bare":
			return ""
		}
	}
	if root == "" || samePath(root, checkout) {
		return ""
	}
	return root
}

// neverListed reports whether the never-list names an ignored path.
func neverListed(p string) bool { return matchesAny(p, neverRebuildable) }

// toolOnly reports whether p is, or is inside, one of toolOnlyDirs.
func toolOnly(p string) bool { return matchesAny(p, toolOnlyDirs) }

func matchesAny(p string, patterns []string) bool {
	segments := splitSegments(p)
	for _, pattern := range patterns {
		if matchesRun(segments, pattern) {
			return true
		}
	}
	return false
}

func splitSegments(p string) []string {
	p = strings.Trim(filepath.ToSlash(p), "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

func matchesRun(segments []string, pattern string) bool {
	want := splitSegments(pattern)
	if len(want) == 0 {
		return false
	}
	last := len(segments) - len(want)
	if strings.HasPrefix(pattern, "/") {
		last = min(last, 0) // anchored: only a run starting at the root
	}
	for start := 0; start <= last; start++ {
		ok := true
		for i, w := range want {
			if m, err := path.Match(w, segments[start+i]); err != nil || !m {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// rebuildablePath reports whether an ignored path is recreated by a build. The
// never-list is checked first so nothing can make data deletable.
func rebuildablePath(p string) bool {
	return !neverListed(p) && matchesAny(p, defaultRebuildable)
}
