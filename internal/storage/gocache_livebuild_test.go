package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestParsePsElapsed(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"00:05":       5 * time.Second,
		"12:34":       12*time.Minute + 34*time.Second,
		"1:02:03":     time.Hour + 2*time.Minute + 3*time.Second,
		"2-03:04:05":  48*time.Hour + 3*time.Hour + 4*time.Minute + 5*time.Second,
		"10-00:00:00": 240 * time.Hour,
	} {
		got, ok := parsePsElapsed(in)
		if !ok || got != want {
			t.Errorf("parsePsElapsed(%q) = %v, %v; want %v", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "5", "a:b", "1-2", "1:2:3:4", "-1:00"} {
		if d, ok := parsePsElapsed(in); ok {
			t.Errorf("parsePsElapsed(%q) = %v, want a parse failure", in, d)
		}
	}
}

func TestParsePsToolchainAgesKeepsOnlyTheToolchain(t *testing.T) {
	out := strings.Join([]string{
		"  10   1    10:00 go go test ./...",
		"  11  10  1:05:00 /usr/local/go/pkg/tool/linux_amd64/compile /usr/local/go/pkg/tool/linux_amd64/compile -o x",
		"  12   1    02:00 golangci-lint golangci-lint run",
		"  13   1    99:00 bash bash",
		"  14   1    99:00 gopls gopls",
		"  15   1 3-00:00:00 vet vet",
		"garbage",
	}, "\n")
	ps, argv := psFixture(out)
	got := parsePsToolchainAges(ps, argv)
	want := []time.Duration{10 * time.Minute, time.Hour + 5*time.Minute, 2 * time.Minute, 72 * time.Hour}
	if len(got) != len(want) {
		t.Fatalf("ages = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ages = %v, want %v", got, want)
		}
	}
}

// A `go run` or `go tool` running its program has finished its build and no
// longer holds the cache back (2026-11-30: an hour-old `go run forge@v…
// project upgrade` held a 156 GiB cache untrimmable). One still compiling, a
// `go test` running its test binaries, and any go with only its GOCACHEPROG
// helper as a child, still count.
func TestParsePsToolchainAgesSkipsAGoRunWhoseProgramRuns(t *testing.T) {
	out := strings.Join([]string{
		// go run, its cache prog and its program: done building.
		"  100    1  1:00:00 go go run github.com/reliant-labs/forge/cmd/forge@v1.2.3 project upgrade",
		"  101  100  1:00:00 forge /usr/local/libexec/forge-cache/forge cache prog --trusted /t",
		"  102  100    59:00 forge /tmp/go-build1/b001/exe/forge project upgrade",
		// go -C dir tool, still linking: building.
		"  200    1    20:00 go go -C /src tool stringer",
		"  201  200    20:00 forge forge cache prog --trusted /t",
		"  202  200    00:10 link /go/pkg/tool/linux_amd64/link -o x",
		// go test running a test binary: building.
		"  300    1    30:00 go go test ./...",
		"  301  300    00:05 chat.test /tmp/go-build2/b3/chat.test",
		// go run with only its cache prog: building.
		"  400    1    40:00 go go run ./cmd/gen",
		"  401  400    40:00 forge forge cache prog",
	}, "\n")
	ps, argv := psFixture(out)
	got := parsePsToolchainAges(ps, argv)
	want := []time.Duration{20 * time.Minute, 10 * time.Second, 30 * time.Minute, 40 * time.Minute}
	if len(got) != len(want) {
		t.Fatalf("ages = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ages = %v, want %v", got, want)
		}
	}
	// Without /proc to protect the running executable, the go run counts.
	if got := parsePsToolchainAges(ps, nil); len(got) != len(want)+1 || got[0] != time.Hour {
		t.Fatalf("without argv the go run must count: %v", got)
	}
	// An argv that cannot be read fails closed: the go counts, and so does a
	// go whose only non-toolchain child's argv is unreadable (it may be the
	// cache prog).
	if got := parsePsToolchainAges(ps, func(string) ([]string, bool) { return nil, false }); len(got) != len(want)+1 {
		t.Fatalf("an unreadable argv must count the go run: %v", got)
	}
	hidden := func(pid string) ([]string, bool) {
		if pid == "102" {
			return nil, false
		}
		return argv(pid)
	}
	if got := parsePsToolchainAges(ps, hidden); len(got) != len(want)+1 {
		t.Fatalf("a go run whose child's argv is unreadable must count: %v", got)
	}
}

