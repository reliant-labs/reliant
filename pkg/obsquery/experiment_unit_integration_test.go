//go:build integration

package obsquery_test

// Outcome events that name no unit, against a real ClickHouse: what the
// readout counts of them, and what experimentstats then says.
//
//	go test -tags integration -run ExperimentOutcomeUnit ./pkg/obsquery/

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/experimentstats"
	"github.com/reliant-labs/forge/pkg/obsquery"
)

// outcomeUnitPopulation is 200 assigned units an arm of one unit kind, and the
// event each unit's purchase records, identified as ids says for the unit's
// number (every 10th control unit buys, every 5th treatment one).
func outcomeUnitPopulation(unit obsquery.ExperimentUnit, run string, ids func(i int, id string) expEvent) []expEvent {
	var events []expEvent
	for i := range 400 {
		variant, buys := "control", i%20 == 0
		if i%2 == 1 {
			variant, buys = "treatment", i%10 == 1
		}
		id := fmt.Sprintf("%s-%d", unit, i)
		var who expEvent
		switch unit {
		case obsquery.ExperimentUnitUser:
			who.user = id
		case obsquery.ExperimentUnitVisitor:
			who.visitor = id
		case obsquery.ExperimentUnitAccount:
			who.user = "u-" + id
		}
		a := assign("2026-11-01T10:00:00Z", string(unit), variant, run, who)
		if unit == obsquery.ExperimentUnitAccount {
			// The SDK stamps the account on the assignment as a prop.
			a.props["account"] = id
		}
		events = append(events, a)
		if buys {
			e := ids(i, id)
			e.at, e.event = "2026-11-01T11:00:00Z", "order_placed"
			events = append(events, e)
		}
	}
	return events
}

