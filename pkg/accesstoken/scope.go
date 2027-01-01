package accesstoken

import "strings"

// Scope names one authority a token may carry, spelled <product>:<action>.
//
// SCOPES ARE THE ONLY THING THAT DISTINGUISHES ONE CREDENTIAL FROM ANOTHER.
// A CI deploy token, a daemon's connection credential, an LLM gateway key and
// a connector credential differ in their scope set (and binding), not in their
// table, prefix, hashing or authentication path.
//
// THE SET IS CLOSED. A scope that cannot be spelled cannot be granted, which is
// a stronger guarantee than a handler remembering to refuse it. A store backs
// this with a database CHECK over the same list, declared
// `COMMENT ON CONSTRAINT … IS 'forge:closed-set accesstoken.AllScopes'`, and
// `forge lint` fails when the CHECK and AllScopes differ, so neither can gain
// a member alone.
type Scope string

const (
	// ScopeDeployRead reads the org's deploy state.
	ScopeDeployRead Scope = "deploy:read"
	// ScopeDeployWrite mutates it (releases, environments, publish,
	// promote). Implies deploy:read at the point of use.
	ScopeDeployWrite Scope = "deploy:write"
	// ScopeDeployConfigRead reads the VALUES of a release's rendered
	// configuration: a workload's plain env var values and its rendered
	// manifest, read on demand from the bundle that applied and redacted
	// (release.RedactObject) before it leaves the server. deploy:read sees
	// the same configuration by NAME only.
	//
	// ITS OWN SCOPE, NOT A DEPLOY READ. A plain env value can be sensitive by
	// accident (a DSN with a password, a token pasted into `value:`), which
	// is why every ledger row, shape and summary keeps names only; showing
	// values is a deliberate widening, granted and audited. So it implies
	// nothing and nothing implies it:
	//
	//   - not deploy:write. Shipping a release is not reading what it
	//     carries, and the org CI token that deploys every env must not
	//     become a way to read every env's config. Every write path reads
	//     deploy STATE first (hence write-implies-read); none reads values.
	//   - not deploy:read either way. deploy:read is org-wide and has no
	//     environment confinement to honour, while this scope may be bound to
	//     one environment (like db:query); implying deploy:read would let an
	//     env-confined token read every env's deploy state.
	ScopeDeployConfigRead Scope = "deploy:config:read"

	// ScopeSourcemapsWrite files a frontend's source maps in the platform
	// registry, and does nothing else: push (and pull, which a push needs)
	// on the org's `<org>/<project>/<frontend>-sourcemaps` repositories only.
	// It exists for the CI job that files the maps of a bundle forge did not
	// build (`forge frontend sourcemaps push`, the Electron renderer), which
	// otherwise needed deploy:write: every image in the org, every release,
	// every gate.
	//
	// A REGISTRY-ONLY CREDENTIAL (RegistryOnly). A grant naming it names
	// no other scope, acts as no person, is bound to nothing, and no wildcard
	// resolves to it (Grant.Validate, Grant.Admissible). A token carrying it
	// is admitted by the registry's token realm alone: a control plane
	// refuses it on every RPC, so a leaked one cannot even read the org's
	// name. That is why `forge frontend sourcemaps push --org` exists.
	//
	// It implies nothing and nothing implies it. deploy:write already pushes
	// to these repositories through its own rule, so no existing token gains
	// or loses anything.
	ScopeSourcemapsWrite Scope = "sourcemaps:write"

	// ScopeBillingRead reads the org's billing-backed cost and usage. It grants
	// no billing management rights and is not implied by deploy or telemetry
	// authority. Consumers must check the tenant and current grants at use.
	ScopeBillingRead Scope = "billing:read"

	// ScopeClusterManage registers, rotates and removes the org's BYO
	// clusters — the credentials the platform uses to reach infrastructure
	// the org owns. Its own product, not a deploy action: deploy:write moves
	// a release onto clusters the org already trusts, and must not be able
	// to change WHICH clusters those are. An org-admin authority.
	ScopeClusterManage Scope = "cluster:manage"

	// ScopeTokenRead lists the org's machine credentials — an inventory of
	// its automation, so a separate authority from deploy:read.
	ScopeTokenRead Scope = "token:read"
	// ScopeTokenWrite mints and revokes credentials, bounded by Covers: a
	// holder can never grant a scope it does not hold. Without this scope a
	// token cannot mint at all, which is the general form of "a PAT cannot
	// mint a PAT".
	ScopeTokenWrite Scope = "token:write"

	// ScopeReliantAPI acts as the token's acting user against the reliant
	// API — the CLI / automation credential. Requires an acting user.
	ScopeReliantAPI Scope = "reliant:api"

	// ScopeDaemonConnect authenticates a daemon's stream to the gateway.
	// When bound to a daemon resource it authenticates as that daemon only.
	ScopeDaemonConnect Scope = "daemon:connect"

	// ScopeLLMInvoke calls the LLM gateway, billed to the acting user.
	ScopeLLMInvoke Scope = "llm:invoke"

	// ScopeProxyPort reaches one proxied daemon port. Always bound to a
	// port resource: an unbound port credential would open every port.
	ScopeProxyPort Scope = "proxy:port"

	// ScopeMCPConnector is a third-party MCP client's credential, confined to
	// one connector grant. Always bound to a connector resource.
	ScopeMCPConnector Scope = "mcp:connector"

	// ScopeMCPOAuth is a third-party MCP client's OAuth access token, issued by
	// an authorization server for one MCP resource (RFC 8707). It reaches that
	// MCP server, and nothing else, as its acting user: the server confines it
	// further to the connector grants that person consented to for its client.
	// It is always the token's only scope, names the client it was issued to
	// (Grant.ClientID) and the resource it is for (Grant.Audience), and is
	// never bound to a resource: the audience is its confinement.
	ScopeMCPOAuth Scope = "mcp:oauth"

	// ScopeMCPForge is the OAuth access token of an MCP client connected to
	// the hosted Reliant Forge MCP server: the mcp:oauth shape (the token's
	// only scope, naming its client and its RFC 8707 audience, acting as a
	// person, never bound, never ephemeral), for a server whose tools call
	// the control plane AS that person. It carries no product scope itself.
	// A control plane admits it only on the procedures the hosted forge tools
	// call (MCPForgeProcedures) and, per call, only with the one scope that
	// procedure needs AND the person holds right now. So it can never do more
	// than both its person and the hosted tools can, and nothing at all
	// outside the tools' calls.
	//
	// A sibling of mcp:oauth, not a widening of it: an mcp:oauth token is
	// refused by every control-plane procedure but a wake, and must stay
	// so for every MCP server that is not the forge one.
	ScopeMCPForge Scope = "mcp:forge"

	// ScopeDaemonResume resolves and wakes ONE suspended daemon on its acting
	// user's behalf, so a run nobody is watching (a scheduled trigger) can
	// reach the machine it was told to run on. Always bound to that daemon
	// resource and always acting as a user: an unbound resume credential
	// could wake every machine the person owns, and the point of a trigger
	// naming its daemon is that it never needs to.
	//
	// Wake only. It cannot connect AS the daemon (daemon:connect), run
	// anything on it, or read anything from it; the worst a leaked one does
	// is start a machine its owner already pays for.
	ScopeDaemonResume Scope = "daemon:resume"

	// ScopeDaemonManage lists, starts, stops and resizes the daemons its
	// acting user owns, as the machine settings page does: a person's CLI
	// login managing their own machines. Always acting as a user, and never
	// bound to anything — in particular never to a daemon, so no daemon's
	// own credential (a daemon wildcard resolves through Grant.Admissible)
	// and nothing an agent running on a daemon holds can carry it. Starting
	// and resizing spend the person's money, which is why a machine must not
	// be able to do it for itself or its siblings.
	//
	// It implies nothing and nothing implies it: not daemon:resume (one
	// bound machine, wake only), not daemon:connect, not reliant:api. The
	// consumer still resolves ownership, plan and funding from the acting
	// user exactly as for the person's own session.
	ScopeDaemonManage Scope = "daemon:manage"

	// ScopeSecretRead lists the org's managed secrets' METADATA (names,
	// versions) for every environment, and — for LOCAL environments ONLY —
	// pulls their VALUES (LocalSecretService/PullSecrets), because a LOCAL
	// env's workloads run on the developer's machine (`forge env up`) and
	// need them there. A PERSISTENT environment's values are never readable
	// through a token: the platform materializes them into its workloads and
	// the pull path is structurally confined to local envs.
	ScopeSecretRead Scope = "secret:read"
	// ScopeSecretWrite sets and deletes managed secret values. Implies
	// secret:read at the point of use.
	ScopeSecretWrite Scope = "secret:write"

	// ScopeDomainRead lists the org's custom domains and their bindings.
	ScopeDomainRead Scope = "domain:read"
	// ScopeDomainWrite registers domains, requests certificates and binds
	// them to environments. Implies domain:read at the point of use.
	//
	// ITS OWN PRODUCT, NOT A DEPLOY ACTION. A domain is a PUBLIC IDENTITY
	// and a certificate is issued in the org's name; binding one repoints
	// live traffic. deploy:write moves a release onto hostnames the org
	// already owns, and must not be able to change which names those are —
	// the same separation cluster:manage has from deploy:write.
	ScopeDomainWrite Scope = "domain:write"

	// ScopeIdentityRead reads an environment's managed identity: its status
	// and the end users of its instance, with their roles.
	ScopeIdentityRead Scope = "identity:read"
	// ScopeIdentityManage administers those end users: invite, change roles,
	// lock, delete, end sessions, issue password-set codes, and export the
	// instance. Implies identity:read at the point of use.
	//
	// ITS OWN PRODUCT, NOT A DEPLOY ACTION. It acts on the PEOPLE who sign in
	// to the org's apps, not on the org's infrastructure: a code it issues
	// sets an end user's password. deploy:write ships a release and must not
	// be able to take over the accounts of the people who use it.
	ScopeIdentityManage Scope = "identity:manage"

	// ScopeObsRead reads an environment's telemetry and what is derived from
	// it: traces, logs, metrics, issues and release health. Org automation
	// tokens carry it so CI and agents can gate a deploy on `forge obs check`.
	ScopeObsRead Scope = "obs:read"
	// ScopeObsTriage changes an issue's triage state (resolve, ignore,
	// unresolve). Implies obs:read at the point of use.
	//
	// ITS OWN SCOPE, NOT A READ. A read-only automation token must not be
	// able to silence an alert, so triage is held explicitly even by a
	// holder that reads.
	ScopeObsTriage Scope = "obs:triage"
	// ScopeObsWrite authors the org's observability workspace: dashboards
	// (save, restore, archive, promote) and anything else a person edits in
	// the telemetry console. Implies obs:read at the point of use.
	//
	// ITS OWN SCOPE, NOT TRIAGE. obs:triage changes the state of an issue; this
	// changes shared, versioned artifacts the whole org reads. Neither implies
	// the other, so a token that silences alerts cannot rewrite dashboards and
	// the reverse. Never bound to an environment: what it writes is org-wide.
	ScopeObsWrite Scope = "obs:write"

	// ScopeDBQuery runs a read-only query against an environment's database.
	// Not implied by any other scope and implying none: the data in an
	// app's database is the app's users' data, a different class of authority
	// from the telemetry obs:read reads. A real environment's policy may
	// further restrict it to people (audited); the scope alone never opens
	// one.
	ScopeDBQuery Scope = "db:query"
	// ScopeStorageRead reads an environment's object storage: lists a
	// bucket's prefixes and objects, reads an object's metadata, previews it
	// and mints a short-lived download URL. Read-only; nothing it permits
	// writes, renames or deletes an object.
	//
	// ITS OWN SCOPE, NOT db:query. Uploads are a different class of data from
	// rows (users' documents, images, exports) and are often more sensitive,
	// so an org can let support read rows without reading files. Not implied
	// by any other scope and implying none. Like db:query it may be confined
	// to one environment, and a real environment's policy
	// (data_access.storage) may further restrict it to people; the scope
	// alone never opens one.
	ScopeStorageRead Scope = "storage:read"

	// The five scopes below narrow the reliant API for SDK callers: an app
	// that starts runs, or fires a trigger, need not hold the person's whole
	// API. They are PRODUCT scopes for a Reliant API (RunService and
	// TriggerService), checked by that API with RequireScope; this package
	// knows no rpc. See the "Runs and triggers" section of the package
	// documentation in runs_triggers.go for the rpc mapping.
	//
	// Every one acts as a person (RequiresActingUser): a run executes as a
	// user, with that user's connections and billing. None is bindable to a
	// resource. reliant:api permits all five (Permits), so no existing
	// reliant:api token loses or gains anything.

	// ScopeRunsStart starts runs. Implies runs:read at the point of use.
	ScopeRunsStart Scope = "runs:start"
	// ScopeRunsRead reads runs: state, lists, events.
	ScopeRunsRead Scope = "runs:read"
	// ScopeRunsControl steers a run that already exists: pause, resume,
	// cancel, interrupt, signal. Implies runs:read at the point of use. It
	// does not start runs; runs:start does not control them.
	ScopeRunsControl Scope = "runs:control"
	// ScopeTriggersFire fires an existing trigger now. Fire starts a run, so
	// it is not implied by, and does not imply, runs:start; and it cannot
	// change what a trigger is or whether it is enabled (triggers:manage).
	ScopeTriggersFire Scope = "triggers:fire"
	// ScopeTriggersManage creates, updates, deletes, enables and disables
	// triggers and rotates a webhook token. Activation is gated by this
	// permission, not by who holds the token. It does not imply
	// triggers:fire: managing what runs unattended and running it now are
	// different authorities.
	ScopeTriggersManage Scope = "triggers:manage"

	// The four scopes below narrow the reliant API for callers that act on
	// the person's inbox: they see what is waiting on the person, dismiss it,
	// decide approvals and answer an agent's questions. Like the runs and
	// triggers scopes they are PRODUCT scopes for a Reliant API (InboxService,
	// ApprovalService, QuestionService), checked by that API with
	// RequireScope. See inbox.go for the rpc mapping.
	//
	// Every one acts as a person (RequiresActingUser) and none is bindable to
	// a resource. reliant:api permits all four (Permits).

	// ScopeReliantMobileRead is the dedicated, client-bound mobile read credential.
	ScopeReliantMobileRead Scope = "reliant:mobile:read"
	// ScopeReliantMobileWorkspace is the distinct, client-bound mobile workspace credential.
	ScopeReliantMobileWorkspace Scope = "reliant:mobile:workspace"

	// ScopeInboxRead lists the person's inbox.
	ScopeInboxRead Scope = "inbox:read"
	// ScopeInboxManage dismisses and restores inbox items. Implies
	// inbox:read at the point of use.
	ScopeInboxManage Scope = "inbox:manage"
	// ScopeApprovalsDecide approves or denies a pending approval, one or in a
	// batch. It implies nothing and is implied by nothing but reliant:api:
	// seeing an approval (inbox:read) is not deciding it.
	ScopeApprovalsDecide Scope = "approvals:decide"
	// ScopeQuestionsAnswer answers a question an agent asked the person.
	ScopeQuestionsAnswer Scope = "questions:answer"

	// The two scopes below run Changes: remote config, gradual rollouts and
	// A/B tests, one record per change per environment (see changes.go).

	// ScopeChangesWrite drafts a change, edits its draft, sets who previews
	// it, and STOPS it. Stopping is here, not under changes:launch, because
	// turning a change off is the kill switch: whoever may touch a change at
	// all must be able to stop it without waiting for anyone.
	ScopeChangesWrite Scope = "changes:write"
	// ScopeChangesLaunch starts a change's delivery to real users: launches
	// an experiment run, ramps a percentage, rolls a variant out to everyone
	// and ends a run. Implies changes:write at the point of use (a holder
	// that can launch can also stop). A protected environment's policy may
	// further require a person to approve; the scope alone never opens one.
	ScopeChangesLaunch Scope = "changes:launch"

	// ScopeVulnRead reads the vulnerability findings of the org's releases
	// and environments: the per-env summary, the findings list, one advisory
	// across every artifact it touches, and a release's findings.
	//
	// ITS OWN SCOPE, NOT A DEPLOY READ. A list of exploitable
	// vulnerabilities in what is running is an attack map, so it implies
	// nothing and nothing implies it:
	//
	//   - not deploy:write. The CI token that records releases (and their
	//     SBOMs) must not, by default, read what is exploitable in every
	//     env. A machine token carries this only when it was minted in.
	//   - not deploy:read. Seeing which release runs where is not seeing
	//     which of its packages are exploitable; a store grants it to
	//     deploy:read holders once, explicitly, rather than through an
	//     implication every future deploy:read token would inherit.
	//
	// Like obs:read it may be bound to one environment, confining the token
	// to that env's findings.
	ScopeVulnRead Scope = "vuln:read"

	// The two scopes below are the Tests product: test results, coverage and
	// flaky tests recorded per commit, release and environment (control-plane
	// TestService).

	// ScopeTestsRead reads the org's test record: runs and their failures,
	// coverage per package, file and line, flake states and a release's
	// tests.
	//
	// ITS OWN SCOPE, NOT A DEPLOY READ. A test's failure output can quote
	// config, request bodies and log lines, so it is not readable by every
	// token that can see or record a deploy. It implies nothing and nothing
	// implies it — not deploy:read, not deploy:write, not tests:write. A
	// store grants it to deploy:read holders once, explicitly, rather than
	// through an implication every future deploy:read token would inherit
	// (the vuln:read rule).
	//
	// Like vuln:read it may be bound to one environment, confining the
	// token to the runs recorded against that env.
	ScopeTestsRead Scope = "tests:read"
	// ScopeTestsWrite uploads test runs (control-plane RecordTestRun), and
	// does nothing else. A narrow upload scope like sourcemaps:write: a pull
	// request's CI job records its tests holding this, without deploy:write
	// and the release, promotion and gate authority that comes with it. A
	// consumer that also accepts deploy:write for an upload (so a deploying
	// CI needs no second token) says so in its own rpc mapping; this package
	// does not imply it.
	//
	// It implies nothing and nothing implies it. In particular it does not
	// imply tests:read: an upload reads nothing back, and the CI token of
	// every pull request must not become a way to read every run's failure
	// output. Unlike sourcemaps:write it is not registry-only: its whole
	// authority is a control-plane rpc. It binds to nothing (an upload names
	// its environment in the request, which this binding would not confine).
	ScopeTestsWrite Scope = "tests:write"

	// ScopeChangesRead reads one environment's Changes snapshot
	// (control-plane ChangesService.GetChangesSnapshot), and does nothing
	// else. It is the credential of an app NOT on Reliant Cloud, which
	// fetches the snapshot its backend evaluates (pkg/changes
	// OpenControlPlane) instead of reading a mounted file. It acts as no
	// person and may be bound to one environment, confining a leaked app
	// token to that environment's snapshot. changes:write and
	// changes:launch imply it at the point of use (see changes.go); nothing
	// else does, and it implies nothing.
	ScopeChangesRead Scope = "changes:read"

	// ScopeSBOMWrite records a release's SBOM (control-plane
	// RecordReleaseSBOM), and does nothing else. It is a narrow upload scope
	// like tests:write: the CI job that sends the SBOMs of a release someone
	// else recorded holds this, without deploy:write. It never cuts or
	// promotes a release, never records a test run and reads nothing back.
	// A consumer that also accepts deploy:write for the upload (so the job
	// that cuts the release needs no second token) says so in its own rpc
	// mapping; this package does not imply it.
	//
	// WRITE-ONCE, SO PROTECTED REFS ONLY. A recorded SBOM is never
	// replaced: a different one for the same artifact is refused, so
	// whoever writes first wins for good. That is why a CI identity is
	// minted it only on a protected ref (FederationProtectedRef), where a
	// run on a branch anyone with push access controls cannot write first.
	//
	// It implies nothing and nothing implies it: not vuln:read (sending an
	// SBOM is not reading what is exploitable in it), not deploy:read. It
	// binds to nothing (an upload names its release in the request, which a
	// binding would not confine).
	ScopeSBOMWrite Scope = "sbom:write"

	// ScopeConnectionsManage lists, creates, tests, renames, sets the
	// default of and deletes the person's own connections (OAuth and API
	// key). Like the inbox scopes it is a PRODUCT scope for a Reliant API
	// (ConnectionService), checked by that API with RequireScope; see
	// connections.go for the rpc mapping. It is what a Reliant Engine
	// end-user session token holds to connect that end user's accounts.
	//
	// It acts as a person (RequiresActingUser), is not bindable to a
	// resource, and implies nothing. reliant:api permits it (Permits).
	ScopeConnectionsManage Scope = "connections:manage"

	// The three scopes below are Runbooks: a project's hosted runbook pages
	// (control-plane RunbooksService; docs/proposals/runbooks.md, section
	// 9). Repo pages (docs/runbooks/) need none: they are files, reviewed by
	// the pull request that merges them.

	// ScopeRunbooksRead reads a project's hosted runbook pages, their
	// revisions and the runbook log, and resolves the pages bound to an
	// alert, service or issue. Every member holds it (ClassMember), as they
	// hold obs:read: the pages describe the telemetry they already read. It
	// binds to nothing (a page spans the project's environments).
	ScopeRunbooksRead Scope = "runbooks:read"
	// ScopeRunbooksWrite writes, reverts and archives hosted runbook pages.
	// Every member holds it, and so does every credential acting as one,
	// their daemon included: agents write pages directly (proposal decision
	// 5), and each revision they write is UNREVIEWED until a person reviews
	// it. It implies runbooks:read at the point of use and nothing else; it
	// never reviews.
	ScopeRunbooksWrite Scope = "runbooks:write"
	// ScopeRunbooksReview marks a hosted revision reviewed, pinning its
	// content hash: the team's word that the page is right. Held by grant
	// (the developer and admin bundles), NEVER ON A DAEMON and never
	// elevated to on demand, so the credential an agent runs with cannot
	// vouch for what the agent wrote; a consumer also refuses it to a
	// machine credential altogether (control-plane: a review needs a
	// person). It implies nothing and nothing implies it.
	ScopeRunbooksReview Scope = "runbooks:review"

	// ScopeMLLedger is a training workload's credential for the
	// training-run ledger (control-plane MlTrainingLedgerService:
	// BeginMlAttempt, PublishMlCheckpoint, EndMlAttempt;
	// docs/proposals/ml-training-ledger.md, decision 1). It begins an
	// attempt of a run, which fences every older attempt's checkpoint
	// publishes, publishes a checkpoint under the attempt's epoch, and ends
	// the attempt. It does nothing else: it reads no run back beyond its own
	// Begin's answer, launches nothing and records no eval.
	//
	// It is a WORKLOAD credential, not a person's: it acts as no person, is
	// in no bundle (an org's CI or an admin never holds it by default), is
	// never elevated to on demand, and its binding to one environment is
	// REQUIRED. An unbound ml:ledger would let one leaked training pod fence
	// the runs of every environment of the org, so an org automation
	// wildcard never resolves to it, and a daemon's credential cannot carry
	// it (its binding is a different kind). The control plane mints it into
	// a forge.ControlPlaneSecret of kind ml_ledger_token; a team without a
	// connected cluster mints it with --bind-env.
	//
	// It implies nothing and nothing implies it.
	ScopeMLLedger Scope = "ml:ledger"

	// ScopeMLRemediate is the in-cluster ML remediation executor's
	// credential (control-plane MlRemediationService: PullMlRemediationWork
	// and ReportMlRemediation; docs/proposals/ml-remediation.md §7.3). It
	// pulls the approved actions and control-plane signals for ONE (org,
	// cluster) and reports what the executor proposed, applied, failed or
	// suppressed there. It does nothing else: it reads no telemetry, approves
	// nothing and launches nothing.
	//
	// It is a MACHINE credential: it acts as no person, is in no bundle, is
	// never elevated to on demand and never rides a daemon. The executor
	// holds it only by exchanging its cluster's projected ServiceAccount
	// token (ClusterFederatable), or, where the cluster's issuer cannot be
	// registered, as a key the control plane delivers.
	//
	// It implies nothing and nothing implies it.
	ScopeMLRemediate Scope = "ml:remediate"

	// ScopeObsContentRead reads captured GenAI content: the prompt,
	// completion and tool input/output bodies an env's LLM spans recorded,
	// stored apart from the spans themselves (genai_content;
	// docs/proposals/llm-agent-observability.md, section 4 "Read access"
	// and decision 4). obs:read sees the same calls by shape only: model,
	// tokens, latency, finish reason, never a body.
	//
	// ITS OWN SCOPE, NOT obs:read. A prompt carries whatever the app's
	// users typed and whatever the app retrieved for them, so reading
	// bodies is a deliberate widening of telemetry, granted per person and
	// audited. It implies nothing and nothing implies it: not obs:read
	// (every member holds that, and their daemon with it), not obs:triage
	// or obs:write (acting on telemetry is not reading what users said),
	// not db:query (the content store is not the app's database). It may
	// be bound to ONE environment, like obs:read and deploy:config:read: a
	// person granted prod's content reads no other env's. The control
	// plane audits every read, and an agent reads content only with a
	// person's grant: their daemon or personal token spends that person's
	// grant for that env, never one of its own. It acts as a person
	// (RequiresActingUser), so no org automation token can carry it.
	ScopeObsContentRead Scope = "obs:content:read"

	// ScopeSecretUse runs a command with a stored secret's value injected,
	// after a person approves each use (reliant's approved exec;
	// reliant dev-docs/proposals/agent-secret-use.md, section 4). The
	// command's process sees the value; the agent that asked for it and the
	// person approving it do not.
	//
	// CHECKED ON THE APPROVING PERSON, NEVER ON A TOKEN. A consumer reads it
	// from the approver's grants when the approval is resolved, so it exists
	// to be granted and revoked per person, per environment; a token holding
	// it cannot approve anything (approvals are decided by a person) and so
	// uses nothing. Hence never on a daemon (the credential an agent runs
	// with) and never produced by an on-demand exchange.
	//
	// ITS OWN SCOPE, NOT secret:read OR secret:write. secret:read never
	// reaches a persistent environment's values and binds to nothing;
	// secret:write sets values, and whoever may set a secret need not be
	// whoever may use it, nor the reverse (an exec user must not be able to
	// rotate it). It implies nothing and nothing implies it.
	//
	// Sensitive: in no bundle and not membership-implied, so a person holds it
	// only by a grant naming it (a consumer's admin preset includes it, as it
	// includes secret:write). Like secret:write, a consumer may bind that
	// grant to one environment (a member grant, not a token binding: a
	// token's binding would claim a confinement no token use enforces).
	ScopeSecretUse Scope = "secret:use"

	// ScopeEventsRead reads the org's platform event feed: the ordered log
	// of what happened to its releases, promotions, gates, health
	// verdicts, alerts, issues, tests and the rest, one typed event per
	// state change (control-plane PlatformEventService). It is what a
	// Reliant automation's connection holds to follow the feed, and what
	// `forge events` reads with.
	//
	// AN UMBRELLA FOR READING THE FEED, NOT FOR WHAT AN EVENT IS ABOUT. An
	// event summarises a change; it never carries what the family's own
	// read returns (a test's failure output, a trace, a config value). A
	// control plane admits it on the feed's rpcs and decides, per event
	// family, which events its holder sees: a family whose own reads are
	// sensitive (vulnerabilities, billing) may require that family's own
	// scope beside this one. So it implies nothing and nothing implies it:
	//
	//   - not deploy:read, obs:read or tests:read, either way. Following
	//     the feed is not reading a release, a trace or a run, and a holder
	//     of those families' scopes reads the feed only once a store grants
	//     it this one, explicitly, rather than through an implication every
	//     future token would inherit (the vuln:read rule).
	//   - not vuln:read or billing:read. Their events stay behind their own
	//     scopes, server-side.
	//
	// Like obs:read it may be bound to one environment, confining the token
	// to that env's events. It acts as no person, so an org automation token
	// may carry it.
	ScopeEventsRead Scope = "events:read"

	// The two scopes below are a status page's posted incidents: the words
	// an organization publishes to its own users about an outage
	// (control-plane StatusService; docs/proposals/status-page.md, section
	// 8 and decision 12). See status.go for the rpc mapping.

	// ScopeStatusWrite creates a status page incident, drafts its updates
	// and discards a draft (and, later, schedules maintenance). A draft is
	// never public: people and agents both draft, so it rides a daemon's
	// credential, and an org automation token may carry it. It implies
	// nothing; it never publishes.
	ScopeStatusWrite Scope = "status:write"
	// ScopeStatusPublish publishes an update, overrides a component's shown
	// state, hides a published update (and, later, changes a page's
	// visibility). Implies status:write at the point of use (a holder that
	// can publish can draft). Held by grant (the admin bundle), NEVER ON A
	// DAEMON and never elevated to on demand: public words speak for the
	// company, and an agent's credential never publishes them (proposal
	// decision 4). A control plane further requires a PERSON in a browser
	// session for every act this scope covers; that is the control plane's
	// check, made with the credential's identity, and the scope alone never
	// satisfies it.
	ScopeStatusPublish Scope = "status:publish"

	// The two scopes below are an app's admin actions: the support and
	// operations procedures an app declares in its proto and KCL (refund an
	// order, resend an invite) that a control plane's AdminActionService
	// invokes on a person's behalf. See admin.go for the rpc mapping.

	// ScopeAdminRead lists an environment's admin actions and reads their
	// runs: who invoked what, when, and how it ended (never a request or
	// response body; a control plane stores neither). It is also the read
	// scope of the platform event family `admin`. It implies nothing and
	// nothing but admin:invoke implies it: reading a run is not reading the
	// app's data, nor a release, a trace or a database row.
	ScopeAdminRead Scope = "admin:read"
	// ScopeAdminInvoke invokes an environment's admin actions: one, a
	// batch, or a dry run, and mints the operator token a CLI uses to
	// reach a cluster the control plane cannot dial. Bound to one
	// environment, it is the grant that decides who may operate that env
	// at all. It is NOT the whole authorization: a control plane also
	// requires the caller to hold one of the action's roles (declared per
	// env in KCL), and applies the action's own confirm, reason, approval
	// and rate policy, so the scope admits a caller to the gateway and the
	// action decides the rest. Implies admin:read at the point of use (an
	// invoker reads the list it invokes from and the runs it started).
	// Held by grant (the admin bundle) and allowed on a daemon and through
	// an exchange: an agent's tool or a workflow step invokes as its
	// person, under the same role and approval checks.
	ScopeAdminInvoke Scope = "admin:invoke"
)