// forge lint and forge generate load packages in process, after the `go list`
// that named the cache files has exited, so they count as builds themselves
// (control-plane#5549). forge's other commands, and reliant's, do not.
func TestParsePsToolchainAgesCountsForgeLoadingPackages(t *testing.T) {
	out := strings.Join([]string{
		"  100    1    12:00 forge /x/.tools/bin/forge lint --quiet",
		"  101    1    11:00 forge forge -C /src generate",
		"  102    1    10:00 reliant reliant forge lint --scope internal/x",
		"  103    1    09:00 forge-c775e463d forge-c775e463da1d lint",
		"  200    1  2:00:00 forge forge env up dev",
		"  201    1  2:00:00 forge forge machine slot run -- forge lint",
		"  202    1  2:00:00 forge forge cache prog --trusted /t",
		"  203    1  2:00:00 reliant reliant daemon start",
		"  204    1  2:00:00 reliant reliant lint",
	}, "\n")
	ps, argv := psFixture(out)
	got := parsePsToolchainAges(ps, argv)
	want := []time.Duration{12 * time.Minute, 11 * time.Minute, 10 * time.Minute, 9 * time.Minute}
	if !slices.Equal(got, want) {
		t.Fatalf("ages = %v, want %v", got, want)
	}
}

func TestForgeLoadsPackagesWithGlobalFlags(t *testing.T) {
	for _, name := range []string{"forge", "reliant"} {
		for _, flags := range [][]string{
			{"--project-dir", "/src"},
			{"--project-dir=/src"},
			{"-C", "/src"},
			{"-C=/src"},
			{"-C/src"},
			{"--project-dir", "lint"}, // a directory named like a loader
		} {
			for _, command := range []string{"lint", "generate", "env"} {
				t.Run(name+"/"+strings.Join(flags, " ")+"/"+command, func(t *testing.T) {
					args := []string{name}
					if name == "reliant" {
						args = append(args, "forge")
					}
					args = append(args, flags...)
					args = append(args, command)
					argv := func(string) ([]string, bool) { return args, true }
					want := command != "env"
					if got := forgeLoadsPackages(psProc{name: name}, argv); got != want {
						t.Fatalf("forgeLoadsPackages(%q) = %v, want %v", args, got, want)
					}
				})
			}
		}
	}
}

// The classification reads argv with its boundaries (/proc/<pid>/cmdline),
// never ps's rendered command line: an argument holding a space cannot make a
// build read as a `go run`, and a comm holding a space stays one name.
func TestParsePsToolchainAgesKeepsArgvBoundaries(t *testing.T) {
	ps := strings.Join([]string{
		"  100    1    30:00 go",
		"  101  100    00:05 my helper", // comm with a space: not toolchain
		"  200    1    20:00 go",
		"  201  200    00:05 my helper",
	}, "\n")
	argvs := map[string][]string{
		// `go -C "x run" build`: split on spaces it would read as a run.
		"100": {"go", "-C", "x run", "build", "./..."},
		"101": {"/opt/my helper"},
		// `go run "./cmd/a b"`: a real run whose program is running.
		"200": {"go", "run", "./cmd/a b"},
		"201": {"/tmp/go-build/b001/exe/a b"},
	}
	argv := func(pid string) ([]string, bool) { a, ok := argvs[pid]; return a, ok }
	got := parsePsToolchainAges(ps, argv)
	if len(got) != 1 || got[0] != 30*time.Minute {
		t.Fatalf("ages = %v, want only the go build (30m)", got)
	}
}

func TestProcCmdlineIsTheExactArgv(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("argv is read from /proc")
	}
	got, ok := procCmdline(strconv.Itoa(os.Getpid()))
	if !ok || !slices.Equal(got, os.Args) {
		t.Fatalf("procCmdline(self) = %q, %v; want %q", got, ok, os.Args)
	}
	if _, ok := procCmdline("0"); ok {
		t.Fatal("procCmdline of no process must fail")
	}
}

// psFixture splits `pid ppid etime comm args…` lines into the ps output the
// parser reads (pid ppid etime comm) and an argv lookup over the rest.
func psFixture(lines string) (string, func(string) ([]string, bool)) {
	var ps []string
	argvs := map[string][]string{}
	for _, line := range strings.Split(lines, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			ps = append(ps, line)
			continue
		}
		ps = append(ps, strings.Join(f[:4], " "))
		argvs[f[0]] = f[4:]
	}
	return strings.Join(ps, "\n"), func(pid string) ([]string, bool) {
		a, ok := argvs[pid]
		return a, ok && len(a) > 0
	}
}

