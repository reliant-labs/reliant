// Package generator — @reliantlabs/forge-web-runtime dependency resolution for
// generated frontends.
//
// Generated frontends import @reliantlabs/forge-web-runtime (the web twin of
// forge/pkg): connect.ts builds its interceptor stack from it, providers.tsx
// mounts RuntimeShell, the CRUD list pages render <Resource>. It is therefore
// a REAL dependency of shipped application code and belongs in
// "dependencies", never "devDependencies" — a production install
// (`npm ci --omit=dev`, the Next.js standalone Docker image) has to resolve
// it or `next build` fails.
//
// Which specifier to write is the whole job here, and it is the npm mirror of
// what project_pkgdep.go decides for forge/pkg:
//
//   - RELEASE flow: an ordinary semver range (webRuntimePublishedRange).
//     A released forge scaffolds a project that resolves the package from the
//     registry like any other dependency. A release build never emits a
//     `file:` specifier — the path would be meaningless on the user's disk.
//
//   - DEV flow: `file:<path-to-the-running-forge's-web-runtime>`. npm's
//     file: protocol symlinks the directory into node_modules, so a dev
//     forge's frontend resolves the package straight out of the checkout —
//     edits to web-runtime/src land in the project with nothing published,
//     nothing pushed and no reinstall. Because the dependency is DECLARED,
//     `npm install` maintains the link instead of pruning it, which a bare
//     symlink into node_modules could never survive.
//
// The dev path is written RELATIVE ("../../../../forge/web-runtime") or
// home-anchored ("~/src/forge/web-runtime") — never absolute. An absolute
// path carries the maintainer's home directory and username into a committed
// file, and npm resolves both of the other forms natively. When neither form
// can be expressed without embedding one, forge writes no dev specifier at
// all and says why.
package generator

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/frontenddeps"
	"github.com/reliant-labs/forge/internal/templates"
)

// WebRuntimePackage is the npm package name of forge's frontend runtime
// library.
const WebRuntimePackage = "@reliantlabs/forge-web-runtime"

// webRuntimePublishedRange is the semver range a scaffold declares when it is
// not bridged to a local checkout. It must name a PUBLISHED version, because
// `forge generate` raises every consumer to it. forge's release bookkeeping
// (scripts/release-forge.sh) writes it, with web-runtime/package.json's
// version, after scripts/release-web-runtime.sh has published that version,
// and records the version in webruntime_published_versions.txt.
// Pull requests never bump it, a breaking runtime change included: that change
// lands with no generator code that needs it, is released with the previous
// floor, and once npm serves the new minor (major from 1.0) the bookkeeping
// raises the floor, after which generator code may use the new API.
// TestWebRuntimeFloorIsAPublishedVersion fails a floor that recorded list
// does not name, and TestWebRuntimePublishedRangeTracksPackage
// holds its major.minor to package.json's. Generated service-hooks require
// createMutationCall/createServiceMutations, first published in 0.13.5, and
// the auth context imports identifyUser (#2065), first published in 0.13.11,
// and 0.13.12 is the first release that exports no session replay after
// analytics consent is withdrawn (#2159); a compatible latest release is
// insufficient when a lockfile retains the floor.
//
// 0.14.0 is such a breaking change: @hyperdx/otel-web and rrweb moved from the
// runtime's dependencies to exact optional peers (forge defect ae15c269), so
// an app importing './telemetry' must declare them. web-runtime/package.json
// declares 0.14.0 while this floor stays on ^0.13, the newest minor npm
// serves (TestWebRuntimeFloorIsAPublishedVersion); the release that publishes
// 0.14.0 raises it. The generate run that then raises a frontend to ^0.14
// declares them (EnsureTelemetryDependencies, which is inert for a ^0.13
// manifest), and a ^0.13 project that never regenerates keeps the runtime
// carrying them.
//
// The bookkeeping lands AFTER the release tag, so a released binary carries
// the previous floor (v1.8.0 scaffolds ^0.13.17; its commit published
// 0.13.19), and a pin of an untagged commit can generate code that only the
// next runtime release ships. Neither shows in a version number, so generate
// checks content: WebRuntimeContentNotices (webruntime_vocabulary.go).
const webRuntimePublishedRange = "^0.14.10"

