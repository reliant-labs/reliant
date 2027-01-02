// Copyright (c) 2026 Reliant Labs

package work

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/prrecords"
	"github.com/reliant-labs/reliant/internal/store"
)

// What the actor may read of what a task or goal points at. A link never
// widens access, so each is the thing's own rule, and anything that cannot be
// decided is "no".

// chatReader answers, once per chat, whether the actor may read it.
type chatReader struct {
	s      *service
	userID string
	seen   map[string]bool
}

func (s *service) chatReader(actor Actor) *chatReader {
	return &chatReader{s: s, userID: actor.UserID, seen: map[string]bool{}}
}

func (r *chatReader) mayRead(ctx context.Context, chatID string) bool {
	if chatID == "" {
		return false
	}
	ok, known := r.seen[chatID]
	if known {
		return ok
	}
	chat, err := store.GetChatRow(ctx, r.s.deps.DB, chatID)
	if err == nil {
		_, denied := authz.ReadChatAccess(authz.WithViewerReads(ctx), r.userID, chat)
		ok = denied == nil
	}
	r.seen[chatID] = ok
	return ok
}

// mayReadRun is mayRead of the run's chat.
func (r *chatReader) mayReadRun(ctx context.Context, runID string) bool {
	run, err := store.LoadWorkflow(ctx, r.s.deps.DB, runID)
	return err == nil && r.mayRead(ctx, run.ChatID)
}

// readableProjects is which of ids are the org's projects the actor may read:
// their own and those shared with the org. Being named on a project gives the
// board nothing, because this same set is what a task may be linked to and
// unlinked from, and a named person only reads.
func (s *service) readableProjects(ctx context.Context, actor Actor, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	projects, err := store.ListProjectsByIDs(ctx, s.deps.DB, ids)
	if err != nil {
		return nil, err
	}
	viewing := authz.PrefetchProjectGrants(authz.WithViewerReads(ctx), actor.UserID, projects)
	for _, p := range projects {
		if p.OrgID == nil || *p.OrgID != actor.OrgID {
			continue
		}
		if access, denied := authz.ReadProjectAccess(viewing, actor.UserID, p); denied == nil && !authz.ReadsProjectByGrantOnly(access, p) {
			out[p.ID] = true
		}
	}
	return out, nil
}

// requireProjects refuses a project the actor may not read in this org.
func (s *service) requireProjects(ctx context.Context, actor Actor, ids []string) error {
	readable, err := s.readableProjects(ctx, actor, ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if !readable[id] {
			return svcerr.NotFound("project")
		}
	}
	return nil
}

// parsePullRequest splits "owner/name#number".
func parsePullRequest(ref string) (repo string, number int, ok bool) {
	repo, after, found := strings.Cut(ref, "#")
	if !found {
		return "", 0, false
	}
	owner, name, found := strings.Cut(repo, "/")
	if !found || owner == "" || name == "" || strings.Contains(name, "/") {
		return "", 0, false
	}
	number, err := strconv.Atoi(after)
	if err != nil || number <= 0 {
		return "", 0, false
	}
	return repo, number, true
}

// pullRequestStatus is the linked pull request's state from its record, read
// only where the actor's own GitHub access reaches it (the
// PullRequestRecordService rule); otherwise unknown.
func (s *service) pullRequestStatus(ctx context.Context, userID, ref string) LinkStatus {
	repo, number, ok := parsePullRequest(ref)
	if !ok {
		return LinkStatusUnknown
	}
	identities, err := store.ListPRRecordRepositories(ctx, s.deps.DB, prrecords.ProviderGitHub, repo)
	if err != nil {
		return LinkStatusUnknown
	}
	var allowed []string
	for _, id := range identities {
		fresh, err := store.HasFreshIntegrationAccess(ctx, s.deps.DB, userID, prrecords.ProviderGitHub, id.AccountKey, id.RepositoryID,
			s.now().Add(-core.IntegrationAccessFreshness))
		if err == nil && fresh {
			allowed = append(allowed, id.RepositoryID)
		}
	}
	rec, err := store.GetPRRecord(ctx, s.deps.DB, prrecords.ProviderGitHub, repo, number, allowed)
	if err != nil || rec == nil {
		return LinkStatusUnknown
	}
	switch {
	case rec.State == "merged":
		return LinkStatusMerged
	case rec.State == "closed":
		return LinkStatusClosed
	case rec.Draft:
		return LinkStatusDraft
	}
	return LinkStatusOpen
}

