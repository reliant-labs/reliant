// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/copypath"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/ospath"
	"github.com/reliant-labs/reliant/internal/rctx"
	repopkg "github.com/reliant-labs/reliant/internal/repo"
	"github.com/reliant-labs/reliant/internal/workspacecreate"
)

// WorktreeParams defines the parameters for worktree operations
type WorktreeParams struct {
	// Action to perform: "create", "list", "get", "delete"
	Action string `json:"action" jsonschema:"required,enum=create,enum=list,enum=get,enum=delete,description=Action to perform on worktree"`

	// Name of the worktree (required for create, get, delete)
	Name string `json:"name,omitempty" jsonschema:"description=Name of the worktree"`

	// Branch name for create action (optional, auto-generated if not provided)
	Branch string `json:"branch,omitempty" jsonschema:"description=Branch name to use (auto-generated if not specified)"`

	// Base branch to branch from (optional, defaults to main/master)
	BaseBranch string `json:"base_branch,omitempty" jsonschema:"description=Base branch to branch from (defaults to repository default branch)"`

	// Scopes base_branch to one repository of a multi-repo project.
	BaseBranchRepo string `json:"base_branch_repo,omitempty" jsonschema:"description=Multi-repo projects: the one repository (its name or relative path) that starts from base_branch; every other repository starts from its own default branch. Use it for a branch that exists in one repository only, such as a pull request's branch."`

	// Exact paths to copy from the source repo — never searched for.
	CopyFiles []string `json:"copy_files,omitempty" jsonschema:"description=Exact paths relative to the project root to copy into the new worktree (e.g. .env or web/.env.local). Each path is copied as-is; nothing is searched for. Prefer a pnpm install in the new worktree over copying node_modules."`

	// Force creation by deleting existing worktree/branch
	Force bool `json:"force,omitempty" jsonschema:"description=Delete a stale branch of the same name in each repository before creating it"`

	// list only: narrow and page the listing.
	Filter    string `json:"filter,omitempty" jsonschema:"description=list only: show just the worktrees whose name or branch contains this text (case-insensitive)."`
	Archived  bool   `json:"archived,omitempty" jsonschema:"description=list only: also list archived (deleted) worktrees, after the live ones. Each is marked archived."`
	PageToken string `json:"page_token,omitempty" jsonschema:"description=list only: the next_page_token a previous list returned, to read the next page. Pass the same filter and archived."`
	Limit     int    `json:"limit,omitempty" jsonschema:"description=list only: page the listing, this many worktrees per page (at most 200). Without limit or page_token, list returns every worktree."`
}

// WorktreeResponseMetadata contains metadata about the worktree operation
type WorktreeResponseMetadata struct {
	Action     string          `json:"action"`
	WorktreeID string          `json:"worktree_id,omitempty"`
	Path       string          `json:"path,omitempty"`
	Branch     string          `json:"branch,omitempty"`
	Worktrees  []*WorktreeInfo `json:"worktrees,omitempty"`
	// Total is how many worktrees list matched, across every page.
	Total int `json:"total,omitempty"`
	// NextPageToken reads list's next page; empty on the last one.
	NextPageToken string `json:"next_page_token,omitempty"`
	// Chats are the caller's chats bound to the worktree (get).
	Chats       []WorktreeChatInfo     `json:"chats,omitempty"`
	StoredInCEL map[string]interface{} `json:"stored_in_cel,omitempty"` // Data stored in CEL context
}

// WorktreeStatus is a worktree's lifecycle state as the tool reports it.
type WorktreeStatus string

const (
	WorktreeStatusActive    WorktreeStatus = "active"
	WorktreeStatusCompleted WorktreeStatus = "completed"
	WorktreeStatusAbandoned WorktreeStatus = "abandoned"
	WorktreeStatusMerging   WorktreeStatus = "merging"
	WorktreeStatusCreating  WorktreeStatus = "creating"
	WorktreeStatusFailed    WorktreeStatus = "failed"
)

// WorktreeInfo describes one worktree in the tool's response metadata. Path is
// the workspace root; Checkouts maps each repository of the project to its
// checkout inside it.
type WorktreeInfo struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Path       string            `json:"path"`
	Checkouts  map[string]string `json:"checkouts,omitempty"`
	Branch     string            `json:"branch"`
	BaseBranch string            `json:"base_branch"`
	ProjectID  string            `json:"project_id"`
	SessionID  string            `json:"session_id"`
	DaemonID   string            `json:"daemon_id,omitempty"`
	Status     WorktreeStatus    `json:"status"`
	CreatedAt  time.Time         `json:"created_at"`
	UpdatedAt  time.Time         `json:"updated_at"`
	LastActive time.Time         `json:"last_active"`
	// ArchivedAt is when the worktree was archived; nil for a live one.
	ArchivedAt *time.Time `json:"archived_at,omitempty"`
}

// WorktreeChatInfo is one chat bound to a worktree, as get reports it.
type WorktreeChatInfo struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	State      string    `json:"state"`
	LastActive time.Time `json:"last_active"`
}

// RunMachine reaches the machine a run's tools execute on.
//
// The worktree tool runs on the worker, which has no access to the user's
// files: only the daemon does. So every git and filesystem step it takes is a
// daemon command, sent to the machine this run's tools execute on, which is
// also the machine recorded as the worktree's owner.
//
// Injected because the daemon router lives in toolexec, which imports this
// package. Optional: without it the tool reports that creating worktrees is
// unavailable here, rather than touching a local disk.
type RunMachine interface {
	// DaemonID returns the daemon this run's tools execute on, chosen as
	// ExecuteTools chose it: the run's daemon selector travels on ctx.
	DaemonID(ctx context.Context, userID string) (string, error)
	// Send delivers one daemon command to daemonID and returns its reply.
	Send(ctx context.Context, userID, daemonID, commandType string, payload []byte, timeoutMs int32) ([]byte, error)
}

