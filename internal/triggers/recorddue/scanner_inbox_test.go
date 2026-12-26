// Copyright (c) 2026 Reliant Labs
package recorddue_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/triggers/recorddue"
)

// lockedPage is one due row that these owners' activations fire for. It notes
// how long the scan kept the row locked.
type lockedPage struct {
	owners []string
	held   time.Duration
}

func (p *lockedPage) WithDuePRPipelinesAfter(_ context.Context, now time.Time, _ int, _ *core.PRPipeline, fn func([]core.DuePRPipeline) error) (*core.PRPipeline, error) {
	start := time.Now()
	defer func() { p.held = time.Since(start) }()
	return nil, fn([]core.DuePRPipeline{{
		Row:    &core.PRPipeline{RecordID: "rec", ProjectID: "project", NextAction: "decide", NextActionAt: &now},
		Record: &core.PRRecord{ID: "rec", Repository: "acme/app", Number: 7},
	}})
}

func (p *lockedPage) ListEnabledTriggersOfKind(context.Context, core.TriggerKind) ([]*core.Trigger, error) {
	var out []*core.Trigger
	for _, owner := range p.owners {
		out = append(out, &core.Trigger{ID: "trigger-" + owner, UserID: owner, ProjectID: "project",
			Kind: core.TriggerKindRecordDue, Enabled: true, Config: []byte(`{"table":"pr_pipeline"}`)})
	}
	return out, nil
}

type noEvents struct{}

func (noEvents) GetTriggerEventByDedupe(context.Context, core.TriggerEventKind, string) (*core.TriggerEvent, error) {
	return nil, core.ErrTriggerEventNotFound
}

// refusingIntake records every event as failed, announced as the stores do.
// Telling a user takes takes; one whose name starts with "stuck" is never told.
type refusingIntake struct {
	takes time.Duration
	told  []string
}

func (i *refusingIntake) Accept(ctx context.Context, t *core.Trigger, _ triggers.InboundEvent, _ triggers.AcceptOptions) (*triggers.AcceptResult, error) {
	triggers.AnnounceLaunchFailed(ctx, i, &core.TriggerEvent{ID: "ev", TriggerID: &t.ID, UserID: t.UserID, Outcome: core.TriggerEventFailed})
	return &triggers.AcceptResult{Outcome: core.TriggerEventFailed}, nil
}

func (i *refusingIntake) EmitUserRefetch(ctx context.Context, userID string, _ core.RefetchType, _ core.RefetchOpts) error {
	if strings.HasPrefix(userID, "stuck") {
		<-ctx.Done()
		return ctx.Err()
	}
	<-time.After(i.takes)
	i.told = append(i.told, userID)
	return nil
}

var _ chatupdates.UserRefetcher = (*refusingIntake)(nil)

// The scan announces while the page's rows are locked, so it keeps them no
// longer than a request may wait, and a stuck owner leaves most of that to the
// others.
func TestScanAnnouncesBrieflyWhileItsRowsAreLocked(t *testing.T) {
	t.Parallel()
	var others, stuck []string
	for i := range 10 {
		others, stuck = append(others, fmt.Sprintf("owner-%d", i)), append(stuck, fmt.Sprintf("stuck-%d", i))
	}
	for name, tc := range map[string]struct {
		owners, told []string
		held         time.Duration
	}{
		"one stuck owner": {append([]string{"stuck"}, others...), others, 500*time.Millisecond + 10*100*time.Millisecond},
		"nobody answers":  {stuck, nil, 2 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				page := &lockedPage{owners: tc.owners}
				intake := &refusingIntake{takes: 100 * time.Millisecond}
				fired, err := recorddue.New(recorddue.Deps{Store: page, Events: noEvents{}, Intake: intake}).Scan(context.Background())
				require.NoError(t, err)
				require.Equal(t, len(tc.owners), fired)
				require.Equal(t, tc.held, page.held)
				require.Equal(t, tc.told, intake.told)
			})
		})
	}
}
