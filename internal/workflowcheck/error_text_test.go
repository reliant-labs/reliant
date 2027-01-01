// Copyright (c) 2026 Reliant Labs
package workflowcheck

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/triggers/triggerspec"
)

// Not parallel: it captures the process's log.
func TestOpen_LogsNoEndUsersWords(t *testing.T) {
	const words = "please cancel my order"
	for whose, marked := range map[string]bool{"an end user's run": true, "the owner's run": false} {
		t.Run(whose, func(t *testing.T) {
			var logs strings.Builder
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })
			payload := map[string]any{"summary": words}
			runevents.MarkEndUserRun(payload, marked)

			err := New(Deps{Store: nil, GitHub: nil, RunURL: nil}).Open(context.Background(), Firing{
				Workflow: &reliantv1.Workflow{Check: &reliantv1.WorkflowCheck{Name: "review",
					Repository: "{{ timestamp(trigger.payload.summary) }}", HeadSha: "abc"}},
				Trigger: &core.Trigger{ID: "t"},
				Event:   &core.TriggerEvent{ID: "e", Payload: payload},
				Scope:   triggerspec.Scope{Trigger: map[string]any{"payload": payload}},
			})

			require.NoError(t, err)
			require.NotEmpty(t, logs.String())
			assert.Equal(t, !marked, strings.Contains(logs.String(), words), logs.String())
		})
	}
}
