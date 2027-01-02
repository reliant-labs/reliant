// Copyright (c) 2026 Reliant Labs
package projectfacts

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/db/core"
)

type fakeAppsStore struct {
	recorded, linked       []string
	recordedErr, linkedErr error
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

// A question names a bounded list of apps and says how many it left out.
func TestAppsChoiceIsBounded(t *testing.T) {
	apps := Apps{}
	for i := range maxNamedApps + 3 {
		apps.Names = append(apps.Names, fmt.Sprintf("app-%02d", i))
	}
	assert.Equal(t, "This project has app-00, app-01, app-02, app-03, app-04, app-05, app-06, app-07, app-08, app-09, app-10, app-11 and 3 more. Say which", apps.Choice())
}
