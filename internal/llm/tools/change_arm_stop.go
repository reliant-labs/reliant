// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// stop_change_arm is the one thing Autopilot may do to a Forge Change on its
// own (forge docs/proposals/llm-agent-observability.md §12, decision 14):
// stop it, when an AI alert attributes a regression to one of its arms and
// the change's people opted it in (Change.autopilot_may_stop, default off).
// It is the same ChangesService.StopChange kill switch manage_change's stop
// calls, as the run's owner, so the stop is recorded like any other: one
// change event (with the reason given here) and one activity event.
//
// Everything else is refused, and the refusal is the answer, not an error:
// a change nobody opted in, one that is not running an experiment or a
// rollout, a variant that is not one of its live arms, the change's default
// (stopping hands everyone the default, so it would spread that arm, not stop
// it), a change whose current run is not the run the regression was measured
// on (an earlier run's failures never stop a newer run), and a change the
// environment's current release does not declare. It
// never launches, ramps, rolls out, edits or previews anything, and it never
// turns the opt-in on: a person does that.
//
// It is a workflow step (the built-in autopilot-oncall's arm_stop node), whose
// inputs come from the graph, not from a model.

const ToolStopChangeArm = names.ToolStopChangeArm

// maxArmStopReason bounds the reason recorded with the stop (the control
// plane's StopChangeRequest.reason).
const maxArmStopReason = 500

// The statuses stop_change_arm returns.
const (
	// ArmStopStopped: the change was stopped; everyone gets its default.
	ArmStopStopped = "stopped"
	// ArmStopRefused: the change may not be stopped by Autopilot, or not for
	// this arm (ArmStopOutput.Why says which rule).
	ArmStopRefused = "refused"
	// ArmStopFailed: the change could not be read or stopped (no live
	// sign-in, the control plane refused or is unreachable). Its detail
	// begins with that, and that a person has to act (armStopFailure).
	ArmStopFailed = "failed"
)

// The reasons a stop is refused (ArmStopOutput.Why).
const (
	armWhyNotOptedIn  = "not_opted_in"
	armWhyNoChange    = "no_change"
	armWhyNotRunning  = "not_running"
	armWhyRunChanged  = "run_changed"
	armWhyUndeclared  = "undeclared"
	armWhyDefaultArm  = "default_arm"
	armWhyNotAnArm    = "not_an_arm"
	armWhyInvalid     = "invalid"
	armWhyUnavailable = "unavailable"
	armWhyStopped     = "stopped"
	armWhyError       = "error"
)

const stopChangeArmDescription = `Stop a running Forge Change whose arm (variant) an AI alert attributes a regression to, when, and only when, the change's people opted in to Autopilot stopping it (autopilot_may_stop). Stopping is the kill switch: everyone gets the change's default and its open run ends; it is recorded in the change's audit trail with the reason given here. It refuses a change that is not opted in, not running an experiment or rollout, whose current run is not the run the regression was measured on (forge.change.run), not declared by the environment's current release, a variant that is not one of its live arms, and the change's default variant (stopping would hand everyone that arm). It never launches, ramps, rolls out or edits a change.

In a workflow, call it as a node with no model: type: invoke_tool, tool: stop_change_arm, params: {environment, change_key, variant, run, reason}.`

// StopChangeArmParams is stop_change_arm's input.
type StopChangeArmParams struct {
	Environment string `json:"environment" jsonschema:"required,description=The change's environment: its id (an alert's reliant_env_id) or its name."`
	ChangeKey   string `json:"change_key" jsonschema:"required,description=The change's key (changes.yaml), as forge.change.key on the regressed spans."`
	Variant     string `json:"variant" jsonschema:"required,description=The arm the regression is attributed to, as forge.change.variant on the regressed spans."`
	Run         string `json:"run" jsonschema:"required,description=The measured run (experiment or rollout) the regression was seen in, as forge.change.run on the regressed spans. The stop is refused unless it is the change's current run."`
	Reason      string `json:"reason" jsonschema:"required,description=Why it is stopped (500 characters at most), recorded with the stop: the alert and the evidence."`
}

// StopChangeArmOutput is stop_change_arm's structured result: what a
// workflow's next node routes on (nodes.<id>.data.<field>).
type StopChangeArmOutput struct {
	// Status is stopped, refused or failed.
	Status string `json:"status"`
	// Why is the rule that decided: stopped, not_opted_in, no_change,
	// not_running, run_changed, undeclared, default_arm, not_an_arm, invalid,
	// unavailable or error.
	Why string `json:"why"`
	// Detail says it for a person.
	Detail        string `json:"detail"`
	ChangeID      string `json:"change_id,omitempty"`
	ChangeKey     string `json:"change_key"`
	EnvironmentID string `json:"environment_id,omitempty"`
	Variant       string `json:"variant"`
	// Run is the measured run the stop was asked for.
	Run string `json:"run"`
	// Revision is the change's revision after the stop, or as read.
	Revision int64 `json:"revision,omitempty"`
}

