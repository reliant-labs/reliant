package app

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/reliant-labs/forge/pkg/svcerr"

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
	var resp secretexec.PrepareResponse
	err := m.send(ctx, userID, daemonID, secretexec.CommandPrepare, req, &resp, secretExecPrepareTimeoutMs)
	return resp, err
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