// webRuntimeDepRe matches the package's entry wherever it already appears in a
// package.json, capturing everything up to (but not including) the value so a
// rewrite preserves the surrounding formatting byte for byte. The package name
// is unique in the file, so a single match is the entry.
var webRuntimeDepRe = regexp.MustCompile(`"` + regexp.QuoteMeta(WebRuntimePackage) + `"\s*:\s*("[^"]*")`)

// dependenciesOpenRe matches the opening brace of the top-level
// "dependencies" object, the insertion point for a frontend that predates the
// declared dependency.
var dependenciesOpenRe = regexp.MustCompile(`"dependencies"\s*:\s*\{`)

// webRuntimeDecision is what forge wants a frontend's package.json to say
// about the runtime package.
type webRuntimeDecision struct {
	// spec is the desired specifier, e.g. "^0.1.0" or "file:../../forge/web-runtime".
	spec string
	// authoritative reports whether forge should overwrite a DIFFERENT value
	// that is already there. False means "add the entry if it is missing, but
	// leave an existing one alone": a dev build that cannot locate its own
	// source tree has no business replacing a bridge somebody else set up.
	authoritative bool
}

// decideWebRuntimeDependency resolves the specifier for the frontend rooted at
// feAbs (an absolute path to frontends/<name>).
//
// The answer is the published range on EVERY build flavour, dev included.
// frontends/<name>/package.json is a tracked file, and the dev bridge moved
// out of it into a gitignored npm workspace root — see
// frontend_webruntime_devlink.go for the mechanism and why npm needs the link
// to come from a workspace member rather than a bare symlink.
//
// It stays authoritative so a dev build NORMALISES a manifest that an older
// forge already rewrote to `file:<path>`: those checkouts exist, and leaving
// the local path in place would keep them dirty forever.
func decideWebRuntimeDependency(_ string) webRuntimeDecision {
	return webRuntimeDecision{spec: webRuntimePublishedRange, authoritative: true}
}

// webRuntimePublishedRange is a MINIMUM, not an exact pin, and reconcileSpec
// is what makes that true of the file on disk.
//
// THE DEFECT THIS FIXES. Every generate rewrote the specifier to forge's own
// constant, unconditionally. So a project that had deliberately moved AHEAD of
// forge — the motivating case is a security bump published between two forge
// releases — was silently DOWNGRADED on the next `forge generate`, back to a
// range that resolves the vulnerable version. Nothing reported it: the rewrite
// is silent by design (it is idempotent bookkeeping), so the only evidence was
// a package.json diff nobody was looking for and a lockfile that quietly moved
// back.
//
// That is forge overriding a decision that is not forge's to make. forge's
// constant states the OLDEST web-runtime this generator's output is known to
// work against; it says nothing about newer ones, which are compatible by
// semver construction within the same major. A project pinning higher has more
// information than forge does — it knows about a release forge predates.
//
// So the rule is a floor, applied in the one direction that is forge's
// business:
//
//   - current is semver-GREATER THAN OR EQUAL to forge's minimum → keep the
//     project's specifier. It already satisfies the floor.
//   - current is BELOW the floor → raise it. This is the case forge exists to
//     fix: a project regenerated by a newer forge whose output needs a newer
//     runtime.
//   - current is not a comparable version range (a `file:` bridge, a git or
//     npm-alias specifier, anything unparseable) → forge's answer wins, which
//     preserves the stale-bridge normalisation above. "Not comparable" must
//     not be read as "higher"; an unparseable specifier has made no claim.
//
// Comparison is on the MINIMUM version each range admits, because that is the
// only thing a floor can be compared against. `^0.3.2` and `~0.3.2` and
// `>=0.3.2` all admit 0.3.2 as their lowest, so all three clear a 0.3.2 floor;
// `^0.3.1` does not.
func reconcileSpec(current string, decision webRuntimeDecision) string {
	if !decision.authoritative {
		return current
	}
	if specSatisfiesFloor(current, decision.spec) {
		return current
	}
	return decision.spec
}

// rangeOperator strips a leading npm range operator so the version underneath
// can be compared. Only the operators that express a MINIMUM are accepted:
// `^`, `~`, `>=` and a bare version. An exact `=x.y.z` also states a minimum
// of x.y.z for this purpose.
//
// `<` and `<=` are deliberately absent: they express a CEILING, so the lowest
// version they admit is 0 and they can never clear a floor. Returning false
// for them makes forge's answer win, which is correct — a project that has
// capped the runtime below forge's minimum is in a state forge should repair,
// not preserve.
var rangeOperator = regexp.MustCompile(`^\s*(\^|~|>=|=|v)?\s*(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)\s*$`)

