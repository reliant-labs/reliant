// Package controlplane is reliant's outbound adapter to the managed control
// plane (github.com/reliant-labs/control-plane).
//
// forge:outbound-io
//
// It owns the wire format of every call reliant makes to the control plane —
// the generated Connect clients for the public services, and plain Connect
// HTTP+JSON for DaemonInternalService, which the exported contract withholds —
// along with the bearer each call presents and the control-plane → domain
// mapping. Nothing calls in.
//
// Service is one method per operation reliant needs. Consumers do not take
// Service whole: each declares the one- or two-method slice it uses beside
// itself (account.ControlPlane, project.CloneDispatcher,
// trigger.AutomationTokens, settings.LLMKeyMinter, toolexec.DaemonResumer,
// toolexec.RunResumer), so a new operation here widens no consumer. `forge
// generate` writes a mock of Service into mock_gen.go; adapter tests stand up
// an httptest server.
//
// Built per consumer, by internal/app's providers (providers_api.go,
// providers_worker.go) and internal/mcpserver: each wants a different Sign
// (user bearer vs internal service) and a nil client when self-hosted, and
// one graph node per type cannot be both.
//
//forge:provided
package controlplane

import (
	"context"
	"net/http"
	"time"

	controlplanev1 "github.com/reliant-labs/reliant/gen/controlplane/controlplane/v1"
	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
)

