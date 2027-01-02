// Copyright (c) 2025 Reliant Labs

/**
 * WHY AN RPC FAILED, IN WORDS THE SERVER PROMISES NOT TO CHANGE.
 *
 * Both servers name the failures the UI branches on with a stable reason code
 * in the `x-forge-error-reason` error metadata (forge's svcerr.ReasonHeader,
 * set by `svcerr.WithReason`). This module is the ONE place the web reads it:
 * every surface asks `hasErrorReason(err, "<reason>")` (or `errorReason(err)`)
 * instead of matching the server's prose, which is display copy and gets
 * reworded.
 *
 * An error that went through forge-web-runtime's chain arrives as a
 * `ConnectClientError` (a ConnectError subclass since runtime 0.8) whose
 * `.reason` is that header; a plain ConnectError carries it in `metadata`.
 * Both are read here, so a caller never cares which transport it was on.
 *
 * Branch on the reason or the Connect code, never on the message: an error
 * that carries no reason this web knows is not claimed by any reader, and the
 * surface shows it as the plain error it is. (Old servers were matched by
 * their prose until P9 R3w2 removed that fallback; 13-p9-frontend-plan.md
 * §7.2, owner decision D3.)
 */

import { ConnectError } from "@connectrpc/connect";
import { ConnectClientError } from "@reliantlabs/forge-web-runtime";

/**
 * Every reason the web branches on: a closed vocabulary, so a typo is a type
 * error rather than a branch that silently never runs. Each names its
 * producer; the servers' constants are the source of truth for the spelling.
 */
