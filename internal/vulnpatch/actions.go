package vulnpatch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/vulnscan"
)

// GitHub Actions: a `uses: owner/repo[/path]@ref` in a workflow
// (.github/workflows/*.yml) or a composite action (action.yml) is a
// dependency the scanner reports (package type github-action) and the patch
// is the `uses:` line itself.
//
// Rules, each chosen so the edit is the smallest one that makes the advisory
// go away:
//
//   - A finding is tied to every file in the tree with a `uses:` of the same
//     repository (owner/repo, case-insensitively; a subpath action or a
//     reusable workflow counts for its repository) at the installed ref. The
//     installed ref is the finding's version: a tag (v35, v35.1.0) matches
//     that tag; a commit SHA matches a `uses:` of that SHA, whose trailing
//     `# v35.1.0` comment names the release it is. A SHA with no such
//     comment is skipped: which release it is is not known.
//   - The target is ChooseTarget's: the lowest fixed version at or above the
//     installed release, inside its major unless AllowMajor. A floating tag
//     is read the way the scanner read it: v35 is 35.0.0 and v35.1 is 35.1.0,
//     so the fix 46.0.1 is a major bump from v35, and 35.3.1 is not.
//   - The style of the original is kept. A tag becomes the fixed release's
//     exact tag (v35 -> v35.3.1: the floating tag the fix may not have been
//     moved to is not trusted); a SHA is moved to the commit of the fixed
//     release's tag and its comment to that tag. Pinning a tag to a SHA (or
//     the reverse) is a policy, not a fix.
//   - Only the ref (and a SHA's comment) is rewritten, in place, byte for
//     byte: the file is never parsed and re-marshalled. A `uses:` of a local
//     path (./) or a docker:// image is never touched.
//   - The fixed release's tag must exist in the repository, read through
//     ActionTags (`git ls-remote`); one that does not is a failed bump, never
//     a guessed ref.

// EcosystemActions is a GitHub Action referenced by a workflow or a
// composite action.
const EcosystemActions Ecosystem = "actions"

// actionUse is one `uses:` of a remote action.
type actionUse struct {
	name    string // owner/repo[/path], as written
	ref     string // the tag, branch or commit after @
	comment string // the version a trailing comment names ("" when none)
	line    int    // 1-based; 0 when the value cannot be edited in place
	col     int    // byte offset of ref within its line
}

// repo is the owner/repo the action lives in.
func (u actionUse) repo() string { return repoOf(u.name) }

// actionFile is one workflow or composite action file.
type actionFile struct {
	rel  string // relative to the tree
	abs  string
	dir  string // the directory a rescan covers
	uses []actionUse
}

func repoOf(name string) string {
	parts := strings.SplitN(name, "/", 3)
	if len(parts) < 2 {
		return name
	}
	return parts[0] + "/" + parts[1]
}

// isActionFile reports whether rel (slash-separated) is a workflow
// (.github/workflows/*.yml|yaml) or an action.yml|yaml.
func isActionFile(rel string) bool {
	base := filepath.Base(rel)
	if base == "action.yml" || base == "action.yaml" {
		return true
	}
	ext := filepath.Ext(base)
	if ext != ".yml" && ext != ".yaml" {
		return false
	}
	parts := strings.Split(rel, "/")
	return len(parts) >= 3 && parts[len(parts)-2] == "workflows" && parts[len(parts)-3] == ".github"
}

// githubRoot is the directory holding the .github directory rel is under,
// relative to the tree ("" when rel is not under one).
func githubRoot(rel string) (string, bool) {
	parts := strings.Split(rel, "/")
	for i, p := range parts[:len(parts)-1] {
		if p == ".github" {
			return strings.Join(parts[:i], "/"), true
		}
	}
	return "", false
}

var commentVersion = regexp.MustCompile(`(?:^|[\s=:@(])(v\d+(?:\.\d+){0,2}(?:-[0-9A-Za-z.]+)?|\d+(?:\.\d+){1,2}(?:-[0-9A-Za-z.]+)?)(?:$|[\s),;])`)

