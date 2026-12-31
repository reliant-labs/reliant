package cli

// DEPLOY FREEZES ON A CONTROL PLANE: the hosted half of deploy_controls.go.
//
// A control plane that advertises release.CapabilityEnforcesDeployFreeze
// holds an env's ad-hoc freezes itself and judges them, with the env's
// declared windows, in the promotion's transaction on its own clock. forge
// reaches them through DeployService's SetDeployFreeze, LiftDeployFreeze and
// ListDeployFreezes (`forge env freeze set|lift|show`), sends a person's
// --override-freeze as PromoteReleaseRequest.freeze_override_reason, and
// reads a refusal's eligible_at and freezes back (refusalFromWire). A control
// plane that does not advertise the capability gets the refusal
// freezesOnControlPlane names: it would discard the fields forge sent and
// enforce nothing, so forge never sends them to one.
//
// The control plane is the authority here, not forge: setting, lifting and
// overriding a freeze are a person's acts it refuses to a machine credential
// (PermissionDenied, exit 9), and what `freeze show` reports — the rules, the
// periods in force, when they clear — is the control plane's own judgement
// from the declaration it recorded, not this checkout's KCL.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

const (
	procSetDeployFreeze   = "controlplane.v1.DeployService/SetDeployFreeze"
	procLiftDeployFreeze  = "controlplane.v1.DeployService/LiftDeployFreeze"
	procListDeployFreezes = "controlplane.v1.DeployService/ListDeployFreezes"
)

// wireDeployFreeze is controlplane.v1.DeployFreeze.
type wireDeployFreeze struct {
	ID          string    `json:"id"`
	StartsAt    time.Time `json:"startsAt"`
	EndsAt      time.Time `json:"endsAt"`
	Reason      string    `json:"reason"`
	SetByUserID string    `json:"setByUserId,omitempty"`
	SetByActor  string    `json:"setByActor,omitempty"`
	SetAt       time.Time `json:"setAt"`
	Lift        *struct {
		Reason         string    `json:"reason"`
		LiftedByUserID string    `json:"liftedByUserId,omitempty"`
		LiftedByActor  string    `json:"liftedByActor,omitempty"`
		LiftedAt       time.Time `json:"liftedAt"`
	} `json:"lift,omitempty"`
}

// wireFreezePeriod is controlplane.v1.DeployFreezePeriod.
type wireFreezePeriod struct {
	Window   string    `json:"window,omitempty"`
	FreezeID string    `json:"freezeId,omitempty"`
	Reason   string    `json:"reason"`
	StartsAt time.Time `json:"startsAt"`
	EndsAt   time.Time `json:"endsAt"`
}

// wireFreezePolicy is controlplane.v1.DeployFreezePolicy, the env's declared
// delivery_policy.freeze as the control plane recorded it.
type wireFreezePolicy struct {
	Mode    string `json:"mode"`
	Windows []struct {
		Name        string `json:"name"`
		Reason      string `json:"reason"`
		Timezone    string `json:"timezone"`
		Start       string `json:"start,omitempty"`
		End         string `json:"end,omitempty"`
		WeeklyStart string `json:"weeklyStart,omitempty"`
		WeeklyEnd   string `json:"weeklyEnd,omitempty"`
	} `json:"windows,omitempty"`
	AllowRollback bool   `json:"allowRollback"`
	Override      string `json:"override"`
}

func deployFreezeFromWire(env string, w wireDeployFreeze) release.DeployFreeze {
	f := release.DeployFreeze{
		ID: w.ID, Env: env, StartsAt: w.StartsAt.UTC(), EndsAt: w.EndsAt.UTC(), Reason: w.Reason,
		SetBy: release.Actor{User: w.SetByUserID, Actor: w.SetByActor}, SetAt: w.SetAt.UTC(),
	}
	if w.Lift != nil {
		f.Lift = &release.DeployFreezeLift{
			Reason: w.Lift.Reason, At: w.Lift.LiftedAt.UTC(),
			By: release.Actor{User: w.Lift.LiftedByUserID, Actor: w.Lift.LiftedByActor},
		}
	}
	return f
}

func deployFreezesFromWire(env string, ws []wireDeployFreeze) []release.DeployFreeze {
	out := make([]release.DeployFreeze, 0, len(ws))
	for _, w := range ws {
		out = append(out, deployFreezeFromWire(env, w))
	}
	return out
}

func freezePeriodFromWire(w wireFreezePeriod) release.FreezePeriod {
	return release.FreezePeriod{Window: w.Window, FreezeID: w.FreezeID, Reason: w.Reason, Start: w.StartsAt.UTC(), End: w.EndsAt.UTC()}
}

// freezePeriodsFromWire converts the periods a refusal or a list carried; nil
// for none, so a refusal that names none omits them from --json.
func freezePeriodsFromWire(ws []wireFreezePeriod) []release.FreezePeriod {
	if len(ws) == 0 {
		return nil
	}
	out := make([]release.FreezePeriod, 0, len(ws))
	for _, w := range ws {
		out = append(out, freezePeriodFromWire(w))
	}
	return out
}

