// Copyright (c) 2026 Reliant Labs
package usercmd

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/featuregate"
	handler "github.com/reliant-labs/reliant/internal/handlers/work"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/work"
)

type oneOrg struct{}

func (oneOrg) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	return userID == "user-me" && orgID == "org-acme", true, nil
}

func (oneOrg) ResolveEntitledOrgs(context.Context, string) ([]string, error) {
	return []string{"org-acme"}, nil
}

// TestTaskAgainstTheRealService runs the commands over the real handlers,
// domain and Postgres, as the server sees a CLI login: an rlat_ access token
// bound to one organization.
func TestTaskAgainstTheRealService(t *testing.T) {
	env := storetest.New(t)
	domain, err := work.New(work.Deps{DB: env.ORM, Gate: featuregate.NewEntitled(oneOrg{}, oneOrg{}), Membership: oneOrg{}})
	require.NoError(t, err)
	svc, err := handler.New(handler.Deps{
		Logger: slog.Default(), Config: &config.Config{}, Domain: domain,
		Notifications: &configv1.NotificationsConfig{AppUrl: "https://app.example.test"},
	})
	require.NoError(t, err)
	cliLogin := connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			ctx = auth.WithCredential(auth.WithUser(ctx, "user-me", "user", ""), auth.CredentialAccessToken)
			ctx = auth.WithMachineToken(ctx, &fat.Principal{TokenID: "tok", OrgID: "org-acme", ActingUserID: "user-me"})
			return next(authz.WithMembership(ctx, oneOrg{}), req)
		}
	})
	path, h := reliantv1connect.NewWorkServiceHandler(svc, connect.WithInterceptors(cliLogin))
	serveTasks(t, path, h)

	run := func(args ...string) string {
		t.Helper()
		stdout, stderr, err := execute(t, args...)
		require.NoError(t, err, stderr)
		return stdout
	}
	refused := func(want string, args ...string) {
		t.Helper()
		_, _, err := execute(t, args...)
		require.Error(t, err)
		assert.Contains(t, err.Error(), want)
	}
	const inApp = "only a person can do this, and the CLI acts as an agent. Do it in the app: https://app.example.test/o/org-acme/tasks"

	created := run("task", "create", "--title", "Export invoices", "--priority", "high", "--assignee", "me")
	assert.Equal(t, "Created T-1 in organization org-acme. It is in Triage: someone accepts it in the app: https://app.example.test/o/org-acme/tasks/1\n", created)
	run("task", "create", "--title", "Second")

	assert.Contains(t, run("task", "list", "--assignee", "me"), "Export invoices")
	assert.Contains(t, run("task", "show", "T-1"), "Lane:          Triage (triage)")

	// What only a person may do.
	refused("moving T-1 to Ready: "+inApp+"/1", "task", "move", "T-1", "Ready")
	run("task", "wait", "add", "T-1", "--person", "any", "--note", "Which currency?")
	refused("clearing T-1's wait: "+inApp+"/1", "task", "wait", "clear", "T-1")

	// Compare-and-set.
	run("task", "edit", "T-1", "--done-when", "It matches")
	refused("T-1 changed since it was read", "task", "edit", "T-1", "--title", "Late", "--version", "1")
	assert.NotContains(t, run("task", "show", "T-1"), "Late")

	run("task", "wait", "add", "T-1", "--on", "T-2")
	assert.Equal(t, "Cleared T-1's wait on T-2\n", run("task", "wait", "clear", "T-1", "T-2"))
	run("task", "comment", "T-1", "Reproduced.")
	run("task", "link", "T-1", "acme/app#7")
	run("task", "link", "T-1", "T-2")
	shown := run("task", "show", "T-1")
	assert.Contains(t, shown, "Reproduced.")
	assert.Contains(t, shown, "task T-2")
	run("task", "unlink", "T-1", "T-2")
	run("task", "unlink", "T-1", "acme/app#7")
	assert.NotContains(t, run("task", "show", "T-1"), "Links:")

	var goal struct {
		Goal struct {
			ID string `json:"id"`
		} `json:"goal"`
	}
	require.NoError(t, json.Unmarshal([]byte(run("task", "goal", "create", "--title", "Launch", "--due", "2027-03-31", "--json")), &goal))
	run("task", "edit", "T-1", "--goal", "launch")
	run("task", "goal", "edit", "Launch", "--description", "Invoices.", "--owner", "me")
	assert.Contains(t, run("task", "goal", "show", goal.Goal.ID), "0 of 1 done")
	assert.Contains(t, run("task", "list", "--goal", "Launch"), "Export invoices")
	assert.Contains(t, run("task", "lanes"), "Shipping")

	refused("tasks are not available in organization org-globex", "task", "list", "--org", "org-globex")
}
