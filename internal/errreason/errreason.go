// Copyright (c) 2025 Reliant Labs

// Package errreason is the vocabulary of reasons this server puts in
// x-forge-error-reason (svcerr.ReasonHeader) for the failures the UI branches
// on. One place, so a producer and a reviewer can see the whole contract.
//
// The web's copy is the closed union in frontends/web/src/lib/errorReasons.ts;
// the spelling here is the source of truth, and a value is never reused for a
// different meaning. A producer stamps a reason with svcerr.WithReason and
// leaves its message alone: desktop builds from before the reason still match
// on the text (research/forge-migration/13-p9-frontend-plan.md §7).
package errreason

const (
	// DaemonStarting: a daemon record exists but has not registered yet
	// (toolexec.ErrDaemonPending). Unavailable; wait and retry.
	DaemonStarting = "daemon_starting"
	// DaemonSuspended: the machine is asleep (toolexec.ErrDaemonSuspended).
	// Unavailable; a message wakes it.
	DaemonSuspended = "daemon_suspended"
	// DaemonWaking: the server woke the machine for this request
	// (machinewake). Unavailable; retry shortly.
	DaemonWaking = "daemon_waking"
	// DaemonNotConnected: the machine's daemon has no responder on NATS —
	// closed or restarting. Unavailable.
	DaemonNotConnected = "daemon_not_connected"
	// DaemonReconnecting: the machine registered a fresh stream but has not
	// answered on it yet (toolexec.ErrDaemonReconnecting). Unavailable; the
	// request was never sent, retry shortly.
	DaemonReconnecting = "daemon_reconnecting"
	// DaemonInterrupted: the machine's connection closed while the request
	// was in flight (toolexec.ErrDaemonConnectionInterrupted). Unavailable; it
	// may have run, so a client repeats it only when it is a read.
	DaemonInterrupted = "daemon_interrupted"
	// NoDaemon: no machine exists for the request at all
	// (toolexec.ErrNoDaemon). FailedPrecondition; nothing to wait for.
	NoDaemon = "no_daemon"
	// WorktreeRecovering: the machine refused new work in a worktree for a
	// moment, while it finalizes that worktree's recovery
	// (toolexec.ErrRecoveryFinalizing). Unavailable; nothing ran, retry
	// shortly. Not a connecting reason: the machine is up.
	WorktreeRecovering = "worktree_recovering"

	// WorkLimit: a create past what an organization, or one task or goal, may
	// hold (work.ErrLimit). ResourceExhausted; the message says what is full
	// and what makes room. Retrying does not help.
	WorkLimit = "work_limit"

	// ChatNotStarted: SendMessage on a chat whose root run has not started.
	// FailedPrecondition; the client calls StartChat.
	ChatNotStarted = "chat_not_started"
	// ChatHeld: the chat is held for a reason the message names, and starts or
	// continues no run (internal/chathold). FailedPrecondition; nothing was
	// saved.
	ChatHeld = "chat_held"
	// RunNoListeningAgent: input to a live run in which no agent is running
	// right now (a workflow between its agent steps). FailedPrecondition;
	// nothing was queued. SignalRun reports it as delivered=false with this
	// value in not_delivered_reason (and NotDeliveredHeader) instead.
	RunNoListeningAgent = "run_no_listening_agent"
	// RunRecipientAmbiguous: input to a run with several agents running in
	// parallel that names none of them. FailedPrecondition; the message lists
	// them, and the caller resends naming one (target thread).
	RunRecipientAmbiguous = "run_recipient_ambiguous"
	// ChatPersonallyFunded is an older server's refusal of a chat member's
	// send to a chat its owner put on their own AI account.
	//
	// Deprecated: nothing refuses with it now, as a member's message runs on
	// the account the chat already uses (control-plane
	// docs/design/chat-collaboration.md §5.3). Clients keep reading it from an
	// older server.
	ChatPersonallyFunded = "chat_personally_funded"
	// NeedsManage: a chat member's request asked for something their level
	// does not cover and a manager's does (a reply that sets the workflow,
	// the mode, a parameter or a preset). PermissionDenied; resend without
	// it (chat-collaboration.md §5.2).
	NeedsManage = "needs_manage"
	// NeedsOwner: a chat member's request asked for something only the
	// chat's owner may do (a system-role message). PermissionDenied.
	NeedsOwner = "needs_owner"
	// MemberAttachmentsUnsupported: a chat member's send named an attachment.
	// An attachment in a chat's message must be the chat owner's own, so a
	// member's reply is text only. FailedPrecondition, the same answer
	// whatever the ids are; resend without them (chat-collaboration.md §6.4).
	MemberAttachmentsUnsupported = "member_attachments_unsupported"
	// ReplyQueueFull: a chat member already has the most undelivered queued
	// messages one person may hold in someone else's chat.
	// ResourceExhausted; send again once the run has read some
	// (chat-collaboration.md §7).
	ReplyQueueFull = "reply_queue_full"
	// StaleRevision: a save raced a newer revision of the same definition.
	// Aborted; reload and retry.
	StaleRevision = "stale_revision"
	// ProcessNotRunning: killing a background process that already exited.
	// FailedPrecondition; the desired state already holds.
	ProcessNotRunning = "process_not_running"
	// ForgeAPIDisabled: the operator turned the forge rpc surface off
	// (RELIANT_DISABLE_FORGE_API). FailedPrecondition.
	ForgeAPIDisabled = "forge_api_disabled"
	// ForgeCommandFailed: the machine ran forge for a forge.* rpc and forge
	// exited non-zero with no report (handlers/forge). FailedPrecondition;
	// the message is the machine's own account of it, forge's stderr
	// included, which the client shows as the reason rather than calling
	// the machine unreachable. The machine answered: retrying the same state
	// gives the same answer.
	ForgeCommandFailed = "forge_command_failed"
	// MachineForgeTooOld: ForgeCommandFailed whose cause is that the
	// machine's forge is older than the project's forge.yaml pins and the
	// pinned forge could not be fetched, so updating Reliant on that machine
	// fixes it. FailedPrecondition, with a google.rpc.ErrorInfo detail
	// (reason MACHINE_FORGE_TOO_OLD, domain reliantlabs.io) whose metadata
	// carries machine_forge_version, project_forge_version and daemon_id.
	MachineForgeTooOld = "machine_forge_too_old"
	// FileTooLargeToDownload: DownloadFile on a file over its whole-file cap
	// (25 MB). FailedPrecondition; the message names the size and the cap.
	FileTooLargeToDownload = "file_too_large_to_download"
	// RangedDownloadUnsupported: ReadFileRange or PrepareFolderArchive on a
	// machine whose Reliant predates ranged reads and folder archives.
	// FailedPrecondition; the message names the machine to update.
	RangedDownloadUnsupported = "ranged_download_unsupported"
	// FileChangedDuringDownload: ReadFileRange named an if_version the file
	// no longer has. FailedPrecondition; the download starts over.
	FileChangedDuringDownload = "file_changed_during_download"
	// FolderTooLargeToDownload: PrepareFolderArchive on a folder over the
	// archive cap (max_folder_archive_size, or the entry cap).
	// FailedPrecondition; the message names the limit.
	FolderTooLargeToDownload = "folder_too_large_to_download"
	// MachineNeedsUpdateForUploads: BeginFileUpload into the machine's
	// uploads folder (USER_UPLOADS) on a daemon too old to have it.
	// FailedPrecondition; the message names the machine to update.
	MachineNeedsUpdateForUploads = "machine_needs_update_for_uploads"
	// MachineBrowseUnsupported: ListMachineDirectory on a machine whose
	// daemon predates it. FailedPrecondition; updating Reliant on that
	// machine fixes it, and the Files tab says so instead of the machine view.
	MachineBrowseUnsupported = "machine_browse_unsupported"
	// FileListUnsupported: ListFilePaths on a machine whose daemon predates
	// it. FailedPrecondition; the quick file open falls back to GetFileTree.
	FileListUnsupported = "file_list_unsupported"
	// NotADirectory: ListMachineDirectory on a path that is a file.
	// FailedPrecondition; the client opens the path as a file instead.
	NotADirectory = "not_a_directory"
	// WorktreeSubAgentRunning: archiving a workspace (ArchiveWorktree, or
	// DeleteWorktree of a live one) while a sub-agent spawned into it has a
	// live run. FailedPrecondition; the message names the sub-agent and its
	// chat, and SubAgentChatHeader carries that chat's id so the client can
	// open it. Stopping the sub-agent, or letting it finish, clears it.
	WorktreeSubAgentRunning = "worktree_subagent_running"

	// ProjectCheckedOutElsewhere: a CreateProject of a folder that is a
	// checkout of a project the machine already has at another path (a linked
	// git worktree, a second clone). AlreadyExists; ExistingProjectIDHeader
	// carries the project's id.
	ProjectCheckedOutElsewhere = "project_checked_out_elsewhere"

	// IdempotencyKeyReused: a StartRun whose idempotency_key the caller
	// already used, within its 24 hours, with a different request
	// (internal/runstart). AlreadyExists; OriginalRunIDHeader carries the run
	// the key is bound to, when it is bound to one.
	IdempotencyKeyReused = "idempotency_key_reused"
	// IdempotencyKeyInFlight: a StartRun whose idempotency_key names a start
	// of the same request that is still in progress. Aborted; retry it.
	IdempotencyKeyInFlight = "idempotency_key_in_flight"
	// RateLimited: a service account's key, or its org's keys together, are
	// at one of their run-start limits (internal/runlimit): runs started per
	// minute, or runs pending or active at once. ResourceExhausted; nothing
	// was started. RetryAfterHeader and a google.rpc.RetryInfo detail say
	// when to retry.
	RateLimited = "rate_limited"

	// EngineNotEnabled: a reliant.engine.v1 rpc from an org that has not
	// been granted Reliant Engine (the org entitlement "engine", D14).
	// PermissionDenied; access is by request.
	EngineNotEnabled = "engine_not_enabled"
	// NoMachine: a reliant.engine.v1 StartRun asked for no machine
	// (Compute.no_machine) for a published workflow version that needs one
	// (a shell command, a file edit). FailedPrecondition; start it on the
	// app's machine (Compute.daemon_id) instead.
	NoMachine = "no_machine"

	// ScopeMissing is forge's accesstoken.ReasonScopeMissing: authenticated,
	// but the credential lacks a scope; the scopes ride
	// accesstoken.ScopesHeader. PermissionDenied.
	ScopeMissing = "scope_missing"
	// NoControlPlaneCredential: forge on the machine holds no usable
	// control-plane credential, or this server issues none. Signing in fixes
	// it, unless the server has no control plane at all.
	NoControlPlaneCredential = "no_control_plane_credential"
	// AccountRequired is control-plane's (internal/accountgate): what was asked
	// needs an email on the account of the org's owner, and there is none.
	// FailedPrecondition; its text says who adds it and where, and is passed on
	// as it is.
	AccountRequired = "account_required"

	// UpgradeRequired: the client named in the Reliant-Client header is older
	// than the minimum this server supports, or names no version while the
	// server refuses unidentified clients (ClientVersionPolicy).
	// FailedPrecondition, with a google.rpc.ErrorInfo detail (reason
	// UPGRADE_REQUIRED, domain reliantlabs.io) whose metadata carries
	// client_kind, client_version, min_version, upgrade_url and
	// upgrade_command. Retrying cannot help; the client upgrades.
	UpgradeRequired = "upgrade_required"
)

