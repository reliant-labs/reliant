// Copyright (c) 2025 Reliant Labs

package reliantcloud_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
)

// orgTriggers is the org's reliant_cloud triggers, as the store lists them.
type orgTriggers struct {
	byOrg map[string][]*core.Trigger
	err   error
	asked []string
	mu    sync.Mutex
}

func (o *orgTriggers) ListOrgIntegrationTriggers(_ context.Context, integration, orgID string) ([]*core.Trigger, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.asked = append(o.asked, integration+"/"+orgID)
	return o.byOrg[orgID], o.err
}

// polls records each early poll asked for, per trigger.
type polls struct {
	mu   sync.Mutex
	got  map[string]int
	fail map[string]bool
}

func (p *polls) PollNow(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fail[id] {
		return errors.New("schedule not found")
	}
	p.got[id]++
	return nil
}

func (p *polls) count(id string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.got[id]
}

func cloudTrigger(t *testing.T, id string, events ...string) *core.Trigger {
	t.Helper()
	raw, err := json.Marshal(core.IntegrationConfig{Integration: reliantcloud.ID, Events: events})
	require.NoError(t, err)
	return &core.Trigger{ID: id, Kind: core.TriggerKindIntegration, Enabled: true, Config: raw}
}

// A ring polls the org's platform-event triggers now, and nothing else: a
// trigger on vulnerability.found alone keeps its interval, another org's
// triggers are never read, and a trigger whose schedule refuses does not
// stop the others.
func TestDoorbellPollsTheOrgsPlatformEventTriggers(t *testing.T) {
	t.Parallel()
	store := &orgTriggers{byOrg: map[string][]*core.Trigger{
		"org-acme": {
			cloudTrigger(t, "verdicts", "release.health_verdict"),
			cloudTrigger(t, "vulns", reliantcloud.EventVulnerabilityFound),
			cloudTrigger(t, "gone", "issue.*"),
			cloudTrigger(t, "issues", "issue.*"),
		},
		"org-other": {cloudTrigger(t, "theirs", "release.*")},
	}}
	p := &polls{got: map[string]int{}, fail: map[string]bool{"gone": true}}
	bell := reliantcloud.NewDoorbell(store, p).WithWindow(time.Millisecond)

	bell.Ring("org-acme")
	testkit.Eventually(t, "the org's platform-event triggers are polled", func() bool {
		return p.count("verdicts") == 1 && p.count("issues") == 1
	})
	assert.Zero(t, p.count("vulns"), "the doorbell is the log's; the vulnerability feed keeps its interval")
	assert.Zero(t, p.count("theirs"))
	store.mu.Lock()
	assert.Equal(t, []string{"reliant_cloud/org-acme"}, store.asked)
	store.mu.Unlock()
}

// A burst of rings coalesces: the first polls at once, the rest make one
// more poll after the window, so a poll that read the log just before the
// last event is always followed by one that reads it.
func TestDoorbellCoalescesABurstAndNeverDropsTheLastRing(t *testing.T) {
	t.Parallel()
	store := &orgTriggers{byOrg: map[string][]*core.Trigger{"org-acme": {cloudTrigger(t, "verdicts", "release.*")}}}
	p := &polls{got: map[string]int{}}
	bell := reliantcloud.NewDoorbell(store, p).WithWindow(200 * time.Millisecond)

	for range 50 {
		bell.Ring("org-acme")
	}
	testkit.Eventually(t, "the trailing poll after the window", func() bool { return p.count("verdicts") == 2 })
	assert.Equal(t, 2, p.count("verdicts"), "fifty rings, two polls")

	// Once the window has passed with no ring, the next ring polls at once.
	testkit.Eventually(t, "the org's window closes", func() bool {
		bell.Ring("org-acme")
		return p.count("verdicts") >= 3
	})
}

// A store that cannot list the org's triggers costs that ring, and the
// doorbell keeps answering later ones.
func TestDoorbellSurvivesAFailedListing(t *testing.T) {
	t.Parallel()
	store := &orgTriggers{err: errors.New("db down")}
	p := &polls{got: map[string]int{}}
	bell := reliantcloud.NewDoorbell(store, p).WithWindow(time.Millisecond)
	bell.Ring("org-acme")
	testkit.Eventually(t, "the failed ring is done", func() bool {
		store.mu.Lock()
		defer store.mu.Unlock()
		return len(store.asked) == 1
	})
	store.mu.Lock()
	store.err = nil
	store.byOrg = map[string][]*core.Trigger{"org-acme": {cloudTrigger(t, "verdicts", "release.*")}}
	store.mu.Unlock()
	testkit.Eventually(t, "a later ring polls", func() bool {
		bell.Ring("org-acme")
		return p.count("verdicts") >= 1
	})
}
