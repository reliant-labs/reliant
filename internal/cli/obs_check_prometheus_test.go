//go:build integration

package cli

// The docker-backed half of `forge obs check` over a declared Prometheus:
// tagged integration, because this package's unit build refuses a real docker
// (hermetic_host_test.go). Run it:
//
//	go test -tags=integration -run TestObsCheckJudgesFromADeclaredPrometheus ./internal/cli/

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsbackend/promtest"
	"github.com/reliant-labs/forge/internal/releasetimeline"
	"github.com/reliant-labs/forge/pkg/release"
)

// promCheckSeed is two envs' rpc traffic around the promotion at p, kept apart
// by an `env_name` label the declared selector narrows to: pass serves v2 as
// it served v1; regress fails 10% of v2's calls. The ruler evaluated
// throughout.
func promCheckSeed(p, now time.Time) *promtest.Seed {
	s := promtest.NewSeed()
	traffic := func(env, version string, from, to time.Time, errFrac float64) {
		labels := map[string]string{"env_name": env, "service_name": "api", "service_version": version}
		var calls, errs []promtest.Point
		var hist []promtest.HistogramPoint
		i := 0
		for t := from; !t.After(to); t = t.Add(15 * time.Second) {
			i++
			n := 30 * float64(i)
			calls = append(calls, promtest.Point{At: t, Value: n})
			errs = append(errs, promtest.Point{At: t, Value: math.Round(n * errFrac)})
			hist = append(hist, promtest.HistogramPoint{At: t, Buckets: map[float64]float64{0.05: 0.9 * n, 0.1: 0.99 * n, 0.25: n}, Sum: 0.04 * n, Count: n})
		}
		s.Counter("rpc_server_calls", labels, calls...)
		s.Counter("rpc_server_errors", labels, errs...)
		s.Histogram("rpc_server_duration_seconds", labels, hist...)
	}
	for env, frac := range map[string]float64{"pass": 0.005, "regress": 0.10} {
		traffic(env, "v1", p.Add(-14*time.Minute), p.Add(-15*time.Second), 0.005)
		traffic(env, "v2", p.Add(15*time.Second), p.Add(12*time.Minute), frac)
	}
	var evals []promtest.Point
	for t := p.Add(-45 * time.Minute); !t.After(now); t = t.Add(time.Minute) {
		evals = append(evals, promtest.Point{At: t, Value: float64(t.Unix())})
	}
	s.Gauge("prometheus_rule_group_last_evaluation_timestamp_seconds", map[string]string{"rule_group": "g"}, evals...)
	return s
}

