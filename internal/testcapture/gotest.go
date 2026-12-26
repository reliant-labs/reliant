package testcapture

// What capture does to a `go test` command so Go's test cache stays both
// useful and sound across runs (docs: the testing/cache skill).
//
//   - Every command gets EnvNonce, a fresh value per capture. A test that
//     calls testkit.Uncached reads it, Go keys that package's cached result
//     on it, and so the package re-runs every time while the rest replay.
//   - A command that IS `go test` loses the calling run's own per-run paths
//     (perRunEnv): a test that reads one would key its package on a value no
//     later run repeats, and never replay. Capture's own exports (EnvRun,
//     EnvLane, EnvLaneDir) are its documented contract and stay.
//   - forge.yaml `ci.test.uncached` packages run with -count=1 in a second
//     `go test`, the rest as given (planGoTest).

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/reliant-labs/forge/internal/goexec"
)

// EnvNonce is a fresh value capture gives every command it runs, which
// testkit.Uncached reads (pkg/testkit.NonceEnv names the same variable).
const EnvNonce = "FORGE_TEST_NONCE"

// perRunEnv are the calling run's per-run values a `go test` child does not
// inherit, as forge's scripts/ci-go-test.sh drops them: GITHUB_STEP_SUMMARY
// (Actions names a new file per step) and CI_LOG_DIR (`task ci` and `forge ci
// gate` make a new log dir per run). The scripts that set them read them
// themselves.
//
// FORGE_SLOT_HELD, which that script also drops, stays: it is the lease that
// lets a forge command a test runs (`forge generate`) skip the slot queue its
// own parent holds a slot of, and hostslot reads it through os.Environ, which
// Go's test cache does not key on. forge's internal/cli reads it by name, and
// its lanes drop it in ci-go-test.sh, where its TestMain disables ambient
// slots.
var perRunEnv = []string{"GITHUB_STEP_SUMMARY", "CI_LOG_DIR"}

// newNonce is a fresh EnvNonce value.
func newNonce() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// commandEnv is the environment argv runs with: env without the per-run
// values capture replaces or drops, plus exports and a fresh nonce. A `go
// test` runs with -pgo=off unless its GOFLAGS or its own flags choose a
// profile (goexec.WithPGOOff).
func commandEnv(argv, env []string, exports ...string) []string {
	drop := []string{EnvNonce}
	if isGoTest(argv) {
		drop = append(drop, perRunEnv...)
		env = goexec.WithPGOOff(env)
	}
	for _, kv := range exports {
		name, _, _ := strings.Cut(kv, "=")
		drop = append(drop, name)
	}
	out := slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(drop, name)
	})
	return append(append(out, exports...), EnvNonce+"="+newNonce())
}

// isGoTest reports whether argv runs `go test`.
func isGoTest(argv []string) bool {
	return len(argv) >= 2 && strings.TrimSuffix(filepath.Base(argv[0]), ".exe") == "go" && argv[1] == "test"
}

// goTestValueFlags are the `go test` flags (build and test) whose value may
// be the next argument. Every other flag is a boolean, or names its value
// with `=`.
var goTestValueFlags = map[string]bool{
	"C": true, "p": true, "asmflags": true, "buildmode": true, "compiler": true, "gccgoflags": true,
	"gcflags": true, "installsuffix": true, "ldflags": true, "mod": true, "modfile": true, "overlay": true,
	"pgo": true, "pkgdir": true, "tags": true, "toolexec": true, "o": true, "exec": true, "covermode": true,
	"coverpkg": true, "vet": true, "bench": true, "benchtime": true, "blockprofile": true,
	"blockprofilerate": true, "count": true, "coverprofile": true, "cpu": true, "cpuprofile": true,
	"fuzz": true, "fuzzcachedir": true, "fuzzminimizetime": true, "fuzztime": true, "list": true,
	"memprofile": true, "memprofilerate": true, "mutexprofile": true, "mutexprofilefraction": true,
	"outputdir": true, "parallel": true, "run": true, "skip": true, "shuffle": true, "timeout": true,
	"trace": true,
}

