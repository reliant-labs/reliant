package wfcel

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// prRunNodes is the shape a real control-plane pr run hands its reviewer call:
// a start node whose output holds the pinned sibling trees beside large text
// (a diff, a PR body), and a reviewer node's verdicts.
func prRunNodes() map[string]interface{} {
	return map[string]interface{}{
		"s": map[string]interface{}{
			"stdout": strings.Repeat("diff --git a/x b/x\n+line\n", 20_000),
			"r": map[string]interface{}{
				"trees": []interface{}{
					map[string]interface{}{"repo": "forge", "sha": "0b29fb6eba25", "path": "/work/forge"},
				},
				"body":  strings.Repeat("PR body text. ", 10_000),
				"files": []interface{}{"a.go", "b.go", "c.go"},
			},
		},
		"reviewer": map[string]interface{}{
			"first": map[string]interface{}{"verdict": "pass", "findings": []interface{}{}},
		},
	}
}

// TestEncoderFunctionsAreChargedBySize is the regression test for the
// cel.dev/cel-go v0.33 move (#3852): ext.Encoders charges json.encode
// math.MaxUint64 per call, so every json.encode under MaxEvalCost failed with
// "actual cost limit exceeded", however small its value. This is pr.yaml's
// reviewer-args expression and its verdict-encoding one.
func TestEncoderFunctionsAreChargedBySize(t *testing.T) {
	ctx := &EdgeEvalContext{Nodes: prRunNodes(), Inputs: map[string]interface{}{}}
	tests := []struct {
		expr string
		want string
		// asJSON compares by value: json.encode keeps a Go map's key order.
		asJSON bool
	}{
		{`json.encode([{'a': 1}])`, `[{"a":1}]`, false},
		{`json.encode(nodes.s.r.?trees.orValue([]))`, `[{"path":"/work/forge","repo":"forge","sha":"0b29fb6eba25"}]`, true},
		{`json.encode(nodes.?missing.?trees.orValue([]))`, `[]`, false},
		{`json.decode(string(base64.decode(base64.encode(bytes(json.encode(nodes.?reviewer.?first.orValue({}))))))).?verdict.orValue('')`, `pass`, false},
		{`json.parse('{"a":[1,2]}').?a.orValue([]).size()`, `2`, false},
		{`yaml.parse('a: [1, 2]').?a.orValue([]).size()`, `2`, false},
		{`yaml.encode({'a': 1}).trim()`, `a: 1`, false},
		// A large encode is charged by its length (~640 KB here, ~40,000 units), well inside the limit.
		{`size(json.encode(nodes.s))`, ``, false},
	}
	for _, tc := range tests {
		t.Run(tc.expr, func(t *testing.T) {
			got, err := EvaluateValue(tc.expr, ctx)
			if err != nil {
				t.Fatalf("%s: %v", tc.expr, err)
			}
			if tc.asJSON {
				var g, w interface{}
				if err := json.Unmarshal([]byte(fmt.Sprint(got)), &g); err != nil {
					t.Fatalf("%s: result %v is not JSON: %v", tc.expr, got, err)
				}
				_ = json.Unmarshal([]byte(tc.want), &w)
				if !reflect.DeepEqual(g, w) {
					t.Fatalf("%s\n got: %v\nwant: %s", tc.expr, got, tc.want)
				}
			} else if tc.want != "" && strings.TrimSpace(fmt.Sprint(got)) != tc.want {
				t.Fatalf("%s\n got: %v\nwant: %s", tc.expr, got, tc.want)
			}
		})
	}
}

// TestEncoderCostStillBoundsRunaways keeps the limit meaningful: encoding a
// large value over and over is charged for every byte written, and stops.
func TestEncoderCostStillBoundsRunaways(t *testing.T) {
	ctx := &EdgeEvalContext{Nodes: prRunNodes(), Inputs: map[string]interface{}{}}
	// ~640 KB per encode is ~40,000 units; 1,000 of them is ~40M, past MaxEvalCost.
	_, err := EvaluateValue(`lists.range(1000).map(i, size(json.encode(nodes.s))).size()`, ctx)
	if err == nil || !strings.Contains(err.Error(), "cost limit exceeded") {
		t.Fatalf("expected the cost limit to stop repeated large encodes, got %v", err)
	}
}
