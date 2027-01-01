package codemod

import (
	"bytes"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/checksums"
	projconfig "github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/dirpath"
)

// internalpackages.go — `forge fix internal-packages`, the opt-in move of a
// project's generated config and middleware packages from pkg/ to internal/.
//
// Before v1.19.0 forge emitted them at <module>/pkg/config and
// <module>/pkg/middleware, which published plumbing as the module's semver
// API. A project scaffolded since gets internal/config and internal/middleware.
// An older project keeps generating at pkg/ with no change (the layout is read
// from the tree, internal/config/golayout.go); this codemod is the explicit
// request to move. It is not an Upgrade codemod: it moves directories and a
// published import path, which a person asks for.
//
// What happens to forge-owned files. A Tier-1 file certifies itself with an
// embedded forge:hash (internal/checksums/stamp.go), so editing one by hand
// turns it into drift that the stomp guard refuses to overwrite. The import
// rewrite therefore never leaves a file half-edited: a forge-owned Go file
// that verified Pristine before the edit is canonical-formatted and re-stamped
// after it, exactly as the Tier-1 writer would, so it is still an unedited
// (older) render and `forge generate` refreshes it; one that was already
// hand-edited keeps its Modified status and is reported. Rewriting them,
// rather than waiting for generate, keeps the tree compiling at every step.
// Moved files keep their bytes, so a moved generated file stays Pristine too.
// The path-keyed ownership records under .forge/ (the scaffold birth ledger
// and disowned.json) follow the files they describe.

func init() {
	register(Codemod{
		Name:    projconfig.InternalPackagesCodemod,
		Version: "v1.19.0",
		Short:   "Move the generated config and middleware packages from pkg/ to internal/ (new projects get internal/ since v1.19.0)",
		Long: `Move the project's generated config and middleware packages out of the module's
public API.

Until v1.19.0 forge emitted <module>/pkg/config (config_gen.go, roots_gen.go)
and <module>/pkg/middleware (middleware.go, procedures_gen.go, the MCP tool
table) — plumbing that a module at v1 then owed its importers semver for. A
project scaffolded since gets internal/config and internal/middleware. An
existing project keeps generating at pkg/ with no change until it asks:

  pkg/config      → internal/config        every file, subdirectories too
  pkg/middleware  → internal/middleware    middleware.go keeps your edits

and rewrites what points at them:

  Go imports       <module>/pkg/<name> → <module>/internal/<name> in every Go
                   file of the module — tests, examples/, e2e/, cmd/ — and in
                   nested modules whose path is under the module path (Go lets
                   them import internal/). Aliases are kept. Forge-generated
                   files are rewritten and re-certified so the tree compiles
                   before forge generate re-renders them.
  path mentions    pkg/config and pkg/middleware as project paths (and
                   <module>/pkg/... in ldflags) in YAML, Taskfile, Makefile,
                   Dockerfile, shell, KCL, TOML and ignore files
  proto comments   the comment lines forge's config proto templates wrote
                   naming pkg/config ("a typed Go config loader in
                   pkg/config/config_gen.go", …), as they read since v1.19.0
  forge.yaml       a layout.config_package / layout.middleware_package pin that
                   holds the package at pkg/ is removed (running this is the
                   request to move), and an emptied layout: block with it; the
                   rest of the file is kept byte for byte
  ownership        .forge/disowned.json and the scaffold ledger entries under
                   .forge/scaffolded/ follow the moved files

Each package moves on its own: one already at internal/ (or with no pkg/ copy,
or a pkg/ package that re-exports internal/) is left alone, and a second run
changes nothing.

Nothing is written when internal/<name> already holds a file that is not an
unedited forge render — a package of your own, a forge file you edited or
disowned, another generator's output; each is named, and so is how to clear
it. Unedited forge output there, from a half-finished move, is replaced: forge's
own forge:hash certificate in the file is the proof, not its header.
Files under pkg/<name> move with their bytes, so your edits move with them.

Forge's own libraries (github.com/reliant-labs/forge/pkg/config and
pkg/middleware) are not touched.

Importers the codemod cannot rewrite are listed: a nested module outside the
module path, and any other repository that imports the old paths, cannot
import internal/. Give them a package of your own under pkg/ that re-exports
what they use (type Config = cfg.Config, var Load = cfg.Load); forge reads a
pkg/ package that imports internal/<name> as that re-export, not as the old
layout. Prose that still says pkg/config (a README, a doc comment, a proto
comment you wrote, a TypeScript or JavaScript file) is listed with file:line. Then run forge generate, go build ./... and forge lint.`,
		Upgrade:   false,
		OptIn:     true,
		CleanTree: true,
		Scoped:    false,
		Run:       runInternalPackages,
	})
}

