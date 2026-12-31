// Package connauth adapts the connections resolver, and any delegated
// authority, to the credential source the declarative HTTP runtime consumes.
// httpaction never imports connections, and a credential reaches a request
// only through Apply.
//
// Resolution for one call, first hit wins (INTEGRATIONS.md §4.3):
//
//  1. the connection the call names explicitly (an org's App installation,
//     or the App's bot itself, when a delegated broker owns the id);
//  2. the run owner's default saved connection for the integration;
//  3. the integration's `delegated` broker, when its manifest declares one and
//     this process registered it (GitHub through the control plane).
//
// The owner is always read from the run record, never from the request. A
// poll, which has no run, resolves by trigger id and reads the owner and the
// connection from the trigger record instead (ForTrigger).
//
//forge:not-a-component: built by internal/integrations/credwire, which the worker root's providers call — never a node of the composition graph
package connauth

import (
	"context"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// Service is the credential source integration calls authenticate with. It
// satisfies httpaction.CredentialSource, and triggers.PollCredentials through
// ForTrigger.
type Service interface {
	// Credential resolves the connection for the run's owner. The integration
	// id must match the connection's, and a daemon-placed call is refused.
	Credential(ctx context.Context, req httpaction.CredentialRequest) (httpaction.Credential, error)

	// UsableIntegrations reports which of the integrations a call from this
	// run could find a credential for now, walking Credential's order for a
	// call that names no connection: the owner's default saved connection,
	// else — only when there is none at all — the integration's delegated
	// authority. integrations maps each id to its connection spec, which says
	// whether a delegated broker backs it.
	//
	// It is what decides whether an integration's tools are offered to the
	// run, so it must agree with what a call will meet:
	//
	//   - A saved connection is checked without reading its secret or
	//     recording a use (connections.Resolver.Usable). One that needs
	//     re-auth is not usable, and does NOT fall back to the broker, as
	//     Credential does not.
	//   - A delegated authority is asked for the owner's credential, which is
	//     then dropped: "has one" and "would hand one out" are the same
	//     question there (for GitHub, control-plane says not connected, or
	//     answers). A failure to ask is not usable: an absent tool is better
	//     than one that fails.
	//
	// The owner is read from the run record, never supplied. An owner that
	// cannot be read (an unknown run, a run with none) makes nothing usable,
	// and is returned as the error for the caller to log.
	UsableIntegrations(ctx context.Context, runID string, integrations map[string]*reliantv1.ConnectionSpec) (map[string]bool, error)

	// IntegrationAccess is UsableIntegrations with the reason an integration
	// is not usable, for a caller that has to tell a person. One it could not
	// judge is httpaction.AccessUnknown, never "not connected".
	IntegrationAccess(ctx context.Context, runID string, integrations map[string]*reliantv1.ConnectionSpec) (map[string]httpaction.Access, error)

	// IntegrationAccessBy is IntegrationAccess before any run exists: what a
	// run userID owned in orgID ("" for none) could find a credential for now.
	// The caller has verified that userID may start one there.
	IntegrationAccessBy(ctx context.Context, userID, orgID string, integrations map[string]*reliantv1.ConnectionSpec) (map[string]httpaction.Access, error)

	// UsableConnections reports, for each integration an agent node names a
	// connection for (its `connections` argument: integration id to connection
	// id), whether a call from this run could authenticate with THAT
	// connection now. It walks Credential's order for a call that names a
	// connection, and nothing else: the org's own identity a delegated broker
	// owns (the run must be in an org its owner is a live member of), the
	// App's bot a delegated broker can name (BotConnectionBroker: usable
	// whenever this process registered that broker; whether the run acts as
	// the bot, and the mint, are judged per call, as asking here would mint a
	// token every turn), else the owner's own saved connection or one of the
	// run's org's (connections.Resolver.Usable). It never asks after the owner's default
	// connection or the integration's delegated authority: a named
	// connection that is missing, of another org, or needs re-auth leaves the
	// integration unusable, exactly as the call would fail.
	//
	// It records no use and decrypts nothing. An owner that cannot be read
	// makes nothing usable, and is returned as the error for the caller to log.
	UsableConnections(ctx context.Context, runID string, named map[string]string) (map[string]bool, error)

	// ForTrigger resolves the credential a polled trigger authenticates with.
	// It takes the trigger id and nothing else: the owner, the connection and
	// the integration are read from the trigger row
	// (connections.Resolver.ForTrigger), so a poller cannot be pointed at
	// another user's account by anything it is handed. A poll is always
	// server-placed.
	//
	// There is no delegated fall-back: a polled trigger listens through the
	// one connection its owner picked, and a missing one stays missing.
	ForTrigger(ctx context.Context, triggerID string) (httpaction.Credential, error)

	// Broker returns the delegated broker this source falls back on under id,
	// so a caller can judge an integration usable by the brokers this process
	// actually registered.
	Broker(id string) (DelegatedBroker, bool)

	// ForUser is the credential source for userID's own calls outside any
	// run: a picker listing the values of a typed input. The owner is the
	// authenticated caller, passed by the server and never by a request
	// body; everything else is Credential's order (the connection named, else
	// the user's default, else the delegated authority) with the same
	// strictness: the connection must be the user's own and the integration's,
	// and a daemon-placed action is refused.
	//
	// It is for reads. A call that mutates is refused, and an acting identity
	// is not honoured: a read keeps the user's own access.
	ForUser(userID string) httpaction.CredentialSource

	// AdmitIntegration applies the run's org's integrations policy to a use
	// of integrationID (control-plane docs/design/org-policies.md §4.3),
	// before any credential is chosen: httpaction's runner calls it for every
	// catalog action (httpaction.IntegrationGate), whatever authenticates it.
	// It returns the typed refusal (failed_precondition, reason
	// integration_not_allowed) or nil, and a context marking the use judged,
	// so the credential resolution below it does not count it twice. A
	// process with no resolver, or a call with no run, is not judged.
	AdmitIntegration(ctx context.Context, runID, integrationID string) (context.Context, error)

	// RunOrgOf is the org runID belongs to (its recorded org, else its
	// chat's): "" for a run of no org, or in a process whose resolver cannot
	// tell. It names the org an integration call's span is attributed to
	// (httpaction.RunOrgSource) and decides nothing.
	RunOrgOf(ctx context.Context, runID string) (string, error)

	// ActivationRepositoryOf is the repository ("owner/name") the activation
	// that launched runID's chat is bound to: the repository its GitHub event
	// fired for, else its own `repository` input
	// (connections.Resolver.ActivationRepositoryOf). "" for a run no
	// activation launched, an activation that names none, or a process whose
	// resolver cannot tell. A server-side repository content write is held
	// to it (httpaction.ActivationRepositorySource; owner decision c669496f,
	// 2026-12-15).
	ActivationRepositoryOf(ctx context.Context, runID string) (string, error)
}

// Resolver resolves saved connections. *connections.Resolver satisfies it.
type Resolver interface {
	ForCall(ctx context.Context, call connections.CallSite, ref connections.Ref) (*connections.Resolved, error)
	ForTrigger(ctx context.Context, site connections.TriggerSite) (*connections.Resolved, error)
	ForUser(ctx context.Context, userID string, ref connections.Ref) (*connections.Resolved, error)
	OwnerOf(ctx context.Context, runID string) (string, error)
	Usable(ctx context.Context, call connections.CallSite, refs []connections.Ref) (map[connections.Ref]error, error)
	UsableBy(ctx context.Context, userID, orgID string, ref connections.Ref) error
}

// ActingBroker is a DelegatedBroker that can also speak as an identity other
// than the owner: the GitHub App's bot, for an automation whose activation
// chose it. Optional, so a broker that has no second identity (every other
// integration's) stays a plain DelegatedBroker.
//
// The request is the call itself, because what a non-owner credential may do
// depends on what the call touches: an installation token is scoped to one
// repository, which only the call's params name.
type ActingBroker interface {
	DelegatedBroker
	// ActingCredential returns the credential for req.ActingIdentity, on
	// behalf of ownerUserID. Errors are *httpaction.CredentialError, and every
	// one is final: a caller never answers a failure, including a deployment
	// that cannot provide the identity at all, with the owner's credential.
	ActingCredential(ctx context.Context, ownerUserID string, req httpaction.CredentialRequest) (httpaction.Credential, error)
}

// BotConnectionBroker is an ActingBroker whose bot a call can also NAME as its
// connection ("controlplane:github-app" for GitHub): an agent node's
// `connections: {github: controlplane:github-app}`. Optional. A named bot
// speaks for reads as well as writes, so a reviewer agent reads the
// repositories its automation is bound to as the bot rather than with its
// owner's own access, and only in a run whose activation acts as the bot
// (req.ActingIdentity is httpaction.IdentityApp): naming it is never how a
// run comes to act as the bot. Every failure is final, as ActingCredential's:
// a call that named the bot is never made as the owner.
type BotConnectionBroker interface {
	ActingBroker
	// OwnsBotConnectionID reports whether id names this broker's bot.
	OwnsBotConnectionID(id string) bool
}

// OrgActingBroker is an ActingBroker that can also speak as an ORG's own
// identity: the GitHub App installation an org linked
// (control-plane docs/design/org-sharing.md §7.1), which a call names by a
// connection id the broker owns ("controlplane:github-app:<installation>").
// Optional. Naming it is the explicit choice (D10): a call that names no
// connection never reaches it.
type OrgActingBroker interface {
	ActingBroker
	// OwnsConnectionID reports whether id names one of this broker's org
	// identities.
	OwnsConnectionID(id string) bool
	// OrgActingCredential returns the credential req.ConnectionID names, for
	// a run of orgID owned by ownerUserID, who the caller has established is
	// a live member of orgID. Errors are *httpaction.CredentialError and
	// final, as ActingCredential's.
	OrgActingCredential(ctx context.Context, ownerUserID, orgID string, req httpaction.CredentialRequest) (httpaction.Credential, error)
}

// DelegatedBroker turns a run owner into a credential obtained from an
// external authority at call time. ownerUserID is reliant's user id for the
// run's owner (the IdP subject). The returned credential must pin itself to
// the hosts the authority's token is for: the runtime pins a credential to
// the host a call started at, and the broker decides where it may start.
type DelegatedBroker interface {
	Credential(ctx context.Context, ownerUserID string) (httpaction.Credential, error)
}

// OrgScopedBroker is a DelegatedBroker whose authority is per organization:
// a control-plane access token is minted in one org, so the run owner's
// credential depends on which org the run belongs to. A run's delegated call
// asks OrgCredential with the run's org (RunOrgOf; "" for a run of no org,
// which the broker reads as the owner's default org); Credential, asked where
// there is no run (a picker), is the owner's default org. Optional.
type OrgScopedBroker interface {
	DelegatedBroker
	// OrgCredential returns ownerUserID's credential in orgID ("" is their
	// default org). The authority checks the membership: an owner who is not
	// a live member of orgID, or holds nothing the broker asks for there, is
	// refused. Errors are *httpaction.CredentialError.
	OrgCredential(ctx context.Context, ownerUserID, orgID string) (httpaction.Credential, error)
}

// CallScopedBroker is an OrgScopedBroker whose credential depends on what the
// call needs, so no call is sent with authority only another one takes. A call
// of an action asks CallCredential with the action's required_scopes;
// Credential and OrgCredential, asked where there is no action, answer the
// broker's ordinary credential. Optional.
type CallScopedBroker interface {
	OrgScopedBroker
	// CallCredential returns ownerUserID's credential in orgID ("" is their
	// default org) for a call needing required. Errors are
	// *httpaction.CredentialError.
	CallCredential(ctx context.Context, ownerUserID, orgID string, required []string) (httpaction.Credential, error)
}

// PreferredBroker is a DelegatedBroker asked BEFORE the owner's saved
// connections when a call names none and the broker serves it
// (manifest.DelegatedServes: a scoped delegated method serves only the
// actions whose required scopes it grants). For those calls the authority's
// credential is the right one, while a saved connection may be narrower
// (Reliant Cloud's, saved for the vulnerability trigger with vuln:read
// alone). A call that names a connection still gets exactly that connection,
// a trigger still polls through its own, and a call the broker does not serve
// resolves as though there were no broker. Optional: a plain DelegatedBroker
// stands in only when the owner has no saved connection.
type PreferredBroker interface {
	DelegatedBroker
	// PreferredOverSavedConnections reports whether the broker is asked first.
	PreferredOverSavedConnections() bool
}

// Deps are the credential source's collaborators.
type Deps struct {
	// Resolver resolves saved connections. nil yields a source that answers
	// every request with a FailedPrecondition, so a process without
	// connections refuses rather than silently running unauthenticated.
	Resolver Resolver
	// Broker looks up the delegated authority registered under an id, the
	// one a manifest's `delegated: { broker: <id> }` names: a Brokers
	// registry's Get. nil has none to fall back on.
	Broker func(id string) (DelegatedBroker, bool)
}
