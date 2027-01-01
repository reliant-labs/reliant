package mlremediate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Schema is the schema of a [Policy] document.
const Schema = "forge.dev/ml-remediation/v1"

// The modes of a [Policy]. The planner only ever proposes, whatever the mode;
// ModeOff plans nothing.
const (
	ModeOff       = "off"
	ModeRecommend = "recommend"
	ModeAct       = "act"
)

// The triggers a [Rule] reacts to (its `on`).
const (
	// TriggerGPUError is a node whose accelerator is faulty: a listed GPU
	// condition is bad, EKS's AcceleratedHardwareReady is False, allocatable
	// accelerators fell below capacity, or a fresh control-plane finding
	// names the node.
	TriggerGPUError = "gpu_error"
	// TriggerNodeLost is a node whose Ready condition is False or Unknown.
	TriggerNodeLost = "node_lost"
	// TriggerHang is a run that stopped making progress: a fresh
	// control-plane finding [RuleRunStalled] or [RuleHangDetected] names it
	// by its run UID.
	TriggerHang = "hang"
	// TriggerStraggler is one rank slowing the whole run: a fresh
	// control-plane finding [RuleStragglerRank] names the run, the rank, its
	// pod and its node.
	TriggerStraggler = "straggler"
	// TriggerLossSpike is a training run whose loss spiked: a fresh
	// control-plane finding of rule [RuleLossSpike] naming the run and the
	// step.
	TriggerLossSpike = "loss_spike"
)

// The control-plane finding rule ids the run triggers read (the signals
// contract of slice 6). A finding of these rules carries run_uid; a
// straggler-rank finding also carries rank, pod and node.
const (
	// RuleRunStalled: no step for stall_factor times the trailing median
	// step time.
	RuleRunStalled = "run-stalled"
	// RuleHangDetected: a rank missed its heartbeat (heartbeat_timeout).
	RuleHangDetected = "hang-detected"
	// RuleStragglerRank: one rank's step time above the run's healthy
	// baseline.
	RuleStragglerRank = "straggler-rank"
)

// The actions a [Rule] takes (its `do`).
const (
	// DoCordonNode marks the node unschedulable.
	DoCordonNode = "cordon_node"
	// DoReplace deletes the run's pods on the node, so the orchestrator
	// restarts the gang elsewhere.
	DoReplace = "replace"
	// DoResume checks the run's next attempt started; nothing changes on
	// the cluster.
	DoResume = "resume"
	// DoRestartWorkers deletes the pods of the run's current attempt, so
	// JobSet restarts it (a hang its failure policy cannot see).
	DoRestartWorkers = "restart_workers"
	// DoDump requests the NCCL flight-recorder dump of the run. It is
	// record-only: nothing changes on the cluster (never pods/exec); the
	// request is reported and recorded as an Event on the run's pods.
	DoDump = "dump"
	// DoRewind opens a new attempt of the run from its newest fenced
	// checkpoint before the spike (recorded and fenced on the training-run
	// ledger first), then restarts the run's workers resuming from it, with
	// the spike's data range skipped when the rule says skip_data. Only on
	// [TriggerLossSpike].
	DoRewind = "rewind"
)

// laterTriggers and laterActions are the values the design names whose
// slice has not landed: refused naming the slice, so relaxing one later is
// additive. Every trigger and action of the design has landed (slice 6's
// hang, straggler, restart_workers and dump; slice 7's loss_spike and
// rewind), so both are empty.
var (
	laterTriggers = map[string]int{}
	laterActions  = map[string]int{}
)

// Rule is one `forge.RemediationRule`: on a trigger, the actions to take.
type Rule struct {
	// On is the trigger: [TriggerGPUError], [TriggerNodeLost],
	// [TriggerHang], [TriggerStraggler] or [TriggerLossSpike].
	On string `json:"on"`
	// Do are the actions, in order: [DoCordonNode], [DoReplace], [DoResume],
	// [DoRestartWorkers], [DoDump], [DoRewind]. A node trigger takes neither
	// restart_workers nor dump; hang names no node, so takes neither
	// cordon_node nor replace; loss_spike takes rewind alone, and only it
	// rewinds.
	Do []string `json:"do"`
	// After is how long the trigger must hold ("90s", "5m", "1h"); "" is at
	// once.
	After string `json:"after"`
	// Approve asks for a person's approval before an executor acts; carried
	// onto every [Action] of the rule. KCL renders it True for a rule that
	// rewinds unless the rule says approve = False: a rewind changes the
	// order of the training data, so a person sees it first.
	Approve bool `json:"approve"`
	// SkipData (rewind only) skips the data of the steps between the
	// rewound checkpoint and the spike. Omitted when false, so a policy that
	// declares no rewind keeps the digest it had before the key existed.
	SkipData bool `json:"skip_data,omitempty"`
}

