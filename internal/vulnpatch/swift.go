package vulnpatch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/vulnscan"
)

// Swift Package Manager: a Package.resolved pins every package of a Swift
// package (beside its Package.swift) or of an Xcode project or workspace
// (X.xcodeproj/project.xcworkspace/xcshareddata/swiftpm/Package.resolved),
// and the scanner reports each pin (package type swift).
//
// Rules:
//
//   - A finding is tied to every Package.resolved in the tree that pins the
//     package (by identity, or by the repository its purl names) at the
//     installed version. A pin on a branch or a bare revision has no version,
//     so it never matches.
//   - The target is ChooseTarget's: the lowest fixed version at or above the
//     installed one, inside its major unless AllowMajor.
//   - Beside a Package.swift, SwiftPM itself moves the pin: `swift package
//     update <identity>`. It resolves the newest version the manifest's
//     requirement admits, which may be newer than the target; one that is
//     still below the target means the requirement does not admit the fix,
//     and the bump fails naming it: raising a requirement in Package.swift is
//     a change to the package's code, the agent's.
//   - With no Package.swift (an Xcode project), the pin is rewritten in place:
//     its version to the target and its revision to the commit of the
//     target's tag, read from the package's repository (SwiftTags, `git
//     ls-remote`). Every other byte of the file is kept. Xcode builds with
//     the pin when the project's requirement admits it; the default
//     requirement (up to the next major) always does, since the target stays
//     in the installed major.
//   - A tag the repository does not have (neither 1.2.3 nor v1.2.3) fails the
//     bump; a ref is never guessed.

// EcosystemSwiftPM is a Swift package pinned by a Package.resolved.
const EcosystemSwiftPM Ecosystem = "swiftpm"

// SwiftTags is what an in-place Package.resolved bump asks of a package's
// repository: the commit a release tag names.
type SwiftTags interface {
	// CommitOf is the commit tag names in the git repository at location
	// (an https URL): an annotated tag's target. ErrTagNotFound when the
	// repository has no such tag.
	CommitOf(ctx context.Context, location, tag string) (string, error)
}

// LiveSwiftTags reads a repository with `git ls-remote <location>`, through
// run (nil is vulnscan.Exec). Only an https location with no credentials in it
// is read; git uses whatever credentials it already has and never prompts.
func LiveSwiftTags(run vulnscan.Runner) SwiftTags {
	if run == nil {
		run = vulnscan.Exec
	}
	return liveSwiftTags{run: run}
}

type liveSwiftTags struct{ run vulnscan.Runner }

func (l liveSwiftTags) CommitOf(ctx context.Context, location, tag string) (string, error) {
	u, err := url.Parse(location)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.HasPrefix(location, "-") {
		return "", fmt.Errorf("%w: %q is not an https repository forge will read", ErrTagNotFound, location)
	}
	if !tagName.MatchString(tag) || strings.HasPrefix(tag, "-") {
		return "", fmt.Errorf("%w: %q is not a tag forge will read", ErrTagNotFound, tag)
	}
	ref := "refs/tags/" + tag
	var out, errOut bytes.Buffer
	err = l.run(ctx, vulnscan.Command{
		Path:   "git",
		Args:   []string{"ls-remote", location, ref, ref + "^{}"},
		Env:    append(os.Environ(), "GIT_TERMINAL_PROMPT=0"),
		Stdout: &out, Stderr: &errOut,
	})
	if err != nil {
		return "", fmt.Errorf("git ls-remote %s %s: %v: %s", location, ref, err, Tail(errOut.String(), 400))
	}
	return parseLsRemote(out.String(), ref)
}

// swiftPin is one pin of a Package.resolved.
type swiftPin struct {
	identity string // lowercased
	location string
	version  string
	revision string
}

// swiftResolved is one Package.resolved.
type swiftResolved struct {
	rel, abs, dir string
	// manifest reports a Package.swift beside it: SwiftPM owns the file.
	manifest bool
	pins     []swiftPin
}