export const ERROR_REASONS = [
  // ── reliant: the user's machine (internal/toolexec, internal/machinewake) ──
  /** A daemon record exists but has not registered yet (ErrDaemonPending). */
  "daemon_starting",
  /** The machine is asleep (ErrDaemonSuspended); a message wakes it. */
  "daemon_suspended",
  /** The server woke the machine for this request (machinewake). */
  "daemon_waking",
  /** The machine's daemon is not on NATS: closed or restarting (errDaemonNotConnected). */
  "daemon_not_connected",
  /** The machine re-registered but has not answered yet; the request was never sent (ErrDaemonReconnecting). */
  "daemon_reconnecting",
  /** The machine's connection closed with the request in flight; it may have run, so only a read is asked again (ErrDaemonConnectionInterrupted). */
  "daemon_interrupted",
  /** No machine exists for the request at all (ErrNoDaemon). Nothing to wait for. */
  "no_daemon",
  /** The machine refused new work in a worktree for a moment while it finalizes that worktree's recovery (ErrRecoveryFinalizing). Retry shortly; the machine is up. */
  "worktree_recovering",
  // ── reliant: handlers ──
  /** A create past what an organization, or one task or goal, may hold; the message says what is full (internal/work). ResourceExhausted. */
  "work_limit",
  /** SendMessage on a chat whose root run has not started (handlers/chat). */
  "chat_not_started",
  /** The chat is held for a reason the message names, and starts or continues no run (internal/chathold). Nothing was saved. FailedPrecondition. */
  "chat_held",
  /** Input to a live run in which no agent is running right now; nothing was queued (handlers/chat run_recipient.go). */
  "run_no_listening_agent",
  /** Input to a run with several agents running in parallel that names none of them; the message lists them (handlers/chat run_recipient.go). */
  "run_recipient_ambiguous",
  /** A chat member's send named an attachment; only the chat's owner can attach files to it (handlers/chat, chat-collaboration §6.4). */
  "member_attachments_unsupported",
  /** Older servers only: a chat member's send to a chat its owner put on their own AI account was refused. Members now send to it like any chat (chat-collaboration §5.3). */
  "chat_personally_funded",
  /** A chat member's request set something only a manager may (the workflow, mode, a parameter or preset) (handlers/chat, chat-collaboration §5.2). */
  "needs_manage",
  /** A chat member's request did something only the chat's owner may (a system message) (handlers/chat). */
  "needs_owner",
  /** A chat member holds the most undelivered queued messages one person may in another's chat (handlers/chat). */
  "reply_queue_full",
  /** A save raced a newer revision of the same definition (handlers/workflow). */
  "stale_revision",
  /** Killing a process that already exited (handlers/package_commands, background). */
  "process_not_running",
  /** Approve/Deny on an approval no longer pending: decided, expired, or its run ended (handlers/approval). */
  "approval_not_pending",
  /** The operator turned the forge rpc surface off (internal/grpc/forge_api_disabled.go). */
  "forge_api_disabled",
  /** The machine ran forge and forge failed with no report; the message is the machine's account (handlers/forge command_failure.go). FailedPrecondition. */
  "forge_command_failed",
  /** forge_command_failed because the machine's forge is older than the project's forge.yaml pin and the pin could not be fetched: updating Reliant there fixes it. ErrorInfo MACHINE_FORGE_TOO_OLD names both versions and the machine (lib/daemonFailure.ts). FailedPrecondition. */
  "machine_forge_too_old",
  // ── reliant: Files tab downloads (handlers/file_system; api/fileDownload.ts) ──
  /** DownloadFile of a file over its one-response cap, 25 MB (FailedPrecondition). */
  "file_too_large_to_download",
  /** ReadFileRange or PrepareFolderArchive on a machine whose Reliant predates them (FailedPrecondition). */
  "ranged_download_unsupported",
  /** ReadFileRange: the file changed between two pieces of one download (FailedPrecondition). */
  "file_changed_during_download",
  /** PrepareFolderArchive: the folder holds more than the server's cap, 2 GiB by default (FailedPrecondition). */
  "folder_too_large_to_download",
  /** A file chat can't attach could not go to the chat's machine: its daemon predates the uploads folder (handlers/file_system). FailedPrecondition. */
  "machine_needs_update_for_uploads",
  /** ListMachineDirectory on a machine whose daemon predates it; updating Reliant there fixes it (handlers/file_system). FailedPrecondition. */
  "machine_browse_unsupported",
  /** ListFilePaths on a machine whose daemon predates it; the quick file open falls back to GetFileTree (handlers/file_system). FailedPrecondition. */
  "file_list_unsupported",
  /** ListMachineDirectory on a path that is a file; open it instead (handlers/file_system). FailedPrecondition. */
  "not_a_directory",
  /** Archiving a workspace a sub-agent is still running in; the message names it, SUB_AGENT_CHAT_HEADER its chat (handlers/worktree subagent_guard.go). FailedPrecondition. */
  "worktree_subagent_running",
  /** Adding a folder or repository a deleted, still restorable project of the caller's holds (handlers/project reusableProject). FailedPrecondition. */
  "project_scheduled_for_deletion",
  // ── reliant: client version floor (internal/errreason.UpgradeRequired) ──
  /** This app is older than the minimum the server serves; it must reload or update. FailedPrecondition. */
  "upgrade_required",
  /** A protected environment wants a fresh step-up (control-plane secret_store). */
  "step_up_required",
  /** DecideCredentialRequest: the workflow changed since the request; the next run files a new one (control-plane secret_store). FailedPrecondition. */
  "credential_request_stale",
  /** DecideCredentialRequest on a request already decided, expired or cancelled (control-plane secret_store). FailedPrecondition. */
  "credential_request_not_pending",
  /** Approve/Deny of a secret request card whose control-plane request is still pending: the person's own decision did not land (handlers/approval). FailedPrecondition. */
  "secret_request_still_pending",
  /** ScheduleAppDeletion with a batch_id the batch step-up does not cover: not listed, already used, or expired (control-plane deploy, BeginAppsStepUp). FailedPrecondition. */
  "app_batch_step_up_required",
  /** DeleteEnvironment of a protected environment without a live, unused code for it (control-plane deploy, BeginEnvironmentDeletionStepUp). FailedPrecondition. */
  "environment_deletion_step_up_required",
  // ── control-plane: daemon lifecycle and entitlement (internal/svcdaemon) ──
  /** Resume of a machine that is not suspended — it is already up or coming up. */
  "daemon_not_suspended",
  /** Included compute minutes and coupon time are spent. */
  "compute_budget_exhausted",
  /** No compute plan and no coupon grant. */
  "no_compute_subscription",
  /** The plan does not include the requested machine size. */
  "daemon_size_denied",
  /** The plan does not allow the requested disk size. */
  "daemon_storage_denied",
  /** The session has no reachable identity (internal/accountgate). */
  "account_required",
  // ── control-plane: billing (internal/billing, internal/llmproxy) ──
  /** A billing action needs an email on the org first. */
  "billing_email_missing",
  /** The org's Reliant credit is at or below zero. */
  "reliant_credit_exhausted",
  // ── control-plane: coupon redemption (internal/coupon RedeemError) ──
  /** No such code. NotFound. */
  "coupon_not_found",
  /** The coupon was switched off. FailedPrecondition. */
  "coupon_inactive",
  /** Past its end date. FailedPrecondition. */
  "coupon_expired",
  /** Every redemption of it is spent. ResourceExhausted. */
  "coupon_exhausted",
  /** This org already redeemed it (once, or its per-org maximum). AlreadyExists. */
  "coupon_already_redeemed",
  /** The anti-guessing limiter tripped. ResourceExhausted. */
  "coupon_too_many_attempts",
  // ── access tokens and deploy (control-plane handlers/access_token, reliant handlers/token) ──
  /** Authenticated, but the token lacks a scope; the scopes ride ERROR_SCOPES_HEADER. */
  "scope_missing",
  /** forge on the machine holds no usable control-plane credential. */
  "no_control_plane_credential",
  // ── control-plane: observability and org membership ──
  /** This control plane runs no alerting backend. */
  "observability_not_configured",
  /** The caller is not a member of the organization asked about. */
  "not_org_member",
  /** The organization is suspended: nothing in it can be changed until that ends, and retrying does not help. PermissionDenied. */
  "org_suspended",
  // ── reliant: moving a project to another org (handlers/project rpc_move_project_to_org.go) ──
  /** Running work in the project refuses the move; the preview names it. FailedPrecondition. */
  "project_busy",
  /** The project left the organization the dialog saw it in. FailedPrecondition. */
  "org_changed",
  /** The project owns a hosted app, which can't move with it; the preview names it. FailedPrecondition. */
  "owns_hosted_app",
  // ── reliant: an org's AI usage (handlers/org_usage; org-provider-accounts §5) ──
  /** A member of the org without the org grant the read needs (billing:read). PermissionDenied. */
  "missing_scope",
  // ── reliant: an org's AI accounts (handlers/org_provider_account; org-provider-accounts §3.5) ──
  /** Only an owner or admin of the org may do this (role read fresh). PermissionDenied. */
  "org_admin_required",
  /** Adding an org account is not enabled on this deployment (orgs.provider_accounts_enabled). FailedPrecondition. */
  "org_provider_accounts_disabled",
  /** Binding a team workspace is not enabled on this deployment (orgs.provider_workspace_seats_enabled). FailedPrecondition. */
  "org_provider_seats_disabled",
  /** The org's hourly observability query quota is spent; the QueryQuotaExhausted detail says when it resets. */
  "obs_query_quota",
  /** A background poll refused early, to keep the last of the quota for a person's own query. */
  "obs_query_quota_soft",
  /** A console user already has the server's cap of observability reads running; the RetryInfo detail says when to try again. */
  "in_flight_limit",
  // ── control-plane: audited Data and Storage reads ──
  "confirmation_required",
  "shape_unknown",
  "rate_limited",
  "datasource_unreachable",
  "query_in_flight",
  "bucket_unreachable",
  "bad_page_token",
  "not_previewable",
  "too_large",
  // ── control-plane: a sleeping managed database (internal/appdb errors.go) ──
  /** The read found the database asleep and woke it; retry once it is up (Unavailable, with Retry-After). */
  "database_waking",
  /** An owner's stop or a billing hold keeps the database down; nothing was woken and retrying does not help. */
  "database_held",
  /** A background read (a dashboard panel) of a sleeping database, which it never wakes. */
  "database_asleep",
  // ── control-plane: git credentials (internal/gitcredential; reliant token_git.go) ──
  /** No git provider account is connected for the user. */
  "git_credential_not_connected",
  /** The stored git credential was rejected by the provider; the user must reconnect. */
  "git_credential_needs_reconnect",
  /** The deployment holds no usable GitHub App (FailedPrecondition). */
  "github_app_not_configured",
  /** The caller's own GitHub account cannot reach that App installation (FailedPrecondition). */
  "github_installation_not_visible",
  // ── control-plane: an org's GitHub App installations (OrganizationService, handlers/organization/github_app.go) ──
  /** A tampered, expired or someone else's install state (InvalidArgument). Start again. */
  "github_install_state_invalid",
  /** The installation is linked to another org; unlink it there first (FailedPrecondition). */
  "github_installation_linked_elsewhere",
  // ── control-plane: claimable deploys (internal/claimable; the /claim page) ──
  /** The deploy was already claimed: the first completion wins. */
  "claimable_claimed",
  /** Expired and purged, or past purge_after and no longer revivable. */
  "claimable_expired",
  /** Removed by an administrator; never claimable. */
  "claimable_taken_down",
  /** No such claim token: the same answer for "never existed" and "wrong". */
  "claimable_not_found",
  /** The anonymous session was already handed to a browser. */
  "claimable_session_released",
  /** CompleteClaim (PermissionDenied): the caller is still anonymous or has no verified email. Back to /upgrade. */
  "claimable_upgrade_required",
  /** CompleteClaim (FailedPrecondition): the caller already has their one free static site; choose which stays live. */
  "claimable_free_site_choice_required",
  // ── control-plane: org members (OrganizationService; docs/design/orgs-and-members.md §2.14) ──
  /** A machine credential called a person-only rpc. */
  "human_only",
  /** The caller's role in the org is below admin. */
  "admin_required",
  /** The target or the assigned role is owner, and the caller is not one. */
  "owner_required",
  /** Assigning admin or owner without holding that role's whole permission set. */
  "grant_ceiling",
  // ── control-plane: free sandbox trial (internal/sandboxtrial) ──
  /** The trial is switched off. */
  "sandbox_trial_off",
  /** This person's one trial is taken. */
  "sandbox_trial_already_used",
  /** The account already has, or had, sandbox time. */
  "sandbox_trial_has_compute",
  /** Every free sandbox is in use: at the claim, or at a trial machine's create or resume. */
  "sandbox_trial_all_in_use",
  /** Today's claims are used up. */
  "sandbox_trial_daily_limit",
  /** A trial org asked for a second machine. */
  "sandbox_trial_one_machine",
  /** The accepting person's verified email is not the invited one; the invitation stays pending. */
  "invite_email_mismatch",
  /** No verified email on the session (anonymous, or not yet verified). */
  "email_unverified",
  /** The org is an unclaimed no-signup deploy's. */
  "org_unclaimed",
  /** Leaving, removing or demoting would leave the org with no owner. */
  "last_owner",
  /** The invitee (or the accepting person) is already a member. */
  "already_member",
  /** The invitation is past its expiry. */
  "invitation_expired",
  /** An admin revoked the invitation. */
  "invitation_revoked",
  /** The invitation was already accepted. */
  "invitation_not_pending",
  /** The same address was re-invited inside the last minute. */
  "invite_resend_too_soon",
  /** RemoveMember on the caller: leaving is LeaveOrganization. */
  "cannot_remove_self",
  /** Every seat is taken (members plus pending invitations, or members at accept). */
  "seat_limit_reached",
  /** The caller owns as many orgs as one person may. */
  "owned_org_limit",
  /** The org holds as many pending invitations as it may. */
  "pending_invite_limit",
  /** The caller sent too many invitations in the last hour. */
  "invite_rate_limited",
  /** CreateOrganization: the slug is taken. */
  "slug_taken",
  // ── control-plane: org policies (OrgPolicyService; docs/design/org-policies.md §3.2) ──
  /** UpdateOrgPolicy (InvalidArgument): validation refused the document; PreviewOrgPolicy lists why. */
  "policy_invalid",
  /** UpdateOrgPolicy (FailedPrecondition): someone saved a newer version since the editor read theirs. */
  "policy_version_conflict",
  // ── control-plane: Forge Changes (ChangesService; changes.proto) ──
  /** A mutation named a revision the change has moved past (FailedPrecondition); nothing changed. */
  "change_revision_conflict",
  /** A launch, ramp up or roll-out in a protected environment without a person's approval (PermissionDenied). */
  "approval_required",
  /** RequestChangeApproval for a credential that acts for no person (FailedPrecondition). */
  "approval_unavailable",
  /** Launch/ramp/roll-out of a key the environment's current release does not declare (FailedPrecondition). */
  "change_not_declared",
  /** Launch/roll-out of a variant the environment's current release does not declare (FailedPrecondition). */
  "variant_not_declared",
  /** CreateChange of a key that already has a change in the environment (AlreadyExists). */
  "change_exists",
  /** GetChangeReadout of a change that never ran an experiment (FailedPrecondition). */
  "no_experiment_run",
  /** GetChangeReadout of a run launched as a rollout, not an experiment (FailedPrecondition). */
  "run_not_experiment",
  /** GetChangeReadout of a run frozen with no success metric (FailedPrecondition). */
  "metric_missing",
  /** GetChangeReadout of a run whose split has no control and treatment to compare (FailedPrecondition). */
  "readout_plan_invalid",
  // ── control-plane: admin actions (AdminActionsService; proto/services/admin_actions/v1) ──
  // confirmation_required and rate_limited above are its refusals too.
  /** InvokeAdminAction's release_id is not the environment's running release, or the action is gone or disabled (FailedPrecondition). */
  "release_changed",
  /** The environment's KCL does not enable admin actions (FailedPrecondition). */
  "admin_actions_disabled",
  /** The environment's admin signing keys are not delivered to the app yet (FailedPrecondition). */
  "admin_keys_unavailable",
  /** InvokeAdminActionBatch over the action's bulk cap, of a dangerous action, or of one not batch-runnable (InvalidArgument). */
  "batch_too_large",
  /** InvokeAdminAction or a batch on an environment only `forge admin call` reaches (FailedPrecondition). */
  "cli_delivered",
  /** DecideAdminActionRun or CancelAdminActionRun on a run that no longer waits for approval (FailedPrecondition). */
  "run_not_pending",
  /** DecideAdminActionRun by someone the approval's rule does not admit, the requester included unless it counts them (PermissionDenied). */
  "approval_not_allowed",
  /** CancelAdminActionRun by someone other than the run's requester or an org admin (PermissionDenied). */
  "not_run_actor",
  // ── control-plane: runbooks (RunbooksService; handlers/runbooks/service.go) ──
  /** PutPage/RevertPage named a base revision the page has moved past (Aborted); nothing was written. */
  "runbook_revision_conflict",
  /** ReviewRevision's content_hash is not the revision's: the reviewer read other content (Aborted). */
  "runbook_hash_mismatch",
  /** A write holds something shaped like a credential (InvalidArgument); the message names the line. */
  "runbook_secret",
  /** A write's document does not parse or validate as a page (InvalidArgument); the message names every problem. */
  "runbook_invalid_page",
  // ── control-plane: annotation queues (ScoresService; handlers/scores/annotation.go) ──
  /** PermissionDenied: the caller is not among the queue's reviewers (NextAnnotationItem, DecideAnnotationItem). */
  "not_a_reviewer",
  /** PermissionDenied: a machine credential took or decided an item; reviewing is a person's. */
  "reviewer_only",
  /** FailedPrecondition: the queue is archived and takes no reviews or items. */
  "queue_archived",
  /** FailedPrecondition: another reviewer holds the item. */
  "item_held",
  /** FailedPrecondition: another reviewer scored the item. */
  "item_decided",
  /** FailedPrecondition: the caller scored the item; scoring again revises, skipping is refused. */
  "item_scored_by_you",
  // ── control-plane: free static hosting (OrganizationService.MoveFreeHostingDesignation) ──
  /** PermissionDenied: the caller is not a member of the target org. */
  "not_org_member",
  /** PermissionDenied: only the accountable founder may move their free allowance. */
  "free_hosting_founder_only",
  /** FailedPrecondition: the target org already pays for hosting and needs no free allowance. */
  "free_hosting_target_billed",
  /** FailedPrecondition: a real move inside the 30-day cooldown; the message carries the RFC3339 date it ends. */
  "free_hosting_move_cooldown",
  // ── control-plane: features granted by request (internal/entitlement; ml_early_access.proto) ──
  /**
   * PermissionDenied: the org has no entitlement to the feature (today only
   * "ml", which every MlEarlyAccessService rpc requires). The server's
   * spelling is upper case. The `x-forge-error-feature` header naming the
   * feature is not CORS-exposed, so a reader never depends on it.
   */
  "FEATURE_NOT_ENTITLED",
  // ── control-plane: status pages (StatusService; services/status/v1/status.proto) ──
  /** NotFound: the environment's current release declares no forge.StatusPage, so it has no page (opt-in). */
  "status_page_not_declared",
  /** InvalidArgument: a component id the environment's current declaration does not have. */
  "component_not_declared",
  /** FailedPrecondition: the incident moved past the revision the caller read; nothing was written. */
  "status_revision_conflict",
  /** FailedPrecondition: GrantStatusNotice was sent content that is no longer what the notice and page hold. */
  "status_notice_changed",
  /** PermissionDenied: publishing, an override or hiding needs a person in a browser session of the console. */
  "console_session_required",
  /** FailedPrecondition: a maintenance window that has started cannot be cancelled (or its start moved); end it instead. */
  "maintenance_started",
  /** FailedPrecondition: the org's free public status page is in use; publishing another needs billing. */
  "status_page_limit",
  /** FailedPrecondition: this control plane does not publish status pages (publication.publishing_available is false). */
  "status_publishing_unavailable",
  /** FailedPrecondition: an unclaimed deploy's organization cannot publish a status page; it is claimed first. */
  "claimable_ineligible",
  /** FailedPrecondition: the page was taken down for abuse and is never published again. */
  "status_page_taken_down",
  /** FailedPrecondition: the page's app moved to another organization; it is never published again. */
  "status_page_app_moved",
  /** FailedPrecondition: the page's app is scheduled for deletion; once it is cancelled a person makes the page public again. */
  "status_page_app_deletion_scheduled",
] as const;

