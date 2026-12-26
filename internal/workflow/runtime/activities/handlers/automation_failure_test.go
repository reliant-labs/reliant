package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/ptr"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

type failureWriterFunc func(context.Context, string, string, int32, string, *string, []string, *int32, string) (*db.Message, bool, error)

func (f failureWriterFunc) SaveMessageToThreadOnce(ctx context.Context, chat, thread string, role int32, content string, workflow *string, attachments []string, style *int32, id string) (*db.Message, bool, error) {
	return f(ctx, chat, thread, role, content, workflow, attachments, style, id)
}

func TestAutomationFailureFallbackAndDetail(t *testing.T) {
	ctx := context.Background()
	end := time.Now()
	for _, kind := range []string{"schedule", "chat.start"} {
		t.Run(kind, func(t *testing.T) {
			tid := "trigger"
			saved := 0
			var key string
			detail := ""
			repo := withChatWorkflowStatus{GetChatFunc: func(context.Context, string) (*db.Chat, error) {
				return &db.Chat{ID: "chat", LaunchKind: kind, TriggerID: &tid}, nil
			}, MockWorkflowStatusStore: &MockWorkflowStatusStore{

				GetLatestMessageInThreadFunc: func(context.Context, string) (*db.Message, error) {
					return &db.Message{Role: pb.MessageRole_MESSAGE_ROLE_ASSISTANT, CreatedAt: end.Add(-time.Second)}, nil
				},
			}}
			writer := failureWriterFunc(func(_ context.Context, chat, thread string, role int32, content string, wf *string, attachments []string, style *int32, id string) (*db.Message, bool, error) {
				require.Equal(t, "chat", chat)
				require.Equal(t, "root", thread)
				require.Equal(t, int32(pb.MessageRole_MESSAGE_ROLE_ASSISTANT), role)
				require.Equal(t, "root", *wf)
				require.Nil(t, attachments)
				require.Equal(t, int32(pb.DisplayStyle_DISPLAY_STYLE_WARNING), *style)
				require.Equal(t, "Node gate failed: [REDACTED: credential-bearing diagnostic omitted]", content)
				require.Equal(t, uuid.NewSHA1(uuid.NameSpaceOID, []byte("automation-failure:root:")).String(), id)
				if key == "" {
					key = id
					saved++
				} else {
					require.Equal(t, key, id)
				}
				return nil, true, nil
			})
			repoWorkflows := &MockWorkflowRuns{ListRunNodeExecutionsFunc: func(context.Context, string, int) ([]*db.StepExecution, error) {
				return []*db.StepExecution{{ID: "attempt", StepID: "gate", CreatedAt: end, ExitCode: ptr.Of(int64(2)), ErrorMessage: ptr.Of("client_secret: secret")}}, nil
			}}
			repoRuns := &MockRunRecords{
				SetLaunchEventRunFailureDetailFunc: func(_ context.Context, _, s string) error { detail = s; return nil },
			}
			a := NewWorkflowStatusActivity(WorkflowStatusDeps{Repo: repo, FailureMessages: writer, Triggers: &MockStatusTriggers{}, Runs: repoRuns, Workflows: repoWorkflows})
			a.ensureAutomationFailureMessage(ctx, WorkflowStatusInput{ChatID: "chat", WorkflowID: "root"})
			a.ensureAutomationFailureMessage(ctx, WorkflowStatusInput{ChatID: "chat", WorkflowID: "root"})
			require.Equal(t, "Node gate failed: [REDACTED: credential-bearing diagnostic omitted]", detail)
			if kind == "schedule" {
				require.Equal(t, 1, saved)
			} else {
				require.Zero(t, saved)
			}
		})
	}
}

func TestAutomationFailureWriterErrorIsBestEffort(t *testing.T) {
	trigger := "trigger"
	repo := withChatWorkflowStatus{GetChatFunc: func(context.Context, string) (*db.Chat, error) {
		return &db.Chat{ID: "chat", LaunchKind: "schedule", TriggerID: &trigger}, nil
	}, MockWorkflowStatusStore: &MockWorkflowStatusStore{GetLatestMessageInThreadFunc: func(context.Context, string) (*db.Message, error) { return nil, nil }}}
	calls := 0
	writer := failureWriterFunc(func(_ context.Context, chat, thread string, _ int32, _ string, _ *string, _ []string, _ *int32, _ string) (*db.Message, bool, error) {
		calls++
		require.Equal(t, "chat", chat)
		require.Equal(t, "custom-thread", thread)
		return nil, false, errors.New("write failed")
	})
	runs := &MockRunRecords{SetLaunchEventRunFailureDetailFunc: func(context.Context, string, string) error { return nil }}
	workflows := &MockWorkflowRuns{ListRunNodeExecutionsFunc: func(context.Context, string, int) ([]*db.StepExecution, error) { return nil, nil }}
	activity := NewWorkflowStatusActivity(WorkflowStatusDeps{Repo: repo, FailureMessages: writer, Runs: runs, Workflows: workflows})
	activity.ensureAutomationFailureMessage(context.Background(), WorkflowStatusInput{ChatID: "chat", WorkflowID: "root", Thread: "custom-thread"})
	require.Equal(t, 1, calls)
}

