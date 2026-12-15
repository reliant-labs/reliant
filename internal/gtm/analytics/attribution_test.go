// Copyright (c) 2026 Reliant Labs

package analytics

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/dashspec"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	obsv1 "github.com/reliant-labs/reliant/gen/controlplane/services/observability/v1"
	"github.com/reliant-labs/reliant/internal/gtm"
)

// attributionQueries are campaign_attribution's golden inputs, apart from
// sqlQueries: it reads the visitor and user keys, inside distinct counts
// only (TestAttributionReadsIdentifiersOnlyInsideItsCounts).
var attributionQueries = map[string]gtm.AnalyticsQuery{
	"campaign_attribution": {
		Template: gtm.AnalyticsCampaignAttribution, Campaigns: []string{"launch", "spring-launch"}, Contents: []string{"01JITEM1", "01JITEM2"},
		Events: gtm.DefaultSignupEvents, From: from, To: to, Limit: 50,
	},
}

func TestAttributionGoldenSQL(t *testing.T) {
	for name, q := range attributionQueries {
		require.NoError(t, validate(tenantZero, q))
		got := buildSQL(q) + "\n"
		path := filepath.Join("testdata", name+".sql")
		if *update {
			require.NoError(t, os.WriteFile(path, []byte(got), 0o644))
		}
		want, err := os.ReadFile(path)
		require.NoError(t, err, "read golden (go test -update to write it)")
		assert.Equal(t, string(want), got, "SQL differs from %s", path)
		require.NoError(t, dashspec.CheckSQL(buildSQL(q)), "the control plane's sql panel guard")
	}
}

// The visitor and user keys appear only inside the two distinct counts, the
// counts are compared with k=3 for what is shown and what is hidden, both
// reads carry the environment scope, and nothing returned names a key.
func TestAttributionReadsIdentifiersOnlyInsideItsCounts(t *testing.T) {
	sql := buildSQL(attributionQueries["campaign_attribution"])
	assert.Equal(t, 2, strings.Count(sql, "FROM product_events"))
	assert.Equal(t, 2, strings.Count(sql, "WHERE "+scope), "each read is scoped to the window and the environments")
	rest := strings.ReplaceAll(sql, scope, "")
	assert.Equal(t, 1, strings.Count(rest, visitorDayExpr))
	assert.Equal(t, 1, strings.Count(rest, signupUsersExpr))
	rest = strings.Replace(strings.Replace(rest, visitorDayExpr, "", 1), signupUsersExpr, "", 1)
	// The rows that may be counted at all: page views from a visitor, never a bot.
	rest = strings.Replace(rest, "(DayVisitor != '' OR VisitorId != '')", "", 1)
	for _, banned := range []string{"UserId", "DayVisitor", "VisitorId", "SessionId", "EnvId", "OrgId"} {
		assert.NotContains(t, rest, banned, "outside the counts")
	}
	outer := sql[strings.Index(sql, ")\nSELECT ")+2:]
	outer = outer[:strings.Index(outer, "\n")]
	assert.Equal(t, "SELECT kind, campaign, content, source, visitors, signups, visitors_hidden, signups_hidden, n_groups, hidden_groups FROM (", outer)
	for _, rule := range []string{"WHERE vd >= 3 OR su >= 3", "if(vd >= 3, vd, toUInt64(0))", "if(su >= 3, su, toUInt64(0))", "countIf(vd >= 3 OR su >= 3) AS n_groups", "countIf(NOT (vd >= 3 OR su >= 3)) AS hidden_groups"} {
		assert.Contains(t, sql, rule)
	}
	assert.Contains(t, sql, "Props['utm_campaign'] IN ('launch', 'spring-launch')", "only the campaigns named")
	assert.Contains(t, sql, "Props['utm_content'] IN ('01JITEM1', '01JITEM2')", "only the contents named come back as they are")
}