const (
	worktreeListPage = 100
	// worktreeListLimit is a paged list's page size when the caller gives
	// page_token but no limit, and the size past which an unpaged list says
	// it can be paged; worktreeListMax bounds one page.
	worktreeListLimit = 50
	worktreeListMax   = 200
	// worktreeGetChats bounds the chats get lists for one worktree.
	worktreeGetChats  = 20
	worktreeAdoptMs   = 30_000
	worktreeCreateMax = 10 * time.Minute
)

// WorktreeSettler makes one immediate attempt to settle the directory of a
// worktree that was just archived. *worktreesweep.Sweeper implements it.
// Injected because the sweep lives above this package. Optional: nil leaves
// the directory to the periodic sweep.
type WorktreeSettler interface {
	Settle(ctx context.Context, userID string, cand *core.ReclaimCandidate)
}

// worktreeSettleTimeout bounds the detached settle attempt after an archive.
const worktreeSettleTimeout = 2 * time.Minute

type worktreeTool struct {
	repo    worktreeStore
	records worktreeRecords
	refetch Refetcher
	chats   WorktreeChatLister
	machine RunMachine
	settler WorktreeSettler
}

const WorktreeToolName = "worktree"

// NewWorktreeTool builds the worktree tool. records reads the chat's project
// and the worktree rows it archives; nil, like a nil repo, reports that the
// database is not available here.
func NewWorktreeTool(repo worktreeStore, records worktreeRecords, chats WorktreeChatLister, machine RunMachine, settler WorktreeSettler, refetch Refetcher) Tool {
	tool := &worktreeTool{repo: repo, records: records, refetch: refetch, chats: chats, machine: machine, settler: settler}
	return NewToolWrapper(tool)
}

func (w *worktreeTool) Name() string {
	return WorktreeToolName
}

func (w *worktreeTool) Description() string {
	return `Create and manage worktrees: isolated workspaces for working on a separate branch.

Prefer this to running "git worktree add" yourself: a checkout made by hand is invisible to Reliant — the user cannot open a chat on it, nothing locks or cleans it up — and one placed beside the repository litters the project folder. If the user's or project's memory (reliant.md) says where worktrees go, follow that instead.

A worktree made here is the same workspace the "new worktree" button in the Reliant UI makes. It lives at ~/.reliant/worktrees/<project>/<name>-<id>/ and holds one checkout per repository of the project (laid out like the project itself), each on its own branch. It appears in the Reliant sidebar.

ACTIONS:
1. create - Required: name. Optional: branch, base_branch, base_branch_repo, copy_files, force
   Returns the worktree id, the workspace root path, the branch, and the path of each repository's checkout.
   In a multi-repo project base_branch must exist in every repository; to start from a branch that exists in one repository only (e.g. a pull request's branch), also pass base_branch_repo (the name of that repository) and the others start from their default branch.
   The name must be unique among the project's live worktrees; an archived (deleted) worktree's name can be reused.

2. list - List the project's worktrees (any state: creating, active, failed), most recently active first. Without limit or page_token it lists every one.
   Optional: filter (text in the name or branch), archived (also list archived ones), limit and page_token (to page: limit per page, default 50).
   A paged result that has more ends with a next_page_token: pass it back as page_token, with the same filter, archived and limit.

3. get - Required: name. Details, paths and owner of one worktree, and the chats bound to it with their state

4. delete - Required: name. Archives the worktree; its directory is removed later, only when it is clean, its work is pushed or already merged, and it is unused. Refuses your own current worktree and any worktree a chat is using.

WORKING IN A WORKTREE:
- Pass its name to spawn: spawn(worktree=<name>) runs the sub-agent inside it, so its shell and file tools work on that branch.
- Or use the absolute paths from the result with commands that take a path (cd <path> && ...).
- Commit and push from inside the worktree; each repository's checkout is on its own branch.

WHICH PROJECT AND REPOSITORIES:
- A worktree is always of one of this chat's projects, with a checkout of every repository of that project (a multi-repo project's nested repositories included).
- In a chat with several projects (the system prompt lists them), pass project=<project> to create, list, get or delete that project's worktrees, and pass the same project to spawn: spawn(worktree=<name>, project=<project>) runs the sub-agent in that project's worktree.
- A repository outside this chat's projects (a directory beside the project root, say) cannot get a worktree here. Ask the user to attach its project to this chat in the Reliant UI (or to start the chat on a project group that holds it), then use project=<it>.

FILE COPYING:
- copy_files: exact paths relative to the project root, for gitignored files a fresh checkout lacks (the new worktree mirrors the project's layout)
- Nothing is searched for: ".env" copies only the root .env; name "frontend/.env" to copy that one
- A directory is copied whole (e.g. "web/node_modules"); a missing path is skipped
- A copied node_modules is the SOURCE checkout's install, without its build output
  (node_modules/.tmp, .cache and *.tsbuildinfo are dropped, so tsc -b rebuilds
  from this checkout). When that install may not match the new checkout's
  lockfile, the result says so and names the install to run: run it before
  building or testing, or the errors come from stale packages, not from the branch
- In a copied node_modules the files pnpm linked from its store are hard-linked
  again, never byte-copied; only a file the source checkout alone has is copied
- A new worktree has no node_modules unless one is copied. With pnpm, prefer
  installing in the worktree (pnpm install --offline --frozen-lockfile links from
  the machine's store, usually in about a second) over copying or symlinking
  another checkout's
- When you are working inside a worktree, files are copied from that worktree

WORKFLOW DATA:
- Result fields are stored in CEL context as 'worktree_data': id, name, path, branch, base_branch, project_id, status, session_id, checkouts

EXAMPLE:
{
  "action": "create",
  "name": "feature-auth",
  "base_branch": "main",
  "copy_files": [".env", "frontend/.env.local"]
}
then spawn a sub-agent in it with spawn(worktree="feature-auth").`
}

