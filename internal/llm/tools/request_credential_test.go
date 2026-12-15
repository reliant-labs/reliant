package tools

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/db"
)

type fakeSecretRequester struct {
	got []SecretRequest
	err error
}

func (f *fakeSecretRequester) RequestSecret(_ context.Context, in SecretRequest) (SecretRequestFiled, error) {
	f.got = append(f.got, in)
	if f.err != nil {
		return SecretRequestFiled{}, f.err
	}
	return SecretRequestFiled{RequestID: "cr-1", Created: true, Status: "pending", ExpiresAt: time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)}, nil
}

func runRequestCredential(t *testing.T, f *fakeSecretRequester, orgID, input string) ToolResponse {
	t.Helper()
	chat := &db.Chat{ID: "chat", UserID: "owner", ProjectID: "proj-1"}
	if orgID != "" {
		chat.OrgID = &orgID
	}
	var requester SecretRequester
	if f != nil {
		requester = f
	}
	tool := NewRequestCredentialTool(triggerCallerStore{chat: chat}, requester)
	resp, err := tool.Run(machineToolCtx(automationpolicy.Execution{}), ToolCall{ID: "call", Name: ToolRequestCredential, Input: input})
	require.NoError(t, err)
	return resp
}

// The request is filed as the chat's owner in the chat's org and project,
// whatever the model says: it names only what is asked.
func TestRequestCredentialFilesAsTheChatsOwner(t *testing.T) {
	f := &fakeSecretRequester{}
	resp := runRequestCredential(t, f, "org-1",
		`{"environment":"reliant/prod","secret_name":"ATTIO_SECRET","workflow_path":".reliant/workflows/crm-sync.yaml","hosts":["api.attio.com"],"reason":"CRM sync"}`)
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "Filed request cr-1")
	require.Contains(t, resp.Content, "nothing was granted yet")
	require.Equal(t, []SecretRequest{{
		UserID: "owner", OrgID: "org-1", ChatID: "chat", ProjectID: "proj-1",
		Environment: "reliant/prod", SecretName: "ATTIO_SECRET", WorkflowPath: ".reliant/workflows/crm-sync.yaml",
		Hosts: []string{"api.attio.com"}, Reason: "CRM sync",
	}}, f.got)
}

func TestRequestCredentialRefusals(t *testing.T) {
	both := `{"environment":"e/p","secret_name":"X","workflow_id":"wf","workflow_path":"a.yaml","hosts":["h.example"]}`
	f := &fakeSecretRequester{}
	resp := runRequestCredential(t, f, "org-1", both)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "exactly one workflow")

	one := `{"environment":"e/p","secret_name":"X","workflow_id":"wf","hosts":["h.example"]}`
	resp = runRequestCredential(t, f, "", one)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "no organization")
	require.Empty(t, f.got)

	resp = runRequestCredential(t, nil, "org-1", one)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "not available here")

	f.err = svcerr.NotFound("environment")
	resp = runRequestCredential(t, f, "org-1", one)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "not filed")

	f.err = svcerr.Internal("db exploded with secret details")
	resp = runRequestCredential(t, f, "org-1", one)
	require.True(t, resp.IsError)
	require.NotContains(t, resp.Content, "exploded")
}