// goTestArgs is a `go test` command split into its flags (each a slice: the
// flag and, when separate, its value), its package arguments and what
// follows -args.
type goTestArgs struct {
	flags    [][]string
	packages []string
	rest     []string
}

// parseGoTest splits argv (a `go test` command). ok is false for a command
// whose packages it cannot name with certainty.
func parseGoTest(argv []string) (goTestArgs, bool) {
	var a goTestArgs
	args := argv[2:]
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "-args" || arg == "--args" {
			a.rest = args[i:]
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			a.packages = append(a.packages, arg)
			continue
		}
		name := strings.TrimLeft(arg, "-")
		if before, _, has := strings.Cut(name, "="); has {
			a.flags = append(a.flags, []string{arg})
			name = before
		} else if goTestValueFlags[name] {
			if i+1 >= len(args) {
				return a, false
			}
			a.flags = append(a.flags, []string{arg, args[i+1]})
			i++
		} else {
			a.flags = append(a.flags, []string{arg})
		}
		switch name {
		case "C", "c", "o", "exec", "modfile", "overlay":
			// Another directory, no run, or a go.mod/overlay the package
			// listing would have to repeat: run the command as one.
			return a, false
		}
	}
	return a, true
}

// flag is the value of the last -name flag, and whether one is set.
func (a goTestArgs) flag(name string) (string, bool) {
	val, found := "", false
	for _, f := range a.flags {
		n, v, has := strings.Cut(strings.TrimLeft(f[0], "-"), "=")
		if n != name {
			continue
		}
		found = true
		switch {
		case has:
			val = v
		case len(f) == 2:
			val = f[1]
		default:
			val = "true"
		}
	}
	return val, found
}

// argv rebuilds a `go test` command over packages, with extra flags first.
func (a goTestArgs) argv(goBin string, packages []string, extra ...string) []string {
	out := append([]string{goBin, "test"}, extra...)
	for _, f := range a.flags {
		out = append(out, f...)
	}
	out = append(out, packages...)
	return append(out, a.rest...)
}

// withCoverprofile is a copy of a whose -coverprofile names file instead.
func (a goTestArgs) withCoverprofile(file func(string) string) goTestArgs {
	b := a
	b.flags = make([][]string, len(a.flags))
	for i, f := range a.flags {
		n, v, has := strings.Cut(strings.TrimLeft(f[0], "-"), "=")
		switch {
		case n != "coverprofile":
			b.flags[i] = f
		case has:
			b.flags[i] = []string{"-coverprofile=" + file(v)}
		case len(f) == 2:
			b.flags[i] = []string{f[0], file(f[1])}
		default:
			b.flags[i] = f
		}
	}
	return b
}

// uncachedProfile is where the uncached invocation writes the coverage the
// command asked for at p: beside it, so a lane directory holds both.
func uncachedProfile(p string) string {
	ext := path.Ext(p)
	return strings.TrimSuffix(p, ext) + ".uncached" + ext
}

// listPackages resolves package patterns to import paths with `go list`.
type listPackages func(ctx context.Context, goBin string, env []string, buildFlags []string, patterns []string) ([]string, error)

func goList(ctx context.Context, goBin string, env []string, buildFlags []string, patterns []string) ([]string, error) {
	args := append(append([]string{"list", "-e", "-f", "{{.ImportPath}}"}, buildFlags...), patterns...)
	cmd := exec.CommandContext(ctx, goBin, args...)
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, &listError{err: err, stderr: strings.TrimSpace(stderr.String())}
	}
	return strings.Fields(string(out)), nil
}

type listError struct {
	err    error
	stderr string
}

func (e *listError) Error() string {
	if e.stderr == "" {
		return e.err.Error()
	}
	return e.err.Error() + ": " + e.stderr
}

