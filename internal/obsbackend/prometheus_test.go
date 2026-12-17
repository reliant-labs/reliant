package obsbackend

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend/promread"
	"github.com/reliant-labs/forge/pkg/release"
)

func TestEpisodesSplitOnAGap(t *testing.T) {
	t0 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	at := func(m ...int) []time.Time {
		var out []time.Time
		for _, x := range m {
			out = append(out, t0.Add(time.Duration(x)*time.Minute))
		}
		return out
	}
	gap := 150*time.Second + time.Second
	got := episodes(at(0, 1, 2, 10, 11, 20), gap)
	if len(got) != 3 || !got[0].end.Equal(t0.Add(2*time.Minute)) || !got[1].start.Equal(t0.Add(10*time.Minute)) || !got[2].start.Equal(got[2].end) {
		t.Fatalf("episodes = %+v", got)
	}
	if episodes(nil, gap) != nil {
		t.Error("no samples, no episodes")
	}
}

func testPrometheus(t *testing.T) Prometheus {
	t.Helper()
	c, err := promread.New(promread.Config{URL: "https://prom.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	return Prometheus{Env: "prod", Client: c}
}

func TestPrometheusSubjectPicksThePromotion(t *testing.T) {
	p := testPrometheus(t)
	t0 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	ledger := []release.Promotion{
		{ID: "a", Release: "v1", PromotedAt: t0},
		{ID: "b", Release: "v2", PromotedAt: t0.Add(time.Hour)},
		{ID: "c", Release: "v3", PromotedAt: t0.Add(2 * time.Hour)},
	}
	p.Promotions = func(context.Context) ([]release.Promotion, error) { return ledger, nil }
	s, prev, next, err := p.subject(context.Background(), HealthRequest{Release: "v2"})
	if err != nil || s.PromotionID != "b" || s.PreviousRelease != "v1" || prev == nil || !prev.Equal(t0) || next == nil || !next.Equal(t0.Add(2*time.Hour)) {
		t.Fatalf("subject %+v prev %v next %v err %v", s, prev, next, err)
	}
	if s, _, next, _ := p.subject(context.Background(), HealthRequest{}); s.PromotionID != "c" || next != nil {
		t.Errorf("the newest promotion: %+v, next %v", s, next)
	}
	if _, _, _, err := p.subject(context.Background(), HealthRequest{PromotionID: "zzz"}); err == nil || !strings.Contains(err.Error(), "no promotion zzz") {
		t.Errorf("an unknown promotion: %v", err)
	}
	since := t0.Add(30 * time.Minute)
	if s, prev, _, err := p.subject(context.Background(), HealthRequest{PromotedAt: since, Release: "v9"}); err != nil || !s.PromotedAt.Equal(since) || s.Release != "v9" || prev != nil {
		t.Errorf("--since: %+v %v", s, err)
	}
	p.Promotions = func(context.Context) ([]release.Promotion, error) { return nil, errors.New("ledger down") }
	if _, _, _, err := p.subject(context.Background(), HealthRequest{}); err == nil || !strings.Contains(strings.Join(SuggestedOf(err), " "), "--since") {
		t.Errorf("an unreadable ledger suggests --since: %v (%v)", err, SuggestedOf(err))
	}
	p.Promotions = nil
	if _, _, _, err := p.subject(context.Background(), HealthRequest{}); err == nil {
		t.Error("no ledger and no --since was accepted")
	}
}

func TestPrometheusHoldsNoLogsOrSpans(t *testing.T) {
	p := testPrometheus(t)
	_, err := p.Logs(context.Background(), LogsRequest{})
	if err == nil || !strings.Contains(err.Error(), "holds metrics only: no logs") || !strings.Contains(err.Error(), "prom.example.com") {
		t.Fatalf("Logs: %v", err)
	}
	if _, err := p.Traces(context.Background(), TracesRequest{}); err == nil {
		t.Error("Traces answered")
	}
	if p.Info().Backend != BackendPrometheus {
		t.Errorf("Info = %+v", p.Info())
	}
	var _ HealthReader = p
	var _ InferenceReader = p
}

func TestPrometheusRefusesALabelThatIsNotOne(t *testing.T) {
	p := testPrometheus(t)
	p.Source.ServiceLabel = "service name"
	if _, err := p.ReleaseHealth(context.Background(), HealthRequest{PromotedAt: time.Now().Add(-time.Hour)}); err == nil || !strings.Contains(err.Error(), "label names") {
		t.Fatalf("err = %v", err)
	}
	p.Source.ServiceLabel = ""
	p.Source.Selector = map[string]string{"cluster": ""}
	if _, err := p.ReleaseHealth(context.Background(), HealthRequest{PromotedAt: time.Now().Add(-time.Hour)}); err == nil || !strings.Contains(err.Error(), "selector") {
		t.Fatalf("err = %v", err)
	}
}