func TestAutomationFailureSuppressesAmbiguousSingleLineAssignments(t *testing.T) {
	for _, text := range []string{
		`password="prefix\"opaque-secret-value"`,
		`password='prefix'\''opaque-secret-value'`,
		`password="prefix\\opaque-secret-value"`,
		`password="prefix\\nopaque-secret-value"`,
		`password="prefix;opaque-secret-value"`,
		`password=[REDACTED]opaque-secret-value`,
		`password=opaque-secret-value`,
	} {
		for _, tail := range []bool{false, true} {
			if tail {
				text = strings.Repeat("before\n", 45) + text + strings.Repeat("\nafter", 49)
			}
			raw, _ := json.Marshal(map[string]string{"stderr": text})
			tid := "trigger"
			saved := false
			repo := withChatWorkflowStatus{GetChatFunc: func(context.Context, string) (*db.Chat, error) {
				return &db.Chat{ID: "chat", LaunchKind: "schedule", TriggerID: &tid}, nil
			}, MockWorkflowStatusStore: &MockWorkflowStatusStore{

				GetLatestMessageInThreadFunc: func(context.Context, string) (*db.Message, error) { return nil, nil },
			}}
			writer := failureWriterFunc(func(_ context.Context, _, _ string, _ int32, content string, _ *string, _ []string, _ *int32, _ string) (*db.Message, bool, error) {
				require.NotContains(t, content, "opaque-secret-value")
				require.Contains(t, content, "credential-bearing diagnostic omitted")
				saved = true
				return nil, true, nil
			})
			repoWorkflows := &MockWorkflowRuns{ListRunNodeExecutionsFunc: func(context.Context, string, int) ([]*db.StepExecution, error) {
				return []*db.StepExecution{{StepID: "gate", ActivityName: "ExecuteRunStep", ExitCode: ptr.Of(int64(2)), OutputJSON: ptr.Of(string(raw))}}, nil
			}}
			repoRuns := &MockRunRecords{
				SetLaunchEventRunFailureDetailFunc: func(_ context.Context, _, detail string) error {
					require.NotContains(t, detail, "opaque-secret-value")
					return nil
				},
			}
			NewWorkflowStatusActivity(WorkflowStatusDeps{Repo: repo, FailureMessages: writer, Triggers: &MockStatusTriggers{}, Runs: repoRuns, Workflows: repoWorkflows}).ensureAutomationFailureMessage(context.Background(), WorkflowStatusInput{ChatID: "chat", WorkflowID: "root"})
			require.True(t, saved)
		}
	}
}

