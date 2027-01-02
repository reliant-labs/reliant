// Copyright (c) 2026 Reliant Labs
package triggers

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/reliant-labs/forge/pkg/release"

	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/gitremote"
)

// What the control plane stores of a scope (control-plane
// internal/alerting.NormalizeAutopilot). It refuses a whole receiver over one
// value outside these, and drops a remote it reads as nothing without a word.
const maxAlertScopeValues = 50

var alertScopeValueRe = regexp.MustCompile(`^[A-Za-z0-9_.:/@*-]{1,200}$`)

// alertScope is which environments' alerts a project's automations receive:
// those of its forge projects and of what was built from its repositories.
type alertScope struct {
	// projects and repos are sent: forge project names, and remotes as the
	// project and its repositories record them.
	projects, repos []string
	// storedProjects and storedRepos are the same as the control plane stores
	// and lists them: sorted, once each, remotes as "host/owner/name".
	storedProjects, storedRepos []string
	// leftOut are the names and remotes it cannot store.
	leftOut []string
}

// scope reads projectID's scope: its forge project name, the apps linked to
// it, and its own and its repositories' remotes. A read that fails is an
// error: a partial scope would be another one, and an empty one is every
// environment of the organization.
func (a *Alerting) scope(ctx context.Context, projectID string) (alertScope, error) {
	var s alertScope
	p, err := a.store.GetProject(ctx, projectID)
	if err != nil {
		return s, fmt.Errorf("read the project to scope its alert receiver: %w", err)
	}
	if p == nil {
		return s, fmt.Errorf("read the project to scope its alert receiver: no project %s", projectID)
	}
	repos, err := a.store.ListReposByProject(ctx, projectID)
	if err != nil {
		return s, fmt.Errorf("list the project's repositories to scope its alert receiver: %w", err)
	}
	links, err := a.store.ListProjectHostedAppLinks(ctx, []string{projectID})
	if err != nil {
		return s, fmt.Errorf("list the project's apps to scope its alert receiver: %w", err)
	}

	addName := func(name string) {
		switch name = strings.TrimSpace(name); {
		case name == "" || slices.Contains(s.projects, name):
		case !alertScopeValueRe.MatchString(name):
			s.leftOut = append(s.leftOut, name)
		default:
			s.projects = append(s.projects, name)
		}
	}
	if p.ForgeProjectName != nil {
		addName(*p.ForgeProjectName)
	}
	for _, l := range links {
		addName(l.AppName)
	}

	addRepo := func(url *string) {
		if url == nil {
			return
		}
		raw := strings.TrimSpace(*url)
		if raw == "" || slices.Contains(s.repos, raw) {
			return
		}
		// release.CanonicalRepo is what the control plane stores; it keeps a
		// local path, which names no repository (gitremote.Canonical).
		stored := release.CanonicalRepo(raw)
		if gitremote.Canonical(raw) == "" || strings.Count(stored, "/") < 2 || !alertScopeValueRe.MatchString(stored) {
			s.leftOut = append(s.leftOut, gitremote.StripCredentials(raw))
			return
		}
		s.repos = append(s.repos, raw)
		s.storedRepos = append(s.storedRepos, stored)
	}
	addRepo(p.RemoteURL)
	for _, r := range repos {
		addRepo(r.RemoteURL)
	}

	s.storedProjects = sortedSet(s.projects)
	s.storedRepos = sortedSet(s.storedRepos)
	return s, nil
}

// unconnectable is why s cannot be sent, "" when it can.
func (s alertScope) unconnectable() unconnectableError {
	switch {
	case len(s.storedProjects) == 0 && len(s.storedRepos) == 0:
		return alertsNoScope
	case len(s.storedProjects) > maxAlertScopeValues || len(s.storedRepos) > maxAlertScopeValues:
		return alertsScopeTooLarge
	default:
		return ""
	}
}

// heldBy reports whether r holds exactly s.
func (s alertScope) heldBy(r controlplane.ListedAutopilotReceiver) bool {
	return slices.Equal(sortedSet(r.Projects), s.storedProjects) && slices.Equal(sortedSet(r.Repos), s.storedRepos)
}

// sortedSet is in sorted, each value once.
func sortedSet(in []string) []string {
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}