// NotDeliveredHeader is the response header SignalRun sets, beside
// delivered=false, to say why a live run did not take the message: one of the
// reasons above (RunNoListeningAgent). Absent for a run that was not live.
//
// New readers use SignalRunResponse.not_delivered_reason, which carries the
// same value; the header is deprecated for them. SignalRun keeps setting it
// for clients that predate the field, and a reader falls back to it only
// against a server that sends no field.
const NotDeliveredHeader = "X-Reliant-Not-Delivered-Reason"

// SubAgentChatHeader is the error metadata a WorktreeSubAgentRunning refusal
// carries: the id of the chat the running sub-agent belongs to, where it is
// stopped.
const SubAgentChatHeader = "X-Reliant-Sub-Agent-Chat-Id"

// ExistingProjectIDHeader is the error metadata a CreateProject refusal
// carries when it found the caller's project on the named machine: the
// project's id, which the caller cannot always find by the path it asked for.
const ExistingProjectIDHeader = "X-Reliant-Existing-Project-Id"

// ResolvedDaemonIDHeader identifies the machine CreateProject examined when
// returning ProjectCheckedOutElsewhere, including when no daemon was requested.
const ResolvedDaemonIDHeader = "X-Reliant-Resolved-Daemon-Id"

// OriginalRunIDHeader is the error metadata an IdempotencyKeyReused refusal
// carries: the id of the run the key is bound to.
const OriginalRunIDHeader = "X-Reliant-Original-Run-Id"

// RetryAfterHeader is the error metadata a RateLimited refusal carries: the
// whole seconds to wait before retrying (RFC 9110 Retry-After, delay form).
// The server's CORS policy already exposes it.
const RetryAfterHeader = "Retry-After"