// A run that ends at an `outcome: failure` save_message: once its node is
// marked, the failure detail is that node and the text it wrote, and the
// node's own message is not repeated by a fallback (bug 938cc4e2: every
// surface said "declared failure without a recorded node error").
func TestAutomationFailureNamesTheDeclaringSaveMessage(t *testing.T) {
	writer := failureWriterFunc(func(context.Context, string, string, int32, string, *string, []string, *int32, string) (*db.Message, bool, error) {
		t.Fatal("authored failure must suppress fallback")
		return nil, false, nil
	})
	end := time.Now()
	trigger := "t"
	text := "Review did not finish: the review was incomplete"
	detail := ""
	repo := withChatWorkflowStatus{GetChatFunc: func(context.Context, string) (*db.Chat, error) {
		return &db.Chat{ID: "c", LaunchKind: string(core.TriggerEventKindSchedule), TriggerID: &trigger}, nil
	}, MockWorkflowStatusStore: &MockWorkflowStatusStore{

		GetLatestMessageInThreadFunc: func(context.Context, string) (*db.Message, error) {
			return &db.Message{ID: "m", Role: pb.MessageRole_MESSAGE_ROLE_ASSISTANT, CreatedAt: end.Add(-time.Millisecond)}, nil
		},
		ListContentBlocksFunc: func(context.Context, string) ([]*db.MessageContentBlock, error) {
			return []*db.MessageContentBlock{{BlockType: pb.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT, Content: &text}}, nil
		}}}
	repoWorkflows := &MockWorkflowRuns{ListRunNodeExecutionsFunc: func(context.Context, string, int) ([]*db.StepExecution, error) {
		return []*db.StepExecution{{ID: "row", StepID: "stopped", ActivityName: "SaveMessage", CreatedAt: end,
			Success:      ptr.Of(false),
			ErrorMessage: ptr.Of("declared the run's outcome: failure"),
			OutputJSON:   ptr.Of(`{"message":"` + text + `"}`)}}, nil
	}}
	repoRuns := &MockRunRecords{
		SetLaunchEventRunFailureDetailFunc: func(_ context.Context, _, s string) error { detail = s; return nil },
	}
	NewWorkflowStatusActivity(WorkflowStatusDeps{Repo: repo, FailureMessages: writer, Triggers: &MockStatusTriggers{}, Runs: repoRuns, Workflows: repoWorkflows}).ensureAutomationFailureMessage(context.Background(),
		WorkflowStatusInput{ChatID: "c", WorkflowID: "root", Status: "completed", Outcome: "failure", OutcomeNode: "stopped"})
	require.Equal(t, "Node stopped failed: declared the run's outcome: failure: "+text, detail)
}

// A declaring node with no attempt (a compute node) is still named.
func TestAutomationFailureNamesADeclaringNodeWithNoAttempt(t *testing.T) {
	var writer failureWriterFunc
	detail := ""
	repo := withChatWorkflowStatus{GetChatFunc: func(context.Context, string) (*db.Chat, error) { return &db.Chat{ID: "c"}, nil }, MockWorkflowStatusStore: &MockWorkflowStatusStore{}}
	repoWorkflows := &MockWorkflowRuns{ListRunNodeExecutionsFunc: func(context.Context, string, int) ([]*db.StepExecution, error) { return nil, nil }}
	repoRuns := &MockRunRecords{
		SetLaunchEventRunFailureDetailFunc: func(_ context.Context, _, s string) error { detail = s; return nil },
	}
	NewWorkflowStatusActivity(WorkflowStatusDeps{Repo: repo, FailureMessages: writer, Triggers: &MockStatusTriggers{}, Runs: repoRuns, Workflows: repoWorkflows}).ensureAutomationFailureMessage(context.Background(),
		WorkflowStatusInput{ChatID: "c", WorkflowID: "root", Status: "completed", Outcome: "failure", OutcomeNode: "verdict"})
	require.Equal(t, "Node verdict declared the run's outcome: failure.", detail)
}

func TestAutomationFailurePreservesAuthoredFailureMessage(t *testing.T) {
	writer := failureWriterFunc(func(context.Context, string, string, int32, string, *string, []string, *int32, string) (*db.Message, bool, error) {
		t.Fatal("authored failure must suppress fallback")
		return nil, false, nil
	})
	end := time.Now()
	trigger := "t"
	text := "The gate failed; please repair compilation."
	repo := withChatWorkflowStatus{GetChatFunc: func(context.Context, string) (*db.Chat, error) {
		return &db.Chat{ID: "c", LaunchKind: string(core.TriggerEventKindSchedule), TriggerID: &trigger}, nil
	}, MockWorkflowStatusStore: &MockWorkflowStatusStore{

		GetLatestMessageInThreadFunc: func(context.Context, string) (*db.Message, error) {
			return &db.Message{ID: "message", Role: pb.MessageRole_MESSAGE_ROLE_ASSISTANT, CreatedAt: end.Add(time.Second)}, nil
		}}}
	repoWorkflows := &MockWorkflowRuns{ListRunNodeExecutionsFunc: func(context.Context, string, int) ([]*db.StepExecution, error) {
		return []*db.StepExecution{{StepID: "gate", ErrorMessage: ptr.Of("bad"), CreatedAt: end}}, nil
	}}
	repoRuns := &MockRunRecords{
		SetLaunchEventRunFailureDetailFunc: func(context.Context, string, string) error { return nil },
	}
	// Use the existing content-block seam directly: the fallback must not need
	// to load a whole transcript just to inspect the latest saved message.
	repo.ListContentBlocksFunc = func(context.Context, string) ([]*db.MessageContentBlock, error) {
		return []*db.MessageContentBlock{{BlockType: pb.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT, Content: &text}}, nil
	}
	NewWorkflowStatusActivity(WorkflowStatusDeps{Repo: repo, FailureMessages: writer, Triggers: &MockStatusTriggers{}, Runs: repoRuns, Workflows: repoWorkflows}).ensureAutomationFailureMessage(context.Background(), WorkflowStatusInput{ChatID: "c", WorkflowID: "root"})
}