// minimumVersion returns the lowest version a specifier admits, as a
// semver-comparable "vX.Y.Z", and whether the specifier is comparable at all.
//
// Anything with no parse — a `file:` path, a git URL, an npm alias, a compound
// range like ">=0.3.2 <0.4.0", "*", "latest" — returns false. A compound range
// is genuinely ambiguous to a regex and the safe reading is "forge decides":
// treating an unparsed string as satisfying the floor would reintroduce the
// silent-downgrade bug in the opposite direction, by letting a meaningless
// specifier survive.
func minimumVersion(spec string) (string, bool) {
	m := rangeOperator.FindStringSubmatch(spec)
	if m == nil {
		return "", false
	}
	v := "v" + m[2]
	if !semver.IsValid(v) {
		return "", false
	}
	return v, true
}

// specSatisfiesFloor reports whether current already admits a version at or
// above floor's minimum.
//
// A DIFFERENT MAJOR is not compared, it is refused. npm majors are not
// compatible with one another, so a project sitting on `^1.0.0` against a
// forge floor of `^0.3.2` has not "exceeded" the floor in any sense that makes
// forge's generated code work — and 0.x majors are stricter still, since under
// npm's caret semantics `^0.3.x` and `^0.4.x` are themselves incompatible
// ranges. Forge's answer wins there, so the mismatch surfaces as a specifier
// the project can see and argue with rather than as a silent acceptance.
func specSatisfiesFloor(current, floor string) bool {
	cur, ok := minimumVersion(current)
	if !ok {
		return false
	}
	min, ok := minimumVersion(floor)
	if !ok {
		return false
	}
	if semver.Major(cur) != semver.Major(min) {
		return false
	}
	// Within 0.x, npm treats the MINOR as the breaking-change axis, so
	// `^0.4.0` is not a compatible superset of `^0.3.2` — it is a different
	// incompatible line, exactly as v1 vs v2 would be.
	if semver.Major(cur) == "v0" && semver.MajorMinor(cur) != semver.MajorMinor(min) {
		return false
	}
	return semver.Compare(cur, min) >= 0
}

// resolvePath makes p absolute and resolves symlinks, best-effort: the
// comparisons in webRuntimeFileSpec only mean anything on canonical paths
// (macOS's /tmp is a symlink to /private/tmp, so an unresolved temp project
// would compute a relative path that npm then resolves differently).
func resolvePath(p string) string {
	if p == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return abs
}

// EnsureWebRuntimeDependency reconciles the @reliantlabs/forge-web-runtime entry in
// frontends/<name>/package.json so that npm — not forge — owns the link under
// node_modules.
//
// It runs at scaffold time (before the first `npm install`, so the very first
// install resolves the bridge) and again on every `forge generate`, which is
// what keeps it honest when a project is moved on disk or picked up by a
// differently-built forge. The edit is surgical: the entry's VALUE is replaced
// in place, so a hand-formatted, hand-extended package.json survives
// untouched, and a run that changes nothing writes nothing.
//
// Every failure is a warning. A frontend whose package.json forge cannot parse
// is the user's file to fix, and no dependency bookkeeping justifies failing
// their build.
//
// It reports whether it rewrote the manifest.
func EnsureWebRuntimeDependency(projectDir, feRelDir, feName string) bool {
	return ensureWebRuntimeDependency(projectDir, feRelDir, "frontend "+feName)
}

// EnsureWorkspaceHooksWebRuntimeDependency reconciles the same entry in
// packages/hooks/package.json — the workspace-mode home of the generated
// hooks. Those hooks type every error as ConnectClientError, imported from the
// runtime package, and a type-only import still has to RESOLVE: under pnpm's
// strict node_modules an undeclared package is simply not there. Declaring it
// is what makes the workspace layout typecheck.
//
// No-op when the manifest does not exist, so a non-workspace project calls it
// harmlessly.
func EnsureWorkspaceHooksWebRuntimeDependency(projectDir string) bool {
	return ensureWebRuntimeDependency(projectDir, filepath.Join("packages", "hooks"), "packages/hooks")
}

