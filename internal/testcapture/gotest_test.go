package testcapture

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testreport"
)

func envValue(env []string, name string) (string, bool) {
	val, found := "", false
	for _, kv := range env {
		if n, v, _ := strings.Cut(kv, "="); n == name {
			val, found = v, true
		}
	}
	return val, found
}

func TestCommandEnvGivesAFreshNonceAndDropsPerRunPaths(t *testing.T) {
	t.Parallel()
	base := []string{"PATH=/bin", EnvNonce + "=inherited", "GITHUB_STEP_SUMMARY=/s", "CI_LOG_DIR=/l",
		"FORGE_SLOT_HELD=heavy:1:x", EnvRun + "=stale"}

	goTest := commandEnv([]string{"go", "test", "./..."}, base, EnvRun+"=/run")
	other := commandEnv([]string{"npx", "vitest"}, base, EnvRun+"=/run")
	for name, env := range map[string][]string{"go test": goTest, "another command": other} {
		nonce, _ := envValue(env, EnvNonce)
		if nonce == "" || nonce == "inherited" {
			t.Errorf("%s: %s = %q, want a fresh value", name, EnvNonce, nonce)
		}
		if run, _ := envValue(env, EnvRun); run != "/run" {
			t.Errorf("%s: the export did not replace the inherited %s: %q", name, EnvRun, run)
		}
		if n := strings.Count(strings.Join(env, "\n"), EnvRun+"="); n != 1 {
			t.Errorf("%s: %d %s entries, want 1", name, n, EnvRun)
		}
		// The slot lease keeps a nested forge from queueing behind its parent.
		if v, _ := envValue(env, "FORGE_SLOT_HELD"); v != "heavy:1:x" {
			t.Errorf("%s: FORGE_SLOT_HELD = %q, want it passed through", name, v)
		}
	}
	a, _ := envValue(goTest, EnvNonce)
	b, _ := envValue(other, EnvNonce)
	if a == b {
		t.Errorf("two commands got the same nonce %q", a)
	}
	for _, name := range perRunEnv {
		if _, ok := envValue(goTest, name); ok {
			t.Errorf("a go test child inherited %s", name)
		}
		if _, ok := envValue(other, name); !ok {
			t.Errorf("a non-go-test command lost %s", name)
		}
	}
	if len(base) != 6 || base[1] != EnvNonce+"=inherited" {
		t.Fatalf("commandEnv mutated its input: %q", base)
	}
}

// fakeList lists each pattern as itself, "./..." as the module's packages.
func fakeList(err error) listPackages {
	return func(_ context.Context, _ string, _ []string, buildFlags []string, patterns []string) ([]string, error) {
		if err != nil {
			return nil, err
		}
		var out []string
		for _, p := range patterns {
			if p == "./..." {
				out = append(out, "example.com/m/internal/a", "example.com/m/internal/db", "example.com/m/internal/db/migrate")
				continue
			}
			out = append(out, "example.com/m/"+strings.TrimPrefix(p, "./"))
		}
		return out, nil
	}
}

func TestPlanGoTest(t *testing.T) {
	t.Parallel()
	const lane = `-coverprofile=/run/unit/cover.out`
	cases := []struct {
		name     string
		argv     string
		uncached []string
		list     error
		want     []string
		noted    bool
	}{
		{name: "no patterns: as given", argv: "go test -json ./...", want: []string{"go test -json ./..."}},
		{name: "not go test: as given", argv: "npx vitest run", uncached: []string{"internal/db"}, want: []string{"npx vitest run"}},
		{name: "no package matches: as given", argv: "go test ./...", uncached: []string{"internal/zzz"}, want: []string{"go test ./..."}},
		{
			name: "split, flags kept, coverage beside", argv: "go test -race -json " + lane + " -timeout 120s ./...", uncached: []string{"internal/db/..."},
			want: []string{
				"go test -race -json " + lane + " -timeout 120s example.com/m/internal/a",
				"go test -count=1 -race -json -coverprofile=/run/unit/cover.uncached.out -timeout 120s example.com/m/internal/db example.com/m/internal/db/migrate",
			},
			noted: true,
		},
		{
			name: "-args stays last", argv: "go test -tags integration ./internal/a ./internal/db -args -update", uncached: []string{"internal/db"},
			want: []string{
				"go test -tags integration example.com/m/internal/a -args -update",
				"go test -count=1 -tags integration example.com/m/internal/db -args -update",
			},
			noted: true,
		},
		{name: "every package: one uncached run", argv: "go test ./internal/db", uncached: []string{"internal/db"}, want: []string{"go test -count=1 ./internal/db"}, noted: true},
		{name: "the command's own -count wins", argv: "go test -count=3 ./...", uncached: []string{"internal/db"}, want: []string{"go test -count=3 ./..."}},
		{name: "-C cannot be split: all uncached", argv: "go test -C sub ./...", uncached: []string{"internal/db"}, want: []string{"go test -count=1 -C sub ./..."}, noted: true},
		{name: "go list fails: all uncached", argv: "go test ./...", uncached: []string{"internal/db"}, list: errors.New("boom"), want: []string{"go test -count=1 ./..."}, noted: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			plan, note := planGoTest(context.Background(), strings.Fields(tc.argv), nil, tc.uncached, fakeList(tc.list))
			var got []string
			for _, argv := range plan {
				got = append(got, strings.Join(argv, " "))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("plan:\n got %q\nwant %q", got, tc.want)
			}
			if (note != "") != tc.noted {
				t.Errorf("note = %q, want one: %v", note, tc.noted)
			}
		})
	}
}

