// Copyright (c) 2026 Reliant Labs

// Package adcall makes GTM ads' calls to their platforms: the cogny catalog
// integration's actions (internal/integrations/catalog/cogny), run through
// the integration runner with the org's Cogny connection, as the person or
// run owner the GTM actor names. It is gtm.AdCalls. GTM code calls these
// actions directly (design D8): a person's press is the approval, and every
// call is recorded in gtm_ad_actions before it is made.
//
//forge:exclude-contract: an adapter behind gtm.AdCalls; the interface and its contract live in internal/gtm
package adcall

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// Runner runs a catalog action with a credential source:
// *httpaction.Runner, or the write ledger's wrapper of one.
type Runner interface {
	RunAuthenticated(ctx context.Context, m *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec, params map[string]any, src httpaction.CredentialSource, site httpaction.CallSite) (*httpaction.Result, error)
}

// Resolver resolves an action reference; *catalog.Catalog is one.
type Resolver interface {
	Resolve(uses string) (*catalog.Action, error)
}

// Members is the credential source for a person acting in an org outside any
// run: their own connections and the org's (connauth.NewMemberSource).
type Members func(userID, orgID string) httpaction.CredentialSource

// Deps are what Calls needs.
type Deps struct {
	Runner  Runner
	Members Members
	// Catalog resolves the actions; nil is the builtin catalog.
	// forge:optional-dep
	Catalog Resolver
}

// Calls is gtm.AdCalls.
type Calls struct {
	runner  Runner
	members Members
	catalog Resolver
}

var _ gtm.AdCalls = (*Calls)(nil)

// New builds Calls; Runner and Members are required.
func New(d Deps) (*Calls, error) {
	if d.Runner == nil || d.Members == nil {
		return nil, errors.New("adcall: a runner and a credential source are required")
	}
	c := d.Catalog
	if c == nil {
		builtin, err := catalog.Builtin()
		if err != nil {
			return nil, err
		}
		c = builtin
	}
	return &Calls{runner: d.Runner, members: d.Members, catalog: c}, nil
}

// Call implements gtm.AdCalls. Only the cogny integration's actions are
// called; a credential failure (no connection, needs reconnecting, not the
// org's) reached nothing, and wraps gtm.ErrAdCallNotMade.
func (c *Calls) Call(ctx context.Context, actor gtm.Actor, in gtm.AdCallInput) (gtm.AdCallResult, error) {
	action, err := c.catalog.Resolve(in.Action)
	if err != nil {
		return gtm.AdCallResult{}, fmt.Errorf("%w: %s is not a catalog action", gtm.ErrAdCallNotMade, in.Action)
	}
	if action.Manifest.GetId() != gtm.CognyIntegration {
		return gtm.AdCallResult{}, fmt.Errorf("%w: %s is not a Cogny action", gtm.ErrAdCallNotMade, in.Action)
	}
	params := maps.Clone(in.Args)
	if params == nil {
		params = map[string]any{}
	}
	params[httpaction.ConnectionParam] = in.ConnectionID
	res, err := c.runner.RunAuthenticated(ctx, action.Manifest, action.Spec, params, c.members(actor.UserID, actor.OrgID), httpaction.CallSite{})
	if err != nil {
		var ce *httpaction.CredentialError
		if errors.As(err, &ce) {
			return gtm.AdCallResult{}, fmt.Errorf("%w: %s", gtm.ErrAdCallNotMade, ce.Message)
		}
		return gtm.AdCallResult{}, err
	}
	if res == nil {
		return gtm.AdCallResult{}, errors.New("adcall: no result")
	}
	// A retryable error but a rate limit (which says the call was not
	// served) may have reached the platform: a 5xx, a timeout, a dropped
	// connection.
	out := gtm.AdCallResult{IsError: res.IsError, Uncertain: res.IsError && res.Retryable && res.StatusCode != http.StatusTooManyRequests, Text: res.Content}
	if res.Data != nil {
		out.Data = res.Data
	}
	if res.InputRequired != nil {
		// A vendor asking for input mid-call: nobody can answer it from a
		// press, and the call did not complete.
		out.IsError = true
		if out.Text == "" {
			out.Text = "Cogny asked for input Reliant cannot give from a press; nothing was done"
		}
	}
	return out, nil
}