// ensureWebRuntimeDependency is the shared body. `label` names the manifest's
// package in the one line this prints when it writes a dev bridge.
func ensureWebRuntimeDependency(projectDir, relDir, label string) bool {
	pkgPath := filepath.Join(projectDir, relDir, "package.json")
	info, err := os.Stat(pkgPath)
	if err != nil {
		return false // no manifest here — nothing to reconcile
	}

	decision := decideWebRuntimeDependency(filepath.Join(projectDir, relDir))

	original, err := os.ReadFile(pkgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not read %s: %v\n", pkgPath, err)
		return false
	}
	text := string(original)

	current, found := currentWebRuntimeSpec(text)
	switch {
	case found && current == decision.spec:
		return false // already correct — idempotent and silent
	case found && !decision.authoritative:
		return false // declared, and forge has no better answer than what is there
	case found:
		// forge's constant is a FLOOR. A project holding a higher specifier
		// (a security bump published between forge releases) keeps it; only
		// one below the floor is raised. See reconcileSpec.
		want := reconcileSpec(current, decision)
		if want == current {
			return false // the project is at or above the floor — leave it alone
		}
		// Splice over the quoted value only; a literal splice keeps `$` in a
		// path from being read as a regexp expansion.
		at := webRuntimeDepRe.FindStringSubmatchIndex(text)
		text = text[:at[2]] + jsonString(want) + text[at[3]:]
	default:
		text, err = insertDependency(text, WebRuntimePackage, decision.spec)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not declare %s in %s: %v\n", WebRuntimePackage, pkgPath, err)
			return false
		}
	}

	// Never hand back a package.json that npm would refuse to read.
	if !json.Valid([]byte(text)) {
		fmt.Fprintf(os.Stderr, "warning: declaring %s in %s would have produced invalid JSON; left unchanged\n",
			WebRuntimePackage, pkgPath)
		return false
	}
	checksums.RecordPreWriteAbs(pkgPath)
	if err := atomicfile.WriteFile(pkgPath, []byte(text), info.Mode().Perm()); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not write %s: %v\n", pkgPath, err)
		return false
	}
	if strings.HasPrefix(decision.spec, "file:") {
		fmt.Printf("🔗 Dev forge build: %s depends on %s at %s (npm links it; live edits, nothing published)\n",
			label, WebRuntimePackage, strings.TrimPrefix(decision.spec, "file:"))
	}
	return true
}

// currentWebRuntimeSpec returns the specifier the manifest declares today.
func currentWebRuntimeSpec(text string) (string, bool) {
	m := webRuntimeDepRe.FindStringSubmatch(text)
	if m == nil {
		return "", false
	}
	var spec string
	if err := json.Unmarshal([]byte(m[1]), &spec); err != nil {
		return "", false
	}
	return spec, true
}

// insertDependency adds name@spec to the top-level "dependencies" object,
// matching the surrounding indentation.
func insertDependency(text, name, spec string) (string, error) {
	return insertIntoObject(text, dependenciesOpenRe, "dependencies", name, spec)
}

// jsonObjectMember records direct members without changing their original bytes.
type jsonObjectMember struct {
	name       string
	start, end int
	valueStart int
}

func jsonObjectMembers(text string) ([]jsonObjectMember, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if token != json.Delim('{') {
		return nil, fmt.Errorf("expected JSON object")
	}
	var members []jsonObjectMember
	for dec.More() {
		start := int(dec.InputOffset())
		start += len(text[start:]) - len(strings.TrimLeft(text[start:], " \t\r\n,"))
		token, err := dec.Token()
		if err != nil {
			return nil, err
		}
		name, ok := token.(string)
		if !ok {
			return nil, fmt.Errorf("expected object member name")
		}
		valueStart := int(dec.InputOffset())
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		end := int(dec.InputOffset())
		// The key token ends before the colon. Decode validated the separator;
		// skip it and JSON whitespace in the original text to locate the value.
		prefix := text[valueStart:end]
		valueStart += len(prefix) - len(strings.TrimLeft(prefix, " \t\r\n:"))
		members = append(members, jsonObjectMember{name: name, start: start, end: end, valueStart: valueStart})
	}
	_, err = dec.Token()
	return members, err
}

