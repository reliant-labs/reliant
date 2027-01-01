// Copyright (c) 2026 Reliant Labs
package builtin_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	wfscenario "github.com/reliant-labs/reliant/internal/workflow/scenario"
	"github.com/reliant-labs/reliant/internal/workflow/scenario/runner"
)

// Autopilot's agents read production telemetry, and what they write goes to
// GitHub. These run the workflows' scenarios and read what each step was sent:
// the request itself, not a value on the way to it.

// personalValues are what the scenarios' telemetry and agents carry.
var personalValues = []string{
	"jane.doe@example.com", "jane.doe", "+1 415 555 0123", "555 0123",
	"Zq7xW2pLr9TtK4vB8nYd3HsJ6mQcF5gA1uEe", "203.0.113.7", "k-1\"",
}

var base64Arg = regexp.MustCompile(`printf '%s' '([A-Za-z0-9+/=]+)'`)

// sentByStep runs a scenario and returns, per node path, what the step was
// sent: an action's or activity's evaluated input, a run step's command (with
// its base64 arguments decoded).
func sentByStep(t *testing.T, workflow, scenario string, change func(*wfscenario.Scenario)) map[string][]string {
	t.Helper()
	wf, err := parseBuiltin(workflow + ".yaml")
	require.NoError(t, err)
	scenarios, err := loadScenariosForWorkflow(t, builtinLayout(t), workflow)
	require.NoError(t, err)
	for _, sc := range scenarios {
		if sc.Name != scenario {
			continue
		}
		if change != nil {
			change(sc)
		}
		var mu sync.Mutex
		sent := map[string][]string{}
		add := func(path, text string) {
			mu.Lock()
			defer mu.Unlock()
			sent[path] = append(sent[path], text)
		}
		res := runner.New(wf, runner.Options{
			OnRunStep: func(path, command string) {
				for _, m := range base64Arg.FindAllStringSubmatch(command, -1) {
					decoded, err := base64.StdEncoding.DecodeString(m[1])
					assert.NoError(t, err)
					command += "\n" + string(decoded)
				}
				add(path, command)
			},
			OnNodeActivity: func(path, _ string, in types.ActivityInput) {
				raw, err := json.Marshal(in)
				assert.NoError(t, err)
				var doc struct{ Node any }
				assert.NoError(t, json.Unmarshal(raw, &doc))
				// Decoded and joined: JSON would escape what is looked for.
				var text []string
				var walk func(any)
				walk = func(v any) {
					switch v := v.(type) {
					case string:
						text = append(text, v)
					case []any:
						for _, item := range v {
							walk(item)
						}
					case map[string]any:
						for _, item := range v {
							walk(item)
						}
					}
				}
				walk(doc.Node)
				add(path, strings.Join(text, "\n"))
			},
		}).Run(sc)
		require.Equal(t, wfscenario.StatusPassed, res.Status, "%v %v", res.Mismatches, res.Execution.Error)
		return sent
	}
	t.Fatalf("no scenario %s/%s", workflow, scenario)
	return nil
}

func requireNoPersonalData(t *testing.T, sent map[string][]string, path string, want ...string) {
	t.Helper()
	require.NotEmpty(t, sent[path], "%s was sent nothing", path)
	for _, text := range sent[path] {
		for _, v := range personalValues {
			assert.NotContains(t, text, v, "%s was sent personal data", path)
		}
	}
	all := strings.Join(sent[path], "\n")
	for _, w := range want {
		assert.Contains(t, all, w, "%s", path)
	}
}

const (
	reportIssueKey = "0b0c6d7e1f2a4b3c8d9e0f1a2b3c4d5e"
	reportCommit   = "da39a3ee5e6b4b0d3255bfef95601890afd80709"
	reportTrace    = "4bf92f3577b34da6a3ce929d0e0e4736"
)