// Policy is the forge.dev/ml-remediation/v1 document: one
// `forge.Remediation` block of one `forge.MLStack`, as KCL renders it into
// `output.ml_remediation`. Every key is always present (empty when unset) and
// keys are only ever added.
type Policy struct {
	// Schema is always [Schema].
	Schema string `json:"schema"`
	// Cluster is the kube context of the MLStack's cluster.
	Cluster string `json:"cluster"`
	// Mode is [ModeOff], [ModeRecommend] or [ModeAct].
	Mode string `json:"mode"`
	// Namespaces are the namespaces whose runs may be acted on; empty is
	// every namespace.
	Namespaces []string `json:"namespaces"`
	// Queues narrow the runs by their kueue.x-k8s.io/queue-name label;
	// empty is every queue (and no queue).
	Queues []string `json:"queues"`
	// GPUConditions are the node condition types that are bad when "True".
	// A trailing "*" is a prefix match.
	GPUConditions []string `json:"gpu_conditions"`
	// Rules are the triggers and their actions.
	Rules []Rule `json:"rules"`
	// MaxActionsPerHour caps the actions taken in a sliding hour; 0 means
	// propose only (no budget is ever spent).
	MaxActionsPerHour int `json:"max_actions_per_hour"`
	// MaxCordoned caps the cordoned nodes of a pool: "N%" of its nodes (at
	// least one) or an integer.
	MaxCordoned string `json:"max_cordoned"`
	// SignalMaxAge is how old a control-plane finding may be and still
	// trigger.
	SignalMaxAge string `json:"signal_max_age"`
	// Notify are alert receiver names, never URLs or keys.
	Notify []string `json:"notify"`
}

// DefaultPolicy is the policy of a `forge.Remediation` block declared with
// nothing but its cluster.
func DefaultPolicy(cluster string) Policy {
	return Policy{
		Schema:        Schema,
		Cluster:       cluster,
		Mode:          ModeRecommend,
		Namespaces:    []string{},
		Queues:        []string{},
		GPUConditions: []string{"GPUProblem", "NvidiaXid*"},
		Rules: []Rule{
			{On: TriggerGPUError, Do: []string{DoCordonNode, DoReplace, DoResume}},
			{On: TriggerNodeLost, Do: []string{DoReplace, DoResume}},
		},
		MaxActionsPerHour: 6,
		MaxCordoned:       "10%",
		SignalMaxAge:      "10m",
		Notify:            []string{},
	}
}

var (
	// durationRE is kcl/ml.k's _ML_REMEDIATION_DURATION_RE: one or more
	// digits-and-unit parts, so every compound duration KCL accepts
	// ("1h30m") loads (TestDurationREMatchesKCL holds the two together).
	durationRE    = regexp.MustCompile(`^([0-9]+[smh])+$`)
	maxCordonedRE = regexp.MustCompile(`^[0-9]+%?$`)
	namespaceRE   = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
	receiverRE    = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)
)

