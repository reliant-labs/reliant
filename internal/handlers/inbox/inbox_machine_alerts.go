// Copyright (c) 2026 Reliant Labs
package inbox

import (
	"context"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/machinemonitor"
)

const (
	// inboxMachineAlertPrefix keys a machine's alert: its stored id.
	inboxMachineAlertPrefix = "machine_alert:"
	// machineAlertListed is how long an alert stays listed after it ended, so
	// that a stall or an outage in the night is seen in the morning.
	machineAlertListed = 24 * time.Hour
)

// machineAlertItems is what is, or in the last day was, wrong with userID's
// machines (internal/machinemonitor). With no alert store wired it lists none.
func (s *Service) machineAlertItems(ctx context.Context, userID string) ([]*reliantv1.InboxItem, error) {
	if s.deps.MachineAlerts == nil {
		return nil, nil
	}
	alerts, err := s.deps.MachineAlerts.ListInboxMachineAlerts(ctx, userID, time.Now().UTC().Add(-machineAlertListed))
	if err != nil {
		return nil, err
	}
	items := make([]*reliantv1.InboxItem, 0, len(alerts))
	for _, a := range alerts {
		items = append(items, machineAlertItem(a))
	}
	return items, nil
}

func machineAlertItem(a core.MachineAlert) *reliantv1.InboxItem {
	alert := &reliantv1.InboxMachineAlert{
		DaemonId: a.DaemonID, DaemonName: a.DaemonName, Kind: machinemonitor.KindToProto(a.Kind),
		Value: a.Value, Peak: a.Peak, Volume: a.Volume,
	}
	if a.EndedAt != nil {
		alert.EndedAt = a.EndedAt.UTC().Format(time.RFC3339Nano)
	}
	return &reliantv1.InboxItem{
		Kind:         reliantv1.InboxItemKind_INBOX_ITEM_KIND_MACHINE_ALERT,
		ItemId:       inboxMachineAlertPrefix + a.ID,
		WaitingSince: a.StartedAt.UTC().Format(time.RFC3339Nano),
		Payload:      &reliantv1.InboxItem_MachineAlert{MachineAlert: alert},
	}
}