func TestInvestigateIssue_PersonalDataReachesNoRequest(t *testing.T) {
	t.Parallel()
	for scenario, github := range map[string]string{
		"personal_data_in_the_findings_is_not_filed":     "filed",
		"personal_data_in_the_findings_is_not_commented": "posted",
	} {
		sent := sentByStep(t, "autopilot-investigate-issue", scenario, nil)
		requireNoPersonalData(t, sent, github,
			"Issue key: "+reportIssueKey, reportCommit, reportTrace, "src/users.go:42", "2026-10-14T20:00:00Z", "p95 1204 ms", "v1.4.0",
			"no user [email]", "[phone]", "token=[credential]", "client [ip]")
		requireNoPersonalData(t, sent, "search", reportIssueKey)
		requireNoPersonalData(t, sent, "platform_comment", "Autopilot investigated this issue: lookup fails: no user [email]")
	}

	// The approval's title and the issue worker's brief are templates over the
	// same redacted report.
	doc := loadWorkflowYAML(t, "autopilot-investigate-issue.yaml")
	assert.Contains(t, mapAt(t, nodeByID(t, doc, "approve"), "args")["title"], "nodes.report.r.summary")
	assert.Equal(t, "{{ nodes.report.body }}{{ nodes.links_section.text }}", mapAt(t, nodeByID(t, doc, "fix"), "args")["approved_investigation"])
}

func TestOnCall_PersonalDataReachesNoRequest(t *testing.T) {
	t.Parallel()
	const scenario = "personal_data_in_an_alert_and_its_triage_is_not_filed"
	sent := sentByStep(t, "autopilot-oncall", scenario, nil)
	keys := []string{"Alert fingerprint: 7d3c9a1b2e4f6a8c", "Issue key: " + reportIssueKey, "[email]", "[phone]", "[credential]", reportTrace, "2026-10-14T20:00:00Z"}
	requireNoPersonalData(t, sent, "file.created", append(keys, "[alert] LoginFailures: no user [email] ([phone])", "[error] api: no user [email], call [phone]")...)
	requireNoPersonalData(t, sent, "file.publish", append(keys, reportCommit, "src/users.go:42", "[error] lookup fails: no user [email]")...)
	requireNoPersonalData(t, sent, "classify.search", "7d3c9a1b2e4f6a8c", reportIssueKey)

	// A repeat comments on the issue, with the alert's name.
	sent = sentByStep(t, "autopilot-oncall", scenario, func(sc *wfscenario.Scenario) {
		for _, a := range sc.Inputs["alerts"].([]any) {
			labels := a.(map[string]any)["labels"].(map[string]any)
			if labels["alertname"] == "LoginFailures" {
				labels["alertname"] = "Login of jane.doe@example.com"
			}
		}
		var events []wfscenario.SimulatedEvent
		for _, e := range sc.Events {
			if e.Node == "visibility.repo" {
				events = append(events, e)
			}
			if e.Node == "classify.search" {
				e.Output = map[string]any{"is_error": false, "data": map[string]any{"total_count": 1, "items": []any{map[string]any{"number": 9}}}}
				events = append(events, e, wfscenario.SimulatedEvent{Node: "classify.comment", Output: map[string]any{"is_error": false}})
			}
		}
		sc.Events = events
		sc.Expect = &wfscenario.Expectation{Outcome: wfscenario.OutcomeCompleted}
	})
	requireNoPersonalData(t, sent, "classify.comment", "`Login of [email]`")
}

// Every other step that writes to GitHub from text an agent or a failed step
// produced reads it from the node that redacts it.
func TestAutopilotWriters_ReadRedactedText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ file, node, output string }{
		{"autopilot-issue-worker.yaml", "pick", "result"},
		{"autopilot-issue-worker.yaml", "pick", "gate_tail"},
		{"autopilot-failure-note.yaml", "detail", "text"},
		{"autopilot-investigate-issue.yaml", "findings", "r"},
	} {
		outputs := mapAt(t, nodeByID(t, loadWorkflowYAML(t, tc.file), tc.node), "outputs")
		assert.Contains(t, outputs[tc.output], "redactPersonal(", "%s %s.%s", tc.file, tc.node, tc.output)
	}

	// No write step reads an agent's answer or a gate's output directly.
	direct := regexp.MustCompile(`nodes\.(?:agent|agent_retry)\.\??response|nodes\.gate(?:_retry)?\.\??stdout|failure\.error|inputs\.error\b[^!]*\}\}`)
	checked := 0
	for _, file := range []string{
		"autopilot-investigate-issue.yaml", "autopilot-oncall.yaml", "autopilot-issue-worker.yaml",
		"autopilot-review-responder.yaml", "autopilot-failure-note.yaml",
	} {
		var walk func(any)
		walk = func(v any) {
			switch v := v.(type) {
			case map[string]any:
				uses, _ := v["uses"].(string)
				if v["type"] == "git_publish" || strings.HasPrefix(uses, "github/") {
					raw, err := json.Marshal([]any{v["with"], v["args"]})
					require.NoError(t, err)
					assert.NotRegexp(t, direct, string(raw), "%s: %v", file, v["id"])
					checked++
				}
				for _, item := range v {
					walk(item)
				}
			case []any:
				for _, item := range v {
					walk(item)
				}
			}
		}
		walk(loadWorkflowYAML(t, file))
	}
	assert.Greater(t, checked, 15)
}

