package obsbackend

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/observe/genai"
	"github.com/reliant-labs/forge/pkg/obsquery"
)

func TestAIModelLatencyRejectsMalformedRowsAlongsideValidRows(t *testing.T) {
	for _, tc := range []struct {
		name string
		row  panelRow
	}{
		{"missing grouping label", panelRow{values: []float64{10}}},
		{"missing value", panelRow{group: []string{"svc"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(_ context.Context, _ string, p obsquery.Panel) ([]panelRow, []Statement, error) {
				if p.ID == AIPanelID {
					return []panelRow{
						{group: []string{"svc", genai.OpChat, ""}, values: []float64{1, 0, 10}},
					}, nil, nil
				}
				return []panelRow{
					{group: []string{"svc"}, values: []float64{10}},
					tc.row,
				}, nil, nil
			}
			res, err := aiCalls(context.Background(), AIRequest{}, run)
			var backendErr *Error
			if !errors.As(err, &backendErr) || backendErr.ExitCode() != ExitUndetermined || !strings.Contains(err.Error(), "ai model latency returned an invalid row shape") {
				t.Fatalf("want undetermined invalid-latency-row error, got %v", err)
			}
			if len(res.Services) != 0 {
				t.Fatalf("returned partial services: %v", res.Services)
			}
		})
	}
}

func TestAICallsRejectsUnexpectedOperations(t *testing.T) {
	for _, op := range []string{"", "invoke_agent", "unexpected"} {
		t.Run(op, func(t *testing.T) {
			run := func(_ context.Context, _ string, p obsquery.Panel) ([]panelRow, []Statement, error) {
				if p.ID == AIPanelID {
					return []panelRow{
						{group: []string{"svc", genai.OpChat, ""}, values: []float64{100, 0}},
						{group: []string{"svc", op, ""}, values: []float64{100, 100}},
					}, nil, nil
				}
				return nil, nil, nil
			}
			res, err := aiCalls(context.Background(), AIRequest{}, run)
			var backendErr *Error
			if !errors.As(err, &backendErr) || backendErr.ExitCode() != ExitUndetermined || !strings.Contains(err.Error(), "unexpected operation") {
				t.Fatalf("want undetermined unexpected-operation error, got %v", err)
			}
			if len(res.Services) != 0 {
				t.Fatalf("returned partial services: %v", res.Services)
			}
		})
	}
}

func TestAICallsRejectsMalformedRowsAlongsideValidRows(t *testing.T) {
	for _, tc := range []struct {
		name string
		row  panelRow
	}{
		{"missing grouping label", panelRow{group: []string{"svc", genai.OpChat}, values: []float64{1, 0, 10}}},
		{"missing value", panelRow{group: []string{"svc", genai.OpChat, ""}, values: []float64{1}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(_ context.Context, _ string, p obsquery.Panel) ([]panelRow, []Statement, error) {
				if p.ID == AIPanelID {
					return []panelRow{
						{group: []string{"svc", genai.OpExecuteTool, "search"}, values: []float64{1, 0, 10}},
						tc.row,
					}, nil, nil
				}
				return []panelRow{{group: []string{"svc"}, values: []float64{10}}}, nil, nil
			}
			res, err := aiCalls(context.Background(), AIRequest{}, run)
			var backendErr *Error
			if !errors.As(err, &backendErr) || backendErr.ExitCode() != ExitUndetermined || !strings.Contains(err.Error(), "invalid row shape") {
				t.Fatalf("want undetermined invalid-row error, got %v", err)
			}
			if len(res.Services) != 0 {
				t.Fatalf("returned partial services: %v", res.Services)
			}
		})
	}
}
