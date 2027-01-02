// Copyright (c) 2025 Reliant Labs
// Package machinetools is tools.MachineController: list, start, stop and
// resize the user's machines, label them and define their pools, as the user.
//
//forge:exclude-contract: implements the consumer-declared tools.MachineController in internal/llm/tools; a second derived Service interface would duplicate it
package machinetools

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/proto"

	controlplanev1 "github.com/reliant-labs/reliant/gen/controlplane/controlplane/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/automationcred"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/machinehealth"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// machineRegistry is what the machine tools read: the user's daemon records
// and the trigger activation that launched a run.
type machineRegistry interface {
	ListDaemonsByUserID(ctx context.Context, userID string) ([]*db.Daemon, error)
	GetDaemon(ctx context.Context, id string) (*db.Daemon, error)
	GetTriggerEventByChatID(ctx context.Context, chatID string) (*core.TriggerEvent, error)
	GetTrigger(ctx context.Context, id string) (*core.Trigger, error)
	// A pool-bound activation's run is on the member its chat is pinned to.
	GetChat(ctx context.Context, id string) (*db.Chat, error)
}

// machinePoolReader reads the owner's machine pools, to show each machine's
// pools. store.MachinePoolExtStore satisfies it.
type machinePoolReader interface {
	ListMachinePoolsForUser(ctx context.Context, userID string) ([]*core.MachinePool, error)
	ListMachinePoolMembers(ctx context.Context, pool *core.MachinePool, projectID string) ([]core.MachinePoolMemberRow, error)
}

// machinePoolAdmin is the DaemonRegistryService rpcs the app labels machines
// and defines pools with (*daemon_registry.Service): the label and pool tools
// write through them, as the user, so an agent's change follows exactly the
// rules, side effects (pool members' idle timeouts) and refusals the web's
// does. The caller's id is on the ctx, as the auth middleware puts it. The
// writes carry no request credential here, so the registry refuses them
// unless the tool marked the ctx with the card a person approved for exactly
// that write (auth.WithApprovedCard), or with the owner's standing approval
// (auth.WithStandingApproval); asUser keeps both.
type machinePoolAdmin interface {
	// ListDaemons is read for each machine's latest load (machineLoads).
	ListDaemons(context.Context, *connect.Request[pb.ListDaemonsRequest]) (*connect.Response[pb.ListDaemonsResponse], error)
	SetMachineLabels(context.Context, *connect.Request[pb.SetMachineLabelsRequest]) (*connect.Response[pb.SetMachineLabelsResponse], error)
	ListMachinePools(context.Context, *connect.Request[pb.ListMachinePoolsRequest]) (*connect.Response[pb.ListMachinePoolsResponse], error)
	PutMachinePool(context.Context, *connect.Request[pb.PutMachinePoolRequest]) (*connect.Response[pb.PutMachinePoolResponse], error)
	DeleteMachinePool(context.Context, *connect.Request[pb.DeleteMachinePoolRequest]) (*connect.Response[pb.DeleteMachinePoolResponse], error)
}

// settingsReader reads the owner's settings rows for a key.
type settingsReader interface {
	ListSettingsByKey(ctx context.Context, userID, keyPattern string) ([]*core.Setting, error)
}

// machineWaker wakes one machine; *toolexec.NATSDaemonRouter is it.
type machineWaker interface {
	Wake(ctx context.Context, userID string, selector *toolexec.DaemonSelector) (toolexec.WakeResult, error)
}

// machineActions are the control-plane rpcs Settings -> Machines stops and
// resizes with.
type machineActions interface {
	SuspendDaemon(ctx context.Context, jwt, daemonID string) error
	ResizeDaemon(ctx context.Context, jwt, daemonID, size string) (controlplanev1.DaemonStatus, error)
}

// Deps is what the controller acts through.
type Deps struct {
	// Registry reads the user's daemons and the activation behind a run.
	Registry machineRegistry
	// PoolRows reads the owner's pools, to show each machine's pools.
	PoolRows machinePoolReader
	// Waker starts a machine.
	Waker machineWaker
	// Actions stops and resizes a machine on the control plane.
	Actions machineActions
	// Pools labels machines and defines pools; nil leaves those tools
	// unavailable.
	Pools machinePoolAdmin
	// Settings reads the owner's approvals setting; nil asks for every card.
	// forge:optional-dep
	Settings settingsReader
}