// versionInComment is the version a `# ...` comment names, with its byte
// range in s; ok is false when it names none.
func versionInComment(s string) (version string, start, end int, ok bool) {
	i := strings.IndexByte(s, '#')
	if i < 0 {
		return "", 0, 0, false
	}
	m := commentVersion.FindStringSubmatchIndex(s[i+1:])
	if m == nil {
		return "", 0, 0, false
	}
	start, end = i+1+m[2], i+1+m[3]
	return s[start:end], start, end, true
}

// readActionFile finds every remote `uses:` in a workflow or action file.
func readActionFile(root, abs string) (*actionFile, error) {
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	af := &actionFile{rel: relTo(root, abs), abs: abs, dir: filepath.Dir(abs)}
	if base, ok := githubRoot(af.rel); ok {
		af.dir = filepath.Join(root, filepath.FromSlash(base))
	}
	lines := strings.Split(string(data), "\n")
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var doc yaml.Node
		if err := dec.Decode(&doc); err != nil {
			if errors.Is(err, io.EOF) {
				return af, nil
			}
			return nil, err
		}
		collectUses(&doc, lines, af)
	}
}

// collectUses walks a YAML document for `uses` keys with a scalar value.
func collectUses(n *yaml.Node, lines []string, af *actionFile) {
	switch n.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if k.Value == "uses" && v.Kind == yaml.ScalarNode {
				if u, ok := parseUses(v, lines); ok {
					af.uses = append(af.uses, u)
				}
				continue
			}
			collectUses(v, lines, af)
		}
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, c := range n.Content {
			collectUses(c, lines, af)
		}
	}
}

var usesValue = regexp.MustCompile(`^([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+(?:/[^@\s]+)?)@(\S+)$`)

// parseUses reads one `uses:` value; ok is false for a local path, a
// docker:// image or anything that is not owner/repo@ref.
func parseUses(v *yaml.Node, lines []string) (actionUse, bool) {
	m := usesValue.FindStringSubmatch(v.Value)
	if m == nil || strings.HasPrefix(v.Value, "./") || strings.HasPrefix(v.Value, "docker://") {
		return actionUse{}, false
	}
	u := actionUse{name: m[1], ref: m[2]}
	if v.Line < 1 || v.Line > len(lines) {
		return u, true
	}
	line := lines[v.Line-1]
	from := 0
	for c := 1; c < v.Column && from < len(line); c++ {
		_, size := utf8.DecodeRuneInString(line[from:])
		from += size
	}
	at := strings.Index(line[from:], v.Value)
	if at < 0 {
		return u, true // a multi-line or escaped scalar: left to the agent
	}
	u.line = v.Line
	u.col = from + at + strings.LastIndex(v.Value, "@") + 1
	if c, _, _, ok := versionInComment(line[from+at+len(v.Value):]); ok {
		u.comment = c
	}
	return u, true
}

// matches reports whether the use is of the finding's package at its
// installed version, and the release it is.
func (u actionUse) matches(name, version string) (release string, ok bool) {
	if !strings.EqualFold(name, u.name) && !strings.EqualFold(name, u.repo()) {
		return "", false
	}
	switch {
	case isSHA(u.ref) && isSHA(version):
		if !strings.EqualFold(u.ref, version) {
			return "", false
		}
		return u.comment, true
	case u.ref == version:
		return u.ref, true
	}
	return "", false
}

