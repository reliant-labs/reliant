// Package engineadmission decides whether an organization may start a
// Reliant Engine run (dev-docs/design/reliant-engine.md §6.5): Engine charges
// the org's wallet per node execution at the org's contract rate, so a run is
// refused up front, with a typed reason, when no rate is configured or the
// wallet cannot cover one node execution. It is a check, not a hold:
// control-plane's EngineMeteringInternalService.AdmitEngineRun answers it
// read-only, and node executions are charged as they complete.
//
// It fails CLOSED. A control plane that cannot be reached, cannot answer, or
// answers a refusal this build does not know refuses the run (a paid run is
// never admitted silently). The only admission without an answer is a
// deployment with no control plane at all (self-hosted, Deps.ControlPlane
// nil), where nothing is metered.
//
// # How Engine's StartRun calls it
//
// The run-starting handler admits the run's org (the org the run is charged
// to, resolved from the caller's credential) before it creates anything, and
// maps a refusal onto the wire with ServiceError:
//
//	if err := s.deps.Admission.Admit(ctx, orgID); err != nil {
//		return nil, svcerr.Wrap(engineadmission.ServiceError(err))
//	}
//
// ServiceError answers:
//   - ReasonRateNotConfigured: FailedPrecondition, reason
//     engine_rate_not_configured (Reliant has not set the org's Engine rate);
//   - ReasonWalletInsufficient: FailedPrecondition (svcerr.InsufficientBalance),
//     reason engine_wallet_insufficient (top up the wallet);
//   - ReasonRefused: FailedPrecondition, reason engine_admission_refused (a
//     refusal reason this build does not know);
//   - ReasonUnavailable: Unavailable, reason engine_admission_unavailable,
//     retryable: the control plane could not be asked.
//
// A caller that needs the figures (balance, rate) reads them from the
// *Refusal with errors.As.
package engineadmission

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/controlplane"
)

// Reason is why an Engine run was refused. Each is also the svcerr reason
// ServiceError puts on the wire.
type Reason string

const (
	// ReasonRateNotConfigured: the org has no Engine contract rate. There is
	// no default price, so a node execution could not be charged.
	ReasonRateNotConfigured Reason = "engine_rate_not_configured"
	// ReasonWalletInsufficient: the org's wallet holds less than one node
	// execution at its rate.
	ReasonWalletInsufficient Reason = "engine_wallet_insufficient"
	// ReasonRefused: control-plane refused with a reason this build does
	// not know.
	ReasonRefused Reason = "engine_admission_refused"
	// ReasonUnavailable: control-plane could not be asked (unreachable,
	// failing, or without the service). Retryable.
	ReasonUnavailable Reason = "engine_admission_unavailable"
)

// Refusal is a run Admit refused. Balance and rate are in USD nanos, as
// control-plane answered them (zero when it was not asked).
type Refusal struct {
	Reason                    Reason
	BalanceUSDNanos           int64
	NodeExecutionRateUSDNanos int64
	cause                     error
}

func (r *Refusal) Error() string {
	switch r.Reason {
	case ReasonRateNotConfigured:
		return "engine admission: the organization has no Engine rate configured"
	case ReasonWalletInsufficient:
		return fmt.Sprintf("engine admission: the organization's wallet (%d USD nanos) cannot cover a node execution (%d USD nanos)",
			r.BalanceUSDNanos, r.NodeExecutionRateUSDNanos)
	case ReasonUnavailable:
		if r.cause != nil {
			return "engine admission: the control plane could not be asked: " + r.cause.Error()
		}
		return "engine admission: the control plane could not be asked"
	default:
		return "engine admission: the control plane refused the run"
	}
}

// Unwrap is what made admission unavailable, if anything.
func (r *Refusal) Unwrap() error { return r.cause }

// Retryable reports whether asking again may admit the run without anyone
// acting: only an unavailable control plane.
func (r *Refusal) Retryable() bool { return r.Reason == ReasonUnavailable }

// ServiceError maps an Admit error onto the wire: a *Refusal becomes its
// svcerr with its Reason (see the package comment); any other error is
// returned as it is. The cause of an unavailable admission is kept
// server-side, never sent.
func ServiceError(err error) error {
	var r *Refusal
	if !errors.As(err, &r) {
		return err
	}
	switch r.Reason {
	case ReasonRateNotConfigured:
		return svcerr.WithReason(svcerr.FailedPrecondition(
			"Reliant Engine is not set up for this organization yet: it has no Engine rate. Contact Reliant to enable Engine billing."),
			string(ReasonRateNotConfigured))
	case ReasonWalletInsufficient:
		return svcerr.WithReason(svcerr.InsufficientBalance(
			"The organization's wallet cannot cover this run. Add credit to the organization's wallet and start the run again."),
			string(ReasonWalletInsufficient))
	case ReasonUnavailable:
		return svcerr.WithReason(svcerr.WithCause(svcerr.Unavailable(
			"Could not check the organization's Engine billing; try again shortly."), r.cause),
			string(ReasonUnavailable))
	default:
		return svcerr.WithReason(svcerr.FailedPrecondition(
			"The organization cannot start Engine runs right now."), string(ReasonRefused))
	}
}

// Deps holds dependencies for the engineadmission package.
type Deps struct {
	// forge:optional-dep
	Logger *slog.Logger
	// forge:optional-dep
	Config *config.Config
	// ControlPlane answers AdmitEngineRun. Nil means this deployment has no
	// control plane (self-hosted): nothing is metered and every run is
	// admitted. A hosted deployment that cannot sign as the internal service
	// must pass a client that answers controlplane.ErrEngineUsageUnsupported
	// instead, so its runs are refused rather than admitted unmetered.
	//
	// forge:optional-dep
	ControlPlane Admitter
}

//forge:contract
type service struct {
	deps Deps
}

// New creates the admission check.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	return &service{deps: deps}, nil
}

// Admit decides whether orgID may start an Engine run now. nil admits it;
// otherwise the error is a *Refusal (map it with ServiceError). An empty
// orgID is refused: an Engine run is always charged to an org.
func (s *service) Admit(ctx context.Context, orgID string) error {
	if s.deps.ControlPlane == nil {
		return nil
	}
	if orgID == "" {
		return &Refusal{Reason: ReasonRefused}
	}
	a, err := s.deps.ControlPlane.AdmitEngineRun(ctx, orgID)
	if err != nil {
		return &Refusal{Reason: ReasonUnavailable, cause: err}
	}
	if a.Admitted {
		return nil
	}
	r := &Refusal{BalanceUSDNanos: a.BalanceUSDNanos, NodeExecutionRateUSDNanos: a.NodeExecutionRateUSDNanos}
	switch a.Reason {
	case controlplane.EngineAdmissionRateNotConfigured:
		r.Reason = ReasonRateNotConfigured
	case controlplane.EngineAdmissionWalletInsufficient:
		r.Reason = ReasonWalletInsufficient
	default:
		r.Reason = ReasonRefused
	}
	return r
}

// isExpectedRefusal is a refusal that is an answer, not a failure: logged
// as an outcome by the observe chain.
func isExpectedRefusal(err error) bool {
	var r *Refusal
	return errors.As(err, &r) && !r.Retryable()
}
