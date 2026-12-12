package mlremediate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestDefaultPolicyIsValid(t *testing.T) {
	if err := DefaultPolicy(cluster).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestValidate(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*Policy)
		want string // "" valid
	}{
		{"act accepted", func(p *Policy) { p.Mode = ModeAct }, ""},
		{"off accepted", func(p *Policy) { p.Mode = ModeOff }, ""},
		{"after and approve carried", func(p *Policy) { p.Rules[0].After = "90s"; p.Rules[0].Approve = true }, ""},
		{"compound after", func(p *Policy) { p.Rules[0].After = "1h30m" }, ""},
		{"compound signal_max_age", func(p *Policy) { p.SignalMaxAge = "1m30s" }, ""},
		{"after with a fraction", func(p *Policy) { p.Rules[0].After = "1.5h" }, "after"},
		{"after in days", func(p *Policy) { p.Rules[0].After = "1d" }, "after"},
		{"integer max_cordoned", func(p *Policy) { p.MaxCordoned = "3" }, ""},
		{"namespace", func(p *Policy) { p.Namespaces = []string{"Research_1"} }, "RFC 1123"},
		{"schema", func(p *Policy) { p.Schema = "v0" }, `schema "v0"`},
		{"cluster", func(p *Policy) { p.Cluster = "" }, "cluster is empty"},
		{"mode", func(p *Policy) { p.Mode = "auto" }, `mode "auto"`},
		{"hang accepted", func(p *Policy) {
			p.Rules[0] = Rule{On: "hang", Do: []string{"dump", "restart_workers", "resume"}, After: "2m"}
		}, ""},
		{"straggler accepted", func(p *Policy) {
			p.Rules[0] = Rule{On: "straggler", Do: []string{"cordon_node", "replace", "resume"}, After: "15m"}
		}, ""},
		{"restart_workers on a node trigger", func(p *Policy) { p.Rules[0].Do = []string{"restart_workers"} }, `acts on a run trigger`},
		{"dump on a node trigger", func(p *Policy) { p.Rules[0].Do = []string{"dump"} }, `acts on a run trigger`},
		{"cordon on hang", func(p *Policy) { p.Rules[0] = Rule{On: "hang", Do: []string{"cordon_node"}} }, `a hang names a run`},
		{"replace on hang", func(p *Policy) { p.Rules[0] = Rule{On: "hang", Do: []string{"replace"}} }, `a hang names a run`},
		{"loss_spike rewinds", func(p *Policy) {
			p.Rules = append(p.Rules, Rule{On: TriggerLossSpike, Do: []string{DoRewind}, SkipData: true, Approve: true})
		}, ""},
		{"loss_spike only rewinds", func(p *Policy) { p.Rules[0].On = TriggerLossSpike }, `a loss spike's only action is ["rewind"]`},
		{"rewind only on loss_spike", func(p *Policy) { p.Rules[0].Do = []string{DoRewind} }, "only on = \"loss_spike\" rewinds"},
		{"skip_data only with rewind", func(p *Policy) { p.Rules[0].SkipData = true }, "skip_data is a rewind's"},
		{"rewind on hang", func(p *Policy) { p.Rules[0] = Rule{On: "hang", Do: []string{"rewind"}} }, "only on = \"loss_spike\" rewinds"},
		{"unknown on", func(p *Policy) { p.Rules[0].On = "fire" }, `"fire": want gpu_error, node_lost, hang, straggler or loss_spike`},
		{"unknown do", func(p *Policy) { p.Rules[0].Do = []string{"reboot"} }, `"reboot": want`},
		{"empty do", func(p *Policy) { p.Rules[0].Do = nil }, "has no do"},
		{"after", func(p *Policy) { p.Rules[0].After = "5 minutes" }, "after"},
		{"budget", func(p *Policy) { p.MaxActionsPerHour = -1 }, "negative"},
		{"max_cordoned", func(p *Policy) { p.MaxCordoned = "ten" }, "max_cordoned"},
		{"max_cordoned over 100", func(p *Policy) { p.MaxCordoned = "150%" }, "over 100%"},
		{"signal_max_age", func(p *Policy) { p.SignalMaxAge = "" }, "signal_max_age"},
		{"gpu condition", func(p *Policy) { p.GPUConditions = []string{"*"} }, "names no condition"},
		{"notify url", func(p *Policy) { p.Notify = []string{"https://hooks.slack.com/x"} }, "not a receiver name"},
		{"notify channel", func(p *Policy) { p.Notify = []string{"slack:#oncall"} }, "not a receiver name"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := DefaultPolicy(cluster)
			p.Notify = []string{"reliant-inapp"}
			c.mut(&p)
			err := p.Validate()
			switch {
			case c.want == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
				t.Fatalf("err = %v, want it to contain %q", err, c.want)
			}
		})
	}
}

