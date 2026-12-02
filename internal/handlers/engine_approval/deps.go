// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them.
package engine_approval

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// Approvals is reliant.v1's ApprovalService (internal/handlers/approval's
// *Service): THE shared seam. An end user's decision takes the same
// resolution an in-app decision does (the same transaction, chat update,
// denial message and workflow signal), so the run resumes exactly as it does
// for a person's decision.
type Approvals interface {
	// DecideAsEndUser records the bound end user's decision; it returns
	// when it was decided, and whether it was a replay of the same decision.
	DecideAsEndUser(ctx context.Context, approvalID string, approve bool, comment, idempotencyKey string) (time.Time, bool, error)
}

// Questions is reliant.v1's QuestionService (internal/handlers/question's
// *Service): the same seam for answers.
type Questions interface {
	// AnswerAsEndUser records the bound end user's answer (a JSON
	// document); it returns when it was answered, and whether it was a
	// replay of the same answer.
	AnswerAsEndUser(ctx context.Context, questionID, response string) (time.Time, bool, error)
}

// Pending lists what Engine runs wait on. store.EngineRunExtStore satisfies
// it.
type Pending interface {
	ListEnginePending(ctx context.Context, f store.EnginePendingFilters) ([]store.EnginePendingItem, bool, error)
}

// EngineGate refuses an org without Reliant Engine (*app.EngineGate).
type EngineGate interface {
	RequireEngine(ctx context.Context, orgID string) error
}

// OrgResolver names the org a request acts in: a machine credential's own
// org, else the caller's default (orgs.Resolver.ActingOrg).
type OrgResolver interface {
	ActingOrg(ctx context.Context, userID, requested string) (string, error)
}
