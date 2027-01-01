package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/buildtarget"
	"github.com/reliant-labs/forge/internal/config"
)

// overlapWait bounds every wait in these tests. The fakes never sleep, so a
// passing run takes milliseconds; the bound only turns a deadlock into a
// failure that names it.
const overlapWait = 10 * time.Second

func overlapDockerWorkload(name string) WorkloadEntity {
	return WorkloadEntity{Name: name, Image: "reg.example/" + name, Build: BuildConfigEntity{Type: "docker", Docker: &DockerBuild{Dockerfile: "Dockerfile"}}}
}

// fakeDockerBuilds replaces serviceDockerBuilder with one that records how
// many builds are in flight at once, and the order they started in. A build
// holds until release is closed (nil: it returns at once).
type fakeDockerBuilds struct {
	inFlight, maxInFlight atomic.Int32
	mu                    sync.Mutex
	started               []string
	release               chan struct{}
}

func installFakeDockerBuilds(t *testing.T, release chan struct{}) *fakeDockerBuilds {
	t.Helper()
	f := &fakeDockerBuilds{release: release}
	old := serviceDockerBuilder
	t.Cleanup(func() { serviceDockerBuilder = old })
	serviceDockerBuilder = func(_ context.Context, _ *config.ProjectConfig, svcName, repository string, _ *DockerBuild, _ buildOptions, _, tag string) buildResult {
		n := f.inFlight.Add(1)
		defer f.inFlight.Add(-1)
		for {
			m := f.maxInFlight.Load()
			if n <= m || f.maxInFlight.CompareAndSwap(m, n) {
				break
			}
		}
		f.mu.Lock()
		f.started = append(f.started, svcName)
		f.mu.Unlock()
		if f.release != nil {
			select {
			case <-f.release:
			case <-time.After(overlapWait):
				t.Errorf("%s: never released", svcName)
			}
		}
		return buildResult{name: svcName + " (docker)", kind: "docker", image: svcName, repository: repository, tag: tag}
	}
	return f
}

func resultNames(rs []buildResult) []string {
	names := make([]string, 0, len(rs))
	for _, r := range rs {
		names = append(names, r.name)
	}
	return names
}

// A parallel build runs independent DockerBuilds at once: three builds that
// each hold until all three are in flight finish only because they overlap.
// The results keep the declared order.
func TestImagesStage_BuildsDockerBuildsConcurrently(t *testing.T) {
	release := make(chan struct{})
	f := installFakeDockerBuilds(t, release)
	e := &KCLEntities{Workloads: []WorkloadEntity{overlapDockerWorkload("c"), overlapDockerWorkload("a"), overlapDockerWorkload("b")}}

	done := make(chan []buildResult, 1)
	go func() {
		done <- buildKCLDockerShell(context.Background(), &config.ProjectConfig{Name: "shop"}, e, buildOptions{env: "dev", parallel: true}, "", "v1")
	}()
	deadline := time.After(overlapWait)
	for f.inFlight.Load() < 3 {
		select {
		case <-deadline:
			t.Fatalf("only %d DockerBuilds in flight at once, want 3", f.inFlight.Load())
		case <-time.After(time.Millisecond):
		}
	}
	close(release)
	results := <-done
	if got, want := resultNames(results), []string{"c (docker)", "a (docker)", "b (docker)"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("results = %v, want the declared order %v", got, want)
	}
	for _, r := range results {
		if r.err != nil || r.workload == "" {
			t.Fatalf("%s: err=%v workload=%q", r.name, r.err, r.workload)
		}
	}
}

