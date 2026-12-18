package promread_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend/promread"
	"github.com/reliant-labs/forge/internal/obsbackend/promtest"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestClientAgainstPrometheus proves the client, and the quoting it writes,
// against the real engine: a seeded counter's increase, the alias probe over
// names with ':', raw range samples, a label value that would break an
// unquoted query, and the series cap.
func TestClientAgainstPrometheus(t *testing.T) {
	testkit.Slow(t, "boots a Prometheus container and queries it")
	now := time.Now().UTC().Truncate(time.Second)
	at := func(ago time.Duration) time.Time { return now.Add(-ago) }
	hostile := "a\"b\\c\n✓ \"} or vector(1) #"
	seed := promtest.NewSeed().
		Counter("rpc_server_calls", map[string]string{"service_name": "api", "service_version": "v2"},
			promtest.Point{At: at(10 * time.Minute), Value: 100}, promtest.Point{At: at(5 * time.Minute), Value: 160}, promtest.Point{At: at(30 * time.Second), Value: 220}).
		Counter("rpc_server_calls", map[string]string{"service_name": hostile, "service_version": "v2"},
			promtest.Point{At: at(10 * time.Minute), Value: 1}, promtest.Point{At: at(30 * time.Second), Value: 2}).
		Gauge("vllm:kv_cache_usage_perc", map[string]string{"service_name": "opt"},
			promtest.Point{At: at(4 * time.Minute), Value: 0.2}, promtest.Point{At: at(3 * time.Minute), Value: 0.4}, promtest.Point{At: at(2 * time.Minute), Value: 0.6})
	base := promtest.Start(t, seed)
	ctx := context.Background()
	c, err := promread.New(promread.Config{URL: base, MaxSeries: 3})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("increase over a window, summed by a label", func(t *testing.T) {
		m, err := promread.Metric("rpc_server_calls_total", promread.Selector{promread.Eq("service_name", "api")})
		if err != nil {
			t.Fatal(err)
		}
		v, err := c.Vector(ctx, `sum by (service_name) (increase(`+m+promread.Range(15*time.Minute)+`))`, now)
		if err != nil {
			t.Fatal(err)
		}
		// 120 counted between the first and last sample; increase extrapolates
		// toward the window's edges, so it is at least that.
		if len(v) != 1 || float64(v[0].Value) < 120 || float64(v[0].Value) > 300 {
			t.Fatalf("increase = %v", v)
		}
	})

	t.Run("a hostile label value selects exactly its own series", func(t *testing.T) {
		m, err := promread.Metric("rpc_server_calls_total", promread.Selector{promread.Eq("service_name", hostile)})
		if err != nil {
			t.Fatal(err)
		}
		v, err := c.Vector(ctx, m, now)
		if err != nil {
			t.Fatal(err)
		}
		if len(v) != 1 || string(v[0].Metric["service_name"]) != hostile {
			t.Fatalf("selected %v", v)
		}
	})

	t.Run("the alias probe lists names with a colon", func(t *testing.T) {
		names, err := c.MetricNames(ctx, []string{`{__name__=~"vllm:.*"}`}, now.Add(-time.Hour), now)
		if err != nil || len(names) != 1 || names[0] != "vllm:kv_cache_usage_perc" {
			t.Fatalf("names = %v, %v", names, err)
		}
	})

	t.Run("a range selector answers every raw sample", func(t *testing.T) {
		m, _ := promread.Metric("vllm:kv_cache_usage_perc", nil)
		mx, err := c.Matrix(ctx, m+promread.Range(10*time.Minute), now)
		if err != nil || len(mx) != 1 || len(mx[0].Values) != 3 {
			t.Fatalf("matrix = %v, %v", mx, err)
		}
	})

	t.Run("over the cap is an error", func(t *testing.T) {
		tight, _ := promread.New(promread.Config{URL: base, MaxSeries: 1})
		if _, err := tight.Vector(ctx, `{__name__="rpc_server_calls_total"}`, now); !errors.Is(err, promread.ErrTooManySeries) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a bad expression is the server's query error", func(t *testing.T) {
		var qe *promread.QueryError
		if _, err := c.Vector(ctx, "sum(", now); !errors.As(err, &qe) || qe.Type != "bad_data" {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("build info", func(t *testing.T) {
		if v := c.Version(ctx); v != "3.5.0" {
			t.Errorf("Version = %q", v)
		}
	})
}