func TestExperimentOutcomeUnit(t *testing.T) {
	c := startClickHouse(t)
	const run = "r_unit0001"
	// 60 purchases: 20 by control units, 40 by treatment units.
	anonymous := func(int, string) expEvent { return expEvent{} }
	cases := []struct {
		name             string
		unit             obsquery.ExperimentUnit
		ids              func(int, string) expEvent
		outcome          string
		events, without  int64
		control, treated int64
		verdict          experimentstats.Verdict
		reason           experimentstats.Reason
	}{
		{name: "account, no event names one", unit: obsquery.ExperimentUnitAccount,
			// A backend job: a user, but no org and no account prop.
			ids:     func(_ int, id string) expEvent { return expEvent{user: "u-" + id} },
			outcome: "order_placed", events: 60, without: 60,
			verdict: experimentstats.VerdictInconclusive, reason: experimentstats.ReasonOutcomeMissingUnit},
		{name: "account, some events name one", unit: obsquery.ExperimentUnitAccount,
			ids: func(i int, id string) expEvent {
				if i%20 == 1 { // 20 of the treatment's 40 purchases
					return expEvent{}
				}
				return expEvent{org: id}
			},
			outcome: "order_placed", events: 60, without: 20, control: 20, treated: 20,
			verdict: experimentstats.VerdictInconclusive, reason: experimentstats.ReasonIntervalSpansZero},
		{name: "account by org id, every event names one", unit: obsquery.ExperimentUnitAccount,
			ids:     func(_ int, id string) expEvent { return expEvent{org: id} },
			outcome: "order_placed", events: 60, control: 20, treated: 40,
			verdict: experimentstats.VerdictTreatmentBetter},
		{name: "account by prop, every event names one", unit: obsquery.ExperimentUnitAccount,
			ids:     func(_ int, id string) expEvent { return expEvent{props: map[string]string{"account": id}} },
			outcome: "order_placed", events: 60, control: 20, treated: 40,
			verdict: experimentstats.VerdictTreatmentBetter},
		{name: "account, no such event", unit: obsquery.ExperimentUnitAccount,
			ids:     func(_ int, id string) expEvent { return expEvent{org: id} },
			outcome: "order_paced", verdict: experimentstats.VerdictInconclusive, reason: experimentstats.ReasonIntervalSpansZero},
		{name: "user, no event names one", unit: obsquery.ExperimentUnitUser, ids: anonymous,
			outcome: "order_placed", events: 60, without: 60,
			verdict: experimentstats.VerdictInconclusive, reason: experimentstats.ReasonOutcomeMissingUnit},
		{name: "user, every event names one", unit: obsquery.ExperimentUnitUser,
			ids:     func(_ int, id string) expEvent { return expEvent{user: id} },
			outcome: "order_placed", events: 60, control: 20, treated: 40,
			verdict: experimentstats.VerdictTreatmentBetter},
		{name: "visitor, no event names one", unit: obsquery.ExperimentUnitVisitor,
			ids:     func(_ int, id string) expEvent { return expEvent{user: id} },
			outcome: "order_placed", events: 60, without: 60,
			verdict: experimentstats.VerdictInconclusive, reason: experimentstats.ReasonOutcomeMissingUnit},
	}
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for n, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := fmt.Sprintf("t_unit_%d", n)
			events := outcomeUnitPopulation(tc.unit, run, tc.ids)
			// Unnamed events the readout does not count: another
			// environment's, one before the run and one after its horizon.
			events = append(events,
				expEvent{at: "2026-11-02T00:00:00Z", env: "stage", event: "order_placed"},
				expEvent{at: "2026-10-31T23:59:59Z", event: "order_placed"},
				expEvent{at: "2026-11-08T00:00:01Z", event: "order_placed"})
			seedExperimentEvents(t, c, db, events)

			got, err := obsquery.ReadExperimentReadout(context.Background(), rumRunner(c), obsquery.ExperimentReadoutQuery{
				Scope:     obsquery.Scope{Database: db, EnvRestricted: true, EnvIDs: []string{"prod"}, Start: start, End: start.Add(7 * 24 * time.Hour)},
				ChangeKey: "new-checkout", RunID: run, Unit: tc.unit,
				Variants: []string{"control", "treatment"}, Outcome: tc.outcome, WindowHours: 24,
			})
			if err != nil {
				t.Fatal(err)
			}
			if got.OutcomeEvents != tc.events || got.OutcomeEventsWithoutUnit != tc.without {
				t.Errorf("outcome events %d, without a unit %d; want %d, %d", got.OutcomeEvents, got.OutcomeEventsWithoutUnit, tc.events, tc.without)
			}
			if a := got.Arms; a[0].Assigned != 200 || a[1].Assigned != 200 || a[0].Converted != tc.control || a[1].Converted != tc.treated {
				t.Errorf("arms %+v; want 200 assigned each, converted %d and %d", a, tc.control, tc.treated)
			}

			in := experimentstats.Input{Control: "control", WeightsBP: map[string]int64{"control": 5000, "treatment": 5000}, MinSamplePerArm: 100,
				OutcomeEvents: got.OutcomeEvents, OutcomeEventsWithoutUnit: got.OutcomeEventsWithoutUnit}
			for _, a := range got.Arms {
				in.Arms = append(in.Arms, experimentstats.Arm{Variant: a.Variant, Assigned: a.Assigned, Units: a.WindowComplete, Conversions: a.WindowCompleteConverted})
			}
			res, err := experimentstats.Analyze(in)
			if err != nil {
				t.Fatal(err)
			}
			if res.Verdict != tc.verdict || res.Reason != tc.reason {
				t.Errorf("verdict = %s (%s), want %s (%s)", res.Verdict, res.Reason, tc.verdict, tc.reason)
			}
		})
	}
}

// The goal's property filter narrows the counted events as it narrows the
// conversions.
func TestExperimentOutcomeUnitCountsOnlyTheFilteredEvent(t *testing.T) {
	c := startClickHouse(t)
	const db, run = "t_unit_filter", "r_unit0002"
	paid := func(plan, user string) expEvent {
		return expEvent{at: "2026-11-01T11:00:00Z", user: user, event: "order_placed", props: map[string]string{"plan": plan}}
	}
	seedExperimentEvents(t, c, db, []expEvent{
		assign("2026-11-01T10:00:00Z", "user", "control", run, expEvent{user: "u1"}),
		paid("paid", ""), paid("paid", ""), paid("free", "u1"),
	})
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	got, err := obsquery.ReadExperimentReadout(context.Background(), rumRunner(c), obsquery.ExperimentReadoutQuery{
		Scope:     obsquery.Scope{Database: db, EnvRestricted: true, EnvIDs: []string{"prod"}, Start: start, End: start.Add(7 * 24 * time.Hour)},
		ChangeKey: "new-checkout", RunID: run, Unit: obsquery.ExperimentUnitUser, Outcome: "order_placed",
		OutcomeFilter: obsquery.ExperimentPropFilter{Key: "plan", Value: "paid"}, WindowHours: 24,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.OutcomeEvents != 2 || got.OutcomeEventsWithoutUnit != 2 || got.Converted != 0 {
		t.Errorf("readout %+v; want 2 matching events, both without a unit: the free order has one and does not count", got)
	}
}