// resolveAction ties a finding to every `uses:` it is about and plans each
// file's rewrite.
func (p *Plan) resolveAction(r *Result, f vulnscan.Finding, idx *index, opts Options, at int) {
	r.Ecosystem = EcosystemActions
	name, version := f.Package.Name, f.Package.Version
	type found struct {
		file *actionFile
		uses []actionUse
	}
	var hits []found
	releases := map[string]bool{}
	var noRelease, unwritable []string
	for _, af := range idx.actions {
		var h found
		for _, u := range af.uses {
			release, ok := u.matches(name, version)
			if !ok {
				continue
			}
			switch {
			case u.line == 0:
				unwritable = appendUnique(unwritable, af.rel)
			case release == "":
				noRelease = appendUnique(noRelease, af.rel)
			default:
				releases[release] = true
			}
			h.file, h.uses = af, append(h.uses, u)
		}
		if h.file != nil {
			hits = append(hits, h)
		}
	}
	switch {
	case len(hits) == 0:
		r.Reason = fmt.Sprintf("no workflow or action file in the tree uses %s@%s (.github/workflows/*.yml, action.yml)", name, version)
		return
	case len(unwritable) > 0:
		r.Reason = fmt.Sprintf("%s: the uses of %s is a multi-line or escaped value that cannot be rewritten in place", strings.Join(unwritable, ", "), name)
		return
	case len(noRelease) > 0:
		r.Reason = fmt.Sprintf("%s pins %s to commit %s with no `# vX.Y.Z` comment: which release it is is not known", strings.Join(noRelease, ", "), name, version)
		return
	case len(releases) > 1:
		r.Reason = fmt.Sprintf("the uses of %s %s name different releases (%s): which one the finding is about is not known", name, version, strings.Join(sortedSet(releases), ", "))
		return
	}
	release := sortedSet(releases)[0]
	target, err := ChooseTarget(release, f.FixedIn, opts.AllowMajor)
	if err != nil {
		r.Reason = err.Error()
		if opts.Explicit && errors.Is(err, ErrNeedsMajor) {
			p.Refuse(fmt.Sprintf("%s (%s %s): %s", f.ID, name, version, err.Error()))
		}
		return
	}
	if strings.HasPrefix(release, "v") && !strings.HasPrefix(target, "v") {
		target = "v" + target
	}
	r.Target = target
	if isFloatingTag(release) {
		p.Notes = appendUnique(p.Notes, fmt.Sprintf("%s: %s@%s is a floating tag, read as %s: it is moved to the exact tag %s, which may be older than what %s resolves to today", f.ID, name, release, strings.TrimPrefix(canonical(release), "v"), target, release))
	}
	for _, h := range hits {
		r.Manifests = append(r.Manifests, h.file.rel)
		p.planAction(&plannedBump{eco: EcosystemActions, manifest: h.file.rel, dir: h.file.dir, pkg: name, from: version, to: target, direct: true, uses: h.uses}, at)
	}
	r.Status, r.Reason = StatusBumped, ""
}

// planAction adds b, merging it into a bump of the same action at the same
// ref in the same file (the higher target wins).
func (p *Plan) planAction(b *plannedBump, result int) {
	for _, have := range p.bumps {
		if have.eco == EcosystemActions && have.manifest == b.manifest && have.pkg == b.pkg && have.from == b.from {
			if compareVersions(b.to, have.to) > 0 {
				have.to = b.to
			}
			have.results = appendInt(have.results, result)
			return
		}
	}
	b.results = []int{result}
	p.bumps = append(p.bumps, b)
}

// tagCommit is a cached ActionTags lookup.
type tagCommit struct {
	tag, sha string
	err      error
}

// commitOfRelease finds which spelling of the release (v1.2.3 or 1.2.3)
// the repository tags, and its commit.
func (p *Plan) commitOfRelease(ctx context.Context, tags ActionTags, repo, release string) (tag, sha string, err error) {
	key := repo + "@" + release
	if c, ok := p.commitCache[key]; ok {
		return c.tag, c.sha, c.err
	}
	candidates := []string{release}
	if strings.HasPrefix(release, "v") {
		candidates = append(candidates, strings.TrimPrefix(release, "v"))
	} else {
		candidates = append(candidates, "v"+release)
	}
	err = fmt.Errorf("%w: %s has no tag %s", ErrTagNotFound, repo, strings.Join(candidates, " or "))
	for _, c := range candidates {
		s, e := tags.CommitOf(ctx, repo, c)
		if e == nil {
			tag, sha, err = c, s, nil
			break
		}
		if !errors.Is(e, ErrTagNotFound) {
			err = e
			break
		}
	}
	if p.commitCache == nil {
		p.commitCache = map[string]tagCommit{}
	}
	p.commitCache[key] = tagCommit{tag, sha, err}
	return tag, sha, err
}