// AllScopes is the closed set, grouped by product, least authority first.
var AllScopes = []Scope{
	ScopeDeployRead,
	ScopeDeployWrite,
	ScopeDeployConfigRead,
	ScopeBillingRead,
	ScopeClusterManage,
	ScopeTokenRead,
	ScopeTokenWrite,
	ScopeReliantAPI,
	ScopeDaemonConnect,
	ScopeLLMInvoke,
	ScopeProxyPort,
	ScopeMCPConnector,
	ScopeMCPOAuth,
	ScopeDaemonResume,
	ScopeDaemonManage,
	ScopeSecretRead,
	ScopeSecretWrite,
	ScopeDomainRead,
	ScopeDomainWrite,
	ScopeIdentityRead,
	ScopeIdentityManage,
	ScopeObsRead,
	ScopeObsTriage,
	ScopeObsWrite,
	ScopeDBQuery,
	ScopeStorageRead,
	ScopeRunsStart,
	ScopeRunsRead,
	ScopeRunsControl,
	ScopeTriggersFire,
	ScopeTriggersManage,
	ScopeInboxRead,
	ScopeInboxManage,
	ScopeApprovalsDecide,
	ScopeQuestionsAnswer,
	// Last, not beside deploy: a store's CHECK lists the set in this order,
	// so a new member appended changes no existing member's position.
	ScopeSourcemapsWrite,
	ScopeChangesWrite,
	ScopeChangesLaunch,
	ScopeVulnRead,
	ScopeTestsRead,
	ScopeTestsWrite,
	ScopeMCPForge,
	ScopeChangesRead,
	ScopeSBOMWrite,
	ScopeConnectionsManage,
	ScopeRunbooksRead,
	ScopeRunbooksWrite,
	ScopeRunbooksReview,
	ScopeObsContentRead,
	ScopeMLLedger,
	ScopeSecretUse,
	ScopeMLRemediate,
	ScopeStatusWrite,
	ScopeStatusPublish,
	ScopeEventsRead,
	ScopeAdminRead,
	ScopeAdminInvoke,
	ScopeReliantMobileRead,
	ScopeReliantMobileWorkspace,
}

