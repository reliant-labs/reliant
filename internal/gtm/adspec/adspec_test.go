package adspec

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

var (
	today = time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	day   = func(d int) *time.Time { t := today.AddDate(0, 0, d); return &t }
)

func baseDraft(p Platform) Draft {
	d := Draft{Platform: p, AccountID: "123", Currency: "USD", DailyCapMinor: 5000, LifetimeCapMinor: 100000}
	switch p {
	case GoogleAds:
		d.AccountID = "123-456-7890"
		d.CreateArgs = map[string]any{"name": "c", "budget_amount_micros": float64(50_000_000), "status": "ENABLED"}
		d.EndsOn = day(19) // 20 days of the daily cap: the lifetime cap
	case MetaAds:
		d.AccountID = "act_42"
		d.CreateArgs = map[string]any{"name": "c", "objective": "OUTCOME_TRAFFIC", "lifetime_budget": float64(5000), "status": "ACTIVE"}
	case OpenAIAds:
		d.CreateArgs = map[string]any{"name": "camp", "daily_spend_limit_micros": "50000000", "status": "active"}
		d.EndsOn = day(19)
	case XAds:
		d.CreateArgs = map[string]any{"name": "c", "funding_instrument_id": "f", "daily_budget_amount_local_micro": float64(50_000_000),
			"total_budget_amount_local_micro": float64(1_000_000_000), "entity_status": "ACTIVE"}
	case LinkedInAds:
		d.CreateArgs = map[string]any{"name": "c", "campaign_group_id": "g", "objective_type": "WEBSITE_VISIT", "daily_budget_amount": "50.00", "status": "ACTIVE"}
		d.EndsOn = day(19)
	case RedditAds:
		d.CreateArgs = map[string]any{"name": "c", "objective": "CLICKS", "status": "ACTIVE"}
		d.BudgetArgs = map[string]any{"lifetime_budget_micro": float64(50_000_000)}
	}
	return d
}

func wantField(t *testing.T, err error, field, contains string) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("want *Error on %s, got %v", field, err)
	}
	if e.Field != field || !strings.Contains(e.Error(), contains) {
		t.Fatalf("want %s containing %q, got %v", field, contains, e)
	}
}

func TestUnenforceableEndDates(t *testing.T) {
	for _, p := range []Platform{MetaAds, XAds, RedditAds} {
		t.Run(string(p), func(t *testing.T) {
			d := baseDraft(p)
			d.EndsOn = day(1)
			_, err := Prepare(d, today)
			wantField(t, err, fEnds, "cannot enforce")
			// No campaign can be created with this window and keep spending
			// when the clock crosses its end date.
			_, err = Prepare(d, *day(2))
			wantField(t, err, fEnds, "cannot enforce")
			if ActivationBlock(p, true) == "" {
				t.Fatal("legacy paused campaign with an unenforceable end can activate")
			}
		})
	}
	if ActivationBlock(XAds, false) == "" {
		t.Fatal("X must not advertise activation without verifiable budget read-back")
	}
}

func TestBudgetRoundingAcrossPlatforms(t *testing.T) {
	for _, p := range Platforms() {
		t.Run(string(p), func(t *testing.T) {
			d := baseDraft(p)
			switch p {
			case GoogleAds:
				d.CreateArgs["budget_amount_micros"] = "49990001"
			case MetaAds:
				d.CreateArgs["lifetime_budget"] = "5000"
			case OpenAIAds:
				d.CreateArgs["daily_spend_limit_micros"] = "49990001"
			case XAds:
				d.CreateArgs["daily_budget_amount_local_micro"] = "49990001"
			case LinkedInAds:
				d.CreateArgs["daily_budget_amount"] = "49.99001"
			case RedditAds:
				d.BudgetArgs["lifetime_budget_micro"] = "49990001"
			}
			got, err := Prepare(d, today)
			amount := got.DailyMinor
			if amount == 0 { // a lifetime-only budget within the daily cap
				amount = got.LifetimeMinor
			}
			if err != nil || amount != 5000 {
				t.Fatal(got, err)
			}
			d.DailyCapMinor = 4999
			_, err = Prepare(d, today)
			wantField(t, err, fDailyCap, "exceeds")
		})
	}
}