// Service is every operation reliant performs against the control plane.
type Service interface {
	// MintLLMKey mints the caller's LLM gateway key for deviceName, atomically
	// revoking that device's previous key.
	MintLLMKey(ctx context.Context, jwt, deviceName string) (LLMKey, error)

	// MintDaemonResumeToken mints the caller's delegated automation credential
	// for ONE daemon: a daemon-bound `daemon:resume` token that can resolve
	// and wake that daemon and nothing else. Rotate replaces the previous
	// token for the same name, so re-minting never accumulates live secrets.
	MintDaemonResumeToken(ctx context.Context, jwt, daemonID, name string) (DaemonResumeToken, error)

	// RevokeDaemonResumeTokens revokes every live `daemon:resume` token the
	// caller holds that is bound to daemonID.
	RevokeDaemonResumeTokens(ctx context.Context, jwt, daemonID string) error

	// ListMyOrganizations is every org the caller (jwt, a person's session)
	// is a live member of, with their role in each, read live from the
	// control plane (OrganizationService.ListMyOrganizations). A machine
	// credential is refused there: it has no orgs to list.
	ListMyOrganizations(ctx context.Context, jwt string) ([]MyOrganization, error)

	// GetCurrentAccount is the caller's control-plane account
	// (UserService.GetCurrentUser): what the sign-in session reports beside
	// the identity's own claims, because onboarding decides from it (its
	// created_at, not the identity's: an imported user's identity record is
	// as old as the import).
	GetCurrentAccount(ctx context.Context, jwt string) (*Account, error)

	// ListPendingMlRemediations is the ML remediation actions of orgID that
	// wait for a decision (MlRemediationService.ListMlRemediations, as the
	// caller: jwt is a person's session): PROPOSED and not past their expiry
	// at now. The control plane's errors are returned unwrapped, so a caller
	// can tell an org without the "ml" entitlement (PermissionDenied) or a
	// control plane without the service (Unimplemented) from an outage.
	ListPendingMlRemediations(ctx context.Context, jwt, orgID string, now time.Time) ([]MlRemediation, error)
	// ListPendingAdminActionApprovals is the admin action approvals of orgID
	// the caller (jwt, a person's session) may decide now
	// (AdminActionsService.ListAdminActionApprovals, as the caller), every
	// page, dropping any past its expiry at now. The error keeps its Connect
	// code: a control plane without the rpc answers Unimplemented, a caller
	// outside the org PermissionDenied.
	ListPendingAdminActionApprovals(ctx context.Context, jwt, orgID string, now time.Time) ([]AdminActionApproval, error)

	// PreviewAccountDeletionWallet asks the control plane what deleting the
	// caller's account would refund and forfeit. Changes nothing. The error
	// wraps ErrAccountDeletionConfirmed when the platform account is already
	// verifiably deleted.
	PreviewAccountDeletionWallet(ctx context.Context, jwt string) (*AccountDeletionWalletQuote, error)

	// DeleteCurrentUserAccount asks the control plane to settle the caller's
	// wallet (refund paid credit, forfeit promotional credit) and tombstone
	// their platform account (billing identity, daemons, PII), forwarding the
	// caller's own JWT.
	//
	// Non-empty Blockers means the control plane REFUSED and destroyed
	// nothing — the caller must surface the blockers and stop. An error means
	// the call itself failed; a connect.CodeUnavailable error means a refund's
	// outcome could not be confirmed and nothing else was deleted, so the
	// caller may retry. An error wrapping ErrAccountDeletionConfirmed means
	// an earlier call already deleted the platform account.
	DeleteCurrentUserAccount(ctx context.Context, jwt string) (*AccountDeletionResult, error)

	// CloneRepoOntoDaemon asks the control plane to clone a repo onto one of
	// the caller's daemons, using the git credential IT holds — reliant has
	// no access to the user's GitHub token, which is why this is a call and
	// not something reliant does itself.
	//
	// It returns once the clone is QUEUED, not once it has run: the control
	// plane enqueues durably so a daemon that is asleep or booting is still
	// a valid target. Queued=true means the checkout does not exist yet.
	CloneRepoOntoDaemon(ctx context.Context, jwt string, req CloneRepoRequest) (CloneRepoResult, error)

	// ResumeDaemon asks the control plane to wake one suspended managed
	// daemon. It returns once the wake is under way, not once the daemon is
	// attached.
	//
	// token is sent as the Bearer and is what the control plane derives the
	// owner from: a user's JWT, or a `daemon:resume` access token bound to
	// exactly this daemon (control-plane's svcdaemon.ownerForDaemon). There is
	// no service credential, so a resume can only ever wake a daemon its
	// caller owns.
	//
	// Errors are the control plane's Connect errors, unwrapped, so callers
	// can read the code: FailedPrecondition means the control plane does not
	// hold this daemon as suspended (already resumed, or not a managed
	// machine).
	ResumeDaemon(ctx context.Context, token, daemonID string) error

	// SuspendDaemon stops one of the caller's managed daemons, as Settings ->
	// Machines does. jwt is the owner's session token: the control plane
	// refuses a machine credential ("missing owner in context").
	SuspendDaemon(ctx context.Context, jwt, daemonID string) error

	// ResizeDaemon changes a SUSPENDED managed daemon's size (small, medium,
	// large, xl, 2xl); it takes effect when the daemon next starts. A running
	// daemon is FailedPrecondition. A failed daemon that was never created
	// starts right away, so the daemon's status after the change is returned:
	// pending when it is starting, failed when it did not start. jwt is the
	// owner's session token, as for SuspendDaemon.
	ResizeDaemon(ctx context.Context, jwt, daemonID, size string) (controlplanev1.DaemonStatus, error)

	// SetDaemonIdleTimeout replaces how long one of the caller's managed
	// daemons may sit idle before it suspends (a duration such as "10m", at
	// most 4h). It applies to a running daemon at once. A machine pool sets
	// its members' with it. jwt is the owner's session token.
	SetDaemonIdleTimeout(ctx context.Context, jwt, daemonID, idleTimeout string) error

	// RenameDaemon renames one of the caller's daemons (UpdateDaemon
	// new_name). The control plane validates the name and refuses one
	// another of the owner's live machines has (AlreadyExists); the id and
	// the workspace never change. jwt is the owner's session token.
	RenameDaemon(ctx context.Context, jwt, daemonID, name string) error

	// ResumeDaemonForRun wakes a run owner's suspended machine for a run that
	// resumes after a hold, with this process's internal-service identity
	// (Deps.Sign) rather than the owner's session token, which may have
	// expired while the run was held. The control plane still runs the
	// owner's own resume gates (ownership, workspace limit, funding).
	//
	// resumed reports whether this call started the wake. A control plane
	// without the door (404, or Unimplemented: machine lifecycle is not
	// configured on that deployment), or an adapter with no
	// identity to sign with, answers toolexec.ErrRunResumeUnsupported. Other
	// refusals are a *RunResumeError carrying the control plane's
	// client-safe message.
	ResumeDaemonForRun(ctx context.Context, userID, daemonID string) (resumed bool, err error)

	// UpsertAutopilotReceiver creates or replaces the control plane's alert
	// receiver for one Autopilot automation (a webhook trigger declared
	// `source: alerting`), in its owner's primary organization: every alert of
	// the scoped environments that passes the receiver's filter (r.Severities,
	// else the control plane's default) is delivered to r.URL with r.Token as
	// the bearer. Signed with this
	// process's internal-service identity (Deps.Sign).
	//
	// Errors: ErrAutopilotUnsupported when the control plane has no such
	// service or this adapter cannot sign; otherwise an *AutopilotError, whose
	// Reason is ReasonAutopilotNoOrg for an owner with no organization.
	UpsertAutopilotReceiver(ctx context.Context, r AutopilotReceiver) error

	// DeleteAutopilotReceiver removes one automation's receiver. Removing
	// one that does not exist succeeds.
	DeleteAutopilotReceiver(ctx context.Context, activationID string) error

	// ListAutopilotReceivers returns every autopilot receiver the control
	// plane holds, across every organization, with the severities it
	// delivers, for the reconcile sweep.
	ListAutopilotReceivers(ctx context.Context) ([]ListedAutopilotReceiver, error)

	// PrepareProjectOrgMove, AbortProjectOrgMove and RecordProjectOrgMove
	// are control-plane's steps of moving a project to another org
	// (ProjectOrgMoveInternalService; docs/design/org-project-move.md §3.1 in
	// control-plane), signed with this process's internal-service identity
	// (Deps.Sign). Prepare re-checks actorUserID's authority (admin or owner
	// of the source, member of the target) and revokes the source org's
	// secret access for the project, answering how many entries it revoked;
	// Abort restores exactly those; Record writes the move to both orgs'
	// activity streams. Each is idempotent by the move id. Errors:
	// ErrProjectOrgMoveUnsupported when the control plane has no such service
	// or this adapter cannot sign; otherwise a *ProjectOrgMoveError carrying
	// control-plane's code and reason.
	PrepareProjectOrgMove(ctx context.Context, s ProjectOrgMoveStep, actorUserID string) (revoked int, err error)
	AbortProjectOrgMove(ctx context.Context, s ProjectOrgMoveStep) error
	RecordProjectOrgMove(ctx context.Context, s ProjectOrgMoveStep, projectName string, counts map[string]int64) error
	// PreviewProjectOrgMove reads what control-plane holds that a move would
	// touch, for the move preview: the source org's secret access, the
	// hosted project the project deploys as, whether the target can pay and
	// which machines are in it. It checks the actor as Prepare does and
	// writes nothing. Errors as the steps above.
	PreviewProjectOrgMove(ctx context.Context, q ProjectOrgMovePreviewQuery) (*ProjectOrgMovePreview, error)

	// NotifyOrgKeyRejected emails orgID's owners and admins that a provider
	// rejected one of the org's own API keys (OrgNotifyInternalService
	// .NotifyOrgAdmins; control-plane docs/design/org-provider-accounts.md
	// §4.7), signed with this process's internal-service identity. The
	// control plane renders a fixed template, resolves the recipients and
	// sends once per incident; deduplicated reports a repeat. Errors:
	// ErrOrgNotifyUnsupported when the control plane has no such service or
	// this adapter cannot sign; otherwise a *ProjectOrgMoveError carrying
	// control-plane's code and reason.
	NotifyOrgKeyRejected(ctx context.Context, n OrgKeyRejectedNotice) (deduplicated bool, err error)

	// NotifyOrgAutomationNoOrgAccount emails orgID's owners and admins that an
	// automation which may run only on the org's own AI accounts was paused
	// because none of them could run its model (NotifyOrgAdmins'
	// org_automation_no_org_account; org-provider-accounts §11.4). Errors as
	// NotifyOrgKeyRejected; a control plane that predates the notice kind
	// answers invalid_argument, a permanent refusal.
	NotifyOrgAutomationNoOrgAccount(ctx context.Context, n OrgAutomationNoOrgAccountNotice) (deduplicated bool, err error)

	// NotifyOrgCredentialRequested emails orgID's owners and admins that a
	// workflow asks to use a secret (NotifyOrgAdmins' OrgCredentialRequested
	// notice), once per request. control-plane reads what it says from the
	// request; a request no longer pending is answered OK and emails no one.
	// ErrOrgNotifyUnsupported as for NotifyOrgKeyRejected; a control plane
	// that predates the notice kind refuses it.
	NotifyOrgCredentialRequested(ctx context.Context, n OrgCredentialRequestedNotice) (deduplicated bool, err error)

	// RequestCredential files a credential request with token, a credential
	// of the filer's organization acting as the filing person
	// (SecretStoreService.RequestCredential). created is false when an
	// identical request was already pending, which it returns.
	RequestCredential(ctx context.Context, token string, in CredentialRequestInput) (req CredentialRequest, created bool, err error)

	// GetCredentialRequest reads one request of environmentID as token's
	// holder sees it (ListCredentialRequests: a filer sees their own).
	// ErrCredentialRequestNotFound when it is not shown.
	GetCredentialRequest(ctx context.Context, token, environmentID, id string) (CredentialRequest, error)

	// NotifyMemberUnreadNotices asks control-plane to email one org member,
	// at most daily, how many notices wait unread in their Inbox
	// (OrgNotifyInternalService.NotifyMemberUnreadNotices; a fixed template
	// with a count and a link, decision D8). Control-plane resolves the
	// address, honours the member's opt-out and deduplicates per day.
	// Errors: ErrOrgNotifyUnsupported when the control plane has no such rpc
	// or this adapter cannot sign; otherwise a *ProjectOrgMoveError.
	NotifyMemberUnreadNotices(ctx context.Context, n MemberUnreadNotice) (MemberUnreadAnswer, error)

	// PublishOrgSite publishes siteTarGz (a gzip tar of the whole site, an
	// index.html at its root) as orgID's platform-owned site of kind site
	// (OrgSiteGTMBlog) through control-plane's StaticSiteInternalService:
	// a static.v1 release, cut and promoted on the ordinary static hosting
	// path. unchanged reports a tree that was already live. Signed with this
	// process's internal-service identity. Errors: ErrOrgSiteUnsupported
	// when the control plane has no such service, hosts no static sites, or
	// this adapter cannot sign; otherwise a *ProjectOrgMoveError carrying
	// control-plane's code (failed_precondition: the org's hosting holds the
	// site; invalid_argument: not a valid site).
	PublishOrgSite(ctx context.Context, orgID, site string, siteTarGz []byte) (s OrgSite, unchanged bool, err error)
	// GetOrgSite reads where orgID's site of kind site lives, without
	// publishing. Errors as PublishOrgSite, and a not_found
	// *ProjectOrgMoveError for a site never published.
	GetOrgSite(ctx context.Context, orgID, site string) (OrgSite, error)

	// GetModelListPrices reads the list price of each model from
	// control-plane's LLMPriceInternalService (LiteLLM's model catalog;
	// docs/design/org-provider-accounts.md §5, P9), one per ref in order, and
	// when the catalog was read. Signed with this process's internal-service
	// identity. A model with no list price has Priced false. Errors:
	// ErrListPricesUnsupported when the control plane has no such service or
	// this adapter cannot sign; otherwise a *ProjectOrgMoveError carrying
	// control-plane's code (unavailable: no catalog could be read).
	GetModelListPrices(ctx context.Context, refs []ModelRef) ([]ModelListPrice, time.Time, error)

	// GetConversationTrace reads one page of a chat's spans from control-plane's
	// ConversationTraceInternalService (tenant zero's span store;
	// dev-docs/design/agent-analytics.md §2.3): the spans whose org.id is
	// q.OrgID and whose gen_ai.conversation.id is q.ConversationID, started in
	// [q.Start, q.End), oldest first, allowlisted attributes only. Signed with
	// this process's internal-service identity; control-plane checks nothing
	// about people, so the caller MUST have decided the person may read the
	// chat (authz.ReadChatAccess) and pass only that chat's own id and org.
	// Errors: ErrConversationTraceUnsupported when the control plane has no
	// such service or this adapter cannot sign; otherwise a
	// *ProjectOrgMoveError carrying control-plane's code
	// (resource_exhausted: rate limited; unavailable / failed_precondition:
	// no span store there).
	GetConversationTrace(ctx context.Context, q ConversationTraceQuery) (ConversationTrace, error)

	// HasCoverageBlob asks whether a retained coverage report of the forge
	// project names the git blob (TestsService.HasCoverageBlob), as the
	// caller: token is their own bearer, so control-plane's tests:read and
	// org checks are theirs. orgID "" is their default org. Errors:
	// ErrCoverageBlobUnsupported when the control plane does not answer it;
	// otherwise a *connect.Error carrying control-plane's code
	// (PermissionDenied: no tests:read; NotFound: not a project of the org).
	HasCoverageBlob(ctx context.Context, token, orgID, project, blobID string) (CoverageBlob, error)
	// ListHostedApps is an org's apps — its hosted projects, one per forge
	// name deployed in it — with where each was deployed from
	// (DeployService.ListApps), read as the caller: jwt is their own bearer,
	// so control-plane's deploy:read decides what they may see. orgID "" is
	// the caller's default org there. Apps scheduled for deletion are listed
	// too, each with PurgeAfter set. ErrHostedAppsDenied when the caller may
	// not read the org's apps (or the bearer is refused); any other error is
	// the control plane being unreachable or failing.
	ListHostedApps(ctx context.Context, jwt, orgID string) ([]HostedApp, error)

	// AdmitEngineRun asks control-plane's EngineMeteringInternalService
	// whether orgID may start a Reliant Engine run: a read-only check (no
	// hold) that the org has an Engine contract rate and a wallet holding at
	// least one node execution at it. Signed with this process's
	// internal-service identity. A refusal is an answer (Admitted false with
	// its Reason), not an error. Errors: ErrEngineUsageUnsupported when the
	// control plane has no such service or this adapter cannot sign;
	// otherwise a *ProjectOrgMoveError carrying control-plane's code, or a
	// transport failure.
	AdmitEngineRun(ctx context.Context, orgID string) (EngineAdmission, error)

	// GetEngineUsage reads one page of q.OrgID's run-attributed usage (LLM
	// calls and node executions charged to a run) grouped by q.GroupBy,
	// from EngineMeteringInternalService. control-plane reads q.OrgID and
	// nothing else, and checks nothing about people: the caller MUST have
	// decided the reader may see that org's usage. Errors as AdmitEngineRun.
	GetEngineUsage(ctx context.Context, q EngineUsageQuery) (EngineUsagePage, error)

	// ReportNodeExecution reports one execution of an Engine run's node to
	// control-plane's EngineMeteringInternalService for billing, signed with
	// this process's internal-service identity. Idempotent on (RunID, NodeID,
	// Attempt): a repeat answers NodeExecutionAlreadyReported and charges
	// nothing. Every outcome, RATE_NOT_CONFIGURED included, is an answer, not
	// an error. Errors: ErrEngineMeteringUnsupported when the control plane
	// has no such service or this adapter cannot sign; otherwise a
	// *ProjectOrgMoveError carrying control-plane's code, or a transport
	// failure (NodeExecutionReportRetryable tells them apart).
	ReportNodeExecution(ctx context.Context, r NodeExecutionReport) (NodeExecutionReceipt, error)

	// GetCurrentRelease reads the release orgID's environment of project
	// runs now (its newest promotion) and the source commits it was built
	// from (DeployInternalService.GetCurrentRelease), for a wait on
	// release.contains. Signed with this process's internal-service
	// identity; control-plane confines the read to orgID, so the caller MUST
	// pass only the org the asking chat belongs to. nil, nil is an
	// environment nothing was ever promoted to. Errors:
	// ErrCurrentReleaseUnsupported when the control plane has no such
	// service or this adapter cannot sign; ErrEnvironmentNotFound for no such
	// environment in orgID; otherwise a *ProjectOrgMoveError carrying
	// control-plane's code, or a transport failure.
	GetCurrentRelease(ctx context.Context, orgID, project, environment string) (*CurrentRelease, error)
	// ScheduleAppDeletionForProjectDelete, CancelAppDeletionForProjectRestore
	// and AdvanceAppPurgeForProjectPurge are control-plane's half of deleting
	// a project's hosted apps with it (ProjectAppDeletionInternalService),
	// signed with this process's internal-service identity. Schedule deletes
	// the app as ScheduleAppDeletion does, without the emailed step-up, when
	// the actor is an owner or admin of the org now; Cancel undoes only what
	// the request key scheduled; Advance purges it now. Each is idempotent by
	// the request key. Errors: ErrProjectAppDeletionUnsupported when the
	// control plane has no such service or this adapter cannot sign;
	// otherwise a *ProjectOrgMoveError carrying control-plane's code and
	// reason (ReasonAppDeletion*).
	ScheduleAppDeletionForProjectDelete(ctx context.Context, call ProjectAppDeletionCall) (ProjectAppDeletionResult, error)
	CancelAppDeletionForProjectRestore(ctx context.Context, call ProjectAppDeletionCall) (ProjectAppDeletionResult, error)
	AdvanceAppPurgeForProjectPurge(ctx context.Context, call ProjectAppDeletionCall) (ProjectAppDeletionResult, error)
	// SetAppAudience stores who can open the project a hosted app belongs to
	// (AppAccessInternalService), signed with this process's internal-service
	// identity. The statement is the full state, ordered by its version.
	// Errors: ErrAppAudienceUnsupported when the control plane has no such
	// service or this adapter cannot sign; ErrAppAudienceAppNotFound;
	// ErrAppAudienceUnreachable for no answer; otherwise the refusal
	// (*ProjectOrgMoveError).
	SetAppAudience(ctx context.Context, statement AppAudienceStatement) (AppAudienceOutcome, error)
}

