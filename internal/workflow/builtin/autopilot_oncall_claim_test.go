package builtin_test

import (
	"fmt"
	"strings"
	"testing"

	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	wfscenario "github.com/reliant-labs/reliant/internal/workflow/scenario"
	"github.com/reliant-labs/reliant/internal/workflow/scenario/runner"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOnCallClaimCapacityScenarios(t *testing.T) {
	for _, private := range []bool{false, true} {
		t.Run(fmt.Sprintf("nineteen_private_%t_then_public", private), func(t *testing.T) {
			wf, err := parseBuiltin("autopilot-oncall.yaml")
			require.NoError(t, err)
			sc := &wfscenario.Scenario{Name: t.Name(), Expect: &wfscenario.Expectation{}, Inputs: map[string]any{
				"default_repo": "acme/public", "service_repos": map[string]any{"private": "acme/private"}, "max_investigations": 1,
			}}
			event := func(node string, output map[string]any) {
				sc.Events = append(sc.Events, wfscenario.SimulatedEvent{Node: node, Output: output})
			}
			// Pin repository visibility, not the claims or classification under test.
			// Different replies to concurrent reads cannot be matched by repository.
			sc.Events = append(sc.Events, wfscenario.SimulatedEvent{Node: "visibility", BlackBox: true, Output: map[string]any{"_results": map[string]any{
				"acme/public":  map[string]any{"status": "public"},
				"acme/private": map[string]any{"status": "private"},
			}}})
			alerts := []any{}
			verdicts := []string{}
			for i := 0; i < 20; i++ {
				fp := fmt.Sprintf("%016x", i+1)
				labels := map[string]any{"alertname": "WorkerDown"}
				action := "new"
				if private && i < 19 {
					labels["app"] = "private"
					action = "occurrence"
					event("classify.search", map[string]any{"is_error": false, "data": map[string]any{"items": []any{map[string]any{"number": 1}}}})
					event("classify.comment", map[string]any{"is_error": false})
				} else {
					event("classify.claim", map[string]any{"is_error": false, "data": map[string]any{"created": true}})
				}
				alerts = append(alerts, map[string]any{"fingerprint": fp, "labels": labels})
				verdicts = append(verdicts, fp+"="+action)
			}
			sc.Inputs["alerts"] = alerts
			event("file.dir", map[string]any{"exit_code": 0, "stdout": "/r/x"})
			sc.Events = append(sc.Events, wfscenario.SimulatedEvent{Node: "file.agent", BlackBox: true, Output: map[string]any{"completed": true, "response": map[string]any{"severity": "high", "summary": "investigated", "evidence": "src/worker.go:1", "suspected_cause": "c", "proposed_fix": "f", "confidence": "medium"}}})
			if private {
				event("results", map[string]any{"is_error": false, "data": map[string]any{"created": true}})
			}
			sc.Expect.Outcome = wfscenario.OutcomeCompleted
			sc.Expect.Completed = []string{"file.agent", "file.kept_report", "summary"}
			sc.Expect.NodeOutputs = map[string]map[string]any{"verdicts": {"summary": strings.Join(verdicts, ",")}}
			if !private {
				sc.Expect.Skipped = []string{"results"}
			}
			res := runner.NewRunner(wf).Run(sc)
			require.Equal(t, wfscenario.StatusPassed, res.Status, "%+v", res.Mismatches)
		})
	}
}

func TestOnCallClaimScope(t *testing.T) {
	doc := loadWorkflowYAML(t, "autopilot-oncall.yaml")
	plan := mapAt(t, nodeByID(t, doc, "plan"), "outputs")["alerts"].(string)
	classify := nodeByID(t, doc, "classify")
	claim := nodeByID(t, mapAt(t, classify, "inline"), "claim")
	key := mapAt(t, claim, "params")["dedupe_key"].(string)
	render := func(activation, org, repo, project, env string) string {
		t.Helper()
		ctx := &wfcel.EdgeEvalContext{Inputs: map[string]any{
			wfcel.TriggerInputKey: map[string]any{"trigger_id": activation, "payload": map[string]any{"data": map[string]any{"org_id": org}}},
			"default_repo":        repo, "service_repos": map[string]any{},
			"alerts": []any{map[string]any{"fingerprint": "123456abcdef", "labels": map[string]any{"project": project, "reliant_env_id": env}}},
		}}
		v, err := wfcel.EvaluateTemplate(plan, ctx)
		require.NoError(t, err)
		ctx.Iter = &model.IterContext{Item: v.([]any)[0]}
		v, err = wfcel.EvaluateTemplate(key, ctx)
		require.NoError(t, err)
		require.LessOrEqual(t, len(v.(string)), 200)
		return v.(string)
	}
	base := render("activation-a", "org-a", "acme/app", "shop", "prod")
	assert.Equal(t, base, render("activation-a", "org-a", "acme/app", "shop", "prod"))
	for _, scope := range [][5]string{
		{"activation-b", "org-a", "acme/app", "shop", "prod"},
		{"activation-a", "org-b", "acme/app", "shop", "prod"},
		{"activation-a", "org-a", "acme/other", "shop", "prod"},
		{"activation-a", "org-a", "acme/app", "other", "prod"},
		{"activation-a", "org-a", "acme/app", "shop", "staging"},
	} {
		assert.NotEqual(t, base, render(scope[0], scope[1], scope[2], scope[3], scope[4]))
	}
}