func TestPrepareHappyForcesPaused(t *testing.T) {
	status := map[Platform][2]string{
		GoogleAds: {"status", "PAUSED"}, MetaAds: {"status", "PAUSED"}, OpenAIAds: {"status", "paused"},
		XAds: {"entity_status", "PAUSED"}, LinkedInAds: {"status", "PAUSED"}, RedditAds: {"status", "PAUSED"},
	}
	for _, p := range Platforms() {
		t.Run(string(p), func(t *testing.T) {
			d := baseDraft(p)
			got, err := Prepare(d, today)
			if err != nil {
				t.Fatal(err)
			}
			if got.CreateArgs[status[p][0]] != status[p][1] {
				t.Fatalf("status = %v", got.CreateArgs[status[p][0]])
			}
			want := [2]int64{5000, 0}
			switch p {
			case MetaAds, RedditAds:
				want = [2]int64{0, 5000}
			case XAds:
				want = [2]int64{5000, 100000}
			}
			if got.DailyMinor != want[0] || got.LifetimeMinor != want[1] {
				t.Fatalf("budget = %d/%d", got.DailyMinor, got.LifetimeMinor)
			}
			if k := specs[p].accountKey; k != "" && got.CreateArgs[k] != d.AccountID {
				t.Fatalf("account = %v", got.CreateArgs[k])
			}
			// The draft is not mutated.
			if d.CreateArgs[status[p][0]] == status[p][1] {
				t.Fatal("draft mutated")
			}
		})
	}
}

