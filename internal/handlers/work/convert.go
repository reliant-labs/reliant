// Copyright (c) 2026 Reliant Labs

package work

import (
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/work"
)

// unknown is a value in none of the domain's closed sets, so the domain
// refuses it by name.
const unknown = "unknown"

// enum maps a domain closed set to its proto enum and back.
type enum[P ~int32, D ~string] map[D]P

func (e enum[P, D]) proto(v D) P { return e[v] }

// domain is v's domain value: "" when unset, and unknown for a value this
// server does not know.
func (e enum[P, D]) domain(v P) D {
	if v == 0 {
		return ""
	}
	for d, p := range e {
		if p == v {
			return d
		}
	}
	return unknown
}

var categories = enum[pb.WorkLaneCategory, work.Category]{
	work.CategoryTriage:     pb.WorkLaneCategory_WORK_LANE_CATEGORY_TRIAGE,
	work.CategoryReady:      pb.WorkLaneCategory_WORK_LANE_CATEGORY_READY,
	work.CategoryInProgress: pb.WorkLaneCategory_WORK_LANE_CATEGORY_IN_PROGRESS,
	work.CategoryReview:     pb.WorkLaneCategory_WORK_LANE_CATEGORY_REVIEW,
	work.CategoryShipping:   pb.WorkLaneCategory_WORK_LANE_CATEGORY_SHIPPING,
	work.CategoryDone:       pb.WorkLaneCategory_WORK_LANE_CATEGORY_DONE,
	work.CategoryDropped:    pb.WorkLaneCategory_WORK_LANE_CATEGORY_DROPPED,
}

var priorities = enum[pb.WorkPriority, work.Priority]{
	work.PriorityUrgent: pb.WorkPriority_WORK_PRIORITY_URGENT,
	work.PriorityHigh:   pb.WorkPriority_WORK_PRIORITY_HIGH,
	work.PriorityMedium: pb.WorkPriority_WORK_PRIORITY_MEDIUM,
	work.PriorityLow:    pb.WorkPriority_WORK_PRIORITY_LOW,
	work.PriorityNone:   pb.WorkPriority_WORK_PRIORITY_NONE,
}

var actorKinds = enum[pb.WorkActorKind, work.ActorKind]{
	work.ActorPerson: pb.WorkActorKind_WORK_ACTOR_KIND_PERSON,
	work.ActorAgent:  pb.WorkActorKind_WORK_ACTOR_KIND_AGENT,
	work.ActorSystem: pb.WorkActorKind_WORK_ACTOR_KIND_SYSTEM,
}

var assigneeKinds = enum[pb.WorkAssigneeKind, work.AssigneeKind]{
	work.AssigneePerson: pb.WorkAssigneeKind_WORK_ASSIGNEE_KIND_PERSON,
	work.AssigneeAgent:  pb.WorkAssigneeKind_WORK_ASSIGNEE_KIND_AGENT,
}

var sources = enum[pb.WorkSource, work.Source]{
	work.SourceReliant: pb.WorkSource_WORK_SOURCE_RELIANT,
	work.SourceGitHub:  pb.WorkSource_WORK_SOURCE_GITHUB,
	work.SourceLinear:  pb.WorkSource_WORK_SOURCE_LINEAR,
}

var waitKinds = enum[pb.WorkWaitKind, work.WaitKind]{
	work.WaitTask:      pb.WorkWaitKind_WORK_WAIT_KIND_TASK,
	work.WaitPerson:    pb.WorkWaitKind_WORK_WAIT_KIND_PERSON,
	work.WaitCondition: pb.WorkWaitKind_WORK_WAIT_KIND_CONDITION,
	work.WaitAttempts:  pb.WorkWaitKind_WORK_WAIT_KIND_ATTEMPTS,
}