export type ErrorReason = (typeof ERROR_REASONS)[number];

/**
 * The machine is on its way: starting, asleep, waking, or reconnecting. A
 * surface waits and retries on any of these (daemon-wait.ts, daemon-retry.ts).
 */
export const DAEMON_CONNECTING_REASONS = [
  "daemon_starting",
  "daemon_suspended",
  "daemon_waking",
  "daemon_not_connected",
  "daemon_reconnecting",
] as const satisfies readonly ErrorReason[];

/**
 * The account is not entitled to what it asked for, and a billing or identity
 * action fixes it (control-plane's daemon gate, billing and LLM billing gate).
 * These are the
 * reasons the upgrade / identity / billing-email modals render — never "any
 * reason at all", which once the servers stamp reasons everywhere would also
 * catch a coupon's `coupon_exhausted`.
 */
export const ENTITLEMENT_REASONS = [
  "account_required",
  "billing_email_missing",
  "compute_budget_exhausted",
  "daemon_size_denied",
  "daemon_storage_denied",
  "no_compute_subscription",
  "reliant_credit_exhausted",
] as const satisfies readonly ErrorReason[];

/** forge's svcerr.ReasonHeader. */
const REASON_HEADER = "x-forge-error-reason";

/**
 * The scopes a `scope_missing` refusal names, comma-separated. Structured, so
 * the deploy panel can say which grant to ask for without parsing a sentence.
 */