type stopChangeArmTool struct {
	repo       runCallerStore
	controller ChangeController
}

// NewStopChangeArmTool builds stop_change_arm. controller nil (no hosted
// control plane) reports Forge Changes unavailable.
func NewStopChangeArmTool(repo runCallerStore, controller ChangeController) Tool {
	return NewToolWrapper[StopChangeArmParams, ToolResponse](&stopChangeArmTool{repo: repo, controller: controller})
}

func (f *ToolsFactory) StopChangeArm() Tool {
	return NewStopChangeArmTool(f.store(), f.opts.ChangeController)
}

func (t *stopChangeArmTool) Name() string        { return ToolStopChangeArm }
func (t *stopChangeArmTool) Description() string { return stopChangeArmDescription }

// RequiresPermission is false: it only ever reduces exposure, on a change a
// person opted in, which never waits for anyone (changes.md: stop never needs
// approval).
func (t *stopChangeArmTool) RequiresPermission(StopChangeArmParams) (bool, error) {
	return false, nil
}

func (t *stopChangeArmTool) Execute(tc *rctx.ToolContext, p StopChangeArmParams) (ToolResponse, error) {
	out := StopChangeArmOutput{ChangeKey: strings.TrimSpace(p.ChangeKey), Variant: strings.TrimSpace(p.Variant), Run: strings.TrimSpace(p.Run)}
	env := strings.TrimSpace(p.Environment)
	reason := strings.Join(strings.Fields(p.Reason), " ")
	var problems []string
	if env == "" {
		problems = append(problems, "environment is required")
	}
	if out.ChangeKey == "" {
		problems = append(problems, "change_key is required")
	}
	if out.Variant == "" {
		problems = append(problems, "variant is required")
	}
	if out.Run == "" {
		problems = append(problems, "run is required (forge.change.run of the regressed spans)")
	}
	if reason == "" {
		problems = append(problems, "reason is required")
	} else if utf8.RuneCountInString(reason) > maxArmStopReason {
		reason = string([]rune(reason)[:maxArmStopReason-1]) + "…"
	}
	if len(problems) > 0 {
		return armStopResult(out, ArmStopRefused, armWhyInvalid, strings.Join(problems, "; ")+". Nothing changed."), nil
	}
	caller, failure := resolveRunCaller(tc, t.repo)
	if failure != nil {
		return armStopResult(out, ArmStopFailed, armWhyError, armStopFailure(out.ChangeKey, false, failure.Content)), nil
	}
	if t.controller == nil {
		return armStopResult(out, ArmStopFailed, armWhyUnavailable, armStopFailure(out.ChangeKey, false, changesUnavailable)), nil
	}
	// Judged on the change as the control plane holds it now, and stopped at
	// exactly that revision: a change a person edited in between (turned the
	// opt-in off, rolled the arm back) is read and judged again, once.
	for attempt := 0; ; attempt++ {
		c, status, why, detail := t.judge(tc.Context, caller, env, out)
		if c != nil {
			out.ChangeID, out.EnvironmentID, out.Revision = c.ID, c.EnvironmentID, c.Revision
		}
		if status != "" {
			return armStopResult(out, status, why, detail), nil
		}
		stopped, err := t.controller.ApplyChange(tc.Context, caller.userID, ChangeOp{
			Action: "stop", ChangeID: c.ID, ExpectedRevision: c.Revision, Reason: reason,
		})
		var apiErr *ChangeAPIError
		if errors.As(err, &apiErr) && apiErr.Reason == "change_revision_conflict" && attempt == 0 {
			continue
		}
		if err != nil {
			return armStopResult(out, ArmStopFailed, armWhyError, armStopFailure(out.ChangeKey, stopMayHaveApplied(err), describeChangeError(err, "stop")+".")), nil
		}
		out.Revision = stopped.Revision
		return armStopResult(out, ArmStopStopped, armWhyStopped, fmt.Sprintf(
			"Stopped %s in %s because Autopilot attributed a regression to its arm %s: everyone gets the default (%s) now, and its run ended (revision %d).",
			stopped.Key, envLabel(stopped), out.Variant, declaredDefault(c), stopped.Revision)), nil
	}
}

