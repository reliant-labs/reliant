// Copyright (c) 2026 Reliant Labs
package workersetup

import (
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

// phoneTitleWaits are the waits before each look at what was said: three
// minutes in all. No one tells the server that a call ended, so the last look
// takes whatever there is.
var phoneTitleWaits = []time.Duration{0, 10 * time.Second, 20 * time.Second, 30 * time.Second, time.Minute, time.Minute}

// TitlePhoneChatWorkflow names a phone chat by the first things the person said
// in it, once that is enough to go by (handlers.TitlePhoneChatActivity). The
// api-server starts it on the person's first line.
//
// A look that fails is not repeated: the next one is the next try. While the chat
// cannot be named it keeps the title the app gave it: "Voice call" and the date
// say more than half a spoken sentence would, which is what an ordinary chat
// falls back to. The person's next line after the last look starts another run,
// until the model has been asked core.MaxPhoneChatTitleAsks times.
func TitlePhoneChatWorkflow(ctx workflow.Context, job core.PhoneChatTitleJob) error {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 1},
	})
	for i, wait := range phoneTitleWaits {
		if wait > 0 {
			if err := workflow.Sleep(ctx, wait); err != nil {
				return err
			}
		}
		input := handlers.TitlePhoneChatInput{ChatID: job.ChatID, Placeholder: job.Placeholder, Last: i == len(phoneTitleWaits)-1}
		var out handlers.TitlePhoneChatOutput
		if err := workflow.ExecuteActivity(ctx, handlers.TitlePhoneChatActivityName, input).Get(ctx, &out); err != nil {
			workflow.GetLogger(ctx).Warn("Phone chat could not be named; it keeps the app's title for now", "error", err, "chatID", job.ChatID)
			continue
		}
		if out.Done {
			return nil
		}
	}
	return nil
}
