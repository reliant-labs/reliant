// Copyright (c) 2026 Reliant Labs

package endusers_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/endusers"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

func newService(t *testing.T) (endusers.Service, *storetest.Env) {
	t.Helper()
	env := storetest.New(t)
	return endusers.New(endusers.Deps{Store: store.NewEngineEndUserExtStore(env.ORM)}), env
}

// Resolve creates the end user on first use and returns the same one after,
// and concurrent first uses all resolve to one row.
func TestResolveIsIdempotentAndRaceSafe(t *testing.T) {
	t.Parallel()
	svc, env := newService(t)
	ctx := context.Background()

	const n = 12
	ids := make([]string, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			eu, err := svc.Resolve(ctx, "acme", "cust-1")
			errs[i] = err
			if eu != nil {
				ids[i] = eu.ID
			}
		}()
	}
	wg.Wait()
	for i := range n {
		require.NoError(t, errs[i])
		require.Equal(t, ids[0], ids[i], "every concurrent first use resolves to one end user")
	}
	again, err := svc.Resolve(ctx, "acme", "cust-1")
	require.NoError(t, err)
	require.Equal(t, ids[0], again.ID)
	require.Equal(t, map[string]string{}, again.Metadata)

	var count int
	require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM engine_end_users WHERE org_id = 'acme'`).Scan(&count))
	require.Equal(t, 1, count)
}

// The same external id in two orgs is two end users, and neither org reaches
// the other's.
func TestEndUsersAreUniquePerOrg(t *testing.T) {
	t.Parallel()
	svc, _ := newService(t)
	ctx := context.Background()
	acme, err := svc.Resolve(ctx, "acme", "cust-1")
	require.NoError(t, err)
	globex, err := svc.Resolve(ctx, "globex", "cust-1")
	require.NoError(t, err)
	require.NotEqual(t, acme.ID, globex.ID)

	_, err = svc.Get(ctx, "acme", globex.ID)
	require.True(t, svcerr.IsNotFound(err), "another org's end user is NotFound: %v", err)
	got, err := svc.GetByExternalID(ctx, "acme", "cust-1")
	require.NoError(t, err)
	require.Equal(t, acme.ID, got.ID)
	deleted, err := svc.Delete(ctx, "acme", globex.ID)
	require.NoError(t, err)
	require.False(t, deleted, "an org never deletes another's end user")
	_, err = svc.Get(ctx, "globex", globex.ID)
	require.NoError(t, err)
}

// Upsert creates, replaces, and changes nothing when called again with the
// same end user; its bounds are InvalidArgument.
func TestUpsert(t *testing.T) {
	t.Parallel()
	svc, _ := newService(t)
	ctx := context.Background()
	name := "Ada"
	eu, created, err := svc.Upsert(ctx, "acme", endusers.Upsert{ExternalID: "cust-1", DisplayName: &name, Metadata: map[string]string{"plan": "pro"}})
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, "Ada", *eu.DisplayName)

	again, created, err := svc.Upsert(ctx, "acme", endusers.Upsert{ExternalID: "cust-1", DisplayName: &name, Metadata: map[string]string{"plan": "pro"}})
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, eu.ID, again.ID)
	require.True(t, eu.UpdatedAt.Equal(again.UpdatedAt), "a repeated upsert changes nothing")

	changed, created, err := svc.Upsert(ctx, "acme", endusers.Upsert{ExternalID: "cust-1"})
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, eu.ID, changed.ID)
	require.Nil(t, changed.DisplayName, "unset clears the display name")
	require.Empty(t, changed.Metadata, "empty clears the metadata")
	require.True(t, changed.UpdatedAt.After(eu.UpdatedAt))

	tooMany := map[string]string{}
	for i := range endusers.MaxMetadataKeys + 1 {
		tooMany[fmt.Sprint(i)] = "v"
	}
	long := strings.Repeat("x", endusers.MaxMetadataLen+1)
	for name, in := range map[string]endusers.Upsert{
		"no external id":    {},
		"long external id":  {ExternalID: strings.Repeat("x", endusers.MaxExternalIDLen+1)},
		"long display name": {ExternalID: "c", DisplayName: &long},
		"too many keys":     {ExternalID: "c", Metadata: tooMany},
		"empty key":         {ExternalID: "c", Metadata: map[string]string{"": "v"}},
		"long key":          {ExternalID: "c", Metadata: map[string]string{long: "v"}},
		"long value":        {ExternalID: "c", Metadata: map[string]string{"k": long}},
	} {
		_, _, err := svc.Upsert(ctx, "acme", in)
		require.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "%s: %v", name, err)
	}
}

// List pages an org's end users by external id, and only that org's.
func TestListPages(t *testing.T) {
	t.Parallel()
	svc, _ := newService(t)
	ctx := context.Background()
	for _, id := range []string{"c", "a", "e", "b", "d"} {
		_, err := svc.Resolve(ctx, "acme", id)
		require.NoError(t, err)
	}
	_, err := svc.Resolve(ctx, "globex", "z")
	require.NoError(t, err)

	var got []string
	token := ""
	for pages := 0; ; pages++ {
		require.Less(t, pages, 5)
		rows, next, err := svc.List(ctx, "acme", 2, token)
		require.NoError(t, err)
		for _, r := range rows {
			got = append(got, r.ExternalID)
		}
		if next == "" {
			break
		}
		token = next
	}
	require.Equal(t, []string{"a", "b", "c", "d", "e"}, got)

	_, _, err = svc.List(ctx, "acme", 0, "%%%")
	require.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
	_, _, err = svc.List(ctx, "acme", endusers.MaxPageSize+1, "")
	require.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
}

// A chat started for an end user carries it, every run inserted into that
// chat inherits it, and deleting the end user leaves both, on the chat and
// its runs, which stay.
func TestEndUserAttributionAndDelete(t *testing.T) {
	t.Parallel()
	svc, env := newService(t)
	ctx := context.Background()
	eu, err := svc.Resolve(ctx, "acme", "cust-1")
	require.NoError(t, err)

	now := time.Now().UTC()
	require.NoError(t, store.CreateChat(ctx, env.ORM, &store.Chat{
		ID: "chat-eu", Title: "t", ProjectID: storetest.SeedProjectID, UserID: storetest.SeedUserID,
		CreatedAt: now, UpdatedAt: now, LastActive: now, EndUserID: &eu.ID,
	}))
	require.NoError(t, store.InsertWorkflowIfAbsent(ctx, env.ORM, &core.Workflow{
		ID: "run-eu", ChatID: "chat-eu", WorkflowName: "builtin://agent", Thread: "run-eu", CreatedAt: now,
	}))

	chat, err := store.GetChatRow(ctx, env.ORM, "chat-eu")
	require.NoError(t, err)
	require.Equal(t, eu.ID, *chat.EndUserID)
	run, err := store.LoadWorkflow(ctx, env.ORM, "run-eu")
	require.NoError(t, err)
	require.NotNil(t, run.EndUserID, "a run inherits its chat's end user")
	require.Equal(t, eu.ID, *run.EndUserID)

	deleted, err := svc.Delete(ctx, "acme", eu.ID)
	require.NoError(t, err)
	require.True(t, deleted)
	_, err = svc.Get(ctx, "acme", eu.ID)
	require.True(t, svcerr.IsNotFound(err))

	chat, err = store.GetChatRow(ctx, env.ORM, "chat-eu")
	require.NoError(t, err, "the chat stays")
	require.Equal(t, &eu.ID, chat.EndUserID, "it keeps the id")
	run, err = store.LoadWorkflow(ctx, env.ORM, "run-eu")
	require.NoError(t, err, "the run stays")
	require.Equal(t, &eu.ID, run.EndUserID)
}

// A deleted end user's id is never used again, even when the app creates the
// same external_id once more: what still names it (an attachment's
// end_user_id) matches no one.
func TestADeletedEndUsersIDIsNeverUsedAgain(t *testing.T) {
	t.Parallel()
	svc, _ := newService(t)
	ctx := context.Background()
	seen := map[string]bool{}
	for _, create := range []func() (*core.EndUser, error){
		func() (*core.EndUser, error) { return svc.Resolve(ctx, "acme", "cust-1") },
		func() (*core.EndUser, error) { return svc.Resolve(ctx, "acme", "cust-1") },
		func() (*core.EndUser, error) {
			eu, _, err := svc.Upsert(ctx, "acme", endusers.Upsert{ExternalID: "cust-1"})
			return eu, err
		},
	} {
		eu, err := create()
		require.NoError(t, err)
		require.False(t, seen[eu.ID], "the id of a deleted end user came back")
		seen[eu.ID] = true
		deleted, err := svc.Delete(ctx, "acme", eu.ID)
		require.NoError(t, err)
		require.True(t, deleted)
	}
}
