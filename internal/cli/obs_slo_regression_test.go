package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/obsquery"
)

func TestSloTinyBudget(t *testing.T) {
	for _, bad := range []float64{0, 1} {
		s := checkoutSlo()
		s.Target = 0.9999999999
		d := sloDocOf(s, []obsquery.SloCount{{Window: s.Window(), Total: 1000, Bad: bad}, {Window: time.Hour, Total: 1000, Bad: bad}})
		if _, err := json.Marshal(d); err != nil {
			t.Fatal(err)
		}
		if d.BudgetRemaining == nil || d.BurnRate1h == nil {
			t.Fatalf("missing ratios: %+v", d)
		}
		if bad == 0 {
			if d.State != sloStateOK || *d.BudgetRemaining != 1 || *d.BurnRate1h != 0 {
				t.Fatalf("healthy: %+v", d)
			}
		} else if d.State != sloStateExhausted || *d.BudgetRemaining >= 0 || *d.BurnRate1h <= 1 {
			t.Fatalf("failing: %+v", d)
		}
	}
}

func TestSloSuggestionNamesUnique(t *testing.T) {
	methods := []string{"/a.v1.A/Get", "/b.v1.B/Get", "/a.v1.A/" + strings.Repeat("Long", 20) + "A", "/a.v1.A/" + strings.Repeat("Long", 20) + "B"}
	res := obsbackend.SloObservedResult{}
	for _, proc := range methods {
		res.Availability = append(res.Availability, obsquery.SloObservedRPC{Service: "api", Procedure: proc, Total: 1e7})
		res.Latency = append(res.Latency, obsquery.SloObservedBucket{Service: "api", Procedure: proc, Bound: 0.25, Total: 1e7, Good: 1e7})
	}
	declared := checkoutSlo()
	declared.Name = "get-availability"
	docs := sloSuggestions(res, []SloEntity{declared}, map[string]string{"api": "api"}, day)
	used := map[string]bool{declared.Name: true}
	for _, r := range docs {
		for _, s := range r.Suggestions {
			if used[s.Name] || len(s.Name) > 41 {
				t.Fatalf("colliding or long name: %q", s.Name)
			}
			used[s.Name] = true
		}
	}
	if len(used) != 9 {
		t.Fatalf("missing suggestions: %v", docs)
	}
	// Allocation is independent of the backend's ordering.
	for i, j := 0, len(res.Availability)-1; i < j; i, j = i+1, j-1 {
		res.Availability[i], res.Availability[j] = res.Availability[j], res.Availability[i]
	}
	again := sloSuggestions(res, []SloEntity{declared}, map[string]string{"api": "api"}, day)
	byProc := map[string]string{}
	for _, r := range docs {
		b, _ := json.Marshal(r.Suggestions)
		byProc[r.Procedure] = string(b)
	}
	for _, r := range again {
		b, _ := json.Marshal(r.Suggestions)
		if byProc[r.Procedure] != string(b) {
			t.Fatalf("unstable names for %s", r.Procedure)
		}
	}
}
