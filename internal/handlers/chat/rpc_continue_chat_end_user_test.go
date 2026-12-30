package chat

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/stretchr/testify/require"
)

// A chat that acts for an end user is not continued in a project: nothing is
// written, and the refusal says why.
func TestContinueChatInProjectRefusesAnEndUsersChat(t *testing.T) {
	f := newMoveFixture(t)
	sourceProject, sourceWorktree := f.project(moveUser, "source")
	destination, _ := f.project(moveUser, "destination")
	sourceID := f.chat(sourceProject, sourceWorktree, nil)
	endUser := uuid.NewString()
	_, err := f.repo.ORM().Bun().NewRaw(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES (?, 'o1', ?)`, endUser, endUser).Exec(f.ctx)
	require.NoError(t, err)
	_, err = f.repo.ORM().Bun().NewRaw(`UPDATE chats SET general_chat = true, end_user_id = ? WHERE id = ?`, endUser, sourceID).Exec(f.ctx)
	require.NoError(t, err)
	continuationID := uuid.NewString()

	_, err = f.service.ContinueChatInProject(f.ctx, connect.NewRequest(&pb.ContinueChatInProjectRequest{ChatId: sourceID, ProjectId: destination, ContinuationId: &continuationID}))

	requireCode(t, err, connect.CodeFailedPrecondition)
	require.ErrorContains(t, err, "not available for a chat that acts for an end user")
	var chats int
	require.NoError(t, f.repo.ORM().Bun().NewRaw(`SELECT count(*) FROM chats WHERE id = ? OR project_id = ?`, continuationID, destination).Scan(f.ctx, &chats))
	require.Zero(t, chats)
}