// applyActions rewrites the `uses:` lines of one file's bumps.
func (p *Plan) applyActions(ctx context.Context, run vulnscan.Runner, bs []*plannedBump) ([][]string, []string, error) {
	tags := p.actionTags
	if tags == nil {
		tags = LiveActions(run)
	}
	edits := []string{}
	type edit struct {
		use    actionUse
		newRef string
		newTag string
	}
	var todo []edit
	for _, b := range bs {
		tag, sha, err := p.commitOfRelease(ctx, tags, repoOf(b.pkg), b.to)
		if err != nil {
			return [][]string{}, edits, err
		}
		for _, i := range b.results {
			if p.Results[i].Target == b.to {
				p.Results[i].Target = tag
			}
		}
		b.to = tag
		for _, u := range b.uses {
			e := edit{use: u, newRef: tag}
			if isSHA(u.ref) {
				e.newRef, e.newTag = sha, tag
			}
			b.written = appendUnique(b.written, e.newRef)
			todo = append(todo, e)
		}
	}
	path := filepath.Join(p.Dir, filepath.FromSlash(bs[0].manifest))
	data, err := os.ReadFile(path)
	if err != nil {
		return [][]string{}, edits, err
	}
	lines := strings.Split(string(data), "\n")
	// Columns refer to the original file: rewrite each line right to left so
	// a longer replacement cannot shift the remaining edits on that line.
	sort.SliceStable(todo, func(i, j int) bool {
		if todo[i].use.line != todo[j].use.line {
			return todo[i].use.line < todo[j].use.line
		}
		return todo[i].use.col > todo[j].use.col
	})
	for _, e := range todo {
		u := e.use
		if u.line < 1 || u.line > len(lines) {
			return [][]string{}, edits, fmt.Errorf("%s has no line %d", bs[0].manifest, u.line)
		}
		l := lines[u.line-1]
		if u.col+len(u.ref) > len(l) || l[u.col:u.col+len(u.ref)] != u.ref {
			return [][]string{}, edits, fmt.Errorf("%s:%d no longer names %s@%s", bs[0].manifest, u.line, u.name, u.ref)
		}
		after := l[u.col+len(u.ref):]
		if e.newTag != "" {
			_, s, en, ok := versionInComment(after)
			if !ok {
				return [][]string{}, edits, fmt.Errorf("%s:%d no longer has a version comment after %s@%s", bs[0].manifest, u.line, u.name, u.ref)
			}
			after = after[:s] + e.newTag + after[en:]
		}
		lines[u.line-1] = l[:u.col] + e.newRef + after
		edit := fmt.Sprintf("%s:%d uses %s@%s -> %s@%s", bs[0].manifest, u.line, u.name, u.ref, u.name, e.newRef)
		if e.newTag != "" {
			edit += " # " + e.newTag
		}
		edits = append(edits, edit)
	}
	// atomicfile keeps the existing file's permission bits.
	if err := atomicfile.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		return [][]string{}, edits, err
	}
	return [][]string{}, edits, nil
}

// isFloatingTag reports whether tag names a major or minor line (v35, v35.1)
// rather than one release.
func isFloatingTag(tag string) bool {
	if isSHA(tag) {
		return false
	}
	t := strings.TrimPrefix(tag, "v")
	return t != "" && strings.Count(strings.SplitN(t, "-", 2)[0], ".") < 2
}

func sortedSet(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// wroteRef reports whether Apply wrote ref into a file for result i.
func (p *Plan) wroteRef(i int, ref string) bool {
	for _, b := range p.bumps {
		if b.eco != EcosystemActions {
			continue
		}
		for _, r := range b.results {
			if r != i {
				continue
			}
			for _, w := range b.written {
				if strings.EqualFold(w, ref) {
					return true
				}
			}
		}
	}
	return false
}