// insertIntoObject adds name@spec to the object whose opening brace openRe
// matches (key names it in the error), matching the surrounding indentation.
//
// The entry goes where npm and pnpm would put it: before the first entry
// whose name sorts after it, else after the last entry. It used to go first
// whatever its name, so `forge generate` added rrweb above @bufbuild/protobuf
// (obs 016c599b), and the next `npm install` re-sorted the file into a diff
// nobody asked for. Nothing else in the object moves.
func insertIntoObject(text string, _ *regexp.Regexp, key, name, spec string) (string, error) {
	members, err := jsonObjectMembers(text)
	if err != nil {
		return "", err
	}
	var loc []int
	var entries []jsonObjectMember
	for _, member := range members {
		if member.name != key {
			continue
		}
		entries, err = jsonObjectMembers(text[member.valueStart:member.end])
		if err != nil {
			return "", fmt.Errorf("%q object: %w", key, err)
		}
		loc = []int{member.start, member.valueStart + 1}
		break
	}
	if loc == nil {
		return "", fmt.Errorf("no %q object", key)
	}
	entry := jsonString(name) + ": " + jsonString(spec)
	for _, e := range entries {
		if e.name > name {
			// Before this direct member, at its original indentation.
			at := loc[1] - 1 + e.start
			lineStart := strings.LastIndexByte(text[:at], '\n') + 1
			indent := text[lineStart:at]
			if strings.TrimSpace(indent) != "" {
				return text[:at] + entry + ", " + text[at:], nil
			}
			return text[:at] + entry + ",\n" + indent + text[at:], nil
		}
	}
	if len(entries) > 0 {
		// After the last direct member's complete value, including nested JSON.
		last := entries[len(entries)-1]
		at := loc[1] - 1 + last.end
		lastStart := loc[1] - 1 + last.start
		lineStart := strings.LastIndexByte(text[:lastStart], '\n') + 1
		indent := text[lineStart:lastStart]
		if strings.TrimSpace(indent) != "" {
			return text[:at] + ", " + entry + text[at:], nil
		}
		return text[:at] + ",\n" + indent + entry + text[at:], nil
	}
	lineStart := strings.LastIndexByte(text[:loc[0]], '\n') + 1
	keyIndent := text[lineStart:loc[0]]
	if strings.TrimSpace(keyIndent) != "" {
		keyIndent = "  " // "dependencies" did not start its own line
	}
	entryIndent := keyIndent + "  "

	after := loc[1]
	rest := text[after:]
	trimmed := strings.TrimLeft(rest, " \t\r\n")
	if strings.HasPrefix(trimmed, "}") {
		// Empty object: no trailing comma, and re-indent the closing brace.
		skipped := len(rest) - len(trimmed)
		return text[:after] + "\n" + entryIndent + entry + "\n" + keyIndent + text[after+skipped:], nil
	}
	return text[:after] + "\n" + entryIndent + entry + "," + text[after:], nil
}

// jsonString quotes s as a JSON string literal.
func jsonString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(b)
}

// The HyperDX browser SDK is not @hyperdx/browser any more. web-runtime 0.13.18
// and earlier imported @hyperdx/browser and declared it an optional peer, so
// forge added it to every web frontend's package.json; a project that
// declares it keeps it, unused, until it removes it (the telemetry skill,
// "Upgrading"). What './telemetry' imports now, @hyperdx/otel-web and rrweb,
// the app declares itself: EnsureTelemetryDependencies
// (frontend_telemetry_deps.go).

// FrontendDependencyNotices is the read-only counterpart of
// EnsureWebRuntimeDependency, for a
// frontend whose package.json the project DISOWNED (`forge project disown
// <frontend>/package.json`): it reports what those would change instead of
// changing it, one line each.
//
// It used to be what every ADOPTED frontend got. That left an adopted app
// below the runtime floor after each forge bump that raised it — reliant's
// web app regenerated hooks calling runtime APIs its declared range did not
// have, and had to bump the range by hand every time. Adopted frontends are
// reconciled like scaffolded ones now; disowning the manifest is the opt-out.
// A dev forge build's `file:` bridge is never reported: it is machine-local
// by definition.
func FrontendDependencyNotices(projectDir, feRelDir string) []string {
	feDir := filepath.Join(projectDir, feRelDir)
	original, err := os.ReadFile(filepath.Join(feDir, "package.json"))
	if err != nil {
		return nil
	}
	text := string(original)
	var out []string

	decision := decideWebRuntimeDependency(feDir)
	if !strings.HasPrefix(decision.spec, "file:") {
		current, found := currentWebRuntimeSpec(text)
		switch {
		case !found:
			out = append(out, fmt.Sprintf("generated code imports %s, which package.json does not declare — `npm install %s@%s`",
				WebRuntimePackage, WebRuntimePackage, decision.spec))
		case decision.authoritative && current != decision.spec:
			if want := reconcileSpec(current, decision); want != current {
				out = append(out, fmt.Sprintf("package.json declares %s %s; this forge generates against %s — bump it when you review (`npm install %s@%s`)",
					WebRuntimePackage, current, want, WebRuntimePackage, want))
			}
		}
	}
	out = append(out, telemetryDependencyNotices(feDir, text)...)
	return append(out, eslintImportDependencyNotices(feDir, text)...)
}

