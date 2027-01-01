package obsbackend

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/observe/genai"
	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/releasehealth"
)

func TestAICallsPanelOnlyCounts(t *testing.T) {
	p := aiPanel("")
	if len(p.Series) != 2 || p.Series[0].Agg != "count" || p.Series[1].Agg != "count" {
		t.Fatalf("want only call and error counts, got %+v", p.Series)
	}
	run := func(_ context.Context, _ string, p obsquery.Panel) ([]panelRow, []Statement, error) {
		if p.ID == AIPanelID {
			return []panelRow{{group: []string{"svc", genai.OpChat, ""}, values: []float64{100, 5}}}, nil, nil
		}
		return []panelRow{{group: []string{"svc"}, values: []float64{250}}}, nil, nil
	}
	res, err := aiCalls(context.Background(), AIRequest{}, run)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Services) != 1 || res.Services[0].Window.Model.Calls != 100 || res.Services[0].Window.Model.Errors != 5 || res.Services[0].Window.ModelP95Ms != 250 {
		t.Fatalf("want counts and separately aggregated latency, got %+v", res.Services)
	}
}

func TestAILatencyFailurePreservesErrorRateEvidence(t *testing.T) {
	for _, failedWindow := range []string{"before", "after"} {
		t.Run(failedWindow, func(t *testing.T) {
			read := func(window string, errs, p95 float64) AIResult {
				t.Helper()
				run := func(_ context.Context, _ string, p obsquery.Panel) ([]panelRow, []Statement, error) {
					if p.ID == AIPanelID {
						return []panelRow{
							{group: []string{"svc", genai.OpChat, ""}, values: []float64{100, errs}},
							{group: []string{"svc", genai.OpExecuteTool, "search"}, values: []float64{100, errs}},
						}, nil, nil
					}
					if window == failedWindow {
						return nil, nil, errors.New("latency query failed")
					}
					return []panelRow{{group: []string{"svc"}, values: []float64{p95}}}, nil, nil
				}
				res, err := aiCalls(context.Background(), AIRequest{}, run)
				if err != nil || len(res.Services) != 1 || res.Services[0].Window.All().Calls != 200 {
					t.Fatalf("counts lost: %+v, %v", res, err)
				}
				if window == failedWindow && res.Services[0].Window.ModelLatencyUnavailable != "latency query failed" {
					t.Fatalf("missing latency uncertainty: %+v", res.Services)
				}
				return res
			}
			before, after := read("before", 0, 100), read("after", 30, 500)
			r := releasehealth.WithAI(releasehealth.Report{}, JoinAIHealth(before.Services, after.Services, ""), nil)
			for _, code := range []string{release.HealthAIErrorRate, release.HealthAIToolErrors} {
				if !slices.ContainsFunc(r.Findings, func(f releasehealth.Finding) bool { return f.Code == code }) {
					t.Fatalf("missing %s: %+v", code, r)
				}
			}
			if slices.ContainsFunc(r.Findings, func(f releasehealth.Finding) bool { return f.Code == release.HealthAILatency }) {
				t.Fatalf("evaluated unavailable latency: %+v", r)
			}
			if !strings.Contains(strings.Join(r.NotEvaluated, "\n"), failedWindow+"-window model latency unavailable: latency query failed") {
				t.Fatalf("missing uncertainty note: %+v", r.NotEvaluated)
			}
		})
	}
}

func TestAIModelLatencyCombinesOperations(t *testing.T) {
	p := aiModelLatencyPanel("release-1")
	if !slices.Equal(p.GroupBy, []string{"service.name"}) {
		t.Fatalf("model latency must aggregate all operations per service, got groups %v", p.GroupBy)
	}
	if len(p.Series) != 1 || p.Series[0].Agg != "quantile" || p.Series[0].Quantile != 0.95 || p.Series[0].Field != "span.duration" {
		t.Fatalf("want model span duration p95, got %+v", p.Series)
	}
	if len(p.Where) != 2 || p.Where[0].Field != "span.attr."+genai.AttrOperationName || p.Where[0].Op != "in" || !slices.Equal(p.Where[0].Values, aiModelOps) {
		t.Fatalf("want every model operation and no tool calls, got %+v", p.Where)
	}
	if p.Where[1].Field != opsVersionField || p.Where[1].Value != "release-1" {
		t.Fatalf("release version filter lost: %+v", p.Where)
	}
	if len(aiModelLatencyPanel("").Where) != 1 {
		t.Fatal("unversioned model latency must not filter by release")
	}
}