// ipPackage is one of the two generated packages and where it lives on each
// layout.
type ipPackage struct {
	name     string // "config"
	legacy   string // "pkg/config"
	internal string // "internal/config"
	pinKey   string // forge.yaml layout key
}

var ipPackages = []ipPackage{
	{"config", projconfig.ConfigPackageLegacy, projconfig.ConfigPackageInternal, "config_package"},
	{"middleware", projconfig.MiddlewarePackageLegacy, projconfig.MiddlewarePackageInternal, "middleware_package"},
}

func (p ipPackage) layoutDir(l projconfig.GoLayout) string {
	if p.name == "config" {
		return l.ConfigDir
	}
	return l.MiddlewareDir
}

// ipChange is one file the codemod writes: from == to rewrites it in place,
// otherwise the file moves.
type ipChange struct {
	from, to string // project-relative, slash-separated
	content  []byte
	mode     fs.FileMode
	// keep leaves an existing destination as it is: the source of a move
	// whose record the destination already has.
	keep bool
}

// ipOutsider is a nested module outside the module path that imports a moved
// package.
type ipOutsider struct {
	module string
	pkgs   map[string]bool // legacy dirs it imports
}

type ipRun struct {
	dir, module string
	moving      []ipPackage
	rep         *Report
	changes     []ipChange
	deletes     []string        // stale forge-generated files at a destination with no source counterpart
	moved       map[string]bool // legacy file paths being moved
	mentions    []string
	outsiders   map[string]*ipOutsider // nested module dir → importer
	modCache    map[string]string      // dir → owning module path
	// disownedData is .forge/disowned.json's bytes, read once; empty
	// (not nil) when the project has none.
	disownedData []byte
}

func runInternalPackages(dir string, opts Options) (Report, error) {
	var rep Report
	layout := projconfig.GoLayoutFor(dir)

	var candidates []ipPackage
	for _, p := range ipPackages {
		if p.layoutDir(layout) == p.legacy && dirHasFile(filepath.Join(dir, filepath.FromSlash(p.legacy))) {
			candidates = append(candidates, p)
		}
	}
	if len(candidates) == 0 {
		return rep, nil
	}
	module := goModulePath(dir)
	if module == "" {
		rep.Blocked = append(rep.Blocked, "go.mod: no module path, so the imports of pkg/ cannot be rewritten — run this from the project root")
		return rep, nil
	}
	var moving []ipPackage
	for _, p := range candidates {
		// A pkg/ package that imports internal/ is the project's re-export,
		// even when a forge.yaml pin forces the layout to pkg/.
		if reexportsInternal(dir, module, p) {
			continue
		}
		moving = append(moving, p)
	}
	if len(moving) == 0 {
		return rep, nil
	}

	r := &ipRun{dir: dir, module: module, moving: moving, rep: &rep, moved: map[string]bool{},
		outsiders: map[string]*ipOutsider{}, modCache: map[string]string{}}

	if err := r.planMoves(); err != nil {
		return rep, err
	}
	if len(rep.Blocked) > 0 {
		rep.Rewrites = nil
		return rep, nil
	}
	if err := r.planForgeYAML(); err != nil {
		return rep, err
	}
	if len(rep.Blocked) > 0 {
		rep.Rewrites = nil
		return rep, nil
	}
	if err := r.planWalk(); err != nil {
		return rep, err
	}
	if err := r.planState(); err != nil {
		return rep, err
	}
	r.reportOutside()

	if opts.Write {
		if err := r.apply(); err != nil {
			return rep, err
		}
	}
	rep.Next = append(rep.Next, r.mentions...)
	rep.Next = append(rep.Next, "other modules and repositories that import "+module+"/pkg/config or /pkg/middleware cannot import internal/ — "+
		"give them a package of your own under pkg/ that re-exports what they use (type Config = cfg.Config, var Load = cfg.Load); "+
		"forge treats a pkg/ package that imports internal/<name> as that re-export")
	rep.Verify = []string{"forge generate", "go build ./...", "forge lint"}
	return rep, nil
}

// dirHasFile reports whether dir holds a regular file at any depth.
func dirHasFile(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || found {
			return nil //nolint:nilerr // an unreadable entry is not a file we can move
		}
		if !d.IsDir() {
			found = true
		}
		return nil
	})
	return found
}

