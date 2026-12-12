// Copyright (c) 2025 Reliant Labs

// The secretexec Resolver is built by internal/app's NewSecretExecResolver
// (providers_secret_exec.go) from the worker's hosted-actions config, and the
// redeem route by internal/app's NewHTTPRoutes; a self-hosted worker has none.
// It is deliberately not observed: a resolve's input and output (ticket
// ids, sealed values) must never reach a span, a log or a metric.
//
// forge:no-observe
//
//forge:provided
package secretexec

import (
	"context"
	"net/http"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Store persists ticket authority derived from the approval's own row and
// atomically redeems an exact match. A false insertion or a nil redemption is
// a denial. internal/store's SecretExecTicketExtStore implements it.
type Store interface {
	CreateSecretExecTicket(ctx context.Context, t core.SecretExecTicket) (bool, error)
	SecretExecTicketIssued(ctx context.Context, approvalID string) (bool, error)
	RedeemSecretExecTicket(ctx context.Context, id, refsSHA256, argvSHA256 string) (*core.SecretExecTicket, error)
}

// TicketInput is what the run_with_secrets tool knows after approval: the
// approval and where it was raised, the machine and its fresh exec key, and
// the digests the person approved.
type TicketInput struct {
	ApprovalID, ChatID, ThreadID, OwnerUserID, DaemonID string
	Refs                                                []SecretRef
	ArgvSHA256, ScriptSHA256, RecipientPublicKey        string
}

// ResolvedVar is one secret as the control plane resolved it: the version
// and protection it read, and the value sealed to the exec's key.
type ResolvedVar struct {
	Ref           SecretRef
	EnvironmentID string
	Version       int64
	Protected     bool
	Sealed        string
}

// Resolution is the control plane's answer for one exec. ExecID is the
// control plane's audit id for this use (secret_exec_uses.exec_id), for the
// result line; it is NOT the daemon's exec id, which keys the private key and
// goes in SealedSecretEnv.ExecID. Values are one per distinct ref, in
// canonical order (environment, then name).
type Resolution struct {
	ExecID string
	Values []ResolvedVar
}

// Resolver resolves the secrets of one approved exec. Every error's text is
// safe to show the agent; a *RefusedError is a refusal (the person can act on
// it), anything else an outage.
//
//forge:service
type Resolver interface {
	// Resolve mints the one-use ticket (TTL 60s, UNIQUE approval_id: a second
	// call for one approval is refused "this approval was already used;
	// approve again") and calls control-plane /internal/secrets/resolve-exec.
	// It never retries after the request is sent (one approval = one run).
	Resolve(ctx context.Context, in TicketInput) (Resolution, error)
}

// Deps configures the ticket store and the private controller hop, the same
// hop and trust as internal/hosteduse.
type Deps struct {
	Store Store
	// Worker is the worker's config: hosted_actions_url is the private
	// controller's endpoint and hosted_actions_ca_file, when set, its
	// dedicated PEM trust bundle, re-read on each new TLS connection.
	Worker *configv1.WorkerConfig
	// Sign mints the internal-service JWT the controller authenticates.
	Sign func() (string, error)
	// HTTPClient is optional (tests); it is copied and redirects disabled.
	// forge:optional-dep
	HTTPClient *http.Client
}
