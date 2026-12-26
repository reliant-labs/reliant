package storage

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The gate runs this package's integration tests on a host whose Docker
// daemon is SHARED with every other gate lane and PR check. A test that lists
// or garbage-collects the whole daemon judges other lanes' containers and
// images, which appear and vanish under it: TestRegistryMaintenanceEndToEnd
// failed on "No such image" for an image another lane removed between
// `docker ps` and `docker image inspect` (control-plane#5301), and an earlier
// round hung on a `docker inspect` of the loaded daemon's whole container set.
//
// So no test here reaches a real daemon except through a dockerScope, which
// confines it to objects the test created: everything it names starts with a
// prefix unique to the test.
//
//   - Listing a container (`docker ps`) is narrowed to the prefix, so the
//     product's whole-daemon scans (registry references, k3d consumers) see
//     only the test's own containers.
//   - A command that changes a container or volume must name only owned ones.
//   - Read-only commands on named objects (inspect, port, logs) pass: their
//     ids come from scoped listings or from the test.
//   - Anything else, a global listing or a prune among them, is refused, so a
//     new whole-daemon query in the product fails here deterministically
//     instead of flaking with whatever the other lanes are doing.
//
// TestMain refuses docker to a Runner with no Command (unscopedCommand), and
// TestStorageTestsReachDockerOnlyThroughTheScope refuses a test that calls
// docker by itself.

// dockerScope confines a test's docker calls to the objects it owns: every
// name starting with prefix, and the ones it adds with Own (an anonymous
// volume Docker named).
type dockerScope struct {
	t      *testing.T
	prefix string
	extra  map[string]bool
}

func newDockerScope(t *testing.T, prefix string) *dockerScope {
	t.Helper()
	if !strings.Contains(prefix, "test") || len(prefix) < 12 {
		t.Fatalf("docker scope prefix %q is not unique to a test", prefix)
	}
	return &dockerScope{t: t, prefix: prefix, extra: map[string]bool{}}
}

// Own adds an object the test did not name but is responsible for.
func (s *dockerScope) Own(name string) { s.extra[name] = true }

func (s *dockerScope) owned(obj string) bool {
	obj = strings.TrimPrefix(obj, "/")
	return strings.HasPrefix(obj, s.prefix) || s.extra[obj]
}

// Command is a Runner.Command that runs docker within the scope and any other
// command through next.
func (s *dockerScope) Command(next func(context.Context, string, ...string) ([]byte, error)) func(context.Context, string, ...string) ([]byte, error) {
	return func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name != "docker" {
			return next(ctx, name, args...)
		}
		scoped, err := s.args(args)
		if err != nil {
			return nil, err
		}
		b, err := Exec(ctx, "docker", scoped...)
		s.t.Logf("docker %s: %d line(s), err=%v", strings.Join(scoped, " "), strings.Count(string(b), "\n"), err)
		return b, err
	}
}

// Docker runs one docker command within the scope and returns its output.
func (s *dockerScope) Docker(ctx context.Context, args ...string) ([]byte, error) {
	return s.Command(Exec)(ctx, "docker", args...)
}

// Must is Docker that fails the test on an error.
func (s *dockerScope) Must(ctx context.Context, args ...string) string {
	s.t.Helper()
	b, err := s.Docker(ctx, args...)
	if err != nil {
		s.t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// Watch streams the daemon's events about one of the test's own objects
// (filter is "container=<name>" or "volume=<name>") from since, and delivers
// the daemon's time of the first one whose action is action. It stops with ctx
// or the test.
func (s *dockerScope) Watch(ctx context.Context, since time.Time, filter, action string) <-chan time.Time {
	s.t.Helper()
	kind, obj, _ := strings.Cut(filter, "=")
	if (kind != "container" && kind != "volume") || !s.owned(obj) {
		s.t.Fatalf("Watch %q: not one of the test's containers or volumes", filter)
	}
	ctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(ctx, "docker", "events",
		"--since", fmt.Sprintf("%d.%09d", since.Unix(), since.Nanosecond()),
		"--filter", filter, "--filter", "event="+action, "--format", "{{.TimeNano}}")
	out, err := cmd.StdoutPipe()
	if err != nil {
		s.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		s.t.Fatalf("docker events: %v", err)
	}
	s.t.Cleanup(func() { cancel(); _ = cmd.Wait() })
	at := make(chan time.Time, 1)
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			if n, err := strconv.ParseInt(strings.TrimSpace(sc.Text()), 10, 64); err == nil {
				at <- time.Unix(0, n)
				return
			}
		}
	}()
	return at
}