func (w *worktreeTool) RequiresPermission(params WorktreeParams) (bool, error) {
	// Delete and create with force require permission
	if params.Action == "delete" || (params.Action == "create" && params.Force) {
		return true, nil
	}

	return false, nil
}

func (w *worktreeTool) Execute(rctx *rctx.ToolContext, params WorktreeParams) (ToolResponse, error) {
	// The run's context carries the user and the daemon selector the
	// machine is resolved from.
	ctx := context.Background()
	if rctx != nil && rctx.Context != nil {
		ctx = rctx.Context
	}

	switch params.Action {
	case "create":
		return w.handleCreate(ctx, &params, rctx)
	case "list":
		return w.handleList(ctx, &params, rctx)
	case "get":
		return w.handleGet(ctx, &params, rctx)
	case "delete":
		return w.handleDelete(ctx, &params, rctx)
	default:
		return NewTextErrorResponse(fmt.Sprintf("Unknown action: %s", params.Action)), nil
	}
}

func (w *worktreeTool) handleCreate(ctx context.Context, p *WorktreeParams, rc *rctx.ToolContext) (ToolResponse, error) {
	fail := func(format string, args ...any) (ToolResponse, error) {
		return NewTextErrorResponse("Failed to create worktree: " + fmt.Sprintf(format, args...)), nil
	}
	if p.Name == "" {
		return NewTextErrorResponse("Name is required for create action"), nil
	}
	if err := validateWorktreeName(p.Name); err != nil {
		return fail("%v", err)
	}
	// Exact paths, validated before any git work so a bad entry is an error
	// rather than a worktree that silently lacks its .env.
	copyPaths, err := copypath.CleanAll(p.CopyFiles)
	if err != nil {
		return fail("invalid copy_files: %v", err)
	}
	project, err := w.project(ctx, rc)
	if err != nil {
		return fail("%v", err)
	}

	// Resolved once: every command below, and the owner recorded on the row,
	// must name the same machine.
	machine, err := w.runMachine(ctx)
	if err != nil {
		return fail("%v", err)
	}
	// The repos are the run machine's checkout of the project: the dispatcher
	// resolved it for the machine this call is pinned to (and refused the
	// call, with the way out, when that machine has none).
	checkout := rc.Project.Checkout
	if checkout == "" {
		return fail("this run's machine has no checkout of the project; switch the chat to a machine that has it, or clone the project onto this one")
	}
	if p.BaseBranchRepo != "" && p.BaseBranch == "" {
		return fail("base_branch_repo needs base_branch: name the branch that repository starts from")
	}
	// Before base_branch_repo is checked: it may name a repository cloned
	// into the project since it was registered.
	repos, err := w.projectRepos(ctx, rc, project, machine, checkout)
	if err != nil {
		return fail("%v", err)
	}

	// base_branch_repo scopes the base to one repository; the rest start
	// from their own default branch (the daemon's detection).
	globalBase, baseBranches := p.BaseBranch, map[string]string(nil)
	if p.BaseBranchRepo != "" {
		target := baseBranchRepo(repos, p.BaseBranchRepo)
		if target == nil {
			return fail("base_branch_repo %q is not a repository of this project (its repositories: %s)", p.BaseBranchRepo, repoNames(repos))
		}
		globalBase, baseBranches = "", map[string]string{target.ID: p.BaseBranch}
	}

	var chatID *string
	if rc.ChatID != "" {
		id := rc.ChatID
		chatID = &id
	}
	// When working inside a worktree, copy_files come from it, so the new
	// workspace gets this one's .env and friends. The main checkout is the
	// default source.
	copySource := ""
	if rc.Worktree != nil && rc.Worktree.ID != "" {
		copySource = rc.Worktree.Path
	}
	req := workspacecreate.Request{
		Project:       project,
		Checkout:      checkout,
		Repos:         repos,
		Name:          p.Name,
		Branch:        p.Branch,
		BaseBranch:    globalBase,
		BaseBranches:  baseBranches,
		Force:         p.Force,
		CopyPaths:     copyPaths,
		CopySource:    copySource,
		ChatID:        chatID,
		OwnerDaemonID: machine.daemonID,
	}
	// The name is the handle agents pass to spawn(worktree=<name>): one live
	// worktree per name. Insert applies the rule, shared with the UI's create.
	wt, err := workspacecreate.Insert(ctx, w.repo, machine, req)
	if err != nil {
		var held *workspacecreate.NameTakenError
		var branchHeld *workspacecreate.BranchHeldError
		switch {
		case errors.As(err, &held):
			return fail("%s", nameTakenReason(held.Holder, p.Name))
		case errors.Is(err, core.ErrWorktreeNameTaken):
			return fail("%s", nameTakenReason(nil, p.Name))
		case errors.As(err, &branchHeld):
			return fail("%v (set the branch parameter)", branchHeld)
		case svcerr.IsUserError(err):
			// e.g. a branch name git would refuse; the text says what to change.
			return fail("%v", err)
		}
		return fail("record the worktree: %v", err)
	}

	// Creation spans many seconds across repos and must not die with the
	// tool call's own deadline half way: that would leave checkouts the
	// rollback never saw.
	createCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), worktreeCreateMax)
	defer cancel()
	report, finishErr := workspacecreate.FinishWithReport(createCtx, w.repo, machine, req, wt)
	// Settled either way (ACTIVE or FAILED): tell connected clients.
	w.emitChanged(ctx, machine.userID, project.ID, wt.ID)
	if finishErr != nil {
		var noBase *workspacecreate.BaseNotFoundError
		if errors.As(finishErr, &noBase) && len(repos) > 1 && p.BaseBranchRepo == "" {
			return fail("%v. If the branch exists in one repository only, pass base_branch_repo=<that repository> as well: the other repositories then start from their default branch. (The attempt is recorded as a failed worktree named '%s'; creating again with that name replaces it.)", finishErr, p.Name)
		}
		return fail("%v (the attempt is recorded as a failed worktree named '%s'; creating again with that name replaces it)", finishErr, p.Name)
	}

	info := w.info(wt, repos)
	info.SessionID = rc.ChatID
	celData := map[string]interface{}{
		"id":          info.ID,
		"name":        info.Name,
		"path":        info.Path,
		"branch":      info.Branch,
		"base_branch": info.BaseBranch,
		"project_id":  info.ProjectID,
		"session_id":  info.SessionID,
		"status":      string(info.Status),
		"checkouts":   info.Checkouts,
	}
	metadata := WorktreeResponseMetadata{
		Action:      "create",
		WorktreeID:  info.ID,
		Path:        info.Path,
		Branch:      info.Branch,
		StoredInCEL: celData,
	}

	var content strings.Builder
	fmt.Fprintf(&content, "Created worktree '%s':\n- ID: %s\n- Path (workspace root): %s\n- Branch: %s\n- Base Branch: %s\n",
		info.Name, info.ID, info.Path, info.Branch, info.BaseBranch)
	writeCheckouts(&content, repos, info.Checkouts)
	if len(report.CopyNotes) > 0 {
		content.WriteString("\nBefore you build or test in it:\n")
		for _, note := range report.CopyNotes {
			fmt.Fprintf(&content, "- %s\n", note)
		}
	}
	fmt.Fprintf(&content, "\nIt appears in the Reliant sidebar. To work in it, pass spawn(worktree=%q) to run a sub-agent there, or use the paths above.\n", info.Name)
	content.WriteString("Worktree data stored in CEL context as 'worktree_data'.")

	return WithResponseMetadata(NewTextResponse(content.String()), metadata), nil
}