// reexportsInternal reports whether pkg's legacy directory holds a Go file
// that imports the module's internal copy of the package.
func reexportsInternal(dir, module string, p ipPackage) bool {
	entries, err := os.ReadDir(filepath.Join(dir, filepath.FromSlash(p.legacy)))
	if err != nil {
		return false
	}
	want := module + "/" + p.internal
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		src, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p.legacy), e.Name())) //nolint:gosec // project dir + listed entry
		if err != nil {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), e.Name(), src, parser.ImportsOnly)
		if err != nil {
			continue
		}
		for _, spec := range f.Imports {
			if v, err := strconv.Unquote(spec.Path.Value); err == nil && v == want {
				return true
			}
		}
	}
	return false
}

// planMoves reads every file of each moving package and checks what already
// sits at its destination.
func (r *ipRun) planMoves() error {
	for _, p := range r.moving {
		// What internal/<name> holds: forge's stale output — a file whose
		// embedded forge:hash still verifies it as an unedited render, and
		// that nobody disowned — is replaced; anything else stops the move
		// before a byte is written (destinationVerdict).
		stale := map[string]bool{}
		destDir := filepath.Join(r.dir, filepath.FromSlash(p.internal))
		err := filepath.WalkDir(destDir, func(abs string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if d.IsDir() {
				return nil
			}
			rel, _ := filepath.Rel(r.dir, abs)
			rel = filepath.ToSlash(rel)
			src, err := os.ReadFile(abs)
			if err != nil {
				return err
			}
			why := r.destinationVerdict(rel, src)
			if why == "" {
				stale[rel] = true
				return nil
			}
			r.rep.Blocked = append(r.rep.Blocked, fmt.Sprintf(
				"%s: %s, so %s cannot move onto it and nothing was written — "+
					"move the file elsewhere (or merge it into %s by hand), then re-run; to keep %s as the %s package instead, "+
					"pin `layout.%s: %s` in forge.yaml",
				rel, why, p.legacy, p.legacy, p.internal, p.name, p.pinKey, p.internal))
			return nil
		})
		if err != nil {
			return err
		}

		srcRoot := filepath.Join(r.dir, filepath.FromSlash(p.legacy))
		n := 0
		err = filepath.WalkDir(srcRoot, func(abs string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			content, err := os.ReadFile(abs)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(r.dir, abs)
			from := filepath.ToSlash(rel)
			to := p.internal + strings.TrimPrefix(from, p.legacy)
			r.moved[from] = true
			r.changes = append(r.changes, ipChange{from: from, to: to, content: content, mode: info.Mode().Perm()})
			if stale[to] {
				r.rep.Rewrites = append(r.rep.Rewrites, to+": stale forge-generated file replaced by "+from)
			}
			n++
			return nil
		})
		if err != nil {
			return err
		}
		r.rep.Rewrites = append(r.rep.Rewrites, fmt.Sprintf("%s → %s: %d %s moved", p.legacy, p.internal, n, plural(n, "file", "files")))
		var gone []string
		for to := range stale {
			if !r.moved[p.legacy+strings.TrimPrefix(to, p.internal)] {
				gone = append(gone, to)
			}
		}
		sort.Strings(gone)
		for _, to := range gone {
			r.deletes = append(r.deletes, to)
			r.rep.Rewrites = append(r.rep.Rewrites, to+": stale forge-generated file removed (forge generate re-renders what is still wanted)")
		}
	}
	return nil
}

// destinationVerdict says why a file already at a move's destination must
// not be replaced or deleted, "" when it may: only output forge can prove is
// its own unedited render is disposable. That proof is forge's own ownership
// record — the forge:hash certificate embedded in the file, verified against
// its content (checksums.ClassifyPath, the check `forge generate`'s stomp
// guard runs) — and the file must not be in .forge/disowned.json. A
// "Code generated ... DO NOT EDIT." header alone proves nothing: another
// generator writes it too, and a forge file keeps it after a hand edit.
func (r *ipRun) destinationVerdict(rel string, src []byte) string {
	if r.disowned(rel) {
		return "disowned (`forge project disown`): the file is yours, not forge's"
	}
	switch checksums.ClassifyPath(r.dir, rel, src) {
	case checksums.Pristine:
		return ""
	case checksums.Modified:
		return "a forge-generated file with hand edits"
	}
	if isGenerated(src) {
		return "generated, but not by forge (no forge:hash certificate)"
	}
	return "not forge-generated output — a file of your own"
}

