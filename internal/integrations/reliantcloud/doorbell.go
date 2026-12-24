// Copyright (c) 2025 Reliant Labs

package reliantcloud

import (
	"context"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// The doorbell: control-plane rings it after an org's platform event commits
// (POST /internal/triggers/platform-events/notify, internal-service
// authenticated), and Reliant polls that org's platform-event triggers now
// instead of at their next interval. It carries the org and nothing Reliant
// acts on beyond it: the poll reads the log with each trigger's own
// credential, from its own cursor, so a ring that is lost costs latency, one
// that is forged or repeated costs a poll, and neither can deliver or skip an
// event.
//
// The org is the trigger's (triggers.org_id, control-plane's id). A trigger
// written before orgs (no org) is not rung; its interval still polls it.
//
// Rings coalesce per org: the first polls at once, and any that arrive while
// that is in flight or within ringWindow after it make one more poll at the
// window's end, so a burst of events is a few polls, not one per event. Each
// poll is a Temporal trigger of the schedule with a buffered overlap
// (triggers.Syncer.PollNow), so a poll already running is followed by one
// that sees what it missed.

// DefaultRingWindow is how long a ring's polls coalesce the rings after it.
const DefaultRingWindow = 2 * time.Second

// ringTimeout bounds one ring's reads and schedule triggers.
const ringTimeout = 30 * time.Second

// OrgTriggers lists the enabled triggers of an integration in an org whose
// connection is live. store.TriggerExtStore satisfies it.
type OrgTriggers interface {
	ListOrgIntegrationTriggers(ctx context.Context, integration, orgID string) ([]*core.Trigger, error)
}

// Polls asks a polled trigger's schedule for one poll now. *triggers.Syncer
// satisfies it.
type Polls interface {
	PollNow(ctx context.Context, triggerID string) error
}

// Doorbell turns control-plane's rings into early polls. The API's HTTP
// routes build it, beside the handler that rings it.
type Doorbell struct {
	triggers OrgTriggers
	polls    Polls
	window   time.Duration

	mu sync.Mutex
	// ringing holds the orgs with a poll in flight or a window open.
	ringing map[string]*ringState
}

type ringState struct{ again bool }

// NewDoorbell builds a doorbell over the org's triggers and their schedules.
func NewDoorbell(t OrgTriggers, p Polls) *Doorbell {
	return &Doorbell{triggers: t, polls: p, window: DefaultRingWindow, ringing: map[string]*ringState{}}
}

// WithWindow sets how long a ring's polls coalesce the rings after it.
func (d *Doorbell) WithWindow(w time.Duration) *Doorbell {
	d.window = w
	return d
}

// Ring asks for an early poll of orgID's platform-event triggers. It returns
// at once; the polls are asked for in the background.
func (d *Doorbell) Ring(orgID string) {
	d.mu.Lock()
	if st, ok := d.ringing[orgID]; ok {
		st.again = true
		d.mu.Unlock()
		return
	}
	st := &ringState{}
	d.ringing[orgID] = st
	d.mu.Unlock()
	go d.serve(orgID, st)
}

// serve polls orgID now, then once more after each window a ring arrived in.
func (d *Doorbell) serve(orgID string, st *ringState) {
	for {
		d.pollOrg(orgID)
		timer := time.NewTimer(d.window)
		<-timer.C
		d.mu.Lock()
		if !st.again {
			delete(d.ringing, orgID)
			d.mu.Unlock()
			return
		}
		st.again = false
		d.mu.Unlock()
	}
}

// pollOrg asks each of orgID's reliant_cloud triggers that follows a
// platform event type for a poll now. A trigger that follows only
// vulnerability.found is left to its interval: the doorbell is the log's.
func (d *Doorbell) pollOrg(orgID string) {
	ctx, cancel := context.WithTimeout(context.Background(), ringTimeout)
	defer cancel()
	list, err := d.triggers.ListOrgIntegrationTriggers(ctx, ID, orgID)
	if err != nil {
		logging.WarnContext(ctx, "[platform-events-doorbell] could not list the org's Reliant Cloud triggers; their intervals still poll them", "org_id", orgID, "error", err)
		return
	}
	asked := 0
	for _, t := range list {
		cfg, err := triggers.IntegrationConfigFor(t)
		if err != nil {
			continue
		}
		if _, follows := platformQueryFor(cfg); !follows {
			continue
		}
		if err := d.polls.PollNow(ctx, t.ID); err != nil {
			logging.WarnContext(ctx, "[platform-events-doorbell] could not ask a trigger for an early poll; its interval still polls it", "org_id", orgID, "trigger_id", t.ID, "error", err)
			continue
		}
		asked++
	}
	logging.DebugContext(ctx, "[platform-events-doorbell] rang", "org_id", orgID, "polls", asked)
}