func TestAttributionValidation(t *testing.T) {
	base := attributionQueries["campaign_attribution"]
	for name, mut := range map[string]func(*gtm.AnalyticsQuery){
		"no campaign":              func(q *gtm.AnalyticsQuery) { q.Campaigns = nil },
		"a key that is no slug":    func(q *gtm.AnalyticsQuery) { q.Campaigns = []string{"Launch!"} },
		"a quote in a content":     func(q *gtm.AnalyticsQuery) { q.Contents = []string{"a'b"} },
		"too many campaigns":       func(q *gtm.AnalyticsQuery) { q.Campaigns = make([]string, gtm.MaxAttributionCampaigns+1) },
		"a window over 30 days":    func(q *gtm.AnalyticsQuery) { q.From = q.To.AddDate(0, 0, -31) },
		"campaigns on another":     func(q *gtm.AnalyticsQuery) { q.Template = gtm.AnalyticsEventCounts },
		"no sign-up event":         func(q *gtm.AnalyticsQuery) { q.Events = nil },
		"a bad sign-up event":      func(q *gtm.AnalyticsQuery) { q.Events = []string{"a b"} },
		"a limit over the maximum": func(q *gtm.AnalyticsQuery) { q.Limit = gtm.MaxAnalyticsRows + 1 },
	} {
		q := base
		q.Campaigns, q.Contents, q.Events = append([]string(nil), base.Campaigns...), append([]string(nil), base.Contents...), append([]string(nil), base.Events...)
		mut(&q)
		assert.Error(t, validate(tenantZero, q), name)
	}
	t.Run("the default sign-up events", func(t *testing.T) {
		q := base
		q.Events = nil
		assert.Equal(t, gtm.DefaultSignupEvents, q.Resolve(to).Events)
	})
}

func TestDecodeAttribution(t *testing.T) {
	q := attributionQueries["campaign_attribution"]
	cols := []string{visitorsColumn, signupsColumn, visitorsHiddenColumn, signupsHiddenColumn, groupsColumn, hiddenColumn}
	row := func(kind, campaign, content, source string, v ...float64) *obsv1.PanelTableRow {
		return &obsv1.PanelTableRow{Group: map[string]string{kindColumn: kind, campaignColumn: campaign, contentColumn: content, sourceColumn: source}, Values: v}
	}
	resp := &obsv1.QueryPanelResponse{Kind: "sql", Draw: "table", Columns: cols, Rows: []*obsv1.PanelTableRow{
		row(kindGroup, "launch", "step-1", "email", 0, 4, 1, 0, 0, 0),
		row(kindGroup, "launch", "01JITEM1", "alice@example.com", 9, 0, 0, 1, 0, 0),
		row(kindSummary, "", "", "", 0, 0, 0, 0, 2, 5),
	}}
	res, err := decode(q, resp)
	require.NoError(t, err)
	require.Len(t, res.Rows, 2)
	assert.Equal(t, gtm.AnalyticsRow{Campaign: "launch", Content: "01JITEM1", Source: Redacted, Visitors: 9, Count: 9, Hidden: gtm.HiddenSignups}, res.Rows[0], "an identifier-shaped source is redacted")
	assert.Equal(t, gtm.AnalyticsRow{Campaign: "launch", Content: "step-1", Source: "email", Signups: 4, Hidden: gtm.HiddenVisitors}, res.Rows[1])
	assert.Equal(t, 7, res.HiddenGroups, "the hidden groups and the withheld counts")

	t.Run("a campaign the query did not name is refused", func(t *testing.T) {
		bad := &obsv1.QueryPanelResponse{Columns: cols, Rows: []*obsv1.PanelTableRow{row(kindGroup, "elsewhere", "", "x", 5, 0, 0, 0, 0, 0), row(kindSummary, "", "", "", 0, 0, 0, 0, 1, 0)}}
		_, err := decode(q, bad)
		assert.Error(t, err)
	})
	t.Run("a content the query did not name is redacted when it looks like an id", func(t *testing.T) {
		odd := &obsv1.QueryPanelResponse{Columns: cols, Rows: []*obsv1.PanelTableRow{row(kindGroup, "launch", "bob@example.com", "x", 5, 0, 0, 0, 0, 0), row(kindSummary, "", "", "", 0, 0, 0, 0, 1, 0)}}
		res, err := decode(q, odd)
		require.NoError(t, err)
		assert.Equal(t, Redacted, res.Rows[0].Content)
	})
	t.Run("no summary is a bad answer", func(t *testing.T) {
		_, err := decode(q, &obsv1.QueryPanelResponse{Columns: cols})
		assert.Error(t, err)
	})
}