// planGoTest is how capture runs argv when uncached names packages that must
// never replay a cached result: the command's own packages minus those, as
// given, then those with -count=1 (each with the command's flags; a
// -coverprofile of the second goes beside the first's). note says what was
// done, for stderr; "" when argv runs unchanged.
//
// Two invocations rather than a nonce: a package's cached result keys only
// on what its own tests read, and no environment change reaches a package
// that reads nothing of forge's. -count=1 on exactly those packages is the
// one switch Go offers, and it holds for any test. Whatever capture cannot
// split with certainty (packages it cannot list, -C, -c, -o, -exec) runs as
// one command with -count=1: uncached, as before the fallback existed.
func planGoTest(ctx context.Context, argv, env, uncached []string, list listPackages) (plan [][]string, note string) {
	if len(uncached) == 0 || !isGoTest(argv) {
		return [][]string{argv}, ""
	}
	a, ok := parseGoTest(argv)
	if _, counted := a.flag("count"); counted {
		return [][]string{argv}, "" // the command chose its own -count
	}
	if !ok {
		return [][]string{withCount(argv)}, "ci.test.uncached: this go test command cannot be split by package, so it runs uncached (-count=1)"
	}
	var buildFlags []string
	for _, name := range []string{"tags", "mod"} {
		if v, set := a.flag(name); set {
			buildFlags = append(buildFlags, "-"+name+"="+v)
		}
	}
	patterns := a.packages
	if len(patterns) == 0 {
		patterns = []string{"."}
	}
	pkgs, err := list(ctx, argv[0], env, buildFlags, patterns)
	if err != nil || len(pkgs) == 0 {
		why := "go list found no packages"
		if err != nil {
			why = "go list: " + err.Error()
		}
		return [][]string{withCount(argv)}, "ci.test.uncached: " + why + "; running the command uncached (-count=1)"
	}
	var cached, fresh []string
	for _, p := range pkgs {
		if slices.ContainsFunc(uncached, func(pattern string) bool { return MatchPackage(pattern, p) }) {
			fresh = append(fresh, p)
		} else {
			cached = append(cached, p)
		}
	}
	switch {
	case len(fresh) == 0:
		return [][]string{argv}, ""
	case len(cached) == 0:
		return [][]string{withCount(argv)}, "ci.test.uncached: every package runs uncached (-count=1)"
	}
	return [][]string{
		a.argv(argv[0], cached),
		a.withCoverprofile(uncachedProfile).argv(argv[0], fresh, "-count=1"),
	}, "ci.test.uncached: " + plural(len(fresh), "package") + " run uncached (-count=1) after the rest: " +
		strings.Join(fresh, " ")
}

// withCount is argv with -count=1 ahead of its flags.
func withCount(argv []string) []string {
	return append([]string{argv[0], argv[1], "-count=1"}, argv[2:]...)
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

// MatchPackage reports whether pattern names pkg (a Go import path).
//
// Three spellings are accepted because three are what people write: the full
// import path (what `go test -json` prints), the tail fragment they think in
// ("internal/threads"), and either with Go's own "/..." subtree suffix. The
// tail form requires a "/" boundary, so "db" cannot match "…/internal/scaffolddb".
func MatchPackage(pattern, pkg string) bool {
	pattern = strings.TrimSuffix(strings.TrimSpace(pattern), "/")
	pattern = strings.TrimPrefix(pattern, "./")
	if pattern == "" {
		return false
	}
	if base, ok := strings.CutSuffix(pattern, "/..."); ok {
		return matchExact(base, pkg) || matchExact(base, trimLastSegments(pkg, base))
	}
	return matchExact(pattern, pkg)
}

// matchExact matches a full import path or a "/"-bounded tail of one.
func matchExact(pattern, pkg string) bool {
	return pkg == pattern || strings.HasSuffix(pkg, "/"+pattern)
}

// trimLastSegments walks pkg's prefixes so a "/..." pattern matches a package
// nested under the named directory: pattern "internal/db" against package
// "…/internal/db/migrations" tries "…/internal/db" and matches.
func trimLastSegments(pkg, base string) string {
	segs := strings.Count(base, "/") + 1
	parts := strings.Split(pkg, "/")
	for n := len(parts) - 1; n >= segs; n-- {
		candidate := strings.Join(parts[:n], "/")
		if matchExact(base, candidate) {
			return candidate
		}
	}
	return pkg
}
