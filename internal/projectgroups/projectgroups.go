// Copyright (c) 2026 Reliant Labs

// Package projectgroups resolves a project group's members for one caller.
//
// A group's rows name projects, never grants. Its members for a caller are
// the projects it names (an explicit list, or every project of its org
// carrying a tag of its rule) that the caller may read, each decided ONCE
// through internal/authz exactly as the Projects list decides it: their own
// projects, and as a viewer the projects others shared with the org or named
// them on. So a group never widens access: a project the caller cannot read is never
// returned, not even by id, and two members of one org can see different
// members of the same group.
//
// Who may see or change the group itself is authz's (CanSeeProjectGroup,
// ProjectGroupEditDenial). Who sees an ORG group turns on whether they can
// read a project in it, which is whether Resolve returns one for them.
//
//forge:exclude-contract: a pure resolution over two read-only store roles the caller hands it; the handlers' own tests drive it against a real database
package projectgroups

import (
	"context"
	"sort"
	"strings"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// ProjectsByID reads projects by id with no owner check.
// store.ProjectExtStore satisfies it.
type ProjectsByID interface {
	ListProjectsByIDs(ctx context.Context, ids []string) ([]*core.Project, error)
}

// TaggedProjects reads the tagged projects of an org a viewer may be able to
// read (a visibility predicate). store.ShareEventExtStore satisfies it.
type TaggedProjects interface {
	ListTaggedProjectCandidates(ctx context.Context, f store.ProjectCandidates) ([]*core.Project, error)
}

// Resolver resolves groups and tags for a caller.
type Resolver struct {
	ByID   ProjectsByID
	Tagged TaggedProjects
}

// Member is a project of a group the caller may read.
type Member struct {
	Project *core.Project
	// Viewer is true when the caller reads the project as a viewer (shared
	// with the org or with them, not theirs): answer it in the viewer's shape
	// (projectproto.ForViewer), and never work in it.
	Viewer bool
	// NamedOnly is true when they read it only because they were named on it
	// (authz.ReadsProjectByGrantOnly): it shows them the folder, and never
	// lets them change one.
	NamedOnly bool
}

// TagCount is a tag and how many of the projects the caller may read carry
// it.
type TagCount struct {
	Tag   string
	Count int
}

// Resolve returns each group's members userID may read, by group id, in
// group order: an explicit group's listed order, a tag-rule group's projects
// by name. A member must be in its group's org (a project that moved org
// since it was listed is not a member any more). It reads every explicit
// member in one query and every tag rule of one org in one more.
func (r Resolver) Resolve(ctx context.Context, userID string, groups []*core.ProjectGroup) (map[string][]Member, error) {
	out := make(map[string][]Member, len(groups))
	var ids []string
	seenID := map[string]bool{}
	ruleTags := map[string]map[string]bool{} // org -> tags of its rules
	for _, g := range groups {
		switch g.Membership {
		case core.ProjectGroupTagRule:
			org := orgOf(g.OrgID)
			if ruleTags[org] == nil {
				ruleTags[org] = map[string]bool{}
			}
			for _, tag := range g.TagRule {
				ruleTags[org][tag] = true
			}
		default:
			for _, id := range g.MemberIDs {
				if !seenID[id] {
					seenID[id] = true
					ids = append(ids, id)
				}
			}
		}
	}

	var candidates []*core.Project
	if len(ids) > 0 {
		listed, err := r.ByID.ListProjectsByIDs(ctx, ids)
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, listed...)
	}
	orgs := make([]string, 0, len(ruleTags))
	for org := range ruleTags {
		orgs = append(orgs, org)
	}
	sort.Strings(orgs)
	for _, org := range orgs {
		tags := keys(ruleTags[org])
		if len(tags) == 0 {
			continue
		}
		tagged, err := r.Tagged.ListTaggedProjectCandidates(ctx, store.ProjectCandidates{OrgID: org, ViewerUserID: userID, AnyTag: tags})
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, tagged...)
	}
	readable := readableProjects(ctx, userID, candidates)

	for _, g := range groups {
		org := orgOf(g.OrgID)
		members := []Member{}
		switch g.Membership {
		case core.ProjectGroupTagRule:
			rule := make(map[string]bool, len(g.TagRule))
			for _, tag := range g.TagRule {
				rule[tag] = true
			}
			for _, m := range readable {
				if orgOf(m.Project.OrgID) == org && anyTag(m.Project.Tags, rule) {
					members = append(members, m)
				}
			}
			sort.Slice(members, func(i, j int) bool {
				a, b := strings.ToLower(members[i].Project.Name), strings.ToLower(members[j].Project.Name)
				if a != b {
					return a < b
				}
				return members[i].Project.ID < members[j].Project.ID
			})
		default:
			for _, id := range g.MemberIDs {
				if m, ok := readable[id]; ok && orgOf(m.Project.OrgID) == org {
					members = append(members, m)
				}
			}
		}
		out[g.ID] = members
	}
	return out, nil
}

// Readable returns the projects of ids that userID may read, by id, each
// decided as Resolve decides a member. A project that does not exist, or that
// the caller may not read, is absent.
func (r Resolver) Readable(ctx context.Context, userID string, ids []string) (map[string]Member, error) {
	if len(ids) == 0 {
		return map[string]Member{}, nil
	}
	projects, err := r.ByID.ListProjectsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	return readableProjects(ctx, userID, projects), nil
}

// TagCounts counts the tags in use in orgID over the projects userID may read
// (their own and those shared with the org), by tag.
func (r Resolver) TagCounts(ctx context.Context, userID, orgID string) ([]TagCount, error) {
	tagged, err := r.Tagged.ListTaggedProjectCandidates(ctx, store.ProjectCandidates{OrgID: orgID, ViewerUserID: userID})
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	for _, m := range readableProjects(ctx, userID, tagged) {
		if orgOf(m.Project.OrgID) != orgID {
			continue
		}
		for _, tag := range m.Project.Tags {
			counts[tag]++
		}
	}
	out := make([]TagCount, 0, len(counts))
	for _, tag := range keys(counts) {
		out = append(out, TagCount{Tag: tag, Count: counts[tag]})
	}
	return out, nil
}

// readableProjects decides each project ONCE, as the Projects list does
// (ReadProjectAccess on a context that serves viewers): the caller's own
// project in the owner's shape, one shared with the org or them in a viewer's. A
// project the caller may not read, or one scheduled for deletion, is absent.
func readableProjects(ctx context.Context, userID string, projects []*core.Project) map[string]Member {
	viewing := authz.PrefetchProjectGrants(authz.WithViewerReads(ctx), userID, projects)
	out := make(map[string]Member, len(projects))
	for _, p := range projects {
		if p == nil || p.SystemGeneralChat {
			continue
		}
		if _, done := out[p.ID]; done {
			continue
		}
		access, err := authz.ReadProjectAccess(viewing, userID, p)
		if err != nil {
			continue
		}
		out[p.ID] = Member{Project: p, Viewer: access.Viewer(), NamedOnly: authz.ReadsProjectByGrantOnly(access, p)}
	}
	return out
}

func anyTag(tags []string, rule map[string]bool) bool {
	for _, tag := range tags {
		if rule[tag] {
			return true
		}
	}
	return false
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func orgOf(org *string) string {
	if org == nil {
		return ""
	}
	return *org
}