func (w *worktreeTool) handleList(ctx context.Context, p *WorktreeParams, rc *rctx.ToolContext) (ToolResponse, error) {
	if w.repo == nil {
		return NewTextErrorResponse("Database not available for listing worktrees"), nil
	}
	// Paging is opt-in: a list without limit or page_token returns every
	// worktree, as it did before paging existed, so no caller is silently cut
	// short.
	paged := p.Limit != 0 || strings.TrimSpace(p.PageToken) != ""
	limit := p.Limit
	switch {
	case limit < 0:
		return NewTextErrorResponse("limit must not be negative"), nil
	case limit == 0:
		limit = worktreeListLimit
	case limit > worktreeListMax:
		limit = worktreeListMax
	}
	offset, err := decodeOffsetToken(p.PageToken)
	if err != nil {
		return NewTextErrorResponse(err.Error()), nil
	}
	project, err := w.project(ctx, rc)
	if err != nil {
		return NewTextErrorResponse(fmt.Sprintf("Failed to list worktrees: %v", err)), nil
	}
	rows, err := w.listAll(ctx, project.ID, p.Archived)
	if err != nil {
		return NewTextErrorResponse(fmt.Sprintf("Failed to list worktrees: %v", err)), nil
	}
	if filter := strings.ToLower(strings.TrimSpace(p.Filter)); filter != "" {
		matched := rows[:0:0]
		for _, row := range rows {
			if strings.Contains(strings.ToLower(row.Name), filter) || strings.Contains(strings.ToLower(row.Branch), filter) {
				matched = append(matched, row)
			}
		}
		rows = matched
	}
	total := len(rows)
	if total == 0 {
		if p.Filter != "" {
			return NewTextResponse(fmt.Sprintf("No worktrees match %q", p.Filter)), nil
		}
		return NewTextResponse("No worktrees found"), nil
	}
	if offset >= total {
		return NewTextErrorResponse(fmt.Sprintf("page_token is past the end: there are %d worktree(s); list again without page_token", total)), nil
	}
	page := rows
	next := ""
	if paged {
		page = rows[offset:min(offset+limit, total)]
		if offset+len(page) < total {
			next = encodeOffsetToken(offset + len(page))
		}
	}
	repos := w.reposForDisplay(ctx, rc, project)

	worktrees := make([]*WorktreeInfo, len(page))
	var content strings.Builder
	if offset == 0 && next == "" {
		fmt.Fprintf(&content, "Found %d worktrees:\n\n", total)
	} else {
		fmt.Fprintf(&content, "Found %d worktrees; showing %d-%d:\n\n", total, offset+1, offset+len(page))
	}
	for i, row := range page {
		info := w.info(row, repos)
		worktrees[i] = info
		fmt.Fprintf(&content, "%d. %s\n   Status: %s\n", offset+i+1, info.Name, info.Status)
		if info.ArchivedAt != nil {
			fmt.Fprintf(&content, "   Archived: %s\n", info.ArchivedAt.Format("2006-01-02 15:04:05"))
		}
		if info.Path != "" {
			fmt.Fprintf(&content, "   Path: %s\n", info.Path)
		}
		fmt.Fprintf(&content, "   Branch: %s\n", info.Branch)
		if info.BaseBranch != "" {
			fmt.Fprintf(&content, "   Base Branch: %s\n", info.BaseBranch)
		}
		if row.IsMain {
			content.WriteString("   Main checkout: true\n")
		}
		if info.DaemonID != "" {
			fmt.Fprintf(&content, "   Owner machine (daemon): %s\n", info.DaemonID)
		}
		if info.SessionID != "" {
			fmt.Fprintf(&content, "   Chat: %s\n", info.SessionID)
		}
		content.WriteString("\n")
	}
	if next != "" {
		fmt.Fprintf(&content, "next_page_token: %s\n%d more: call worktree again with action \"list\" and page_token %q (same filter and archived).\n", next, total-offset-len(page), next)
	} else if !paged && total > worktreeListLimit {
		fmt.Fprintf(&content, "All %d worktrees are listed. To read fewer at a time, pass limit (then page_token), or narrow with filter.\n", total)
	}
	return WithResponseMetadata(NewTextResponse(content.String()), WorktreeResponseMetadata{Action: "list", Worktrees: worktrees, Total: total, NextPageToken: next}), nil
}