var holderKinds = enum[pb.WorkClaimHolderKind, work.HolderKind]{
	work.HolderPerson: pb.WorkClaimHolderKind_WORK_CLAIM_HOLDER_KIND_PERSON,
	work.HolderRun:    pb.WorkClaimHolderKind_WORK_CLAIM_HOLDER_KIND_RUN,
}

var claimStates = enum[pb.WorkClaimState, work.ClaimState]{
	work.ClaimActive:   pb.WorkClaimState_WORK_CLAIM_STATE_ACTIVE,
	work.ClaimDone:     pb.WorkClaimState_WORK_CLAIM_STATE_DONE,
	work.ClaimFailed:   pb.WorkClaimState_WORK_CLAIM_STATE_FAILED,
	work.ClaimReleased: pb.WorkClaimState_WORK_CLAIM_STATE_RELEASED,
	work.ClaimLapsed:   pb.WorkClaimState_WORK_CLAIM_STATE_LAPSED,
}

var claimRunStates = enum[pb.WorkClaimRunState, work.ClaimRunState]{
	work.ClaimRunWorking:             pb.WorkClaimRunState_WORK_CLAIM_RUN_STATE_WORKING,
	work.ClaimRunChatWaitingForInput: pb.WorkClaimRunState_WORK_CLAIM_RUN_STATE_CHAT_WAITING_FOR_INPUT,
	work.ClaimRunStopped:             pb.WorkClaimRunState_WORK_CLAIM_RUN_STATE_STOPPED,
}

var outcomes = enum[pb.WorkClaimOutcome, work.ClaimOutcome]{
	work.OutcomeDone:     pb.WorkClaimOutcome_WORK_CLAIM_OUTCOME_DONE,
	work.OutcomeFailed:   pb.WorkClaimOutcome_WORK_CLAIM_OUTCOME_FAILED,
	work.OutcomeReleased: pb.WorkClaimOutcome_WORK_CLAIM_OUTCOME_RELEASED,
}

var linkKinds = enum[pb.WorkLinkKind, work.LinkKind]{
	work.LinkChat:        pb.WorkLinkKind_WORK_LINK_KIND_CHAT,
	work.LinkRun:         pb.WorkLinkKind_WORK_LINK_KIND_RUN,
	work.LinkPullRequest: pb.WorkLinkKind_WORK_LINK_KIND_PULL_REQUEST,
	work.LinkRelease:     pb.WorkLinkKind_WORK_LINK_KIND_RELEASE,
	work.LinkErrorIssue:  pb.WorkLinkKind_WORK_LINK_KIND_ERROR_ISSUE,
	work.LinkGitHubIssue: pb.WorkLinkKind_WORK_LINK_KIND_GITHUB_ISSUE,
	work.LinkLinearIssue: pb.WorkLinkKind_WORK_LINK_KIND_LINEAR_ISSUE,
	work.LinkTask:        pb.WorkLinkKind_WORK_LINK_KIND_TASK,
	work.LinkURL:         pb.WorkLinkKind_WORK_LINK_KIND_URL,
}

var linkStatuses = enum[pb.WorkLinkStatus, work.LinkStatus]{
	work.LinkStatusOpen:   pb.WorkLinkStatus_WORK_LINK_STATUS_OPEN,
	work.LinkStatusDraft:  pb.WorkLinkStatus_WORK_LINK_STATUS_DRAFT,
	work.LinkStatusClosed: pb.WorkLinkStatus_WORK_LINK_STATUS_CLOSED,
	work.LinkStatusMerged: pb.WorkLinkStatus_WORK_LINK_STATUS_MERGED,
}

func waitScope(v pb.WorkWaitScope) work.WaitScope {
	switch v {
	case pb.WorkWaitScope_WORK_WAIT_SCOPE_UNSPECIFIED:
		return work.WaitsAll
	case pb.WorkWaitScope_WORK_WAIT_SCOPE_MINE:
		return work.WaitsMine
	case pb.WorkWaitScope_WORK_WAIT_SCOPE_OTHERS:
		return work.WaitsOthers
	}
	return -1
}