// judge reads the change out names in env and decides whether Autopilot may
// stop it for out.Variant. A non-empty status is the answer (refused or
// failed); an empty one means stop c.
func (t *stopChangeArmTool) judge(ctx context.Context, caller *runCaller, env string, out StopChangeArmOutput) (c *ChangeSummary, status, why, detail string) {
	list, err := t.controller.ListChanges(ctx, caller.userID, caller.chat.ProjectID, ChangeFilter{Environment: env})
	if err != nil {
		return nil, ArmStopFailed, armWhyError, armStopFailure(out.ChangeKey, false, "The changes of environment "+env+" could not be read: "+describeChangeError(err, "")+".")
	}
	for i := range list {
		if list[i].Key == out.ChangeKey {
			c = &list[i]
			break
		}
	}
	if c == nil {
		return nil, ArmStopRefused, armWhyNoChange, "Environment " + env + " has no change " + out.ChangeKey + ". Nothing changed."
	}
	switch {
	case !c.AutopilotMayStop:
		return c, ArmStopRefused, armWhyNotOptedIn, fmt.Sprintf(
			"Change %s is not opted in to Autopilot stopping it (autopilot_may_stop is off, the default), so it was left running. A person can stop it, or turn the opt-in on for next time: on the flag's page under Autopilot, or manage_change action=draft autopilot_may_stop=true when they ask for it.", c.Key)
	case c.Mode != "experiment" && c.Mode != "rollout":
		return c, ArmStopRefused, armWhyNotRunning, fmt.Sprintf(
			"Change %s is %s, not running an experiment or a rollout, so it has no arm to stop. Nothing changed.", c.Key, describeDelivery(*c))
	case c.Run == nil || c.Run.ID != out.Run:
		current := "no open run"
		if c.Run != nil {
			current = "run " + c.Run.ID
		}
		return c, ArmStopRefused, armWhyRunChanged, fmt.Sprintf(
			"The regression was measured on run %s of change %s, but its current run is %s: an earlier run's failures never stop a newer one. Nothing changed.", out.Run, c.Key, current)
	case c.Declaration == nil:
		return c, ArmStopRefused, armWhyUndeclared, fmt.Sprintf(
			"The environment's current release does not declare change %s, so its default is unknown and stopping it is not a safe bet. Nothing changed.", c.Key)
	case out.Variant == c.Declaration.DefaultVariant:
		return c, ArmStopRefused, armWhyDefaultArm, fmt.Sprintf(
			"%s is the default of change %s: stopping the change would give everyone that arm, so it was left running. A person should look.", out.Variant, c.Key)
	case !liveArm(*c, out.Variant):
		return c, ArmStopRefused, armWhyNotAnArm, fmt.Sprintf(
			"%s is not a live arm of change %s (%s). Nothing changed.", out.Variant, c.Key, describeDelivery(*c))
	}
	return c, "", "", ""
}

// liveArm reports whether variant is delivered by c's running experiment (an
// arm of its split with a share) or rollout (its rollout variant).
func liveArm(c ChangeSummary, variant string) bool {
	if c.Mode == "rollout" {
		return c.RolloutVariant == variant
	}
	for _, arm := range c.Split {
		if arm.Variant == variant && arm.WeightBP > 0 {
			return true
		}
	}
	return false
}

func declaredDefault(c *ChangeSummary) string {
	if c == nil || c.Declaration == nil || c.Declaration.DefaultVariant == "" {
		return "the default"
	}
	return c.Declaration.DefaultVariant
}

// armStopFailure is a failed stop's detail: first what it means for the
// change and who has to act, then why. A reader may cut it, and the reason
// alone reads as if nothing were left to do.
func armStopFailure(key string, mayHaveApplied bool, why string) string {
	if mayHaveApplied {
		return "It is not known whether change " + key + " was stopped: a person has to check it, and stop it if it still runs. " + why
	}
	return "Change " + key + " was NOT stopped: a person has to stop it. " + why
}

// stopMayHaveApplied reports whether err leaves open that the stop was made:
// the call broke off, or the control plane failed on it, after it was sent. A
// refusal, or no sign-in to send it with, does not.
func stopMayHaveApplied(err error) bool {
	var apiErr *ChangeAPIError
	if !errors.As(err, &apiErr) {
		return !svcerr.IsUserError(err)
	}
	switch apiErr.Code {
	case "permission_denied", "unauthenticated", "invalid_argument", "unimplemented",
		"failed_precondition", "not_found", "already_exists", "out_of_range", "resource_exhausted":
		return false
	}
	return true
}

func armStopResult(out StopChangeArmOutput, status, why, detail string) ToolResponse {
	out.Status, out.Why, out.Detail = status, why, detail
	resp := NewTextResponse(detail)
	if status == ArmStopFailed {
		resp = NewTextErrorResponse(detail)
	}
	return WithResponseMetadata(resp, out)
}
