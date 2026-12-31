package cluster

// Charts for different clusters are applied at the same time, in an env that
// declares helm_chart_order = "per_cluster". Every other env applies them one
// after another (applyRenderedCharts).
//
// A lane is one cluster's charts, applied one after another in the order the
// env declares them: a chart may need what an earlier one installed there.
// Charts in different lanes share no API server, so neither can wait for the
// other's CRDs, webhooks or controllers. One can still need what another
// serves, such as an image registry, and only the env's author knows.
//
// Two kubectl contexts can name one cluster. The UID of its kube-system
// namespace says so, and when it cannot be read every chart stays in one lane.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// ChartOrderPerCluster is the Bundle.helm_chart_order that applies charts for
// different clusters at the same time.
const ChartOrderPerCluster = "per_cluster"

// applyChartsInOrder applies charts in the order opts.HelmChartOrder names.
func applyChartsInOrder(ctx context.Context, opts ApplyOpts, charts []renderedChart) error {
	if opts.HelmChartOrder == ChartOrderPerCluster {
		return applyRenderedChartsPerCluster(ctx, opts.Context, charts, opts.Quiet)
	}
	return applyRenderedCharts(ctx, opts.Context, charts, opts.Quiet)
}

// applyRenderedChartsPerCluster is applyRenderedCharts with the declared order
// kept within each cluster only.
func applyRenderedChartsPerCluster(ctx context.Context, kctx string, charts []renderedChart, quiet bool) error {
	lanes, why := chartLanes(ctx, kctx, charts)
	if len(lanes) > 1 {
		return applyChartLanes(ctx, kctx, charts, lanes, newChartApplyID(), quiet)
	}
	if why == "" {
		why = "they all go to one cluster"
	}
	if !quiet && len(charts) > 0 {
		fmt.Printf("helm_chart_order = %q: applying platform dependencies one after another, because %s\n", ChartOrderPerCluster, why)
	}
	return applyRenderedCharts(ctx, kctx, charts, quiet)
}

// chartLanes splits charts into lanes, each a list of indexes into charts. why
// says what kept charts for several contexts in one lane, "" when nothing did.
func chartLanes(ctx context.Context, primary string, charts []renderedChart) (lanes [][]int, why string) {
	one := make([]int, len(charts))
	uids := map[string]string{}
	for i, rc := range charts {
		one[i] = i
		uids[chartContext(primary, rc.spec)] = ""
	}
	if len(uids) < 2 {
		return [][]int{one}, ""
	}
	laneOf := map[string]int{}
	for i, rc := range charts {
		kctx := chartContext(primary, rc.spec)
		if strings.TrimSpace(kctx) == "" {
			return [][]int{one}, "a chart has no kubectl context"
		}
		if uids[kctx] == "" {
			o, err := getChartObject(ctx, kctx, inventoryEntry{Kind: "Namespace", Name: chartStateNamespace})
			if err != nil {
				return [][]int{one}, fmt.Sprintf("forge cannot tell which cluster %q is: %v", kctx, err)
			}
			if o == nil || o.Metadata.UID == "" {
				return [][]int{one}, fmt.Sprintf("forge cannot tell which cluster %q is: its %s namespace has no UID", kctx, chartStateNamespace)
			}
			uids[kctx] = o.Metadata.UID
		}
		lane, ok := laneOf[uids[kctx]]
		if !ok {
			lane = len(lanes)
			laneOf[uids[kctx]] = lane
			lanes = append(lanes, nil)
		}
		lanes[lane] = append(lanes[lane], i)
	}
	return lanes, ""
}

// chartRun is what became of one chart. A chart that never started has neither
// field set.
type chartRun struct {
	started bool
	err     error
}

