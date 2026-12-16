// Copyright (c) 2026 Reliant Labs

// Package groupworkspace is the contract of a group chat's folder: one folder
// per chat on the chat's machine, holding a link per project of the chat to
// that project's checkout there, so the projects sit side by side,
//
//	<home>/.reliant/group-workspaces/<chat-id>/{reliant,control-plane,landing}
//
// and the folder is where the chat's tool calls that name no `project` start.
// Checkouts are never moved, copied or touched: the folder holds links only,
// and removing it removes the links, never what they point to.
//
// Only the daemon can see the machine's disk, so the daemon makes the folder
// (EnsureCommand) and removes it (RemoveCommand); the server sends what it
// knows from the database: the chat, and each project's link name and
// checkout on that machine (Links). A daemon older than these commands answers
// with an error, and the chat runs as it always did: in its primary project's
// checkout.
//
//forge:exclude-contract: wire types, link naming and folder layout for the group-chat folder; pure functions, no I/O
package groupworkspace

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// EnsureCommand is the daemon command that makes a group chat's folder match
// the links it is sent: creates the folder and the missing links, repoints the
// links whose checkout moved, and removes the links of projects no longer in
// the chat. It answers with the folder's absolute path on that machine.
const EnsureCommand = "group_workspace.ensure"

// RemoveCommand is the daemon command that removes a group chat's folder
// (its links and then the folder), when the chat is archived.
const RemoveCommand = "group_workspace.remove"

// DirName is the folder under <home>/.reliant that holds every group chat's
// folder, beside worktrees/ and scratch/.
const DirName = "group-workspaces"

// Link is one project in a group chat's folder: the entry's name, and the
// absolute path of the project's checkout on the machine it links to.
type Link struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

// EnsureRequest asks the daemon to reconcile ChatID's folder to Links.
type EnsureRequest struct {
	ChatID string `json:"chat_id"`
	Links  []Link `json:"links"`
}

// Link statuses in an EnsureResponse.
const (
	// LinkReady: the entry links to the target.
	LinkReady = "ready"
	// LinkMissing: the target is not a directory on this machine, so there
	// is no link (and a stale one of the name was removed).
	LinkMissing = "missing"
	// LinkConflict: something that is not a link already has the name. It
	// is left as it is.
	LinkConflict = "conflict"
	// LinkFailed: the link could not be made (a file system that refuses
	// symlinks, say Windows without the right to create them).
	LinkFailed = "failed"
)

// LinkResult is what became of one requested link.
type LinkResult struct {
	Name   string `json:"name"`
	Target string `json:"target"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// EnsureResponse is the daemon's answer: the folder's absolute path and each
// link's outcome, in request order.
type EnsureResponse struct {
	Path  string       `json:"path"`
	Links []LinkResult `json:"links"`
}

// Ready reports whether the link named name is in the folder.
func (r *EnsureResponse) Ready(name string) bool {
	if r == nil {
		return false
	}
	for _, l := range r.Links {
		if l.Name == name {
			return l.Status == LinkReady
		}
	}
	return false
}

// RemoveRequest asks the daemon to remove ChatID's folder.
type RemoveRequest struct {
	ChatID string `json:"chat_id"`
}

// RemoveResponse says whether the folder is gone. Left is what was not a link
// and so was left in place, with the folder.
type RemoveResponse struct {
	Removed bool     `json:"removed"`
	Left    []string `json:"left,omitempty"`
}

// Member is one of a group chat's projects, in the chat's order (the primary
// first): its id, its name, and its checkout on the chat's machine ("" when
// it has none there).
type Member struct {
	ProjectID string
	Name      string
	Checkout  string
}

// Names gives each member its entry name in the folder, in order: its project
// name made safe for a path, and when an earlier member already has that name
// (compared case-insensitively, as macOS and Windows compare file names) the
// name with the first 8 characters of its project id. Names are assigned over
// every member, checked out or not, so a member that is cloned later never
// takes the name of one already linked.
func Names(members []Member) []string {
	names := make([]string, len(members))
	taken := make(map[string]bool, len(members))
	for i, m := range members {
		base := linkBase(m.Name)
		name := base
		if taken[strings.ToLower(name)] {
			name = base + "-" + shortID(m.ProjectID)
		}
		for n := 2; taken[strings.ToLower(name)]; n++ {
			name = fmt.Sprintf("%s-%s-%d", base, shortID(m.ProjectID), n)
		}
		taken[strings.ToLower(name)] = true
		names[i] = name
	}
	return names
}

// Links is the folder's links for members: one per member with a checkout,
// named by Names.
func Links(members []Member) []Link {
	names := Names(members)
	out := make([]Link, 0, len(members))
	for i, m := range members {
		if strings.TrimSpace(m.Checkout) == "" {
			continue
		}
		out = append(out, Link{Name: names[i], Target: m.Checkout})
	}
	return out
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// linkBase is name as a single, portable path element.
func linkBase(name string) string {
	s := unsafeName.ReplaceAllString(strings.TrimSpace(name), "-")
	s = strings.Trim(s, "-.")
	if len(s) > 64 {
		s = strings.Trim(s[:64], "-.")
	}
	if s == "" {
		return "project"
	}
	return s
}

func shortID(id string) string {
	s := strings.ReplaceAll(strings.TrimSpace(id), "-", "")
	s = unsafeName.ReplaceAllString(s, "")
	if len(s) > 8 {
		s = s[:8]
	}
	if s == "" {
		return "x"
	}
	return strings.ToLower(s)
}

// Root is where every group chat's folder lives under home.
func Root(home string) string {
	return filepath.Join(home, ".reliant", DirName)
}

var chatIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// ValidChatID reports whether id can name a folder: one path element, no
// dots or separators. Chat ids are UUIDs.
func ValidChatID(id string) bool {
	return chatIDPattern.MatchString(id)
}

// ValidName reports whether name is one safe path element for a link: what
// Names makes, and nothing that could leave the folder.
func ValidName(name string) bool {
	return name != "" && name != "." && name != ".." && len(name) <= 128 && !unsafeName.MatchString(name)
}