// claimsFrom is rows as the actor sees them: a run's ids only when they may
// read its chat.
func (s *service) claimsFrom(ctx context.Context, actor Actor, in []*store.WorkClaim) []Claim {
	out := make([]Claim, 0, len(in))
	chats := s.chatReader(actor)
	for _, r := range in {
		c := Claim{
			ID: r.ID, TaskID: r.TaskID, Role: r.Role, HolderKind: HolderKind(r.HolderKind), UserID: r.UserID,
			WorkflowName: r.WorkflowName, Fence: r.Fence, State: ClaimState(r.State), Reason: r.Reason,
			LeaseUntil: r.LeaseUntil, CreatedAt: r.CreatedAt, EndedAt: r.EndedAt,
		}
		if c.HolderKind == HolderRun {
			if chats.mayRead(ctx, r.ChatID) {
				c.RunID, c.ChatID = r.RunID, r.ChatID
			} else {
				c.Private = true
			}
		}
		out = append(out, c)
	}
	s.setRunStates(ctx, out)
	return out
}

// setRunStates says what each readable active run claim's run is doing, in
// one query whatever their number, and none when there is no such claim. A
// claim whose chat the actor may not read has no run id here, so nothing of
// its run is read. A failed read leaves the states unknown: the claims are
// still worth showing.
func (s *service) setRunStates(ctx context.Context, claims []Claim) {
	var runIDs []string
	for _, c := range claims {
		if c.HolderKind == HolderRun && c.State == ClaimActive && c.RunID != "" && !slices.Contains(runIDs, c.RunID) {
			runIDs = append(runIDs, c.RunID)
		}
	}
	runs, err := store.ListRunInputStates(ctx, s.deps.DB, runIDs)
	if err != nil {
		logging.WarnContext(ctx, "work: cannot read what claims' runs are doing", "error", err)
		return
	}
	byID := make(map[string]store.RunInputState, len(runs))
	for _, r := range runs {
		byID[r.RunID] = r
	}
	for i := range claims {
		c := &claims[i]
		// The chat the actor may read must be the run's own.
		if r, ok := byID[c.RunID]; ok && c.State == ClaimActive && r.ChatID == c.ChatID {
			c.RunState = claimRunState(r)
		}
	}
}

func claimRunState(r store.RunInputState) ClaimRunState {
	switch core.WorkflowState(r.State) {
	case core.WorkflowStatePending, core.WorkflowStateActive:
		if r.ChatWaiting {
			return ClaimRunChatWaitingForInput
		}
		return ClaimRunWorking
	case core.WorkflowStateStopped:
		switch core.WorkflowStopReason(r.StopReason) {
		case core.StopReasonPaused, core.StopReasonCompleted, core.StopReasonCancelled, core.StopReasonFailed:
			return ClaimRunStopped
		}
	}
	return ""
}

// taskRefs reads the org's tasks of ids, compactly.
func (s *service) taskRefs(ctx context.Context, orgID string, ids []string, lanes map[string]*store.WorkLane) (map[string]*TaskRef, error) {
	out := map[string]*TaskRef{}
	if len(ids) == 0 {
		return out, nil
	}
	found, err := rows[store.WorkTask](ctx, s.deps.DB, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("org_id = ?", orgID).Where("id IN (?)", bun.List(ids))
	})
	if err != nil {
		return nil, err
	}
	for _, t := range found {
		ref := &TaskRef{ID: t.ID, Number: t.Number, Title: t.Title, Priority: Priority(t.Priority), LaneID: t.LaneID,
			GoalID: deref(t.GoalID), Assignee: assigneeOf(t)}
		if l := lanes[t.LaneID]; l != nil {
			ref.Category = Category(l.Category)
		}
		out[t.ID] = ref
	}
	return out, nil
}