// ParseScope maps a wire string onto a known Scope. An unknown string is an
// error, never a silently dropped entry: dropping "deploy:wrIte" would mint a
// token that authenticates and then refuses every write.
func ParseScope(s string) (Scope, bool) {
	for _, known := range AllScopes {
		if string(known) == s {
			return known, true
		}
	}
	return "", false
}

// Set is the authority a token carries. Build it with NewSet, the single place
// an unknown scope is rejected.
type Set map[Scope]struct{}

// NewSet builds a Set, refusing unknown and empty input.
//
// Refusing unknown scopes is the fail-closed direction on the READ path: a row
// written by a newer server may hold a scope this binary cannot evaluate, and
// proceeding with the understood subset would make a token's authority depend
// on which server version answered. An empty set is refused because a token
// with no authority that authenticates reads as an outage.
func NewSet(scopes []string) (Set, error) {
	if len(scopes) == 0 {
		return nil, &UnknownScopeError{Reason: "a token must carry at least one scope"}
	}
	out := make(Set, len(scopes))
	for _, raw := range scopes {
		scope, ok := ParseScope(raw)
		if !ok {
			return nil, &UnknownScopeError{Scope: raw, Reason: "not a scope this server recognises"}
		}
		out[scope] = struct{}{}
	}
	return out, nil
}

