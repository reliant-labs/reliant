// yours: scaffolded once, never touched again — forge will not overwrite this file
// Service implementation; canonical pattern in `forge skill load service-layer`.

// Package approvalwrite raises and resolves approval cards and announces the
// chat activity each one changes: a pending card turns a chat AWAITING_INPUT,
// and its resolution turns it back.
package approvalwrite

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/pkg/config"
)

// Deps holds dependencies for the approvalwrite package.
//
// Every field you add must be an INTERFACE, not a concrete type — a
// dep interface declared in deps.go, or another internal package's
// Service. `Store *db.PostgresRepository` compiles and then forces
// every test of this package to open a real database;
// `Store Store` takes the mock forge already generated. This is
// lint-enforced (forgeconv-deps-are-interfaces). Logger and Config are
// the carve-outs: one shared singleton each, supplied by the
// composition, not worth an interface.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config

	// Approvals holds the approval rows (store.ApprovalExtStore).
	Approvals Approvals
	// Activity announces a chat's activity after a card changes it
	// (*db.Repo).
	Activity Activity
}

// ─── The contract ───────────────────────────────────────────────────
//
// The forge:contract marker on `service` below makes its exported
// methods the approvalwrite package boundary. `forge generate` derives
// `type Service interface` from them into contract_gen.go (forge-owned:
// never edit it), and mock_gen.go and middleware_gen.go from that — so a
// method is declared exactly once, here, on *service.
//
//   - Every exported method declared on service IS a Service method; keep
//     helpers unexported. Exported types, functions (non-methods),
//     constants, and variables are unrestricted.
//   - Give each method a doc comment: it is copied onto the interface
//     method in contract_gen.go, which is what callers read.
//   - Re-run `forge generate` after adding, removing or re-signing a
//     method. Until it runs, callers holding a Service cannot see a new
//     method, and a removed one fails contract_gen.go's
//     `var _ Service = (*service)(nil)` check.
//
// A method looks like this:
//
//	// Get returns the thing stored under id.
//	func (s *service) Get(ctx context.Context, id string) (Thing, error) {
//		return s.deps.Store.Get(ctx, id)
//	}

//forge:contract
type service struct {
	deps Deps
}

// New creates a new approvalwrite service instance.
// Returns the Service interface — callers interact only through the contract.
//
// The two-result `(Service, error)` shape lets New surface dep-validation
// or one-time-init failures (missing required deps, bad config, etc.).
// Scaffolds ship with a no-error path; polish the body when you grow
// dep validation or eager initialization.
//
// forge:constructor
//
// The marker above opts this package into the generated observability
// decorator (span / metrics / structured logging / panic-recovery on every
// Service method, routed through the owned observe_chain.go seam). Replace it
// with a forge:no-observe marker line to opt the package out; the same marker
// in a single method's doc comment skips just that method.
func New(deps Deps) (Service, error) {
	if deps.Approvals == nil || deps.Activity == nil {
		return nil, errors.New("approvalwrite: Deps.Approvals and Activity are required")
	}
	return &service{deps: deps}, nil
}

// Repo is a database handle. *db.Repo
// satisfies it.
type Repo interface {
	ORM() *orm.Client
}

// NewFromRepo is the writer over repo's approvals, announcing through
// activity (db.ChatActivity(repo) for a *db.Repo).
func NewFromRepo(repo Repo, activity Activity) Service {
	return NewServiceWithForgeMiddleware(&service{deps: Deps{
		Approvals: store.NewApprovalExtStore(repo.ORM()),
		Activity:  activity,
	}})
}

// CreateApproval records an approval (once per entity: a second card for the
// same entity is a no-op) and announces its chat's activity, which may move
// from RUNNING to AWAITING_INPUT.
func (s *service) CreateApproval(ctx context.Context, approval *core.Approval) error {
	if err := s.deps.Approvals.CreateApprovalIfAbsent(ctx, approval); err != nil {
		return err
	}
	return s.deps.Activity.EmitChatActivityIfChanged(ctx, approval.ChatID)
}

// GetApproval reads an approval through the writer's own database handle, so
// inside a transaction on ctx it joins that transaction: the pending check a
// decision makes before DecideApproval is serialized with the write,
// whatever pool the caller's other readers use.
func (s *service) GetApproval(ctx context.Context, id string) (*core.Approval, error) {
	return s.deps.Approvals.GetApproval(ctx, id)
}

// UpdateApprovalStatus sets an approval's status, with its denial reason,
// action taken and metadata, stamps when it was resolved (cleared again for
// PENDING), and announces its chat's activity, which may move from
// AWAITING_INPUT back to RUNNING.
func (s *service) UpdateApprovalStatus(ctx context.Context, id string, status int32, denialReason *string, actionTaken *string, metadata *string) error {
	var resolvedAt *time.Time
	if status != int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING) {
		now := time.Now()
		resolvedAt = &now
	}
	if err := s.deps.Approvals.UpdateApprovalStatus(ctx, id, status, denialReason, actionTaken, metadata, resolvedAt); err != nil {
		return err
	}
	approval, err := s.deps.Approvals.GetApproval(ctx, id)
	if err != nil {
		return err
	}
	return s.deps.Activity.EmitChatActivityIfChanged(ctx, approval.ChatID)
}

// DecideApproval resolves an approval as UpdateApprovalStatus does, stamped
// resolved now, and records decidedBy, the person who approved or denied it
// (approvals.decided_by; empty leaves it NULL, read as the chat's owner). It
// announces its chat's activity, which may move from AWAITING_INPUT back to
// RUNNING.
func (s *service) DecideApproval(ctx context.Context, id string, status int32, denialReason *string, actionTaken *string, metadata *string, decidedBy string) error {
	now := time.Now()
	if err := s.deps.Approvals.DecideApproval(ctx, id, status, denialReason, actionTaken, metadata, &now, decidedBy); err != nil {
		return err
	}
	approval, err := s.deps.Approvals.GetApproval(ctx, id)
	if err != nil {
		return err
	}
	return s.deps.Activity.EmitChatActivityIfChanged(ctx, approval.ChatID)
}
