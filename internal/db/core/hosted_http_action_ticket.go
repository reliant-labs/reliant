package core

import "time"

// HostedHTTPActionTicket is reference-only authority for one fixed Action
// activity. WorkflowID is the runtime execution ID, NOT a definition ID or a
// claim that an immutable workflow snapshot was approved.
type HostedHTTPActionTicket struct {
	ID            string     `bun:"id"`
	WorkflowID    string     `bun:"workflow_id"`
	TemporalRunID string     `bun:"temporal_run_id"`
	ActivityID    string     `bun:"activity_id"`
	OwnerUserID   string     `bun:"owner_user_id"`
	ProjectID     string     `bun:"project_id"`
	WorkflowName  string     `bun:"workflow_name"`
	NodeID        string     `bun:"node_id"`
	GrantID       string     `bun:"grant_id"`
	RequestSHA256 string     `bun:"request_sha256"`
	CreatedAt     time.Time  `bun:"created_at"`
	ExpiresAt     time.Time  `bun:"expires_at"`
	RedeemedAt    *time.Time `bun:"redeemed_at"`
}

// RunDefinitionProvenance is what a run's root load recorded about the
// definition it resolved, as far as a secret's use depends on it.
type RunDefinitionProvenance struct {
	// Recorded is false when the run (or its root) recorded no source at all.
	Recorded bool
	// Ref and Source are the root ref the run started with and where it
	// resolved ("builtin", "project" or "user").
	Ref    string
	Source string
	// ShadowKnown is false for a source recorded before shadowing was
	// recorded: Shadowed is then unknown, not empty.
	ShadowKnown bool
	// Shadowed names the same-named definition the resolution passed over,
	// "" when there was none.
	Shadowed string
	// ShadowedChildren is true once a definition the run loaded after its
	// root (a ref child, a loop body, a router target) was a project file
	// standing in for a same-named account workflow. It can be true while
	// Recorded is false.
	ShadowedChildren bool
	// Path is the project workflow's file relative to the project root (a
	// project root only).
	Path string
	// ClosureDigest is the digest of the root and every workflow it runs,
	// "" when the run recorded none.
	ClosureDigest string
	// DraftID is the id of the account workflow whose bytes the root
	// parsed (an account root only): the owner's saved workflow of the
	// root's slug, when its definition still hashes to what the root
	// recorded. "" when it cannot be pinned to those bytes (edited or
	// replaced since).
	DraftID string
}