func TestPrepareRefusals(t *testing.T) {
	cases := []struct {
		name, field, msg string
		p                Platform
		edit             func(d *Draft)
	}{
		{"google account mismatch", fCreate, "not the campaign's ad account", GoogleAds, func(d *Draft) { d.CreateArgs["customer_id"] = "999" }},
		{"meta account mismatch", fCreate, "not the campaign's", MetaAds, func(d *Draft) { d.CreateArgs["ad_account_id"] = "act_43" }},
		{"x account mismatch", fCreate, "not the campaign's", XAds, func(d *Draft) { d.CreateArgs["account_id"] = "1" }},
		{"unknown key", fCreate, "no argument bogus", GoogleAds, func(d *Draft) { d.CreateArgs["bogus"] = 1 }},
		{"missing required", fCreate, "objective_type", LinkedInAds, func(d *Draft) { delete(d.CreateArgs, "objective_type") }},
		{"google no budget", fCreate, "budget_amount_micros", GoogleAds, func(d *Draft) { delete(d.CreateArgs, "budget_amount_micros") }},
		{"meta no budget", fCreate, "no budget", MetaAds, func(d *Draft) { delete(d.CreateArgs, "lifetime_budget") }},
		{"openai no budget", fCreate, "no budget", OpenAIAds, func(d *Draft) { delete(d.CreateArgs, "daily_spend_limit_micros") }},
		{"x no budget", fCreate, "no budget", XAds, func(d *Draft) {
			delete(d.CreateArgs, "daily_budget_amount_local_micro")
			delete(d.CreateArgs, "total_budget_amount_local_micro")
		}},
		{"reddit no budget", fBudget, "no budget", RedditAds, func(d *Draft) { d.BudgetArgs = nil }},
		{"google over cap by one after round up", fDailyCap, "5001", GoogleAds, func(d *Draft) { d.CreateArgs["budget_amount_micros"] = float64(50_000_001) }},
		{"x over cap by one after round up", fDailyCap, "5001", XAds, func(d *Draft) { d.CreateArgs["daily_budget_amount_local_micro"] = "50000001" }},
		{"linkedin 50.005 rounds up", fDailyCap, "5001", LinkedInAds, func(d *Draft) { d.CreateArgs["daily_budget_amount"] = "50.005" }},
		{"linkedin float refused", fCreate, "decimal string", LinkedInAds, func(d *Draft) { d.CreateArgs["daily_budget_amount"] = 50.0 }},
		{"linkedin other currency", fCreate, "daily_budget_currency", LinkedInAds, func(d *Draft) { d.CreateArgs["daily_budget_currency"] = "EUR" }},
		{"meta over cap", fDailyCap, "exceeds", MetaAds, func(d *Draft) { d.CreateArgs["lifetime_budget"] = float64(5001) }},
		{"meta use_campaign_budget false", fCreate, "ad sets", MetaAds, func(d *Draft) { d.CreateArgs["use_campaign_budget"] = false }},
		{"meta both budgets", fCreate, "only one", MetaAds, func(d *Draft) { d.CreateArgs["daily_budget"] = float64(1000) }},
		{"meta fraction", fCreate, "whole", MetaAds, func(d *Draft) { d.CreateArgs["lifetime_budget"] = 10.5 }},
		{"negative", fCreate, "non-negative", OpenAIAds, func(d *Draft) { d.CreateArgs["daily_spend_limit_micros"] = float64(-1) }},
		{"absurd", fCreate, "out of range", OpenAIAds, func(d *Draft) { d.CreateArgs["lifetime_spend_limit_micros"] = "9999999999999999" }},
		{"x line item", fCreate, "LINE_ITEM", XAds, func(d *Draft) { d.CreateArgs["budget_optimization"] = "LINE_ITEM" }},
		{"reddit both budgets", fBudget, "exactly one", RedditAds, func(d *Draft) { d.BudgetArgs["daily_budget_micro"] = float64(1e7) }},
		// Both caps are limits the platform enforces, never only the results
		// sync's pause, which reports a day late.
		{"google daily with no end", fEnds, "set an end date", GoogleAds, func(d *Draft) { d.EndsOn = nil }},
		{"linkedin daily with no end", fEnds, "set an end date", LinkedInAds, func(d *Draft) { d.EndsOn = nil }},
		{"meta daily only", fCreate, "lifetime budget within the daily cap", MetaAds, func(d *Draft) {
			delete(d.CreateArgs, "lifetime_budget")
			d.CreateArgs["daily_budget"] = float64(5000)
		}},
		{"x daily only", fCreate, "no limit X Ads enforces", XAds, func(d *Draft) { delete(d.CreateArgs, "total_budget_amount_local_micro") }},
		{"reddit daily only", fBudget, "no limit Reddit Ads enforces", RedditAds, func(d *Draft) {
			d.BudgetArgs = map[string]any{"daily_budget_micro": float64(50_000_000)}
		}},
		{"meta lifetime only above the daily cap", fDailyCap, "could be spent in one day", MetaAds, func(d *Draft) { d.CreateArgs["lifetime_budget"] = float64(50000) }},
		{"reddit lifetime only above the daily cap", fDailyCap, "could be spent in one day", RedditAds, func(d *Draft) {
			d.BudgetArgs["lifetime_budget_micro"] = float64(500_000_000)
		}},
		{"openai lifetime only above the daily cap", fDailyCap, "could be spent in one day", OpenAIAds, func(d *Draft) {
			delete(d.CreateArgs, "daily_spend_limit_micros")
			d.CreateArgs["lifetime_spend_limit_micros"] = float64(1_000_000_000)
		}},
		{"reddit float budget", fBudget, "exact", RedditAds, func(d *Draft) { d.BudgetArgs = map[string]any{"daily_budget": 25.0} }},
		{"reddit goal_value_micro", fBudget, "exact", RedditAds, func(d *Draft) { d.BudgetArgs = map[string]any{"goal_value_micro": 1.0} }},
		{"reddit campaign id", fBudget, "filled by Reliant", RedditAds, func(d *Draft) { d.BudgetArgs["campaign_id"] = "x" }},
		{"reddit times", fCreate, "end_time", RedditAds, func(d *Draft) { d.CreateArgs["end_time"] = "2026-12-01T00:00:00Z" }},
		{"budget args elsewhere", fBudget, "create arguments", MetaAds, func(d *Draft) { d.BudgetArgs = map[string]any{} }},
		{"bad currency", fCurrency, "ISO", MetaAds, func(d *Draft) { d.Currency = "usd" }},
		{"lifetime below daily", fLifeCap, "below", MetaAds, func(d *Draft) { d.LifetimeCapMinor = 10 }},
		{"no account", fAccount, "required", MetaAds, func(d *Draft) { d.AccountID = "" }},
		{"bad platform", fPlatform, "unsupported", "tiktok", func(d *Draft) {}},
		{"start in past", fStarts, "past", GoogleAds, func(d *Draft) { d.StartsOn = day(-1) }},
		{"daily times days over lifetime", fLifeCap, "over 21 days", GoogleAds, func(d *Draft) { d.StartsOn, d.EndsOn = day(0), day(20) }},
		{"google arg end after spec", fCreate, "after the approved end", GoogleAds, func(d *Draft) {
			d.StartsOn, d.EndsOn = day(1), day(5)
			d.CreateArgs["end_date"] = day(6).Format(dateLayout)
		}},
		{"linkedin arg start before spec", fCreate, "before the approved start", LinkedInAds, func(d *Draft) {
			d.StartsOn = day(3)
			d.CreateArgs["start_date"] = day(2).Format(dateLayout)
		}},
		{"google arg start in past", fCreate, "past", GoogleAds, func(d *Draft) { d.CreateArgs["start_date"] = day(-2).Format(dateLayout) }},
		{"openai end after spec", fCreate, "after the approved end", OpenAIAds, func(d *Draft) {
			d.EndsOn = day(5)
			d.CreateArgs["end_time"] = float64(day(7).Unix())
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := baseDraft(c.p)
			c.edit(&d)
			_, err := Prepare(d, today)
			wantField(t, err, c.field, c.msg)
		})
	}
}

