// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"fmt"

	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/schema"
	"github.com/reliant-labs/reliant/internal/workflow/stopreason"
)

// FetchThreadResultInput is the input for fetching the final result from a child thread
type FetchThreadResultInput struct {
	ChatID string `json:"chat_id" reliant:"-"`
	Thread string `json:"thread"`
	// StopReason is why the agent's last turn ended (package stopreason),
	// empty when its workflow does not say.
	StopReason string `json:"stop_reason,omitempty"`
}

// FetchThreadResultOutput contains the final assistant response from a child thread
type FetchThreadResultOutput struct {
	Content string `json:"content"`
	IsError bool   `json:"is_error"`
}

// FetchThreadResultActivity fetches the final assistant message from a child thread
type FetchThreadResultActivity struct {
	threads *threads.Service
}

// NewFetchThreadResultActivity creates a new FetchThreadResultActivity
func NewFetchThreadResultActivity(threads *threads.Service) *FetchThreadResultActivity {
	return &FetchThreadResultActivity{threads: threads}
}

// Name returns the activity name for registration
func (a *FetchThreadResultActivity) Name() string {
	return "FetchThreadResult"
}

// DisplayName returns human-readable name for UI
func (a *FetchThreadResultActivity) DisplayName() string {
	return "Fetch Thread Result"
}

// Description returns what the activity does
func (a *FetchThreadResultActivity) Description() string {
	return "Fetch the final assistant response from a child thread"
}

// Category returns the activity category for UI grouping
func (a *FetchThreadResultActivity) Category() schema.ActivityCategory {
	return schema.CategoryMessageProcessing
}

// Execute fetches the final assistant response from a child thread
func (a *FetchThreadResultActivity) Execute(ctx context.Context, input FetchThreadResultInput) (FetchThreadResultOutput, error) {
	logger := activity.GetLogger(ctx)
	logger.Debug("[FetchThreadResult] Fetching result from child thread",
		"chatID", input.ChatID,
		"thread", input.Thread)

	result, err := a.threads.LastAssistantMessage(ctx, input.Thread)
	if err != nil {
		return FetchThreadResultOutput{
			Content: fmt.Sprintf("Failed to fetch thread messages: %v", err),
			IsError: true,
		}, nil
	}
	// Before the thread is read for an answer: whatever it holds, the agent did
	// not get to finish, and its parent has to know that asking again is no help.
	if input.StopReason == stopreason.Refused {
		return FetchThreadResultOutput{Content: refusedAgentReport(result), IsError: true}, nil
	}
	if !result.Found {
		return FetchThreadResultOutput{
			Content: "No assistant response found in child thread",
			IsError: true,
		}, nil
	}

	// An agent whose last assistant message carried no text has not reported.
	//
	// This is the shape a truncated run leaves behind: the thread's final
	// assistant message is tool-call-only (block_type=tool_use, content NULL),
	// so joinTextBlocks returns "" — the agent was still working when it
	// stopped. Saying "completed but produced no text response" with
	// IsError:false told the parent the child had finished cleanly and simply
	// had nothing to say, which is how a spawn killed mid-edit was reported as
	// a success whose result was that sentence (chat
	// 7da3935c-97ec-4843-af78-c3807fe336cb, thread 5e3fe370).
	//
	// The `!result.Found` branch above already treats "no assistant message"
	// as an error; "an assistant message with nothing in it" is the same
	// answer to the same question — the parent cannot act on either — so it
	// reports the same way. The wording says what the parent can actually do
	// about it, since this text IS the tool result the parent reads.
	if result.Content == "" && !result.CalledTools {
		return FetchThreadResultOutput{
			Content: "Agent stopped without reporting a result. Its last turn ended after reasoning, " +
				"with no answer and no tool call" + stopReasonClause(input.StopReason) + ". Check the thread for the work it " +
				"completed, and re-spawn or resume it if the task is unfinished.",
			IsError: true,
		}, nil
	}
	if result.Content == "" {
		return FetchThreadResultOutput{
			Content: "Agent stopped without reporting a result. Its last action was a tool " +
				"call, so it was still working — this usually means the run was cut short " +
				"rather than finished. Check the thread for the work it completed, and " +
				"re-spawn or resume it if the task is unfinished.",
			IsError: true,
		}, nil
	}

	content := result.Content

	if result.Warning != "" {
		content = fmt.Sprintf("[WORKFLOW_WARNING] %s\n\nLast response before warning:\n%s", result.Warning, content)
		logger.Info("[FetchThreadResult] Found warning message in thread",
			"chatID", input.ChatID,
			"thread", input.Thread,
			"warning", result.Warning)
		return FetchThreadResultOutput{
			Content: content,
			IsError: true,
		}, nil
	}

	// A turn that produced nothing saves no message, so the last one is from
	// before the input the agent was given. It is no answer to that input. An
	// agent stopped at its turn limit ended on tool_use: its message is that turn's.
	if result.Unanswered && input.StopReason != stopreason.ToolUse {
		return FetchThreadResultOutput{
			Content: "Agent stopped without reporting a result. Its last turn produced nothing" + stopReasonClause(input.StopReason) +
				", so it did not answer the input it was last given; what it wrote before that is in its thread and is not repeated " +
				"here as an answer. Check the thread for the work it completed, and re-spawn or resume it if the task is unfinished.",
			IsError: true,
		}, nil
	}

	logger.Debug("[FetchThreadResult] Successfully fetched result",
		"chatID", input.ChatID,
		"thread", input.Thread,
		"contentLength", len(content))

	return FetchThreadResultOutput{
		Content: content,
		IsError: false,
	}, nil
}

// refusedAgentReport tells a parent that the model provider declined its
// agent's last turn, and what is left to do about it. Text the turn produced
// before it was declined is passed on as that; an earlier message is not.
func refusedAgentReport(last threads.LastAssistantMessageResult) string {
	report := "The model provider's safety system declined this agent's last turn, so the agent stopped without finishing. " +
		"Resuming it with the same history will probably be declined again: do not retry it, and do not send the same work again in other words. " +
		"If the work is legitimate and differs from what was declined, start a fresh agent with a narrower task; otherwise give it to a person. " +
		"What the agent completed before is in its thread."
	if last.Found && !last.Unanswered && last.Content != "" {
		report += "\n\nWhat it had written when it was stopped:\n" + last.Content
	}
	return report
}

// stopReasonClause says why a turn ended, where the reason explains an answer
// that never came.
func stopReasonClause(reason string) string {
	switch reason {
	case stopreason.Truncated:
		return " (it reached the model's output limit)"
	case stopreason.Error:
		return " (the provider ended it with an error, or for a reason not recognized)"
	default:
		return ""
	}
}
