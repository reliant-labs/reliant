// build_overlap.go runs runBuild's independent build stages at the same time
// instead of strictly one after another.
//
// A build used to run its stages in sequence: `go` (Go binaries, frontends,
// the project image), then `images` (every DockerBuild, one at a time), then
// `variants`, then `shell` (every ShellBuild). A ShellBuild is often a remote
// wait — control-plane's workspace images are Cloud Build jobs of up to 17
// minutes — so its stage started two to eight minutes late on every release,
// behind local docker builds it does not read, and those docker builds
// waited on each other.
//
// Under a parallel build (the default; --no-parallel, or a memory budget that
// serializes, keeps today's order exactly):
//
//   - the `images` stage builds up to imageBuildWorkers DockerBuilds at once;
//   - all ShellBuilds wait for `variants`; startExternalBuildStage then runs
//     image-only groups before the remaining shell groups.
//
// # What still waits, and why
//
//   - `images` after `go`: a DockerBuild may COPY a binary or a frontend
//     bundle the `go` stage just wrote, and nothing declares it. Unchanged.
//   - ShellBuild built_images edges: a dependent waits for the exact image its
//     parent pushed (build_external_graph.go). Unchanged, and an edge keeps
//     both ends in the same group, so it is never split across groups.
//   - A ShellBuild that declares no `image`, or declares `outputs`: those are
//     the shapes that write local artifacts — the packaging step that
//     archives what `variants` built (the binaries/shipping skill), an
//     installer, a CLI — and so may read what the local stages wrote. They
//     keep running after `variants`.
//
// A ShellBuild's arbitrary command can read local artifacts even if it pushes
// an image and declares no outputs. Those declarations do not prove input
// independence, so startExternalBuildStage must only be called after all local
// stages finish. "Early" below means before the remaining shell groups, never
// before the local stages.
package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"github.com/reliant-labs/forge/internal/buildlog"
)

// imageBuildWorkers bounds how many DockerBuilds the `images` stage runs at
// once in a parallel build. Small on purpose: each is a docker build sharing
// one daemon, and the point is to stop independent builds waiting on each
// other, not to saturate the host.
const imageBuildWorkers = 3

// imageBuildConcurrency is how many DockerBuilds the `images` stage runs at
// once: one (the declared order, as before) for a serial build or a snapshot
// composition, imageBuildWorkers otherwise.
func imageBuildConcurrency(opts buildOptions) int {
	if !opts.parallel || opts.composition != nil {
		return 1
	}
	return imageBuildWorkers
}

// runBounded runs every job with at most n running at once and returns their
// results in the jobs' order. n <= 1 runs them one after another on the
// calling goroutine.
func runBounded[T any](n int, jobs []func() T) []T {
	out := make([]T, len(jobs))
	if n <= 1 || len(jobs) <= 1 {
		for i, job := range jobs {
			out[i] = job()
		}
		return out
	}
	sem := make(chan struct{}, n)
	var wg sync.WaitGroup
	for i, job := range jobs {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, job func() T) {
			defer wg.Done()
			defer func() { <-sem }()
			out[i] = job()
		}(i, job)
	}
	wg.Wait()
	return out
}

// externalBuildStage is the `shell` stage of one runBuild, after the local
// stages: the first shell group (early) is joined by finish, which then runs
// the rest (late) in line.
type externalBuildStage struct {
	opts        buildOptions
	resolvedTag string

	late []WorkloadEntity

	cancel  context.CancelFunc
	done    chan struct{}
	results []buildResult
	err     error
}

// startExternalBuildStage is called after `go`, `images` and `variants`.
// It starts image-only shell groups in the background and returns the stage,
// whose finish joins them and runs the rest. A serial build or a snapshot
// composition starts nothing: finish then runs every ShellBuild.
func startExternalBuildStage(ctx context.Context, entities *KCLEntities, opts buildOptions, resolvedTag string) *externalBuildStage {
	s := &externalBuildStage{opts: opts, resolvedTag: resolvedTag}
	services := externalBuildServices(entities)
	var early []WorkloadEntity
	if opts.parallel && opts.composition == nil {
		early, s.late = splitEarlyExternalBuilds(services, opts.pushPlan.pushBase)
	} else {
		s.late = services
	}
	if len(early) == 0 {
		return s
	}
	names := make([]string, 0, len(early))
	for _, w := range early {
		names = append(names, w.Name)
	}
	fmt.Printf("[build] shell builds: starting %s after the local builds\n", strings.Join(names, ", "))
	ctx, s.cancel = context.WithCancel(ctx)
	s.done = make(chan struct{})
	go func() {
		defer close(s.done)
		s.results, s.err = timedBuildStageErr(ctx, "shell", func(ctx context.Context) ([]buildResult, error) {
			return runExternalBuilds(ctx, early, opts, resolvedTag)
		})
	}()
	return s
}

// finish waits for the ShellBuilds started early, then runs the rest. Its
// results are every ShellBuild's, early ones first; its error is a stage
// failure before any build ran (the image tag could not be resolved).
func (s *externalBuildStage) finish(ctx context.Context) ([]buildResult, error) {
	var results []buildResult
	var earlyErr error
	if s.done != nil {
		<-s.done
		results, earlyErr = s.results, s.err
	}
	if len(s.late) == 0 {
		return results, earlyErr
	}
	late, err := timedBuildStageErr(ctx, "shell", func(ctx context.Context) ([]buildResult, error) {
		return runExternalBuilds(ctx, s.late, s.opts, s.resolvedTag)
	})
	if earlyErr != nil {
		err = earlyErr
	}
	return append(results, late...), err
}

