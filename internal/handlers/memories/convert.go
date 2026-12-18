package memories

import (
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/memory"
)

// The wire enums and the memory package's string kinds, one table each, so
// the two directions cannot disagree.
var (
	scopes = map[pb.MemoryScope]memory.Scope{
		pb.MemoryScope_MEMORY_SCOPE_USER:    memory.ScopeUser,
		pb.MemoryScope_MEMORY_SCOPE_PROJECT: memory.ScopeProject,
		pb.MemoryScope_MEMORY_SCOPE_REPO:    memory.ScopeRepo,
		pb.MemoryScope_MEMORY_SCOPE_ORG:     memory.ScopeOrg,
	}
	kinds = map[pb.MemoryKind]memory.Kind{
		pb.MemoryKind_MEMORY_KIND_PREFERENCE: memory.KindPreference,
		pb.MemoryKind_MEMORY_KIND_FACT:       memory.KindFact,
		pb.MemoryKind_MEMORY_KIND_DECISION:   memory.KindDecision,
		pb.MemoryKind_MEMORY_KIND_FEEDBACK:   memory.KindFeedback,
		pb.MemoryKind_MEMORY_KIND_POINTER:    memory.KindPointer,
		pb.MemoryKind_MEMORY_KIND_NOTE:       memory.KindNote,
		pb.MemoryKind_MEMORY_KIND_GOTCHA:     memory.KindGotcha,
	}
	statuses = map[pb.MemoryStatus]memory.Status{
		pb.MemoryStatus_MEMORY_STATUS_CANDIDATE:  memory.StatusCandidate,
		pb.MemoryStatus_MEMORY_STATUS_ACTIVE:     memory.StatusActive,
		pb.MemoryStatus_MEMORY_STATUS_SUPERSEDED: memory.StatusSuperseded,
		pb.MemoryStatus_MEMORY_STATUS_RETIRED:    memory.StatusRetired,
		pb.MemoryStatus_MEMORY_STATUS_REJECTED:   memory.StatusRejected,
	}
	authors = map[pb.MemoryAuthorKind]memory.AuthorKind{
		pb.MemoryAuthorKind_MEMORY_AUTHOR_KIND_USER:         memory.AuthorUser,
		pb.MemoryAuthorKind_MEMORY_AUTHOR_KIND_AGENT:        memory.AuthorAgent,
		pb.MemoryAuthorKind_MEMORY_AUTHOR_KIND_CONSOLIDATOR: memory.AuthorConsolidator,
		pb.MemoryAuthorKind_MEMORY_AUTHOR_KIND_IMPORT:       memory.AuthorImport,
	}
	revisions = map[pb.ReviseMemoryAction]memory.ReviseAction{
		pb.ReviseMemoryAction_REVISE_MEMORY_ACTION_CONFIRM:   memory.ReviseConfirm,
		pb.ReviseMemoryAction_REVISE_MEMORY_ACTION_SUPERSEDE: memory.ReviseSupersede,
		pb.ReviseMemoryAction_REVISE_MEMORY_ACTION_MOVE:      memory.ReviseMove,
		pb.ReviseMemoryAction_REVISE_MEMORY_ACTION_RETIRE:    memory.ReviseRetire,
		pb.ReviseMemoryAction_REVISE_MEMORY_ACTION_APPROVE:   memory.ReviseApprove,
		pb.ReviseMemoryAction_REVISE_MEMORY_ACTION_REJECT:    memory.ReviseReject,
	}
	reviewKinds = map[pb.MemoryReviewKind]memory.ReviewKind{
		pb.MemoryReviewKind_MEMORY_REVIEW_KIND_CONFLICT:       memory.ReviewConflict,
		pb.MemoryReviewKind_MEMORY_REVIEW_KIND_STALE_CITATION: memory.ReviewStaleCitation,
		pb.MemoryReviewKind_MEMORY_REVIEW_KIND_DUPLICATE:      memory.ReviewDuplicate,
		pb.MemoryReviewKind_MEMORY_REVIEW_KIND_UNUSED:         memory.ReviewUnused,
		pb.MemoryReviewKind_MEMORY_REVIEW_KIND_PROPOSAL:       memory.ReviewProposal,
	}
	reviewActions = map[pb.MemoryReviewAction]memory.ReviewAction{
		pb.MemoryReviewAction_MEMORY_REVIEW_ACTION_KEEP:      memory.ReviewKeep,
		pb.MemoryReviewAction_MEMORY_REVIEW_ACTION_RETIRE:    memory.ReviewRetire,
		pb.MemoryReviewAction_MEMORY_REVIEW_ACTION_EDIT:      memory.ReviewEdit,
		pb.MemoryReviewAction_MEMORY_REVIEW_ACTION_KEEP_A:    memory.ReviewKeepA,
		pb.MemoryReviewAction_MEMORY_REVIEW_ACTION_KEEP_B:    memory.ReviewKeepB,
		pb.MemoryReviewAction_MEMORY_REVIEW_ACTION_KEEP_BOTH: memory.ReviewKeepBoth,
		pb.MemoryReviewAction_MEMORY_REVIEW_ACTION_MERGE:     memory.ReviewMerge,
		pb.MemoryReviewAction_MEMORY_REVIEW_ACTION_APPROVE:   memory.ReviewApprove,
		pb.MemoryReviewAction_MEMORY_REVIEW_ACTION_REJECT:    memory.ReviewReject,
	}
)

