// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"go.temporal.io/sdk/temporal"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/machinefailure"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/requirements"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/schema"
)

// PreflightRequirementsInput is the run's declared `requires:` and who the run
// is, so the checks see the machine and the connections its nodes will.
type PreflightRequirementsInput struct {
	ChatID         string                   `json:"chat_id" reliant:"-"`
	WorkflowID     string                   `json:"workflow_id" reliant:"-"`
	DaemonSelector *toolexec.DaemonSelector `json:"daemon_selector,omitempty"`
	Tools          []string                 `json:"tools,omitempty"`
	Integrations   []string                 `json:"integrations,omitempty"`
	Repos          []string                 `json:"repos,omitempty"`
	ActingIdentity string                   `json:"acting_identity,omitempty"`
	Automation     string                   `json:"automation,omitempty"`
	// MachineWait says the workflow waits for a machine that is not taking
	// new work, on its own timer, when told Waiting. A workflow worker older
	// than the field reads any success as "requirements met", so without it
	// the check waits inside the attempt and fails, as it always did.
	MachineWait bool `json:"machine_wait,omitempty"`
	// Rechecking marks a check after one that reported Waiting.
	Rechecking bool `json:"rechecking,omitempty"`
	// Final marks the last check of the workflow's wait budget: a machine
	// still away fails the check instead of reporting Waiting.
	Final bool `json:"final,omitempty"`
	// WaitBudgetSeconds is that budget, for the final failure's message.
	WaitBudgetSeconds int `json:"wait_budget_seconds,omitempty"`
	// FailedSince is PreflightDaemonCheckInput.FailedSince's: the machine's
	// unbroken run of Failed reports, from the previous check's output.
	FailedSince *time.Time `json:"failed_since,omitempty"`
}

// PreflightRequirementsOutput lists what is missing; empty when everything
// is there.
type PreflightRequirementsOutput struct {
	Problems []requirements.Problem `json:"problems,omitempty"`
	// Waiting is true when the probe never reached the machine, which may
	// still take it: nothing was checked, and the workflow checks again.
	Waiting bool `json:"waiting,omitempty"`
	// FailedSince is what the next check is passed (see the input's).
	FailedSince *time.Time `json:"failed_since,omitempty"`
}

// chatMachineMarker records that a chat's run is waiting for its machine
// (ChatActivity.WAITING_FOR_DAEMON).
type chatMachineMarker interface {
	SetChatDaemonBlocked(ctx context.Context, chatID string, blocked bool) error
}

// PreflightRequirementsErrType is the non-retryable error a run whose
// requirements are not met fails with. Its message names every problem.
const PreflightRequirementsErrType = requirements.UnmetErrType

// preflightProbeTimeout bounds the probe command on the machine (ls-remote of
// each repo included).
const preflightProbeTimeout = 3 * time.Minute

// PreflightRequirementsActivity checks a run's `requires:` before its first
// node: tools on the machine's PATH, checkouts that exist and reach origin
// with no local tag diverged from origin's, and integrations whose connection
// resolves for the run's owner. Unmet requirements fail the run, with every
// problem named; a check that could not run (the machine did not answer) is
// an ordinary error the activity's retry policy owns.
//
// A probe that never reached the machine is neither. The machine preflight
// just found it connected, so it is restarting or draining for an update,
// which can take over ten minutes: the check reports Waiting and the workflow
// asks again on a timer, holding no activity slot, while the chat says it is
// waiting for its machine.
type PreflightRequirementsActivity struct {
	repo        RunExecutorContextStore
	rows        ProjectWorktreeReader
	executor    toolexec.ToolExecutor
	credentials httpaction.CredentialSource
	// machine overrides the daemon-backed probe runner; tests set it.
	machine func(RunExecutorContext) requirements.Machine
	// router resolves the run's machine as the run's commands do.
	router toolexec.DaemonRouter
	// marker shows the wait in the chat; nil shows nothing.
	marker chatMachineMarker
	// runs reads whether the run is paused (WithRuns); nil is never.
	runs WorkflowLoader
}

// WithRuns lets the check go on without a paused run's absent machine
// (withoutMachine).
func (a *PreflightRequirementsActivity) WithRuns(runs WorkflowLoader) *PreflightRequirementsActivity {
	a.runs = runs
	return a
}

// WithMachineMarker shows a run waiting for its machine as such in its chat.
func (a *PreflightRequirementsActivity) WithMachineMarker(marker chatMachineMarker) *PreflightRequirementsActivity {
	a.marker = marker
	return a
}

// WithDaemonRouter resolves a machine named by name, type or labels the way
// the run's commands will (resolveRunCheckout).
func (a *PreflightRequirementsActivity) WithDaemonRouter(router toolexec.DaemonRouter) *PreflightRequirementsActivity {
	a.router = router
	return a
}