// SetOf builds a Set from known Scope constants. For call sites that name
// scopes in code, where an unknown value is a compile-time impossibility.
func SetOf(scopes ...Scope) Set {
	out := make(Set, len(scopes))
	for _, s := range scopes {
		out[s] = struct{}{}
	}
	return out
}

// UnknownScopeError names the scope that could not be evaluated.
type UnknownScopeError struct {
	Scope  string
	Reason string
}

func (e *UnknownScopeError) Error() string {
	if e.Scope == "" {
		return "accesstoken: " + e.Reason
	}
	return "accesstoken: scope " + e.Scope + ": " + e.Reason
}

// Has reports exact membership.
func (s Set) Has(scope Scope) bool {
	_, ok := s[scope]
	return ok
}

// Permits reports whether this set authorizes an action requiring `want`.
//
// WRITE IMPLIES READ, WITHIN ONE PRODUCT, AT THE POINT OF USE ONLY. The stored
// grant is not widened; a caller holding deploy:write may perform deploy reads
// because every write path reads first. No implication crosses products —
// deploy:write never implies token:read.
func (s Set) Permits(want Scope) bool {
	if s.Has(want) {
		return true
	}
	// reliant:api is the person's whole API, and the runs, triggers, inbox
	// and connections scopes are slices of it: a token minted before they
	// existed keeps every permission it had.
	if s.Has(ScopeReliantAPI) && (isRunsOrTriggersScope(want) || isInboxScope(want) || isConnectionsScope(want)) {
		return true
	}
	switch want {
	case ScopeInboxRead:
		return s.Has(ScopeInboxManage)
	case ScopeRunsRead:
		return s.Has(ScopeRunsStart) || s.Has(ScopeRunsControl)
	case ScopeDeployRead:
		return s.Has(ScopeDeployWrite)
	case ScopeTokenRead:
		return s.Has(ScopeTokenWrite)
	case ScopeSecretRead:
		return s.Has(ScopeSecretWrite)
	case ScopeDomainRead:
		return s.Has(ScopeDomainWrite)
	case ScopeIdentityRead:
		return s.Has(ScopeIdentityManage)
	case ScopeObsRead:
		return s.Has(ScopeObsTriage) || s.Has(ScopeObsWrite)
	case ScopeChangesWrite:
		return s.Has(ScopeChangesLaunch)
	case ScopeChangesRead:
		return s.Has(ScopeChangesWrite) || s.Has(ScopeChangesLaunch)
	case ScopeRunbooksRead:
		return s.Has(ScopeRunbooksWrite)
	case ScopeStatusWrite:
		return s.Has(ScopeStatusPublish)
	case ScopeAdminRead:
		return s.Has(ScopeAdminInvoke)
	default:
		return false
	}
}

