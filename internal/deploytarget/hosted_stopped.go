package deploytarget

// A STOPPED APP in a hosted rollout. The release is recorded and applied, and
// an app somebody (or the platform) stopped does not run it: it starts on the
// release when it is started. Waiting cannot change that, so a wait ends once
// every other app is done, with its own outcome: neither a success, since the
// release does not run everywhere, nor a timeout or a failure.

import (
	"encoding/json"
	"fmt"
	"strings"
)

// StopReason is DeployWorkloadRollout.stopped_reason, a DeploySuspendReason
// value name. protojson writes a value the control plane does not know itself
// as a bare number, which is kept as its digits.
type StopReason string

const (
	stopReasonUnspecified StopReason = "DEPLOY_SUSPEND_REASON_UNSPECIFIED"
	// StopReasonOwner means the app's owner stopped it, and can start it.
	StopReasonOwner StopReason = "DEPLOY_SUSPEND_REASON_OWNER"
	// stopReasonSleeping: scaled to zero while idle. It wakes by itself.
	stopReasonSleeping StopReason = "DEPLOY_SUSPEND_REASON_SLEEPING"
)

// UnmarshalJSON accepts a value name, a value number, or null.
func (r *StopReason) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, (*string)(r))
	}
	var n int32
	if err := json.Unmarshal(b, &n); err != nil {
		return fmt.Errorf("decode a stop reason from %s: %w", b, err)
	}
	switch n {
	case 0:
		*r = stopReasonUnspecified
	case 1:
		*r = StopReasonOwner
	case 5:
		*r = stopReasonSleeping
	default:
		*r = StopReason(fmt.Sprint(n))
	}
	return nil
}

// Stopped reports whether the control plane says the app is stopped. A reason
// this forge does not know counts: the field is only set for a stop. An absent
// one (an older control plane) does not.
func (r StopReason) Stopped() bool {
	return r != "" && r != stopReasonUnspecified && r != stopReasonSleeping
}

// StoppedApp is one app that does not run the release because it is stopped.
type StoppedApp struct {
	Name string
	Code StopReason
	// Reason is the control plane's sentence, without the app's name.
	Reason string
	// Hint says how to start the app. Set for an owner's stop alone, the one
	// the reader can undo there.
	Hint string
}

// NewStoppedApp builds a StoppedApp from a rollout row's own fields.
func NewStoppedApp(name string, code StopReason, reason, lastError string) StoppedApp {
	app := StoppedApp{Name: name, Code: code, Reason: strings.TrimPrefix(reason, name+": ")}
	if app.Reason == "" {
		app.Reason = "the app is stopped"
	}
	if code == StopReasonOwner {
		app.Hint = lastError
	}
	return app
}

// StartCommand starts an app of env its owner stopped; "" for any other stop,
// which that command does not undo.
func (a StoppedApp) StartCommand(env string) string {
	if a.Code != StopReasonOwner {
		return ""
	}
	return "forge env start " + env + " --target " + a.Name
}

// AppsStoppedError ends a wait whose every app is either done or stopped, with
// at least one stopped.
type AppsStoppedError struct {
	Env         string
	PromotionID string
	Stopped     []StoppedApp
	// Running are the apps confirmed on the release.
	Running []string
}

func (e *AppsStoppedError) Error() string {
	var b strings.Builder
	switch n := len(e.Stopped); {
	case len(e.Running) == 0:
		fmt.Fprintf(&b, "env %q: no app runs this release, because every app is stopped:", e.Env)
	case n == 1:
		fmt.Fprintf(&b, "env %q: this release went out to %s; 1 app is stopped and does not run it:", e.Env, strings.Join(e.Running, ", "))
	default:
		fmt.Fprintf(&b, "env %q: this release went out to %s; %d apps are stopped and do not run it:", e.Env, strings.Join(e.Running, ", "), n)
	}
	for _, app := range e.Stopped {
		fmt.Fprintf(&b, "\n  %s: %s", app.Name, app.Reason)
		if app.Hint != "" {
			fmt.Fprintf(&b, "\n    %s", app.Hint)
		}
		if start := app.StartCommand(e.Env); start != "" {
			fmt.Fprintf(&b, "\n    start it with: %s", start)
		}
	}
	return b.String()
}
