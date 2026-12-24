// Copyright (c) 2025 Reliant Labs
package writeledger_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
)

func TestLinearIdentifierResolutionFailureDoesNotSendWrite(t *testing.T) {
	for _, actionID := range []string{"comment.create", "issue.update"} {
		for _, tc := range []struct {
			name   string
			result *httpaction.Result
			err    error
		}{
			{name: "transport", err: errors.New("read unavailable")},
			{name: "provider", result: &httpaction.Result{IsError: true, Content: "issue not found"}},
			{name: "missing result"},
			{name: "invalid UUID", result: &httpaction.Result{Data: map[string]any{"id": "ENG-42"}}},
		} {
			t.Run(actionID+"/"+tc.name, func(t *testing.T) {
				runner := &fakeRunner{result: tc.result, err: tc.err}
				// Resolution must fail before any recorder collaborator is used.
				rec := writeledger.New(writeledger.Deps{
					Store: nil, Runs: nil, Workflows: nil, PRLinks: nil, Now: nil,
				})
				m := &reliantv1.IntegrationManifest{Id: "linear", Actions: []*reliantv1.ActionSpec{{Id: "issue.get"}}}
				res, err := rec.Wrap(runner).RunAuthenticated(context.Background(), m, action(actionID, true),
					map[string]any{"issue_id": "ENG-42", "connection": "workspace-a"}, nil, httpaction.CallSite{})
				require.True(t, err != nil || (res != nil && res.IsError))
				assert.Equal(t, 1, runner.calls, "only the read is sent; no ledger or write is attempted")
			})
		}
	}
}
