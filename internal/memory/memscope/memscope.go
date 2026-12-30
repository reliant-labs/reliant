// Copyright (c) 2026 Reliant Labs

// Package memscope holds ReadScope, the one value every memory query is
// scoped by: what one actor may read in one context (a chat, a project, or
// their own surfaces). It is a leaf so that internal/store, which runs the
// queries, and internal/memory, which decides the scope, can both name it
// without importing each other.
//
// A ReadScope is built in exactly one place: internal/memory's ScopeFor,
// which asks internal/authz about every chat, project and org it admits and
// then calls Seal. Seal is exported only because Go has no friend packages;
// internal/memory's TestOnlyScopeForSeals fails any non-test caller outside
// internal/memory. The zero ReadScope is not sealed, and every store query
// refuses it (ErrUnsealed), so forgetting to scope a read fails loudly
// instead of reading everything.
//
// Its fields are unexported and its accessors return copies: a scope, once
// sealed, cannot be widened by its holder.
//
//forge:exclude-contract: a value type with accessors; no behaviour, no I/O, nothing to fake
package memscope

import (
	"errors"
	"slices"
)

// ErrUnsealed is a query handed a ReadScope that ScopeFor never built (the
// zero value): a caller bug, never a denial to show a user.
var ErrUnsealed = errors.New("memscope: the ReadScope was not built by memory.ScopeFor")

// ReadScope is what one actor may read in one context. See the package doc.
type ReadScope struct {
	sealed        bool
	actor         string
	empty         bool
	endUser       bool
	personal      bool
	personalOrg   *string
	projects      []string
	fanout        []string
	repoKeys      []string
	shareProjects []string
	orgs          []string
	adminOrgs     []string
	namespaces    []string
	allNamespaces bool
	ownedOnly     bool
}

// Grant is the decided content of a ReadScope, as ScopeFor resolved it.
// Every list is already authorised: a project is in Projects only after
// authz.CanReadProject, an org in Orgs only after a live-membership check.
type Grant struct {
	// Actor is the person (or the person an agent acts for) reading.
	Actor string
	// Empty is memory switched off for Actor (memory_user_settings.mode =
	// 'off'): every query answers nothing, without an error.
	Empty bool
	// EndUser is a chat that acts for an Engine end user. Its run has no
	// shared memory: nothing is readable (Seal empties the scope) and
	// internal/memory refuses a write with that reason.
	EndUser bool
	// Personal admits Actor's own user-scope rows (§3.2 rule 1: never in a
	// chat another person can see).
	Personal bool
	// PersonalOrg narrows those rows to the ones learned in this org plus the
	// ones learned in none (rule 2). nil admits every personal row.
	PersonalOrg *string
	// Projects are the projects whose project and repo facts are readable.
	Projects []string
	// FanoutProjects are projects (a superset of Projects) whose REPO facts
	// are readable when their repo_key is in RepoKeys: the same repository
	// worked on in another readable project.
	FanoutProjects []string
	// RepoKeys are the repositories of Projects (projects.remote_key form).
	RepoKeys []string
	// ShareProjects is the subset of FanoutProjects whose org shares learned
	// facts with the team (or that have no org): there an agent-learned,
	// unpromoted fact is visible to every reader, elsewhere to its author only.
	ShareProjects []string
	// Orgs are the orgs whose approved org facts are readable.
	Orgs []string
	// AdminOrgs are the orgs Actor administers: their org proposals
	// (candidates) are readable too.
	AdminOrgs []string
	// Namespaces is the read set in priority order. AllNamespaces ignores it.
	Namespaces    []string
	AllNamespaces bool
	// OwnedOnly narrows every read to Actor's own facts plus the org
	// proposals of AdminOrgs: the weekly review and a workflow's
	// consolidation step, which act for one owner.
	OwnedOnly bool
}

