// Copyright (c) 2026 Reliant Labs
package inbox

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// A machine's alert is listed in the default Inbox, in a project's scope too,
// blocks nothing, and is hidden once dismissed.
func TestListInbox_ListsMachineAlerts(t *testing.T) {
	began := time.Date(2026, 12, 26, 1, 10, 0, 0, time.UTC)
	over := began.Add(7 * time.Minute)
	dismissed := map[string]bool{}
	repo := newInflightRepo(0)
	repo.notices.ListTriggersForUserFunc = func(context.Context, core.TriggerFilters) ([]*core.Trigger, error) { return nil, nil }
	repo.items.ListDismissedInboxItemIDsFunc = func(context.Context, string, []string) (map[string]bool, error) { return dismissed, nil }
	deps := repo.deps()
	deps.MachineAlerts = &MockMachineAlerts{ListInboxMachineAlertsFunc: func(_ context.Context, userID string, endedSince time.Time) ([]core.MachineAlert, error) {
		assert.Equal(t, "user-1", userID)
		assert.WithinDuration(t, time.Now().Add(-24*time.Hour), endedSince, time.Minute)
		return []core.MachineAlert{
			{ID: "a1", DaemonID: "d1", DaemonName: "cicd", Kind: core.MachineAlertDiskSaturated, Value: 0.02, Peak: 0.28, StartedAt: began, EndedAt: &over},
			{ID: "a2", DaemonID: "d2", DaemonName: "ns5005941", Kind: core.MachineAlertDiskFull, Volume: "home", Value: 0.95, Peak: 0.96, StartedAt: began.Add(time.Hour)},
		}, nil
	}}
	svc := NewTestInbox(t, WithInboxDeps(deps))
	list := func(req *reliantv1.ListInboxRequest) (*reliantv1.ListInboxResponse, []*reliantv1.InboxItem) {
		t.Helper()
		resp, err := svc.ListInbox(userCtx(), connect.NewRequest(req))
		require.NoError(t, err)
		var alerts []*reliantv1.InboxItem
		for _, it := range resp.Msg.Items {
			if it.Kind == reliantv1.InboxItemKind_INBOX_ITEM_KIND_MACHINE_ALERT {
				alerts = append(alerts, it)
			}
		}
		return resp.Msg, alerts
	}

	resp, got := list(&reliantv1.ListInboxRequest{})
	require.Len(t, got, 2)
	assert.Zero(t, resp.BlockingCount)
	assert.Equal(t, "machine_alert:a1", got[0].ItemId)
	assert.Equal(t, reliantv1.InboxCategory_INBOX_CATEGORY_ALERT, got[0].Category)
	assert.Equal(t, "2026-12-26T01:10:00Z", got[0].WaitingSince)
	a := got[0].GetMachineAlert()
	assert.Equal(t, "cicd", a.DaemonName)
	assert.Equal(t, reliantv1.MachineAlertKind_MACHINE_ALERT_KIND_DISK_SATURATED, a.Kind)
	assert.Equal(t, "2026-12-26T01:17:00Z", a.EndedAt)
	assert.InDelta(t, 0.28, a.Peak, 1e-9)
	assert.Equal(t, "home", got[1].GetMachineAlert().Volume)
	assert.Empty(t, got[1].GetMachineAlert().EndedAt)

	project := "p-other"
	_, got = list(&reliantv1.ListInboxRequest{ProjectId: &project})
	assert.Len(t, got, 2, "a machine is not any project's")

	dismissed["machine_alert:a1"] = true
	_, got = list(&reliantv1.ListInboxRequest{})
	require.Len(t, got, 1)
	assert.Equal(t, "machine_alert:a2", got[0].ItemId)
}