// SyncFrontendLock brings the lockfile that governs feRelDir's package.json
// back in step with the dependency ranges forge manages there
// (WebRuntimePackage, the telemetry peers EnsureTelemetryDependencies
// declares, and the eslint import packages EnsureESLintImportDependencies
// declares).
//
// The Ensure* functions above rewrite those ranges in package.json and nothing
// else, so a project with a lockfile is left with one that records the OLD
// range: `npm ci` then fails ("package.json and package-lock.json are not in
// sync") until someone runs an install by hand. This runs the package
// manager's lockfile-only refresh (no node_modules, no lifecycle scripts) when,
// and only when, the lockfile disagrees about one of those packages. A project
// with no lockfile has nothing to refresh, and a lockfile that already agrees
// is never rewritten.
//
// It returns an error when the refresh could not run (no package manager on
// PATH, registry unreachable), naming the frontend and the exact command, so
// the inconsistency is never silent. FORGE_SKIP_NPM_INSTALL opts out of
// running a package manager; the command is printed instead.
func SyncFrontendLock(projectDir, feRelDir string) error {
	manifestDir := filepath.Join(projectDir, feRelDir)
	lock, ok := frontenddeps.FindLock(manifestDir, projectDir)
	if !ok {
		return nil
	}
	managed := append([]string{WebRuntimePackage}, telemetryPeers...)
	for _, p := range templates.ESLintImportPackages {
		managed = append(managed, p.Name)
	}
	drift, err := frontenddeps.LockDrift(lock, manifestDir, managed...)
	if err != nil {
		return fmt.Errorf("%s: compare package.json with %s: %w", feRelDir, lock.File, err)
	}
	if drift == nil {
		return nil
	}
	cmd := frontenddeps.LockRefreshCommand(lock, manifestDir)
	if os.Getenv("FORGE_SKIP_NPM_INSTALL") != "" {
		fmt.Fprintf(os.Stderr, "warning: %s/package.json and %s are out of sync (%s); FORGE_SKIP_NPM_INSTALL is set, so forge did not refresh it — run %s\n",
			feRelDir, lock.File, strings.Join(drift.Details, "; "), cmd)
		return nil
	}
	fmt.Printf("  ↻ %s: refreshing %s for the dependency ranges forge changed in package.json\n", feRelDir, lock.File)
	// Package managers can write these sidefiles even when the command
	// fails. Capture immediately before execution, not the whole frontend:
	// unrelated user files must never become this generate run's writes.
	var paths []string
	for _, base := range []string{"package.json", "package-lock.json", "pnpm-lock.yaml", "pnpm-workspace.yaml", "yarn.lock"} {
		if rel, err := filepath.Rel(projectDir, filepath.Join(lock.Dir, base)); err == nil {
			paths = append(paths, rel)
		}
	}
	checksums.CaptureExternalWrites(projectDir, paths...)
	if err := frontenddeps.RefreshLock(context.Background(), lock, manifestDir); err != nil {
		if devWebRuntimeBridged(projectDir) && frontenddeps.UnpublishedVersion(err, WebRuntimePackage) {
			// A dev build of forge raised the range to the runtime its own
			// checkout ships, which is published only when that forge is
			// released. The project already installs that runtime through the
			// .forge-link bridge, so nothing local is broken; only the tracked
			// lockfile cannot record a version the registry does not have yet.
			// Failing generate here left a dev build unable to generate at all.
			fmt.Fprintf(os.Stderr, "warning: %s/package.json asks for a %s range the registry has not published yet "+
				"(this dev build of forge ships it; the project uses it through the %s/ bridge), so %s was not refreshed. "+
				"Frozen installs (CI) will fail until that runtime is published; then run %s\n",
				feRelDir, WebRuntimePackage, devLinkDir, lock.File, cmd)
			return nil
		}
		return fmt.Errorf("%s/package.json changed but %s could not be refreshed, so `%s ci`-style frozen installs will fail until it is — run %s: %w",
			feRelDir, lock.File, lock.Runner, cmd, err)
	}
	return nil
}
