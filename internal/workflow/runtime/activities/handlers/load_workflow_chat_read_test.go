// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dbconn"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// failingChatReads is a load's store whose chat read fails.
type failingChatReads struct {
	LoadWorkflowStore
	err error
}

func (f failingChatReads) GetChat(context.Context, string) (*core.Chat, error) { return nil, f.err }

// A root load fails when its chat could not be read, and goes on when there is
// no chat to read, unless it reads launches and has no chat id. A later load
// goes on either way.
func TestLoadWorkflowActivity_ChatRead(t *testing.T) {
	t.Parallel()
	repo := db.NewTestRepo(t)
	defer repo.Close()
	ctx := context.Background()
	store := catalogpintest.Repo(t, repo)
	down := errors.New("database unavailable")
	broken := NewLoadWorkflowActivity(failingChatReads{LoadWorkflowStore: store, err: down}, workspaceRowsOf(repo))
	missing := "chat-" + uuid.NewString()

	for name, tc := range map[string]struct {
		load  *LoadWorkflowActivity
		input LoadWorkflowInput
		fails bool
	}{
		"the read fails":               {load: broken, input: LoadWorkflowInput{ChatID: missing, Root: true}, fails: true},
		"the read fails, a later load": {load: broken, input: LoadWorkflowInput{ChatID: missing}},
		"no chat id, no launch reader": {load: broken, input: LoadWorkflowInput{Root: true}},
		"no repository":                {load: NewLoadWorkflowActivity(nil, nil), input: LoadWorkflowInput{ChatID: missing, Root: true}},
		"a chat that does not exist":   {load: NewLoadWorkflowActivity(store, workspaceRowsOf(repo)), input: LoadWorkflowInput{ChatID: missing, Root: true}},
	} {
		tc.input.WorkflowName = "builtin://agent"
		out, err := tc.load.Execute(ctx, tc.input)
		if tc.fails {
			require.ErrorIs(t, err, down, name)
			continue
		}
		require.NoError(t, err, name)
		assert.NotEmpty(t, out.WorkflowJSON, name)
	}
}

// In a worker, which reads launches, a root load with no chat id fails for
// good: nothing says how its run was launched.
func TestLoadWorkflowActivity_ARootLoadWithNoChatID(t *testing.T) {
	t.Parallel()
	repo := db.NewTestRepo(t)
	defer repo.Close()
	load := NewLoadWorkflowActivity(catalogpintest.Repo(t, repo), workspaceRowsOf(repo)).WithLaunchEvents(&faultyLaunches{})

	_, err := load.Execute(context.Background(), LoadWorkflowInput{WorkflowName: "builtin://agent", Root: true})

	require.ErrorIs(t, err, authz.ErrLimitNotSaid)
	var app *temporal.ApplicationError
	require.ErrorAs(t, err, &app)
	assert.True(t, app.NonRetryable())
}

// spoken is what an activity's error says once the runtime writes it for
// Temporal: the words of every layer errors.Unwrap reaches.
func spoken(err error) string {
	var said []string
	for ; err != nil; err = errors.Unwrap(err) {
		said = append(said, err.Error())
	}
	return strings.Join(said, "\n")
}

// A read that failed says what was not read and never what the database said,
// and the runtime still knows the database did not answer.
func TestAFailedReadDoesNotQuoteTheDatabase(t *testing.T) {
	t.Parallel()
	repo := db.NewTestRepo(t)
	defer repo.Close()
	down := &pgconn.PgError{Code: "57P01", Message: "terminating connection to db-host"}
	load := NewLoadWorkflowActivity(failingChatReads{LoadWorkflowStore: catalogpintest.Repo(t, repo), err: down}, workspaceRowsOf(repo))
	_, rootErr := load.Execute(context.Background(), LoadWorkflowInput{WorkflowName: "builtin://agent", ChatID: "chat-1", Root: true})

	for name, err := range map[string]error{
		"the root load's chat read": rootErr,
		"the launch read of a step": fmt.Errorf("action node n: %w", launchReadError{cause: down}),
	} {
		require.ErrorIs(t, err, down, name)
		assert.NotContains(t, spoken(err), "db-host", name)
		assert.True(t, dbconn.Unavailable(err), name)
	}
}