// applyChartLanes applies every lane at once. After a failure no further chart
// starts in any lane; the ones already running finish, so each still commits
// its inventory and releases its lock.
func applyChartLanes(ctx context.Context, primary string, charts []renderedChart, lanes [][]int, applyID string, quiet bool) error {
	contextOf := func(i int) string { return chartContext(primary, charts[i].spec) }
	if !quiet {
		fmt.Printf("helm_chart_order = %q: applying platform dependencies to %d clusters at the same time:\n", ChartOrderPerCluster, len(lanes))
		for _, lane := range lanes {
			names := make([]string, len(lane))
			for n, i := range lane {
				names[n] = charts[i].spec.Name
			}
			fmt.Printf("  %s: %s\n", contextOf(lane[0]), strings.Join(names, ", "))
		}
	}

	var (
		mu     sync.Mutex
		failed bool
		runs   = make([]chartRun, len(charts))
		took   = make([]time.Duration, len(lanes))
	)
	start := func(i int) bool {
		mu.Lock()
		defer mu.Unlock()
		runs[i].started = !failed
		return !failed
	}
	finish := func(i int, err error) {
		mu.Lock()
		defer mu.Unlock()
		runs[i].err = err
		failed = failed || err != nil
	}
	sections := newOutputSections(len(charts))
	var wg sync.WaitGroup
	for l, lane := range lanes {
		wg.Go(func() {
			began := time.Now()
			for _, i := range lane {
				if start(i) {
					err := applyChart(sections.context(ctx, i), contextOf(i), charts[i], applyID, quiet)
					finish(i, err)
					if err != nil {
						sections.announce(i, fmt.Sprintf("%q on %q failed; its output follows below", charts[i].spec.Name, contextOf(i)))
					}
				}
				sections.end(i)
			}
			took[l] = time.Since(began)
		})
	}
	wg.Wait()

	if failed {
		return chartLanesError(primary, charts, runs)
	}
	if !quiet {
		for l, lane := range lanes {
			fmt.Printf("Platform dependencies on %s: applied in %s\n", contextOf(lane[0]), took[l].Round(time.Second))
		}
	}
	return nil
}

// chartLanesError names what became of every chart. With one lane the failed
// chart alone says that; with several it does not.
func chartLanesError(primary string, charts []renderedChart, runs []chartRun) error {
	var bad, done, waiting []string
	var errs []error
	for i, run := range runs {
		name := fmt.Sprintf("%q on %q", charts[i].spec.Name, chartContext(primary, charts[i].spec))
		switch {
		case !run.started:
			waiting = append(waiting, name)
		case run.err != nil:
			bad = append(bad, name)
			errs = append(errs, run.err)
		default:
			done = append(done, name)
		}
	}
	list := func(names []string) string {
		if len(names) == 0 {
			return "none"
		}
		return strings.Join(names, ", ")
	}
	what := fmt.Sprintf("platform dependencies failed: %s; applied: %s; not started: %s", list(bad), list(done), list(waiting))
	err := errors.Join(errs...)
	// One chart's refusal before its first write says nothing about the
	// others, so with several started the deploy may have changed something.
	if len(bad)+len(done) > 1 && errors.Is(err, ErrNothingApplied) {
		return fmt.Errorf("%s\n%s", what, err.Error())
	}
	return fmt.Errorf("%s\n%w", what, err)
}

type applyOutputKey struct{}

type applyOutputs struct{ stdout, stderr io.Writer }

// applyOutput is where an apply under ctx writes: the process's own stdout and
// stderr, or the chart's section while charts are applied at the same time.
// Everything a chart's apply prints, kubectl's lines included, goes through it.
func applyOutput(ctx context.Context) (stdout, stderr io.Writer) {
	if ctx != nil {
		if o, ok := ctx.Value(applyOutputKey{}).(applyOutputs); ok {
			return o.stdout, o.stderr
		}
	}
	return os.Stdout, os.Stderr
}

// outputSections keeps the lines of work running at the same time together, in
// a fixed order: the first unfinished section writes straight through, a later
// one is held until every section before it has ended.
type outputSections struct {
	mu    sync.Mutex
	head  int
	ended []bool
	held  [][]heldWrite
}

type heldWrite struct {
	to   io.Writer
	text []byte
}

func newOutputSections(n int) *outputSections {
	return &outputSections{ended: make([]bool, n), held: make([][]heldWrite, n)}
}

// context is ctx with applyOutput writing to section i.
func (s *outputSections) context(ctx context.Context, i int) context.Context {
	return context.WithValue(ctx, applyOutputKey{}, applyOutputs{
		stdout: sectionWriter{s, i, os.Stdout},
		stderr: sectionWriter{s, i, os.Stderr},
	})
}

// announce prints line at once when section i is held: a failure must be
// readable even if the deploy is stopped before the section's turn comes.
func (s *outputSections) announce(i int, line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i > s.head {
		fmt.Fprintln(os.Stderr, line)
	}
}

// end closes section i and prints what the sections after it held, up to and
// including the first one still running.
func (s *outputSections) end(i int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ended[i] = true
	for s.head < len(s.ended) && s.ended[s.head] {
		s.head++
		if s.head == len(s.ended) {
			return
		}
		for _, w := range s.held[s.head] {
			_, _ = w.to.Write(w.text)
		}
		s.held[s.head] = nil
	}
}

type sectionWriter struct {
	s  *outputSections
	i  int
	to io.Writer
}

func (w sectionWriter) Write(p []byte) (int, error) {
	w.s.mu.Lock()
	defer w.s.mu.Unlock()
	if w.i <= w.s.head {
		return w.to.Write(p)
	}
	w.s.held[w.i] = append(w.s.held[w.i], heldWrite{w.to, bytes.Clone(p)})
	return len(p), nil
}
