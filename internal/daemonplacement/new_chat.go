// Copyright (c) 2026 Reliant Labs
package daemonplacement

import (
	"context"
	"errors"
	"fmt"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/diskwatch"
	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// WHERE A NEW CHAT GOES WHEN ITS USER PICKED NO MACHINE.
//
// Default resolution always answers the same machine, so a user with three got
// nearly every chat on one while the others sat idle. A new chat is instead
// spread: it goes to the least busy of the user's machines that have the
// project, weighed as a machine pool weighs its members
// (machinepool.LeastLoaded: live runs over CPU share).
//
// Only a NEW chat is spread. ProjectDefaultDaemonID and ProjectCheckout keep
// answering the stable default, because they are asked again and again about
// one thing (the forge console, a project's MCP servers, saving a workflow, a
// chat from before pinning): an answer that followed the load would take each
// of those to another machine from one click to the next. A new chat is asked
// about once, and the answer is stored on its row.

// Loads reads how busy machines are, and whether each can take a chat now.
type Loads interface {
	ListMachineLoads(ctx context.Context, userID, projectID string, daemonIDs []string) ([]core.MachineLoadRow, error)
}

// NewChat is the chat to place.
type NewChat struct {
	UserID    string
	ProjectID string
	// AttachedProjectIDs are the other projects it works in. Each must be
	// checked out on the chat's machine, so only a machine with all of them is
	// chosen for being least busy.
	AttachedProjectIDs []string
	// LeastBusy: the user asked for the least busy machine, which passes over
	// their default one.
	LeastBusy bool
	// Provides reports whether a machine provides the workflow the chat runs,
	// with every workflow and preset it uses. The run reads them from its
	// machine's own synced catalog, so a machine missing one would refuse the
	// start. nil when every machine does.
	Provides func(ctx context.Context, daemonID string) bool
}

// Weighed is one machine with the project, and why it was passed over ("" when
// it can take the chat).
type Weighed struct {
	core.MachineLoadRow
	PassedOver string
}

// NewChatPlacement is where a new chat goes.
type NewChatPlacement struct {
	// DaemonID is the machine; "" when the user has none.
	DaemonID string
	// Automatic: DaemonID was chosen for being the least busy. False when it is
	// the user's default machine, or default resolution's answer because no
	// machine could be chosen for its load.
	Automatic bool
	// Machines are the user's machines with the project, oldest install first.
	Machines []Weighed
}

// Why a machine is not chosen for a new chat, as the machine picker shows it.
const (
	PassedOffline     = "offline"
	PassedRestarting  = "restarting"
	PassedDegraded    = "can't start processes"
	PassedVerifying   = "checking its checkout"
	PassedDisk        = "low on disk"
	PassedNoWorkflow  = "can't run this workflow"
	PassedNotAttached = "doesn't have every project of this chat"
)

// PlaceNewChat decides where a new chat that names no machine, and whose
// workspace is no one machine's, runs:
//
//  1. the user's default machine, when they set one, it has the project and
//     the chat did not ask for the least busy one — in whatever state it is,
//     as default resolution takes it;
//  2. else the least busy machine that has the project and can take a chat now
//     (passedOver). Equally busy machines take turns: the one whose newest
//     chat is oldest goes first, so a preview and the start that follows it
//     agree;
//  3. else what ProjectDefaultDaemonID answers.
//
// machines may be nil (no router): 3 then has no answer.
func PlaceNewChat(ctx context.Context, repo Installs, loads Loads, machines Machines, chat NewChat) (NewChatPlacement, error) {
	installs, err := UserCheckouts(ctx, repo, chat.UserID, chat.ProjectID)
	if err != nil {
		return NewChatPlacement{}, err
	}
	var placed NewChatPlacement
	if len(installs) > 0 {
		if placed.Machines, err = weigh(ctx, repo, loads, chat, installs); err != nil {
			return NewChatPlacement{}, err
		}
	}
	if !chat.LeastBusy {
		for _, m := range placed.Machines {
			if m.IsDefault {
				placed.DaemonID = m.DaemonID
				return placed, nil
			}
		}
	}
	if id := placed.LeastBusy(); id != "" {
		placed.DaemonID, placed.Automatic = id, true
		return placed, nil
	}
	if machines == nil {
		return placed, nil
	}
	id, err := ProjectDefaultDaemonID(ctx, repo, machines, chat.UserID, chat.ProjectID)
	if err != nil && !errors.Is(err, toolexec.ErrNoDaemon) {
		return NewChatPlacement{}, err
	}
	placed.DaemonID = id
	return placed, nil
}

// weigh reads the load of each install's machine, in install order.
func weigh(ctx context.Context, repo Installs, loads Loads, chat NewChat, installs []*core.ProjectDaemon) ([]Weighed, error) {
	ids := make([]string, len(installs))
	for i, row := range installs {
		ids[i] = row.DaemonID
	}
	rows, err := loads.ListMachineLoads(ctx, chat.UserID, chat.ProjectID, ids)
	if err != nil {
		return nil, fmt.Errorf("weigh the machines of project %s: %w", chat.ProjectID, err)
	}
	byID := make(map[string]core.MachineLoadRow, len(rows))
	for _, r := range rows {
		byID[r.DaemonID] = r
	}
	complete, err := haveAll(ctx, repo, chat)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	var out []Weighed
	for _, id := range ids {
		row, ok := byID[id]
		if !ok {
			continue
		}
		w := Weighed{MachineLoadRow: row, PassedOver: passedOver(row, now)}
		switch {
		case w.PassedOver != "":
		case !complete(id):
			w.PassedOver = PassedNotAttached
		case chat.Provides != nil && !chat.Provides(ctx, id):
			w.PassedOver = PassedNoWorkflow
		}
		out = append(out, w)
	}
	return out, nil
}

// haveAll reports, per machine, whether it has a checkout of every project
// attached to the chat.
func haveAll(ctx context.Context, repo Installs, chat NewChat) (func(daemonID string) bool, error) {
	count, want := map[string]int{}, 0
	seen := map[string]bool{chat.ProjectID: true, "": true}
	for _, projectID := range chat.AttachedProjectIDs {
		if seen[projectID] {
			continue
		}
		seen[projectID] = true
		want++
		rows, err := UserCheckouts(ctx, repo, chat.UserID, projectID)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			count[row.DaemonID]++
		}
	}
	return func(daemonID string) bool { return count[daemonID] == want }, nil
}