// Controller is tools.MachineController for the worker.
//
// Every action presents the run owner's own session token, so the control
// plane applies exactly the ownership, plan and funding gates the web gets.
// The one exception is an unattended start, which goes through the Waker
// with the ctx automationcred-marked: that falls back to the daemon:resume
// token bound to exactly the machine named, which only the activation that
// targets it holds. manage_machine decides who may ask.
type Controller struct {
	repo     machineRegistry
	poolRows machinePoolReader
	waker    machineWaker
	actions  machineActions
	pools    machinePoolAdmin
	settings settingsReader
}

var _ tools.MachineController = (*Controller)(nil)

// New is the controller over d. It is never nil: a runtime with no control
// plane (self-hosted) does not build one, and the tools say so.
func New(d Deps) *Controller {
	return &Controller{repo: d.Registry, poolRows: d.PoolRows, waker: d.Waker, actions: d.Actions, pools: d.Pools, settings: d.Settings}
}

func (m *Controller) ListMachines(ctx context.Context, userID string) ([]tools.MachineSummary, error) {
	daemons, err := m.repo.ListDaemonsByUserID(ctx, userID)
	if err != nil {
		return nil, err
	}
	pools, live := m.poolMembership(ctx, userID)
	loads := m.machineLoads(ctx, userID)
	out := make([]tools.MachineSummary, 0, len(daemons))
	for _, d := range daemons {
		s := tools.MachineSummary{ID: d.ID, Name: d.Name, Type: deref(d.DaemonType), State: deref(d.LifecyclePhase), Size: deref(d.Size),
			Labels: d.Labels, Pools: pools[d.ID], LiveRuns: live[d.ID], Load: loads[d.ID]}
		if s.Name == "" {
			s.Name = deref(d.Hostname)
		}
		out = append(out, s)
	}
	return out, nil
}

// machineLoads is, per connected machine, what its daemon last reported of its
// CPU, memory and disk (machinehealth.Summary). Best effort, like
// poolMembership: a failed read shows no load rather than failing the listing.
func (m *Controller) machineLoads(ctx context.Context, userID string) map[string]string {
	if m.pools == nil {
		return nil
	}
	resp, err := m.pools.ListDaemons(asUser(ctx, userID), connect.NewRequest(&pb.ListDaemonsRequest{}))
	if err != nil {
		slog.WarnContext(ctx, "the machines' load could not be read; listing them without it", "error", err)
		return nil
	}
	out := make(map[string]string, len(resp.Msg.GetDaemons()))
	for _, d := range resp.Msg.GetDaemons() {
		// Resources is the live session's: a stored disk report alone may be old.
		if d.GetResources() != nil {
			out[d.GetDaemonId()] = machinehealth.Summary(d.GetResources(), d.GetDisk(), time.Now())
		}
	}
	return out
}

// poolMembership is, per machine, the names of the pools it is a member of
// and the live runs each placed on it. Best effort: a failed read shows no
// pools rather than failing the listing.
func (m *Controller) poolMembership(ctx context.Context, userID string) (map[string][]string, map[string]map[string]int) {
	names, live := map[string][]string{}, map[string]map[string]int{}
	pools, err := m.poolRows.ListMachinePoolsForUser(ctx, userID)
	if err != nil {
		return names, live
	}
	for _, p := range pools {
		members, err := m.poolRows.ListMachinePoolMembers(ctx, p, "")
		if err != nil {
			continue
		}
		for _, mem := range members {
			names[mem.DaemonID] = append(names[mem.DaemonID], p.Name)
			if live[mem.DaemonID] == nil {
				live[mem.DaemonID] = map[string]int{}
			}
			live[mem.DaemonID][p.Name] = mem.LiveRuns
		}
	}
	return names, live
}

func (m *Controller) StartMachine(ctx context.Context, userID, daemonID string, unattended bool) error {
	if err := m.owned(ctx, userID, daemonID); err != nil {
		return err
	}
	if unattended {
		ctx = automationcred.Allow(ctx)
	}
	_, err := m.waker.Wake(ctx, userID, &toolexec.DaemonSelector{ID: daemonID})
	if err == nil || toolexec.IsDaemonPending(err) {
		return nil
	}
	if errors.Is(err, toolexec.ErrAutomationAccessNotGranted) || errors.Is(err, toolexec.ErrNoSessionToWake) {
		return svcerr.FailedPrecondition("no live sign-in to act as the user: they can start it in Settings -> Machines, or, signed in to Reliant, send a message in this chat or answer its question, which hands this run their current sign-in")
	}
	return err
}

func (m *Controller) StopMachine(ctx context.Context, userID, daemonID string) error {
	jwt, err := m.ownerSession(ctx, userID, daemonID)
	if err != nil {
		return err
	}
	return m.actions.SuspendDaemon(ctx, jwt, daemonID)
}