// disowned reports whether .forge/disowned.json disowns rel. A record that
// does not parse disowns everything: the caller is deciding whether it may
// discard a file's content.
func (r *ipRun) disowned(rel string) bool {
	if r.disownedData == nil {
		data, err := os.ReadFile(filepath.Join(r.dir, filepath.FromSlash(checksums.DisownedFile)))
		if err != nil {
			data = []byte{}
		}
		r.disownedData = data
	}
	if len(r.disownedData) == 0 {
		return false
	}
	disowned, ok := checksums.DisownedIn(r.disownedData, rel)
	return disowned || !ok
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// planForgeYAML removes the layout pins that hold a moving package at pkg/.
func (r *ipRun) planForgeYAML() error {
	rel := projconfig.ProjectConfigFile
	src, err := os.ReadFile(filepath.Join(r.dir, rel))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	drop := map[string]ipPackage{}
	for _, p := range r.moving {
		drop[p.pinKey] = p
	}
	out, dropped, block, err := dropLayoutPins(src, drop)
	if err != nil {
		r.rep.Blocked = append(r.rep.Blocked, fmt.Sprintf("%s: %v — delete the `layout:` pin that holds the package at pkg/ by hand, then re-run", rel, err))
		return nil
	}
	// Other mentions (config.loader_package: pkg/config) follow the move.
	out, mentions := rewriteMentions(out, r.module, r.moving)
	if mentions > 0 {
		r.rep.Rewrites = append(r.rep.Rewrites, fmt.Sprintf("%s: %s", rel, r.moveSummary(mentionPackages(src, r.module, r.moving))))
	}
	if bytes.Equal(out, src) {
		return nil
	}
	info, err := os.Stat(filepath.Join(r.dir, rel))
	if err != nil {
		return err
	}
	r.changes = append(r.changes, ipChange{from: rel, to: rel, content: out, mode: info.Mode().Perm()})
	for _, k := range dropped {
		r.rep.Rewrites = append(r.rep.Rewrites, fmt.Sprintf("%s: layout.%s pin removed (the package moves to %s)", rel, k, drop[k].internal))
	}
	if block {
		r.rep.Rewrites = append(r.rep.Rewrites, rel+": emptied layout: block removed")
	}
	return nil
}

// dropLayoutPins deletes the lines of the top-level layout: block's keys in
// drop whose value is the key's legacy pkg/ directory, and the block itself
// when nothing else is left in it. Every other byte of src is kept.
func dropLayoutPins(src []byte, drop map[string]ipPackage) (out []byte, dropped []string, blockRemoved bool, err error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return src, nil, false, fmt.Errorf("does not parse (%v)", err)
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return src, nil, false, nil
	}
	root := doc.Content[0]
	var lk, lv *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "layout" {
			lk, lv = root.Content[i], root.Content[i+1]
		}
	}
	if lv == nil || lv.Kind != yaml.MappingNode {
		return src, nil, false, nil
	}

	lines := strings.SplitAfter(string(src), "\n")
	remove := map[int]bool{} // 1-based line numbers
	headLines := func(k *yaml.Node, first int) {
		n := 0
		if k.HeadComment != "" {
			n = strings.Count(k.HeadComment, "\n") + 1
		}
		for i := first - 1; n > 0 && i >= 1 && strings.HasPrefix(strings.TrimSpace(lines[i-1]), "#"); i-- {
			remove[i] = true
			n--
		}
	}
	remaining := 0
	var droppedKeys []string
	var multiLine bool
	for i := 0; i+1 < len(lv.Content); i += 2 {
		k, v := lv.Content[i], lv.Content[i+1]
		p, ok := drop[k.Value]
		if !ok || v.Kind != yaml.ScalarNode || normalizePinValue(v.Value) != p.legacy {
			remaining++
			continue
		}
		droppedKeys = append(droppedKeys, k.Value)
		if lv.Style&yaml.FlowStyle != 0 {
			if k.Line != lk.Line || v.Line != lk.Line {
				multiLine = true
			}
			continue
		}
		for l := k.Line; l <= v.Line; l++ {
			remove[l] = true
		}
		headLines(k, k.Line)
	}
	if len(droppedKeys) == 0 {
		return src, nil, false, nil
	}
	if lv.Style&yaml.FlowStyle != 0 {
		if remaining > 0 || multiLine {
			return src, nil, false, errors.New("`layout:` is written in flow style (`layout: {…}`), which the codemod does not edit")
		}
		remove[lk.Line] = true
		headLines(lk, lk.Line)
		blockRemoved = true
	} else if remaining == 0 {
		remove[lk.Line] = true
		headLines(lk, lk.Line)
		blockRemoved = true
	}
	if blockRemoved {
		// Leave one blank line, not two, where the block stood.
		last, first := 0, len(lines)+1
		for l := range remove {
			last, first = max(last, l), min(first, l)
		}
		if first > 1 && last < len(lines) && strings.TrimSpace(lines[first-2]) == "" && strings.TrimSpace(lines[last]) == "" {
			remove[last+1] = true
		}
	}
	var b strings.Builder
	for i, l := range lines {
		if !remove[i+1] {
			b.WriteString(l)
		}
	}
	out = []byte(b.String())
	var check yaml.Node
	if err := yaml.Unmarshal(out, &check); err != nil {
		return src, nil, false, fmt.Errorf("removing the pin would leave invalid YAML (%v)", err)
	}
	sort.Strings(droppedKeys)
	return out, droppedKeys, blockRemoved, nil
}