func (w *worktreeTool) handleGet(ctx context.Context, p *WorktreeParams, rc *rctx.ToolContext) (ToolResponse, error) {
	if p.Name == "" {
		return NewTextErrorResponse("Name is required for get action"), nil
	}
	if w.repo == nil {
		return NewTextErrorResponse("Database not available for getting worktree"), nil
	}
	project, err := w.project(ctx, rc)
	if err != nil {
		return NewTextErrorResponse(fmt.Sprintf("Failed to get worktree: %v", err)), nil
	}
	row, err := w.byName(ctx, project.ID, p.Name)
	if err != nil {
		return NewTextErrorResponse(fmt.Sprintf("Failed to get worktree: %v", err)), nil
	}
	if row == nil {
		return NewTextErrorResponse(fmt.Sprintf("Worktree '%s' not found", p.Name)), nil
	}
	repos := w.reposForDisplay(ctx, rc, project)
	info := w.info(row, repos)

	celData := map[string]interface{}{
		"id":          info.ID,
		"name":        info.Name,
		"path":        info.Path,
		"branch":      info.Branch,
		"base_branch": info.BaseBranch,
		"project_id":  info.ProjectID,
		"session_id":  info.SessionID,
		"status":      string(info.Status),
		"checkouts":   info.Checkouts,
	}
	chats, chatsErr := w.chatsIn(ctx, row.ID)
	metadata := WorktreeResponseMetadata{
		Action:      "get",
		WorktreeID:  info.ID,
		Path:        info.Path,
		Branch:      info.Branch,
		Chats:       chats,
		StoredInCEL: celData,
	}

	var content strings.Builder
	fmt.Fprintf(&content, "Worktree: %s\n- ID: %s\n- Status: %s\n- Path (workspace root): %s\n- Branch: %s\n- Base Branch: %s\n- Owner machine (daemon): %s\n- Created: %s\n- Last Active: %s\n",
		info.Name, info.ID, info.Status, info.Path, info.Branch, info.BaseBranch, info.DaemonID,
		info.CreatedAt.Format("2006-01-02 15:04:05"), info.LastActive.Format("2006-01-02 15:04:05"))
	writeCheckouts(&content, repos, info.Checkouts)
	switch {
	case chatsErr != nil:
		fmt.Fprintf(&content, "- Chats: could not be listed (%v)\n", chatsErr)
	case len(chats) == 0:
		content.WriteString("- Chats: none of yours is bound to it\n")
	default:
		content.WriteString("- Chats bound to it (most recently active first):\n")
		for _, c := range chats {
			title := c.Title
			if title == "" {
				title = "(untitled)"
			}
			fmt.Fprintf(&content, "  - %s (id %s), %s, last active %s\n", title, c.ID, c.State, c.LastActive.Format("2006-01-02 15:04:05"))
		}
		if len(chats) == worktreeGetChats {
			fmt.Fprintf(&content, "  (the %d most recently active; there may be more)\n", worktreeGetChats)
		}
	}
	content.WriteString("\nWorktree data stored in CEL context as 'worktree_data'")
	return WithResponseMetadata(NewTextResponse(content.String()), metadata), nil
}

