// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them.
package work

import (
	"context"

	"github.com/reliant-labs/reliant/internal/work"
)

// Domain is the part of work.Service this package uses through Deps.Domain.
type Domain interface {
	AddComment(ctx context.Context, actor work.Actor, in work.AddCommentInput) (work.Comment, error)
	AddLink(ctx context.Context, actor work.Actor, in work.AddLinkInput) (work.Link, error)
	AddWait(ctx context.Context, actor work.Actor, in work.AddWaitInput) (work.Wait, error)
	AnswerWait(ctx context.Context, actor work.Actor, in work.AnswerWaitInput) (work.Wait, work.Comment, error)
	Claim(ctx context.Context, actor work.Actor, in work.ClaimInput) (work.ClaimResult, error)
	ClaimNext(ctx context.Context, actor work.Actor, in work.ClaimNextInput) (*work.ClaimResult, error)
	ClearWait(ctx context.Context, actor work.Actor, waitID string) (work.Wait, error)
	CreateGoal(ctx context.Context, actor work.Actor, in work.CreateGoalInput) (work.Goal, error)
	CreateLane(ctx context.Context, actor work.Actor, in work.CreateLaneInput) (work.Lane, error)
	CreateTag(ctx context.Context, actor work.Actor, in work.CreateTagInput) (work.Tag, error)
	CreateTask(ctx context.Context, actor work.Actor, in work.CreateTaskInput) (work.Task, error)
	DeleteLane(ctx context.Context, actor work.Actor, in work.DeleteLaneInput) error
	DeleteTag(ctx context.Context, actor work.Actor, tagID string) error
	FinishClaim(ctx context.Context, actor work.Actor, in work.FinishClaimInput) (work.Claim, error)
	GetAccess(ctx context.Context, actor work.Actor) (bool, error)
	GetGoal(ctx context.Context, actor work.Actor, goalID string) (work.GoalDetail, error)
	GetTask(ctx context.Context, actor work.Actor, in work.GetTaskInput) (work.TaskDetail, error)
	ListClaims(ctx context.Context, actor work.Actor, in work.ListClaimsInput) (work.ClaimPage, error)
	ListComments(ctx context.Context, actor work.Actor, in work.ListCommentsInput) (work.CommentPage, error)
	ListEvents(ctx context.Context, actor work.Actor, in work.ListEventsInput) (work.EventPage, error)
	ListGoals(ctx context.Context, actor work.Actor, in work.ListGoalsInput) (work.GoalPage, error)
	ListLanes(ctx context.Context, actor work.Actor) ([]work.Lane, error)
	ListTags(ctx context.Context, actor work.Actor) ([]work.Tag, error)
	ListTasks(ctx context.Context, actor work.Actor, in work.ListTasksInput) (work.TaskPage, error)
	ListWaits(ctx context.Context, actor work.Actor, in work.ListWaitsInput) (work.WaitPage, error)
	MoveTask(ctx context.Context, actor work.Actor, in work.MoveTaskInput) (work.Task, error)
	RemoveLink(ctx context.Context, actor work.Actor, linkID string) error
	ReorderLanes(ctx context.Context, actor work.Actor, laneIDs []string) ([]work.Lane, error)
	TakeOverWait(ctx context.Context, actor work.Actor, waitID string) (work.ClaimResult, error)
	UpdateGoal(ctx context.Context, actor work.Actor, in work.UpdateGoalInput) (work.Goal, error)
	UpdateLane(ctx context.Context, actor work.Actor, in work.UpdateLaneInput) (work.Lane, error)
	UpdateTag(ctx context.Context, actor work.Actor, in work.UpdateTagInput) (work.Tag, error)
	UpdateTask(ctx context.Context, actor work.Actor, in work.UpdateTaskInput) (work.Task, error)
}