// positional drops the flags of a docker subcommand's arguments, and the
// values of the ones in valued, leaving the objects it names.
func positional(rest []string, valued ...string) []string {
	var out []string
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		switch {
		case contains(valued, a):
			i++
		case strings.HasPrefix(a, "-"):
		default:
			out = append(out, a)
		}
	}
	return out
}

func (s *dockerScope) args(args []string) ([]string, error) {
	var global []string
	for len(args) >= 2 && args[0] == "--context" {
		global, args = append(global, args[:2]...), args[2:]
	}
	refuse := func(why string) ([]string, error) {
		return nil, fmt.Errorf("docker %s: refused under test: %s; this package's tests share the gate host's daemon "+
			"with every other lane, so they may only touch objects named %s* (see daemon_scope_test.go)", strings.Join(args, " "), why, s.prefix)
	}
	if len(args) == 0 {
		return refuse("no subcommand")
	}
	pass := func() ([]string, error) { return append(global, args...), nil }
	allOwned := func(objs []string) ([]string, error) {
		if len(objs) == 0 {
			return refuse("no object named")
		}
		for _, obj := range objs {
			if !s.owned(obj) {
				return refuse(obj + " is not the test's")
			}
		}
		return pass()
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "ps":
		named := false
		for i, a := range rest {
			if (a != "--filter" && a != "-f") || i+1 >= len(rest) {
				continue
			}
			if v, ok := strings.CutPrefix(rest[i+1], "name="); ok {
				if !s.owned(strings.TrimSuffix(strings.TrimLeft(v, "^"), "$")) {
					return refuse("a name filter outside the test's objects")
				}
				named = true
			}
		}
		if !named {
			// Filters on different keys AND together: the product's own
			// label filters still apply, within the test's containers.
			rest = append(append([]string{}, rest...), "--filter", "name=^/"+s.prefix)
		}
		return append(global, append([]string{sub}, rest...)...), nil
	case "inspect", "port", "logs":
		// Read-only, on ids a scoped listing or the test produced.
		return pass()
	case "start", "stop", "kill", "rm", "restart":
		return allOwned(positional(rest, "--time", "-t", "--signal", "-s"))
	case "exec":
		objs := positional(rest, "--user", "-u", "--workdir", "-w", "--env", "-e", "--env-file", "--detach-keys")
		if len(objs) == 0 {
			return refuse("no container named")
		}
		return allOwned(objs[:1])
	case "cp":
		for _, a := range positional(rest) {
			if c, _, ok := strings.Cut(a, ":"); ok && !filepath.IsAbs(a) && !s.owned(c) {
				return refuse(c + " is not the test's")
			}
		}
		return pass()
	case "run":
		for i, a := range rest {
			if a == "--name" && i+1 < len(rest) && s.owned(rest[i+1]) {
				return pass()
			}
		}
		return refuse("a container not named for the test")
	}
	if len(rest) > 0 {
		switch sub + " " + rest[0] {
		case "context inspect", "image inspect", "volume inspect":
			return pass()
		case "volume create", "volume rm":
			return allOwned(positional(rest[1:]))
		}
	}
	return refuse("not a command scoped to the test's objects")
}

// unscopedCommand is what a Runner with no Command runs under this package's
// tests: anything but docker. A test that reaches the real daemon names what
// it owns with a dockerScope.
func unscopedCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	if name == "docker" {
		return nil, fmt.Errorf("docker %v: a storage test reached the real Docker daemon through a Runner with no Command; "+
			"give it a fake Command, or a dockerScope for a real daemon (see daemon_scope_test.go)", args)
	}
	return Exec(ctx, name, args...)
}