// Validate refuses a policy the planner cannot honour: an unknown schema or
// mode, a trigger or action outside the closed sets (one whose slice has not
// landed is named with its slice), a malformed duration or max_cordoned, a
// negative budget, or a notify entry that is not a receiver name. It accepts
// mode "act" (the document is forward compatible), with or without
// namespaces and rules; the planner still only proposes. What carrying act
// out needs is the executor's to refuse (internal/mlremediator LoadPolicy)
// and forge.Remediation's at render, never this check's.
func (p Policy) Validate() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if p.Schema != Schema {
		bad("schema %q: want %q", p.Schema, Schema)
	}
	if p.Cluster == "" {
		bad("cluster is empty: name the kube context")
	}
	switch p.Mode {
	case ModeOff, ModeRecommend, ModeAct:
	default:
		bad("mode %q: want off, recommend or act", p.Mode)
	}
	for _, ns := range p.Namespaces {
		if !namespaceRE.MatchString(ns) {
			bad("namespaces entry %q is not a namespace name (an RFC 1123 label)", ns)
		}
	}
	for _, c := range p.GPUConditions {
		if strings.TrimSuffix(c, "*") == "" {
			bad("gpu_conditions entry %q names no condition", c)
		}
	}
	for i, r := range p.Rules {
		switch r.On {
		case TriggerGPUError, TriggerNodeLost, TriggerHang, TriggerStraggler, TriggerLossSpike:
		default:
			if s, ok := laterTriggers[r.On]; ok {
				bad("rules[%d].on %q ships in slice %d of docs/proposals/ml-remediation.md", i, r.On, s)
			} else {
				bad("rules[%d].on %q: want gpu_error, node_lost, hang, straggler or loss_spike", i, r.On)
			}
		}
		if len(r.Do) == 0 {
			bad("rules[%d] (%s) has no do", i, r.On)
		}
		for _, d := range r.Do {
			switch d {
			case DoCordonNode, DoReplace, DoResume, DoRestartWorkers, DoDump, DoRewind:
			default:
				if s, ok := laterActions[d]; ok {
					bad("rules[%d].do %q ships in slice %d of docs/proposals/ml-remediation.md", i, d, s)
				} else {
					bad("rules[%d].do %q: want cordon_node, replace, resume, restart_workers, dump or rewind", i, d)
				}
			}
			switch {
			case (r.On == TriggerGPUError || r.On == TriggerNodeLost) && (d == DoRestartWorkers || d == DoDump):
				bad("rules[%d].do %q acts on a run trigger (hang, straggler), not on %s", i, d, r.On)
			case r.On == TriggerHang && (d == DoCordonNode || d == DoReplace):
				bad("rules[%d].do %q needs a node; a hang names a run, not a node: use restart_workers", i, d)
			}
		}
		// A loss spike is about a run, not a node: it rewinds and nothing
		// else, and a rewind needs a spike's step.
		if r.On == TriggerLossSpike && (len(r.Do) != 1 || r.Do[0] != DoRewind) {
			bad("rules[%d] (loss_spike) do %v: a loss spike's only action is [\"rewind\"]", i, r.Do)
		}
		if r.On != TriggerLossSpike && slices.Contains(r.Do, DoRewind) {
			bad("rules[%d] (%s) do rewind: rewind needs a loss spike's step, so only on = \"loss_spike\" rewinds", i, r.On)
		}
		if r.SkipData && !slices.Contains(r.Do, DoRewind) {
			bad("rules[%d] (%s) skip_data: skip_data is a rewind's, and this rule does not rewind", i, r.On)
		}
		if r.After != "" && !durationRE.MatchString(r.After) {
			bad("rules[%d].after %q: want a duration like 90s, 5m or 1h30m", i, r.After)
		}
	}
	if p.MaxActionsPerHour < 0 {
		bad("max_actions_per_hour %d is negative", p.MaxActionsPerHour)
	}
	if !maxCordonedRE.MatchString(p.MaxCordoned) {
		bad("max_cordoned %q: want \"N%%\" or an integer", p.MaxCordoned)
	} else if pct, ok := strings.CutSuffix(p.MaxCordoned, "%"); ok {
		if n, _ := strconv.Atoi(pct); n > 100 {
			bad("max_cordoned %q is over 100%%", p.MaxCordoned)
		}
	}
	if !durationRE.MatchString(p.SignalMaxAge) {
		bad("signal_max_age %q: want a duration like 10m", p.SignalMaxAge)
	}
	for _, n := range p.Notify {
		if !receiverRE.MatchString(n) {
			bad("notify %q is not a receiver name (lowercase letters, digits, '-' and '_'): name a receiver, never a URL or a key", n)
		}
	}
	return errors.Join(errs...)
}

// Digest is the hex sha256 of the policy's canonical JSON (every key
// present, nil lists as []), so two hosts holding the same policy agree on
// its digest.
func (p Policy) Digest() string {
	b, err := json.Marshal(p)
	if err != nil {
		// A Policy holds only strings, ints and bools: it always marshals.
		panic(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// MarshalJSON writes every key, with nil lists as [] (the document's
// "every key always present" rule).
func (p Policy) MarshalJSON() ([]byte, error) {
	type plain Policy
	q := plain(p)
	q.Namespaces = nonNil(q.Namespaces)
	q.Queues = nonNil(q.Queues)
	q.GPUConditions = nonNil(q.GPUConditions)
	q.Notify = nonNil(q.Notify)
	q.Rules = append([]Rule{}, q.Rules...)
	for i := range q.Rules {
		q.Rules[i].Do = nonNil(q.Rules[i].Do)
	}
	return json.Marshal(q)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// parseDuration reads a validated duration; "" is zero.
func parseDuration(s string) time.Duration {
	if s == "" {
		return 0
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0
	}
	return d
}

// cordonLimit is the most nodes of a pool of n that may be cordoned.
func (p Policy) cordonLimit(n int) int {
	if pct, ok := strings.CutSuffix(p.MaxCordoned, "%"); ok {
		v, _ := strconv.Atoi(pct)
		return max(1, n*v/100)
	}
	v, err := strconv.Atoi(p.MaxCordoned)
	if err != nil {
		return 1
	}
	return max(1, v)
}