// Covers reports whether this set may GRANT every scope in `requested`.
//
// THE RULE: a token may never mint a token carrying scopes it does not itself
// hold. Authority can be narrowed on delegation and never widened.
//
// It uses EXACT MEMBERSHIP, not Permits. Permits' write-implies-read is a
// statement about what an action needs; routing grants through it would make
// every future usability implication a minting power.
//
// An empty request is not covered — a subset test that returns true for the
// empty set is how a caller concludes a token may grant anything.
func (s Set) Covers(requested Set) bool {
	if len(requested) == 0 {
		return false
	}
	for scope := range requested {
		if !s.Has(scope) {
			return false
		}
	}
	return true
}

// Missing returns the scopes in `requested` this set does not hold, in
// AllScopes order, so a refusal can name what was over-reached.
func (s Set) Missing(requested Set) []Scope {
	out := make([]Scope, 0, len(requested))
	for _, scope := range AllScopes {
		if requested.Has(scope) && !s.Has(scope) {
			out = append(out, scope)
		}
	}
	return out
}

// Strings returns the scopes as wire strings in AllScopes order — stable, so
// two reads of one unchanged token serialize identically.
func (s Set) Strings() []string {
	out := make([]string, 0, len(s))
	for _, scope := range AllScopes {
		if s.Has(scope) {
			out = append(out, string(scope))
		}
	}
	return out
}