// readSwiftResolved reads a Package.resolved: format 1 ({"object": {"pins":
// [{"package", "repositoryURL", "state"}]}}) or 2 and 3 ({"pins":
// [{"identity", "location", "state"}]}).
func readSwiftResolved(root, abs string) (*swiftResolved, error) {
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	type state struct {
		Version  string `json:"version"`
		Revision string `json:"revision"`
	}
	type pin struct {
		Identity      string `json:"identity"`
		Location      string `json:"location"`
		Package       string `json:"package"`
		RepositoryURL string `json:"repositoryURL"`
		State         state  `json:"state"`
	}
	var doc struct {
		Pins   []pin `json:"pins"`
		Object struct {
			Pins []pin `json:"pins"`
		} `json:"object"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	sr := &swiftResolved{rel: relTo(root, abs), abs: abs, dir: filepath.Dir(abs)}
	if _, err := os.Stat(filepath.Join(sr.dir, "Package.swift")); err == nil {
		sr.manifest = true
	}
	for _, p := range append(doc.Pins, doc.Object.Pins...) {
		loc := p.Location
		if loc == "" {
			loc = p.RepositoryURL
		}
		id := p.Identity
		if id == "" {
			id = swiftIdentity(loc)
		}
		sr.pins = append(sr.pins, swiftPin{identity: strings.ToLower(id), location: loc, version: p.State.Version, revision: p.State.Revision})
	}
	return sr, nil
}

// swiftIdentity is SwiftPM's identity of a repository: its last path
// component without .git, lowercased.
func swiftIdentity(location string) string {
	loc := strings.TrimSuffix(strings.TrimRight(location, "/"), ".git")
	if i := strings.LastIndexAny(loc, "/:"); i >= 0 {
		loc = loc[i+1:]
	}
	return strings.ToLower(loc)
}

// swiftRepoPath is a location as a purl names it: host/path, without a
// scheme, a user or .git, lowercased.
func swiftRepoPath(location string) string {
	loc := strings.ToLower(strings.TrimSuffix(strings.TrimRight(location, "/"), ".git"))
	if u, err := url.Parse(loc); err == nil && u.Host != "" {
		return u.Host + u.Path
	}
	// scp-like git@github.com:owner/repo
	if at := strings.Index(loc, "@"); at >= 0 {
		loc = loc[at+1:]
	}
	return strings.Replace(loc, ":", "/", 1)
}

// matches reports whether the pin is the finding's package at its version.
func (p swiftPin) matches(pkg vulnscan.Package) bool {
	if p.version == "" || p.version != pkg.Version {
		return false
	}
	if strings.EqualFold(p.identity, pkg.Name) {
		return true
	}
	// pkg:swift/github.com/apple/swift-nio@2.29.0
	purl := strings.ToLower(strings.TrimPrefix(pkg.PURL, "pkg:swift/"))
	if i := strings.LastIndex(purl, "@"); i >= 0 {
		purl = purl[:i]
	}
	return purl != "" && purl == swiftRepoPath(p.location)
}

// resolveSwift ties a finding to every Package.resolved pinning it.
func (p *Plan) resolveSwift(r *Result, f vulnscan.Finding, idx *index, opts Options, at int) {
	r.Ecosystem = EcosystemSwiftPM
	type hit struct {
		file *swiftResolved
		pin  swiftPin
	}
	var hits []hit
	for _, sr := range idx.swift {
		for _, pin := range sr.pins {
			if pin.matches(f.Package) {
				hits = append(hits, hit{sr, pin})
				break
			}
		}
	}
	if len(hits) == 0 {
		r.Reason = fmt.Sprintf("no Package.resolved in the tree pins %s at %s", f.Package.Name, f.Package.Version)
		return
	}
	target, err := ChooseTarget(f.Package.Version, f.FixedIn, opts.AllowMajor)
	if err != nil {
		r.Reason = err.Error()
		if opts.Explicit && errors.Is(err, ErrNeedsMajor) {
			p.Refuse(fmt.Sprintf("%s (%s %s): %s", f.ID, f.Package.Name, f.Package.Version, err.Error()))
		}
		return
	}
	r.Target = strings.TrimPrefix(target, "v")
	for _, h := range hits {
		r.Manifests = append(r.Manifests, h.file.rel)
		b := &plannedBump{eco: EcosystemSwiftPM, manifest: h.file.rel, dir: h.file.dir, pkg: h.pin.identity, from: f.Package.Version, to: r.Target, direct: true, swift: &swiftBump{pin: h.pin, spm: h.file.manifest, allowMajor: opts.AllowMajor}}
		p.planSwift(b, at)
	}
	r.Status, r.Reason = StatusBumped, ""
}

// swiftBump is what a SwiftPM bump needs beyond plannedBump.
type swiftBump struct {
	pin swiftPin
	// spm: SwiftPM owns the file (`swift package update`); else it is
	// rewritten in place.
	spm        bool
	allowMajor bool
}

// planSwift adds b, merging it into a bump of the same pin in the same file
// (the higher target wins).
func (p *Plan) planSwift(b *plannedBump, result int) {
	for _, have := range p.bumps {
		if have.eco == EcosystemSwiftPM && have.manifest == b.manifest && have.pkg == b.pkg {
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

// applySwift bumps the pins of one Package.resolved.
func (p *Plan) applySwift(ctx context.Context, fx effects, bs []*plannedBump) ([][]string, []string, error) {
	first := bs[0]
	if first.swift.spm {
		cmds, edits, err := applySwiftPM(ctx, fx, bs)
		if err == nil {
			for _, b := range bs {
				for _, i := range b.results {
					p.Results[i].Target = b.to
				}
			}
		}
		return cmds, edits, err
	}
	tags := p.swiftTags
	if tags == nil {
		tags = LiveSwiftTags(fx.run)
	}
	path := filepath.Join(p.Dir, filepath.FromSlash(first.manifest))
	data, err := os.ReadFile(path)
	if err != nil {
		return [][]string{}, nil, err
	}
	edits := []string{}
	for _, b := range bs {
		if err := validateXcodeRequirement(ctx, fx.run, path, b); err != nil {
			return [][]string{}, edits, err
		}
		tag, sha, err := p.swiftCommitOf(ctx, tags, b.swift.pin.location, b.to)
		if err != nil {
			return [][]string{}, edits, err
		}
		data, err = rewriteSwiftPin(data, b.swift.pin, b.to, sha)
		if err != nil {
			return [][]string{}, edits, fmt.Errorf("%s: %w", first.manifest, err)
		}
		edits = append(edits, fmt.Sprintf("%s: %s %s (%s) -> %s (%s, tag %s)", first.manifest, b.pkg, b.from, shortSHA(b.swift.pin.revision), b.to, shortSHA(sha), tag))
	}
	if err := fx.writeFile(path, data); err != nil {
		return [][]string{}, edits, err
	}
	return [][]string{}, edits, nil
}

// validateXcodeRequirement delegates OpenStep plist parsing to Apple's tool.
// Workspace and transitive requirements cannot be proven from one project;
// refuse them rather than writing a pin Xcode might discard.
func validateXcodeRequirement(ctx context.Context, run vulnscan.Runner, resolved string, b *plannedBump) error {
	refuse := func(reason string) error {
		return fmt.Errorf("%s: cannot validate Xcode requirement for %s: %s; resolve the fixed version with Xcode and check the owning project's package requirement", b.manifest, b.pkg, reason)
	}
	project := filepath.Dir(resolved)
	for !strings.HasSuffix(project, ".xcodeproj") {
		parent := filepath.Dir(project)
		if parent == project {
			return refuse("no owning .xcodeproj")
		}
		project = parent
	}
	var out, stderr bytes.Buffer
	if err := run(ctx, vulnscan.Command{Path: "plutil", Args: []string{"-convert", "json", "-o", "-", filepath.Join(project, "project.pbxproj")}, Dir: project, Stdout: &out, Stderr: &stderr}); err != nil {
		return refuse(fmt.Sprintf("plutil failed: %v: %s", err, Tail(stderr.String(), 400)))
	}
	var doc struct {
		Objects map[string]struct {
			ISA         string `json:"isa"`
			URL         string `json:"repositoryURL"`
			Requirement struct {
				Kind    string `json:"kind"`
				Version string `json:"version"`
				Minimum string `json:"minimumVersion"`
				Maximum string `json:"maximumVersion"`
			} `json:"requirement"`
		} `json:"objects"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		return refuse("plutil did not return a readable project: " + err.Error())
	}
	found := false
	for _, obj := range doc.Objects {
		if obj.ISA != "XCRemoteSwiftPackageReference" || swiftRepoPath(obj.URL) != swiftRepoPath(b.swift.pin.location) {
			continue
		}
		found = true
		r := obj.Requirement
		admits := false
		switch r.Kind {
		case "exactVersion":
			admits = canonical(r.Version) != "" && compareVersions(b.to, r.Version) == 0
		case "upToNextMajorVersion", "upToNextMinorVersion":
			if canonical(r.Minimum) != "" && compareVersions(b.to, r.Minimum) >= 0 {
				low, target := strings.Split(canonical(r.Minimum), "."), strings.Split(canonical(b.to), ".")
				admits = low[0] == target[0] && (r.Kind == "upToNextMajorVersion" || low[1] == target[1])
			}
		case "versionRange":
			admits = canonical(r.Minimum) != "" && canonical(r.Maximum) != "" && compareVersions(b.to, r.Minimum) >= 0 && compareVersions(b.to, r.Maximum) < 0
		}
		if !admits {
			return refuse(fmt.Sprintf("requirement %q excludes %s or is unsupported", r.Kind, b.to))
		}
	}
	if !found {
		return refuse("no direct repository requirement (transitive pins need Xcode resolution)")
	}
	return nil
}