// The worker pool is bounded, and a serial build (--no-parallel, or a memory
// budget that serializes) keeps today's order exactly: one at a time, in the
// declared order.
func TestImagesStage_BoundsConcurrencyAndKeepsSerialOrder(t *testing.T) {
	var ws []WorkloadEntity
	var want []string
	for _, n := range []string{"f", "e", "d", "c", "b", "a"} {
		ws = append(ws, overlapDockerWorkload(n))
		want = append(want, n)
	}
	e := &KCLEntities{Workloads: ws}

	f := installFakeDockerBuilds(t, nil)
	buildKCLDockerShell(context.Background(), &config.ProjectConfig{Name: "shop"}, e, buildOptions{env: "dev", parallel: true}, "", "v1")
	if m := f.maxInFlight.Load(); m > imageBuildWorkers {
		t.Fatalf("%d DockerBuilds in flight at once, want at most %d", m, imageBuildWorkers)
	}

	f = installFakeDockerBuilds(t, nil)
	results := buildKCLDockerShell(context.Background(), &config.ProjectConfig{Name: "shop"}, e, buildOptions{env: "dev"}, "", "v1")
	if m := f.maxInFlight.Load(); m != 1 {
		t.Fatalf("serial build ran %d DockerBuilds at once, want 1", m)
	}
	if !reflect.DeepEqual(f.started, want) {
		t.Fatalf("serial build order = %v, want the declared order %v", f.started, want)
	}
	if len(results) != len(want) {
		t.Fatalf("results = %v", resultNames(results))
	}
}

// One failing DockerBuild fails only itself: every other build still runs
// and keeps its result, so the summary and the recorded state cover them.
func TestImagesStage_AFailureKeepsTheOtherResults(t *testing.T) {
	old := serviceDockerBuilder
	t.Cleanup(func() { serviceDockerBuilder = old })
	serviceDockerBuilder = func(_ context.Context, _ *config.ProjectConfig, svcName, repository string, _ *DockerBuild, _ buildOptions, _, tag string) buildResult {
		r := buildResult{name: svcName + " (docker)", kind: "docker", image: svcName, repository: repository, tag: tag}
		if svcName == "b" {
			r.err = errors.New("docker build failed")
		}
		return r
	}
	e := &KCLEntities{Workloads: []WorkloadEntity{overlapDockerWorkload("a"), overlapDockerWorkload("b"), overlapDockerWorkload("c")}}
	results := buildKCLDockerShell(context.Background(), &config.ProjectConfig{Name: "shop"}, e, buildOptions{env: "dev", parallel: true}, "", "v1")
	succeeded, failed := partitionBuildResults(results)
	if len(succeeded) != 2 || len(failed) != 1 || failed[0].name != "b (docker)" {
		t.Fatalf("succeeded=%v failed=%v", resultNames(succeeded), resultNames(failed))
	}
}

func TestSplitEarlyExternalBuilds(t *testing.T) {
	withOutputs := shellSvc("installer", "reg.example/installer", "pack", "", nil)
	withOutputs.Build.Outputs = []BuildOutput{{Path: "dist/app.tar.gz"}}
	cases := []struct {
		name      string
		services  []WorkloadEntity
		wantEarly []string
	}{
		{
			name:      "an image-pushing ShellBuild starts early",
			services:  []WorkloadEntity{shellSvc("gateway", "reg.example/gateway", "build", "", nil)},
			wantEarly: []string{"gateway"},
		},
		{
			name:     "an image-less ShellBuild (a packaging step) waits",
			services: []WorkloadEntity{shellSvc("package", "", "tar czf dist.tgz bin/", "", nil)},
		},
		{
			name:     "a ShellBuild declaring file outputs waits",
			services: []WorkloadEntity{withOutputs},
		},
		{
			name: "a built_images chain starts early together",
			services: []WorkloadEntity{
				builtFrom("base", "reg.example/base", map[string]string{"BASE_RUNTIME": "runtime"}),
				builtFrom("runtime", "reg.example/runtime", nil),
			},
			wantEarly: []string{"base", "runtime"},
		},
		{
			name: "a built_images edge keeps an early parent with its waiting dependent",
			services: []WorkloadEntity{
				func() WorkloadEntity {
					w := builtFrom("pkg", "", map[string]string{"BASE": "runtime"})
					return w
				}(),
				builtFrom("runtime", "reg.example/runtime", nil),
				shellSvc("other", "reg.example/other", "build", "", nil),
			},
			wantEarly: []string{"other"},
		},
		{
			name: "workloads sharing an image are one group",
			services: []WorkloadEntity{
				shellSvc("a", "reg.example/shared", "build", "", nil),
				func() WorkloadEntity {
					w := shellSvc("b", "reg.example/shared", "build", "", nil)
					w.Build.Outputs = []BuildOutput{{Path: "out"}}
					return w
				}(),
			},
		},
		{
			name:     "a built_images edge to a workload this build does not produce waits, so the refusal is unchanged",
			services: []WorkloadEntity{builtFrom("orphan", "reg.example/orphan", map[string]string{"BASE": "missing"})},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			early, late := splitEarlyExternalBuilds(tc.services, "")
			var got []string
			for _, w := range early {
				got = append(got, w.Name)
			}
			if !reflect.DeepEqual(got, tc.wantEarly) {
				t.Fatalf("early = %v, want %v", got, tc.wantEarly)
			}
			if len(early)+len(late) != len(tc.services) {
				t.Fatalf("early %d + late %d != %d services", len(early), len(late), len(tc.services))
			}
		})
	}
}

