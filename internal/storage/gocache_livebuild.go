package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A trim can never see which cache entry a running build has resolved and not
// yet opened, but it can bound what that build might hold, from cmd/go's own
// contract (cmd/go/internal/cache): a lookup restamps an entry's mtime to now
// when the mtime is already more than mtimeInterval (1h) old. So an entry a
// process looked up at time t, at or after its start S, has an mtime of at
// least S-1h: either it was restamped to t, or it was already within the hour
// before t. An entry with an mtime older than S-1h was therefore never looked
// up by that process, and deleting it cannot fail it.
//
// The fixed 2h floor is that argument for a process younger than about an hour.
// A build older than that (a `go test -race ./...` gate runs 40-70 minutes)
// can hold an entry the floor no longer protects, so the cutoff is also held
// back to liveBuildMargin before the start of the oldest live toolchain
// process. That is a lease derived from the processes themselves, not a
// larger number: a build is covered for as long as it runs.
//
// A long-lived server (`go run` of a dev server, `forge generate --watch`) is
// not a build: it resolved its entries at start, and letting it pin the cache
// would make the budget unreachable for as long as it lives. So a process that
// may be one (mayServe) stops counting at goCacheLongLived. Every other
// toolchain process is a build for as long as goCacheLongestBuild: a `go test`,
// golangci-lint or `forge lint` can run past 3h on a loaded machine.
//
// A `go run` or `go tool` whose program is running has finished its build: it
// only waits on the child. Counting it held the whole cache back for as long
// as the program ran (2026-11-30: a `go run forge@v… project upgrade` an hour
// old held a 156 GiB cache filling at ~79 GiB/h, and the trim removed
// nothing), so on Linux it is not a build once it has a child that is not a
// toolchain process. What it still holds is the executable it runs, which may
// live in the cache as an executable entry and may re-exec itself: the trim
// never removes an entry a running process executes (runningCacheExecutables),
// which /proc shows. Elsewhere there is no /proc to protect the executable
// with, so the parent `go` keeps counting as a build, up to goCacheLongLived,
// as does every `go` there: without argv none can be told from a `go run`.

// liveBuildMargin is added to cmd/go's mtimeInterval (1h): a process's clock
// reading and the filesystem's mtime resolution are not exact.
const liveBuildMargin = 1*time.Hour + 5*time.Minute

// goCacheLongLived is the age past which a process that may be a server
// (mayServe) is taken to be one. It is three times the longest run timeout the
// gates here declare (60m).
const goCacheLongLived = 3 * time.Hour

// goCacheLongestBuild is the age past which any toolchain process is taken to
// be hung: the longest one can hold the trim back.
const goCacheLongestBuild = 12 * time.Hour

// goToolchainProcs are the commands that open entries in the Go build cache.
// gopls and other language servers keep their own cache and are not listed.
// forge itself, which loads packages in process, is judged by its command
// (forgeLoadsPackages).
var goToolchainProcs = map[string]bool{
	"go": true, "golangci-lint": true, "staticcheck": true, "govulncheck": true,
	"compile": true, "link": true, "vet": true, "asm": true, "cgo": true,
}

// liveBuildBound returns the latest mtime the trim may delete given the
// toolchain processes now running, and the age of the oldest one that
// counted. ok is false when no process counts: the floor alone is then the
// guard. A process table that cannot be read counts as a build goCacheLongLived
// old.
func (r Runner) liveBuildBound(ctx context.Context, now time.Time) (bound time.Time, oldest time.Duration, ok bool) {
	list := r.LiveToolchainAges
	if list == nil {
		if testing.Testing() {
			list = func(context.Context) ([]time.Duration, error) { return nil, nil }
		} else {
			list = psToolchainAges
		}
	}
	ages, err := list(ctx)
	if err != nil {
		// Fail closed: with no view of the builds, assume one goCacheLongLived
		// old, so the cutoff falls back to the age rule's reach. Not
		// goCacheLongestBuild: where this always fails (Windows) every trim
		// would then keep 13h.
		r.print("go build cache: cannot list running builds (%v); assuming one %s old\n", err, goCacheLongLived)
		ages = []time.Duration{goCacheLongLived}
	}
	for _, age := range ages {
		if age > goCacheLongestBuild {
			continue
		}
		oldest = max(oldest, age)
	}
	if oldest == 0 {
		return time.Time{}, 0, false
	}
	return now.Add(-oldest - liveBuildMargin), oldest, true
}

// initPIDNamespace is the Linux kernel's inode number for the initial PID
// namespace (PROC_PID_INIT_INO), what /proc/self/ns/pid reads in it.
const initPIDNamespace = "pid:[4026531836]"