// tasksFrom is rows as Tasks, in the same order, with everything that hangs
// off a card read in one query each.
func (s *service) tasksFrom(ctx context.Context, actor Actor, in []*store.WorkTask) ([]Task, error) {
	out := make([]Task, 0, len(in))
	if len(in) == 0 {
		return out, nil
	}
	ids := make([]string, len(in))
	for i, t := range in {
		ids[i] = t.ID
	}
	ofTasks := func(order string) func(*bun.SelectQuery) *bun.SelectQuery {
		return func(q *bun.SelectQuery) *bun.SelectQuery {
			return q.Where("org_id = ?", actor.OrgID).Where("task_id IN (?)", bun.List(ids)).OrderExpr(order)
		}
	}
	lanes, err := s.lanesByID(ctx, actor.OrgID)
	if err != nil {
		return nil, err
	}
	tagged, err := rows[store.WorkTaskTag](ctx, s.deps.DB, ofTasks("task_id, tag_id"))
	if err != nil {
		return nil, err
	}
	concerns, err := rows[store.WorkTaskProject](ctx, s.deps.DB, ofTasks("task_id, project_id"))
	if err != nil {
		return nil, err
	}
	projectIDs := make([]string, 0, len(concerns))
	for _, c := range concerns {
		projectIDs = append(projectIDs, c.ProjectID)
	}
	readable, err := s.readableProjects(ctx, actor, projectIDs)
	if err != nil {
		return nil, err
	}
	open, err := rows[store.WorkWait](ctx, s.deps.DB, func(q *bun.SelectQuery) *bun.SelectQuery {
		return ofTasks("created_at, id")(q).Where("cleared_at IS NULL")
	})
	if err != nil {
		return nil, err
	}
	waits, err := s.waitsFrom(ctx, actor.OrgID, open, lanes)
	if err != nil {
		return nil, err
	}
	held, err := rows[store.WorkClaim](ctx, s.deps.DB, func(q *bun.SelectQuery) *bun.SelectQuery {
		return ofTasks("fence")(q).Where("state = 'active'").Where("lease_until IS NULL OR lease_until > ?", s.now())
	})
	if err != nil {
		return nil, err
	}

	byID := map[string]*Task{}
	for _, r := range in {
		out = append(out, Task{
			ID: r.ID, Number: r.Number, Title: r.Title, Description: r.Description, DoneWhen: r.DoneWhen, LaneID: r.LaneID,
			Position: r.Position, Priority: Priority(r.Priority), GoalID: deref(r.GoalID), Assignee: assigneeOf(r),
			Source: Source(r.Source), SourceRef: r.SourceRef, SourceURL: r.SourceURL,
			CreatedBy: Author{Kind: ActorKind(r.CreatedByKind), UserID: r.CreatedByUserID, WorkflowName: r.CreatedByWorkflow},
			Version:   r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		})
		t := &out[len(out)-1]
		if l := lanes[r.LaneID]; l != nil {
			t.Category = Category(l.Category)
		}
		byID[r.ID] = t
	}
	for _, x := range tagged {
		byID[x.TaskID].TagIDs = append(byID[x.TaskID].TagIDs, x.TagID)
	}
	for _, x := range concerns {
		ref := ProjectRef{Private: true}
		if readable[x.ProjectID] {
			ref = ProjectRef{ID: x.ProjectID}
		}
		byID[x.TaskID].Projects = append(byID[x.TaskID].Projects, ref)
	}
	for _, w := range waits {
		byID[w.TaskID].OpenWaits = append(byID[w.TaskID].OpenWaits, w)
	}
	for _, c := range s.claimsFrom(ctx, actor, held) {
		byID[c.TaskID].ActiveClaims = append(byID[c.TaskID].ActiveClaims, c)
	}
	return out, nil
}
