package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/releasehealth"
)

// skippingReply is a control plane's answer for an env whose policy skips
// codes for api (release_health.services): the threshold it lists and the
// not_evaluated entries Evaluate wrote.
func skippingReply(verdict string, complete bool, codes ...string) string {
	var pairs, notes []string
	for _, c := range codes {
		pairs = append(pairs, "api:"+c)
		notes = append(notes, fmt.Sprintf("%q", c+" not judged for api: release_health.services declares it"))
	}
	r := healthReply(verdict, complete, "", `"notEvaluated":[`+strings.Join(notes, ",")+`],`)
	return strings.Replace(r, `"thresholds":[`, `"thresholds":[{"name":"skip","value":"`+strings.Join(pairs, ",")+`","source":"release_shape"},`, 1)
}

// The env declares api's changed-op latency unjudged: an op of api that got
// slower is no finding, so it no longer holds --early-pass for the whole
// window (TestObsCheckChangedOpBlocksAnEarlyPass is the same op, undeclared).
// This is control-plane prod's Temporal worker, whose long activities kept
// every promotion waiting the full 15 minutes.
func TestObsCheckServiceSkipDoesNotHoldAnEarlyPass(t *testing.T) {
	var asked []releasehealth.Subject
	before, after := beforeReply("api", createTodo, 400, 0, 20), afterReply("api", createTodo, 400, 0, 90)
	caller := &seqCaller{replies: map[string][]string{
		procHealth: {skippingReply("RELEASE_VERDICT_INCONCLUSIVE", false, release.HealthChangedOpLatency), skippingReply("RELEASE_VERDICT_PASS", true, release.HealthChangedOpLatency)},
		procPanel:  {before, after, before, after},
	}}
	h := newObsCheckHarness()
	h.opChanges = fixedOpChanges(&asked, changedOp{Name: createTodo, Kind: releasehealth.OpKindRPC})
	out, errOut, err := h.run(t, cloudFacts(), caller, nil, "check", "prod", "--wait", "--early-pass", "5m", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	doc := decode(t, out)
	if h.sleeps != 0 || doc["verdict"] != "PASS" || doc["early_pass"] == nil || findingOf(doc, release.HealthChangedOpLatency) != nil {
		t.Errorf("sleeps %d, verdict %v, early_pass %v, findings %v: want an early PASS with no finding", h.sleeps, doc["verdict"], doc["early_pass"], doc["findings"])
	}
	if ne := fmt.Sprint(doc["not_evaluated"]); !strings.Contains(ne, "changed_op_latency not judged for api") {
		t.Errorf("not_evaluated = %s: the skip is named", ne)
	}
}

// A local env is judged by the policy it declares: a skipped latency
// regression is no finding there either, and the report says so.
func TestObsCheckLocalHonoursDeclaredServiceSkips(t *testing.T) {
	slower := func() *healthRunner {
		return &healthRunner{
			before: obsbackend.Result{Rows: [][]any{redRow("api", 1000, 0, 100)}},
			after:  obsbackend.Result{Rows: [][]any{redRow("api", 1000, 0, 400)}},
		}
	}
	out, _, err := newObsCheckHarness().run(t, devFacts(), nil, slower(), "check", "dev", "--since", "20m", "--json")
	if err != nil {
		t.Fatalf("latency warns by default: %v", err)
	}
	if findingOf(decode(t, out), release.HealthLatency) == nil {
		t.Fatalf("without a declaration the 4x p95 is a latency finding: %s", out)
	}

	facts := devFacts()
	policy := release.DefaultReleaseHealth()
	policy.Services = map[string]release.ShapeReleaseHealthService{"api": {Skip: []string{release.HealthLatency}}}
	facts.ReleaseHealth = &policy
	out, _, err = newObsCheckHarness().run(t, facts, nil, slower(), "check", "dev", "--since", "20m", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	if findingOf(doc, release.HealthLatency) != nil || doc["verdict"] != "PASS" {
		t.Errorf("verdict %v, findings %v: the declared skip leaves nothing to judge", doc["verdict"], doc["findings"])
	}
	if ne := fmt.Sprint(doc["not_evaluated"]); !strings.Contains(ne, "latency not judged for api: release_health.services declares it") {
		t.Errorf("not_evaluated = %s", ne)
	}
	if ths := fmt.Sprint(doc["thresholds"]); !strings.Contains(ths, "api:latency") {
		t.Errorf("thresholds = %s: the skip is listed", ths)
	}
}
