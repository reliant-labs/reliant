// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/groupworkspace"
	"github.com/reliant-labs/reliant/internal/logging"
)

// =============================================================================
// group_workspace.ensure / group_workspace.remove
// =============================================================================
//
// A group chat's folder (internal/groupworkspace): a directory of links, one
// per project of the chat, to that project's checkout on this machine. The
// server sends the links it wants before a turn and before a batch of tools;
// the folder is made to match, and its path is the answer. Removing it removes
// the links and then the folder, and nothing else: a link is removed with
// os.Remove, which never follows it, and nothing here walks into a link.
//
// Everything is best effort for the chat: a link that cannot be made is
// reported per link, and an error answer makes the server run the chat as it
// always did, in its primary project's checkout.

func init() {
	RegisterCommand(groupworkspace.EnsureCommand, handleGroupWorkspaceEnsure)
	RegisterCommand(groupworkspace.RemoveCommand, handleGroupWorkspaceRemove)
}

// groupWorkspaceIdleTTL is how long a group chat's folder may go unused
// before an ensure for another chat removes it. A chat archived while its
// machine was away never got its remove; its folder is links only, so keeping
// it this long costs nothing, and a chat that comes back gets it made again.
const groupWorkspaceIdleTTL = 30 * 24 * time.Hour

// groupWorkspaceSweepEvery bounds how often an ensure looks for idle folders.
const groupWorkspaceSweepEvery = time.Hour

type groupWorkspaces struct {
	// mu serialises every change under the root: a turn's ensure and its
	// batch's, or two threads of one chat, may arrive together.
	mu        sync.Mutex
	home      func() (string, error)
	now       func() time.Time
	symlink   func(target, link string) error
	lastSweep time.Time
}

var sharedGroupWorkspaces = newGroupWorkspaces()

func newGroupWorkspaces() *groupWorkspaces {
	return &groupWorkspaces{home: os.UserHomeDir, now: time.Now, symlink: os.Symlink}
}

func handleGroupWorkspaceEnsure(ctx context.Context, payload []byte) ([]byte, error) {
	var req groupworkspace.EnsureRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}
	resp, err := sharedGroupWorkspaces.ensure(ctx, req)
	if err != nil {
		return nil, err
	}
	return json.Marshal(resp)
}

func handleGroupWorkspaceRemove(ctx context.Context, payload []byte) ([]byte, error) {
	var req groupworkspace.RemoveRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}
	resp, err := sharedGroupWorkspaces.remove(ctx, req)
	if err != nil {
		return nil, err
	}
	return json.Marshal(resp)
}

func (g *groupWorkspaces) root() (string, error) {
	home, err := g.home()
	if err != nil {
		return "", fmt.Errorf("finding the home directory: %w", err)
	}
	if strings.TrimSpace(home) == "" || !filepath.IsAbs(home) {
		return "", fmt.Errorf("the home directory %q is not an absolute path", home)
	}
	return groupworkspace.Root(home), nil
}

// ensure makes req.ChatID's folder hold exactly req.Links: each link made or
// repointed, the links of projects no longer sent removed. Anything in the
// folder that is not a link is left alone. An error means there is no folder
// to run in; a link that cannot be made is that link's status.
func (g *groupWorkspaces) ensure(ctx context.Context, req groupworkspace.EnsureRequest) (*groupworkspace.EnsureResponse, error) {
	if !groupworkspace.ValidChatID(req.ChatID) {
		return nil, fmt.Errorf("invalid chat id %q", req.ChatID)
	}
	root, err := g.root()
	if err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	dir := filepath.Join(root, req.ChatID)
	if fi, err := os.Lstat(dir); err == nil && !fi.IsDir() {
		return nil, fmt.Errorf("%s exists and is not a directory", dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("creating %s: %w", dir, err)
	}
	realRoot := root
	if r, err := filepath.EvalSymlinks(root); err == nil {
		realRoot = r
	}

	resp := &groupworkspace.EnsureResponse{Path: dir, Links: make([]groupworkspace.LinkResult, 0, len(req.Links))}
	wanted := make(map[string]bool, len(req.Links))
	retained := make(map[string]fs.FileInfo, len(req.Links))
	for _, l := range req.Links {
		result := groupworkspace.LinkResult{Name: l.Name, Target: l.Target}
		switch {
		case !groupworkspace.ValidName(l.Name):
			result.Status, result.Detail = groupworkspace.LinkFailed, "not a valid link name"
		case wanted[strings.ToLower(l.Name)]:
			result.Status, result.Detail = groupworkspace.LinkFailed, "another link has this name"
		default:
			wanted[strings.ToLower(l.Name)] = true
			entry := filepath.Join(dir, l.Name)
			result.Status, result.Detail = g.ensureLink(entry, l.Target, realRoot)
			if result.Status == groupworkspace.LinkReady {
				if info, err := os.Lstat(entry); err == nil {
					retained[l.Name] = info
				}
			}
		}
		resp.Links = append(resp.Links, result)
	}
	removeStaleLinks(ctx, dir, retained)

	now := g.now()
	if err := os.Chtimes(dir, now, now); err != nil {
		logging.DebugContext(ctx, "[GroupWorkspace] Could not mark the folder used", "dir", dir, "error", err)
	}
	if now.Sub(g.lastSweep) >= groupWorkspaceSweepEvery {
		g.lastSweep = now
		sweepIdleGroupWorkspaces(ctx, root, req.ChatID, now)
	}
	return resp, nil
}

// ensureLink makes entry a link to target and says how that went.
func (g *groupWorkspaces) ensureLink(entry, target, realRoot string) (status, detail string) {
	target = strings.TrimSpace(target)
	if target == "" || !filepath.IsAbs(target) {
		return groupworkspace.LinkFailed, "the checkout is not an absolute path"
	}
	target = filepath.Clean(target)
	fi, statErr := os.Stat(target)
	if statErr != nil || !fi.IsDir() {
		// No checkout here: no link either, so the folder never shows a
		// dangling one. Something that is not a link stays.
		if cur, err := os.Lstat(entry); err == nil && isLink(cur) {
			_ = os.Remove(entry)
		}
		return groupworkspace.LinkMissing, "the checkout is not on this machine"
	}
	if real, err := filepath.EvalSymlinks(target); err == nil && pathInside(realRoot, real) {
		return groupworkspace.LinkFailed, "the checkout is inside the group folders"
	}

	cur, err := os.Lstat(entry)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return groupworkspace.LinkFailed, err.Error()
	case !isLink(cur):
		return groupworkspace.LinkConflict, "something that is not a link already has this name"
	default:
		if dest, err := os.Readlink(entry); err == nil && filepath.Clean(dest) == target {
			return groupworkspace.LinkReady, ""
		}
		// The project was cloned somewhere else since: repoint it. Removing
		// a link never touches what it pointed to.
		if err := os.Remove(entry); err != nil {
			return groupworkspace.LinkFailed, err.Error()
		}
	}
	if err := g.symlink(target, entry); err != nil {
		return groupworkspace.LinkFailed, err.Error()
	}
	return groupworkspace.LinkReady, ""
}