// selfPIDNamespace is the readlink of /proc/self/ns/pid; a var so tests can
// answer.
var selfPIDNamespace = func() (string, error) { return os.Readlink("/proc/self/ns/pid") }

// errPartialProcessTable is a process table that cannot show every build on
// the machine: the trim runs in a PID namespace of its own (a sandboxed
// command, a container), so ps lists only that namespace's processes.
var errPartialProcessTable = errors.New("this process runs in a PID namespace of its own, so ps cannot see builds outside it")

// pidNamespaceIsPartial reports whether ps here lists only a nested PID
// namespace's processes. A trim run from a sandboxed command once saw no
// build while reliant's release-gate lint, 17 minutes into a load in another
// namespace, still held entries it had resolved; it treated the machine as
// idle and removed one ("could not import … could not load export data: open
// …/go-build-trusted/…-d: no such file or directory", v1.68.0-rc.2). A
// namespace that cannot be read is not judged partial: that is no evidence.
func pidNamespaceIsPartial() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	ns, err := selfPIDNamespace()
	return err == nil && ns != initPIDNamespace
}

// psToolchainAges is how long each running Go toolchain process has lived.
// It fails where the process table is partial (pidNamespaceIsPartial), so the
// lease fails closed rather than reading other namespaces' builds as none.
func psToolchainAges(ctx context.Context) ([]time.Duration, error) {
	if runtime.GOOS == "windows" {
		return nil, fmt.Errorf("process listing is not supported on windows")
	}
	if pidNamespaceIsPartial() {
		return nil, errPartialProcessTable
	}
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,etime=,comm=").Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	var argv func(string) ([]string, bool)
	if runtime.GOOS == "linux" {
		argv = procCmdline
	}
	return parsePsToolchainAges(string(out), argv), nil
}

// procCmdline is a process's argv from /proc/<pid>/cmdline: NUL-separated, so
// an argument holding a space stays one argument (ps's args column is a
// rendered command line, which loses those boundaries). ok is false when it
// cannot be read: the process is gone, or its argv is hidden.
func procCmdline(pid string) ([]string, bool) {
	b, err := os.ReadFile("/proc/" + pid + "/cmdline")
	if err != nil || len(b) == 0 {
		return nil, false
	}
	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00"), true
}

type psProc struct {
	pid, ppid string
	age       time.Duration
	name      string // comm, without a directory
}

// parsePsToolchainAges reads `ps -axo pid=,ppid=,etime=,comm=` output,
// keeping the processes of goToolchainProcs. comm may be a path on some
// systems, and may hold spaces (it is the last column). With argv (a
// process's exact argv, by pid; Linux's /proc), a `go run` or `go tool` whose
// program is running (goRunsProgram) is not a build and is left out. Without
// it every go counts. One that may be a server (mayServe) is left out past
// goCacheLongLived.
func parsePsToolchainAges(out string, argv func(pid string) ([]string, bool)) []time.Duration {
	var procs []psProc
	children := map[string][]int{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		age, ok := parsePsElapsed(f[2])
		if !ok {
			continue
		}
		name := strings.Join(f[3:], " ")
		if i := strings.LastIndexByte(name, '/'); i >= 0 {
			name = name[i+1:]
		}
		children[f[1]] = append(children[f[1]], len(procs))
		procs = append(procs, psProc{pid: f[0], ppid: f[1], age: age, name: name})
	}
	var ages []time.Duration
	for _, p := range procs {
		if !goToolchainProcs[p.name] && !forgeLoadsPackages(p, argv) {
			continue
		}
		if argv != nil && goRunsProgram(p, procs, children[p.pid], argv) {
			continue
		}
		if p.age > goCacheLongLived && mayServe(p, argv) {
			continue
		}
		ages = append(ages, p.age)
	}
	return ages
}

// mayServe reports whether p can be a long-lived server rather than a build: a
// `go run` or `go tool`, whose program may be one, or a `forge generate
// --watch`. Without argv (outside Linux) any go may be one. An argv that cannot
// be read fails closed: p is a build.
func mayServe(p psProc, argv func(string) ([]string, bool)) bool {
	if argv == nil {
		return p.name == "go"
	}
	if p.name == "go" {
		args, ok := argv(p.pid)
		if !ok {
			return false
		}
		sub := goSubcommand(args)
		return sub == "run" || sub == "tool"
	}
	// Only forge's own flags: `link -w` is not a watcher.
	if !forgeLoadsPackages(p, argv) {
		return false
	}
	args, _ := argv(p.pid)
	return slices.ContainsFunc(args, func(a string) bool { return a == "--watch" || a == "--watch=true" || a == "-w" })
}

// forgeLoaders are the forge commands that load Go packages in their own
// process, for minutes, as a matter of course. A long-lived forge (env, mcp, a
// queued slot) must not be here: it would hold the trim back while it lives.
var forgeLoaders = map[string]bool{"lint": true, "generate": true}

