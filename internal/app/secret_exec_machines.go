package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/daemonerr"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/gitpublish"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/secretexec"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// secretExecMachines is run_with_secrets' reach to the run's own machine
// (tools.SecretExecMachines). The machine is resolved once from the call's
// daemon selector, exactly as the run's other tools are routed (a selector
// resolves only among the owner's own daemons), and exec.prepare goes to that
// daemon id: the secret-exec ticket is bound to it.
type secretExecMachines struct {
	router  toolexec.DaemonRouter
	daemons interface {
		GetDaemon(ctx context.Context, id string) (*core.Daemon, error)
	}
}

// secretExecPrepareTimeoutMs bounds exec.prepare (digests, a key).
const secretExecPrepareTimeoutMs = 60_000

// A daemon refuses exec.prepare, unrun, while it finalizes a workspace's
// recovery (toolexec.ErrRecoveryFinalizing); one older than 2026-12-24 does so
// for any workspace on the machine. At execution the person has already
// approved the card, so the command is sent again for a while before the call
// is refused. The budget and one send fit in the preview activity's two
// minutes. Tests shorten both.
var (
	secretExecRefusedBudget = 45 * time.Second
	secretExecRefusedWait   = 3 * time.Second
)

var _ tools.SecretExecMachines = secretExecMachines{}

func (m secretExecMachines) RunMachine(ctx context.Context, userID string) (tools.SecretExecMachine, error) {
	id, err := toolexec.ResolveDaemonIDForSelector(ctx, m.router, userID, toolexec.DaemonSelectorFromContext(ctx))
	if err != nil {
		return tools.SecretExecMachine{}, fmt.Errorf("resolving the run's machine: %w", err)
	}
	d, err := m.daemons.GetDaemon(ctx, id)
	if svcerr.IsNotFound(err) || (err == nil && d == nil) {
		// No registration row: it advertised nothing.
		return tools.SecretExecMachine{DaemonID: id}, nil
	}
	if err != nil {
		return tools.SecretExecMachine{}, fmt.Errorf("reading the machine's registration: %w", err)
	}
	name := d.Name
	if name == "" && d.Hostname != nil {
		name = *d.Hostname
	}
	return tools.SecretExecMachine{DaemonID: id, Name: name, SecretExec: gitpublish.HasCapability(d.Capabilities, secretexec.Capability)}, nil
}

func (m secretExecMachines) Prepare(ctx context.Context, userID, daemonID string, req secretexec.PrepareRequest) (secretexec.PrepareResponse, error) {
	deadline := time.Now().Add(secretExecRefusedBudget)
	for {
		var resp secretexec.PrepareResponse
		err := m.send(ctx, userID, daemonID, secretexec.CommandPrepare, req, &resp, secretExecPrepareTimeoutMs)
		if err == nil {
			return resp, nil
		}
		if !toolexec.IsRecoveryFinalizing(err) || !time.Now().Add(secretExecRefusedWait).Before(deadline) {
			return resp, prepareRefusal(err)
		}
		select {
		case <-ctx.Done():
			return resp, prepareRefusal(err)
		case <-time.After(secretExecRefusedWait):
		}
	}
}

// prepareRefusal says why the machine did not inspect the command: its state,
// or its own words. Any other failure is returned as it is, for the tool's
// generic line.
func prepareRefusal(err error) error {
	if toolexec.IsRecoveryFinalizing(err) {
		return tools.RefuseSecretUse("the machine is cleaning up a workspace and is refusing new work for now, so it did not inspect the command; nothing ran. The command and working_dir are not the problem: call run_with_secrets again in a few minutes, which raises a new card", err)
	}
	reason, ok := toolexec.DaemonReportedText(err)
	if state, is := daemonerr.MachineState("", err); is {
		reason, ok = svcerr.ToConnect(state).Message(), true
	}
	if !ok {
		return err
	}
	return tools.RefuseSecretUse("the machine could not inspect the command: "+strings.Join(strings.Fields(reason), " ")+"; nothing ran", err)
}

// send marshals req to daemonID and reads its answer. An error carries the
// daemon's text, never the payload (which holds only sealed values).
func (m secretExecMachines) send(ctx context.Context, userID, daemonID, command string, req, resp any, timeoutMs int32) error {
	payload, err := json.Marshal(req)
	if err != nil {
		return fmt.Errorf("marshal %s: %w", command, err)
	}
	raw, err := m.router.SendDaemonCommandToDaemon(ctx, userID, daemonID, command, payload, timeoutMs)
	if err != nil {
		return fmt.Errorf("daemon command %s: %w", command, err)
	}
	if err := json.Unmarshal(raw, resp); err != nil {
		return fmt.Errorf("unmarshal %s response: %w", command, err)
	}
	return nil
}
