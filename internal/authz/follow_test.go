// Copyright (c) 2026 Reliant Labs

package authz

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// A new chat follows its project only when every condition holds; each row
// breaks one of them and the chat is private.
func TestNewChatVisibility(t *testing.T) {
	acme, globex, id := "acme", "globex", "x"
	project := func(pid string, mutate func(*core.Project)) *core.Project {
		p := &core.Project{ID: pid, UserID: "bob", OrgID: &acme, Visibility: core.VisibilityOrg}
		if mutate != nil {
			mutate(p)
		}
		return p
	}
	for name, tc := range map[string]struct {
		change  func(c *NewChat)
		ctx     func(context.Context) context.Context
		follows bool
	}{
		"every condition holds":                 {follows: true},
		"the switch is off":                     {change: func(c *NewChat) { c.Allowed = false }},
		"the start did not ask":                 {change: func(c *NewChat) { c.Requested = false }},
		"not an ordinary chat start":            {change: func(c *NewChat) { c.OrdinaryStart = false }},
		"a general chat":                        {change: func(c *NewChat) { c.General = true }},
		"an end user's chat":                    {change: func(c *NewChat) { c.EndUserID = &id }},
		"an Engine app's chat":                  {change: func(c *NewChat) { c.EngineAppID = &id }},
		"the chat has no org":                   {change: func(c *NewChat) { c.OrgID = nil }},
		"the chat is another org's":             {change: func(c *NewChat) { c.OrgID = &globex }},
		"no projects":                           {change: func(c *NewChat) { c.ProjectIDs, c.Projects = nil, nil }},
		"the project is private":                {change: func(c *NewChat) { c.Projects[0].Visibility = core.VisibilityPrivate }},
		"the project is another org's":          {change: func(c *NewChat) { c.Projects[0].OrgID = &globex }},
		"the project has no org":                {change: func(c *NewChat) { c.Projects[0].OrgID = nil }},
		"the project is scheduled for deletion": {change: func(c *NewChat) { at := time.Now(); c.Projects[0].DeleteAfter = &at }},
		"an attached project is private":        {change: func(c *NewChat) { c.Projects[1].Visibility = core.VisibilityPrivate }},
		"an attached project was not read":      {change: func(c *NewChat) { c.Projects = c.Projects[:1] }},
		"software's credential": {ctx: func(ctx context.Context) context.Context {
			return WithCredentialKind(ctx, CredentialKindSoftware)
		}},
		"an unclassified credential": {ctx: func(ctx context.Context) context.Context {
			return WithCredentialKind(ctx, CredentialKindUnknown)
		}},
	} {
		c := NewChat{
			Allowed: true, Requested: true, OrdinaryStart: true, OrgID: &acme,
			ProjectIDs: []string{"p1", "p2"}, Projects: []*core.Project{project("p1", nil), project("p2", nil)},
		}
		if tc.change != nil {
			tc.change(&c)
		}
		ctx := WithCredentialKind(context.Background(), CredentialKindPerson)
		if tc.ctx != nil {
			ctx = tc.ctx(ctx)
		}
		want := core.VisibilityPrivate
		if tc.follows {
			want = core.VisibilityProject
		}
		if got := NewChatVisibility(ctx, c); got != want {
			t.Errorf("%s: NewChatVisibility %q, want %q", name, got, want)
		}
	}
}
