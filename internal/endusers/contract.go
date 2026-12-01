// Copyright (c) 2026 Reliant Labs

// Package endusers owns Reliant Engine's END USERS
// (dev-docs/design/reliant-engine.md §4.2, D3): a customer's own users, kept
// under the customer's org (engine_end_users) and keyed by the customer's own
// id for them (external_id). It is the one place an end user is created,
// read, listed or deleted, and every operation is scoped by org: an end user
// of another org is svcerr.NotFound, exactly like one that does not exist.
//
// ── FOR ENGINE StartRun (stream 1) ────────────────────────────────────
//
// A run started "for" an end user names it by the customer's id. Resolve it,
// in the app key's org (the caller's Principal.OrgID), and stamp the id it
// returns on the chat the launcher creates; never an id the request named:
//
//	eu, err := s.deps.EndUsers.Resolve(ctx, principal.OrgID, req.Msg.GetEndUser())
//	if err != nil {
//		return nil, svcerr.Wrap(err) // InvalidArgument for a bad external id
//	}
//	spec.EndUserID = &eu.ID // launch.Spec: the chat's end_user_id
//
// Resolve creates the end user on first use, race-safely. The chat row then
// carries end_user_id, and every run inserted into that chat inherits it
// (workflows_inherit_chat_org), so nothing else is stamped by hand. An
// end-user session token reaches that chat and its runs, and nothing else
// (internal/authz, END USERS).
//
// Who may manage end users (the app key only) is the caller's to decide:
// reliant.engine.v1 EngineEndUserService (internal/handlers/engine_end_user).
package endusers

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Service manages one org's end users at a time. Every method takes the org
// the caller acts in and never reaches another's.
//
// forge:contract
type Service interface {
	// Resolve is orgID's end user with externalID, created (with no display
	// name or metadata) when it has none yet. Concurrent first uses resolve
	// to the one row. A blank or over-long external id is InvalidArgument.
	Resolve(ctx context.Context, orgID, externalID string) (*core.EndUser, error)
	// Upsert creates orgID's end user in.ExternalID, or replaces its display
	// name and metadata with in's, and reports whether it created it. An
	// unchanged end user is left exactly as it was.
	Upsert(ctx context.Context, orgID string, in Upsert) (*core.EndUser, bool, error)
	// Get is orgID's end user id: NotFound for one of another org.
	Get(ctx context.Context, orgID, id string) (*core.EndUser, error)
	// GetByExternalID is orgID's end user with externalID, or NotFound.
	GetByExternalID(ctx context.Context, orgID, externalID string) (*core.EndUser, error)
	// List is a page of orgID's end users, by external id, and the token of
	// the next page ("" on the last).
	List(ctx context.Context, orgID string, pageSize int, pageToken string) ([]*core.EndUser, string, error)
	// Delete deletes orgID's end user id and reports whether there was one.
	// Its chats and runs stay, unattributed (ON DELETE SET NULL). Revoking
	// its session tokens and destroying its sealed data are the caller's,
	// first (EngineEndUserService.DeleteEndUser).
	Delete(ctx context.Context, orgID, id string) (bool, error)
}

// Upsert is what UpsertEndUser writes.
type Upsert struct {
	ExternalID  string
	DisplayName *string
	Metadata    map[string]string
}

// Store is the SQL behind the Service. store.EngineEndUserExtStore
// satisfies it.
type Store interface {
	InsertEngineEndUserIfAbsent(ctx context.Context, u *core.EndUser) (bool, error)
	UpsertEngineEndUser(ctx context.Context, u *core.EndUser) (*core.EndUser, bool, error)
	GetEngineEndUserInOrg(ctx context.Context, orgID, id string) (*core.EndUser, error)
	GetEngineEndUserByExternalID(ctx context.Context, orgID, externalID string) (*core.EndUser, error)
	ListEngineEndUsersPage(ctx context.Context, orgID, afterExternalID string, limit int) ([]*core.EndUser, error)
	DeleteEngineEndUserInOrg(ctx context.Context, orgID, id string) (bool, error)
}

// Deps are the Service's collaborators.
type Deps struct {
	// Store holds engine_end_users. Without it operations fail closed with
	// Unavailable, allowing an unwired test instance to be constructed safely.
	// forge:optional-dep
	Store Store
	// NewID mints a new end user's id; nil is a random UUID.
	// forge:optional-dep
	NewID func() string
}
