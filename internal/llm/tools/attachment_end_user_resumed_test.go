// Copyright (c) 2026 Reliant Labs

package tools

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/videojobs"
)

// A render resumed by the same call after its end user was deleted is stored
// for them or not at all.
func TestGenerateVideo_AResumedRenderIsStoredForItsEndUser(t *testing.T) {
	t.Parallel()
	for name, deleted := range map[string]bool{"the end user stays": false, "the end user is deleted before the resume": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newEndUserRun(t)
			jobs := newFakeVideoJobs()
			require.NoError(t, jobs.Create(context.Background(), &videojobs.Job{
				ToolCallID: "tc-resumed", UserID: "test-user", ChatID: r.chat, Driver: "gemini", ModelID: "veo-3.1-generate",
				APIModel: "veo-3.1-generate-preview", ProviderJob: "operations/already-running", State: videojobs.StateSubmitted,
			}))
			generator := &fakeVideoGenerator{caps: veoCaps()}
			tool := newVideoTool(nil, jobs, generator)
			tool.repo = rowreads.WithRepo(r.repo)
			call := r.call("tc-resumed")
			if deleted {
				r.deleteEndUser()
			}

			_, err := tool.Execute(call, GenerateVideoParams{Prompt: "a red ball bouncing, single continuous shot"})
			require.NoError(t, err)
			require.Zero(t, generator.submits, "a resume never submits")
			if !deleted {
				require.Equal(t, []string{r.endUser}, r.storedFor())
				return
			}
			r.requireTheEndUsersOrNothing()
		})
	}
}