// normalizePinValue cleans a layout value the way the resolver does.
func normalizePinValue(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	return strings.TrimPrefix(path.Clean(filepath.ToSlash(v)), "./")
}

// ipSkipDir reports whether the walk leaves a directory alone: dependencies,
// fixtures, generated trees and tool state — but not the CI directories,
// which mention project paths.
func ipSkipDir(name string) bool {
	switch name {
	case ".github", ".gitlab", ".circleci", ".buildkite":
		return false
	}
	return skipDir(name)
}

// ipTextRewritable is rewritable minus the languages whose files name Go
// package directories only by accident.
func ipTextRewritable(rel string) bool {
	switch path.Ext(rel) {
	case ".go", ".proto", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".mts", ".cts":
		return false
	}
	return rewritable(rel)
}

// planWalk rewrites every Go import and path mention in the project, and
// lists the mentions left for a person.
func (r *ipRun) planWalk() error {
	// Moved files are rewritten at their destination.
	for i := range r.changes {
		c := &r.changes[i]
		if c.from == c.to || !r.moved[c.from] {
			continue
		}
		out, err := r.transform(c.to, c.content, r.module)
		if err != nil {
			return err
		}
		c.content = out
	}

	return dirpath.WalkDir(r.dir, func(abs string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				return nil
			}
			return err
		}
		rel, rerr := filepath.Rel(r.dir, abs)
		if rerr != nil {
			return rerr
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if abs == r.dir {
				return nil
			}
			if ipSkipDir(d.Name()) {
				return filepath.SkipDir
			}
			for _, p := range r.moving {
				if rel == p.legacy {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if rel == projconfig.ProjectConfigFile {
			return nil
		}
		isGo := strings.HasSuffix(rel, ".go")
		prose := path.Ext(rel) == ".md" || path.Ext(rel) == ".txt"
		// rewritable, not ipTextRewritable: a .proto or a TypeScript file is
		// read too, to rewrite forge's own proto comments and list the rest.
		if !isGo && !prose && !rewritable(rel) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		src, err := os.ReadFile(abs)
		if err != nil {
			return err
		}
		owner := r.owningModule(filepath.Dir(abs))
		out, err := r.transform(rel, src, owner)
		if err != nil {
			return err
		}
		if !bytes.Equal(out, src) {
			r.changes = append(r.changes, ipChange{from: rel, to: rel, content: out, mode: info.Mode().Perm()})
		}
		return nil
	})
}

// owningModule is the module path of the nearest go.mod at or above dir
// (within the project), "" when there is none.
func (r *ipRun) owningModule(dir string) string {
	if m, ok := r.modCache[dir]; ok {
		return m
	}
	m := ""
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
		m = goModulePath(dir)
	} else if dir != r.dir && strings.HasPrefix(dir, r.dir) {
		m = r.owningModule(filepath.Dir(dir))
	}
	r.modCache[dir] = m
	return m
}

// transform returns src as the codemod leaves it, and records what it did
// and what it left. rel is the file's final project-relative path; owner is
// the module the file belongs to.
func (r *ipRun) transform(rel string, src []byte, owner string) ([]byte, error) {
	switch {
	case strings.HasSuffix(rel, ".go"):
		return r.transformGo(rel, src, owner), nil
	case path.Ext(rel) == ".md" || path.Ext(rel) == ".txt":
		if !forgeOwned(src) {
			r.listMentions(rel, src)
		}
		return src, nil
	case path.Ext(rel) == ".proto":
		return r.transformProto(rel, src), nil
	case !ipTextRewritable(rel):
		// TypeScript and JavaScript name Go package directories only by
		// accident: listed, never rewritten.
		if !forgeOwned(src) {
			r.listMentions(rel, src)
		}
		return src, nil
	}
	if forgeOwned(src) {
		return src, nil
	}
	out, n := rewriteMentions(src, r.module, r.moving)
	if n > 0 {
		r.rep.Rewrites = append(r.rep.Rewrites, fmt.Sprintf("%s: %s", rel, r.moveSummary(mentionPackages(src, r.module, r.moving))))
	}
	return out, nil
}

// ipForgeProtoComments are the comment lines forge's config proto templates
// (config.proto.tmpl, frontend_config.proto.tmpl) wrote from v1.0.0 to v1.18
// that name a moved package — every one, from their git history. They are
// forge's text, in a file the project owns from birth: rewritten as the
// templates render them since v1.19.0. Any other proto mention is the
// project's own and is listed.
var ipForgeProtoComments = []string{
	"// produces a typed Go config loader in pkg/config/config_gen.go.",
	"// What forge generates per binary: a typed config + Load in pkg/config, a",
	"//     own Go package — and pkg/config/config_gen.go imports exactly ONE",
}