func TestGoSubcommand(t *testing.T) {
	for in, want := range map[string]string{
		"go run .":            "run",
		"go -C /x run .":      "run",
		"go -C=/x tool cover": "tool",
		"go -x test ./...":    "test",
		"go":                  "",
	} {
		if got := goSubcommand(strings.Fields(in)); got != want {
			t.Errorf("goSubcommand(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCacheEntryOf(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "c")
	for in, want := range map[string]string{
		filepath.Join(root, "ab", "0123-d", "forge"):                      "ab/0123-d",
		filepath.Join(root, "ab", "0123-d"):                               "ab/0123-d",
		filepath.Join(root, "README"):                                     "",
		filepath.Join(root, "abc", "x", "y"):                              "",
		filepath.Join(string(filepath.Separator), "elsewhere", "ab", "x"): "",
	} {
		if got := cacheEntryOf(root, in); got != want {
			t.Errorf("cacheEntryOf(%q) = %q, want %q", in, got, want)
		}
	}
}

// overFloorCache is a cache far over budget whose entries are 3h and 5h old:
// everything is past the 2h floor, so only a live build can protect it.
func overFloorCache(t *testing.T, ages func(context.Context) ([]time.Duration, error)) (Runner, string, *strings.Builder) {
	t.Helper()
	root := t.TempDir()
	fillShards(t, root, 16, 40, func(_, i int) time.Duration {
		if i < 20 {
			return 3 * time.Hour
		}
		return 5 * time.Hour
	})
	prev := goCacheDiskSpace
	goCacheDiskSpace = func(path string) (Disk, error) { return Disk{Path: path, Capacity: 100_000}, nil }
	t.Cleanup(func() { goCacheDiskSpace = prev })
	out := &strings.Builder{}
	r := goRunner(t, out)
	r.GoCacheRoot = root
	r.Policy.GoCacheVolumePercent = 1 // 1 000 B against 64 000 B
	r.Policy.DeleteRatePerSec = 1_000_000_000
	r.Policy.MaxDeletesPerPass = 1_000_000
	r.LiveToolchainAges = ages
	return r, root, out
}

func ageOf(d ...time.Duration) func(context.Context) ([]time.Duration, error) {
	return func(context.Context) ([]time.Duration, error) { return d, nil }
}

// A build that has run for 2.5h can hold an entry as old as 2.5h+1h: the floor
// alone would have deleted the 3h-old entries under it. The lease keeps them,
// and removes the 5h-old ones nothing could be holding.
func TestGoCacheTrimNeverDeletesWhatALongBuildCanHold(t *testing.T) {
	r, root, out := overFloorCache(t, ageOf(150*time.Minute, 2*time.Minute))
	err := r.SharedGoCache(true)
	var ub *BudgetUnreachableError
	if !errors.As(err, &ub) {
		t.Fatalf("a budget the live build protects must be reported as unreachable, got %v\n%s", err, out)
	}
	if got := countEntries(root); got != 16*20 {
		t.Fatalf("%d entries left, want the %d that are 3h old (a 2.5h build can hold them) and none of the 5h old\n%s", got, 16*20, out)
	}
	if !strings.Contains(out.String(), "held back by a running Go build 2h30m0s old") {
		t.Fatalf("the pass does not say a running build held it back:\n%s", out)
	}
}

// The control: with no build running, the same cache is trimmed past the
// floor, 3h-old entries included. Proves the lease, not the floor, kept them.
func TestGoCacheTrimWithoutALiveBuildReachesThePastFloor(t *testing.T) {
	r, root, out := overFloorCache(t, ageOf())
	_ = r.SharedGoCache(true)
	if got := countEntries(root); got != 0 {
		t.Fatalf("%d entries left with no build running, want 0\n%s", got, out)
	}
}

// A build past 3h still holds the cache (#3954): only a process that may be a
// server stops counting there.
func TestGoCacheLiveBuildPastThreeHoursStillCounts(t *testing.T) {
	ps, argv := psFixture(strings.Join([]string{
		"  100    1  5:00:00 go go test ./...",
		"  101    1  4:50:00 golangci-lint golangci-lint run",
		"  102    1  4:40:00 forge forge lint",
		"  103    1  4:30:00 link /go/pkg/tool/linux_amd64/link -w -o x",
		"  200    1  4:00:00 go go run ./cmd/gen",
		"  201    1  4:00:00 go go tool stringer",
		"  202    1  4:00:00 forge forge generate --watch",
		"  203    1  4:00:00 reliant reliant forge generate -w",
	}, "\n"))
	got := parsePsToolchainAges(ps, argv)
	want := []time.Duration{5 * time.Hour, 4*time.Hour + 50*time.Minute, 4*time.Hour + 40*time.Minute, 4*time.Hour + 30*time.Minute}
	if !slices.Equal(got, want) {
		t.Fatalf("ages = %v, want %v", got, want)
	}
	// Outside Linux there is no argv, so any go may be a server.
	if got := parsePsToolchainAges(ps, nil); !slices.Equal(got, []time.Duration{want[1], want[3]}) {
		t.Fatalf("ages without argv = %v, want golangci-lint and link only", got)
	}
	// An argv that cannot be read fails closed: a build.
	unreadable := func(string) ([]string, bool) { return nil, false }
	if got := parsePsToolchainAges("100 1 5:00:00 go", unreadable); !slices.Equal(got, want[:1]) {
		t.Fatalf("ages with an unreadable argv = %v, want %v", got, want[:1])
	}

	now := time.Now()
	r := Runner{LiveToolchainAges: ageOf(want...)}
	if _, oldest, ok := r.liveBuildBound(context.Background(), now); !ok || oldest != 5*time.Hour {
		t.Fatalf("oldest = %v, ok = %v, want the 5h build", oldest, ok)
	}
}

// A build younger than about an hour is already covered by the floor and
// changes nothing; so does a process older than any build.
func TestGoCacheLiveBuildBoundIgnoresYoungBuildsAndHungProcesses(t *testing.T) {
	for name, ages := range map[string][]time.Duration{
		"young build":       {20 * time.Minute, 55 * time.Minute},
		"week-old process":  {7 * 24 * time.Hour},
		"just past a build": {13 * time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			// The entry count left after the pass is not asserted: on Windows
			// a few removals intermittently fail and leave entries behind
			// (flake:removed, forge main 344d69fac). That the cutoff was not
			// held back is the claim, and the pass says so in its output.
			r, _, out := overFloorCache(t, ageOf(ages...))
			_ = r.SharedGoCache(true)
			if strings.Contains(out.String(), "held back") {
				t.Fatalf("%s held the cutoff back:\n%s", name, out)
			}
		})
	}
}

// Fail closed: a process table that cannot be read is treated as a build as
// old as any that counts, not as no builds.
func TestGoCacheLiveBuildBoundFailsClosed(t *testing.T) {
	r, root, out := overFloorCache(t, func(context.Context) ([]time.Duration, error) { return nil, errors.New("ps: not permitted") })
	_ = r.SharedGoCache(true)
	// Assumed a 3h build: cutoff 4h05m, so the 3h-old entries stay and the
	// 5h-old ones go. Without the assumption all of them would go.
	if got := countEntries(root); got != 16*20 {
		t.Fatalf("%d entries left, want the %d that are 3h old: an unreadable process table must not license a trim past the longest build\n%s", got, 16*20, out)
	}
	if !strings.Contains(out.String(), "cannot list running builds") {
		t.Fatalf("the failure is silent:\n%s", out)
	}
}

func TestGoCacheLiveBuildBoundValue(t *testing.T) {
	now := time.Now()
	r := Runner{LiveToolchainAges: ageOf(90*time.Minute, 10*time.Minute)}
	bound, oldest, ok := r.liveBuildBound(context.Background(), now)
	if !ok || oldest != 90*time.Minute || !bound.Equal(now.Add(-90*time.Minute-liveBuildMargin)) {
		t.Fatalf("bound = %v, oldest = %v, ok = %v", now.Sub(bound), oldest, ok)
	}
	if _, _, ok := (Runner{LiveToolchainAges: ageOf()}).liveBuildBound(context.Background(), now); ok {
		t.Fatal("no builds must not constrain the cutoff")
	}
}

// A trim in a PID namespace of its own (a sandboxed command) sees only that
// namespace's processes: it must not read the builds outside it as none, or
// it removes entries they resolved (v1.68.0-rc.2's release-gate lint).
func TestPsToolchainAgesRefusesAPartialProcessTable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("PID namespaces are Linux's")
	}
	orig := selfPIDNamespace
	t.Cleanup(func() { selfPIDNamespace = orig })

	selfPIDNamespace = func() (string, error) { return "pid:[4026542155]", nil }
	if _, err := psToolchainAges(context.Background()); !errors.Is(err, errPartialProcessTable) {
		t.Fatalf("psToolchainAges in a nested PID namespace = %v, want errPartialProcessTable", err)
	}
	r := Runner{LiveToolchainAges: psToolchainAges, Out: &strings.Builder{}}
	now := time.Now()
	bound, oldest, ok := r.liveBuildBound(context.Background(), now)
	if !ok || oldest != goCacheLongLived || !bound.Equal(now.Add(-goCacheLongLived-liveBuildMargin)) {
		t.Fatalf("bound = %v, oldest = %v, ok = %v: a partial process table must fail closed", now.Sub(bound), oldest, ok)
	}

	selfPIDNamespace = func() (string, error) { return initPIDNamespace, nil }
	if pidNamespaceIsPartial() {
		t.Fatal("the initial PID namespace sees every process")
	}
	selfPIDNamespace = func() (string, error) { return "", errors.New("no /proc") }
	if pidNamespaceIsPartial() {
		t.Fatal("an unreadable namespace is no evidence of a partial table")
	}
}