// NewPreflightRequirementsActivity builds the activity. credentials may be nil
// (a worker with no connections), which fails any required integration.
func NewPreflightRequirementsActivity(repo RunExecutorContextStore, rows ProjectWorktreeReader, executor toolexec.ToolExecutor, credentials httpaction.CredentialSource) *PreflightRequirementsActivity {
	return &PreflightRequirementsActivity{repo: repo, rows: rows, executor: executor, credentials: credentials}
}

func (a *PreflightRequirementsActivity) Name() string        { return "PreflightRequirements" }
func (a *PreflightRequirementsActivity) DisplayName() string { return "Preflight Requirements" }
func (a *PreflightRequirementsActivity) Description() string {
	return "Check a run's declared requirements (tools, integrations, checkouts) before its first node"
}
func (a *PreflightRequirementsActivity) Category() schema.ActivityCategory {
	return schema.CategoryUtility
}

func (a *PreflightRequirementsActivity) Execute(ctx context.Context, input PreflightRequirementsInput) (PreflightRequirementsOutput, error) {
	req := &reliantv1.WorkflowRequirements{Tools: input.Tools, Integrations: input.Integrations, Repos: input.Repos}
	if requirements.Empty(req) {
		return PreflightRequirementsOutput{}, nil
	}

	var machine requirements.Machine
	var execCtx RunExecutorContext
	if requirements.NeedsMachine(req) {
		var err error
		execCtx, err = resolveRunExecutorContext(ctx, a.repo, a.rows, input.ChatID)
		if err != nil {
			return PreflightRequirementsOutput{}, fmt.Errorf("resolve the run's machine: %w", err)
		}
		if !execCtx.NoMachine {
			if err := chatMayUseMachine(ctx, execCtx.chat, execCtx.project); err != nil {
				if machineCheckFailed(err) {
					return PreflightRequirementsOutput{}, err
				}
				return PreflightRequirementsOutput{}, preflightVerdict(err)
			}
			if input.DaemonSelector != nil {
				execCtx.DaemonSelector = input.DaemonSelector
			}
			if away, err := a.awayWhilePaused(ctx, input, execCtx); err != nil {
				return PreflightRequirementsOutput{}, err
			} else if away {
				return a.withoutMachine(ctx, input)
			}
			// The probe runs where the run's commands run: the project root,
			// with the machine's own credentials (ls-remote authenticates).
			execCtx.WorktreeID, execCtx.WorktreePath = "", ""
			// The project root is that machine's own checkout. A machine
			// without one is the run's one unmet requirement, with the way
			// out, and nothing runs.
			if err := resolveRunCheckout(ctx, a.repo, a.router, &execCtx); err != nil {
				report := requirements.Report{Problems: []requirements.Problem{{
					Kind: "project", Name: execCtx.ProjectName,
					Problem: svcerr.ToConnect(err).Message(),
					Fix:     "switch the chat to a machine that has the project, or clone it onto this one",
				}}}
				return PreflightRequirementsOutput{Problems: report.Problems},
					temporal.NewNonRetryableApplicationError(report.Error(), PreflightRequirementsErrType, nil, report.Problems)
			}
			if a.machine != nil {
				machine = a.machine(execCtx)
			} else {
				remote := NewRemoteRunExecutor(a.executor)
				remote.SetContext(execCtx)
				machine = runExecutorMachine{exec: remote, dir: execCtx.ProjectPath, noWait: input.MachineWait}
			}
		}
	}

	var creds requirements.Credentials
	if a.credentials != nil {
		creds = connectionCheck{
			src: a.credentials,
			site: httpaction.CredentialRequest{
				RunID: input.WorkflowID, NodeID: "preflight",
				ActingIdentity: input.ActingIdentity, Automation: input.Automation,
			},
		}
	}

	report, err := requirements.Check(ctx, req, machine, creds)
	var transportErr *toolexec.TransportError
	if input.MachineWait && errors.As(err, &transportErr) && transportErr.NotDispatched {
		if paused, err := runPaused(ctx, a.runs, input.WorkflowID); err != nil {
			return PreflightRequirementsOutput{}, err
		} else if paused {
			return a.withoutMachine(ctx, input)
		}
		return a.machineAway(ctx, input, execCtx, transportErr)
	}
	if input.Rechecking {
		a.setBlocked(ctx, input.ChatID, false)
	}
	if err != nil {
		return PreflightRequirementsOutput{}, err
	}
	if !report.OK() {
		return PreflightRequirementsOutput{Problems: report.Problems},
			temporal.NewNonRetryableApplicationError(report.Error(), PreflightRequirementsErrType, nil, report.Problems)
	}
	return PreflightRequirementsOutput{}, nil
}

// awayWhilePaused reports whether the run is paused and its machine is not
// connected. A router that cannot tell leaves it to the probe.
func (a *PreflightRequirementsActivity) awayWhilePaused(ctx context.Context, input PreflightRequirementsInput, execCtx RunExecutorContext) (bool, error) {
	if a.router == nil {
		return false, nil
	}
	paused, err := runPaused(ctx, a.runs, input.WorkflowID)
	if err != nil || !paused {
		return false, err
	}
	online, err := a.router.IsDaemonOnline(ctx, execCtx.UserID, execCtx.DaemonSelector)
	return err == nil && !online, nil
}

