// Copyright (c) 2026 Reliant Labs
package builtin_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	wfscenario "github.com/reliant-labs/reliant/internal/workflow/scenario"
)

// A production error report is filed only in a repository GitHub says is
// private or internal. For every other answer these read what each step was
// sent: no step that writes to GitHub runs, whatever its name, and the owner is
// told where the report is.

// githubSteps are the paths of a workflow's steps that reach GitHub: its
// actions, git_publish, and the pack's helper workflows that write there.
func githubSteps(t *testing.T, file string) []string {
	t.Helper()
	var steps []string
	var walk func(nodes any, prefix string)
	walk = func(nodes any, prefix string) {
		for _, raw := range nodes.([]any) {
			n := raw.(map[string]any)
			path := prefix + n["id"].(string)
			uses, _ := n["uses"].(string)
			ref, _ := n["ref"].(string)
			if strings.HasPrefix(uses, "github/") || n["type"] == "git_publish" ||
				strings.Contains(ref, "-labels") || strings.Contains(ref, "-lease-") || strings.HasSuffix(ref, "-issue-worker") {
				steps = append(steps, path)
			}
			if inline, ok := n["inline"].(map[string]any); ok {
				walk(inline["nodes"], path+".")
			}
		}
	}
	walk(loadWorkflowYAML(t, file)["nodes"], "")
	return steps
}

func TestAutopilotReports_StayOutOfRepositoriesThatAreNotPrivate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ workflow, scenario, read, notice string }{
		{"autopilot-investigate-issue", "_repository_keeps_the_report_private", "repo_info", "told"},
		{"autopilot-oncall", "_repository_keeps_the_alert_private", "visibility.repo", "results"},
	} {
		steps := githubSteps(t, tc.workflow+".yaml")
		require.Contains(t, steps, tc.read)
		require.Greater(t, len(steps), 4)
		for _, visibility := range []string{"public", "unknown", "unreadable"} {
			t.Run(tc.workflow+"/"+visibility, func(t *testing.T) {
				sent := sentByStep(t, tc.workflow, visibility+tc.scenario, nil)
				for _, step := range steps {
					if step != tc.read {
						assert.Empty(t, sent[step], "%s reached GitHub", step)
					}
				}
				require.NotEmpty(t, sent[tc.read])
				assert.NotContains(t, strings.Join(sent[tc.read], "\n"), "cart")
				require.Len(t, sent[tc.notice], 1, "the owner is told")
				assert.Contains(t, sent[tc.notice][0], "/workflows/runs/")
				assert.Contains(t, sent[tc.notice][0], "not filed on GitHub")
			})
		}
	}
}

// Nothing releases on-call's claim, so a run that dies after it is never
// followed by another that day. The claim's own text has to carry that: what
// fired, that no result has come, and what to do.
func TestOnCallPrivate_ClaimNamesTheAlertAndSaysNoResultFollowedYet(t *testing.T) {
	t.Parallel()
	const first = "public_repository_keeps_the_alert_private"
	sent := sentByStep(t, "autopilot-oncall", first, nil)
	require.Len(t, sent["classify.claim"], 1)
	claim := sent["classify.claim"][0]
	for _, want := range []string{"WorkerDown", "queue stuck on order import", "There is no result yet", "If no result is in the run after two hours", "Run investigation", "acme/shop is a public repository"} {
		assert.Contains(t, claim, want)
	}
	claimKey := regexp.MustCompile(`autopilot-oncall:[0-9a-f]{64}:1111111111111111:\d{4}-\d{2}-\d{2}\b`)
	assert.Regexp(t, claimKey, claim, "one claim per scoped alert and UTC day")
	assert.Contains(t, sent["results"][0], "the import holds the lock")
	assert.Contains(t, sent["results"][0], "autopilot-oncall-result:")

	// The next firing asks for the same claim and stops there.
	again := sentByStep(t, "autopilot-oncall", "public_repository_alert_again_is_not_investigated_twice", nil)
	key := func(text string) string {
		match := claimKey.FindString(text)
		require.NotEmpty(t, match)
		return match
	}
	assert.Equal(t, key(claim), key(again["classify.claim"][0]))
	assert.Empty(t, again["file.dir"])
	assert.Empty(t, again["results"])

	none := sentByStep(t, "autopilot-oncall", "public_repository_investigation_without_a_result_is_told", nil)
	assert.Contains(t, none["results"][0], "**no result**")
}

// An investigation that fails outright, or never starts, still ends with the
// second notice, which says there is no result.
func TestOnCallPrivate_FailedInvestigationIsTold(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*wfscenario.SimulatedEvent) bool{
		// An answer without its fields fails the write-up, and with it the alert's part of the run.
		"step failed": func(e *wfscenario.SimulatedEvent) bool {
			if e.Node == "file.agent" {
				e.Output = map[string]any{"completed": true, "response": map[string]any{"severity": "high"}}
			}
			return true
		},
		"no checkout": func(e *wfscenario.SimulatedEvent) bool {
			if e.Node == "file.dir" {
				e.Output = map[string]any{"exit_code": 3, "stdout": ""}
			}
			return e.Node != "file.agent"
		},
	} {
		t.Run(name, func(t *testing.T) {
			sent := sentByStep(t, "autopilot-oncall", "public_repository_keeps_the_alert_private", func(sc *wfscenario.Scenario) {
				var events []wfscenario.SimulatedEvent
				for _, e := range sc.Events {
					if change(&e) {
						events = append(events, e)
					}
				}
				sc.Events, sc.Expect = events, &wfscenario.Expectation{Completed: []string{"results", "summary"}}
			})
			require.Len(t, sent["results"], 1)
			assert.Contains(t, sent["results"][0], "**no result**")
			assert.Empty(t, sent["file.created"])
		})
	}
}
