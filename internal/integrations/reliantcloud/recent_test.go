// Copyright (c) 2025 Reliant Labs

package reliantcloud_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
	"github.com/reliant-labs/reliant/internal/triggers"
)

func (r *platformRig) recent(cfg core.IntegrationConfig, limit int) *triggers.RecentEventsResult {
	r.t.Helper()
	cfg.Integration = reliantcloud.ID
	res, err := r.poll.RecentEvents(context.Background(), triggers.RecentEventsRequest{Credential: staticCred{}, Config: cfg, Limit: limit})
	require.NoError(r.t, err)
	return res
}

func itemIDs(items []triggers.PollItem) []string {
	out := make([]string, len(items))
	for i, item := range items {
		out[i] = item.ID
	}
	return out
}

// The newest events of the trigger's types, oldest first, read back from the
// head however many other events the log holds: a preview judges what
// happened lately, not the log's first page.
func TestRecentEventsAreTheNewestOfTheTriggersTypes(t *testing.T) {
	t.Parallel()
	r := newPlatformRig(t)
	var want []string
	for i := range 300 {
		e := r.log.verdict("shop", "prod", "api", "fail")
		r.log.gate("shop", "prod", "migrations", "pass")
		if i >= 250 {
			want = append(want, "release.health_verdict:"+e.GetId())
		}
	}
	res := r.recent(verdicts(), 50)
	assert.Equal(t, want, itemIDs(res.Items), "the newest 50 verdicts, oldest first; the gates between them are not the trigger's")
	assert.False(t, res.Complete, "older verdicts exist")
	assert.Empty(t, res.Note)
	for _, call := range r.log.calls {
		if call.GetCursor() == "" {
			assert.Equal(t, int32(1), call.GetPageSize(), "from the start only the head is read; the log is never paged from its first event when the head can be stepped back")
		}
	}
}

// Only the types narrow the read. The project, environment and workload a
// trigger matches are the preview's routing to judge and explain.
func TestRecentEventsNarrowOnlyByType(t *testing.T) {
	t.Parallel()
	r := newPlatformRig(t)
	r.log.verdict("shop", "staging", "api", "fail")
	r.log.verdict("shop", "prod", "api", "fail")
	cfg := verdicts()
	cfg.Match = map[string]string{"project": "shop", "environment": "prod", "workload": "api"}

	res := r.recent(cfg, 50)
	require.Len(t, res.Items, 2, "the staging verdict is read, so the preview can say why it does not match")
	assert.True(t, res.Complete, "fewer than asked: every one the log keeps")
	last := r.lastCall()
	assert.Equal(t, []string{"release.health_verdict"}, last.GetTypes())
	assert.Empty(t, last.GetProjects())
	assert.Empty(t, last.GetEnvironments())
	assert.Empty(t, last.GetWorkloads())
	assert.False(t, last.GetIncludeIneligible(), "events forge.AgentEvents keeps from automations stay out, as a poll's do")
}

// A control plane that refuses a stepped-back cursor (the cursor is opaque by
// contract) is read forward from its oldest event, keeping the newest.
func TestRecentEventsFallBackToAForwardRead(t *testing.T) {
	t.Parallel()
	r := newPlatformRig(t)
	var all []string
	for range 120 {
		all = append(all, "release.health_verdict:"+r.log.verdict("shop", "prod", "api", "fail").GetId())
	}
	r.log.badAfer = true
	res := r.recent(verdicts(), 50)
	assert.Equal(t, all[70:], itemIDs(res.Items))
	assert.False(t, res.Complete)
}

// An empty log is a complete, empty sample.
func TestRecentEventsOfAnEmptyLog(t *testing.T) {
	t.Parallel()
	r := newPlatformRig(t)
	res := r.recent(verdicts(), 50)
	assert.Empty(t, res.Items)
	assert.True(t, res.Complete)
}

// vulnerability.found is read per project from a cursor: there is no history
// to sample, and the read says so rather than returning nothing.
func TestRecentEventsOfVulnerabilityFoundAreUnsupported(t *testing.T) {
	t.Parallel()
	r := newPlatformRig(t)
	_, err := r.poll.RecentEvents(context.Background(), triggers.RecentEventsRequest{
		Credential: staticCred{},
		Config:     core.IntegrationConfig{Integration: reliantcloud.ID, Events: []string{reliantcloud.EventVulnerabilityFound}, Match: map[string]string{"project": "shop"}},
		Limit:      50,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, triggers.ErrRecentEventsUnsupported))
}

// The poller the registry hands out (instrumented) still reads recent
// events: the preview reaches it through triggers.RecentEventsReader.
func TestThePollerIsARecentEventsReader(t *testing.T) {
	t.Parallel()
	p, err := reliantcloud.NewInstrumented(reliantcloud.Deps{BaseURL: "https://admin.reliantapi.com", Runner: clientRunner{client: http.DefaultClient}})
	require.NoError(t, err)
	var poller triggers.Poller = p
	_, ok := poller.(triggers.RecentEventsReader)
	assert.True(t, ok)
}

// The poller's cursor is a position in each followed project's feed, which
// any of the owner's tokens reads the same: a trigger moved to another
// connection, or paused and resumed, keeps it, so no alert is dropped.
func TestThePollersCursorSurvivesAConnectionChangeAndAPause(t *testing.T) {
	t.Parallel()
	p, err := reliantcloud.NewInstrumented(reliantcloud.Deps{BaseURL: "https://admin.reliantapi.com", Runner: clientRunner{client: http.DefaultClient}})
	require.NoError(t, err)
	var poller triggers.Poller = p
	_, perConnection := poller.(triggers.PerConnectionCursor)
	assert.False(t, perConnection)
	_, resumesFromPresent := poller.(triggers.ResumesFromPresent)
	assert.False(t, resumesFromPresent)
}