// TestPolicyDocument pins the forge.dev/ml-remediation/v1 shape KCL renders:
// every key present, nil lists as [].
func TestPolicyDocument(t *testing.T) {
	b, err := json.Marshal(Policy{Schema: Schema, Cluster: "c", Mode: ModeRecommend, Rules: []Rule{{On: TriggerNodeLost}}})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"schema":"forge.dev/ml-remediation/v1","cluster":"c","mode":"recommend","namespaces":[],"queues":[],"gpu_conditions":[],"rules":[{"on":"node_lost","do":[],"after":"","approve":false}],"max_actions_per_hour":0,"max_cordoned":"","signal_max_age":"","notify":[]}`
	if string(b) != want {
		t.Fatalf("document:\n got %s\nwant %s", b, want)
	}
	// The contract's example decodes.
	var p Policy
	doc := `{"schema":"forge.dev/ml-remediation/v1","cluster":"gke","mode":"recommend","namespaces":["research"],"queues":[],
	"gpu_conditions":["GPUProblem","NvidiaXid*"],"rules":[{"on":"gpu_error","do":["cordon_node","replace","resume"],"after":"","approve":false}],
	"max_actions_per_hour":6,"max_cordoned":"10%","signal_max_age":"10m","notify":["reliant-inapp"]}`
	if err := json.Unmarshal([]byte(doc), &p); err != nil {
		t.Fatal(err)
	}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
}

// TestDurationREMatchesKCL holds Validate's duration grammar to kcl/ml.k's:
// a duration KCL renders (after = "1h30m") must load in the executor, or a
// valid declaration renders an executor that exits at startup.
func TestDurationREMatchesKCL(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "kcl", "ml.k"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^_ML_REMEDIATION_DURATION_RE: str = r"(.*)"$`).FindSubmatch(src)
	if m == nil {
		t.Fatal("kcl/ml.k declares no _ML_REMEDIATION_DURATION_RE")
	}
	if got, want := durationRE.String(), string(m[1]); got != want {
		t.Fatalf("durationRE = %s, kcl/ml.k's _ML_REMEDIATION_DURATION_RE = %s", got, want)
	}
	for _, d := range []string{"90s", "5m", "1h", "1h30m", "1m30s", "2h0m5s"} {
		if parseDuration(d) <= 0 {
			t.Errorf("%s matches the grammar but parses to %v", d, parseDuration(d))
		}
	}
}

func TestDigest(t *testing.T) {
	a := DefaultPolicy(cluster)
	b := DefaultPolicy(cluster)
	b.Notify = nil // nil and [] are the same document
	if a.Digest() != b.Digest() || len(a.Digest()) != 64 {
		t.Fatalf("digests differ: %s %s", a.Digest(), b.Digest())
	}
	b.MaxActionsPerHour = 7
	if a.Digest() == b.Digest() {
		t.Fatal("a changed policy kept its digest")
	}
}

// Validate's accepted documents only ever grow (semver at major 1): an act
// policy without namespaces or rules, accepted since act was declared, stays
// valid. The executor refuses it (internal/mlremediator LoadPolicy).
func TestValidate_ActWithoutNamespacesOrRulesStaysValid(t *testing.T) {
	p := DefaultPolicy("ctx")
	p.Mode = ModeAct
	if err := p.Validate(); err != nil {
		t.Errorf("act without namespaces: %v", err)
	}
	p.Rules = []Rule{}
	if err := p.Validate(); err != nil {
		t.Errorf("act without rules: %v", err)
	}
}

// skip_data is omitted when false, so a policy that declares no rewind
// keeps the digest it had before the key existed (an executor and a control
// plane on either side of the change agree on it).
func TestSkipDataKeepsOlderDigests(t *testing.T) {
	p := DefaultPolicy(cluster)
	b, _ := json.Marshal(p)
	if strings.Contains(string(b), "skip_data") {
		t.Fatalf("a policy without a rewind renders skip_data: %s", b)
	}
	p.Rules = append(p.Rules, Rule{On: TriggerLossSpike, Do: []string{DoRewind}, SkipData: true})
	b, _ = json.Marshal(p)
	if !strings.Contains(string(b), `"skip_data":true`) {
		t.Fatalf("skip_data not rendered: %s", b)
	}
}
