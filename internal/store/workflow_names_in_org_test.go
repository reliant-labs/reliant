// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// RootWorkflowNamesInOrg names only root runs of the org asked about: a
// child run, another org's run and an unknown id get no entry, however many
// ids one call names.
func TestRootWorkflowNamesInOrg(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedChat(t, env, "chat-a")
	seedChat(t, env, "chat-b")
	for _, w := range []*core.Workflow{
		newWorkflow("root-a", "chat-a", nil, core.Completed(), l2Base),
		newWorkflow("child-a", "chat-a", ptr("root-a"), core.Completed(), l2Base),
		newWorkflow("root-b", "chat-b", nil, core.Completed(), l2Base),
	} {
		w.WorkflowName = "wf-" + w.ID
		require.NoError(t, store.InsertWorkflowIfAbsent(ctx, env.ORM, w))
	}
	_, err := env.ORM.Bun().NewRaw(`UPDATE workflows SET org_id = CASE chat_id WHEN 'chat-a' THEN 'org-a' ELSE 'org-b' END`).Exec(ctx)
	require.NoError(t, err)

	ids := make([]string, 0, 2503)
	for i := 0; i < 2500; i++ {
		ids = append(ids, fmt.Sprintf("missing-%d", i))
	}
	ids = append(ids, "child-a", "root-b", "root-a") // past the first batches

	got, err := store.RootWorkflowNamesInOrg(ctx, env.ORM, "org-a", ids)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"root-a": "wf-root-a"}, got)

	got, err = store.RootWorkflowNamesInOrg(ctx, env.ORM, "org-b", ids)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"root-b": "wf-root-b"}, got)

	got, err = store.RootWorkflowNamesInOrg(ctx, env.ORM, "", ids)
	require.NoError(t, err)
	assert.Empty(t, got, "no org matches nothing")

	got, err = store.RootWorkflowNamesInOrg(ctx, env.ORM, "org-a", nil)
	require.NoError(t, err)
	assert.Empty(t, got)
}
