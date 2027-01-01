package cluster

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// fakeChartTools puts a helm and a kubectl on PATH for charts named chart0,
// chart1, …, each in a namespace of its own name, and returns their directory.
//
//   - helm renders one ConfigMap per chart, and fails for a chart named in
//     HELM_FAILS; kubectl holds no object, and fails for the ConfigMap of a
//     chart named in KUBECTL_FAILS.
//   - With ANSWER_AFTER_NEXT=1, chart k's helm answers only after chart k+1's
//     last answer (LAST_CHART waits for none), so charts finish in reverse.
//   - calls holds every kubectl argv; running holds, for each helm call, how
//     many charts were rendering.
func fakeChartTools(t *testing.T) string {
	t.Helper()
	requirePOSIXFake(t, "helm")
	dir := t.TempDir()
	for name, body := range map[string]string{
		"helm": `#!/bin/sh
chart=$2
k=${chart#chart}
if [ "$ANSWER_AFTER_NEXT" = 1 ] && [ "$chart" != "$LAST_CHART" ]; then
  n=0
  while [ ! -e "$FAKE_DIR/answered-chart$((k + 1))" ]; do
    n=$((n + 1))
    if [ $n -gt 500 ]; then echo "chart$((k + 1)) never answered" >&2; exit 1; fi
    sleep 0.02
  done
fi
mkdir -p "$FAKE_DIR/rendering"
: > "$FAKE_DIR/rendering/$chart"
ls "$FAKE_DIR/rendering" | wc -l >> "$FAKE_DIR/running"
sleep 0.05
rm -f "$FAKE_DIR/rendering/$chart"
case " $HELM_FAILS " in *" $chart "*)
  : > "$FAKE_DIR/answered-$chart"
  echo "no such chart" >&2
  exit 1 ;;
esac
printf 'apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: %s-config\n  namespace: %s\ndata:\n  chart: %s\n' "$chart" "$chart" "$chart"
`,
		"kubectl": `#!/bin/sh
echo "$*" >> "$FAKE_DIR/calls"
case " $* " in *" configmap "*) ;; *) exit 0 ;; esac
for chart; do :; done
: > "$FAKE_DIR/answered-$chart"
case " $KUBECTL_FAILS " in *" $chart "*) echo "the server is unavailable" >&2; exit 1 ;; esac
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("FAKE_DIR", dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func fakeCharts(n int) []HelmChartSpec {
	specs := make([]HelmChartSpec, n)
	for i := range specs {
		name := fmt.Sprintf("chart%d", i)
		specs[i] = HelmChartSpec{Name: name, Chart: name, Repo: "https://charts.test", Version: "v1", Namespace: name}
	}
	return specs
}

// The plan is what observing one chart after another gives, in the order the
// env declares the charts, although every chart answers after the one behind
// it; and it only reads.
func TestPlanCharts_OrderIsTheEnvsWhateverFinishesFirst(t *testing.T) {
	last := fmt.Sprintf("chart%d", chartPlanParallelism-1)
	for _, tc := range []struct {
		name, helmFails, kubectlFails string
		unplanned                     []string
	}{
		{name: "every chart planned"},
		{name: "the last fails first", helmFails: last, kubectlFails: "chart0", unplanned: []string{"chart0", last}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := fakeChartTools(t)
			t.Setenv("HELM_FAILS", tc.helmFails)
			t.Setenv("KUBECTL_FAILS", tc.kubectlFails)
			t.Setenv("LAST_CHART", last)
			specs := fakeCharts(chartPlanParallelism)

			var want release.ChartPlan
			for _, spec := range specs {
				p := observeChart(context.Background(), "prod", spec)
				want.Changes = append(want.Changes, p.Changes...)
				want.Unplanned = append(want.Unplanned, p.Unplanned...)
			}
			for _, spec := range specs {
				if err := os.Remove(filepath.Join(dir, "answered-"+spec.Name)); err != nil {
					t.Fatal(err)
				}
			}

			t.Setenv("ANSWER_AFTER_NEXT", "1")
			got := PlanCharts(context.Background(), "prod", specs)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("PlanCharts = %+v\nwant, one after another: %+v", got, want)
			}
			var unplanned []string
			for _, u := range got.Unplanned {
				unplanned = append(unplanned, u.Chart)
			}
			if !reflect.DeepEqual(unplanned, tc.unplanned) {
				t.Errorf("unplanned = %v, want %v", unplanned, tc.unplanned)
			}
			if len(got.Changes) == 0 {
				t.Error("no chart was planned, so the order proves nothing")
			}

			calls, err := os.ReadFile(filepath.Join(dir, "calls"))
			if err != nil {
				t.Fatal(err)
			}
			for _, call := range strings.Split(strings.TrimSpace(string(calls)), "\n") {
				if !strings.HasPrefix(call, "--context prod get ") {
					t.Errorf("the plan ran kubectl %s, want only reads", call)
				}
			}
		})
	}
}

// No more than chartPlanParallelism charts render at once.
func TestPlanCharts_BoundsTheChartsAtOnce(t *testing.T) {
	dir := fakeChartTools(t)
	specs := fakeCharts(3 * chartPlanParallelism)
	if got := PlanCharts(context.Background(), "prod", specs); len(got.Unplanned) != 0 {
		t.Fatalf("Unplanned = %+v", got.Unplanned)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "running"))
	if err != nil {
		t.Fatal(err)
	}
	counts := strings.Fields(string(raw))
	if len(counts) != 2*len(specs) {
		t.Fatalf("%d helm renders, want two per chart (%d)", len(counts), 2*len(specs))
	}
	for _, c := range counts {
		if n, err := strconv.Atoi(c); err != nil || n > chartPlanParallelism {
			t.Errorf("%s charts rendered at once (%v), want at most %d", c, err, chartPlanParallelism)
		}
	}
}
