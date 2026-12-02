// Copyright (c) 2026 Reliant Labs

// Package crmactions runs a GTM CRM connector's setup actions: catalog
// integration actions (internal/integrations/catalog, e.g. attio's
// status.list), named by the connector's setup block, for one run.
//
// The credential is the run owner's own saved connection for the action's
// integration, resolved by connauth from the run record (the run path the
// Gmail send uses): the key is in the connection vault, never in GTM's
// tables, the repository or an agent's context, and a call is held to the
// integration's hosts (a curated manifest with a fixed base URL). Writes go
// through the write ledger's runner, so they are recorded as the run's.
//
// forge:outbound-io
//
// Runner is the package's contract (//forge:contract, the derived Service,
// gtm.CRMActions): internal/app's worker GTM provider builds it by hand as
// gtm.Deps.CRMActions.
//
//forge:provided
package crmactions

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
)

// Deps are the runner's collaborators.
type Deps struct {
	// Runner runs the action: the write ledger's decorator of an
	// *httpaction.Runner. Required.
	Runner writeledger.Runner
	// Credentials resolves the run owner's connection: connauth's Service.
	// Required.
	Credentials httpaction.CredentialSource
	// Runs reads whose run an action is for, from the run record: the same
	// read the credential source resolves the owner with.
	// *connections.Resolver satisfies it. Required: an action is refused
	// unless the run is the acting user's, in the acting org.
	Runs RunRecords
	// Catalog resolves an action by its uses reference; nil is the builtin
	// catalog.
	// forge:optional-dep
	Catalog ActionCatalog
}

// ActionCatalog resolves a catalog action. *catalog.Catalog satisfies it.
type ActionCatalog interface {
	Resolve(uses string) (*catalog.Action, error)
}

// RunRecords reads a run's owner and org from its record.
type RunRecords interface {
	// OwnerOf is the user the run acts for.
	OwnerOf(ctx context.Context, runID string) (string, error)
	// RunOrgOf is the org the run belongs to; "" for none.
	RunOrgOf(ctx context.Context, runID string) (string, error)
}

// Runner implements gtm.CRMActions.
//
//forge:contract
type Runner struct {
	runner  writeledger.Runner
	creds   httpaction.CredentialSource
	runs    RunRecords
	catalog ActionCatalog
}

var _ gtm.CRMActions = (*Runner)(nil)

// New builds the runner; a missing runner, credential source or run
// records is an error.
//
//forge:constructor
func New(deps Deps) (Service, error) {
	if deps.Runner == nil || deps.Credentials == nil || deps.Runs == nil {
		return nil, errors.New("crmactions: a runner, a credential source and run records are required")
	}
	c := deps.Catalog
	if c == nil {
		builtin, err := catalog.Builtin()
		if err != nil {
			return nil, fmt.Errorf("crmactions: load the integrations catalog: %w", err)
		}
		c = builtin
	}
	return &Runner{runner: deps.Runner, creds: deps.Credentials, runs: deps.Runs, catalog: c}, nil
}

// RunAction implements gtm.CRMActions: one catalog action, server-placed,
// in a run that is actor's, authenticated by the run owner's connection.
func (r *Runner) RunAction(ctx context.Context, actor gtm.Actor, run gtm.EmailRun, uses string, params map[string]any) (map[string]any, error) {
	if strings.TrimSpace(run.RunID) == "" {
		return nil, svcerr.InvalidArgument("a CRM setup action runs in a run, and none was named")
	}
	if err := r.checkRunOwner(ctx, actor.UserID, actor.OrgID, run.RunID); err != nil {
		return nil, err
	}
	action, err := r.catalog.Resolve(uses)
	if err != nil {
		return nil, svcerr.WithCause(svcerr.InvalidArgument("the CRM connector names an action the catalog does not have: "+uses), err)
	}
	if action.Spec.GetPlacement() != "" && action.Spec.GetPlacement() != "server" {
		return nil, svcerr.InvalidArgument("a CRM setup action is server-placed: " + uses)
	}
	res, err := r.runner.RunAuthenticated(ctx, action.Manifest, action.Spec, params, r.creds, httpaction.CallSite{
		RunID: run.RunID, NodeID: run.NodeID, ToolCallID: run.ToolCallID,
	})
	if err != nil {
		var ce *httpaction.CredentialError
		if errors.As(err, &ce) {
			switch ce.Code {
			case httpaction.CodeFailedPrecondition, httpaction.CodeNeedsReauth, httpaction.CodeNotFound, httpaction.CodeInvalidArgument:
				return nil, svcerr.WithCause(gtm.ErrCRMNotConnected, err)
			}
			return nil, svcerr.WithCause(svcerr.Unavailable("could not resolve the CRM connection: "+ce.Message), err)
		}
		return nil, svcerr.WithCause(svcerr.Unavailable("the CRM call failed"), err)
	}
	if res.IsError {
		// The manifest's error rules word the provider's refusal; the
		// runner has scrubbed the credential out of it.
		return nil, &gtm.CRMRefusalError{Detail: fmt.Sprintf("%s: %s", uses, res.Content)}
	}
	return res.Data, nil
}

// checkRunOwner refuses a run that is not userID's in orgID, read from the
// run record. The credential source resolves the connection for that same
// owner, so a run that is the actor's calls only with the actor's key.
func (r *Runner) checkRunOwner(ctx context.Context, userID, orgID, runID string) error {
	if userID == "" || orgID == "" {
		return gtm.ErrCRMNotRunOwner
	}
	owner, err := r.runs.OwnerOf(ctx, runID)
	if err != nil {
		return svcerr.WithCause(svcerr.Unavailable("could not read the run this CRM action would run in"), err)
	}
	org, err := r.runs.RunOrgOf(ctx, runID)
	if err != nil {
		return svcerr.WithCause(svcerr.Unavailable("could not read the run this CRM action would run in"), err)
	}
	if owner != userID || org != orgID {
		return svcerr.WithCause(gtm.ErrCRMNotRunOwner, fmt.Errorf("run %s is user %q's in org %q, not user %q's in org %q", runID, owner, org, userID, orgID))
	}
	return nil
}