// passedOver is why a machine cannot take a new chat at now, or "".
func passedOver(m core.MachineLoadRow, now time.Time) string {
	switch {
	case !m.Connected:
		return PassedOffline
	case m.Restarting:
		return PassedRestarting
	case m.Degraded:
		return PassedDegraded
	case !m.Verified:
		return PassedVerifying
	case lowOnDisk(m.StorageState, now):
		return PassedDisk
	}
	return ""
}

// lowOnDisk reports whether a machine's stored disk report says some volume is
// under pressure or refusing heavy commands: what its owner is warned about. A
// report too old to say (machinepool.DiskReportMaxAge), or none, is not "full".
func lowOnDisk(stored string, now time.Time) bool {
	rep := diskwatch.Decode(stored)
	if rep == nil || now.Sub(time.UnixMilli(rep.GetReportedAtMs())) > machinepool.DiskReportMaxAge {
		return false
	}
	for _, v := range rep.GetVolumes() {
		if v.GetPressure() || v.GetGuard() == reliantv1.DiskGuardState_DISK_GUARD_STATE_REFUSING_HEAVY {
			return true
		}
	}
	return false
}

// LeastBusy is the least busy of Machines that can take a chat, "" when none
// can. Sizes are relative to the largest of those.
func (p NewChatPlacement) LeastBusy() string {
	var members []machinepool.Member
	lastChat := map[string]time.Time{}
	for _, m := range p.Machines {
		if m.PassedOver != "" {
			continue
		}
		members = append(members, machinepool.Member{DaemonID: m.DaemonID, LiveRuns: m.LiveRuns, CPUs: m.CPUs})
		lastChat[m.DaemonID] = m.LastChatAt
	}
	if len(members) == 0 {
		return ""
	}
	return machinepool.LeastLoaded(machinepool.WithPoolCPUs(members), func(a, b machinepool.Member) bool {
		if at, bt := lastChat[a.DaemonID], lastChat[b.DaemonID]; !at.Equal(bt) {
			return at.Before(bt)
		}
		return a.DaemonID < b.DaemonID
	}).DaemonID
}