func TestIssueWorkerAndResponder_PersonalDataReachesNoRequest(t *testing.T) {
	t.Parallel()
	const leak = " for jane.doe@example.com, +1 415 555 0123, token=Zq7xW2pLr9TtK4vB8nYd3HsJ6mQcF5gA1uEe, commit " + reportCommit
	leakInto := func(node string, fields ...string) func(*wfscenario.Scenario) {
		return func(sc *wfscenario.Scenario) {
			found := false
			for _, e := range sc.Events {
				if e.Node != node {
					continue
				}
				found = true
				response := e.Output["response"].(map[string]any)
				for _, f := range fields {
					response[f] = "fix lookup" + leak
				}
				if replies, ok := response["replies"].([]any); ok {
					for _, r := range replies {
						r.(map[string]any)["reply"] = "Done" + leak
					}
				}
			}
			require.True(t, found, "the scenario has no event for %s", node)
		}
	}

	sent := sentByStep(t, "autopilot-issue-worker", "trusted_labeler_opens_pr",
		leakInto("agent", "summary", "pr_title", "pr_body", "commit_message", "test_note"))
	for _, step := range []string{"publish", "pr", "issue_comment_done"} {
		requireNoPersonalData(t, sent, step, "fix lookup for [email], [phone], token=[credential], commit "+reportCommit)
	}

	sent = sentByStep(t, "autopilot-review-responder", "happy_path_changed_and_pushed",
		leakInto("rounds.agent", "summary", "commit_message"))
	for _, step := range []string{"rounds.publish", "rounds.summary"} {
		requireNoPersonalData(t, sent, step, "fix lookup for [email], [phone], token=[credential], commit "+reportCommit)
	}
	requireNoPersonalData(t, sent, "rounds.thread_replies.reply", "Done for [email]")

	sent = sentByStep(t, "autopilot-failure-note", "first_failure_posts_one_note", func(sc *wfscenario.Scenario) {
		sc.Inputs["error"] = "step failed" + leak
		sc.Expect = nil
	})
	requireNoPersonalData(t, sent, "post", "step failed for [email], [phone], token=[credential], commit "+reportCommit)
}

// The shapes a reviewer found going out: a credential named by a flag or a
// cookie's key, and one in a list. The values are short words and hex, which
// only their names give away.
func TestAutopilot_NamedCredentialsReachNoRequest(t *testing.T) {
	t.Parallel()
	const leak = "ran login --password hunter2 --token 5f3a9c017be24d68 with session_cookie=abc123 and {\"api_key\": [\"k-1\", \"k-2\"]}"
	const clean = "ran login --password [credential] --token [credential] with session_cookie=[credential] and {\"api_key\": [\"[credential]\", \"[credential]\"]}"
	secrets := []string{"hunter2", "5f3a9c017be24d68", "abc123", "k-1", "k-2"}
	requireClean := func(sent map[string][]string, step string, want ...string) {
		t.Helper()
		requireNoPersonalData(t, sent, step, want...)
		for _, s := range secrets {
			assert.NotContains(t, strings.Join(sent[step], "\n"), s, step)
		}
	}

	sent := sentByStep(t, "autopilot-issue-worker", "trusted_labeler_opens_pr", func(sc *wfscenario.Scenario) {
		for _, e := range sc.Events {
			if e.Node == "agent" {
				response := e.Output["response"].(map[string]any)
				for _, f := range []string{"summary", "pr_title", "pr_body", "commit_message"} {
					response[f] = leak
				}
			}
		}
	})
	for _, step := range []string{"publish", "pr", "issue_comment_done"} {
		requireClean(sent, step, clean)
	}

	sent = sentByStep(t, "autopilot-oncall", "personal_data_in_an_alert_and_its_triage_is_not_filed", func(sc *wfscenario.Scenario) {
		for _, a := range sc.Inputs["alerts"].([]any) {
			a.(map[string]any)["annotations"].(map[string]any)["headers"] = map[string]any{
				"Authorization": []any{"k-1", "5f3a9c017be24d68"},
				"Set-Cookie":    []any{map[string]any{"sid": "abc123"}},
				"args":          []any{"login", "--password", "hunter2"},
			}
		}
	})
	for _, step := range []string{"file.created", "file.publish"} {
		requireClean(sent, step, `"Authorization":["[credential]","[credential]"]`, `"Set-Cookie":[{"sid":"[credential]"}]`, `["login","--password","[credential]"]`)
	}
}