// Deps configures the adapter.
type Deps struct {
	// ControlPlane is where the control plane is: its url
	// (RELIANT_CONTROL_PLANE_URL) is the origin every call goes to. Nil, or
	// an empty url, dials the local default, for development against a
	// control plane on this machine; a deployment that has no control plane
	// does not build the adapter at all (Endpoint.Hosted).
	ControlPlane *configv1.ControlPlaneConfig
	// Sign mints the internal-service bearer ResumeDaemonForRun presents.
	// Nil — no INTERNAL_SERVICE_SECRET — leaves that one call unsupported;
	// every other call presents the caller's own token.
	// forge:optional-dep
	Sign func() (string, error)
	// HTTPClient carries every call. Nil uses a client with a 30s timeout.
	// forge:optional-dep
	HTTPClient *http.Client
}

// MyOrganization is one org the caller belongs to and their role in it ("owner", "admin" or
// "member").
type MyOrganization struct {
	ID, Role string
	// Slug is the org's URL slug (MyOrganization.slug), for links into it.
	Slug string
}

// AdminActionApproval is one admin action approval request waiting on the
// caller (controlplane.v1.PendingAdminActionApproval): a run, or a batch's
// runs, of one action in one environment. It carries neither the request
// body nor the requester's reason.
type AdminActionApproval struct {
	ApprovalID, RunID, OrgID           string
	EnvironmentID, EnvironmentName     string
	Procedure, Label                   string
	RequesterKind, RequesterID         string
	RequesterName                      string
	ReasonPresent, RequesterCounts     bool
	ApprovalsReceived, ApprovalsNeeded int32
	BatchID                            string
	RunCount                           int32
	DryRun                             bool
	Via, ActAsUserID, Workload         string
	ReleaseID                          string
	CreatedAt, ExpiresAt               time.Time
}

// MlRemediation is one ML remediation action the control plane holds
// (controlplane.v1.MlRemediation), as the Inbox lists it.
type MlRemediation struct {
	ID, OrgID, ClusterID, Env string
	Rule, Action, State, Mode string
	SubjectKind, SubjectName  string
	SubjectNamespace          string
	RunName, RunNamespace     string
	FindingID, Reason         string
	CreatedAt, ExpiresAt      time.Time
}