func freezePolicyFromWire(w *wireFreezePolicy) *release.ShapeFreeze {
	if w == nil {
		return nil
	}
	f := &release.ShapeFreeze{Mode: release.DeliveryMode(w.Mode), AllowRollback: w.AllowRollback, Override: w.Override, Windows: []release.ShapeFreezeWindow{}}
	for _, win := range w.Windows {
		f.Windows = append(f.Windows, release.ShapeFreezeWindow(win))
	}
	return f
}

// hostedFreezeState is ListDeployFreezes: an env's freezes and what they add
// up to on the control plane's clock.
type hostedFreezeState struct {
	// Declared is the env's recorded delivery_policy.freeze; nil when it
	// declares none (judged by the defaults).
	Declared *release.ShapeFreeze
	Freezes  []release.DeployFreeze
	Active   []release.FreezePeriod
	ClearsAt time.Time
	Next     *release.FreezePeriod
	Now      time.Time
}

// controlPlaneCapabilities is a ledger that can say what its control plane
// advertises; only the hosted store has a second party to ask.
type controlPlaneCapabilities interface {
	advertises(ctx context.Context, capability string) (bool, error)
}

var (
	_ freezeStore              = (*hostedStore)(nil)
	_ controlPlaneCapabilities = (*hostedStore)(nil)
)

// advertises reports whether the control plane names capability among its
// GetCapabilities.bundle_document_features, asked once per process. A server
// that does not serve the rpc predates every capability.
func (s *hostedStore) advertises(ctx context.Context, capability string) (bool, error) {
	s.mu.Lock()
	known := s.controlCaps
	s.mu.Unlock()
	if known == nil {
		reader, err := deploytarget.HostedBundleReader(ctx, s.client)
		if err != nil {
			return false, err
		}
		features := append([]string{}, reader.Features...)
		known = &features
		s.mu.Lock()
		s.controlCaps = known
		s.mu.Unlock()
	}
	return slices.Contains(*known, capability), nil
}

// controlPlaneJudgesFreezes reports whether env's hosted ledger reaches a
// control plane that holds and judges deploy freezes. A ledger that cannot
// ask (an offline copy) does not.
func controlPlaneJudgesFreezes(ctx context.Context, env string, ledger envLedger) (bool, error) {
	caps, ok := ledger.Bindings.(controlPlaneCapabilities)
	if !ok {
		return false, nil
	}
	judges, err := caps.advertises(ctx, release.CapabilityEnforcesDeployFreeze)
	if err != nil {
		return false, undeterminedf("ask %s's control plane whether it enforces deploy freezes: %v", env, err)
	}
	return judges, nil
}

// requireFreezes refuses a freeze call to a control plane that does not hold
// freezes: it would answer Unimplemented, or discard what it was sent.
func (s *hostedStore) requireFreezes(ctx context.Context, env, what string) error {
	judges, err := s.advertises(ctx, release.CapabilityEnforcesDeployFreeze)
	if err != nil {
		return undeterminedf("ask %s whether it enforces deploy freezes: %v", s.endpoint, err)
	}
	if !judges {
		return freezesOnControlPlane(env, s.endpoint, what)
	}
	return nil
}

// deployFreezeState reads ListDeployFreezes. An env the control plane has
// never heard of has no freezes, under the default rules.
func (s *hostedStore) deployFreezeState(ctx context.Context, env string, all bool) (hostedFreezeState, error) {
	if err := s.requireFreezes(ctx, env, "forge env freeze show"); err != nil {
		return hostedFreezeState{}, err
	}
	id, err := s.envID(ctx, env)
	if err != nil {
		var cerr *cloud.Error
		if errors.Is(err, errHostedEnvNotFound) || (errors.As(err, &cerr) && cerr.HasCode(cloud.CodeNotFound)) {
			return hostedFreezeState{Freezes: []release.DeployFreeze{}, Active: []release.FreezePeriod{}}, nil
		}
		return hostedFreezeState{}, err
	}
	req := map[string]any{"environmentId": id}
	if all {
		req["includeEnded"] = true
	}
	var resp struct {
		Declared *wireFreezePolicy  `json:"declared,omitempty"`
		Freezes  []wireDeployFreeze `json:"freezes,omitempty"`
		Active   []wireFreezePeriod `json:"active,omitempty"`
		ClearsAt *time.Time         `json:"clearsAt,omitempty"`
		Next     *wireFreezePeriod  `json:"next,omitempty"`
		Now      *time.Time         `json:"now,omitempty"`
	}
	if err := s.client.Call(ctx, procListDeployFreezes, req, &resp); err != nil {
		return hostedFreezeState{}, freezeCallError(fmt.Sprintf("read %s's deploy freezes from %s", env, s.endpoint), err)
	}
	state := hostedFreezeState{
		Declared: freezePolicyFromWire(resp.Declared),
		Freezes:  deployFreezesFromWire(env, resp.Freezes),
		Active:   freezePeriodsFromWire(resp.Active),
	}
	if state.Active == nil {
		state.Active = []release.FreezePeriod{}
	}
	if resp.ClearsAt != nil {
		state.ClearsAt = resp.ClearsAt.UTC()
	}
	if resp.Next != nil {
		next := freezePeriodFromWire(*resp.Next)
		state.Next = &next
	}
	if resp.Now != nil {
		state.Now = resp.Now.UTC()
	}
	return state, nil
}