// handleDelete archives the worktree. It never removes the directory itself:
// removing a workspace is the reclaim loop's job (worktreesweep), which does it
// only for a directory that is clean, pushed and not in use, and honours the
// user's "keep everything" setting. Like archiving from the UI, it asks for one
// settle attempt right away (settleArchived); the sweep, which runs in the API
// server every ten minutes over every archived row, catches whatever that
// attempt could not.
func (w *worktreeTool) handleDelete(ctx context.Context, p *WorktreeParams, rc *rctx.ToolContext) (ToolResponse, error) {
	fail := func(format string, args ...any) (ToolResponse, error) {
		return NewTextErrorResponse("Failed to delete worktree: " + fmt.Sprintf(format, args...)), nil
	}
	if p.Name == "" {
		return NewTextErrorResponse("Name is required for delete action"), nil
	}
	if err := validateWorktreeName(p.Name); err != nil {
		return fail("%v", err)
	}
	if w.repo == nil {
		return fail("database not available")
	}
	project, err := w.project(ctx, rc)
	if err != nil {
		return fail("%v", err)
	}
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || userID == "" {
		return fail("no user in the tool context")
	}
	row, err := w.byName(ctx, project.ID, p.Name)
	if err != nil {
		return fail("%v", err)
	}
	if row == nil {
		return fail("worktree '%s' not found", p.Name)
	}
	switch {
	case row.IsMain:
		return fail("'%s' is the project's main checkout", p.Name)
	case rc.Worktree != nil && rc.Worktree.ID != "" && rc.Worktree.ID == row.ID:
		return fail("'%s' is the worktree this chat is working in; delete it from another chat or the Reliant UI", p.Name)
	case row.Status == int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_CREATING):
		return fail("'%s' is still being created", p.Name)
	}
	if busy, err := w.liveChatIn(ctx, row.ID); err != nil {
		return fail("%v", err)
	} else if busy != "" {
		return fail("chat %s is working in '%s'; archive that chat or the worktree from the Reliant UI", busy, p.Name)
	}
	// A sub-agent spawned into the worktree binds its thread, not a chat, so
	// the check above never sees it. While its run is live it is still
	// working there: archiving under it stops every machine tool it calls
	// (obs 0cea454a). Finished sub-agents do not block (owner, 2026-11-27).
	if run, err := w.repo.GetLiveBoundThreadRunForWorktree(ctx, row.ID); err != nil {
		return fail("look up sub-agents working in the worktree: %v", err)
	} else if run != nil {
		return fail("sub-agent %s is %s in '%s' (run %s). Stop it first with spawn_stop(agent_id=%q) and confirm with spawn_status(agent_id=%q, wait: true), or let it finish, then delete the worktree",
			run.ThreadID, run.Status.Label(), p.Name, run.WorkflowID, run.ThreadID, run.ThreadID)
	}

	if err := w.repo.ArchiveWorktree(ctx, row.ID); err != nil {
		return fail("archive: %v", err)
	}
	w.emitChanged(ctx, userID, project.ID, row.ID)
	w.settleArchived(ctx, userID, rc, row)

	content := fmt.Sprintf("Archived worktree '%s'. Its directory is removed later, only if it is clean, its work is pushed or already merged, and it is unused; otherwise it is kept and listed in the Reliant inbox.", p.Name)
	return WithResponseMetadata(NewTextResponse(content), WorktreeResponseMetadata{Action: "delete", WorktreeID: row.ID}), nil
}

// settleArchived asks the owning daemon to remove the archived worktree's
// directory if that is safe, on a context detached from the tool call: the
// archive has already succeeded, and a run that ends must not abandon a
// half-finished removal. The daemon judges the directory; whatever it declines
// is recorded and offered in the storage inbox.
//
// The settle runs git in the owner's checkout of the project. The only
// checkout this tool knows is the run machine's (rc.Project.Checkout), so a
// worktree owned by another machine is left to the sweep, which joins each
// row to its owner's checkout.
func (w *worktreeTool) settleArchived(ctx context.Context, userID string, rc *rctx.ToolContext, row *db.Worktree) {
	if w.settler == nil || rc.Project == nil || rc.Project.Checkout == "" {
		return
	}
	if owner := ownerOf(row); owner == "" || owner != w.runDaemonID(ctx, userID) {
		return
	}
	projectPath := rc.Project.Checkout
	if w.records == nil {
		return
	}
	archived, err := w.records.GetWorktree(ctx, row.ID)
	if err != nil || archived == nil {
		return
	}
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), worktreeSettleTimeout)
	go func() {
		defer cancel()
		w.settler.Settle(bg, userID, &core.ReclaimCandidate{Worktree: archived, OwnerUserID: userID, ProjectPath: projectPath})
	}()
}

// workspaceMachine is a workspacecreate.Machine bound to the run's machine.
type workspaceMachine struct {
	RunMachine
	userID   string
	daemonID string
}

// Send implements workspacecreate.Machine.
func (m *workspaceMachine) Send(ctx context.Context, commandType string, payload, resp any, timeoutMs int32) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("%s: marshal request: %w", commandType, err)
	}
	// What a workspace brings along (copy_files) is a read of the machine.
	var scope *daemonpolicy.FileScope
	if commandType == "worktree.copy_paths" {
		scope = daemonpolicy.FileScopeFromContext(ctx)
	}
	if scope != nil {
		if body, err = daemonpolicy.WithJSONKey(body, daemonpolicy.FileScopeKey, scope); err != nil {
			return fmt.Errorf("%s: %w", commandType, err)
		}
	}
	raw, err := m.RunMachine.Send(ctx, m.userID, m.daemonID, commandType, body, timeoutMs)
	if err != nil {
		return fmt.Errorf("%s: %w", commandType, err)
	}
	daemon.NoteFileScope(ctx, scope, commandType, raw)
	if resp == nil {
		return nil
	}
	if err := json.Unmarshal(raw, resp); err != nil {
		return fmt.Errorf("%s: decode reply: %w", commandType, err)
	}
	return nil
}

// SendDaemonCommand implements repo.DaemonCommander: adoption asks the same
// machine the worktree will be created on.
func (m *workspaceMachine) SendDaemonCommand(ctx context.Context, _, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
	return m.RunMachine.Send(ctx, m.userID, m.daemonID, commandType, payload, timeoutMs)
}

