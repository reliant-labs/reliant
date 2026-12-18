// Package promtest boots a throwaway Prometheus seeded with a known set of
// series, for the tests that prove forge's PromQL against the real engine
// rather than a fake (selfhosted-metrics.md §9 slice 3).
//
// The series are written as OpenMetrics and backfilled into the server's
// TSDB with the image's own `promtool tsdb create-blocks-from openmetrics`,
// before the server starts, so every sample keeps the timestamp the test gave
// it. Nothing is bind-mounted: the seed is copied into the container.
//
//forge:exclude-contract: test support: one throwaway Prometheus for tests, one implementation
package promtest

import (
	"bytes"
	"fmt"
	"math"
	"net/http"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/testdocker"
)

// Image is the Prometheus the tests run, pinned by digest.
const Image = "quay.io/prometheus/prometheus:v3.5.0@sha256:63805ebb8d2b3920190daf1cb14a60871b16fd38bed42b857a3182bc621f4996"

// Point is one sample.
type Point struct {
	At    time.Time
	Value float64
}

// Series is one series of a family: its labels and samples, in any order.
type Series struct {
	Labels map[string]string
	Points []Point
}

// family is one OpenMetrics metric family.
type family struct {
	typ    string
	series map[string][]sample // sample name -> its series
}

type sample struct {
	labels map[string]string
	points []Point
}

// Seed is the series a server starts with, grouped by family as OpenMetrics
// requires.
type Seed struct {
	families map[string]*family
	order    []string
}

// NewSeed starts an empty seed.
func NewSeed() *Seed { return &Seed{families: map[string]*family{}} }

func (s *Seed) fam(name, typ string) *family {
	f, ok := s.families[name]
	if !ok {
		f = &family{typ: typ, series: map[string][]sample{}}
		s.families[name] = f
		s.order = append(s.order, name)
	}
	return f
}

// Gauge adds a gauge series.
func (s *Seed) Gauge(name string, labels map[string]string, pts ...Point) *Seed {
	f := s.fam(name, "gauge")
	f.series[name] = append(f.series[name], sample{labels, pts})
	return s
}

// Counter adds a counter series named name+"_total"; pts are its cumulative
// values.
func (s *Seed) Counter(name string, labels map[string]string, pts ...Point) *Seed {
	f := s.fam(name, "counter")
	f.series[name+"_total"] = append(f.series[name+"_total"], sample{labels, pts})
	return s
}

// HistogramPoint is a histogram's cumulative state at one instant: the count
// at or below each bound (ascending, +Inf last is implied by Count), the sum
// and the count.
type HistogramPoint struct {
	At      time.Time
	Buckets map[float64]float64
	Sum     float64
	Count   float64
}

// Histogram adds a classic histogram series (_bucket, _sum, _count).
func (s *Seed) Histogram(name string, labels map[string]string, pts ...HistogramPoint) *Seed {
	f := s.fam(name, "histogram")
	bounds := map[float64]bool{}
	for _, p := range pts {
		for b := range p.Buckets {
			bounds[b] = true
		}
	}
	les := make([]float64, 0, len(bounds))
	for b := range bounds {
		les = append(les, b)
	}
	sort.Float64s(les)
	for _, le := range append(les, math.Inf(1)) {
		l := clone(labels)
		l["le"] = formatLe(le)
		var bp []Point
		for _, p := range pts {
			v := p.Count
			if !math.IsInf(le, 1) {
				v = p.Buckets[le]
			}
			bp = append(bp, Point{p.At, v})
		}
		f.series[name+"_bucket"] = append(f.series[name+"_bucket"], sample{l, bp})
	}
	var sum, cnt []Point
	for _, p := range pts {
		sum = append(sum, Point{p.At, p.Sum})
		cnt = append(cnt, Point{p.At, p.Count})
	}
	f.series[name+"_sum"] = append(f.series[name+"_sum"], sample{clone(labels), sum})
	f.series[name+"_count"] = append(f.series[name+"_count"], sample{clone(labels), cnt})
	return s
}

func clone(m map[string]string) map[string]string {
	out := make(map[string]string, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	return out
}

func formatLe(le float64) string {
	if math.IsInf(le, 1) {
		return "+Inf"
	}
	return strconv.FormatFloat(le, 'g', -1, 64)
}

// OpenMetrics renders the seed.
func (s *Seed) OpenMetrics() string {
	var b strings.Builder
	for _, name := range s.order {
		f := s.families[name]
		fmt.Fprintf(&b, "# TYPE %s %s\n", name, f.typ)
		names := make([]string, 0, len(f.series))
		for n := range f.series {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			for _, sm := range f.series[n] {
				pts := append([]Point(nil), sm.points...)
				sort.Slice(pts, func(i, j int) bool { return pts[i].At.Before(pts[j].At) })
				ls := labelText(sm.labels)
				for _, p := range pts {
					fmt.Fprintf(&b, "%s%s %s %s\n", n, ls, strconv.FormatFloat(p.Value, 'g', -1, 64),
						strconv.FormatFloat(float64(p.At.UnixMilli())/1000, 'f', 3, 64))
				}
			}
		}
	}
	b.WriteString("# EOF\n")
	return b.String()
}

// omEscaper writes an OpenMetrics label value: the three escapes the format
// has, inside double quotes.
var omEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

func labelText(l map[string]string) string {
	if len(l) == 0 {
		return ""
	}
	keys := make([]string, 0, len(l))
	for k := range l {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + `="` + omEscaper.Replace(l[k]) + `"`
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// Start boots a Prometheus holding seed and returns its base URL. It skips
// the test when docker is unavailable, and removes the container when the
// test ends.
func Start(t *testing.T, seed *Seed) string {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker unavailable: " + err.Error())
	}
	name := fmt.Sprintf("forge-promtest-%d", time.Now().UnixNano())
	args := append([]string{"run", "-d", "--rm", "--name", name, "-p", "127.0.0.1::9090"}, testdocker.Labels("promtest")...)
	if out, err := exec.Command("docker", append(args,
		"--entrypoint", "sh", Image, "-c", "sleep 3600")...).CombinedOutput(); err != nil {
		t.Skipf("cannot start %s: %v\n%s", Image, err, out)
	}
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-fv", name).Run() })

	dir := t.TempDir()
	om := filepath.Join(dir, "seed.om")
	if err := atomicfile.WriteFile(om, []byte(seed.OpenMetrics()), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	run("cp", om, name+":/tmp/seed.om")
	run("exec", name, "promtool", "tsdb", "create-blocks-from", "openmetrics", "/tmp/seed.om", "/prometheus")
	// No scrape targets: the seed is the whole store, so a test reads only
	// what it wrote. The config is the empty one the image accepts.
	run("exec", name, "sh", "-c", "printf 'global: {}\\n' > /tmp/prometheus.yml")
	run("exec", "-d", name, "prometheus", "--config.file=/tmp/prometheus.yml", "--storage.tsdb.path=/prometheus",
		"--storage.tsdb.retention.time=30d", "--web.listen-address=:9090")
	out, err := exec.Command("docker", "port", name, "9090").Output()
	if err != nil {
		t.Fatalf("docker port: %v", err)
	}
	addr := strings.TrimSpace(strings.SplitN(string(bytes.TrimSpace(out)), "\n", 2)[0])
	base := "http://" + addr
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(250 * time.Millisecond) {
		resp, err := http.Get(base + "/-/ready")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return base
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("prometheus never became ready at %s: %v", base, err)
		}
	}
}