// DeployFreezes reads env's ad-hoc freezes from the control plane: standing
// ones, or every one with all.
func (s *hostedStore) DeployFreezes(ctx context.Context, env string, all bool) ([]release.DeployFreeze, error) {
	state, err := s.deployFreezeState(ctx, env, all)
	return state.Freezes, err
}

// SetDeployFreeze sets an ad-hoc freeze on the control plane. A start that is
// not in the future is not sent: the control plane starts the freeze now, by
// its own clock, rather than at this machine's idea of now.
func (s *hostedStore) SetDeployFreeze(ctx context.Context, f release.DeployFreeze) (release.DeployFreeze, error) {
	if err := s.requireFreezes(ctx, f.Env, "forge env freeze set"); err != nil {
		return release.DeployFreeze{}, err
	}
	id, err := s.envID(ctx, f.Env)
	if err != nil {
		return release.DeployFreeze{}, err
	}
	req := map[string]any{"environmentId": id, "endsAt": f.EndsAt.UTC().Format(time.RFC3339Nano), "reason": f.Reason}
	if f.StartsAt.After(time.Now()) {
		req["startsAt"] = f.StartsAt.UTC().Format(time.RFC3339Nano)
	}
	if f.SetBy.Actor != "" {
		req["setByActor"] = f.SetBy.Actor
	}
	var resp struct {
		Freeze wireDeployFreeze `json:"freeze"`
	}
	if err := s.client.Call(ctx, procSetDeployFreeze, req, &resp); err != nil {
		return release.DeployFreeze{}, freezeCallError(fmt.Sprintf("set a deploy freeze on %s (%s)", f.Env, s.endpoint), err)
	}
	return deployFreezeFromWire(f.Env, resp.Freeze), nil
}

// LiftDeployFreezes lifts ad-hoc freezes on the control plane, in one
// transaction there: the named ones, or every standing one.
func (s *hostedStore) LiftDeployFreezes(ctx context.Context, env string, lift freezeLiftRequest) ([]release.DeployFreeze, error) {
	if err := s.requireFreezes(ctx, env, "forge env freeze lift"); err != nil {
		return nil, err
	}
	id, err := s.envID(ctx, env)
	if err != nil {
		return nil, err
	}
	req := map[string]any{"environmentId": id, "reason": strings.TrimSpace(lift.Reason)}
	if lift.All {
		req["all"] = true
	} else {
		req["freezeIds"] = lift.IDs
	}
	if lift.By.Actor != "" {
		req["liftedByActor"] = lift.By.Actor
	}
	var resp struct {
		Lifted []wireDeployFreeze `json:"lifted,omitempty"`
	}
	if err := s.client.Call(ctx, procLiftDeployFreeze, req, &resp); err != nil {
		return nil, freezeCallError(fmt.Sprintf("lift %s's deploy freezes (%s)", env, s.endpoint), err)
	}
	if lift.All && len(resp.Lifted) == 0 {
		// The machine ledger's answer to the same request.
		return nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s has no standing freeze to lift (%s env freeze show %s)", env, Name(), env)}
	}
	return deployFreezesFromWire(env, resp.Lifted), nil
}

// freezeCallError is a failed freeze rpc. The control plane's refusals are
// sentences it wrote for the caller, so they are shown as they are: a machine
// credential refused a person's act (exit 9, nothing happens until a person
// acts), and a request it will not take as sent — a span over 31 days, an id
// that is not a standing freeze (exit 1). Anything else is a failure to
// reach it.
func freezeCallError(what string, err error) error {
	var cerr *cloud.Error
	if errors.As(err, &cerr) {
		msg := strings.TrimSpace(cerr.Message)
		switch {
		case cerr.HasCode(cloud.CodePermissionDenied):
			return exitCodeError{code: exitNeedsHuman, msg: what + ": " + msg}
		case cerr.HasCode(cloud.CodeInvalidArgument), cerr.HasCode(cloud.CodeNotFound), cerr.HasCode(cloud.CodeFailedPrecondition):
			return exitCodeError{code: exitWrong, msg: what + ": " + msg}
		}
	}
	return fmt.Errorf("%s: %w", what, err)
}