func TestAutopilot_UnterminatedCredentialContainerReachesNoRequest(t *testing.T) {
	t.Parallel()
	const evidence = "Evidence: \"api_key\": [\n  \"k-1\",\n  \"k-2\""
	require.Less(t, len(evidence), 4096)
	for _, tc := range []struct{ workflow, scenario, node, field, step string }{
		{"autopilot-investigate-issue", "personal_data_in_the_findings_is_not_filed", "agent", "evidence", "filed"},
		{"autopilot-issue-worker", "gate_still_failing_after_retry_publishes_nothing", "gate_retry", "stdout", "issue_comment_failed"},
	} {
		t.Run(tc.workflow, func(t *testing.T) {
			sent := sentByStep(t, tc.workflow, tc.scenario, func(sc *wfscenario.Scenario) {
				found := false
				for _, e := range sc.Events {
					if e.Node == tc.node {
						found = true
						if tc.node == "agent" {
							e.Output["response"].(map[string]any)[tc.field] = evidence
						} else {
							e.Output[tc.field] = evidence
						}
					}
				}
				require.True(t, found)
				sc.Expect = &wfscenario.Expectation{Outcome: wfscenario.OutcomeCompleted}
			})
			require.NotEmpty(t, sent[tc.step])
			text := strings.Join(sent[tc.step], "\n")
			assert.Contains(t, text, "Evidence:")
			assert.Contains(t, text, "[credential]")
			for _, secret := range []string{"k-1", "k-2"} {
				assert.NotContains(t, text, secret)
			}
		})
	}
}

func TestAutopilot_CredentialValuesOverLinesReachNoRequest(t *testing.T) {
	t.Parallel()
	evidence := strings.Join([]string{
		"Evidence: password=\"correct\nhorse\"",
		"<password>\nbattery\n</password>",
		"credentials:\n  password: swordfish",
		"token=${TOKEN:-hunter2}",
		"The log ends at `token: [`, then nothing was written.",
		"The handler returned 500 to the caller.",
		"\"api_key\": [\"k-1, \"staple\"]",
	}, "\n\n")
	for _, tc := range []struct{ workflow, scenario, node, field, step string }{
		{"autopilot-investigate-issue", "personal_data_in_the_findings_is_not_filed", "agent", "evidence", "filed"},
		{"autopilot-issue-worker", "gate_still_failing_after_retry_publishes_nothing", "gate_retry", "stdout", "issue_comment_failed"},
	} {
		t.Run(tc.workflow, func(t *testing.T) {
			sent := sentByStep(t, tc.workflow, tc.scenario, func(sc *wfscenario.Scenario) {
				found := false
				for _, e := range sc.Events {
					if e.Node == tc.node {
						found = true
						if tc.node == "agent" {
							e.Output["response"].(map[string]any)[tc.field] = evidence
						} else {
							e.Output[tc.field] = evidence
						}
					}
				}
				require.True(t, found)
				sc.Expect = &wfscenario.Expectation{Outcome: wfscenario.OutcomeCompleted}
			})
			require.NotEmpty(t, sent[tc.step])
			text := strings.Join(sent[tc.step], "\n")
			assert.Contains(t, text, "then nothing was written.")
			assert.Contains(t, text, "[credential]")
			for _, secret := range []string{"correct", "horse", "battery", "swordfish", "hunter2", "k-1", "staple"} {
				assert.NotContains(t, text, secret)
			}
		})
	}
}