// TestObsCheckJudgesFromADeclaredPrometheus runs `forge obs check` the way an
// operator does against an env that declares observability.read.prometheus:
// the token from the env var the declaration names (the proxy in front of
// Prometheus refuses any other), the promotion from the env's ledger, the
// policy from its release_health, and the verdict, the scope's source and the
// not-evaluated checks in the document.
func TestObsCheckJudgesFromADeclaredPrometheus(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Minute)
	p := now.Add(-25 * time.Minute)
	base := promtest.Start(t, promCheckSeed(p, now))
	target, _ := url.Parse(base)
	proxy := httputil.NewSingleHostReverseProxy(target)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer t0k3n" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	prev := openReleasesBackend
	t.Cleanup(func() { openReleasesBackend = prev })
	openReleasesBackend = func(context.Context, string) (releasesBackend, error) {
		return releasesBackend{Name: "fake", Source: covALedgerSource{data: releasetimeline.Data{Env: "prod", Promotions: []release.Promotion{
			{ID: "p1", Env: "prod", Release: "v1", PromotedAt: p.Add(-time.Hour)},
			{ID: "p2", Env: "prod", Release: "v2", PromotedAt: p},
		}}}}, nil
	}
	facts := func(env string) obsbackend.Facts {
		return obsbackend.Facts{Env: "prod", Declared: true, Enabled: true, HasCluster: true,
			Read: &obsbackend.ReadSource{Prometheus: &obsbackend.PrometheusSource{URL: srv.URL, TokenEnv: "FORGE_TEST_PROM_TOKEN",
				Selector: map[string]string{"env_name": env}, ServiceLabel: "service_name", VersionLabel: "service_version", JudgeBy: obsbackend.JudgeByVersion}}}
	}
	args := []string{"check", "prod", "--window", "10m", "--threshold", "baseline_window=30m"}
	t.Setenv("FORGE_TEST_PROM_TOKEN", "t0k3n")

	t.Run("pass", func(t *testing.T) {
		h := newObsCheckHarness()
		h.now = now
		out, _, err := h.run(t, facts("pass"), nil, nil, append(args, "--json")...)
		if err != nil {
			t.Fatalf("exit: %v\n%s", err, out)
		}
		var doc struct {
			Scope   struct{ Backend, Source string }
			Verdict string
			Subject struct {
				Release     string `json:"release"`
				PromotionID string `json:"promotion_id"`
			} `json:"subject"`
			Services     []struct{ Service, Signal string }
			NotEvaluated []string `json:"not_evaluated"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		host := strings.TrimPrefix(srv.URL, "http://")
		if doc.Verdict != "PASS" || doc.Scope.Backend != "prometheus" || doc.Scope.Source != "prometheus "+host ||
			doc.Subject.PromotionID != "p2" || len(doc.Services) != 1 || doc.Services[0].Signal != "metrics" {
			t.Fatalf("document %+v (host %s):\n%s", doc, host, out)
		}
		if !strings.Contains(strings.Join(doc.NotEvaluated, "\n"), "new_issue: not evaluated (the prometheus source holds no logs)") {
			t.Errorf("not_evaluated %v", doc.NotEvaluated)
		}
		if strings.Contains(out, "t0k3n") {
			t.Error("the document carries the token")
		}
		text, _, err := h.run(t, facts("pass"), nil, nil, args...)
		if err != nil || !strings.Contains(text, "source prometheus "+host+": judged error_rate, latency, alert_firing") ||
			!strings.Contains(text, "not evaluated: new_issue, regressed_issue") {
			t.Errorf("text (%v):\n%s", err, text)
		}
	})

	t.Run("regress fails", func(t *testing.T) {
		h := newObsCheckHarness()
		h.now = now
		out, _, err := h.run(t, facts("regress"), nil, nil, append(args, "--json")...)
		if exitCodeForError(err) != exitWrong || !strings.Contains(out, `"verdict": "FAIL"`) || !strings.Contains(out, `"code": "error_rate"`) {
			t.Fatalf("exit %d (%v):\n%s", exitCodeForError(err), err, out)
		}
	})

	t.Run("the token's env var is not set", func(t *testing.T) {
		t.Setenv("FORGE_TEST_PROM_TOKEN", "")
		h := newObsCheckHarness()
		h.now = now
		_, _, err := h.run(t, facts("pass"), nil, nil, args...)
		if exitCodeForError(err) != exitUndetermined || err == nil || !strings.Contains(err.Error(), "$FORGE_TEST_PROM_TOKEN") {
			t.Fatalf("exit %d: %v", exitCodeForError(err), err)
		}
	})

	t.Run("--since with --release, as a CI job with no ledger runs it", func(t *testing.T) {
		openReleasesBackend = func(context.Context, string) (releasesBackend, error) {
			return releasesBackend{}, errors.New("no ledger on this machine")
		}
		h := newObsCheckHarness()
		h.now = now
		out, _, err := h.run(t, facts("pass"), nil, nil, append(args, "--json", "--since", p.Format(time.RFC3339), "--release", "v2")...)
		if err != nil || !strings.Contains(out, `"verdict": "PASS"`) {
			t.Fatalf("exit %v:\n%s", err, out)
		}
	})

	t.Run("--since without --release is refused under judge_by = version", func(t *testing.T) {
		h := newObsCheckHarness()
		h.now = now
		out, _, err := h.run(t, facts("pass"), nil, nil, append(args, "--json", "--since", p.Format(time.RFC3339))...)
		if exitCodeForError(err) != exitWrong || err == nil || !strings.Contains(err.Error(), "--release") || strings.Contains(out, `"verdict": "PASS"`) {
			t.Fatalf("exit %d (%v):\n%s", exitCodeForError(err), err, out)
		}
	})

	t.Run("--since without --release under judge_by = time is judged by time and marked", func(t *testing.T) {
		h := newObsCheckHarness()
		h.now = now
		f := facts("pass")
		f.Read.Prometheus.JudgeBy = obsbackend.JudgeByTime
		out, _, err := h.run(t, f, nil, nil, append(args, "--json", "--since", p.Format(time.RFC3339))...)
		if err != nil || !strings.Contains(out, `"time_only": true`) || !strings.Contains(out, "judged by time only, not version-scoped (no release named") {
			t.Fatalf("exit %v:\n%s", err, out)
		}
	})
}
