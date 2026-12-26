package launch

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

type admissionStore struct{ WorkflowResolver }

func (admissionStore) GetProjectWorkflowsJSON(context.Context, string) (*string, error) {
	return nil, nil
}
func (admissionStore) GetProjectMachineWorkflowsJSON(context.Context, string, string) (*string, bool, error) {
	return nil, true, nil
}
func (admissionStore) GetUsableWorkflowBySlug(_ context.Context, _, slug string) (*db.WorkflowDraft, error) {
	if slug == "root" {
		return &db.WorkflowDraft{Definition: "name: root\nentry: [child]\nnodes:\n  - {id: child, type: workflow, ref: child}\n"}, nil
	}
	return nil, errors.New("test store unavailable")
}

func TestPlacementChildLookupFailureDoesNotHideMachine(t *testing.T) {
	launcher := &Launcher{reads: admissionStore{}}
	provides := launcher.ProvidesWorkflow(context.Background(), core.TriggerEventKindChatStart, Spec{OwnerUserID: "user", ProjectID: "project", Workflow: "root"})
	require.True(t, provides(context.Background(), "machine"), "a transient child read failure is not a missing dependency")
}

func TestAdmissionChildLookupFailureRemainsRetryable(t *testing.T) {
	_, err := ResolveValidatedRunWorkflow(context.Background(), admissionStore{}, "user", "root", "project")
	var lookup *WorkflowLookupError
	require.ErrorAs(t, err, &lookup, "child store failure must not become a permanent invalid-definition verdict")
	require.Contains(t, lookup.Error(), "test store unavailable")
}