// stop cancels ShellBuilds still running and waits for them: the cleanup of a
// runBuild that returns without reaching finish. Safe on nil, and after
// finish (they have ended).
func (s *externalBuildStage) stop() {
	if s == nil || s.done == nil {
		return
	}
	s.cancel()
	<-s.done
}

// splitEarlyExternalBuilds partitions ShellBuild workloads into the first
// shell group and those that wait for it, all after the local stages. Workloads
// joined by a built_images edge, or sharing an image (one artifact), form one
// group, and a group starts early only when every member may: a dependent
// never runs in a different group from the image it is built FROM, and one
// artifact is never built twice. Sharing is keyed by the repository pushed to
// (pushBase resolves a bare hosted image), whatever the tag: a superset of
// externalBuildArtifacts' coalescing, so it can only group more.
func splitEarlyExternalBuilds(services []WorkloadEntity, pushBase string) (early, late []WorkloadEntity) {
	parent := map[string]string{}
	var find func(string) string
	find = func(n string) string {
		if p, ok := parent[n]; ok && p != n {
			r := find(p)
			parent[n] = r
			return r
		}
		parent[n] = n
		return n
	}
	union := func(a, b string) { parent[find(a)] = find(b) }
	byImage := map[string]string{}
	for _, w := range services {
		find(w.Name)
		for _, dep := range w.EffectiveBuiltImages() {
			union(w.Name, dep)
		}
		if w.Image != "" {
			repo := externalPushedRepository(w, pushBase)
			if other, ok := byImage[repo]; ok {
				union(w.Name, other)
			}
			byImage[repo] = w.Name
		}
	}
	lateGroup := map[string]bool{}
	for _, w := range services {
		if !externalBuildMayStartEarly(w) {
			lateGroup[find(w.Name)] = true
		}
	}
	// A built_images edge to a workload this build does not produce is
	// refused by the schedule; keep its group late so the refusal reads
	// exactly as before.
	known := map[string]bool{}
	for _, w := range services {
		known[w.Name] = true
	}
	for _, w := range services {
		for _, dep := range w.EffectiveBuiltImages() {
			if !known[dep] {
				lateGroup[find(w.Name)] = true
			}
		}
	}
	for _, w := range services {
		if lateGroup[find(w.Name)] {
			late = append(late, w)
		} else {
			early = append(early, w)
		}
	}
	return early, late
}

// externalBuildMayStartEarly selects the first shell group after the local
// stages. An image and empty outputs do not prove independence from those
// stages; callers must wait for them before starting either shell group.
func externalBuildMayStartEarly(w WorkloadEntity) bool {
	return w.Image != "" && len(w.Build.Outputs) == 0
}

// buildOutputKey carries, in a context, where a build's subprocess output
// goes (withBuildOutput).
type buildOutputKey struct{}

type buildStreams struct{ stdout, stderr io.Writer }

// buildStreamsFor is where a build running under ctx writes its subprocess
// output: the line-prefixing writers withBuildOutput installed, else the
// process's own stdout and stderr.
func buildStreamsFor(ctx context.Context) (stdout, stderr io.Writer) {
	if s, ok := ctx.Value(buildOutputKey{}).(buildStreams); ok {
		return s.stdout, s.stderr
	}
	return os.Stdout, os.Stderr
}

// buildStep is buildlog.Step for a build running under ctx: inside a quiet
// session the session's step (which labels each line in its log), otherwise
// buildStreamsFor's writers.
func buildStep(ctx context.Context, label string) (stdout, stderr io.Writer, end func(error)) {
	stdout, stderr, end = buildlog.Step(label)
	if buildlog.Active() == nil {
		stdout, stderr = buildStreamsFor(ctx)
	}
	return stdout, stderr, end
}

// withBuildOutput returns a context whose builds write subprocess output to
// os.Stdout and os.Stderr with every line prefixed — `[build] <name>: ` — so
// builds running at once stay attributable, and flush, which writes a
// trailing unterminated line. A line is written whole, never interleaved
// with another build's.
func withBuildOutput(ctx context.Context, prefix string) (context.Context, func()) {
	out := &prefixedLines{w: os.Stdout, prefix: prefix}
	errw := &prefixedLines{w: os.Stderr, prefix: prefix}
	return context.WithValue(ctx, buildOutputKey{}, buildStreams{stdout: out, stderr: errw}), func() {
		out.flush()
		errw.flush()
	}
}

// buildOutputMu serializes every prefixed line, so lines of builds running
// at once never interleave mid-line.
var buildOutputMu sync.Mutex

// prefixedLines writes each complete line it is given to w with prefix in
// front. A partial line waits for the rest (or flush).
type prefixedLines struct {
	w       io.Writer
	prefix  string
	mu      sync.Mutex
	partial []byte
}

func (p *prefixedLines) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.partial = append(p.partial, b...)
	for {
		i := bytes.IndexByte(p.partial, '\n')
		if i < 0 {
			break
		}
		p.line(p.partial[:i])
		p.partial = p.partial[i+1:]
	}
	return len(b), nil
}

func (p *prefixedLines) line(l []byte) {
	buildOutputMu.Lock()
	defer buildOutputMu.Unlock()
	_, _ = io.WriteString(p.w, p.prefix+string(l)+"\n")
}

func (p *prefixedLines) flush() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.partial) > 0 {
		p.line(p.partial)
		p.partial = nil
	}
}