// from reads a wire enum: UNSPECIFIED is "" and anything unknown is refused,
// naming the field.
func from[E ~int32, V ~string](table map[E]V, e E, field string) (V, error) {
	if e == 0 {
		return "", nil
	}
	v, ok := table[e]
	if !ok {
		return "", svcerr.InvalidArgument(fmt.Sprintf("unknown %s %d", field, e))
	}
	return v, nil
}

// fromAll reads a repeated wire enum; UNSPECIFIED entries are refused.
func fromAll[E ~int32, V ~string](table map[E]V, es []E, field string) ([]V, error) {
	if len(es) == 0 {
		return nil, nil
	}
	out := make([]V, 0, len(es))
	for _, e := range es {
		v, ok := table[e]
		if !ok {
			return nil, svcerr.InvalidArgument(fmt.Sprintf("unknown %s %d", field, e))
		}
		out = append(out, v)
	}
	return out, nil
}

// to writes a wire enum; a value the wire has no name for is UNSPECIFIED.
func to[E ~int32, V ~string](table map[E]V, v V) E {
	for e, w := range table {
		if w == v {
			return e
		}
	}
	return 0
}

func timeOf(ts *timestamppb.Timestamp) *time.Time {
	if ts == nil {
		return nil
	}
	t := ts.AsTime()
	return &t
}

func stamp(t *time.Time) *timestamppb.Timestamp {
	if t == nil || t.IsZero() {
		return nil
	}
	return timestamppb.New(*t)
}

func citationsFrom(cs []*pb.MemoryCitation) []memory.Citation {
	out := make([]memory.Citation, 0, len(cs))
	for _, c := range cs {
		out = append(out, memory.Citation{Kind: memory.CitationKind(c.GetKind()), Ref: c.GetRef().AsMap()})
	}
	return out
}