// ownerOf is the machine a worktree row records as holding its checkouts.
func ownerOf(row *db.Worktree) string {
	if row == nil || row.DaemonID == nil {
		return ""
	}
	return *row.DaemonID
}

// runDaemonID is the machine this run's tools execute on, "" when unknown.
func (w *worktreeTool) runDaemonID(ctx context.Context, userID string) string {
	if w.machine == nil {
		return ""
	}
	id, err := w.machine.DaemonID(ctx, userID)
	if err != nil {
		return ""
	}
	return id
}

// runMachine resolves the machine this run's tools execute on.
func (w *worktreeTool) runMachine(ctx context.Context) (*workspaceMachine, error) {
	if w.machine == nil {
		return nil, errors.New("no machine can be reached from here to run git")
	}
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || userID == "" {
		return nil, errors.New("no user in the tool context")
	}
	daemonID, err := w.machine.DaemonID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("resolve the run's machine: %w", err)
	}
	return &workspaceMachine{RunMachine: w.machine, userID: userID, daemonID: daemonID}, nil
}

// project is the chat's project row: its id, name and remote, for the
// records a workspace writes and the errors that name it. Its Path is the
// creating machine's and is never used; the checkout on the run's machine is
// rc.Project.Checkout.
func (w *worktreeTool) project(ctx context.Context, rc *rctx.ToolContext) (*db.Project, error) {
	if w.repo == nil || w.records == nil {
		return nil, errors.New("database not available")
	}
	if rc == nil || rc.Project == nil || rc.Project.ID == "" {
		return nil, errors.New("this chat has no project")
	}
	project, err := w.records.GetProject(ctx, rc.Project.ID)
	if err != nil {
		return nil, fmt.Errorf("load the chat's project: %w", err)
	}
	return project, nil
}

// projectRepos lists the repositories a workspace gets a checkout of: the
// chat's, else the registry's, with any nested repository cloned into the
// project since (repopkg.RefreshFromDaemon); else whatever exists on the
// machine (the registry trails the filesystem after a manual `git init`).
func (w *worktreeTool) projectRepos(ctx context.Context, rc *rctx.ToolContext, project *db.Project, m *workspaceMachine, checkout string) ([]*core.Repo, error) {
	repos := rc.Repos
	if len(repos) == 0 {
		var err error
		repos, err = w.repo.ListReposByProject(ctx, project.ID)
		if err != nil {
			return nil, fmt.Errorf("list the project's repositories: %w", err)
		}
	}
	if len(repos) > 0 {
		return repopkg.RefreshFromDaemon(ctx, w.repo, m, m.userID, project, checkout, repos), nil
	}
	repos, err := repopkg.AdoptFromDaemon(ctx, w.repo, m, m.userID, project, checkout)
	if err != nil {
		return nil, fmt.Errorf("could not check the project for git repositories on this run's machine: %w", err)
	}
	if len(repos) == 0 {
		return nil, errors.New(repopkg.NoReposMessage(checkout))
	}
	return repos, nil
}

// reposForDisplay is projectRepos without side effects, for list/get.
func (w *worktreeTool) reposForDisplay(ctx context.Context, rc *rctx.ToolContext, project *db.Project) []*core.Repo {
	if len(rc.Repos) > 0 {
		return rc.Repos
	}
	repos, err := w.repo.ListReposByProject(ctx, project.ID)
	if err != nil {
		logging.WarnContext(ctx, "worktree tool: could not list repos", "projectID", project.ID, "error", err)
		return nil
	}
	return repos
}

// listAll pages through the project's worktree rows.
func (w *worktreeTool) listAll(ctx context.Context, projectID string, includeArchived bool) ([]*db.Worktree, error) {
	var out []*db.Worktree
	for offset := 0; ; offset += worktreeListPage {
		rows, err := w.repo.ListWorktrees(ctx, db.WorktreeFilters{
			ProjectID: &projectID, IncludeArchived: includeArchived, Limit: worktreeListPage, Offset: offset,
		})
		if err != nil {
			return nil, fmt.Errorf("look up worktrees: %w", err)
		}
		out = append(out, rows...)
		if len(rows) < worktreeListPage {
			return out, nil
		}
	}
}

// byName returns the project's live worktree called name, or nil. Archived
// rows are not found by name: a name can be reused once its worktree is
// archived, so it identifies the live row only.
func (w *worktreeTool) byName(ctx context.Context, projectID, name string) (*db.Worktree, error) {
	return w.repo.GetLiveWorktreeByName(ctx, projectID, name)
}

// chatsIn lists the caller's chats bound to the worktree, archived ones
// included, most recently active first.
func (w *worktreeTool) chatsIn(ctx context.Context, worktreeID string) ([]WorktreeChatInfo, error) {
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || userID == "" {
		return nil, errors.New("the calling user is unknown")
	}
	if w.chats == nil {
		return nil, errors.New("chats are not available in this runtime")
	}
	rows, err := w.chats.ListChatsForWorktree(ctx, userID, worktreeID, worktreeGetChats)
	if err != nil {
		return nil, fmt.Errorf("look up chats bound to the worktree: %w", err)
	}
	chats := make([]WorktreeChatInfo, len(rows))
	for i, row := range rows {
		chats[i] = WorktreeChatInfo{ID: row.ChatID, Title: row.Title, State: chatStateName(row.State), LastActive: row.LastActive}
	}
	return chats, nil
}