func convert[In, Out any](in []In, f func(In) Out) []Out {
	if in == nil {
		return nil
	}
	out := make([]Out, len(in))
	for i, v := range in {
		out[i] = f(v)
	}
	return out
}

func stamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

func optionalStamp(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return stamp(*t)
}

// idList is nil when the request leaves the set alone, and empty when it
// clears it.
func idList(in *pb.WorkIdList) *[]string {
	if in == nil {
		return nil
	}
	ids := append([]string{}, in.GetIds()...)
	return &ids
}

// assigneeDomain is nil when unset; an unspecified kind with the message set
// unassigns.
func assigneeDomain(in *pb.WorkAssignee) *work.Assignee {
	if in == nil {
		return nil
	}
	return &work.Assignee{Kind: assigneeKinds.domain(in.GetKind()), ID: in.GetId()}
}

func taskFilter(m *pb.ListWorkTasksRequest) work.TaskFilter {
	f := work.TaskFilter{
		LaneIDs: m.GetLaneIds(), Categories: convert(m.GetCategories(), categories.domain),
		GoalID: m.GetGoalId(), TagID: m.GetTagId(), DirectGoalOnly: m.GetDirectGoalOnly(),
		Assignee: assigneeDomain(m.GetAssignee()), Unassigned: m.GetUnassigned(), ProjectIDs: m.GetProjectIds(),
		Waiting: m.Waiting, WaitingOnUserID: m.GetWaitingOnUserId(), Claimed: m.Claimed, Search: m.GetSearch(),
	}
	if m.CreatedByKind != nil {
		f.CreatedByKind = actorKinds.domain(m.GetCreatedByKind())
	}
	return f
}

func authorProto(a work.Author) *pb.WorkAuthor {
	if a == (work.Author{}) {
		return nil
	}
	return &pb.WorkAuthor{Kind: actorKinds.proto(a.Kind), UserId: a.UserID, WorkflowName: a.WorkflowName}
}

func laneProto(l work.Lane) *pb.WorkLane {
	return &pb.WorkLane{Id: l.ID, Name: l.Name, Category: categories.proto(l.Category), Position: l.Position}
}

func tagProto(t work.Tag) *pb.WorkTag {
	return &pb.WorkTag{Id: t.ID, Name: t.Name, ParentTagId: t.ParentTagID, Color: t.Color}
}

func assigneeProto(a *work.Assignee) *pb.WorkAssignee {
	if a == nil {
		return nil
	}
	return &pb.WorkAssignee{Kind: assigneeKinds.proto(a.Kind), Id: a.ID}
}

func projectProto(p work.ProjectRef) *pb.WorkProjectRef {
	return &pb.WorkProjectRef{ProjectId: p.ID, Private: p.Private}
}

func taskProto(t work.Task) *pb.WorkTask {
	return &pb.WorkTask{
		Id: t.ID, Number: t.Number, Title: t.Title, Description: t.Description, DoneWhen: t.DoneWhen,
		LaneId: t.LaneID, Category: categories.proto(t.Category), Position: t.Position, Priority: priorities.proto(t.Priority),
		GoalId: t.GoalID, Assignee: assigneeProto(t.Assignee), TagIds: t.TagIDs, Projects: convert(t.Projects, projectProto),
		Source: sources.proto(t.Source), SourceRef: t.SourceRef, SourceUrl: t.SourceURL, CreatedBy: authorProto(t.CreatedBy),
		Version: t.Version, CreatedAt: stamp(t.CreatedAt), UpdatedAt: stamp(t.UpdatedAt),
		OpenWaits: convert(t.OpenWaits, waitProto), ActiveClaims: convert(t.ActiveClaims, claimProto),
	}
}

