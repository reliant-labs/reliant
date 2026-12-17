// Copyright (c) 2026 Reliant Labs
package memory_test

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/tdd"

	"github.com/reliant-labs/reliant/internal/memory"
)

// Each method's error mapping on a server with no database, and on a request
// it must refuse before reading anything.
func TestContract(t *testing.T) {
	t.Parallel()
	var svc memory.Service
	ctx := context.Background()
	date := memory.Date{Year: 2026, Month: 12, Day: 14}
	cases := []tdd.ContractCase{
		{Name: "ScopeFor without a database", WantErr: memory.ErrUnavailable,
			Call: func() (any, error) { return svc.ScopeFor(ctx, memory.ScopeRequest{ActorUserID: "ada"}) }},
		{Name: "Recall without a database", WantErr: memory.ErrUnavailable,
			Call: func() (any, error) { return svc.Recall(ctx, memory.RecallRequest{ActorUserID: "ada"}) }},
		{Name: "Remember without a database", WantErr: memory.ErrUnavailable,
			Call: func() (any, error) { return svc.Remember(ctx, memory.RememberRequest{ActorUserID: "ada"}) }},
		{Name: "Revise without a database", WantErr: memory.ErrUnavailable,
			Call: func() (any, error) { return svc.Revise(ctx, memory.ReviseRequest{ActorUserID: "ada", ID: "m"}) }},
		{Name: "ListMemories without a database", WantErr: memory.ErrUnavailable,
			Call: func() (any, error) { return svc.ListMemories(ctx, memory.ListRequest{ActorUserID: "ada"}) }},
		{Name: "ListReviewCandidates without a database", WantErr: memory.ErrUnavailable,
			Call: func() (any, error) {
				return svc.ListReviewCandidates(ctx, memory.ReviewRequest{ActorUserID: "ada", LocalDate: date})
			}},
		{Name: "ResolveReview without a database", WantErr: memory.ErrUnavailable,
			Call: func() (any, error) {
				return svc.ResolveReview(ctx, memory.ResolveReviewRequest{ActorUserID: "ada", ItemKey: "memrev:unused:m", Action: memory.ReviewKeep})
			}},
		{Name: "MarkReviewShown without a database", WantErr: memory.ErrUnavailable,
			Call: func() (any, error) { return nil, svc.MarkReviewShown(ctx, "ada", date) }},
	}
	svc, err := memory.New(memory.Deps{})
	if err != nil {
		t.Fatalf("memory.New: %v", err)
	}
	tdd.TableContract(t, svc, cases)
}

// Requests the service refuses as invalid before touching the database.
func TestContractRefusesBadInput(t *testing.T) {
	w := newWorld(t)
	ctx := w.person()
	date := memory.Date{Year: 2026, Month: 12, Day: 14}
	cases := []tdd.ContractCase{
		{Name: "Remember with no actor", WantErr: svcerr.ErrInvalidArgument,
			Call: func() (any, error) {
				return w.svc.Remember(ctx, memory.RememberRequest{Kind: memory.KindFact, Subject: "s", Body: "b"})
			}},
		{Name: "Remember an unknown kind", WantErr: svcerr.ErrInvalidArgument,
			Call: func() (any, error) {
				return w.svc.Remember(ctx, memory.RememberRequest{ActorUserID: "ada", Kind: "rumour", Subject: "s", Body: "b"})
			}},
		{Name: "Remember an empty fact", WantErr: svcerr.ErrInvalidArgument,
			Call: func() (any, error) {
				return w.svc.Remember(ctx, memory.RememberRequest{ActorUserID: "ada", Kind: memory.KindFact, Subject: "s"})
			}},
		{Name: "Remember a backwards window", WantErr: svcerr.ErrInvalidArgument,
			Call: func() (any, error) {
				now := w.clock.now()
				return w.svc.Remember(ctx, memory.RememberRequest{ActorUserID: "ada", Kind: memory.KindFact, Subject: "s", Body: "b",
					ValidFrom: &now, ValidTo: &now})
			}},
		{Name: "Remember an http citation", WantErr: svcerr.ErrInvalidArgument,
			Call: func() (any, error) {
				return w.svc.Remember(ctx, memory.RememberRequest{ActorUserID: "ada", Kind: memory.KindFact, Subject: "s", Body: "b",
					Citations: []memory.Citation{{Kind: memory.CiteURL, Ref: map[string]any{"url": "http://x.example"}}}})
			}},
		{Name: "Remember into a namespace that is not a name", WantErr: svcerr.ErrInvalidArgument,
			Call: func() (any, error) {
				return w.svc.Remember(ctx, memory.RememberRequest{ActorUserID: "ada", ByPerson: true, Namespace: "Not A Name",
					Kind: memory.KindFact, Subject: "s", Body: "b"})
			}},
		{Name: "Recall with a bad read set", WantErr: svcerr.ErrInvalidArgument,
			Call: func() (any, error) {
				return w.svc.Recall(ctx, memory.RecallRequest{ActorUserID: "ada", Namespaces: []string{"gtm", "gtm"}})
			}},
		{Name: "Recall in a chat that does not exist", WantErr: svcerr.ErrNotFound,
			Call: func() (any, error) {
				return w.svc.Recall(ctx, memory.RecallRequest{ActorUserID: "ada", ChatID: "nope"})
			}},
		{Name: "Revise a fact the actor cannot read", WantErr: svcerr.ErrNotFound,
			Call: func() (any, error) {
				return w.svc.Revise(ctx, memory.ReviseRequest{ActorUserID: "ada", ID: "missing", Action: "explode"})
			}},
		{Name: "ResolveReview a key that is not one", WantErr: svcerr.ErrInvalidArgument,
			Call: func() (any, error) {
				return w.svc.ResolveReview(ctx, memory.ResolveReviewRequest{ActorUserID: "ada", ItemKey: "nope", Action: memory.ReviewKeep})
			}},
		{Name: "ListReviewCandidates without a date", WantErr: svcerr.ErrInvalidArgument,
			Call: func() (any, error) { return w.svc.ListReviewCandidates(ctx, memory.ReviewRequest{ActorUserID: "ada"}) }},
		{Name: "MarkReviewShown without an actor", WantErr: svcerr.ErrInvalidArgument,
			Call: func() (any, error) { return nil, w.svc.MarkReviewShown(ctx, "", date) }},
	}
	tdd.TableContract(t, w.svc, cases)
}
