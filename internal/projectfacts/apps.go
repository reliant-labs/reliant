// Copyright (c) 2026 Reliant Labs
package projectfacts

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// WHICH APPS ARE A PROJECT'S, AND WHICH ONE IS MEANT.
//
// projects.forge_project_name is one app, read from a forge.yaml at the
// project root. A project can have more: those its repositories record
// (repo_forge_apps) and those linked to it (project_hosted_apps), and it can
// have those with no forge name at all.
//
// The apps only name something to filter or follow by. Who may read or change
// an app is decided where it is read, as the person who asked.

// maxNamedApps bounds the apps a question names.
const maxNamedApps = 12

// AppsStore reads what names a project's apps besides its own row.
type AppsStore interface {
	ListRepoForgeAppsByProject(ctx context.Context, projectID string) ([]core.RepoForgeApp, error)
	ListProjectHostedAppLinks(ctx context.Context, projectIDs []string) ([]core.ProjectHostedAppLink, error)
}

// AppReads is the row reads with the projects' app links: a project and what
// names its apps, over one database.
type AppReads struct {
	rowreads.Reads
	links store.ProjectHostedAppLinkExtStore
}

// NewAppReads returns the reads over db.
func NewAppReads(db orm.Context) AppReads {
	return AppReads{Reads: rowreads.Of(db), links: store.NewProjectHostedAppLinkExtStore(db)}
}

// ListProjectHostedAppLinks lists the apps linked to the projects.
func (r AppReads) ListProjectHostedAppLinks(ctx context.Context, projectIDs []string) ([]core.ProjectHostedAppLink, error) {
	return r.links.ListProjectHostedAppLinks(ctx, projectIDs)
}

// Apps are a project's apps, by name.
type Apps struct {
	// Names is each app once: the project's forge name, then the apps its
	// repositories record, then the apps linked to it.
	Names []string
	// Default is the app meant when none is named: the forge name when the
	// project has one, else its only app, else "".
	Default string
}

// ProjectApps is project's apps. A failed read is an error, and the names that
// were read are returned beside it. Default is then set only by a forge name:
// what was not read may be a second app.
func ProjectApps(ctx context.Context, reads AppsStore, project *core.Project) (Apps, error) {
	var apps Apps
	if project == nil {
		return apps, nil
	}
	add := func(name string) {
		if name = strings.TrimSpace(name); name != "" && !slices.Contains(apps.Names, name) {
			apps.Names = append(apps.Names, name)
		}
	}
	if project.ForgeProjectName != nil {
		add(*project.ForgeProjectName)
	}
	if len(apps.Names) == 1 {
		apps.Default = apps.Names[0]
	}
	recorded, recordedErr := reads.ListRepoForgeAppsByProject(ctx, project.ID)
	for _, app := range recorded {
		add(app.Name)
	}
	links, linksErr := reads.ListProjectHostedAppLinks(ctx, []string{project.ID})
	for _, link := range links {
		add(link.AppName)
	}
	if err := errors.Join(recordedErr, linksErr); err != nil {
		return apps, fmt.Errorf("read the project's apps: %w", err)
	}
	if apps.Default == "" && len(apps.Names) == 1 {
		apps.Default = apps.Names[0]
	}
	return apps, nil
}

// Choice asks which app is meant, as "This project has a and b. Say which"
// with no full stop, so a caller can say how. "" when there is nothing to ask:
// there is a default, or fewer than two apps.
func (a Apps) Choice() string {
	if a.Default != "" || len(a.Names) < 2 {
		return ""
	}
	names := slices.Sorted(slices.Values(a.Names))
	last := names[len(names)-1]
	if more := len(names) - maxNamedApps; more > 0 {
		names, last = names[:maxNamedApps+1], fmt.Sprintf("%d more", more)
	}
	return fmt.Sprintf("This project has %s and %s. Say which", strings.Join(names[:len(names)-1], ", "), last)
}