func (m *Controller) ResizeMachine(ctx context.Context, userID, daemonID, size string) (tools.ResizeOutcome, error) {
	jwt, err := m.ownerSession(ctx, userID, daemonID)
	if err != nil {
		return tools.ResizeAtNextStart, err
	}
	status, err := m.actions.ResizeDaemon(ctx, jwt, daemonID, size)
	switch status {
	case controlplanev1.DaemonStatus_DAEMON_STATUS_PENDING:
		return tools.ResizeStarting, err
	case controlplanev1.DaemonStatus_DAEMON_STATUS_FAILED:
		return tools.ResizeNotStarted, err
	}
	return tools.ResizeAtNextStart, err
}

func (m *Controller) ListMachinePools(ctx context.Context, userID string) ([]tools.MachinePoolSummary, error) {
	if m.pools == nil {
		return nil, errNoPoolAdmin
	}
	resp, err := m.pools.ListMachinePools(asUser(ctx, userID), connect.NewRequest(&pb.ListMachinePoolsRequest{}))
	if err != nil {
		return nil, err
	}
	out := make([]tools.MachinePoolSummary, 0, len(resp.Msg.GetPools()))
	for _, p := range resp.Msg.GetPools() {
		out = append(out, poolSummary(p))
	}
	return out, nil
}

func (m *Controller) SetMachineLabels(ctx context.Context, userID, daemonID string, labels map[string]string) error {
	if m.pools == nil {
		return errNoPoolAdmin
	}
	if err := m.owned(ctx, userID, daemonID); err != nil {
		return err
	}
	_, err := m.pools.SetMachineLabels(asUser(ctx, userID), connect.NewRequest(&pb.SetMachineLabelsRequest{DaemonId: daemonID, Labels: labels}))
	return err
}

func (m *Controller) PutMachinePool(ctx context.Context, userID string, spec tools.MachinePoolSpec) (tools.MachinePoolSummary, error) {
	if m.pools == nil {
		return tools.MachinePoolSummary{}, errNoPoolAdmin
	}
	limits := &pb.MachinePoolMemberLimits{ByMachine: make(map[string]*pb.MachinePoolMemberLimit, len(spec.MemberLimits))}
	for id, own := range spec.MemberLimits {
		l := &pb.MachinePoolMemberLimit{MaxRuns: uint32(max(own.MaxRuns, 0))}
		if own.ReservedSlots != nil {
			l.ReservedSlots = proto.Uint32(uint32(max(*own.ReservedSlots, 0)))
		}
		limits.ByMachine[id] = l
	}
	resp, err := m.pools.PutMachinePool(asUser(ctx, userID), connect.NewRequest(&pb.PutMachinePoolRequest{Pool: &pb.MachinePoolSpec{
		Name: spec.Name, Selector: spec.Selector,
		MinMembers: uint32(max(spec.MinMembers, 0)), MaxMembers: uint32(max(spec.MaxMembers, 0)),
		MemberSize: spec.MemberSize, MaxRunsPerMember: uint32(max(spec.MaxRunsPerMember, 0)),
		MemberIdleTimeout: spec.MemberIdleTimeout,
		// The tool resolved the whole definition (current values for what the
		// call omitted), so the reservation and the member limits are always
		// sent.
		ReservedSlots:       proto.Uint32(uint32(max(spec.ReservedSlots, 0))),
		ReservedMinPriority: proto.Int32(int32(min(max(spec.ReservedMinPriority, math.MinInt32), math.MaxInt32))),
		MemberLimits:        limits,
	}}))
	if err != nil {
		return tools.MachinePoolSummary{}, err
	}
	return poolSummary(resp.Msg.GetPool()), nil
}

func (m *Controller) DeleteMachinePool(ctx context.Context, userID, name string) error {
	if m.pools == nil {
		return errNoPoolAdmin
	}
	_, err := m.pools.DeleteMachinePool(asUser(ctx, userID), connect.NewRequest(&pb.DeleteMachinePoolRequest{Name: name}))
	return err
}

// errNoPoolAdmin: the worker was wired without the registry service.
var errNoPoolAdmin = errors.New("machine labels and pools are not available in this runtime")

// asUser is ctx carrying userID as the caller, as the auth middleware sets
// it for the registry rpcs.
func asUser(ctx context.Context, userID string) context.Context {
	return context.WithValue(ctx, auth.UserIDContextKey, userID)
}

