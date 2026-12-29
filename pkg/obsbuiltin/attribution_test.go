package obsbuiltin

import (
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/obsquery"
)

// campaignResults is the kind of read AttributionCTEs exists for: each
// campaign's visitor-days and the sign-ups credited to them.
const campaignResults = `
SELECT utm_campaign, sum(visitors) AS visitors, sum(signups) AS signups FROM (
  SELECT utm_campaign, count() AS visitors, 0 AS signups FROM first WHERE utm_campaign != '' GROUP BY utm_campaign
  UNION ALL
  SELECT f.utm_campaign AS utm_campaign, 0 AS visitors, count() AS signups FROM ` + AttributedSignupsJoin + `
  WHERE f.utm_campaign != '' GROUP BY utm_campaign)
GROUP BY utm_campaign ORDER BY utm_campaign`

func TestAttributionCTEsForActivity(t *testing.T) {
	for _, activity := range []obsquery.Activity{
		{},
		{ExcludeUserIDs: []string{"staff"}},
		{ExcludeUsersWith: []string{"internal_user"}},
		{ExcludeUserIDs: []string{"staff"}, ExcludeUsersWith: []string{"internal_user"}},
	} {
		in := Input{Analytics: &Analytics{Channels: []ChannelRule{{Source: "partner", Channel: "Partners"}}}, Activity: activity}
		clause := BrowserAttributionCTEsFor(in)
		if !strings.HasPrefix(panel(t, Acquisition(in), "campaigns").SQL, clause) {
			t.Errorf("activity %+v: campaign read differs from Acquisition", activity)
		}
		if activity.IsZero() && clause != BrowserAttributionCTEs(in.Analytics.Channels) {
			t.Error("zero activity changed the default attribution fragment")
		}
		end := time.Date(2026, 3, 16, 12, 0, 0, 0, time.UTC)
		sc := obsquery.Scope{Start: end.Add(-30 * 24 * time.Hour), End: end, Database: "t_org_a", EnvRestricted: true, EnvIDs: []string{"e1"}}
		if _, err := (obsquery.SQLPanel{Scope: sc, SQL: clause + campaignResults, StepSeconds: 86400}).Compile(); err != nil {
			t.Fatalf("activity %+v: compile: %v", activity, err)
		}
	}
}

// The exported clause is the Acquisition dashboard's own, so a product's
// read and the dashboard count alike, and it compiles into a sql panel.
func TestAttributionCTEsAreTheDashboards(t *testing.T) {
	rules := []ChannelRule{{Source: "partner", Medium: "referral", Channel: "Partners"}}
	clause := BrowserAttributionCTEs(rules)
	if !strings.HasPrefix(clause, "WITH ") {
		t.Fatalf("not a WITH clause: %.40s", clause)
	}
	in := Input{Project: "shop", Web: true, Analytics: &Analytics{Channels: rules}}
	campaigns := panel(t, Acquisition(in), "campaigns")
	if !strings.HasPrefix(campaigns.SQL, clause) {
		t.Errorf("the Acquisition dashboard's campaigns panel does not start with AttributionCTEs")
	}
	for _, cte := range []string{"first AS (", "su_h AS (", "argMin(campaign, start) AS utm_campaign", "argMin(content, start) AS utm_content"} {
		if !strings.Contains(clause, cte) {
			t.Errorf("AttributionCTEs lacks %q", cte)
		}
	}
	end := time.Date(2026, 3, 16, 12, 0, 0, 0, time.UTC)
	sc := obsquery.Scope{Start: end.Add(-30 * 24 * time.Hour), End: end, Database: "t_org_a", EnvRestricted: true, EnvIDs: []string{"e1"}}
	if _, err := (obsquery.SQLPanel{Scope: sc, SQL: clause + campaignResults, StepSeconds: 86400}).Compile(); err != nil {
		t.Fatalf("a read composed on AttributionCTEs does not compile as a sql panel: %v", err)
	}
}