// Seal turns a decided Grant into a ReadScope. Only memory.ScopeFor calls it
// outside tests (see the package doc).
func Seal(g Grant) ReadScope {
	var org *string
	if g.PersonalOrg != nil {
		o := *g.PersonalOrg
		org = &o
	}
	fanout := uniq(append(slices.Clone(g.Projects), g.FanoutProjects...))
	return ReadScope{
		sealed:        g.Actor != "",
		actor:         g.Actor,
		empty:         g.Empty || g.EndUser,
		endUser:       g.EndUser,
		personal:      g.Personal,
		personalOrg:   org,
		projects:      uniq(g.Projects),
		fanout:        fanout,
		repoKeys:      uniq(g.RepoKeys),
		shareProjects: uniq(g.ShareProjects),
		orgs:          uniq(g.Orgs),
		adminOrgs:     uniq(g.AdminOrgs),
		namespaces:    slices.Clone(g.Namespaces),
		allNamespaces: g.AllNamespaces,
		ownedOnly:     g.OwnedOnly,
	}
}

func uniq(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// Check is nil for a scope ScopeFor built, else ErrUnsealed.
func (s ReadScope) Check() error {
	if !s.sealed {
		return ErrUnsealed
	}
	return nil
}

// Actor is the reader.
func (s ReadScope) Actor() string { return s.actor }

// Empty reports memory switched off for the actor: read nothing.
func (s ReadScope) Empty() bool { return s.empty }

// EndUser reports whether the scope is of an end user's chat (Grant.EndUser).
func (s ReadScope) EndUser() bool { return s.endUser }

// Personal reports whether the actor's own user-scope rows are readable.
func (s ReadScope) Personal() bool { return s.personal }

// PersonalOrg is the org personal rows are narrowed to; ok is false when
// every personal row is admitted.
func (s ReadScope) PersonalOrg() (org string, ok bool) {
	if s.personalOrg == nil {
		return "", false
	}
	return *s.personalOrg, true
}

// Projects are the readable projects.
func (s ReadScope) Projects() []string { return slices.Clone(s.projects) }

// FanoutProjects are the projects whose repo facts are readable through a
// shared repo key (Projects included).
func (s ReadScope) FanoutProjects() []string { return slices.Clone(s.fanout) }

// RepoKeys are the readable projects' repositories.
func (s ReadScope) RepoKeys() []string { return slices.Clone(s.repoKeys) }

// ShareProjects are the projects whose org shares learned facts.
func (s ReadScope) ShareProjects() []string { return slices.Clone(s.shareProjects) }

// Orgs are the orgs whose approved org facts are readable.
func (s ReadScope) Orgs() []string { return slices.Clone(s.orgs) }

// AdminOrgs are the orgs whose org proposals are readable.
func (s ReadScope) AdminOrgs() []string { return slices.Clone(s.adminOrgs) }

// Namespaces is the read set, in priority order; all is true when every
// namespace is readable.
func (s ReadScope) Namespaces() (ns []string, all bool) {
	return slices.Clone(s.namespaces), s.allNamespaces
}

// OwnedOnly reports a scope narrowed to the actor's own facts (plus the org
// proposals they administer).
func (s ReadScope) OwnedOnly() bool { return s.ownedOnly }

// HasProject reports whether projectID is one of Projects.
func (s ReadScope) HasProject(projectID string) bool { return slices.Contains(s.projects, projectID) }

// HasOrg reports whether orgID's approved org facts are readable.
func (s ReadScope) HasOrg(orgID string) bool { return slices.Contains(s.orgs, orgID) }

// Administers reports whether orgID is one of AdminOrgs.
func (s ReadScope) Administers(orgID string) bool { return slices.Contains(s.adminOrgs, orgID) }

// ReadsNamespace reports whether ns is in the read set.
func (s ReadScope) ReadsNamespace(ns string) bool {
	return s.allNamespaces || slices.Contains(s.namespaces, ns)
}

// WithNamespaces is the same scope reading namespaces instead (all=true:
// every namespace). Namespace is relevance, never security (§3.6), so a
// caller may re-aim it; everything that decides visibility is kept.
func (s ReadScope) WithNamespaces(namespaces []string, all bool) ReadScope {
	s.namespaces = slices.Clone(namespaces)
	s.allNamespaces = all
	return s
}
