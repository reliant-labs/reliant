// Copyright (c) 2025 Reliant Labs
package validation

import (
	"strings"
	"testing"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

func credentialFindings(errs []*Error) []*Error {
	var out []*Error
	for _, e := range errs {
		if e.Category == CategoryCredentials {
			out = append(out, e)
		}
	}
	return out
}

func runNodeWithCredentials(value string) *reliantv1.Workflow {
	return &reliantv1.Workflow{
		Name:  "creds",
		Entry: []string{"build"},
		Nodes: []*reliantv1.Node{{
			Id:   "build",
			Type: "run",
			Args: &reliantv1.Node_Run{Run: &reliantv1.RunArgs{
				Command:     &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "make"}},
				Credentials: value,
			}},
		}},
	}
}

// A credentials: value the daemon refuses can never run, so an author is told
// at validate time (an error); a workflow already saved with one still starts
// (a warning), failing only the step, as before.
func TestCredentialsTypoIsAnAuthoringError(t *testing.T) {
	wf := runNodeWithCredentials("nope")
	authoring := credentialFindings(StaticAnalysisWithOptions(wf, &ValidationOptions{Authoring: true}).Errors())
	if len(authoring) != 1 || !strings.Contains(authoring[0].Message, `"nope"`) {
		t.Fatalf("authoring: want one credentials error naming the value, got %+v", authoring)
	}

	running := StaticAnalysisWithOptions(wf, &ValidationOptions{})
	if errs := credentialFindings(running.Errors()); len(errs) != 0 {
		t.Fatalf("a run must still start: %+v", errs)
	}
	if warns := credentialFindings(running.Warnings()); len(warns) != 1 {
		t.Fatalf("want one credentials warning at run time, got %+v", warns)
	}
}

func TestCredentialsAcceptedValuesAndExpressions(t *testing.T) {
	for _, v := range []string{"none", "inherit", "NONE", "{{ inputs.creds }}"} {
		res := StaticAnalysisWithOptions(runNodeWithCredentials(v), &ValidationOptions{Authoring: true})
		if errs := credentialFindings(res.Errors()); len(errs) != 0 {
			t.Errorf("%q: %+v", v, errs)
		}
	}
}

func TestShellCredentialsBindingTypoIsReported(t *testing.T) {
	wf := workflowWithToolBindings(t, map[string]map[string]any{"shell": {"credentials": "nope"}})
	errs := credentialFindings(StaticAnalysisWithOptions(wf, &ValidationOptions{Authoring: true}).Errors())
	if len(errs) != 1 {
		t.Fatalf("want one credentials error on the shell binding, got %+v", errs)
	}
	ok := workflowWithToolBindings(t, map[string]map[string]any{"shell": {"credentials": "none"}})
	if errs := credentialFindings(StaticAnalysisWithOptions(ok, &ValidationOptions{Authoring: true}).Errors()); len(errs) != 0 {
		t.Fatalf("credentials: none is valid: %+v", errs)
	}
}

func TestShellNetworkBindingTypoIsReported(t *testing.T) {
	for value, want := range map[string]int{"off": 1, "none": 0, "{{ inputs.net }}": 0} {
		wf := workflowWithToolBindings(t, map[string]map[string]any{"shell": {"network": value}})
		errs := credentialFindings(StaticAnalysisWithOptions(wf, &ValidationOptions{Authoring: true}).Errors())
		if len(errs) != want {
			t.Errorf("%q: %+v", value, errs)
		}
	}
}

// A run node's network is checked as its credentials are, and none goes only
// with credentials: none: the daemon refuses it otherwise.
func TestRunNetworkValues(t *testing.T) {
	for _, tc := range []struct {
		credentials, network string
		findings             int
	}{
		{"none", "none", 0}, {"none", "inherit", 0}, {"", "inherit", 0}, {"none", "{{ inputs.net }}", 0},
		{"none", "off", 1}, {"", "none", 1}, {"inherit", "none", 1}, {"{{ inputs.creds }}", "none", 0},
	} {
		wf := runNodeWithCredentials(tc.credentials)
		wf.Nodes[0].GetRun().Network = &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: tc.network}}
		got := credentialFindings(StaticAnalysisWithOptions(wf, &ValidationOptions{Authoring: true}).Errors())
		if len(got) != tc.findings {
			t.Errorf("credentials %q, network %q: want %d findings, got %+v", tc.credentials, tc.network, tc.findings, got)
		}
	}
}

// A run node's files is checked as its network is, and readable needs own.
func TestRunFilesValues(t *testing.T) {
	for _, tc := range []struct {
		credentials, files string
		readable           []string
		findings           int
	}{
		{"none", "own", nil, 0}, {"none", "own", []string{"/data"}, 0}, {"none", "inherit", nil, 0}, {"", "", nil, 0},
		{"none", "{{ inputs.files }}", []string{"/data"}, 0}, {"{{ inputs.creds }}", "own", nil, 0},
		{"none", "mine", nil, 1}, {"", "own", nil, 1}, {"none", "", []string{"/data"}, 1},
	} {
		wf := runNodeWithCredentials(tc.credentials)
		run := wf.Nodes[0].GetRun()
		run.Files, run.Readable = &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: tc.files}}, tc.readable
		got := credentialFindings(StaticAnalysisWithOptions(wf, &ValidationOptions{Authoring: true}).Errors())
		if len(got) != tc.findings {
			t.Errorf("%+v: got %+v", tc, got)
		}
	}
	for value, want := range map[string]int{"mine": 1, "own": 0, "{{ inputs.files }}": 0} {
		wf := workflowWithToolBindings(t, map[string]map[string]any{"shell": {"files": value}})
		if errs := credentialFindings(StaticAnalysisWithOptions(wf, &ValidationOptions{Authoring: true}).Errors()); len(errs) != want {
			t.Errorf("shell binding %q: %+v", value, errs)
		}
	}
}