// String renders the set for diagnostics. Scopes are not secret.
func (s Set) String() string { return strings.Join(s.Strings(), ",") }

// JoinScopes renders a scope slice for an error message.
func JoinScopes(scopes []Scope) string {
	out := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		out = append(out, string(scope))
	}
	return strings.Join(out, ", ")
}

// ReasonScopeMissing is the error reason (svcerr.ReasonHeader) a server gives
// when the caller authenticated but its credential, or the person it acts
// for, lacks a scope the call needs. Signing in again does not fix it; a
// grant does. Carry the missing scopes in [ScopesHeader].
const ReasonScopeMissing = "scope_missing"

// ScopesHeader is the Connect error-metadata key that names the scopes a
// [ReasonScopeMissing] refusal is about, comma-separated with no spaces
// ("deploy:write,secret:read"; [ScopesHeaderValue]). Structured so a client
// can say which grant to ask for without parsing the message. A server
// attaches it with svcerr.WithMetadata; forge's CORS defaults expose it.
const ScopesHeader = "x-forge-error-scopes"

// ScopesHeaderValue renders scopes for [ScopesHeader].
func ScopesHeaderValue[S ~string](scopes []S) string {
	out := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		if s := strings.TrimSpace(string(scope)); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, ",")
}

// ParseScopesHeader reads a [ScopesHeader] value back into its scopes, in
// order. Blank entries are dropped; an empty value is nil.
func ParseScopesHeader(value string) []string {
	var out []string
	for _, s := range strings.Split(value, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
