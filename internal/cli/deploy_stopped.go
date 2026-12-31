package cli

// A hosted deploy that reached every app except the STOPPED ones
// (deploytarget.AppsStoppedError). Exit 2: the release does not run
// everywhere, so it is no success, and nothing about it failed, so it is not
// exit 1, which a pipeline may roll back on. Nothing is to be re-run either: a
// stopped app starts on the release.

import (
	"context"
	"errors"
	"fmt"

	"github.com/reliant-labs/forge/internal/cluster"
	"github.com/reliant-labs/forge/internal/deploytarget"
)

// wirePhaseAppsStopped is the wait's own phase for "every app is done or
// stopped". Like wirePhaseWaitingOnIdentity, it is forge's: the control plane
// reports such a rollout as unknown or, beside an app inside its stability
// window, as stabilizing.
const wirePhaseAppsStopped = "apps_stopped"

// stoppedOf extracts a stopped-apps outcome from an error chain.
func stoppedOf(err error) *deploytarget.AppsStoppedError {
	var stopped *deploytarget.AppsStoppedError
	if errors.As(err, &stopped) {
		return stopped
	}
	return nil
}

// deployStoppedError gives a stopped-apps outcome its exit code. The chain is
// kept whole, so stoppedOf still finds the outcome.
type deployStoppedError struct{ err error }

func (e *deployStoppedError) ExitCode() int { return exitUndetermined }
func (e *deployStoppedError) Unwrap() error { return e.err }

func (e *deployStoppedError) Error() string {
	return stoppedOf(e.err).Error() +
		"\n  (exit 2: not every app runs the release. Nothing failed and nothing is to be re-run: a stopped app starts on this release)"
}

// asStopped wraps err as a deployStoppedError when it is a stopped-apps
// outcome, and returns it unchanged otherwise.
func asStopped(err error) error {
	var already *deployStoppedError
	if stoppedOf(err) == nil || errors.As(err, &already) {
		return err
	}
	return &deployStoppedError{err: err}
}

// publishHosted ships an env's hosted part as one stage of ship. Under
// --rollout warn a stopped app is printed and does not fail the stage; ship
// still knows of it, so the apply is not recorded as passed.
func publishHosted(ctx context.Context, ship *shipLog, envName string, entities *KCLEntities, groups []deploytarget.ServiceGroup, opts deployOptions) error {
	return hostedStage(ship, hostedStageLabels(groups), opts.rollout.Mode, func() error {
		return runHostedDeploy(ctx, envName, entities, groups, opts)
	})
}

func hostedStage(ship *shipLog, labels []string, mode cluster.RolloutMode, publish func() error) error {
	err := asStopped(ship.run(labels, publish))
	if stopped := stoppedOf(err); stopped != nil && mode == cluster.RolloutWarn {
		fmt.Printf("  Warning: %v\n", stopped)
		return nil
	}
	return err
}

// stoppedApps is the outcome of a rollout whose every pinned app is either
// done or stopped, at least one of them stopped; nil otherwise. Done is
// SUCCEEDED, or serving when the caller waits for no more than that.
//
// It reads the apps and not the rollout's phase alone, because a stopped app
// beside a stabilizing one leaves the rollout STABILIZING.
func stoppedApps(env string, rollout wireRollout, phase string, untilServing bool) *deploytarget.AppsStoppedError {
	switch phase {
	case wireRolloutPhaseUnknown, wireRolloutPhaseStabilizing, wireRolloutPhaseSucceeded:
	default:
		// Degraded, superseded, held or still moving: that outcome stands.
		return nil
	}
	out := &deploytarget.AppsStoppedError{Env: env, PromotionID: rollout.Promotion.ID}
	for _, w := range rollout.Workloads {
		switch {
		case w.StoppedReason.Stopped():
			out.Stopped = append(out.Stopped, deploytarget.NewStoppedApp(w.Name, w.StoppedReason, w.Reason, w.LastError))
		case w.Phase == wireRolloutPhaseSucceeded, untilServing && w.Phase == wireRolloutPhaseStabilizing:
			out.Running = append(out.Running, w.Name)
		default:
			return nil
		}
	}
	if len(out.Stopped) == 0 {
		return nil
	}
	return out
}

// deployStoppedJSON is the `stopped` object of the deploy and wait documents.
type deployStoppedJSON struct {
	PromotionID string           `json:"promotion_id,omitempty"`
	Apps        []stoppedAppJSON `json:"apps"`
	// Running are the apps confirmed on the release.
	Running []string `json:"running"`
}

type stoppedAppJSON struct {
	Name string `json:"name"`
	// StoppedReason is the control plane's reason in lower case ("owner"),
	// or a number for one it does not name.
	StoppedReason string `json:"stopped_reason"`
	Reason        string `json:"reason"`
	// Hint says how to start an app its owner stopped.
	Hint string `json:"hint,omitempty"`
	// Start is the command that starts it; absent for any other stop.
	Start string `json:"start,omitempty"`
}

func stoppedDocument(e *deploytarget.AppsStoppedError) *deployStoppedJSON {
	if e == nil {
		return nil
	}
	doc := &deployStoppedJSON{PromotionID: e.PromotionID, Apps: []stoppedAppJSON{}, Running: append([]string{}, e.Running...)}
	for _, app := range e.Stopped {
		doc.Apps = append(doc.Apps, stoppedAppJSON{
			Name: app.Name, StoppedReason: stopReasonName(app.Code), Reason: app.Reason, Hint: app.Hint, Start: app.StartCommand(e.Env),
		})
	}
	return doc
}

func stopReasonName(r deploytarget.StopReason) string {
	return lowerWireEnum(string(r), "DEPLOY_SUSPEND_REASON_")
}
