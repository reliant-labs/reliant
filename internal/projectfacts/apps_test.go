// Copyright (c) 2026 Reliant Labs
package projectfacts

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
)

type fakeAppsStore struct {
	recorded, linked       []string
	recordedErr, linkedErr error
	// holders is the project that holds each app's link, by app name.
	holders   map[string]string
	holderErr error
}

func (f fakeAppsStore) OrgAppProject(_ context.Context, orgID, appName string) (string, error) {
	if orgID != "org-1" {
		return "", fmt.Errorf("asked of org %q", orgID)
	}
	return f.holders[appName], f.holderErr
}

func (f fakeAppsStore) ListRepoForgeAppsByProject(context.Context, string) ([]core.RepoForgeApp, error) {
	var out []core.RepoForgeApp
	for _, name := range f.recorded {
		out = append(out, core.RepoForgeApp{Name: name})
	}
	return out, f.recordedErr
}

func (f fakeAppsStore) ListProjectHostedAppLinks(context.Context, []string) ([]core.ProjectHostedAppLink, error) {
	var out []core.ProjectHostedAppLink
	for _, name := range f.linked {
		out = append(out, core.ProjectHostedAppLink{AppName: name})
	}
	return out, f.linkedErr
}

func TestProjectApps(t *testing.T) {
	down := errors.New("down")
	for name, tc := range map[string]struct {
		forgeName string
		store     fakeAppsStore
		names     []string
		def       string
		choice    string
		failed    bool
	}{
		"no apps":                       {},
		"the forge name alone":          {forgeName: "shop", names: []string{"shop"}, def: "shop"},
		"one linked app":                {store: fakeAppsStore{linked: []string{"shop"}}, names: []string{"shop"}, def: "shop"},
		"one recorded app":              {store: fakeAppsStore{recorded: []string{"shop"}}, names: []string{"shop"}, def: "shop"},
		"one app recorded and linked":   {store: fakeAppsStore{recorded: []string{"shop"}, linked: []string{"shop"}}, names: []string{"shop"}, def: "shop"},
		"a blank name is no forge name": {forgeName: " ", store: fakeAppsStore{linked: []string{"shop"}}, names: []string{"shop"}, def: "shop"},
		"several apps": {
			store:  fakeAppsStore{recorded: []string{"shop-admin"}, linked: []string{"shop"}},
			names:  []string{"shop-admin", "shop"},
			choice: "This project has shop and shop-admin. Say which",
		},
		"several apps and a forge name": {
			forgeName: "web",
			store:     fakeAppsStore{recorded: []string{"api", "web"}, linked: []string{"shop"}},
			names:     []string{"web", "api", "shop"}, def: "web",
		},
		"a failed read keeps the forge name": {
			forgeName: "web", store: fakeAppsStore{linkedErr: down},
			names: []string{"web"}, def: "web", failed: true,
		},
		"a failed read leaves no only app": {
			store: fakeAppsStore{recorded: []string{"shop"}, linkedErr: down},
			names: []string{"shop"}, failed: true,
		},
		"a failed read of the repositories keeps the links": {
			store: fakeAppsStore{recordedErr: down, linked: []string{"shop"}},
			names: []string{"shop"}, failed: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			project := &core.Project{ID: "p1"}
			if tc.forgeName != "" {
				project.ForgeProjectName = &tc.forgeName
			}
			got, err := ProjectApps(t.Context(), tc.store, project)
			if tc.failed {
				assert.ErrorIs(t, err, down)
			} else {
				assert.NoError(t, err)
			}
			assert.Equal(t, tc.names, got.Names)
			assert.Equal(t, tc.def, got.Default)
			assert.Equal(t, tc.choice, got.Choice())
		})
	}
	got, err := ProjectApps(t.Context(), fakeAppsStore{}, nil)
	assert.NoError(t, err)
	assert.Empty(t, got.Names)
}

// An app given to another project is no longer this one's, though its
// repository still records the name. The forge name stays, whoever holds it.
func TestProjectAppsLeavesOutAppsAnotherProjectHolds(t *testing.T) {
	org, shop := "org-1", "shop"
	project := &core.Project{ID: "p1", OrgID: &org}

	got, err := ProjectApps(t.Context(), fakeAppsStore{recorded: []string{"shop"}, holders: map[string]string{"shop": "p2"}}, project)
	require.NoError(t, err)
	assert.Empty(t, got.Names, "its only recorded app was given away")
	assert.Empty(t, got.Default)

	got, err = ProjectApps(t.Context(), fakeAppsStore{recorded: []string{"shop", "blog"}, holders: map[string]string{"shop": "p2", "blog": "p1"}}, project)
	require.NoError(t, err)
	assert.Equal(t, []string{"blog"}, got.Names)
	assert.Equal(t, "blog", got.Default)

	got, err = ProjectApps(t.Context(), fakeAppsStore{recorded: []string{"shop"}, holderErr: errors.New("down")}, project)
	require.Error(t, err)
	assert.Empty(t, got.Default, "who holds it is not known")

	named := &core.Project{ID: "p1", OrgID: &org, ForgeProjectName: &shop}
	got, err = ProjectApps(t.Context(), fakeAppsStore{recorded: []string{"shop"}, holders: map[string]string{"shop": "p2"}}, named)
	require.NoError(t, err)
	assert.Equal(t, "shop", got.Default, "the forge name answers as before")
}

// A question names a bounded list of apps and says how many it left out.
func TestAppsChoiceIsBounded(t *testing.T) {
	apps := Apps{}
	for i := range maxNamedApps + 3 {
		apps.Names = append(apps.Names, fmt.Sprintf("app-%02d", i))
	}
	assert.Equal(t, "This project has app-00, app-01, app-02, app-03, app-04, app-05, app-06, app-07, app-08, app-09, app-10, app-11 and 3 more. Say which", apps.Choice())
}