// transformProto rewrites the comment lines forge wrote into a proto
// (ipForgeProtoComments) for the packages moving, and lists every other
// mention the file still has.
func (r *ipRun) transformProto(rel string, src []byte) []byte {
	if forgeOwned(src) {
		return src
	}
	lines := strings.SplitAfter(string(src), "\n")
	var moved []ipPackage
	for i, line := range lines {
		body := strings.TrimRight(line, "\r\n")
		if !slices.Contains(ipForgeProtoComments, body) {
			continue
		}
		next := body
		for _, p := range r.moving {
			if strings.Contains(next, p.legacy) {
				next = strings.ReplaceAll(next, p.legacy, p.internal)
				if !slices.ContainsFunc(moved, func(q ipPackage) bool { return q.name == p.name }) {
					moved = append(moved, p)
				}
			}
		}
		lines[i] = next + line[len(body):]
	}
	out := []byte(strings.Join(lines, ""))
	if len(moved) > 0 {
		r.rep.Rewrites = append(r.rep.Rewrites, fmt.Sprintf("%s: forge's comments: %s", rel, r.moveSummary(moved)))
	}
	r.listMentions(rel, out)
	return out
}

// moveSummary renders "pkg/config → internal/config, …" for the packages named.
func (r *ipRun) moveSummary(pkgs []ipPackage) string {
	var from, to []string
	for _, p := range pkgs {
		from = append(from, p.legacy)
		to = append(to, p.internal)
	}
	return strings.Join(from, ", ") + " → " + strings.Join(to, ", ")
}

func (r *ipRun) transformGo(rel string, src []byte, owner string) []byte {
	if !bytes.Contains(src, []byte(r.module+"/pkg/")) {
		r.listGoMentions(rel, src)
		return src
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, rel, src, parser.ImportsOnly|parser.ParseComments)
	if err != nil {
		r.mentions = appendCapped(r.mentions, rel+": does not parse, so its imports of pkg/ were not checked — fix it, then re-run")
		return src
	}
	var edits []txEdit
	hit := map[string]ipPackage{}
	for _, spec := range f.Imports {
		imp, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		for _, p := range r.moving {
			old := r.module + "/" + p.legacy
			if imp != old && !strings.HasPrefix(imp, old+"/") {
				continue
			}
			if owner != r.module && !strings.HasPrefix(owner, r.module+"/") {
				o := r.outsiders[filepath.ToSlash(filepath.Dir(rel))]
				if o == nil {
					o = &ipOutsider{module: owner, pkgs: map[string]bool{}}
					r.outsiders[filepath.ToSlash(filepath.Dir(rel))] = o
				}
				o.pkgs[p.legacy] = true
				continue
			}
			quote := spec.Path.Value[:1]
			edits = append(edits, txEdit{
				start: fset.Position(spec.Path.Pos()).Offset,
				end:   fset.Position(spec.Path.End()).Offset,
				text:  quote + r.module + "/" + p.internal + strings.TrimPrefix(imp, old) + quote,
			})
			hit[p.name] = p
		}
	}
	if len(edits) == 0 {
		r.listGoMentions(rel, src)
		return src
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].start > edits[j].start })
	out := append([]byte(nil), src...)
	for _, e := range edits {
		out = append(out[:e.start], append([]byte(e.text), out[e.end:]...)...)
	}

	var pkgs []ipPackage
	for _, p := range r.moving {
		if _, ok := hit[p.name]; ok {
			pkgs = append(pkgs, p)
		}
	}
	note := ""
	if forgeOwned(src) {
		switch checksums.ClassifyPath(r.dir, rel, src) {
		case checksums.Pristine:
			// Re-certify what forge would have rendered for this content, so
			// the edit is not read as drift; generate refreshes it.
			if canon, err := checksums.CanonicalGoSource(checksums.GoImportsLocalPrefix(r.dir), rel, out); err == nil {
				out = canon
			}
			if stamped, ok := checksums.Stamp(rel, out); ok {
				out = stamped
			}
			note = " (forge-generated: re-certified; forge generate re-renders it)"
		case checksums.Modified:
			r.mentions = appendCapped(r.mentions, rel+": a forge-generated file with hand edits — its import was rewritten, "+
				"but forge generate will still report the edits; discard them with --force or take the file over with `forge project disown`")
		}
	}
	r.rep.Rewrites = append(r.rep.Rewrites, fmt.Sprintf("%s: imports %s%s", rel, r.moveSummary(pkgs), note))
	if !forgeOwned(src) {
		r.listGoMentions(rel, out)
	}
	return out
}