func toMemory(m *memory.Memory) *pb.Memory {
	if m == nil {
		return nil
	}
	out := &pb.Memory{
		Id: m.ID, Scope: to(scopes, m.Scope), Namespace: m.Namespace, OwnerUserId: m.OwnerUserID, OrgId: m.OrgID,
		ProjectId: m.ProjectID, RepoKey: m.RepoKey, Kind: to(kinds, m.Kind), Subject: m.Subject, Body: m.Body,
		Tags: m.Tags, Status: to(statuses, m.Status), Pinned: m.Pinned, AuthorKind: to(authors, m.AuthorKind),
		ApprovedBy: m.ApprovedBy, ApprovedAt: stamp(m.ApprovedAt), Untrusted: m.Untrusted, Confidence: m.Confidence,
		ValidFrom: stamp(m.ValidFrom), ValidTo: stamp(m.ValidTo), CreatedAt: stamp(&m.CreatedAt),
		UpdatedAt: stamp(&m.UpdatedAt), RetiredAt: stamp(m.RetiredAt), SupersededBy: m.SupersededBy,
		ExpiresAt: stamp(m.ExpiresAt), LastUsedAt: stamp(m.LastUsedAt), UseCount: int32(m.UseCount),
		LastVerifiedAt: stamp(m.LastVerifiedAt), LastReviewedAt: stamp(m.LastReviewedAt),
	}
	for _, c := range m.Citations {
		// A stored ref is JSON, so it always converts; one that somehow does
		// not is left out rather than failing the whole read.
		ref, err := structpb.NewStruct(c.Ref)
		if err != nil {
			ref = nil
		}
		out.Citations = append(out.Citations, &pb.MemoryCitation{Kind: string(c.Kind), Ref: ref,
			Verification: c.Verification, VerifiedAt: stamp(c.VerifiedAt)})
	}
	for _, src := range m.Sources {
		out.Sources = append(out.Sources, &pb.MemorySource{Kind: string(src.Kind), ChatId: src.ChatID,
			ThreadId: src.ThreadID, MessageId: src.MessageID, RunId: src.RunID, Excerpt: src.Excerpt,
			CreatedAt: stamp(&src.CreatedAt)})
	}
	return out
}

func toMemories(ms []*memory.Memory) []*pb.Memory {
	out := make([]*pb.Memory, 0, len(ms))
	for _, m := range ms {
		out = append(out, toMemory(m))
	}
	return out
}

func toEpisode(e *memory.Episode) *pb.MemoryEpisode {
	out := &pb.MemoryEpisode{Id: e.ID, ChatId: e.ChatID, ThreadId: e.ThreadID, Namespace: e.Namespace, Title: e.Title,
		Goal: e.Goal, Summary: e.Summary, Outcome: e.Outcome, OpenEnds: e.OpenEnds, StartedAt: stamp(e.StartedAt),
		EndedAt: stamp(e.EndedAt)}
	for _, r := range e.Refs {
		out.Refs = append(out.Refs, &pb.MemoryEpisodeRef{Kind: r.Kind, Ref: r.Ref})
	}
	return out
}

// localDate reads a YYYY-MM-DD the caller sent as their own date.
func localDate(s string) (memory.Date, error) {
	d, err := memory.ParseDate(s)
	if err != nil {
		return memory.Date{}, svcerr.InvalidArgument("local_date is a date, YYYY-MM-DD")
	}
	return d, nil
}

// reviewOrder is the review's display order, for its totals.
var reviewOrder = []pb.MemoryReviewKind{
	pb.MemoryReviewKind_MEMORY_REVIEW_KIND_CONFLICT,
	pb.MemoryReviewKind_MEMORY_REVIEW_KIND_STALE_CITATION,
	pb.MemoryReviewKind_MEMORY_REVIEW_KIND_DUPLICATE,
	pb.MemoryReviewKind_MEMORY_REVIEW_KIND_UNUSED,
	pb.MemoryReviewKind_MEMORY_REVIEW_KIND_PROPOSAL,
}

func toReviewSet(set *memory.ReviewSet) *pb.ListReviewCandidatesResponse {
	out := &pb.ListReviewCandidatesResponse{Due: set.Due, SkipReason: set.SkipReason}
	if set.PausedSince != nil {
		out.PausedSince = set.PausedSince.String()
	}
	for _, it := range set.Items {
		item := &pb.MemoryReviewItem{Key: it.Key, Kind: to(reviewKinds, it.Kind), Facts: toMemories(it.Facts),
			Detail: it.Detail}
		for _, a := range it.Actions {
			item.Actions = append(item.Actions, to(reviewActions, a))
		}
		out.Items = append(out.Items, item)
	}
	for _, k := range reviewOrder {
		if n := set.Totals[reviewKinds[k]]; n > 0 {
			out.Totals = append(out.Totals, &pb.MemoryReviewTotal{Kind: k, Count: int32(n)})
		}
	}
	return out
}