func TestAutopilot_OversizedCredentialContainerReachesNoRequest(t *testing.T) {
	t.Parallel()
	var container strings.Builder
	container.WriteString("{\"api_key\": [\n")
	var secrets []string
	for i := range 700 {
		secret := fmt.Sprintf("k-%d", i)
		secrets = append(secrets, secret)
		fmt.Fprintf(&container, "  %q,\n", secret)
	}
	container.WriteString("  \"last-secret\"\n]}\n")
	secrets = append(secrets, "last-secret")
	require.Greater(t, container.Len(), 4096)
	for _, tc := range []struct{ workflow, scenario, node, field, step string }{
		{"autopilot-investigate-issue", "personal_data_in_the_findings_is_not_filed", "agent", "evidence", "filed"},
		{"autopilot-issue-worker", "gate_still_failing_after_retry_publishes_nothing", "gate_retry", "stdout", "issue_comment_failed"},
	} {
		t.Run(tc.workflow, func(t *testing.T) {
			sent := sentByStep(t, tc.workflow, tc.scenario, func(sc *wfscenario.Scenario) {
				found := false
				for _, e := range sc.Events {
					if e.Node == tc.node {
						found = true
						if tc.node == "agent" {
							e.Output["response"].(map[string]any)[tc.field] = "Evidence: " + container.String()
						} else {
							e.Output[tc.field] = "Evidence: " + container.String()
						}
					}
				}
				require.True(t, found)
				sc.Expect = &wfscenario.Expectation{Outcome: wfscenario.OutcomeCompleted}
			})
			require.NotEmpty(t, sent[tc.step])
			text := strings.Join(sent[tc.step], "\n")
			assert.Contains(t, text, "Evidence:")
			assert.Contains(t, text, "[credential]")
			for _, secret := range secrets {
				assert.NotContains(t, text, secret)
			}
		})
	}
}

// A failed gate's output is published by its last 3000 characters. Redaction
// shortens text, so where the cut falls must not decide what is seen as a
// secret.
func TestGateOutput_IsRedactedBeforeItIsCut(t *testing.T) {
	t.Parallel()
	const secret = "swordfish-battery-staple"
	begin, end := "-----BEGIN "+"PRIVATE KEY-----\n", "-----END "+"PRIVATE KEY-----\n"
	body := strings.Repeat(strings.Repeat("Ab3+", 16)+"\n", 30)
	// 2000 characters that redact to a tenth of it.
	shrinks := strings.Repeat("token="+strings.Repeat("Ab3xZ", 38)+"\n", 10)
	const last = "--- FAIL: TestCheckout (0.01s)\nFAIL"

	for name, tc := range map[string]struct {
		gate    map[string]any
		secrets []string
		want    string
	}{
		"secret across the old cut": {
			gate:    map[string]any{"stdout": strings.Repeat("ok pkg\n", 200) + "password=\"" + strings.Repeat(secret+" ", 90) + "\"\n" + shrinks + last},
			secrets: []string{secret, "Ab3xZ"}, want: last,
		},
		"key across the old cut": {
			gate:    map[string]any{"stdout": "ok pkg\n" + begin + body + end + shrinks + strings.Repeat("ok pkg\n", 100) + last},
			secrets: []string{"Ab3+"}, want: last,
		},
		"key the machine cut": {
			gate: map[string]any{"truncated": true, "stdout": begin + "Ab3+\n\n... [900 lines truncated] ...\n\n" +
				body[10:] + end + last},
			secrets: []string{"Ab3+"}, want: last,
		},
		"line the machine cut": {
			gate:    map[string]any{"truncated": true, "stdout": "ok\n\n... [900 lines truncated] ...\n\n" + secret + "\n" + last},
			secrets: []string{secret}, want: last,
		},
		"output with no whole line": {
			gate:    map[string]any{"truncated": true, "stdout": "ok\n\n... [2 lines truncated] ...\n\n" + secret},
			secrets: []string{secret}, want: "too long to show here",
		},
		"the longest output a machine sends": {
			gate:    map[string]any{"stdout": strings.Repeat("🙂", 131072-len(secret)-len(last)-11) + "\npassword=" + secret + "\n" + last},
			secrets: []string{secret}, want: last,
		},
		"output over the limit": {
			gate:    map[string]any{"stdout": strings.Repeat("password="+secret+"\n", 6000)},
			secrets: []string{secret}, want: "too long to show here",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, w := range []struct{ workflow, scenario, gate, comment string }{
				{"autopilot-issue-worker", "gate_still_failing_after_retry_publishes_nothing", "gate_retry", "issue_comment_failed"},
				{"autopilot-review-responder", "gate_still_failing_blocks_and_pushes_nothing", "rounds.gate_retry", "rounds.summary"},
			} {
				sent := sentByStep(t, w.workflow, w.scenario, func(sc *wfscenario.Scenario) {
					for _, e := range sc.Events {
						if e.Node == w.gate {
							for k, v := range tc.gate {
								e.Output[k] = v
							}
						}
					}
				})
				comment := strings.Join(sent[w.comment], "\n")
				assert.Contains(t, comment, tc.want, w.workflow)
				for _, s := range tc.secrets {
					assert.NotContains(t, comment, s, w.workflow)
				}
				assert.Less(t, utf8.RuneCountInString(comment), 4000, w.workflow)
			}
		})
	}
}