// shellOverlapProject is a project directory for the ShellBuild dispatcher,
// which writes build state under the project the cwd resolves to.
func shellOverlapProject(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	writeInput(t, dir, "forge.yaml", "name: shop\n")
	t.Chdir(dir)
}

// Pin the orchestration boundary: ShellBuild commands have unknown local
// inputs, so even image-only groups must start after all local stages.
func TestShellStage_WaitsForAllLocalStages(t *testing.T) {
	source, err := os.ReadFile("build.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(source)
	start := strings.Index(body, "shell := startExternalBuildStage(")
	if start < 0 || strings.Count(body, "startExternalBuildStage(") != 1 {
		t.Fatal("expected exactly one shell stage start")
	}
	for _, stage := range []string{"go", "images", "variants"} {
		marker := "timedBuildStage(ctx, \"" + stage + "\""
		pos := strings.Index(body, marker)
		if pos < 0 || pos >= start {
			t.Fatalf("shell stage must start after %s", stage)
		}
	}
}

// Within the shell stage, runtime starts before finish is called. The
// built_images edge still holds: base starts only after runtime finished,
// with its digest, and packaging starts in finish after the image group.
func TestExternalBuildStage_KeepsEdgesWithinShellStage(t *testing.T) {
	shellOverlapProject(t)
	deps := map[string][]string{"base": {"runtime"}}
	rec := recordExternalBuilds(t, nil, nil, deps)

	runtimeStarted, releaseRuntime := make(chan struct{}), make(chan struct{})
	var mu sync.Mutex
	finished := map[string]bool{}
	var pkgSawEarlyDone bool
	inner := externalShellBuild
	externalShellBuild = func(ctx context.Context, spec buildtarget.Spec) buildtarget.BuildResult {
		switch spec.Service {
		case "runtime":
			close(runtimeStarted)
			select {
			case <-releaseRuntime:
			case <-time.After(overlapWait):
				t.Error("runtime never released")
			}
		case "pkg":
			mu.Lock()
			pkgSawEarlyDone = finished["runtime"] && finished["base"]
			mu.Unlock()
		}
		res := inner(ctx, spec)
		mu.Lock()
		finished[spec.Service] = true
		mu.Unlock()
		return res
	}

	e := &KCLEntities{Workloads: []WorkloadEntity{
		builtFrom("base", "registry.example/base", map[string]string{"BASE_RUNTIME": "runtime"}),
		builtFrom("runtime", "registry.example/runtime", nil),
		shellSvc("pkg", "", "tar czf dist.tgz bin/", "", nil),
	}}
	stage := startExternalBuildStage(context.Background(), e, buildOptions{env: "prod", parallel: true}, "v1")
	defer stage.stop()

	select {
	case <-runtimeStarted:
	case <-time.After(overlapWait):
		t.Fatal("runtime did not start before finish within the shell stage")
	}
	mu.Lock()
	if finished["base"] || finished["pkg"] {
		t.Fatalf("ran before runtime finished: %v", finished)
	}
	mu.Unlock()
	close(releaseRuntime)

	results, err := stage.finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := resultsByWorkload(results)
	for _, name := range []string{"base", "runtime", "pkg"} {
		r, ok := got[name]
		if !ok || r.err != nil {
			t.Fatalf("%s: present=%v err=%v (results %v)", name, ok, r.err, resultNames(results))
		}
	}
	if len(rec.early) > 0 {
		t.Fatalf("built before the image it is built FROM finished: %v", rec.early)
	}
	if want := "registry.example/runtime@" + runtimeDigest; rec.env["base"]["BASE_RUNTIME"] != want {
		t.Fatalf("base BASE_RUNTIME = %q, want %q", rec.env["base"]["BASE_RUNTIME"], want)
	}
	if !pkgSawEarlyDone {
		t.Fatal("the image-less packaging step ran before the early group finished; it must run after the local stages")
	}
}

// A serial build starts nothing early: every ShellBuild runs in finish, after
// the other stages, as before.
func TestExternalBuildStage_SerialBuildStartsNothingEarly(t *testing.T) {
	shellOverlapProject(t)
	rec := recordExternalBuilds(t, nil, nil, nil)
	e := &KCLEntities{Workloads: []WorkloadEntity{shellSvc("gateway", "registry.example/gateway", "build", "", nil)}}
	stage := startExternalBuildStage(context.Background(), e, buildOptions{env: "prod"}, "v1")
	defer stage.stop()
	if stage.done != nil || rec.builds.Load() != 0 {
		t.Fatal("a serial build started a ShellBuild before the other stages finished")
	}
	results, err := stage.finish(context.Background())
	if err != nil || len(results) != 1 || results[0].err != nil {
		t.Fatalf("results=%v err=%v", resultNames(results), err)
	}
}

// An early ShellBuild's failure is its own result: finish still runs the
// late ones and returns every result.
func TestExternalBuildStage_EarlyFailureKeepsLateResults(t *testing.T) {
	shellOverlapProject(t)
	recordExternalBuilds(t, map[string]bool{"gateway": true}, nil, nil)
	e := &KCLEntities{Workloads: []WorkloadEntity{
		shellSvc("gateway", "registry.example/gateway", "build", "", nil),
		shellSvc("pkg", "", "pack", "", nil),
	}}
	stage := startExternalBuildStage(context.Background(), e, buildOptions{env: "prod", parallel: true}, "v1")
	defer stage.stop()
	results, err := stage.finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := resultsByWorkload(results)
	if got["gateway"].err == nil || got["pkg"].err != nil || len(results) != 2 {
		t.Fatalf("results = %+v", got)
	}
}

// Concurrent builds' output stays attributable: every line carries its
// build's prefix, written whole, and a trailing partial line is flushed.
func TestPrefixedLines(t *testing.T) {
	var buf bytes.Buffer
	p := &prefixedLines{w: &buf, prefix: "[build] api: "}
	_, _ = p.Write([]byte("step 1\nstep"))
	_, _ = p.Write([]byte(" 2\npartial"))
	p.flush()
	want := "[build] api: step 1\n[build] api: step 2\n[build] api: partial\n"
	if buf.String() != want {
		t.Fatalf("got %q, want %q", buf.String(), want)
	}
}

// Many writers at once never split each other's lines.
func TestPrefixedLines_ConcurrentWritersKeepLinesWhole(t *testing.T) {
	var buf safeBuffer
	var wg sync.WaitGroup
	for _, name := range []string{"a", "b", "c", "d"} {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			p := &prefixedLines{w: &buf, prefix: name + ": "}
			for i := 0; i < 200; i++ {
				_, _ = p.Write([]byte(strings.Repeat(name, 10) + "\n"))
			}
		}(name)
	}
	wg.Wait()
	for _, l := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
		name, body, ok := strings.Cut(l, ": ")
		if !ok || body != strings.Repeat(name, 10) {
			t.Fatalf("interleaved line %q", l)
		}
	}
}

type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
