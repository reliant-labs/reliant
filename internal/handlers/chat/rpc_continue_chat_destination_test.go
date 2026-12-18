package chat

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/stretchr/testify/require"
)

func TestContinueChatInProjectRejectsGeneralChatDestination(t *testing.T) {
	f := newMoveFixture(t)
	sourceProject, sourceWorktree := f.project(moveUser, "source")
	foreignProject, _ := f.project("other-user", "foreign")
	sourceID := f.chat(sourceProject, sourceWorktree, nil)
	_, err := f.repo.ORM().Bun().NewRaw(`UPDATE chats SET general_chat = true WHERE id = ?`, sourceID).Exec(f.ctx)
	require.NoError(t, err)
	_, err = f.repo.ORM().Bun().NewRaw(`UPDATE projects SET system_general_chat = true WHERE id IN (?, ?)`, sourceProject, foreignProject).Exec(f.ctx)
	require.NoError(t, err)

	for _, tc := range []struct {
		name    string
		project string
		code    connect.Code
	}{
		{"owned backing project", sourceProject, connect.CodeFailedPrecondition},
		{"foreign backing project", foreignProject, connect.CodeNotFound},
		{"missing project", uuid.NewString(), connect.CodeNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := uuid.NewString()
			_, err := f.service.ContinueChatInProject(f.ctx, connect.NewRequest(&pb.ContinueChatInProjectRequest{ChatId: sourceID, ProjectId: tc.project, ContinuationId: &id}))
			requireCode(t, err, tc.code)
			_, err = store.GetChat(f.ctx, f.repo.ORM(), id)
			require.Error(t, err, "a refused destination must not create a chat")
		})
	}
}