// The filter matches shapes, so the agents are told as well.
func TestAutopilotAgents_AreToldNotToCopyPersonalData(t *testing.T) {
	t.Parallel()
	for _, prompt := range []string{
		mapAt(t, nodeByID(t, loadWorkflowYAML(t, "autopilot-investigate-issue.yaml"), "agent"), "args")["system_prompt"].(string),
		mapAt(t, oncallNode(t, "agent"), "args")["system_prompt"].(string),
	} {
		for _, want := range []string{"PERSONAL DATA", "a customer's email address", "Never copy personal data", "issue keys"} {
			assert.Contains(t, prompt, want)
		}
	}
}

// Runbook pages an agent wrote from telemetry reach the repository when a
// reviewed page is promoted. What the agent added is redacted; what the page
// already said, the team's contacts included, is not.
func TestRunbookWriters_RedactWhatTheAgentAdded(t *testing.T) {
	t.Parallel()
	eval := func(expr any, nodes map[string]any, item map[string]any) []any {
		t.Helper()
		v, err := wfcel.EvaluateTemplate(expr.(string), &wfcel.EdgeEvalContext{
			Nodes: nodes, Inputs: map[string]any{}, Iter: &model.IterContext{Item: item},
		})
		require.NoError(t, err)
		return v.([]any)
	}
	const base = "---\nname: api-notes\n---\nPage the team: oncall@acme.example, +1 415 555 0199."
	const added = "\n```telemetry\nno user jane.doe@example.com\n```\n"
	const addedClean = "\n```telemetry\nno user [email]\n```\n"

	ingest := mapAt(t, nodeByID(t, loadWorkflowYAML(t, "autopilot-runbook-ingest.yaml"), "ingest"), "inline")
	checked := mapAt(t, nodeByID(t, ingest, "draft"), "outputs")["checked"]
	got := eval(checked, map[string]any{
		"agent": map[string]any{"response": map[string]any{"learned": true, "revisions": []any{
			map[string]any{"name": "api-notes", "content": base + added, "why": "w"},
			map[string]any{"name": "new-notes", "content": "---\nname: new-notes\n---\nAsk jane.doe@example.com." + added, "why": "w"},
			map[string]any{"name": "api-notes", "content": base + strings.Repeat("\nline", 15000), "why": "w"},
		}}},
		"pages": map[string]any{"list": []any{map[string]any{"name": "api-notes", "store": "hosted", "content": base, "revision_id": "rev-1"}}},
		"facts": map[string]any{"quotes": []any{"no user jane.doe@example.com"}},
	}, map[string]any{"issue_id": reportIssueKey})
	require.Len(t, got, 3)
	assert.Equal(t, base+addedClean, got[0].(map[string]any)["content"])
	assert.Equal(t, "", got[0].(map[string]any)["problem"])
	assert.Equal(t, "---\nname: new-notes\n---\nAsk [email]."+addedClean, got[1].(map[string]any)["content"])

	// One too long to redact is refused, never written as it is.
	assert.Equal(t, "", got[2].(map[string]any)["content"])
	assert.Equal(t, "it is too long", got[2].(map[string]any)["problem"])

	// A key over several lines, added to a page or inside one of its blocks,
	// even one the page's telemetry limit cuts or whose header it already had.
	begin, end := "-----BEGIN "+"PRIVATE KEY-----", "-----END "+"PRIVATE KEY-----"
	key := begin + "\n" + strings.Repeat(strings.Repeat("Ab3+", 16)+"\n", 40) + "Zz==\n" + end
	for name, tc := range map[string]struct{ base, content, want string }{
		"added":                       {base, base + "\n" + key + "\nThen restart.", base + "\n[credential]\nThen restart."},
		"added in the middle":         {base, strings.Replace(base, "Page the", key+"\nPage the", 1), strings.Replace(base, "Page the", "[credential]\nPage the", 1)},
		"in a telemetry block":        {base, base + "\n```telemetry\n" + key + "\n```\n", base + "\n```telemetry\n[credential]\n```\n"},
		"after a header the page had": {base + "\n" + begin, base + "\n" + key, base + "\n[credential]"},
	} {
		got := eval(checked, map[string]any{
			"agent": map[string]any{"response": map[string]any{"learned": true, "revisions": []any{
				map[string]any{"name": "api-notes", "content": tc.content, "why": "w"},
			}}},
			"pages": map[string]any{"list": []any{map[string]any{"name": "api-notes", "store": "hosted", "content": tc.base, "revision_id": "rev-1"}}},
			"facts": map[string]any{"quotes": []any{}},
		}, map[string]any{"issue_id": reportIssueKey})
		require.Len(t, got, 1, name)
		assert.Equal(t, tc.want, got[0].(map[string]any)["content"], name)
		assert.Equal(t, "", got[0].(map[string]any)["problem"], name)
	}

	valid := mapAt(t, upkeepNode(t, "proposals"), "outputs")["valid"]
	got = eval(valid, map[string]any{
		"agent": map[string]any{"completed": true, "response": map[string]any{"proposals": []any{
			map[string]any{"name": "new-notes", "base_revision": "", "content": "Ask jane.doe@example.com.", "message": "from jane.doe@example.com"},
			// An edit keeps the page's contacts, and still holds no credential.
			map[string]any{"name": "field-notes/orders-db", "base_revision": "rev-13", "content": base + "\n" + key, "message": "m"},
		}}},
		"facts": map[string]any{"pages": upkeepPages()},
	}, nil)
	require.Len(t, got, 2)
	edited, err := base64.StdEncoding.DecodeString(got[1].(map[string]any)["content_b64"].(string))
	require.NoError(t, err)
	assert.Equal(t, base+"\n[credential]", string(edited))
	for field, want := range map[string]string{"content_b64": "Ask [email].", "message_b64": "Autopilot runbook upkeep: from [email]"} {
		decoded, err := base64.StdEncoding.DecodeString(got[0].(map[string]any)[field].(string))
		require.NoError(t, err)
		assert.Equal(t, want, string(decoded), field)
	}
}

