// Copyright (c) 2026 Reliant Labs

package app

import (
	"fmt"
	"log/slog"

	"github.com/reliant-labs/forge/pkg/orm"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/credentials/connectionvault"
	"github.com/reliant-labs/reliant/internal/egresslimit"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/credwire"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/mcpserver"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// LightTools is what LightToolService runs a tool with, on the api-server.
type LightTools struct {
	// Executor is the executor agents' tools run through, holding only what a
	// server-placed read needs.
	Executor *toolexec.RemoteExecutor
	// Factory is the executor's tools: which apps are connected is asked of
	// the credential source they authenticate with.
	Factory *tools.ToolsFactory
	// Forge reads Reliant Cloud as the person; nil without a control plane.
	Forge *mcpserver.ForgeReader
}

// LightToolsDeps is where connections and their secrets live, and the control
// plane credentials are delegated from.
type LightToolsDeps struct {
	ConnectionVault connectionvault.Service
	DB              orm.Context
	Connections     *APIConnections
	ControlPlane    *configv1.ControlPlaneConfig
	Network         *configv1.NetworkConfig
	// Integrations holds websearch's Brave key.
	Integrations *configv1.IntegrationsConfig
}

// NewLightTools builds the executor RunLightTool runs its allow-list through:
// the worker's executor type and tools, with the credential rules a run's
// tools follow (credwire), in the process that answers the request. As with
// NewInputOptions, a person is waiting on the read, so it does not go through
// a workflow on the worker.
//
// What it lacks is what a light tool must never do: no write ledger, trigger,
// spawn or secret service is wired into its tools, and no daemon client
// factory, so nothing it runs reaches a person's machine.
//
//forge:root-only api
func NewLightTools(d LightToolsDeps) (*LightTools, error) {
	creds, err := credwire.New(connections.NewResolver(connections.ResolverDeps{Owners: connections.NewOwners(d.DB), Runs: store.NewWorkflowExtStore(d.DB), Store: d.ConnectionVault, Tokens: d.Connections.Tokens}), d.ControlPlane)
	if err != nil {
		return nil, fmt.Errorf("light tools: %w", err)
	}
	if err := checkExecutors(); err != nil {
		return nil, err
	}
	factory := tools.NewToolsFactory(&tools.ToolsOptions{
		IntegrationCredentials: creds,
		AllowPrivateEgress:     AllowPrivateEgress(d.Network),
		BraveSearchAPIKey:      BraveSearchAPIKey(d.Integrations),
	})
	// Reads leave through the api-server's own address, so they are bounded as
	// the worker's are, per replica, at the shared defaults.
	limiter, err := egresslimit.NewInstrumented(egresslimit.Deps{Logger: slog.Default(), Limits: egresslimit.Limits{}})
	if err != nil {
		return nil, fmt.Errorf("light tools: egress limiter: %w", err)
	}
	executor := toolexec.NewRemoteExecutor(nil)
	executor.SetServerExecutor(toolexec.NewLocalToolExecutor(factory))
	executor.SetEgressLimiter(limiter)
	return &LightTools{Executor: executor, Factory: factory, Forge: forgeReader(creds)}, nil
}

// forgeReader reads Reliant Cloud with the reliant_cloud integration's
// delegated credential; nil when this deployment delegates none.
func forgeReader(creds connauth.Service) *mcpserver.ForgeReader {
	broker, ok := creds.Broker(reliantcloud.BrokerID)
	if !ok {
		return nil
	}
	scoped, ok := broker.(connauth.OrgScopedBroker)
	if !ok {
		return nil
	}
	return mcpserver.NewForgeReader(scoped)
}