// A message written after the node that failed the run is the author's account
// of it, even when a handled is_error attempt is newer than the message.
func TestAutomationFailureDatesTheMessageFromTheNodeThatFailedTheRun(t *testing.T) {
	writer := failureWriterFunc(func(context.Context, string, string, int32, string, *string, []string, *int32, string) (*db.Message, bool, error) {
		t.Fatal("authored failure must suppress fallback")
		return nil, false, nil
	})
	end := time.Now()
	trigger := "t"
	text := "The build failed; see the log."
	detail := ""
	repo := withChatWorkflowStatus{GetChatFunc: func(context.Context, string) (*db.Chat, error) {
		return &db.Chat{ID: "c", LaunchKind: string(core.TriggerEventKindSchedule), TriggerID: &trigger}, nil
	}, MockWorkflowStatusStore: &MockWorkflowStatusStore{
		GetLatestMessageInThreadFunc: func(context.Context, string) (*db.Message, error) {
			return &db.Message{ID: "m", Role: pb.MessageRole_MESSAGE_ROLE_ASSISTANT, CreatedAt: end.Add(time.Second)}, nil
		},
		ListContentBlocksFunc: func(context.Context, string) ([]*db.MessageContentBlock, error) {
			return []*db.MessageContentBlock{{BlockType: pb.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT, Content: &text}}, nil
		}}}
	repoWorkflows := &MockWorkflowRuns{ListRunNodeExecutionsFunc: func(context.Context, string, int) ([]*db.StepExecution, error) {
		return []*db.StepExecution{
			{ID: "notify", StepID: "notify", ActivityName: "Action", CreatedAt: end.Add(2 * time.Second),
				Success: ptr.Of(true), OutputJSON: ptr.Of(`{"is_error":true,"content":"channel_not_found"}`)},
			{ID: "build", StepID: "build", ActivityName: "ExecuteRunStep", CreatedAt: end,
				Success: ptr.Of(false), ErrorMessage: ptr.Of("boom")},
		}, nil
	}}
	repoRuns := &MockRunRecords{
		SetLaunchEventRunFailureDetailFunc: func(_ context.Context, _, s string) error { detail = s; return nil },
	}
	NewWorkflowStatusActivity(WorkflowStatusDeps{Repo: repo, FailureMessages: writer, Triggers: &MockStatusTriggers{}, Runs: repoRuns, Workflows: repoWorkflows}).ensureAutomationFailureMessage(context.Background(),
		WorkflowStatusInput{ChatID: "c", WorkflowID: "root", Status: "failed"})
	require.Equal(t, "Node build failed: boom", detail)
}

// A read that recovered on its retry is not why a run that later timed out
// failed: the run's own error is what is recorded.
func TestAutomationFailureDoesNotBlameARecoveredAttempt(t *testing.T) {
	detail := ""
	repo := withChatWorkflowStatus{GetChatFunc: func(context.Context, string) (*db.Chat, error) { return &db.Chat{ID: "c"}, nil }, MockWorkflowStatusStore: &MockWorkflowStatusStore{}}
	repoWorkflows := &MockWorkflowRuns{ListRunNodeExecutionsFunc: func(context.Context, string, int) ([]*db.StepExecution, error) {
		return []*db.StepExecution{
			{ID: "second", StepID: "health", ActivityName: "Action", Success: ptr.Of(true)},
			{ID: "first", StepID: "health", ActivityName: "Action", Success: ptr.Of(false),
				ErrorMessage: ptr.Of("integration read failed with HTTP 503; trying once more")},
		}, nil
	}}
	repoRuns := &MockRunRecords{
		SetLaunchEventRunFailureDetailFunc: func(_ context.Context, _, s string) error { detail = s; return nil },
	}
	NewWorkflowStatusActivity(WorkflowStatusDeps{Repo: repo, Triggers: &MockStatusTriggers{}, Runs: repoRuns, Workflows: repoWorkflows}).ensureAutomationFailureMessage(context.Background(),
		WorkflowStatusInput{ChatID: "c", WorkflowID: "root", Status: "failed", Error: "workflow timed out"})
	require.Equal(t, "workflow timed out", detail)
}