// The on-call agent can read the issue this workflow filed, whose labels are
// already redacted, and quote it. What it writes after the quote is filed too.
func TestAutopilotOncall_TextAfterAQuotedRedactionIsFiled(t *testing.T) {
	t.Parallel()
	const scenario = "personal_data_in_an_alert_and_its_triage_is_not_filed"
	const logLine = "login failed: password=\"hunter2"
	filed := sentByStep(t, "autopilot-oncall", scenario, func(sc *wfscenario.Scenario) {
		sc.Inputs["alerts"].([]any)[0].(map[string]any)["annotations"].(map[string]any)["description"] = logLine
	})
	body := strings.Join(filed["file.created"], "\n")
	assert.NotContains(t, body, "hunter2")
	var quoted string
	for line := range strings.SplitSeq(body, "\n") {
		if strings.Contains(line, "login failed") {
			quoted = line
		}
	}
	require.Contains(t, quoted, `password=\"[credential]"`)
	// Close the cut-off credential at its JSON escape level before quoting
	// it: a mismatched quote must not exempt a continuing literal.
	quoted = strings.Replace(quoted, `password=\"[credential]"`, `password=\"[credential]\""`, 1)

	const after = "The handler returned 500 to the caller.\n\nThe worker \"restarted\" at src/users.go:42."
	sent := sentByStep(t, "autopilot-oncall", scenario, func(sc *wfscenario.Scenario) {
		for _, e := range sc.Events {
			if response, ok := e.Output["response"].(map[string]any); ok && e.Node == "file.agent" {
				response["evidence"] = "The issue says:\n" + quoted + "\nso the log had `login failed: password=\"[credential]`.\n" + after
			}
		}
	})
	text := strings.Join(sent["file.publish"], "\n")
	assert.Contains(t, text, after)
	assert.Contains(t, text, `password="[credential]`)
}