// forgeLoadsPackages reports whether p is a forge (or `reliant forge`) running
// one of forgeLoaders. go/packages takes export-data paths from a `go list`
// that has exited and reads them afterwards, so no toolchain process shows for
// it, and a trim removed what forge lint's contract linter was reading
// (control-plane#5549: "packages failed to load: …/go-build/…-d: no such file
// or directory"). Without a readable argv (outside Linux) it cannot tell.
func forgeLoadsPackages(p psProc, argv func(string) ([]string, bool)) bool {
	isForge := p.name == "forge" || strings.HasPrefix(p.name, "forge-")
	if argv == nil || !isForge && p.name != "reliant" {
		return false
	}
	args, ok := argv(p.pid)
	if !ok || len(args) == 0 {
		return false
	}
	if !isForge {
		if len(args) < 2 || args[1] != "forge" {
			return false
		}
		args = args[1:]
	}
	return forgeLoaders[forgeSubcommand(args)]
}

// forgeSubcommand skips forge's global flags, including the directory value
// accepted by --project-dir / -C (internal/cli.addGlobalFlags).
func forgeSubcommand(args []string) string {
	for i := 1; i < len(args); i++ {
		a := args[i]
		if a == "--project-dir" || a == "-C" {
			i++ // the directory is not the command
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return a
	}
	return ""
}

// goRunsProgram reports whether p is a `go run` or `go tool` that has built
// its program and is running it: it has a child that is neither a toolchain
// process (compile, link: still building) nor the GOCACHEPROG helper (`forge
// cache prog`, a child of every go command for its whole life). It fails
// closed: a go whose argv cannot be read, or a child whose argv cannot be read
// and so might be the helper, leaves p counting as a build.
func goRunsProgram(p psProc, procs []psProc, kids []int, argv func(string) ([]string, bool)) bool {
	if p.name != "go" {
		return false
	}
	args, ok := argv(p.pid)
	if !ok {
		return false
	}
	switch goSubcommand(args) {
	case "run", "tool":
	default:
		return false
	}
	for _, i := range kids {
		c := procs[i]
		if goToolchainProcs[c.name] {
			continue
		}
		cargs, ok := argv(c.pid)
		if !ok || isCacheProg(cargs) {
			continue
		}
		return true
	}
	return false
}

// goSubcommand is the go command's subcommand in argv: the first argument
// after argv[0] that is not a flag (`go -C dir run .` is a run).
func goSubcommand(args []string) string {
	for i := 1; i < len(args); i++ {
		a := args[i]
		if a == "-C" || a == "--C" {
			i++ // -C takes the next argument
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return a
	}
	return ""
}

// isCacheProg reports whether argv is a GOCACHEPROG helper's (`… cache prog …`).
func isCacheProg(args []string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "cache" && args[i+1] == "prog" {
			return true
		}
	}
	return false
}

// runningCacheExecutables is the set of cache entries under root that a
// running process executes (/proc/<pid>/exe), keyed <xx>/<hex>-d relative to
// root. A `go run` or `go tool` program is one of them once its
// executable is cached, and it may re-exec itself from that path; the trim
// never removes one. Nil where there is no /proc.
func runningCacheExecutables(root string) map[string]bool {
	if runtime.GOOS != "linux" {
		return nil
	}
	root = canonicalCacheRoot(root)
	pids, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	keep := map[string]bool{}
	for _, p := range pids {
		if p.Name()[0] < '0' || p.Name()[0] > '9' {
			continue
		}
		exe, err := os.Readlink("/proc/" + p.Name() + "/exe")
		if err != nil {
			continue
		}
		if e := cacheEntryOf(root, strings.TrimSuffix(exe, " (deleted)")); e != "" {
			keep[e] = true
		}
	}
	return keep
}

// cacheEntryOf is the cache entry that path lies inside, as <xx>/<name>
// relative to root, or "" when it is not inside one.
func cacheEntryOf(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return ""
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) < 2 || len(parts[0]) != 2 {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

// parsePsElapsed parses ps's etime: [[dd-]hh:]mm:ss.
func parsePsElapsed(s string) (time.Duration, bool) {
	var days int64
	if d, rest, found := strings.Cut(s, "-"); found {
		n, err := strconv.ParseInt(d, 10, 64)
		if err != nil {
			return 0, false
		}
		days, s = n, rest
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	var secs int64
	for _, p := range parts {
		n, err := strconv.ParseInt(p, 10, 64)
		if err != nil || n < 0 {
			return 0, false
		}
		secs = secs*60 + n
	}
	return time.Duration(days*86400+secs) * time.Second, true
}