// applySwiftPM runs `swift package update` for the bumps' packages, then
// checks that SwiftPM reached each target.
func applySwiftPM(ctx context.Context, fx effects, bs []*plannedBump) ([][]string, []string, error) {
	first := bs[0]
	path := filepath.Join(first.dir, "Package.resolved")
	original, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	before, err := readSwiftResolved(first.dir, path)
	if err != nil {
		return nil, nil, err
	}
	restore := func(cause error) error {
		if err := atomicfile.WriteFile(path, original, 0o644); err != nil {
			return errors.Join(cause, fmt.Errorf("restore Package.resolved: %w", err))
		}
		return cause
	}
	args := []string{"package", "update"}
	for _, b := range bs {
		args = append(args, b.pkg)
	}
	argv := append([]string{"swift"}, args...)
	cmds := [][]string{argv}
	if fx.dry {
		// What SwiftPM resolves is known only once it has run.
		return cmds, nil, nil
	}
	var out bytes.Buffer
	if err := fx.run(ctx, vulnscan.Command{Path: "swift", Args: args, Dir: first.dir, Stdout: &out, Stderr: &out}); err != nil {
		return cmds, nil, restore(fmt.Errorf("%s: %v\n%s", strings.Join(argv, " "), err, Tail(out.String(), 2000)))
	}
	sr, err := readSwiftResolved(first.dir, filepath.Join(first.dir, "Package.resolved"))
	if err != nil {
		return cmds, nil, restore(fmt.Errorf("read Package.resolved after swift package update: %w", err))
	}
	var short []string
	// SwiftPM may also update other pins. Enforce the major policy on the
	// complete resolution, not only the requested packages.
	if !first.swift.allowMajor {
		for _, old := range before.pins {
			for _, pin := range sr.pins {
				if old.identity == pin.identity && old.version != "" && (canonical(pin.version) == "" || semverMajorNum(old.version) != semverMajorNum(pin.version)) {
					short = append(short, fmt.Sprintf("%s resolved from %s to %s across majors without --allow-major; Package.resolved restored", pin.identity, old.version, pin.version))
				}
			}
		}
	}
	actual := make([]string, len(bs))
	for i, b := range bs {
		got := ""
		for _, pin := range sr.pins {
			if pin.identity == b.pkg {
				got = pin.version
			}
		}
		actual[i] = got
		if canonical(got) == "" || compareVersions(got, b.to) < 0 {
			short = append(short, fmt.Sprintf("%s resolved to %q, below %s: Package.swift's requirement of %s does not admit the fix; raise it", b.pkg, got, b.to, b.pkg))
		}
	}
	if len(short) > 0 {
		return cmds, nil, restore(errors.New(strings.Join(short, "; ")))
	}
	for i, b := range bs {
		b.to = actual[i]
	}
	return cmds, nil, nil
}