// chatStateName is a chat's state as get shows it: "active" or "archived".
func chatStateName(state core.ChatState) string {
	if state == core.ChatStateArchived {
		return "archived"
	}
	return "active"
}

// liveChatIn returns the id of a non-archived chat bound to the worktree, or "".
func (w *worktreeTool) liveChatIn(ctx context.Context, worktreeID string) (string, error) {
	if w.chats == nil {
		return "", fmt.Errorf("cannot check whether chats are using the worktree: chat store is unavailable")
	}
	id, err := w.chats.GetLiveChatIDForWorktree(ctx, worktreeID)
	if err != nil {
		return "", fmt.Errorf("look up chats using the worktree: %w", err)
	}
	return id, nil
}

// emitChanged tells the user's connected clients the worktree list changed.
func (w *worktreeTool) emitChanged(ctx context.Context, userID, projectID, worktreeID string) {
	if w.refetch == nil {
		return
	}
	if err := w.refetch.EmitUserRefetch(ctx, userID, core.RefetchWorktreeChanges, core.RefetchOpts{
		ProjectID: &projectID, WorktreeID: &worktreeID,
	}); err != nil {
		logging.WarnContext(ctx, "worktree tool: could not emit worktree refetch", "worktreeID", worktreeID, "error", err)
	}
}

// info converts a row, with each repository's checkout under the root.
func (w *worktreeTool) info(row *db.Worktree, repos []*core.Repo) *WorktreeInfo {
	info := &WorktreeInfo{
		ID:         row.ID,
		Name:       row.Name,
		Path:       row.Path,
		Branch:     row.Branch,
		BaseBranch: row.BaseBranch,
		ProjectID:  row.ProjectID,
		Status:     worktreeStatusName(row.Status),
		CreatedAt:  row.CreatedAt,
		UpdatedAt:  row.UpdatedAt,
		LastActive: row.LastActive,
		ArchivedAt: row.DeletedAt,
	}
	if row.ChatID != nil {
		info.SessionID = *row.ChatID
	}
	if row.DaemonID != nil {
		info.DaemonID = *row.DaemonID
	}
	if row.Path != "" && len(repos) > 0 {
		info.Checkouts = make(map[string]string, len(repos))
		for _, repo := range repos {
			info.Checkouts[repo.Name] = checkoutPath(row.Path, repo)
		}
	}
	return info
}

// baseBranchRepo is the repository base_branch_repo names: by name, or by
// its path relative to the project root.
func baseBranchRepo(repos []*core.Repo, want string) *core.Repo {
	slash := func(p string) string { return strings.Trim(strings.ReplaceAll(p, `\`, "/"), "/") }
	for _, repo := range repos {
		if repo.Name == want || (repo.RelativePath != "" && slash(repo.RelativePath) == slash(want)) {
			return repo
		}
	}
	return nil
}

func repoNames(repos []*core.Repo) string {
	names := make([]string, 0, len(repos))
	for _, repo := range repos {
		names = append(names, repo.Name)
	}
	return strings.Join(names, ", ")
}

// checkoutPath is where a repository's checkout sits in a workspace. The
// workspace belongs to the user's machine, so the path rules are its own.
func checkoutPath(root string, repo *core.Repo) string {
	if repo.RelativePath == "" {
		return root
	}
	return ospath.Join(root, repo.RelativePath)
}

func writeCheckouts(b *strings.Builder, repos []*core.Repo, checkouts map[string]string) {
	if len(checkouts) == 0 {
		return
	}
	b.WriteString("- Checkouts (one per repository, each on the branch above):\n")
	for _, repo := range repos {
		if path, ok := checkouts[repo.Name]; ok {
			fmt.Fprintf(b, "  - %s: %s\n", repo.Name, path)
		}
	}
}

func worktreeStatusName(status int32) WorktreeStatus {
	switch reliantv1.WorktreeStatus(status) {
	case reliantv1.WorktreeStatus_WORKTREE_STATUS_COMPLETED:
		return WorktreeStatusCompleted
	case reliantv1.WorktreeStatus_WORKTREE_STATUS_ABANDONED:
		return WorktreeStatusAbandoned
	case reliantv1.WorktreeStatus_WORKTREE_STATUS_MERGING:
		return WorktreeStatusMerging
	case reliantv1.WorktreeStatus_WORKTREE_STATUS_CREATING:
		return WorktreeStatusCreating
	case reliantv1.WorktreeStatus_WORKTREE_STATUS_FAILED:
		return WorktreeStatusFailed
	default:
		return WorktreeStatusActive
	}
}

// nameTakenReason says why a name cannot be used. Only a live worktree holds a
// name (a failed one is replaced by a retry, an archived one releases it), so
// holder, nil when a concurrent create won the race, is always live.
func nameTakenReason(holder *db.Worktree, name string) string {
	if holder != nil && holder.Status == int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_CREATING) {
		return fmt.Sprintf("a worktree named '%s' is still being created; pick another name or wait for it", name)
	}
	return fmt.Sprintf("a worktree named '%s' already exists in this project; pick another name, or delete the old one (action delete) to reuse the name", name)
}

// validateWorktreeName refuses a name that is not one plain path segment: it
// becomes the prefix of a directory on the user's machine.
func validateWorktreeName(name string) error {
	if name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") || strings.TrimSpace(name) != name {
		return fmt.Errorf("invalid worktree name %q: use a single directory name, without slashes", name)
	}
	return nil
}

// IsReadOnly implements ReadOnlyTool
func (w *worktreeTool) IsReadOnly() bool {
	return false // Worktree operations modify file system
}
