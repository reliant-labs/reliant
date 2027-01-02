// Copyright (c) 2026 Reliant Labs
package light_tool

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// appRows is a person with one project: the apps its repositories record and
// those linked to it.
type appRows struct {
	*StubRows
	linked []string
}

func (r appRows) ListProjectHostedAppLinks(context.Context, []string) ([]core.ProjectHostedAppLink, error) {
	var links []core.ProjectHostedAppLink
	for _, app := range r.linked {
		links = append(links, core.ProjectHostedAppLink{AppName: app})
	}
	return links, nil
}

// The chat's tools name its project's linked apps, after the forge name and
// the apps its repositories record. The first is the default.
func TestForgeAppsIncludeTheLinkedOnes(t *testing.T) {
	name := "shop"
	for _, tc := range []struct {
		title            string
		forgeName        *string
		recorded, linked []string
		apps             []string
	}{
		{title: "a linked app alone", linked: []string{"shop"}, apps: []string{"shop"}},
		{title: "after the recorded ones", recorded: []string{"api"}, linked: []string{"api", "blog"}, apps: []string{"api", "blog"}},
		{title: "after the forge name", forgeName: &name, linked: []string{"blog"}, apps: []string{"shop", "blog"}},
	} {
		t.Run(tc.title, func(t *testing.T) {
			rows := appRows{StubRows: &StubRows{
				ListRepoForgeAppsByProjectFunc: func(context.Context, string) ([]core.RepoForgeApp, error) {
					var apps []core.RepoForgeApp
					for _, app := range tc.recorded {
						apps = append(apps, core.RepoForgeApp{Name: app})
					}
					return apps, nil
				},
				ListProjectsFunc: func(context.Context, core.ProjectFilters) ([]*core.Project, error) { return nil, nil },
			}, linked: tc.linked}
			s := &Service{deps: Deps{Logger: slog.New(slog.DiscardHandler), Rows: rows}}
			sc := scope{userID: "u1"}
			s.readForgeApps(t.Context(), &sc, &core.Project{ID: "p1", ForgeProjectName: tc.forgeName})
			assert.Equal(t, tc.apps, sc.forgeApps)
			assert.Equal(t, tc.apps[0], sc.forgeApp)
		})
	}
}