const ERROR_SCOPES_HEADER = "x-forge-error-scopes";

/**
 * The chat a `worktree_subagent_running` refusal's sub-agent belongs to
 * (errreason.SubAgentChatHeader): where the user stops it.
 */
const SUB_AGENT_CHAT_HEADER = "x-reliant-sub-agent-chat-id";

function asConnectError(err: unknown): ConnectError | null {
  return err instanceof ConnectError ? err : null;
}

/** The runtime chain's reason first, then the header's. */
function reasonsOf(err: unknown): string[] {
  const ce = asConnectError(err);
  if (!ce) return [];
  const runtime = ce instanceof ConnectClientError ? ce.reason : null;
  return [runtime, ce.metadata.get(REASON_HEADER)].filter((r): r is string => !!r);
}

/**
 * The reason a failed RPC carries, or null when it carries none (a transport
 * failure, a server that has not been taught one, a non-RPC error). For
 * surfaces that forward the reason (the upgrade modal's copy table); a
 * surface that BRANCHES asks hasErrorReason.
 */
export function errorReason(err: unknown): string | null {
  return reasonsOf(err)[0] ?? null;
}

/** True when the error carries one of `reasons`. */
export function hasErrorReason(err: unknown, reasons: ErrorReason | readonly ErrorReason[]): boolean {
  const wanted: readonly string[] = typeof reasons === "string" ? [reasons] : reasons;
  return reasonsOf(err).some((r) => wanted.includes(r));
}

/**
 * The chat a `worktree_subagent_running` refusal names (the running
 * sub-agent's, where the user stops it), or null for any other error and for
 * a refusal that names none.
 */
export function errorSubAgentChatId(err: unknown): string | null {
  if (!hasErrorReason(err, "worktree_subagent_running")) return null;
  return asConnectError(err)?.metadata.get(SUB_AGENT_CHAT_HEADER) || null;
}

/**
 * The scopes a `scope_missing` refusal names, or [] when it names none (or
 * is not one). Scopes are `family:verb` from forge/pkg/accesstoken.AllScopes.
 */
export function errorScopes(err: unknown): string[] {
  const ce = asConnectError(err);
  const header = ce?.metadata.get(ERROR_SCOPES_HEADER) ?? "";
  return header
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
}
