package testhost

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// Execute the workflow's scripts rather than a copy of the ratchet logic. Read
// the workflow in Go so the test cache tracks the input to the child process.
func TestLedgerSkipRatchet(t *testing.T) {
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("ledger regression test requires %s: %v", tool, err)
		}
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "e2e-suite.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Env   map[string]string `yaml:"env"`
			Steps []struct {
				Name string `yaml:"name"`
				Run  string `yaml:"run"`
				If   string `yaml:"if"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &workflow); err != nil {
		t.Fatal(err)
	}
	ledger := workflow.Jobs["ledger"]
	var aggregate, failShard, failCondition string
	for _, step := range ledger.Steps {
		switch step.Name {
		case "Aggregate — what ran, and what did not":
			aggregate = step.Run
		case "Fail if any shard failed":
			failShard, failCondition = step.Run, step.If
		}
	}
	if aggregate == "" || failShard == "" {
		t.Fatal("ledger aggregate or failed-shard step missing")
	}
	if failCondition != "needs.suite.result != 'success'" {
		t.Fatalf("failed-shard guard = %q, want non-success enforcement", failCondition)
	}
	if ledger.Env["FORGE_E2E_MAX_SKIPS"] != "0" || ledger.Env["HOST_NETWORK_NOTE"] != NetworkFailureNote {
		t.Fatalf("unexpected ledger ratchet environment: %v", ledger.Env)
	}

	for _, tc := range []struct {
		name       string
		reasons    []string
		expected   int
		shardFails bool
		wantFail   bool
		output     string
		summary    []string
	}{
		{
			name: "host network only", reasons: []string{"registry unavailable: " + NetworkFailureNote}, expected: 1,
			output:  "skipped=1 host_network=1 ratcheted=0 ceiling=0",
			summary: []string{"| **skipped — did NOT run** | **1** |", "| of which: host network failure (outside the ratchet) | 1 |"},
		},
		{
			name: "ordinary skip", reasons: []string{"missing optional tool"}, expected: 1, wantFail: true,
			output:  "skipped=1 host_network=0 ratcheted=1 ceiling=0",
			summary: []string{"**FAILED the skip ratchet:** 1 skipped (plus 0 host network skips), ceiling 0."},
		},
		{
			name: "mixed skips", reasons: []string{"registry unavailable: " + NetworkFailureNote, "missing optional tool"}, expected: 2, wantFail: true,
			output:  "skipped=2 host_network=1 ratcheted=1 ceiling=0",
			summary: []string{"| **skipped — did NOT run** | **2** |", "| of which: host network failure (outside the ratchet) | 1 |", "**FAILED the skip ratchet:** 1 skipped (plus 1 host network skips), ceiling 0."},
		},
		{
			name: "missing shard", reasons: []string{"registry unavailable: " + NetworkFailureNote}, expected: 2, wantFail: true,
			output: "expected 2 shard results, found 1", summary: []string{"**INCOMPLETE:** 1 of 2 shards reported."},
		},
		{
			name: "failed shard despite exempt skip", reasons: []string{"registry unavailable: " + NetworkFailureNote}, expected: 1, shardFails: true, wantFail: true,
			output:  "at least one e2e shard did not succeed (result: failure)",
			summary: []string{"| total reported / selected | 1 / 1 |"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(path, content string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, path), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			names := make([]string, len(tc.reasons))
			for i := range names {
				names[i] = fmt.Sprintf("TestE2ELedger%d", i)
			}
			for i, reason := range tc.reasons {
				shard := fmt.Sprintf("shards/e2e-shard-%d", i)
				if err := os.MkdirAll(filepath.Join(dir, shard), 0o700); err != nil {
					t.Fatal(err)
				}
				write(shard+"/all-tests.txt", strings.Join(names, "\n")+"\n")
				write(shard+"/shard-tests.txt", names[i]+"\n")
				var events strings.Builder
				encoder := json.NewEncoder(&events)
				for _, event := range []map[string]string{
					{"Action": "output", "Test": names[i], "Output": reason + "\n"},
					{"Action": "skip", "Test": names[i]},
				} {
					if err := encoder.Encode(event); err != nil {
						t.Fatal(err)
					}
				}
				write(fmt.Sprintf("%s/e2e-shard-%d.json", shard, i), events.String())
			}
			write("summary.md", "")
			run := func(script string) (string, error) {
				t.Helper()
				cmd := exec.Command("bash", "-c", script)
				cmd.Dir = dir
				cmd.Env = append(os.Environ(),
					"FORGE_E2E_MAX_SKIPS="+ledger.Env["FORGE_E2E_MAX_SKIPS"],
					"HOST_NETWORK_NOTE="+ledger.Env["HOST_NETWORK_NOTE"],
					fmt.Sprintf("EXPECTED_SHARDS=%d", tc.expected),
					"GITHUB_STEP_SUMMARY="+filepath.Join(dir, "summary.md"))
				out, err := cmd.CombinedOutput()
				return string(out), err
			}
			output, runErr := run(strings.ReplaceAll(aggregate, "${{ github.run_id }}", "123"))
			if tc.shardFails {
				if runErr != nil {
					t.Fatalf("aggregate should pass before failed-shard enforcement: %v\n%s", runErr, output)
				}
				var failedOutput string
				failedOutput, runErr = run(strings.ReplaceAll(failShard, "${{ needs.suite.result }}", "failure"))
				output += failedOutput
			}
			if (runErr != nil) != tc.wantFail {
				t.Fatalf("ledger error = %v, want failure %t\n%s", runErr, tc.wantFail, output)
			}
			if !strings.Contains(output, tc.output) {
				t.Errorf("ledger output missing %q:\n%s", tc.output, output)
			}
			summary, err := os.ReadFile(filepath.Join(dir, "summary.md"))
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range tc.summary {
				if !strings.Contains(string(summary), want) {
					t.Errorf("summary missing %q:\n%s", want, summary)
				}
			}
		})
	}
}