// withoutMachine checks what a paused run requires besides its absent machine.
// It neither waits for the machine nor fails over it: the run stops at its
// pause right behind this check, and a tool or checkout it then lacks fails the
// step that uses it.
func (a *PreflightRequirementsActivity) withoutMachine(ctx context.Context, input PreflightRequirementsInput) (PreflightRequirementsOutput, error) {
	logging.InfoContext(ctx, "[PreflightRequirements] The run is paused and its machine is not connected; its tools and checkouts go unchecked",
		"chatID", input.ChatID, "tools", input.Tools, "repos", input.Repos)
	a.setBlocked(ctx, input.ChatID, false)
	input.Tools, input.Repos, input.Rechecking = nil, nil, false
	return a.Execute(ctx, input)
}

// machineAway answers a check whose probe never reached the machine: Waiting
// while the machine may still take it, else the failure that ends the wait. A
// machine that was removed, or whose failure to start has held, ends it at
// once (machineNotComing).
func (a *PreflightRequirementsActivity) machineAway(ctx context.Context, input PreflightRequirementsInput, execCtx RunExecutorContext, cause *toolexec.TransportError) (PreflightRequirementsOutput, error) {
	failedSince, notComing := machineNotComing(ctx, a.router, execCtx.UserID, execCtx.DaemonSelector, timeOrZero(input.FailedSince), machinefailure.Settle)
	if notComing == nil && input.Final {
		notComing = svcerr.WithClass(fmt.Errorf("the run's machine did not take new work %s: %s",
			waitBudgetPhrase(input.WaitBudgetSeconds), cause.Detail), svcerr.ClassUser)
	}
	if notComing != nil {
		a.setBlocked(ctx, input.ChatID, false)
		return PreflightRequirementsOutput{}, preflightVerdict(notComing)
	}
	logging.InfoContext(ctx, "[PreflightRequirements] The machine is not taking new work; the run waits for it",
		"chatID", input.ChatID, "daemonID", cause.DaemonID, "detail", cause.Detail)
	a.setBlocked(ctx, input.ChatID, true)
	return PreflightRequirementsOutput{Waiting: true, FailedSince: timeOrNil(failedSince)}, nil
}

// setBlocked records whether the chat's run is waiting for its machine.
// Best-effort, and it outlives a cancelled check.
func (a *PreflightRequirementsActivity) setBlocked(ctx context.Context, chatID string, blocked bool) {
	if a.marker == nil {
		return
	}
	if err := a.marker.SetChatDaemonBlocked(context.WithoutCancel(ctx), chatID, blocked); err != nil {
		logging.WarnContext(ctx, "[PreflightRequirements] Failed to update the waiting-for-machine marker",
			"chatID", chatID, "blocked", blocked, "error", err)
	}
}

// runExecutorMachine runs the probe through the same path a run node's
// command takes.
type runExecutorMachine struct {
	exec RunExecutor
	dir  string
	// noWait fails a probe to a machine that is away at once, for a caller
	// that waits for the machine itself.
	noWait bool
}

func (m runExecutorMachine) Run(ctx context.Context, command string) (string, int, error) {
	if m.noWait {
		ctx = toolexec.WithoutDaemonReconnectWait(ctx)
	}
	result, err := m.exec.ExecuteCommand(ctx, command, m.dir, int(preflightProbeTimeout/time.Millisecond), nil)
	return result.Stdout, result.ExitCode, err
}

// connectionCheck resolves an integration's connection the way an action
// node of the run would, without using it. An integration that declares no
// auth, and uses no other integration's connection, needs none.
type connectionCheck struct {
	src  httpaction.CredentialSource
	site httpaction.CredentialRequest
}

func (c connectionCheck) Check(ctx context.Context, integration string) error {
	var manifest *reliantv1.IntegrationManifest
	for _, m := range catalog.MustBuiltin().Manifests() {
		if m.GetId() == integration {
			manifest = m
			break
		}
	}
	if manifest == nil {
		return fmt.Errorf("%s is not an integration this release knows", integration)
	}
	conn := manifest.GetConnection()
	if !needsCredential(conn) {
		return nil
	}
	req := c.site
	req.IntegrationID, req.Connection, req.ServerPlaced = integration, conn, true
	cred, err := c.src.Credential(ctx, req)
	if err != nil {
		var ce *httpaction.CredentialError
		if errors.As(err, &ce) && ce.Message != "" {
			return errors.New(strings.TrimRight(ce.Message, ". "))
		}
		return fmt.Errorf("its connection could not be resolved: %w", err)
	}
	if cred == nil {
		return errors.New("its connection resolved to no credential")
	}
	return nil
}

// needsCredential reports whether conn resolves to a credential: it declares
// its own auth, or it is a `use` consumer (google_drive, google_docs) that
// rides another integration's connection and declares none of its own.
func needsCredential(conn *reliantv1.ConnectionSpec) bool {
	return len(conn.GetAuth()) > 0 || conn.GetUse() != nil
}