func taskRefProto(t *work.TaskRef) *pb.WorkTaskRef {
	if t == nil {
		return nil
	}
	return &pb.WorkTaskRef{
		Id: t.ID, Number: t.Number, Title: t.Title, Priority: priorities.proto(t.Priority), LaneId: t.LaneID,
		Category: categories.proto(t.Category), GoalId: t.GoalID, Assignee: assigneeProto(t.Assignee),
	}
}

func waitProto(w work.Wait) *pb.WorkWait {
	out := &pb.WorkWait{
		Id: w.ID, TaskId: w.TaskID, Task: taskRefProto(w.Task), Kind: waitKinds.proto(w.Kind), OnTask: taskRefProto(w.OnTask),
		OnUserId: w.OnUserID, Role: w.Role, Note: w.Note, CreatedBy: authorProto(w.CreatedBy),
		CreatedAt: stamp(w.CreatedAt), ClearedAt: optionalStamp(w.ClearedAt),
		FailureCount: w.FailureCount, FailureReasons: w.FailureReasons,
	}
	if w.ClearedBy != nil {
		out.ClearedBy = authorProto(*w.ClearedBy)
	}
	return out
}

func claimProto(c work.Claim) *pb.WorkClaim {
	return &pb.WorkClaim{
		Id: c.ID, TaskId: c.TaskID, Task: taskRefProto(c.Task), Role: c.Role, HolderKind: holderKinds.proto(c.HolderKind),
		UserId: c.UserID, WorkflowName: c.WorkflowName, RunId: c.RunID, ChatId: c.ChatID, Private: c.Private,
		Fence: c.Fence, State: claimStates.proto(c.State), Reason: c.Reason, LeaseUntil: optionalStamp(c.LeaseUntil),
		CreatedAt: stamp(c.CreatedAt), EndedAt: optionalStamp(c.EndedAt), RunState: claimRunStates.proto(c.RunState),
	}
}

func goalProto(g work.Goal) *pb.WorkGoal {
	return &pb.WorkGoal{
		Id: g.ID, Title: g.Title, Description: g.Description, DoneWhen: g.DoneWhen, OwnerUserId: g.OwnerUserID,
		DueOn: g.DueOn, ParentGoalId: g.ParentGoalID, ClosedAt: optionalStamp(g.ClosedAt), Version: g.Version,
		TagIds: g.TagIDs, CreatedBy: authorProto(g.CreatedBy), CreatedAt: stamp(g.CreatedAt), UpdatedAt: stamp(g.UpdatedAt),
		TasksDone: g.TasksDone, TasksTotal: g.TasksTotal,
	}
}

func linkProto(l work.Link) *pb.WorkLink {
	return &pb.WorkLink{
		Id: l.ID, TaskId: l.TaskID, GoalId: l.GoalID, Kind: linkKinds.proto(l.Kind), Ref: l.Ref, Url: l.URL,
		Title: l.Title, Private: l.Private, Status: linkStatuses.proto(l.Status), CreatedBy: authorProto(l.CreatedBy),
		CreatedAt: stamp(l.CreatedAt),
	}
}

func commentProto(c work.Comment) *pb.WorkComment {
	return &pb.WorkComment{
		Id: c.ID, TaskId: c.TaskID, GoalId: c.GoalID, Author: authorProto(c.Author), Body: c.Body, CreatedAt: stamp(c.CreatedAt),
	}
}

func eventsProto(in []work.Event) ([]*pb.WorkEvent, error) {
	out := make([]*pb.WorkEvent, len(in))
	for i, e := range in {
		data, err := structpb.NewStruct(e.Data)
		if err != nil {
			return nil, fmt.Errorf("work: encode event %s: %w", e.ID, err)
		}
		out[i] = &pb.WorkEvent{
			Id: e.ID, TaskId: e.TaskID, GoalId: e.GoalID, Type: string(e.Type), Actor: authorProto(e.Actor),
			Data: data, OccurredAt: stamp(e.OccurredAt),
		}
	}
	return out, nil
}
