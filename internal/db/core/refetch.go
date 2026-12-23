package core

// RefetchType identifies what data the frontend should re-fetch.
type RefetchType string

const (
	RefetchWorktreeChanges    RefetchType = "worktree_changes"
	RefetchWorkflowExecutions RefetchType = "workflow_executions"
	RefetchConfigHealth       RefetchType = "config_health"
	RefetchPlanTasks          RefetchType = "plan_tasks"
	RefetchFileTree           RefetchType = "file_tree"
	// RefetchAgentMailbox is chat-scoped: a thread in the chat gained a queued
	// agent message, so the pending-queue strip should re-read its mailbox.
	RefetchAgentMailbox RefetchType = "agent_mailbox"
	// RefetchInbox is user-scoped: the inbox gained or lost an item that no
	// chat activity change announces — an async question, which is no gate,
	// so the chat's activity does not move when one is asked or answered.
	RefetchInbox RefetchType = "inbox"
	// RefetchProjectOrgMoved is project-scoped: the project, its chats, runs
	// and triggers moved to another org (MoveProjectOrg), so every list that
	// follows the active org is stale.
	RefetchProjectOrgMoved RefetchType = "project_org_moved"
	// RefetchWaits is chat-scoped: one of the chat's waits was registered,
	// checked, resolved, delivered or cancelled, so its waiting card and
	// composer band should re-read them.
	RefetchWaits RefetchType = "waits"
)

// RefetchData is the JSON payload of a refetch update, on either stream.
type RefetchData struct {
	Type RefetchType `json:"type"`
	// FilesOnly is RefetchOpts.FilesOnly, on every RefetchWorktreeChanges and
	// on nothing else. It is stated when false too: a client reads its absence
	// as a server from before the field, whose event may be either.
	FilesOnly *bool `json:"files_only,omitempty"`
}

// RefetchOpts scopes a user-level refetch to the project, worktree or chat it
// is about.
type RefetchOpts struct {
	ProjectID  *string
	WorktreeID *string
	ChatID     *string
	// FilesOnly says a RefetchWorktreeChanges is about the workspace's files
	// alone (a tool call edited them): of its row only last_active may have
	// moved, so no list of workspaces gained, lost or renamed one. Set it only
	// where that is certain.
	FilesOnly bool
}