// swiftCommitOf finds which spelling of the release (1.2.3 or v1.2.3) the
// repository tags, and its commit.
func (p *Plan) swiftCommitOf(ctx context.Context, tags SwiftTags, location, release string) (tag, sha string, err error) {
	key := "swift:" + location + "@" + release
	if c, ok := p.commitCache[key]; ok {
		return c.tag, c.sha, c.err
	}
	candidates := []string{release, "v" + release}
	err = fmt.Errorf("%w: %s has no tag %s", ErrTagNotFound, location, strings.Join(candidates, " or "))
	for _, c := range candidates {
		s, e := tags.CommitOf(ctx, location, c)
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

var (
	jsonVersionField  = regexp.MustCompile(`("version"\s*:\s*")([^"]*)(")`)
	jsonRevisionField = regexp.MustCompile(`("revision"\s*:\s*")([^"]*)(")`)
)

// rewriteSwiftPin sets the version and revision of one pin in a
// Package.resolved, changing no other byte: the pin's object is found by
// its identity (or, in format 1, its repositoryURL), and only its "version"
// and "revision" values are replaced.
func rewriteSwiftPin(data []byte, pin swiftPin, version, revision string) ([]byte, error) {
	start, end, ok := swiftPinObject(data, pin)
	if !ok {
		return nil, fmt.Errorf("no pin of %s at %s", pin.identity, pin.version)
	}
	obj := data[start:end]
	v := jsonVersionField.FindAllSubmatchIndex(obj, -1)
	r := jsonRevisionField.FindAllSubmatchIndex(obj, -1)
	if len(v) != 1 || len(r) != 1 || string(obj[v[0][4]:v[0][5]]) != pin.version || string(obj[r[0][4]:r[0][5]]) != pin.revision {
		return nil, fmt.Errorf("the pin of %s is not the one read (version %s, revision %s)", pin.identity, pin.version, pin.revision)
	}
	type span struct {
		from, to int
		value    string
	}
	spans := []span{{v[0][4], v[0][5], version}, {r[0][4], r[0][5], revision}}
	if spans[1].from < spans[0].from {
		spans[0], spans[1] = spans[1], spans[0]
	}
	var out bytes.Buffer
	out.Write(data[:start])
	at := 0
	for _, s := range spans {
		out.Write(obj[at:s.from])
		out.WriteString(s.value)
		at = s.to
	}
	out.Write(obj[at:])
	out.Write(data[end:])
	return out.Bytes(), nil
}

// swiftPinObject is the byte range of the JSON object of the pin whose
// "identity" (format 2, 3) or "repositoryURL" (format 1) names pin and
// whose state pins its version.
func swiftPinObject(data []byte, pin swiftPin) (start, end int, ok bool) {
	keys := []*regexp.Regexp{
		regexp.MustCompile(`"identity"\s*:\s*"` + regexp.QuoteMeta(pin.identity) + `"`),
	}
	if pin.location != "" {
		keys = append(keys, regexp.MustCompile(`"(?:repositoryURL|location)"\s*:\s*"`+regexp.QuoteMeta(pin.location)+`"`))
	}
	for _, key := range keys {
		for _, m := range key.FindAllIndex(data, -1) {
			s, e, found := enclosingObject(data, m[0])
			if !found {
				continue
			}
			if v := jsonVersionField.FindSubmatch(data[s:e]); len(v) == 4 && string(v[2]) == pin.version {
				return s, e, true
			}
		}
	}
	return 0, 0, false
}

// enclosingObject is the byte range of the innermost JSON object holding
// the byte at i, strings skipped.
func enclosingObject(data []byte, i int) (start, end int, ok bool) {
	depth := 0
	start = -1
	for j := i; j >= 0; j-- {
		switch data[j] {
		case '}':
			depth++
		case '{':
			if depth == 0 {
				start = j
			} else {
				depth--
			}
		}
		if start >= 0 {
			break
		}
	}
	if start < 0 {
		return 0, 0, false
	}
	depth, inString, escaped := 0, false, false
	for j := start; j < len(data); j++ {
		c := data[j]
		switch {
		case inString:
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
		case c == '"':
			inString = true
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				return start, j + 1, true
			}
		}
	}
	return 0, 0, false
}

func shortSHA(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}