// listGoMentions lists the comments and strings of an owned Go file that
// still name a moved package's old path.
func (r *ipRun) listGoMentions(rel string, src []byte) {
	if forgeOwned(src) {
		return
	}
	r.listMentions(rel, src)
}

func (r *ipRun) listMentions(rel string, src []byte) {
	for _, m := range findMentions(src, r.module, r.moving) {
		r.mentions = appendCapped(r.mentions, fmt.Sprintf("%s:%d: still names %s — point it at %s",
			rel, 1+bytes.Count(src[:m.start], []byte("\n")), m.pkg.legacy, m.pkg.internal))
	}
}

// ipMentionCap bounds the file:line mentions listed.
const ipMentionCap = 30

func appendCapped(list []string, s string) []string {
	if len(list) >= ipMentionCap {
		return list
	}
	for _, have := range list {
		if have == s {
			return list
		}
	}
	return append(list, s)
}

// ipMention is one occurrence of a moved package's old path.
type ipMention struct {
	start int
	pkg   ipPackage
}

func isWordByte(c byte) bool {
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// findMentions finds each occurrence of a moving package's legacy directory
// in src that names a project path: preceded by nothing path-like (or by the
// project's own module path), optionally with a leading "/" or "./" anchor,
// and followed by the end of the path. It is not preceded by "/", ".", "-" or
// a word character, so ../pkg/config, forge/pkg/config and my-pkg/config are
// not it.
func findMentions(src []byte, module string, pkgs []ipPackage) []ipMention {
	var out []ipMention
	for _, p := range pkgs {
		needle := []byte(p.legacy)
		for off := 0; ; {
			k := bytes.Index(src[off:], needle)
			if k < 0 {
				break
			}
			i := off + k
			off = i + len(needle)
			qualified := module != "" && bytes.HasSuffix(src[:i], []byte(module+"/"))
			if end := i + len(needle); end < len(src) {
				c := src[end]
				// <module>/pkg/config.Version is an ldflags symbol; a bare
				// pkg/config.go is a file name.
				dotWord := c == '.' && end+1 < len(src) && isWordByte(src[end+1]) && !qualified
				if isWordByte(c) || c == '-' || dotWord {
					continue
				}
			}
			if qualified {
				out = append(out, ipMention{i, p})
				continue
			}
			j := i
			if j > 0 && src[j-1] == '/' {
				j--
				if j > 0 && src[j-1] == '.' {
					j--
				}
			}
			if j > 0 {
				if c := src[j-1]; isWordByte(c) || c == '/' || c == '.' || c == '-' {
					continue
				}
			}
			out = append(out, ipMention{i, p})
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].start < out[b].start })
	return out
}

// rewriteMentions replaces every mention findMentions finds, returning the
// new bytes and how many it replaced.
func rewriteMentions(src []byte, module string, pkgs []ipPackage) ([]byte, int) {
	ms := findMentions(src, module, pkgs)
	if len(ms) == 0 {
		return src, 0
	}
	var b bytes.Buffer
	last := 0
	for _, m := range ms {
		b.Write(src[last:m.start])
		b.WriteString(m.pkg.internal)
		last = m.start + len(m.pkg.legacy)
	}
	b.Write(src[last:])
	return b.Bytes(), len(ms)
}

// mentionPackages is the distinct packages src mentions, in package order.
func mentionPackages(src []byte, module string, pkgs []ipPackage) []ipPackage {
	seen := map[string]bool{}
	for _, m := range findMentions(src, module, pkgs) {
		seen[m.pkg.name] = true
	}
	var out []ipPackage
	for _, p := range pkgs {
		if seen[p.name] {
			out = append(out, p)
		}
	}
	return out
}

// reportOutside lists the nested modules outside the module path that import
// a moved package.
func (r *ipRun) reportOutside() {
	dirs := make([]string, 0, len(r.outsiders))
	for d := range r.outsiders {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	reported := map[string]bool{}
	for _, d := range dirs {
		o := r.outsiders[d]
		root := nearestModuleDir(r.dir, d)
		if reported[root] {
			continue
		}
		reported[root] = true
		var pkgs []string
		for p := range o.pkgs {
			pkgs = append(pkgs, r.module+"/"+p)
		}
		sort.Strings(pkgs)
		r.rep.Next = append(r.rep.Next, fmt.Sprintf(
			"%s: module %s imports %s but is not under %s, so it cannot import internal/ — "+
				"re-export what it uses from a package of your own under pkg/ (type Config = cfg.Config, var Load = cfg.Load)",
			root, o.module, strings.Join(pkgs, ", "), r.module))
	}
}

// nearestModuleDir is the project-relative directory of the go.mod at or
// above rel (a project-relative directory).
func nearestModuleDir(root, rel string) string {
	for d := rel; d != "." && d != "/" && d != ""; d = path.Dir(d) {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(d), "go.mod")); err == nil {
			return d
		}
	}
	return rel
}