func TestMatchPackage(t *testing.T) {
	t.Parallel()
	const pkg = "example.com/m/internal/db/migrate"
	for pattern, want := range map[string]bool{
		pkg: true, "internal/db/migrate": true, "./internal/db/migrate": true, "internal/db/...": true,
		"example.com/m/...": true, "db/migrate/": true, "internal/db": false, "migrate/x": false, "rate": false, "": false,
	} {
		if got := MatchPackage(pattern, pkg); got != want {
			t.Errorf("MatchPackage(%q, %q) = %v, want %v", pattern, pkg, got, want)
		}
	}
}

// A split command runs both invocations into one record, in order, under one
// nonce, and exits with the first failure's status.
func TestCaptureRunsUncachedPackagesInASecondGoTest(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake go is a symlink to this test binary")
	}
	h := newHarness(t)
	goBin := filepath.Join(t.TempDir(), "go")
	if err := os.Symlink(os.Args[0], goBin); err != nil {
		t.Fatal(err)
	}
	o := h.opts("unit", "args:-count=1", nil)
	o.Command = []string{goBin, "test", "./..."}
	o.Uncached = []string{"internal/db/..."}
	o.ListPackages = fakeList(nil)
	res := Capture(context.Background(), o)
	if res.ExitCode != 3 {
		t.Fatalf("exit = %d, want the uncached invocation's 3\n%s", res.ExitCode, h.stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(h.stdout.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("want two invocations, got %q", lines)
	}
	first, nonce1, _ := strings.Cut(lines[0], "|")
	second, nonce2, _ := strings.Cut(lines[1], "|")
	if first != "test example.com/m/internal/a" ||
		second != "test -count=1 example.com/m/internal/db example.com/m/internal/db/migrate" {
		t.Errorf("invocations = %q, %q", first, second)
	}
	if nonce1 == "" || nonce1 != nonce2 {
		t.Errorf("nonces = %q, %q; want one fresh value for the capture", nonce1, nonce2)
	}
	if !strings.Contains(h.stderr.String(), "ci.test.uncached: 2 packages run uncached") {
		t.Errorf("stderr does not say what ran uncached:\n%s", h.stderr.String())
	}
	if m, err := testreport.ReadLaneManifest(h.run, "unit"); err != nil || m.Resources == nil {
		t.Errorf("capture.json resources = %+v, %v; want both invocations' usage", m.Resources, err)
	}
}

func TestCaptureGivesEachRunAFreshNonce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	var seen []string
	for range 2 {
		h.stdout.Reset()
		o := h.opts("unit", "args", nil)
		o.NoRecord = true
		o.Environ = append(o.Environ, EnvNonce+"=inherited")
		if res := Capture(context.Background(), o); res.ExitCode != 0 {
			t.Fatalf("Capture = %+v\n%s", res, h.stderr.String())
		}
		_, nonce, _ := strings.Cut(strings.TrimSpace(h.stdout.String()), "|")
		seen = append(seen, nonce)
	}
	if seen[0] == "" || seen[0] == "inherited" || seen[0] == seen[1] {
		t.Fatalf("nonces = %q, want two fresh values", seen)
	}
}
