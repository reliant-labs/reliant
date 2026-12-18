package mleval

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestReferenceHarness runs testdata/harness/harness.py against a fake
// OpenAI-compatible endpoint and judges two models' results with Judge: the
// path slice 6 runs against CPU vLLM, minus the cluster.
func TestReferenceHarness(t *testing.T) {
	if testing.Short() {
		t.Skip("execs python3 on testdata files the test cache cannot see; runs in task test")
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	// answers maps a model to the completions it gives: "good" answers every
	// prompt right, "bad" gets the geography segment wrong.
	answers := map[string]func(prompt string) string{
		"good": func(p string) string { return " " + rightAnswer(t, p) + " and more" },
		"bad": func(p string) string {
			if strings.HasPrefix(p, "The capital") {
				return " a city"
			}
			return " " + rightAnswer(t, p)
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model, Prompt string
		}
		if r.URL.Path != "/v1/completions" || json.NewDecoder(r.Body).Decode(&req) != nil {
			http.Error(w, "bad request", 400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]string{{"text": answers[req.Model](req.Prompt)}}})
	}))
	defer srv.Close()

	run := func(model string) Results {
		cmd := exec.Command(py, "testdata/harness/harness.py")
		cmd.Env = append(os.Environ(), "FORGE_EVAL_ENDPOINT="+srv.URL+"/v1", "FORGE_EVAL_MODEL="+model,
			"FORGE_EVAL_SET_DIGEST=sha256:tiny", "FORGE_EVAL_SUITE=tiny", "FORGE_EVAL_MODEL_DIGEST=sha256:"+model)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("harness (%s): %v", model, err)
		}
		block, ok := ExtractResults(string(out))
		if !ok {
			t.Fatalf("harness printed no results block:\n%s", out)
		}
		r, err := ParseResults(strings.NewReader(block))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	good, bad := run("good"), run("bad")
	if len(good.Items) != 10 || good.Header.ModelDigest != "sha256:good" {
		t.Fatalf("good results = %+v", good)
	}
	suite := Suite{Name: "tiny", EvalSetDigest: "sha256:tiny", Confidence: 0.95,
		Metrics:  []Metric{{Name: "exact_match", HigherIsBetter: true}},
		Segments: []Segment{{Name: "geography", MinSamples: 5, Metrics: []SegmentMetric{{Name: "exact_match", HigherIsBetter: true}}}}}
	if r := Judge(suite, good, good); r.Verdict != Pass {
		t.Errorf("good vs good: %s (%s)", r.Verdict, r.Reason)
	}
	// Five geography items all flip: Δ = −1 with zero variance, regressed.
	if r := Judge(suite, bad, good); r.Verdict != Regressed {
		t.Errorf("bad vs good: %s (%s)", r.Verdict, r.Reason)
	}
}

func rightAnswer(t *testing.T, prompt string) string {
	raw, err := os.ReadFile("testdata/harness/dataset.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var it struct{ Prompt, Answer string }
		_ = json.Unmarshal([]byte(line), &it)
		if it.Prompt == prompt {
			return it.Answer
		}
	}
	return "?"
}