var ipStateKeyREs = map[string]*regexp.Regexp{}

func stateKeyRE(p ipPackage) *regexp.Regexp {
	re, ok := ipStateKeyREs[p.name]
	if !ok {
		re = regexp.MustCompile(`"` + regexp.QuoteMeta(p.legacy) + `/([^"\s\\]*)"`)
		ipStateKeyREs[p.name] = re
	}
	return re
}

// planState carries forge's path-keyed ownership records to the new paths:
// the scaffold birth ledger's entry files, and the paths named in
// .forge/disowned.json and the legacy one-file ledger.
func (r *ipRun) planState() error {
	for _, p := range r.moving {
		root := filepath.Join(r.dir, filepath.FromSlash(checksums.ScaffoldedDir+"/"+p.legacy))
		n := 0
		err := filepath.WalkDir(root, func(abs string, d fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if d.IsDir() {
				return nil
			}
			content, err := os.ReadFile(abs)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(r.dir, abs)
			from := filepath.ToSlash(rel)
			to := checksums.ScaffoldedDir + "/" + p.internal + strings.TrimPrefix(from, checksums.ScaffoldedDir+"/"+p.legacy)
			_, statErr := os.Stat(filepath.Join(r.dir, filepath.FromSlash(to)))
			r.changes = append(r.changes, ipChange{from: from, to: to, content: content, mode: 0o644, keep: statErr == nil})
			n++
			return nil
		})
		if err != nil {
			return err
		}
		if n > 0 {
			r.rep.Rewrites = append(r.rep.Rewrites, fmt.Sprintf("%s/%s → %s/%s: %d scaffold birth %s carried",
				checksums.ScaffoldedDir, p.legacy, checksums.ScaffoldedDir, p.internal, n, plural(n, "record", "records")))
		}
	}
	for _, rel := range []string{checksums.DisownedFile, checksums.LegacyScaffoldedFile} {
		abs := filepath.Join(r.dir, filepath.FromSlash(rel))
		src, err := os.ReadFile(abs)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		out := src
		var touched []ipPackage
		for _, p := range r.moving {
			re := stateKeyRE(p)
			if re.Match(out) {
				out = re.ReplaceAll(out, []byte(`"`+p.internal+`/$1"`))
				touched = append(touched, p)
			}
		}
		if len(touched) == 0 {
			continue
		}
		info, err := os.Stat(abs)
		if err != nil {
			return err
		}
		r.changes = append(r.changes, ipChange{from: rel, to: rel, content: out, mode: info.Mode().Perm()})
		r.rep.Rewrites = append(r.rep.Rewrites, fmt.Sprintf("%s: records under %s", rel, r.moveSummary(touched)))
	}
	return nil
}

// apply writes every change, then removes the legacy directories that
// emptied.
func (r *ipRun) apply() error {
	for _, c := range r.changes {
		destAbs := filepath.Join(r.dir, filepath.FromSlash(c.to))
		if c.from == c.to {
			if err := writeFile(destAbs, c.content); err != nil {
				return err
			}
			continue
		}
		if !c.keep {
			if err := os.MkdirAll(filepath.Dir(destAbs), 0o755); err != nil {
				return err
			}
			if err := atomicfile.WriteFile(destAbs, c.content, c.mode); err != nil {
				return err
			}
		}
		if err := os.Remove(filepath.Join(r.dir, filepath.FromSlash(c.from))); err != nil {
			return err
		}
	}
	for _, rel := range r.deletes {
		if err := os.Remove(filepath.Join(r.dir, filepath.FromSlash(rel))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	for _, p := range r.moving {
		for _, root := range []string{p.legacy, checksums.ScaffoldedDir + "/" + p.legacy} {
			removeEmptyTree(filepath.Join(r.dir, filepath.FromSlash(root)))
		}
	}
	removeEmptyDirs(r.dir, "pkg", checksums.ScaffoldedDir+"/pkg")
	return nil
}

// removeEmptyTree removes root and every directory under it that holds no
// file, deepest first.
func removeEmptyTree(root string) {
	var dirs []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			dirs = append(dirs, p)
		}
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		if entries, err := os.ReadDir(dirs[i]); err == nil && len(entries) == 0 {
			_ = os.Remove(dirs[i])
		}
	}
}