func TestPrepareAccepts(t *testing.T) {
	t.Run("google dashes and login customer", func(t *testing.T) {
		d := baseDraft(GoogleAds)
		d.CreateArgs["customer_id"] = "1234567890"
		d.CreateArgs["login_customer_id"] = "111"
		if _, err := Prepare(d, today); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("meta without act_", func(t *testing.T) {
		d := baseDraft(MetaAds)
		d.CreateArgs["ad_account_id"] = "42"
		got, err := Prepare(d, today)
		if err != nil || got.CreateArgs["ad_account_id"] != "act_42" {
			t.Fatal(got, err)
		}
	})
	t.Run("micros round up to exactly the cap", func(t *testing.T) {
		d := baseDraft(GoogleAds)
		d.CreateArgs["budget_amount_micros"] = float64(49_990_001)
		got, err := Prepare(d, today)
		if err != nil || got.DailyMinor != 5000 {
			t.Fatal(got, err)
		}
	})
	t.Run("JPY exponent 0", func(t *testing.T) {
		d := baseDraft(GoogleAds)
		d.Currency = "JPY"
		d.CreateArgs["budget_amount_micros"] = float64(5000_000_000)
		got, err := Prepare(d, today)
		if err != nil || got.DailyMinor != 5000 {
			t.Fatal(got, err)
		}
		d.CreateArgs["budget_amount_micros"] = float64(5000_000_001)
		_, err = Prepare(d, today)
		wantField(t, err, fDailyCap, "5001")
	})
	t.Run("linkedin sets currency", func(t *testing.T) {
		got, err := Prepare(baseDraft(LinkedInAds), today)
		if err != nil || got.CreateArgs["daily_budget_currency"] != "USD" {
			t.Fatal(got, err)
		}
	})
	t.Run("reddit budget args", func(t *testing.T) {
		d := baseDraft(RedditAds)
		d.BudgetArgs = map[string]any{"lifetime_budget_micro": "45000000"}
		got, err := Prepare(d, today)
		if err != nil || got.LifetimeMinor != 4500 || got.DailyMinor != 0 {
			t.Fatal(got, err)
		}
		action, args, ok := BudgetCall(RedditAds, "acc", "c1", got.BudgetArgs)
		want := map[string]any{"lifetime_budget_micro": "45000000", "ad_account_id": "acc", "campaign_id": "c1"}
		if !ok || action != "cogny/reddit_ads_update_campaign_budget@1" || !reflect.DeepEqual(args, want) {
			t.Fatal(action, args)
		}
		if _, ok := got.BudgetArgs["campaign_id"]; ok {
			t.Fatal("BudgetCall mutated Prepared")
		}
		if _, _, ok := BudgetCall(MetaAds, "a", "c", nil); ok {
			t.Fatal("meta has no budget call")
		}
	})
	t.Run("daily and lifetime budgets need no end date", func(t *testing.T) {
		d := baseDraft(OpenAIAds)
		d.EndsOn = nil
		d.CreateArgs["lifetime_spend_limit_micros"] = float64(1_000_000_000)
		got, err := Prepare(d, today)
		if err != nil || got.DailyMinor != 5000 || got.LifetimeMinor != 100000 {
			t.Fatal(got, err)
		}
	})
	t.Run("a lifetime-only budget within the daily cap needs no end date", func(t *testing.T) {
		if _, err := Prepare(baseDraft(MetaAds), today); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("dates filled from spec", func(t *testing.T) {
		for _, p := range []Platform{GoogleAds, LinkedInAds} {
			d := baseDraft(p)
			d.StartsOn, d.EndsOn = day(1), day(10)
			got, err := Prepare(d, today)
			if err != nil || got.CreateArgs["start_date"] != "2026-11-11" || got.CreateArgs["end_date"] != "2026-11-20" {
				t.Fatal(p, got.CreateArgs, err)
			}
		}
		d := baseDraft(OpenAIAds)
		d.StartsOn, d.EndsOn = day(1), day(10)
		got, err := Prepare(d, today)
		if err != nil || got.CreateArgs["start_time"] != day(1).Unix() || got.CreateArgs["end_time"] != day(11).Unix() {
			t.Fatal(got.CreateArgs, err)
		}
	})
	t.Run("args dates inside window", func(t *testing.T) {
		d := baseDraft(OpenAIAds)
		d.StartsOn, d.EndsOn = day(1), day(10)
		d.CreateArgs["start_time"] = float64(day(2).Unix())
		d.CreateArgs["end_time"] = float64(day(11).Unix())
		got, err := Prepare(d, today)
		if err != nil || got.CreateArgs["start_time"] != float64(day(2).Unix()) {
			t.Fatal(got.CreateArgs, err)
		}
	})
}

func TestActions(t *testing.T) {
	if CreateAction(GoogleAds) != "cogny/google_ads_create_campaign@1" ||
		StatusAction(XAds) != "cogny/x_ads_update_campaign_status@1" ||
		BudgetAction(MetaAds) != "" ||
		Tool("cogny/google_ads_execute_gaql@1") != "cogny__google_ads_execute_gaql" ||
		Tool("other/x@1") != "" {
		t.Fatal("action ids")
	}
	if !GoogleAds.Valid() || Platform("x").Valid() || LinkedInAds.DisplayName() != "LinkedIn Ads" {
		t.Fatal("platform")
	}
	action, args := StatusCall(XAds, "acc", "c1", true)
	if action != "cogny/x_ads_update_campaign_status@1" || !reflect.DeepEqual(args, map[string]any{"account_id": "acc", "campaign_id": "c1", "entity_status": "ACTIVE"}) {
		t.Fatal(args)
	}
	_, args = StatusCall(MetaAds, "acc", "c1", false)
	if !reflect.DeepEqual(args, map[string]any{"campaign_id": "c1", "status": "PAUSED"}) {
		t.Fatal(args)
	}
	_, args = StatusCall(OpenAIAds, "acc", "c1", true)
	if !reflect.DeepEqual(args, map[string]any{"campaign_id": "c1", "status": "active"}) {
		t.Fatal(args)
	}
}

func TestCampaignID(t *testing.T) {
	cases := []struct {
		p    Platform
		r    Result
		want string
	}{
		{MetaAds, Result{Data: map[string]any{"campaign_id": "120"}}, "120"},
		{XAds, Result{Data: map[string]any{"data": map[string]any{"id": "abc1", "name": "c"}}}, "abc1"},
		{GoogleAds, Result{Data: map[string]any{"budget_resource_name": "customers/1/campaignBudgets/7", "resource_name": "customers/1/campaigns/555"}}, "555"},
		{LinkedInAds, Result{Data: map[string]any{"id": "urn:li:sponsoredCampaign:777"}}, "777"},
		{OpenAIAds, Result{Text: `Created: {"campaign": {"id": "cmpn_9"}}`}, "cmpn_9"},
		{RedditAds, Result{Text: `{"campaign_id": 12345}`}, "12345"},
	}
	for _, c := range cases {
		got, ok := CampaignID(c.p, c.r)
		if !ok || got != c.want {
			t.Errorf("%s: got %q %v", c.p, got, ok)
		}
	}
	if _, ok := CampaignID(MetaAds, Result{Text: "error: boom"}); ok {
		t.Error("garbage accepted")
	}
}

func TestReadBack(t *testing.T) {
	google := Result{Data: []any{
		map[string]any{"campaign.id": "555", "campaign.status": "PAUSED", "campaign_budget.amount_micros": "50000001"},
		map[string]any{"_note": "x"},
	}}
	o := ReadBack(GoogleAds, "555", "USD", google)
	if !o.Found || !o.Paused || o.Active || !o.HasDaily || o.DailyMinor != 5001 || o.HasLifetime {
		t.Fatalf("%+v", o)
	}
	nested := Result{Data: []any{map[string]any{"campaign": map[string]any{"id": json.Number("555"), "status": "ENABLED"}}}}
	if o := ReadBack(GoogleAds, "555", "USD", nested); !o.Found || !o.Active {
		t.Fatalf("%+v", o)
	}
	meta := Result{Text: `[{"id":"1","status":"ACTIVE","daily_budget":"5000"},{"id":"2","status":"PAUSED","lifetime_budget":"90000"}]`}
	if o := ReadBack(MetaAds, "2", "USD", meta); !o.Found || !o.Paused || o.LifetimeMinor != 90000 || o.HasDaily {
		t.Fatalf("%+v", o)
	}
	if o := ReadBack(MetaAds, "3", "USD", meta); o.Found {
		t.Fatal("found missing campaign")
	}
	reddit := Result{Data: map[string]any{"campaigns": []any{map[string]any{"id": "r1", "status": "CAMPAIGN_PAUSED", "configured_status": "ACTIVE", "daily_budget_micro": 25000000}}}}
	if o := ReadBack(RedditAds, "r1", "USD", reddit); !o.Active || o.DailyMinor != 2500 {
		t.Fatalf("%+v", o)
	}
	li := Result{Data: map[string]any{"id": 777, "status": "PAUSED", "daily_budget": map[string]any{"amount": "50.001", "currency_code": "USD"}}}
	if o := ReadBack(LinkedInAds, "urn:li:sponsoredCampaign:777", "USD", li); !o.Paused || o.DailyMinor != 5001 {
		t.Fatalf("%+v", o)
	}
	oa := Result{Data: map[string]any{"id": "cmpn_1", "status": "active", "lifetime_spend_limit_micros": 1000000}}
	if o := ReadBack(OpenAIAds, "cmpn_1", "JPY", oa); !o.Active || o.LifetimeMinor != 1 {
		t.Fatalf("%+v", o)
	}
	x := Result{Data: []any{map[string]any{"id": "x1", "entity_status": "PAUSED"}}}
	if o := ReadBack(XAds, "x1", "USD", x); !o.Paused || o.HasDaily {
		t.Fatalf("%+v", o)
	}
}

// A zero budget read back is a limit the platform does not set, never a
// bound: a daily budget with a zero lifetime budget is daily-only, so it
// needs an end date the platform enforces.
func TestReadBackZeroBudgetIsUnset(t *testing.T) {
	meta := Result{Text: `[{"id":"2","status":"PAUSED","daily_budget":"100","lifetime_budget":"0","currency":"USD"}]`}
	o := ReadBack(MetaAds, "2", "USD", meta)
	if !o.HasDaily || o.HasLifetime {
		t.Fatalf("%+v", o)
	}
	if got := ActivationBound(MetaAds, o, today, "USD", 500, 500, 0); !strings.Contains(got, "enforces no end date") {
		t.Fatalf("a zero lifetime budget bounded a Meta daily budget: %q", got)
	}
	google := Result{Data: []any{map[string]any{"campaign.id": "5", "campaign_budget.amount_micros": "1000000", "campaign.end_date": day(4).Format(dateLayout), "customer.currency_code": "USD"}}}
	o = ReadBack(GoogleAds, "5", "USD", google)
	if got := ActivationBound(GoogleAds, o, today, "USD", 500, 500, 0); got != "" {
		t.Fatalf("a daily budget with an end date the platform enforces: %q", got)
	}
	none := Result{Data: []any{map[string]any{"campaign.id": "5", "campaign_budget.amount_micros": "0"}}}
	if o := ReadBack(GoogleAds, "5", "USD", none); o.HasDaily || ActivationBound(GoogleAds, o, today, "USD", 500, 500, 0) == "" {
		t.Fatalf("a zero daily budget: %+v", o)
	}
	cur := Result{Data: []any{map[string]any{"campaign.id": "5", "campaign_budget.amount_micros": "1000000", "customer.currency_code": "eur"}}}
	if o := ReadBack(GoogleAds, "5", "USD", cur); o.Currency != "EUR" {
		t.Fatalf("currency: %+v", o)
	}
}

// The end date Activate checks is the platform's, read back in each
// platform's form; one Reliant cannot read is not had.
func TestReadBackEndDate(t *testing.T) {
	end := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		p    Platform
		id   string
		camp map[string]any
		want bool
	}{
		{"google date time", GoogleAds, "555", map[string]any{"campaign.id": "555", "campaign.end_date_time": "2026-11-20 23:59:59"}, true},
		{"google nested date", GoogleAds, "555", map[string]any{"campaign": map[string]any{"id": "555", "end_date": "2026-11-20"}}, true},
		{"openai end instant: midnight after the last day", OpenAIAds, "c1", map[string]any{"id": "c1", "end_time": float64(end.AddDate(0, 0, 1).Unix())}, true},
		{"linkedin run schedule millis", LinkedInAds, "7", map[string]any{"id": 7, "runSchedule": map[string]any{"end": float64(end.Add(12 * time.Hour).UnixMilli())}}, true},
		{"none", GoogleAds, "555", map[string]any{"campaign.id": "555"}, false},
		{"unreadable", GoogleAds, "555", map[string]any{"campaign.id": "555", "campaign.end_date": "soon"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o := ReadBack(c.p, c.id, "USD", Result{Data: []any{c.camp}})
			if !o.Found || o.HasEnd != c.want || (c.want && !o.EndsOn.Equal(end)) {
				t.Fatalf("%+v", o)
			}
		})
	}
	if _, args := ReadBackCall(GoogleAds, "1", "555"); !strings.Contains(args["query"].(string), "campaign.end_date_time") ||
		!strings.Contains(args["query"].(string), "customer.currency_code") {
		t.Fatal("the Google read-back must ask for the end date and the currency")
	}
}

// Activate holds a campaign to the caps by what the platform reports, never
// by the draft: a daily budget raised on the platform, or an end date
// removed or moved, is refused; what earlier runs could have spent comes
// off the lifetime cap first.
func TestActivationBound(t *testing.T) {
	daily := func(minor int64, end *time.Time) Observed {
		o := Observed{Found: true, Paused: true, HasDaily: true, DailyMinor: minor, Currency: "USD"}
		if end != nil {
			o.EndsOn, o.HasEnd = *end, true
		}
		return o
	}
	cases := []struct {
		name             string
		p                Platform
		obs              Observed
		spent            int64
		blocked, message string
	}{
		{"daily within the cap to its end", GoogleAds, daily(100, day(4)), 0, "", ""},
		{"daily raised on the platform", GoogleAds, daily(500, day(4)), 0, "x", "more than the 500"},
		{"end date removed on the platform", GoogleAds, daily(100, nil), 0, "x", "did not include an end date"},
		{"end date moved later on the platform", LinkedInAds, daily(100, day(30)), 0, "x", "31 days"},
		{"earlier runs leave less", OpenAIAds, daily(100, day(4)), 200, "x", "the 300 the lifetime cap leaves"},
		{"earlier runs leave enough", OpenAIAds, daily(60, day(4)), 200, "", ""},
		{"already ended", GoogleAds, daily(100, day(-1)), 0, "x", "ended on"},
		{"daily on a platform with no end date", MetaAds, daily(100, day(4)), 0, "x", "enforces no end date"},
		{"lifetime only within the daily cap", MetaAds, Observed{HasLifetime: true, LifetimeMinor: 500, Currency: "USD"}, 0, "", ""},
		{"lifetime only above the daily cap", MetaAds, Observed{HasLifetime: true, LifetimeMinor: 501, Currency: "USD"}, 0, "x", "one day"},
		{"lifetime after earlier runs", MetaAds, Observed{HasLifetime: true, LifetimeMinor: 400, Currency: "USD"}, 200, "x", "the lifetime cap leaves"},
		{"daily and lifetime", OpenAIAds, Observed{HasDaily: true, DailyMinor: 500, HasLifetime: true, LifetimeMinor: 500, Currency: "USD"}, 0, "", ""},
		{"no budget above zero", GoogleAds, Observed{Found: true, Paused: true, Currency: "USD"}, 0, "x", "no budget above zero"},
		{"budget in another currency", GoogleAds, func() Observed { o := daily(100, day(4)); o.Currency = "EUR"; return o }(), 0, "x", "in EUR, not the USD"},
		{"budget currency not reported", GoogleAds, func() Observed { o := daily(100, day(4)); o.Currency = ""; return o }(), 0, "x", "did not say which currency"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ActivationBound(c.p, c.obs, today, "USD", 500, 500, c.spent)
			if (got != "") != (c.blocked != "") || !strings.Contains(got, c.message) {
				t.Fatalf("got %q", got)
			}
		})
	}
}

func TestResultsCall(t *testing.T) {
	from, to := today, today.AddDate(0, 0, 6)
	_, g := ResultsCall(GoogleAds, "1", "555", from, to)
	if !strings.Contains(g["query"].(string), "campaign.id = 555 AND segments.date BETWEEN '2026-11-10' AND '2026-11-16'") {
		t.Fatal(g)
	}
	_, g = ResultsCall(GoogleAds, "1", "5 OR 1=1", from, to)
	if !strings.Contains(g["query"].(string), "campaign.id = 511 ") {
		t.Fatal(g)
	}
	a, m := ResultsCall(MetaAds, "act_1", "9", from, to)
	if a != "cogny/meta_ads_get_insights@1" || m["time_increment"] != "1" || m["campaign_id"] != "9" || m["time_range_until"] != "2026-11-16" {
		t.Fatal(m)
	}
	_, x := ResultsCall(XAds, "a", "x1", from, to)
	if x["end_time"] != "2026-11-17T00:00:00Z" || x["granularity"] != "DAY" {
		t.Fatal(x)
	}
	_, o := ResultsCall(OpenAIAds, "", "cmpn_1", from, to)
	if o["entity_id"] != "cmpn_1" || o["time_granularity"] != "daily" {
		t.Fatal(o)
	}
	_, l := ResultsCall(LinkedInAds, "a", "7", from, to)
	if l["time_granularity"] != "DAILY" || !reflect.DeepEqual(l["campaign_ids"], []any{"7"}) {
		t.Fatal(l)
	}
	_, r := ResultsCall(RedditAds, "a", "r1", from, to)
	if r["level"] != "campaign" || r["time_granularity"] != "DAY" {
		t.Fatal(r)
	}
	for _, p := range Platforms() {
		if a, _ := ReadBackCall(p, "a", "c"); a == "" {
			t.Fatal(p)
		}
	}
}

func TestParseResults(t *testing.T) {
	from, to := today, today.AddDate(0, 0, 1)
	d0, d1 := today, today.AddDate(0, 0, 1)
	cases := []struct {
		p    Platform
		cur  string
		r    Result
		want []Day
	}{
		{GoogleAds, "USD", Result{Data: []any{
			map[string]any{"segments.date": "2026-11-10", "campaign.id": "555", "metrics.cost_micros": "1234567", "metrics.impressions": "100", "metrics.clicks": "4", "metrics.conversions": 1.5},
			map[string]any{"segments.date": "2026-11-09", "campaign.id": "555", "metrics.cost_micros": "1"},
			map[string]any{"_note": "no rows", "_date_range": map[string]any{"start": "x"}},
		}}, []Day{{Date: d0, SpendMinor: 123, Impressions: 100, Clicks: 4, Conversions: 1.5}}},
		{MetaAds, "USD", Result{Text: `[{"campaign_id":"9","date_start":"2026-11-10","date_stop":"2026-11-10","spend":"12.345","impressions":"10","clicks":"1"},
			{"campaign_id":"9","date_start":"2026-11-11","spend":"0.50","impressions":"3","clicks":"0"},
			{"campaign_id":"8","date_start":"2026-11-11","spend":"99","impressions":"3","clicks":"0"}]`},
			[]Day{{Date: d0, SpendMinor: 1235, Impressions: 10, Clicks: 1}, {Date: d1, SpendMinor: 50, Impressions: 3}}},
		{OpenAIAds, "USD", Result{Data: map[string]any{"data": []any{map[string]any{"readable_time": "2026-11-11", "campaign_id": "cmpn_1", "spend": 3.2, "impressions": 40, "clicks": 2}}, "notes": []any{}}},
			[]Day{{Date: d1, SpendMinor: 320, Impressions: 40, Clicks: 2}}},
		{LinkedInAds, "USD", Result{Data: map[string]any{"currency": "USD", "elements": []any{map[string]any{"campaign_id": "7", "date_range": map[string]any{"start": map[string]any{"year": 2026, "month": 11, "day": 10}}, "cost_in_local_currency": 7.005, "impressions": 70, "clicks": 7, "conversions": 1}}}},
			[]Day{{Date: d0, SpendMinor: 701, Impressions: 70, Clicks: 7, Conversions: 1}}},
		{RedditAds, "USD", Result{Data: []any{map[string]any{"campaign_id": "r1", "date": "2026-11-10T00:00:00Z", "spend": 197.91, "impressions": 1000, "clicks": 9}}},
			[]Day{{Date: d0, SpendMinor: 19791, Impressions: 1000, Clicks: 9}}},
		{XAds, "JPY", Result{Data: map[string]any{"timezone": "Asia/Tokyo", "data": []any{map[string]any{"id": "x1", "dates": []any{"2026-11-10", "2026-11-11"},
			"id_data": []any{map[string]any{"metrics": map[string]any{"billed_charge_local_micro": []any{1500000, nil}, "impressions": []any{10, 0}, "clicks": []any{1, nil}}}}},
			map[string]any{"id": "other", "dates": []any{"2026-11-10"}, "id_data": []any{map[string]any{"metrics": map[string]any{"billed_charge_local_micro": []any{9e9}}}}}}}},
			[]Day{{Date: d0, SpendMinor: 2, Impressions: 10, Clicks: 1}, {Date: d1}}},
	}
	for _, c := range cases {
		t.Run(string(c.p), func(t *testing.T) {
			id := map[Platform]string{GoogleAds: "555", MetaAds: "9", OpenAIAds: "cmpn_1", LinkedInAds: "7", RedditAds: "r1", XAds: "x1"}[c.p]
			got, err := ParseResults(c.p, id, c.cur, from, to, c.r)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %+v\nwant %+v", got, c.want)
			}
		})
	}
	for _, p := range Platforms() {
		for _, r := range []Result{{Text: "Internal error"}, {Data: map[string]any{"error": "boom"}}, {Data: []any{map[string]any{"spend": "1"}}}} {
			if _, err := ParseResults(p, "1", "USD", from, to, r); err == nil {
				t.Errorf("%s: garbage %+v accepted", p, r)
			}
		}
	}
	if _, err := ParseResults(MetaAds, "9", "USD", from, to, Result{Data: []any{map[string]any{"date_start": "2026-11-10", "spend": "abc"}}}); err == nil {
		t.Error("bad spend accepted")
	}
}

func TestMinorExponent(t *testing.T) {
	if MinorExponent("JPY") != 0 || MinorExponent("KWD") != 3 || MinorExponent("USD") != 2 {
		t.Fatal("exponents")
	}
}

// TestCreateKeysMatchCogny checks the hard-coded create argument sets
// against Cogny's tool schemas when ADSPEC_COGNY_TOOLS_JSON names a
// tools.json export (CI has none).
func TestCreateKeysMatchCogny(t *testing.T) {
	path := os.Getenv("ADSPEC_COGNY_TOOLS_JSON")
	if path == "" {
		t.Skip("ADSPEC_COGNY_TOOLS_JSON not set")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Skipf("no tools.json: %v", err)
	}
	var tools []struct {
		Name        string `json:"name"`
		InputSchema struct {
			Required   []string       `json:"required"`
			Properties map[string]any `json:"properties"`
		} `json:"inputSchema"`
	}
	if err := json.Unmarshal(b, &tools); err != nil {
		t.Fatal(err)
	}
	vendor := map[Platform]string{GoogleAds: "Google_Ads", MetaAds: "Meta_Ads", OpenAIAds: "OpenAI_Ads", XAds: "X_Ads", LinkedInAds: "LinkedIn_Ads", RedditAds: "Reddit_Ads"}
	for _, p := range Platforms() {
		name := "mcp__" + vendor[p] + "__tool_create_campaign"
		i := slices.IndexFunc(tools, func(x struct {
			Name        string `json:"name"`
			InputSchema struct {
				Required   []string       `json:"required"`
				Properties map[string]any `json:"properties"`
			} `json:"inputSchema"`
		}) bool {
			return x.Name == name
		})
		if i < 0 {
			t.Fatalf("%s missing", name)
		}
		var keys []string
		for k := range tools[i].InputSchema.Properties {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		want := slices.Sorted(slices.Values(specs[p].createKeys))
		if !slices.Equal(keys, want) {
			t.Errorf("%s keys: tools.json %v, adspec %v", p, keys, want)
		}
		req := slices.Sorted(slices.Values(tools[i].InputSchema.Required))
		if !slices.Equal(req, slices.Sorted(slices.Values(specs[p].required))) {
			t.Errorf("%s required: tools.json %v, adspec %v", p, req, specs[p].required)
		}
	}
}