// poolSummary is a registry pool as the tools show it.
func poolSummary(p *pb.MachinePool) tools.MachinePoolSummary {
	spec := p.GetSpec()
	out := tools.MachinePoolSummary{ID: p.GetId(), Warnings: p.GetWarnings(), Spec: tools.MachinePoolSpec{
		Name: spec.GetName(), Selector: spec.GetSelector(),
		MinMembers: int(spec.GetMinMembers()), MaxMembers: int(spec.GetMaxMembers()),
		MemberSize: spec.GetMemberSize(), MaxRunsPerMember: int(spec.GetMaxRunsPerMember()),
		MemberIdleTimeout: spec.GetMemberIdleTimeout(),
		ReservedSlots:     int(spec.GetReservedSlots()), ReservedMinPriority: int(spec.GetReservedMinPriority()),
	}}
	for id, l := range spec.GetMemberLimits().GetByMachine() {
		own := core.MachinePoolMemberLimit{MaxRuns: int(l.GetMaxRuns())}
		if l.ReservedSlots != nil {
			reserved := int(l.GetReservedSlots())
			own.ReservedSlots = &reserved
		}
		if out.Spec.MemberLimits == nil {
			out.Spec.MemberLimits = map[string]core.MachinePoolMemberLimit{}
		}
		out.Spec.MemberLimits[id] = own
	}
	for _, mem := range p.GetMembers() {
		out.Members = append(out.Members, tools.MachinePoolMember{ID: mem.GetDaemonId(), Name: mem.GetName(), State: mem.GetState(), LiveRuns: int(mem.GetLiveRuns()),
			MaxRuns: int(mem.GetMaxRuns()), ReservedSlots: int(mem.GetReservedSlots())})
	}
	return out
}

func (m *Controller) ActivationMachine(ctx context.Context, chatID string) (string, error) {
	ev, err := m.repo.GetTriggerEventByChatID(ctx, chatID)
	if errors.Is(err, core.ErrTriggerEventNotFound) || (err == nil && (ev == nil || ev.TriggerID == nil || !ev.Kind.Unattended())) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	trigger, err := m.repo.GetTrigger(ctx, *ev.TriggerID)
	if err != nil {
		return "", err
	}
	if trigger.MachinePoolID != "" {
		// The pool placed this run on one member and pinned its chat there.
		chat, err := m.repo.GetChat(ctx, chatID)
		if err != nil || chat == nil || chat.ActiveDaemonID == nil {
			return "", err
		}
		return *chat.ActiveDaemonID, nil
	}
	return trigger.DaemonID, nil
}

// ApprovalMode is the chat owner's approvals setting for the chat's project,
// raised to the floor of the chat's organization. A chat with no organization
// has a floor nobody can read, so it is an error, never "no floor".
func (m *Controller) ApprovalMode(ctx context.Context, chat *db.Chat) (automationpolicy.ApprovalMode, error) {
	if m.settings == nil {
		return "", errors.New("the approvals setting is not available in this runtime")
	}
	settings, err := m.settings.ListSettingsByKey(ctx, chat.UserID, automationpolicy.ApprovalSettingKey)
	if err != nil {
		return "", err
	}
	mode := automationpolicy.ResolveApprovalMode(settings, chat.ProjectID)
	if !mode.AppliesWithoutCard() {
		return mode, nil
	}
	if deref(chat.OrgID) == "" {
		return "", errors.New("the chat has no organization, so its approval floor is unknown")
	}
	return automationpolicy.WithOrgFloor(ctx, mode, *chat.OrgID), nil
}

// owned refuses a machine that is not the user's. The control plane checks
// ownership too; this keeps the refusal ahead of any credential choice.
func (m *Controller) owned(ctx context.Context, userID, daemonID string) error {
	d, err := m.repo.GetDaemon(ctx, daemonID)
	if err != nil || !authz.CanWriteMachine(ctx, userID, d) {
		return fmt.Errorf("machine %s is not one of the user's machines", daemonID)
	}
	return nil
}

// ownerSession is the user's live session token, after the ownership check.
// No live session is the user's to fix, so it is a svcerr user error, not a
// server fault (as in changetools).
func (m *Controller) ownerSession(ctx context.Context, userID, daemonID string) (string, error) {
	if err := m.owned(ctx, userID, daemonID); err != nil {
		return "", err
	}
	jwt, ok := auth.SessionFor(ctx, userID)
	if !ok || strings.TrimSpace(jwt) == "" {
		return "", svcerr.FailedPrecondition("no live sign-in to act as the user: they can do this in Settings -> Machines, or, signed in to Reliant, send a message in this chat or answer its question, which hands this run their current sign-in")
	}
	return jwt, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