func TestScopeDockerArgsConfinesTheTestToItsOwnObjects(t *testing.T) {
	const p = "k3d-forge-storage-test-1"
	cases := []struct {
		args []string
		want string // the scoped command; empty means refused
	}{
		{[]string{"ps", "-aq"}, "ps -aq --filter name=^/" + p},
		{[]string{"ps", "-aq", "--filter", "label=k3d.role=server"}, "ps -aq --filter label=k3d.role=server --filter name=^/" + p},
		{[]string{"--context", "c", "ps", "-aq"}, "--context c ps -aq --filter name=^/" + p},
		{[]string{"ps", "-aq", "--filter", "name=^/" + p + "-forge-gc$"}, "ps -aq --filter name=^/" + p + "-forge-gc$"},
		{[]string{"ps", "-aq", "--filter", "name=^/k3d-registry$"}, ""},
		{[]string{"inspect", "abc", "def"}, "inspect abc def"},
		{[]string{"image", "inspect", "sha256:a"}, "image inspect sha256:a"},
		{[]string{"context", "inspect"}, "context inspect"},
		{[]string{"stop", "--time", "30", p}, "stop --time 30 " + p},
		{[]string{"stop", "k3d-registry"}, ""},
		{[]string{"rm", "-f", p, "other"}, ""},
		{[]string{"exec", p, "cat", "/x"}, "exec " + p + " cat /x"},
		{[]string{"exec", "other", "cat", "/x"}, ""},
		{[]string{"cp", p + ":/etc/x", "/tmp/x"}, "cp " + p + ":/etc/x /tmp/x"},
		{[]string{"cp", "/tmp/x", "other:/etc/x"}, ""},
		{[]string{"run", "-d", "--rm", "--name", p + "-forge-retention", "registry:2"}, "run -d --rm --name " + p + "-forge-retention registry:2"},
		{[]string{"run", "-d", "registry:2"}, ""},
		{[]string{"volume", "create", p + "-data"}, "volume create " + p + "-data"},
		{[]string{"volume", "rm", "shared"}, ""},
		{[]string{"images", "-q"}, ""},
		{[]string{"image", "prune", "-af"}, ""},
		{[]string{"system", "prune"}, ""},
		{[]string{"rmi", "registry:2"}, ""},
	}
	for _, tc := range cases {
		got, err := newDockerScope(t, p).args(tc.args)
		switch {
		case tc.want == "" && err == nil:
			t.Errorf("docker %v ran as %v; want it refused", tc.args, got)
		case tc.want != "" && err != nil:
			t.Errorf("docker %v refused: %v; want %q", tc.args, err, tc.want)
		case tc.want != "" && strings.Join(got, " ") != tc.want:
			t.Errorf("docker %v ran as %q; want %q", tc.args, strings.Join(got, " "), tc.want)
		}
	}
}

// TestDockerScopeOwnsAnAnonymousVolumeOnlyOnceAdded: a volume Docker named
// is the test's only after Own.
func TestDockerScopeOwnsAnAnonymousVolumeOnlyOnceAdded(t *testing.T) {
	s := newDockerScope(t, "k3d-forge-storage-test-1")
	if _, err := s.args([]string{"volume", "rm", "0f3a"}); err == nil {
		t.Fatal("removed a volume the test never owned")
	}
	s.Own("0f3a")
	if _, err := s.args([]string{"volume", "rm", "0f3a"}); err != nil {
		t.Fatalf("an owned anonymous volume was refused: %v", err)
	}
}

// TestAStorageTestRunnerWithNoCommandCannotReachDocker: TestMain installs
// unscopedCommand, so a test that forgets a fake Command fails on its first
// docker call instead of reading the shared daemon.
func TestAStorageTestRunnerWithNoCommandCannotReachDocker(t *testing.T) {
	_, err := Runner{}.docker(context.Background(), "ps", "-aq")
	if err == nil || !strings.Contains(err.Error(), "no Command") {
		t.Fatalf("a Runner with no Command reached docker: %v", err)
	}
}

// dockerOutsideTheScope matches a test calling docker without a dockerScope:
// os/exec with a literal "docker", Exec(ctx, "docker", …), or a Runner given
// the bare Exec.
var dockerOutsideTheScope = regexp.MustCompile(`exec\.Command(Context)?\([^)]*"docker"|\bExec\([^,]+,\s*"docker"|Command:\s*Exec\b`)

// TestStorageTestsReachDockerOnlyThroughTheScope keeps the next test from
// reintroducing the shared-daemon dependence: every test in this package that
// runs docker goes through a dockerScope (or a fake).
func TestStorageTestsReachDockerOnlyThroughTheScope(t *testing.T) {
	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f == "daemon_scope_test.go" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if dockerOutsideTheScope.MatchString(line) {
				t.Errorf("%s:%d runs docker outside a dockerScope: %s\n"+
					"this package's tests share the gate host's daemon with every other lane; "+
					"route the call through a dockerScope (daemon_scope_test.go)", f, i+1, strings.TrimSpace(line))
			}
		}
	}
}