// removeStaleLinks removes the links in dir that no requested link names:
// projects detached from the chat, or renamed.
func removeStaleLinks(ctx context.Context, dir string, retained map[string]fs.FileInfo) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if _, ok := retained[e.Name()]; ok {
			continue
		}
		entry := filepath.Join(dir, e.Name())
		if fi, err := os.Lstat(entry); err == nil && isLink(fi) {
			// A case-insensitive filesystem may retain the old spelling of a
			// link we successfully reused. Keep that entry only if it is the
			// very same link, not a separate, obsolete case-only alias.
			keep := false
			for name, info := range retained {
				if strings.EqualFold(name, e.Name()) && os.SameFile(fi, info) {
					keep = true
					break
				}
			}
			if keep {
				continue
			}
			if err := os.Remove(entry); err != nil {
				logging.DebugContext(ctx, "[GroupWorkspace] Could not remove a stale link", "entry", entry, "error", err)
			}
		}
	}
}

// remove removes req.ChatID's folder: its links, then the folder once nothing
// else is in it. What is not a link is left, and so is the folder holding it.
func (g *groupWorkspaces) remove(ctx context.Context, req groupworkspace.RemoveRequest) (*groupworkspace.RemoveResponse, error) {
	if !groupworkspace.ValidChatID(req.ChatID) {
		return nil, fmt.Errorf("invalid chat id %q", req.ChatID)
	}
	root, err := g.root()
	if err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return removeGroupWorkspace(ctx, filepath.Join(root, req.ChatID)), nil
}

func removeGroupWorkspace(ctx context.Context, dir string) *groupworkspace.RemoveResponse {
	fi, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return &groupworkspace.RemoveResponse{Removed: true}
	case err != nil:
		return &groupworkspace.RemoveResponse{Left: []string{dir}}
	case isLink(fi):
		// Not a folder this daemon made: the link goes, never its target.
		if err := os.Remove(dir); err != nil {
			return &groupworkspace.RemoveResponse{Left: []string{dir}}
		}
		return &groupworkspace.RemoveResponse{Removed: true}
	case !fi.IsDir():
		return &groupworkspace.RemoveResponse{Left: []string{dir}}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return &groupworkspace.RemoveResponse{Left: []string{dir}}
	}
	var left []string
	for _, e := range entries {
		entry := filepath.Join(dir, e.Name())
		info, err := os.Lstat(entry)
		if err != nil || !isLink(info) {
			left = append(left, entry)
			continue
		}
		if err := os.Remove(entry); err != nil {
			left = append(left, entry)
		}
	}
	if len(left) > 0 {
		logging.InfoContext(ctx, "[GroupWorkspace] Left a group chat's folder in place: it holds more than links", "dir", dir, "left", left)
		return &groupworkspace.RemoveResponse{Left: left}
	}
	if err := os.Remove(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return &groupworkspace.RemoveResponse{Left: []string{dir}}
	}
	return &groupworkspace.RemoveResponse{Removed: true}
}

// sweepIdleGroupWorkspaces removes the folders under root, other than keep's,
// that no ensure has used for groupWorkspaceIdleTTL.
func sweepIdleGroupWorkspaces(ctx context.Context, root, keep string, now time.Time) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.Name() == keep || !groupworkspace.ValidChatID(e.Name()) {
			continue
		}
		dir := filepath.Join(root, e.Name())
		fi, err := os.Lstat(dir)
		if err != nil || !fi.IsDir() || now.Sub(fi.ModTime()) < groupWorkspaceIdleTTL {
			continue
		}
		if resp := removeGroupWorkspace(ctx, dir); resp.Removed {
			logging.InfoContext(ctx, "[GroupWorkspace] Removed an idle group chat's folder", "dir", dir)
		}
	}
}

func isLink(fi fs.FileInfo) bool {
	return fi.Mode()&fs.ModeSymlink != 0
}

// pathInside reports whether path is root or below it.
func pathInside(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
