// Copyright (c) 2026 Reliant Labs
package core

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// ProjectGroupVisibility is who sees a project group (project_groups
// .visibility with is_folder, which internal/store reads as ProjectGroupOrg).
type ProjectGroupVisibility string

const (
	// ProjectGroupPrivate is its creator's alone.
	ProjectGroupPrivate ProjectGroupVisibility = "private"
	// ProjectGroupOrg is also seen by the live members of its org who can
	// read a project in it.
	ProjectGroupOrg ProjectGroupVisibility = "org"
)

// ProjectGroupMembership is how a group's members are chosen
// (project_groups.membership).
type ProjectGroupMembership string

const (
	// ProjectGroupExplicit lists its projects (project_group_members), in
	// order.
	ProjectGroupExplicit ProjectGroupMembership = "explicit"
	// ProjectGroupTagRule selects every project carrying any of its rule's
	// tags (projects.tags && project_groups.tag_rule).
	ProjectGroupTagRule ProjectGroupMembership = "tag_rule"
)

// ProjectGroup is a named group of projects in an org (project_groups). Its
// MemberIDs are the stored rows of an explicit group, in position order,
// unresolved: a member is a project, not a grant, and each viewer sees only
// the members they may read (internal/projectgroups). Visibility is decided
// on by internal/authz only.
type ProjectGroup struct {
	ID string
	// OrgID is nil only in a deployment with no orgs (then it is private).
	OrgID      *string
	CreatedBy  string
	Name       string
	Visibility ProjectGroupVisibility
	Membership ProjectGroupMembership
	TagRule    []string
	MemberIDs  []string
	// ShareAddedProjects: an explicit org group shares each project an
	// editor adds that the editor owns (project_groups.share_added_projects).
	ShareAddedProjects bool
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// MaxProjectTags bounds a project's tags and a tag rule.
const MaxProjectTags = 20

// MaxProjectGroupMembers bounds an explicit group's list.
const MaxProjectGroupMembers = 200

// MaxProjectGroupNameLength bounds a group's name.
const MaxProjectGroupNameLength = 100

const (
	maxTagKeyLength   = 32
	maxTagValueLength = 64
)

// ErrInvalidProjectTag is a tag that is not `key:value`.
var ErrInvalidProjectTag = errors.New("invalid project tag")

// NormalizeProjectTags is tags as stored: each trimmed and lower-cased, each
// once, sorted. A tag must be `key:value`: a key of letters, digits, '-', '_'
// or '.' (at most 32), a colon, and a value of letters, digits, '-', '_', '.'
// or '/' (at most 64). More than MaxProjectTags distinct tags, or one that is
// malformed, is an error wrapping ErrInvalidProjectTag that names it.
func NormalizeProjectTags(tags []string) ([]string, error) {
	seen := make(map[string]bool, len(tags))
	out := make([]string, 0, len(tags))
	for _, raw := range tags {
		tag := strings.ToLower(strings.TrimSpace(raw))
		key, value, ok := strings.Cut(tag, ":")
		if !ok || !validTagPart(key, maxTagKeyLength, false) || !validTagPart(value, maxTagValueLength, true) {
			return nil, fmt.Errorf("%w %q: a tag is key:value, such as team:mobile", ErrInvalidProjectTag, raw)
		}
		if seen[tag] {
			continue
		}
		seen[tag] = true
		out = append(out, tag)
	}
	if len(out) > MaxProjectTags {
		return nil, fmt.Errorf("%w: at most %d tags", ErrInvalidProjectTag, MaxProjectTags)
	}
	sort.Strings(out)
	return out, nil
}

// validTagPart reports whether s is a non-empty key (or value, when value is
// set) of at most max characters.
func validTagPart(s string, max int, value bool) bool {
	if s == "" || utf8.RuneCountInString(s) > max {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
		case value && r == '/':
		default:
			return false
		}
	}
	return true
}
