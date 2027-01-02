// Copyright (c) 2025 Reliant Labs

// Package authz is the one place reliant decides whether a caller may read or
// change a resource. Every handler, tool and placement check asks it instead
// of comparing user ids itself, so the rule can change in one place.
//
// The rule today is ownership: the caller is the resource's owner
// (`user_id`), or, for a project, holds the owner's role on it (PROJECT
// OWNERS). A missing resource and one the caller may not see are the same
// answer, false, and every call site turns false into NotFound (or the
// PermissionDenied it already returned), so a caller cannot probe which ids
// exist.
//
// Read and Write are separate questions even though they have the same
// answer today. Organizations (control-plane docs/design/orgs-and-members.md
// §5) make the resource's org part of the decision, and read-only sharing
// (§6) lets a member read what they may not write, so each call site asks the
// question it means:
//
//   - Read: show the resource or anything derived from it (messages, runs,
//     plans, questions, the stream).
//   - Write: change it, act on it, or spend through it (send, pause, approve,
//     place work, wake or rename a machine).
//
// ── THE ORG HALF ──────────────────────────────────────────────────────
//
// A resource that belongs to an org (its org_id is set) is the caller's only
// while they are a LIVE member of that org, so a removed member loses the
// org's chats, projects, saved workflows and triggers even though they created
// them (control-plane docs/design/orgs-and-members.md §5). Membership is
// control-plane's: the decision asks the Membership the context carries
// (WithMembership; *orgs.Resolver, cached for orgs.CacheTTL), which every
// process installs once, at its edge: the API and daemon listeners for every
// request, the worker for every activity.
//
// It FAILS CLOSED. An error asking is a denial (the call site's NotFound), and
// so is an org resource decided on a context that carries no Membership at all,
// logged at ERROR because it means a path was never wired. A process's
// background (loops and consumers no listener or activity wraps) decides
// against the membership the process installed at boot
// (SetProcessMembership). A Membership that
// has no answer (a deployment with no control plane, AUTH_MODE=apikey, or a
// control plane without the rpc; IsMember's ok=false) keeps today's rule:
// owner only. Rows with no org (written before orgs) are owner-only too.
//
// A machine credential (an access token) is bound to one org and acts only
// there (WithCredentialOrg, which auth.WithMachineToken installs): it is
// refused an org resource of any other org, and a row with no org yet unless
// its org is the caller's default, the org the backfill stamps it with. A row
// whose org it would inherit (a chat or trigger of an org's project) is
// stamped with that org when it is created or backfilled, so the row's own org
// is what is compared. Kinds with no org yet (machines, trigger events) bind
// nothing: a credential reaches its owner's machines from any org.
//
// ── READ-ONLY SHARING ─────────────────────────────────────────────────
//
// A chat or project its owner shared with its org (visibility 'org';
// control-plane docs/design/org-sharing.md) is readable by every live member
// of that org: a VIEWER. Sharing widens CanReadChat and CanReadProject only;
// CanOwnChat, every CanWrite*, CanAccessPersonal, and the machine, trigger
// and saved workflow reads keep the owner rule. A viewer must hold a PERSON credential
// (WithCredentialKind, which auth.WithCredential installs at the edge): an
// agent's shell holds its user's CLI login, and a teammate's transcript is
// not something an agent may read into its context. Unset is not a person, so
// a path that never classified its credential refuses viewers. A read site
// admits viewers only once it opts in (WithViewerReads) by shaping its answer
// for them; ReadChatAccess / ReadProjectAccess decide, once, whether it is
// serving one (no composer, tool results elided), and every site that has not
// opted in stays owner-only.
//
// An ORG READER (OrgReaderChatAccess) is a service reading for an org as a
// whole, not a person: it reads only what sharing gives every member, a chat
// of that org shared with it, in the viewer's shape.
//
// Only this package and internal/store read a row's Visibility (guard_test);
// a handler that shows it asks ChatVisibility / ProjectVisibility.
//
// ── CHAT MEMBERS ──────────────────────────────────────────────────────
//
// A chat's owner, and its members at manage, may grant a person a level on it
// (chat_members: view, reply, manage; control-plane
// docs/design/chat-collaboration.md). A grant admits its holder only while
// they are a live member of the chat's org, acting as a person, through no
// credential bound to another org, and is read uncached at every decision
// from the Grants the context or the process carries (grants.go), so a revoke
// bites at once. A grant at any level reads the chat, even a private one, at a
// site that serves viewers (ReadChatAccess answers its level); CanReplyChat
// and CanManageChat answer the levels above, and visibility never changes
// them. Every action on a chat asks CanOwnChat until a PR moves its site, with
// its test: a site nobody moves stays owner-only. Only this package and
// internal/store read a chat_members row (guard_test).
//
// An owner can always stop their chat: pausing it, interrupting it,
// cancelling a tool call and ending its run ask CanStopOwnChat, which holds
// whatever the state of the chat's project or the owner's membership.
//
// The resource kinds that will belong to an org: chats, projects, machines,
// saved workflows (workflow_drafts), triggers and their events. A workflow
// run (the workflows table) is authorized through its chat, which every run
// has, and inherits the chat's org.
//
// ── NAMED PEOPLE ON A PROJECT ─────────────────────────────────────────
//
// A project's owner may name people who read it (project_members, role viewer;
// control-plane docs/design/per-person-sharing.md §2.1), whether or not it is
// shared with the org. A named person reads the project, its team memory, and
// the chats that follow it (stored 'project'), as a VIEWER, and nothing more:
// never a write, a new chat in it or a private chat in it. The grant admits them only as a chat
// grant does: a live member of the project's org, acting as a person, through
// no credential bound to another org, at a site that serves viewers. It is read
// uncached from Grants, once per decision, or once per list
// (PrefetchProjectGrants). The org as a whole learns nothing of it:
// ProjectVisibility, ChatVisibility, OrgReaderChatAccess and the org feed see
// a project shared with named people as private. Where a viewer of an
// org-shared project may do more than read it, a named person may not
// (ReadsProjectByGrantOnly). Only this package and internal/store read a
// project_members row (guard_test).
//
// ── PROJECT OWNERS ────────────────────────────────────────────────────
//
// A project may have more than one owner, all equal: its user_id, and the
// people holding the owner role on it (project_members, core.ProjectRoleOwner).
// An added owner owns the PROJECT: they read, write and manage it as its owner
// does, through any credential of its org (a command line, an agent, a
// machine), while a live member of that org. A role only this package
// recognises as owner admits; any other value is a viewer's. It is asked only
// of someone who is not the project's user_id, and only for a project resource
// (resource.ownedProjectID), never for a chat in the project: owning a project
// is not owning its chats, which an added owner, and its user_id too, reads
// only when they follow the project, as a viewer. A role that cannot be read
// widens nothing: a project shared with the org still reads as a viewer's, and
// a write is ErrMembershipUnavailable.
//
// Two questions are asked of a project, and both mean owner today: may the
// caller work in it (CanWriteProject), and may they manage it
// (CanManageProject).
//
// ── END USERS ─────────────────────────────────────────────────────────
//
// A Reliant Engine end user (engine_end_users; dev-docs/design/reliant-engine.md
// §4.2, D3) is a customer's own user under the customer's org. A chat started
// for one carries its id (chats.end_user_id), and so does every run in it; the
// chat and its runs still belong to the app's service account (their owner).
// An END-USER SESSION TOKEN is that service account's access token bound to
// one end user (auth.EndUserID); the edge installs the binding with
// WithEndUser, next to WithCredentialOrg. On such a context every decision
// refuses every row but that end user's:
//
//   - deny and readDecision refuse a row whose end user is not the binding
//     (endUserRefuses): another end user's chat, the app's own chats (no end
//     user), and every kind that never has one: projects, machines, triggers
//     and their events, saved workflows, project groups, run log rows read
//     through CanReadOwn. Runs are decided through their chat, so a run of
//     another end user's chat is refused with it.
//   - It is never a viewer and never holds a grant (readDecision, memberDeny),
//     whatever a chat's visibility or chat_members say.
//   - Every decision that is not about a row is refused outright
//     (endUserBound): OrgMemberDenial, RequireOrgAdmin(Role), RequireOrgScope,
//     CanAccessPersonal, OrgScopeFor, MachineScopeFor, ProjectGroupCreateDenial,
//     every visibility change and every chat membership change.
//
// The refusal is the call site's usual NotFound. The app key (the same
// service account, with no binding) reads all of its org's end users' rows as
// their owner. The API also refuses an end-user session every procedure but
// a short allowlist (interceptors.endUserProcedures); this rule is what holds
// when one of those reads a row.
//
// An attachment also records the end user its run acts for, and a chat takes
// one by id only when the two name the same end user, or neither names one
// (SameEndUser, attachments.go). The worker binds no context, so that
// comparison of rows is what holds in a run.
//
// Personal resources (attachments, scenarios, integration connections,
// connector grants, video jobs) are their owner's alone by design and never
// become org-visible through this package: CanAccessPersonal is the one
// spelling of that check. An org's own connections (owner_kind 'org') are a
// different thing, owned by no member: OrgMemberDenial is the rule for using
// one.
//
// Store queries that filter `user_id = ?` in SQL (lists, and the
// *WithUserCheck reads) are visibility predicates, not decisions; the
// *WithUserCheck reads in internal/db confirm their row through this package
// too, so the seam sees every single-resource read. Owner-filtered lists keep
// the rows of an org their owner has left, so a list a caller sees passes
// through Visible as well, whether or not the request named an org.
//
//forge:exclude-contract: pure decisions over rows the caller already read; no state, no I/O, nothing to mock
package authz

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

// Membership answers whether userID is a live member of orgID. ok is false
// when the deployment has no answer (no orgs); err is an outage.
// *orgs.Resolver is one.
type Membership interface {
	IsMember(ctx context.Context, userID, orgID string) (member, ok bool, err error)
}

type membershipKey struct{}

// processMembership is the membership of a decision whose context carries
// none (SetProcessMembership).
var processMembership atomic.Pointer[Membership]

// SetProcessMembership installs m as the membership of every decision whose
// context carries none: the background of a process (its loops, consumers
// and reconcilers, which no listener or activity wraps) once it has built its
// org resolver at boot. A request's or an activity's own membership
// (WithMembership) always wins. nil clears it, and a decision with neither
// fails closed.
func SetProcessMembership(m Membership) {
	if m == nil {
		processMembership.Store(nil)
		return
	}
	processMembership.Store(&m)
}

// membershipOf is the membership a decision on ctx asks: ctx's own, else the
// process's, else nil.
func membershipOf(ctx context.Context) Membership {
	if m, ok := ctx.Value(membershipKey{}).(Membership); ok && m != nil {
		return m
	}
	if m := processMembership.Load(); m != nil {
		return *m
	}
	return nil
}

// WithMembership returns ctx carrying m, which every decision about an org
// resource on that context asks. A process installs it once, at its edge.
func WithMembership(ctx context.Context, m Membership) context.Context {
	return context.WithValue(ctx, membershipKey{}, m)
}

// NoOrgs is the Membership of a deployment without orgs: it never has an
// answer, so every decision is owner-only.
type NoOrgs struct{}

// IsMember implements Membership.
func (NoOrgs) IsMember(context.Context, string, string) (bool, bool, error) { return false, false, nil }

// DefaultOrg names no default org: there are no orgs.
func (NoOrgs) DefaultOrg(context.Context, string) (string, error) { return "", nil }

// defaultOrgs is a Membership that also names a user's default org ("" for
// none, or a deployment with none). *orgs.Resolver is one. A credential bound
// to an org reaches a row with no org yet only through it.
type defaultOrgs interface {
	DefaultOrg(ctx context.Context, userID string) (string, error)
}

type credentialOrgKey struct{}

// credentialBinding is the org a credential is bound to, and the first other
// org it was refused on this request (see CredentialRefusal).
type credentialBinding struct {
	org     string
	mu      sync.Mutex
	refused string
}

// WithCredentialOrg returns ctx acting through a credential bound to orgID:
// every decision on it refuses another org's resources. auth.WithMachineToken
// installs it with the token's org; "" binds nothing.
func WithCredentialOrg(ctx context.Context, orgID string) context.Context {
	if orgID == "" {
		return ctx
	}
	return context.WithValue(ctx, credentialOrgKey{}, &credentialBinding{org: orgID})
}

type endUserKey struct{}

// WithEndUser returns ctx acting through a credential bound to the Reliant
// Engine end user endUserID (an end-user session token; see END USERS in the
// package doc): every decision on it refuses every row but that end user's
// chats and runs. auth's Verified.Bind installs it with the token's binding,
// next to WithCredentialOrg; "" binds nothing.
func WithEndUser(ctx context.Context, endUserID string) context.Context {
	if endUserID == "" {
		return ctx
	}
	return context.WithValue(ctx, endUserKey{}, endUserID)
}

// WithoutEndUser returns ctx with its end-user binding removed. It is for the
// one question a binding must not answer: whether the ACTING PRINCIPAL (the
// app's service account) is a member of an org that holds a feature, which the
// Engine gate asks of every caller, session token included. Never use it to
// decide access to a row: every row decision keeps the binding.
func WithoutEndUser(ctx context.Context) context.Context {
	if _, ok := boundEndUser(ctx); !ok {
		return ctx
	}
	return context.WithValue(ctx, endUserKey{}, "")
}

// boundEndUser is the end user ctx's credential is bound to, if any.
func boundEndUser(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(endUserKey{}).(string)
	return id, ok && id != ""
}

// endUserRefuses reports whether ctx's credential is bound to an end user
// and r is not one of that end user's rows: another end user's, a row of no
// end user (the app's own), and every kind that never has one (projects,
// machines, triggers, saved workflows, personal resources). It is asked
// before anything else, so a bound credential is never an owner of anything
// else, never a viewer and never a grant holder.
func endUserRefuses(ctx context.Context, r resource) bool {
	bound, ok := boundEndUser(ctx)
	if !ok || r.endUserID == bound {
		return false
	}
	logging.InfoContext(ctx, "[authz] an end-user session; denying a row of another end user or of none",
		"end_user_id", bound, "row_end_user_id", r.endUserID)
	return true
}

// endUserBound reports whether ctx's credential is bound to an end user: the
// refusal of every decision about something that is no chat or run of one
// (org membership, an org's admin actions and grants, personal resources).
func endUserBound(ctx context.Context) bool {
	if bound, ok := boundEndUser(ctx); ok {
		logging.InfoContext(ctx, "[authz] an end-user session; denying a decision no end user may take", "end_user_id", bound)
		return true
	}
	return false
}

// boundOrg is the org ctx's credential is bound to, if any.
func boundOrg(ctx context.Context) (string, bool) {
	b, ok := ctx.Value(credentialOrgKey{}).(*credentialBinding)
	if !ok || b == nil {
		return "", false
	}
	return b.org, true
}

// CredentialOrg reports the organization confinement of this credential.
func CredentialOrg(ctx context.Context) (string, bool) { return boundOrg(ctx) }

// CredentialRefusal reports whether a decision on ctx refused its credential
// a resource of another org: the org the credential is bound to and the org
// it was refused. The call site answers such a refusal as it answers any
// (NotFound); the edge that installed the credential reads this to tell the
// caller why, and how to act in the other org (interceptors.AuthInterceptor).
func CredentialRefusal(ctx context.Context) (bound, refused string, ok bool) {
	b, isBound := ctx.Value(credentialOrgKey{}).(*credentialBinding)
	if !isBound || b == nil {
		return "", "", false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.org, b.refused, b.refused != ""
}

func recordCredentialRefusal(ctx context.Context, org string) {
	if b, ok := ctx.Value(credentialOrgKey{}).(*credentialBinding); ok && b != nil {
		b.mu.Lock()
		if b.refused == "" {
			b.refused = org
		}
		b.mu.Unlock()
	}
}

// CredentialKind is what kind of holder a request's credential has, as far as
// a shared read cares: a person, or software (an agent, a CLI login, a daemon,
// an OAuth client). The zero value is unknown, which is not a person.
type CredentialKind int

const (
	// CredentialKindUnknown is a context no edge classified: not a person.
	CredentialKindUnknown CredentialKind = iota
	// CredentialKindPerson is a credential only a person signed in to the
	// app holds (the class auth.RequirePerson admits).
	CredentialKindPerson
	// CredentialKindSoftware is any credential software can hold.
	CredentialKindSoftware
)

type credentialKindKey struct{}

// WithCredentialKind returns ctx acting through a credential of kind k. The
// edge that authenticates a request installs it (auth.WithCredential), next
// to WithCredentialOrg; this package cannot import auth (auth imports it).
// Only a person may read what another member shared (denyRead).
func WithCredentialKind(ctx context.Context, k CredentialKind) context.Context {
	return context.WithValue(ctx, credentialKindKey{}, k)
}

// personCredential reports whether ctx acts through a person's credential.
// Unset is not: a path that never classified its credential refuses viewers.
func personCredential(ctx context.Context) bool {
	k, _ := ctx.Value(credentialKindKey{}).(CredentialKind)
	return k == CredentialKindPerson
}

// chatRecord is either read of a chat: the activity view (core.Chat) or the
// bare row (core.ChatRow). Both carry the same ownership.
type chatRecord interface {
	*core.Chat | *core.ChatRow
}

// resource is what a decision reads from a row: whether there is one, who
// owns it, the org it belongs to ("" for none), and who besides the owner may
// read it.
type resource struct {
	present     bool
	ownerUserID string
	orgID       string
	// chatID is the chat's id, set only for a chat: the one kind that has
	// per-person grants (chat_members, grants.go).
	chatID string
	// projectID is the project whose named people (project_members,
	// grants.go) also read the row: a project's own id, or, for a chat that
	// follows its project, that project's while both are in one org. ""
	// otherwise. Only readDecision reads it, as it does visibility.
	projectID string
	// ownedProjectID is the project's id on a PROJECT resource alone, set
	// only by liveProjectResource: the one kind with owners besides
	// ownerUserID. A chat that follows a project carries projectID and never
	// this, so owning a project never makes anyone its chat's owner.
	ownedProjectID string
	// visibility is VisibilityOrg for a row its owner shared with its org.
	// Only denyRead reads it; deny (the write rule) and memberDeny never do.
	visibility core.Visibility
	// orgless marks a kind that does not belong to an org yet (machines,
	// trigger events): no org to bind a credential to, so owner only.
	orgless bool
	// endUserID is the Reliant Engine end user the row was started for
	// (chats.end_user_id), set only for a chat: runs are decided through
	// their chat. "" for every other row and kind. Only endUserRefuses reads
	// it.
	endUserID string
}

func orgOf(org *string) string {
	if org == nil {
		return ""
	}
	return *org
}

// ErrDenied is a denial with nothing more to say: no such resource, another
// owner's, or a credential bound to another org.
var ErrDenied = errors.New("authz: denied")

// ErrNotOrgMember is the denial of a resource's own owner who is no longer a
// live member of the resource's org: control-plane answered, and the answer
// is no. Only the owner can be told it, so it discloses nothing.
var ErrNotOrgMember = errors.New("authz: the owner is not a live member of the resource's organization")

// ErrMembershipUnavailable is a denial because membership could not be
// checked (an outage, or a path never wired with WithMembership). It fails
// closed like any denial, but it is not an answer: nothing permanent may be
// decided from it.
var ErrMembershipUnavailable = errors.New("authz: could not check organization membership")

// decide is the rule as a yes or no (deny is the rule).
func decide(ctx context.Context, userID string, r resource) bool {
	return deny(ctx, userID, r) == nil
}

// deny is the rule: the owner, and, for a resource in an org, only while
// they are a live member of it. A project's other owners pass it too
// (addedOwnerDeny). A caller with no id never owns anything, so an empty
// caller and an unowned row are not a match. nil allows; otherwise the denial
// is ErrDenied, ErrNotOrgMember or ErrMembershipUnavailable.
func deny(ctx context.Context, userID string, r resource) error {
	if !r.present || userID == "" || endUserRefuses(ctx, r) {
		return ErrDenied
	}
	if r.ownerUserID != userID {
		return addedOwnerDeny(ctx, userID, r)
	}
	if bound, ok := boundOrg(ctx); ok && !r.orgless && !credentialReaches(ctx, userID, bound, r.orgID) {
		return ErrDenied
	}
	if r.orgID == "" {
		return nil
	}
	m := membershipOf(ctx)
	if m == nil {
		logging.ErrorContext(ctx, "[authz] no membership on the context; denying an org resource (a path was never wired with authz.WithMembership)",
			"user_id", userID, "org_id", r.orgID)
		return ErrMembershipUnavailable
	}
	member, ok, err := m.IsMember(ctx, userID, r.orgID)
	if err != nil {
		logging.WarnContext(ctx, "[authz] could not check org membership; denying", "user_id", userID, "org_id", r.orgID, "error", err)
		return ErrMembershipUnavailable
	}
	if !ok || member {
		return nil
	}
	return ErrNotOrgMember
}

// addedOwnerDeny is deny for a caller who is not the row's user_id: nil only
// for a project of an org on which they hold the owner role, while a live
// member of that org, through no credential bound to another. Membership must
// have an answer: where the row's own user_id is kept without one (no orgs), a
// role admits no one. The role is asked first, so a caller who holds none is
// refused exactly as before roles existed, and membership is never asked about
// them. An owner who left the org is ErrNotOrgMember; a role or membership
// that cannot be read is ErrMembershipUnavailable.
func addedOwnerDeny(ctx context.Context, userID string, r resource) error {
	if r.ownedProjectID == "" || r.orgID == "" {
		return ErrDenied
	}
	role, err := projectRole(ctx, userID, r.ownedProjectID)
	if err != nil {
		return err
	}
	if role != core.ProjectRoleOwner {
		return ErrDenied
	}
	if bound, ok := boundOrg(ctx); ok && bound != r.orgID {
		logging.InfoContext(ctx, "[authz] a credential bound to another org; denying", "user_id", userID, "credential_org", bound, "org_id", r.orgID)
		recordCredentialRefusal(ctx, r.orgID)
		return ErrDenied
	}
	m := membershipOf(ctx)
	if m == nil {
		logging.ErrorContext(ctx, "[authz] no membership on the context; denying an org resource (a path was never wired with authz.WithMembership)",
			"user_id", userID, "org_id", r.orgID)
		return ErrMembershipUnavailable
	}
	member, ok, err := m.IsMember(ctx, userID, r.orgID)
	switch {
	case err != nil:
		logging.WarnContext(ctx, "[authz] could not check org membership; denying", "user_id", userID, "org_id", r.orgID, "error", err)
		return ErrMembershipUnavailable
	case !ok:
		return ErrDenied
	case !member:
		return ErrNotOrgMember
	}
	return nil
}

// credentialReaches reports whether a credential bound to org bound may act
// on a row of org (or, "", of none yet: its owner's default org). Fails
// closed: a default that cannot be read is a refusal.
func credentialReaches(ctx context.Context, userID, bound, org string) bool {
	if org == "" {
		defaults, ok := membershipOf(ctx).(defaultOrgs)
		if !ok {
			logging.ErrorContext(ctx, "[authz] a credential bound to an org, with no way to read the default org; denying a row with none",
				"user_id", userID, "credential_org", bound)
			return false
		}
		def, err := defaults.DefaultOrg(ctx, userID)
		if err != nil {
			logging.WarnContext(ctx, "[authz] could not read the default org; denying", "user_id", userID, "error", err)
			return false
		}
		if def == "" {
			return true // no orgs here: nothing to bind
		}
		org = def
	}
	if org != bound {
		logging.InfoContext(ctx, "[authz] a credential bound to another org; denying", "user_id", userID, "credential_org", bound, "org_id", org)
		recordCredentialRefusal(ctx, org)
		return false
	}
	return true
}

// denyRead is the read rule: deny (the owner, a live member of the row's org,
// through a credential of that org), or a reader who is not the owner: a live
// member of the row's org, holding a person credential (WithCredentialKind),
// through no credential bound to another org, on a read site that serves
// viewers (WithViewerReads), who either reads a row its owner shared with its
// org, holds a grant on the chat (chat_members, any level), or was named on
// the project (project_members: the project itself, or a chat that follows
// it). nil allows. A
// row that is not shared, read by someone holding no grant, answers exactly
// what deny answers, so sharing and grants change nothing for anyone else. A
// non-owner's refusal is ErrDenied, or ErrMembershipUnavailable when
// membership or a grant could not be asked (fail closed, logged like deny's);
// never ErrNotOrgMember, which only an owner may be told.
func denyRead(ctx context.Context, userID string, r resource) error {
	_, err := readDecision(ctx, userID, r, false)
	return err
}

// readDecision is denyRead with the level the caller reads at, when level is
// asked for: the owner's, a member's (their grant's level), or a viewer's. A
// shared chat's org-wide viewer reads whether or not their grant can be read,
// because the org-wide view never depended on one: a grant that cannot be
// read (an outage, no Grants wired) adds nothing, and is logged. Without
// level, a shared chat's read asks no grant at all. A project is asked first
// whether the caller owns it (addedOwnerDeny), shared or not.
func readDecision(ctx context.Context, userID string, r resource, level bool) (Access, error) {
	if !r.present || userID == "" || r.ownerUserID == userID {
		if err := deny(ctx, userID, r); err != nil {
			return AccessNone, err
		}
		return AccessOwner, nil
	}
	// An end-user session is never a viewer and never holds a grant: it
	// reads its own end user's rows as their owner's credential, or nothing.
	if r.orgID == "" || r.orgless || endUserBound(ctx) {
		return AccessNone, ErrDenied
	}
	// A project's other owners read it as its owner does, through any
	// credential and at any site, as they write it (deny). It is asked before
	// every viewer rule, a shared project's included, or an owner would read
	// their own project as a viewer.
	var unread error
	if r.ownedProjectID != "" {
		// Read once for both questions: do they own it, are they named on it.
		ctx = prefetchGrants(ctx, userID, []string{r.ownedProjectID})
		switch err := addedOwnerDeny(ctx, userID, r); {
		case err == nil:
			return AccessOwner, nil
		case errors.Is(err, ErrMembershipUnavailable):
			unread = err
		}
	}
	access, err := viewerDecision(ctx, userID, r, level)
	// A role that could not be read adds nothing to what a viewer reads, and
	// where a viewer's rule refuses, the refusal is not an answer.
	if unread != nil && errors.Is(err, ErrDenied) {
		return AccessNone, unread
	}
	return access, err
}

// viewerDecision is readDecision for a caller who does not own the row, of an
// org: a viewer's or a member's read, or a refusal.
func viewerDecision(ctx context.Context, userID string, r resource, level bool) (Access, error) {
	shared := r.visibility == core.VisibilityOrg
	if !shared && r.chatID == "" && r.projectID == "" {
		return AccessNone, ErrDenied
	}
	if !servesViewers(ctx) || !personCredential(ctx) {
		return AccessNone, ErrDenied
	}
	if bound, ok := boundOrg(ctx); ok && bound != r.orgID {
		logging.InfoContext(ctx, "[authz] a credential bound to another org; denying a shared read", "user_id", userID, "credential_org", bound, "org_id", r.orgID)
		// The edge tells the caller which org refused them. A project not
		// shared with its org is not one to tell of: whether they were
		// named on it is not asked yet.
		if shared || r.chatID != "" {
			recordCredentialRefusal(ctx, r.orgID)
		}
		return AccessNone, ErrDenied
	}
	var role core.ChatMemberRole
	if !shared {
		// A row not shared with the org reads only through a grant, asked
		// first: a caller who holds none is refused exactly as before grants
		// existed, and membership is never asked about them. The chat's own
		// grant carries its level; failing that, being named on the project
		// (the row's own, or the one a chat follows) reads as a viewer.
		var err error
		if role, err = chatGrant(ctx, userID, r); err != nil {
			return AccessNone, err
		}
		if role == "" {
			if err := namedOnProject(ctx, userID, r.projectID); err != nil {
				return AccessNone, err
			}
		}
	}
	if err := liveMember(ctx, userID, r.orgID, "a shared read"); err != nil {
		return AccessNone, err
	}
	if shared && level && r.chatID != "" {
		if got, err := chatGrant(ctx, userID, r); err == nil {
			role = got
		}
	}
	return accessFor(role), nil
}

// liveMember is nil when userID is a live member of orgID: the membership
// half of every decision about someone who is not the row's owner. It fails
// closed: no Membership on ctx (logged at ERROR: a path never wired) and an
// outage are ErrMembershipUnavailable; a non-member, and a deployment with no
// answer (no orgs, so no one but an owner), are ErrDenied. what names the
// decision in the log.
func liveMember(ctx context.Context, userID, orgID, what string) error {
	m := membershipOf(ctx)
	if m == nil {
		logging.ErrorContext(ctx, "[authz] no membership on the context; denying "+what+" (a path was never wired with authz.WithMembership)",
			"user_id", userID, "org_id", orgID)
		return ErrMembershipUnavailable
	}
	member, ok, err := m.IsMember(ctx, userID, orgID)
	if err != nil {
		logging.WarnContext(ctx, "[authz] could not check org membership; denying "+what, "user_id", userID, "org_id", orgID, "error", err)
		return ErrMembershipUnavailable
	}
	if !ok || !member {
		return ErrDenied
	}
	return nil
}

type viewerReadsKey struct{}

// WithViewerReads marks ctx as a read site that serves viewers: one that
// shapes what it returns for a viewer (ReadChatAccess: tool results elided, the
// owner's path, workspace, machine and composer choice left out) and changes
// nothing of the owner's state by being read. Only on such a context does
// CanReadChat / CanReadProject admit a viewer; every other read site keeps
// the owner rule, so a site nobody migrated cannot leak a shared row in the
// owner's shape. A site opts in deliberately, with the redaction and a viewer
// test beside it.
func WithViewerReads(ctx context.Context) context.Context {
	return context.WithValue(ctx, viewerReadsKey{}, true)
}

// servesViewers reports whether ctx's read site serves viewers.
func servesViewers(ctx context.Context) bool {
	v, _ := ctx.Value(viewerReadsKey{}).(bool)
	return v
}

// isViewer is denyRead allowing a caller who does not own the row. It goes by
// the decided access: a project's added owner is not its user_id and is no
// viewer of it.
func isViewer(ctx context.Context, userID string, r resource) bool {
	if !r.present || userID == "" || r.ownerUserID == userID {
		return false
	}
	access, err := readDecision(ctx, userID, r, false)
	return err == nil && access.Viewer()
}

// Access is how a caller reads a chat or project: as its owner, as a member
// holding a grant on a chat (manage, reply), or as a viewer (a view grant, or
// any live member of the org of a row its owner shared). A read site that
// serves viewers decides it ONCE (ReadChatAccess / ReadProjectAccess) and
// shapes its whole answer from that value. It never asks again: a second
// decision can differ from the first (a membership answer expiring, an
// outage, a revoke), and a viewer whose second answer came back "not a
// viewer" must not be handed the owner's shape.
type Access uint8

const (
	// AccessNone is no access; it is only ever returned with an error.
	AccessNone Access = iota
	// AccessOwner is the owner's read: the whole answer.
	AccessOwner
	// AccessViewer is a viewer's read: the read-only, redacted answer.
	AccessViewer
	// AccessReply is a reply member's read. Shaped as a viewer's
	// (Viewer); it says only that the caller holds reply on the chat.
	AccessReply
	// AccessManage is a manage member's read. Shaped as a viewer's
	// (Viewer); it says only that the caller holds manage on the chat.
	AccessManage
)

// Viewer reports whether an answer must be shaped for a viewer: every access
// but the owner's, so a zero value fails closed, and a member at any level
// reads what a viewer reads.
func (a Access) Viewer() bool { return a != AccessOwner }

// AtLeast reports whether a reads at least as much as b, in the order
// Owner > Manage > Reply > Viewer > None. The constants' own values are not
// in that order, so never compare them directly.
func (a Access) AtLeast(b Access) bool { return a.rank() >= b.rank() }

func (a Access) rank() int {
	switch a {
	case AccessOwner:
		return 4
	case AccessManage:
		return 3
	case AccessReply:
		return 2
	case AccessViewer:
		return 1
	}
	return 0
}

// Role is the grant level the access was read through: view for a viewer
// (a view grant, or none on a shared row), reply or manage for a member, and
// empty for the owner and no access.
func (a Access) Role() core.ChatMemberRole {
	switch a {
	case AccessViewer:
		return core.ChatMemberView
	case AccessReply:
		return core.ChatMemberReply
	case AccessManage:
		return core.ChatMemberManage
	}
	return ""
}

// accessFor is a non-owner's Access for the grant they read through ("" for
// none: an org-wide viewer).
func accessFor(role core.ChatMemberRole) Access {
	switch role {
	case core.ChatMemberManage:
		return AccessManage
	case core.ChatMemberReply:
		return AccessReply
	}
	return AccessViewer
}

// readAccess is the read rule's verdict as an Access: the owner (decided by
// the row, which no membership answer changes), a member, or a viewer.
func readAccess(ctx context.Context, userID string, r resource) (Access, error) {
	return readDecision(ctx, userID, r, true)
}

// ReadChatAccess is CanReadChat's decision with how the caller reads: the
// owner, or a viewer of a shared chat (only on a WithViewerReads context).
// An error is a refusal (ErrDenied, ErrNotOrgMember, ErrMembershipUnavailable).
// Shape the answer from the returned Access; never decide again.
func ReadChatAccess[C chatRecord](ctx context.Context, userID string, chat C) (Access, error) {
	return readAccess(ctx, userID, chatResource(chat))
}

// ReadProjectAccess is ReadChatAccess for a project.
func ReadProjectAccess(ctx context.Context, userID string, project *core.Project) (Access, error) {
	return readAccess(ctx, userID, projectResource(project))
}

// chatResource is the chat as every decision but CanStopOwnChat reads it. A
// chat of a project scheduled for deletion is absent, as the project is
// (project_delete.go). Its visibility is who reads it now (chatVisibility).
func chatResource[C chatRecord](chat C) resource {
	switch c := any(chat).(type) {
	case *core.Chat:
		if c != nil && !c.ProjectDeleted {
			return resource{present: true, ownerUserID: c.UserID, orgID: orgOf(c.OrgID), chatID: c.ID,
				visibility: chatVisibility(c.Visibility, c.OrgID, c.ProjectVisibility, c.ProjectOrgID),
				projectID:  followedProject(c.Visibility, c.ProjectID, c.OrgID, c.ProjectOrgID),
				endUserID:  orgOf(c.EndUserID)}
		}
	case *core.ChatRow:
		if c != nil && !c.ProjectDeleted {
			return resource{present: true, ownerUserID: c.UserID, orgID: orgOf(c.OrgID), chatID: c.ID,
				visibility: chatVisibility(c.Visibility, c.OrgID, c.ProjectVisibility, c.ProjectOrgID),
				projectID:  followedProject(c.Visibility, c.ProjectID, c.OrgID, c.ProjectOrgID),
				endUserID:  orgOf(c.EndUserID)}
		}
	}
	return resource{}
}

// chatVisibility is who a chat stored with visibility stored is read by: its
// org (VisibilityOrg) or no one but its owner. A chat that follows its project
// (VisibilityProject) is its org's only while that project is shared with the
// org and is in it. Everything else, a project whose facts were not read
// included, is private.
func chatVisibility(stored core.Visibility, org *string, project core.Visibility, projectOrg *string) core.Visibility {
	switch stored {
	case core.VisibilityOrg:
		return core.VisibilityOrg
	case core.VisibilityProject:
		if sharedInOrg(project, org, projectOrg) {
			return core.VisibilityOrg
		}
	}
	return core.VisibilityPrivate
}

// sharedInOrg reports whether a project is shared with the org a chat of it is
// in: shared, and the two orgs one.
func sharedInOrg(project core.Visibility, chatOrg, projectOrg *string) bool {
	return project == core.VisibilityOrg && sameOrg(chatOrg, projectOrg)
}

// sameOrg reports whether a chat and its project are in one org. A project
// whose facts were not read has none.
func sameOrg(chatOrg, projectOrg *string) bool {
	return orgOf(chatOrg) != "" && orgOf(chatOrg) == orgOf(projectOrg)
}

// followedProject is the project whose named people read a chat stored with
// visibility stored: its own, when the chat follows it (VisibilityProject) and
// both are in one org. "" for any other chat, so a name on a project never
// reaches a private chat in it.
func followedProject(stored core.Visibility, projectID string, chatOrg, projectOrg *string) string {
	if stored != core.VisibilityProject || !sameOrg(chatOrg, projectOrg) {
		return ""
	}
	return projectID
}

// CanReadChat reports whether userID may see chat and what hangs off it:
// its messages, runs, plans, tasks, questions and live stream: its owner, a
// member holding a grant on it at any level, or a viewer: anyone in its org
// once shared with it, and, for a chat that follows its project, a person
// named on that project (see denyRead). nil is false.
func CanReadChat[C chatRecord](ctx context.Context, userID string, chat C) bool {
	return denyRead(ctx, userID, chatResource(chat)) == nil
}

// SharedChatsFor is the chats of chats userID reads as a viewer: shared with
// an org they are a live member of, or with them, and not their own. The shared list's
// filter; its rows are always answered in the viewer's shape.
func SharedChatsFor[C chatRecord](ctx context.Context, userID string, chats []C) []C {
	return Visible(ctx, userID, chats, func(ctx context.Context, userID string, c C) bool {
		return isViewer(ctx, userID, chatResource(c))
	})
}

// ChatVisibility is who besides its owner may read chat, for display (the
// owner's share toggle): VisibilityOrg or VisibilityPrivate, never how it came
// to be. Deciding from it is this package's alone.
func ChatVisibility[C chatRecord](chat C) core.Visibility {
	return chatResource(chat).visibility
}

// ChatFollowsProject reports whether chat's access is "the same as its
// project" (VisibilityProject), whether or not the project is shared now. For
// display. nil is false.
func ChatFollowsProject[C chatRecord](chat C) bool {
	switch c := any(chat).(type) {
	case *core.Chat:
		return c != nil && c.Visibility == core.VisibilityProject
	case *core.ChatRow:
		return c != nil && c.Visibility == core.VisibilityProject
	}
	return false
}

// ChatProjectShared reports whether chat's project is shared with the chat's
// org. It is false while the project's facts were not read. nil is false. To
// say whether one reader reads the project, ask ChatReadsProject: a person
// named on it does, shared or not.
func ChatProjectShared[C chatRecord](chat C) bool {
	switch c := any(chat).(type) {
	case *core.Chat:
		return c != nil && !c.ProjectDeleted && sharedInOrg(c.ProjectVisibility, c.OrgID, c.ProjectOrgID)
	case *core.ChatRow:
		return c != nil && !c.ProjectDeleted && sharedInOrg(c.ProjectVisibility, c.OrgID, c.ProjectOrgID)
	}
	return false
}

// ChatReadsProject reports whether userID, who reads chat and is not its owner
// (a viewer, a member), reads its project too: it is shared with the chat's
// org, or they were named on it, decided as any read of that project is. An
// answer names the project only when this is true. It is false while the
// project's facts were not read, and when the grant cannot be read (logged),
// so the answer fails closed. nil is false.
func ChatReadsProject[C chatRecord](ctx context.Context, userID string, chat C) bool {
	if ChatProjectShared(chat) {
		return true
	}
	// The project as the chat's facts describe it. Who owns it is not among
	// them, so this asks about a grant alone.
	r := chatProjectResource(chat)
	return r.present && denyRead(ctx, userID, r) == nil
}

// chatProjectResource is chat's project as the chat's facts describe it, for a
// reader asking about a grant on it: absent when the project is deleted, was
// not read, or is another org's.
func chatProjectResource[C chatRecord](chat C) resource {
	switch c := any(chat).(type) {
	case *core.Chat:
		if c != nil && !c.ProjectDeleted && sameOrg(c.OrgID, c.ProjectOrgID) {
			return resource{present: true, orgID: orgOf(c.ProjectOrgID), projectID: c.ProjectID}
		}
	case *core.ChatRow:
		if c != nil && !c.ProjectDeleted && sameOrg(c.OrgID, c.ProjectOrgID) {
			return resource{present: true, orgID: orgOf(c.ProjectOrgID), projectID: c.ProjectID}
		}
	}
	return resource{}
}

// CanOwnChat reports whether userID is chat's owner, and may still act as
// one: a live member of its org, through a credential of that org. It is what
// every action on a chat asked before collaboration (send, branch, resume,
// approve, answer, place its work), and every such site still asks it
// (stopping the chat's work asks CanStopOwnChat): a site moves to
// CanReplyChat or CanManageChat only deliberately, with its test
// (control-plane docs/design/chat-collaboration.md §4.1). nil is false.
func CanOwnChat[C chatRecord](ctx context.Context, userID string, chat C) bool {
	return decide(ctx, userID, chatResource(chat))
}

// IsChatOwner reports whether userID is chat's owner by the row alone: which
// side of a collaboration a caller ALREADY authorized to act in chat is on —
// its owner, or a member whose message runs as the owner's (control-plane
// docs/design/chat-collaboration.md §5.1) — and whether a stored answer about
// a chat was given by its owner. It decides no access: ask CanOwnChat,
// CanReplyChat or CanManageChat for that. nil is false.
func IsChatOwner[C chatRecord](userID string, chat C) bool {
	r := chatResource(chat)
	return r.present && userID != "" && r.ownerUserID == userID
}

// CanStopOwnChat reports whether userID may stop chat's work: pause it,
// interrupt it, cancel one of its tool calls, or end its run. An owner can
// always stop their chat, so this asks the stored owner alone, not whether the
// chat's project is scheduled for deletion or the owner is still a member of
// its org. It is for stopping only: it shows nothing and resumes nothing, so
// reading a chat and resuming it keep CanOwnChat. The credential's
// own limits hold as everywhere: an end-user session reaches only its end
// user's chats, and a credential bound to an org only that org's. nil is false.
func CanStopOwnChat[C chatRecord](ctx context.Context, userID string, chat C) bool {
	r := storedChat(chat)
	if !r.present || userID == "" || r.ownerUserID != userID || endUserRefuses(ctx, r) {
		return false
	}
	bound, ok := boundOrg(ctx)
	return !ok || credentialReaches(ctx, userID, bound, r.orgID)
}

// storedChat is who the chat's row says it belongs to, whatever state its
// project is in. Only CanStopOwnChat reads a chat this way; every other
// decision reads chatResource.
func storedChat[C chatRecord](chat C) resource {
	switch c := any(chat).(type) {
	case *core.Chat:
		if c != nil {
			return resource{present: true, ownerUserID: c.UserID, orgID: orgOf(c.OrgID), endUserID: orgOf(c.EndUserID)}
		}
	case *core.ChatRow:
		if c != nil {
			return resource{present: true, ownerUserID: c.UserID, orgID: orgOf(c.OrgID), endUserID: orgOf(c.EndUserID)}
		}
	}
	return resource{}
}

// SameChatOwner reports whether two chats belong to one person: the same
// owner, and the same Engine end user if they have one. A branch does with the
// chat it was taken from, so it is what lets one chat read the history it
// inherits from the other. It holds while a chat's project is scheduled for
// deletion: who owns a chat does not change with it. nil is false.
func SameChatOwner[C chatRecord](a, b C) bool {
	aUser, aEndUser := chatOwner(a)
	bUser, bEndUser := chatOwner(b)
	return aUser != "" && aUser == bUser && aEndUser == bEndUser
}

// ChatEndUser is the Engine end user chat's runs act for, "" for none (and for
// a nil chat). It is what a run's chat says, not what a context is bound to
// (WithEndUser): the worker binds none.
func ChatEndUser[C chatRecord](chat C) string {
	_, endUser := chatOwner(chat)
	return endUser
}

func chatOwner[C chatRecord](chat C) (userID, endUserID string) {
	switch c := any(chat).(type) {
	case *core.Chat:
		if c != nil {
			return c.UserID, orgOf(c.EndUserID)
		}
	case *core.ChatRow:
		if c != nil {
			return c.UserID, orgOf(c.EndUserID)
		}
	}
	return "", ""
}

// CanReplyChat reports whether userID may act in chat as a reply member:
// its owner (CanOwnChat), or a member holding reply or manage on it who is a
// live member of its org, acting as a person through no credential bound to
// another org (memberDeny). The chat's visibility never changes the answer:
// an org-wide viewer never replies. nil is false.
func CanReplyChat[C chatRecord](ctx context.Context, userID string, chat C) bool {
	return memberDeny(ctx, userID, chatResource(chat), core.ChatMemberReply) == nil
}

// CanManageChat reports whether userID may manage chat: its owner
// (CanOwnChat), or a member holding manage on it, decided as CanReplyChat
// decides. nil is false.
func CanManageChat[C chatRecord](ctx context.Context, userID string, chat C) bool {
	return memberDeny(ctx, userID, chatResource(chat), core.ChatMemberManage) == nil
}

// projectResource is the project as every decision reads it. A project
// scheduled for deletion is absent (project_delete.go).
func projectResource(p *core.Project) resource {
	if p == nil || p.DeleteAfter != nil {
		return resource{}
	}
	return liveProjectResource(p)
}

// CanReadProject reports whether userID may see project: an owner, or a
// viewer: anyone in its org once shared with it, or a person named on it (see
// denyRead). A viewer sees the project card and its shared and following
// chats, never a private chat in it. nil is false.
func CanReadProject(ctx context.Context, userID string, project *core.Project) bool {
	return denyRead(ctx, userID, projectResource(project)) == nil
}

// SharedProjectsFor is SharedChatsFor for projects.
func SharedProjectsFor(ctx context.Context, userID string, projects []*core.Project) []*core.Project {
	return Visible(ctx, userID, projects, func(ctx context.Context, userID string, p *core.Project) bool {
		return isViewer(ctx, userID, projectResource(p))
	})
}

// ProjectVisibility is who besides its owner may read project, for display:
// its org or nobody. People named on it are not part of it.
func ProjectVisibility(project *core.Project) core.Visibility {
	return projectResource(project).visibility
}

// ReadsProjectByGrantOnly reports whether access, a read of project already
// decided (ReadProjectAccess), is one only being named on the project gives:
// not the owner's, and the project is not shared with its org. A site where a
// viewer of an org-shared project may do more than read it asks this, so that a
// named person stays a reader.
func ReadsProjectByGrantOnly(access Access, project *core.Project) bool {
	return access != AccessOwner && ProjectVisibility(project) != core.VisibilityOrg
}

// CanWriteProject reports whether userID may work in project: its worktrees,
// terminals, checkouts, chats and team memory. nil is false. To change the
// project itself, ask CanManageProject.
func CanWriteProject(ctx context.Context, userID string, project *core.Project) bool {
	return decide(ctx, userID, projectResource(project))
}

// WriteProjectDenial is why CanWriteProject is false: nil when it is true,
// else ErrDenied, ErrNotOrgMember or ErrMembershipUnavailable. A call site
// that must act on the difference (an unattended launch, which pauses a
// trigger whose creator left its org but must not on an outage) asks this.
func WriteProjectDenial(ctx context.Context, userID string, project *core.Project) error {
	return deny(ctx, userID, projectResource(project))
}

// CanManageProject reports whether userID may manage project: delete, move,
// share, file, tag or merge it, say which apps it holds and which of its
// repositories the pipeline works on. nil is false.
func CanManageProject(ctx context.Context, userID string, project *core.Project) bool {
	return ManageProjectDenial(ctx, userID, project) == nil
}

// ManageProjectDenial is why CanManageProject is false: nil when it is true,
// else as WriteProjectDenial answers.
func ManageProjectDenial(ctx context.Context, userID string, project *core.Project) error {
	return manageDeny(ctx, userID, projectResource(project))
}

// manageDeny is the rule for managing a row. It takes an owner, as working
// does today; a role that works in a project without managing it will differ
// here. Delete and share, which read the project their own way, ask it too.
func manageDeny(ctx context.Context, userID string, r resource) error {
	return deny(ctx, userID, r)
}

func machineResource(d *core.Daemon) resource {
	if d == nil {
		return resource{}
	}
	return resource{present: true, ownerUserID: d.UserID, orgless: true}
}

// CanReadMachine reports whether userID may see machine's registration.
// nil is false.
func CanReadMachine(ctx context.Context, userID string, machine *core.Daemon) bool {
	return decide(ctx, userID, machineResource(machine))
}

// CanWriteMachine reports whether userID may act on machine: run work or a
// terminal on it, browse its files, wake, rename or clean it. nil is false.
func CanWriteMachine(ctx context.Context, userID string, machine *core.Daemon) bool {
	return decide(ctx, userID, machineResource(machine))
}

// workflowResource is the saved workflow as every decision reads it. Its
// visibility is read only by the shared reads (ReadWorkflowAccess,
// SharedWorkflowDraftsFor) and WorkflowShareChange: CanReadWorkflow and
// CanWriteWorkflow decide with deny, which never reads it.
func workflowResource(w *core.WorkflowDraft) resource {
	if w == nil {
		return resource{}
	}
	return resource{present: true, ownerUserID: w.UserID, orgID: orgOf(w.OrgID), visibility: w.Visibility}
}

// CanReadWorkflow reports whether userID may see a saved workflow
// definition, or run it in a chat they may write: its owner alone, even once
// it is shared (a viewer reads a shared one only through ReadWorkflowAccess,
// never by slug, name or launch). nil is false.
func CanReadWorkflow(ctx context.Context, userID string, workflow *core.WorkflowDraft) bool {
	return decide(ctx, userID, workflowResource(workflow))
}

// ReadWorkflowAccess is ReadChatAccess for a saved workflow: the owner, or a
// viewer of one its owner shared with its org (only on a WithViewerReads
// context). A viewer reads its definition, read-only; it never runs it.
func ReadWorkflowAccess(ctx context.Context, userID string, workflow *core.WorkflowDraft) (Access, error) {
	return readAccess(ctx, userID, workflowResource(workflow))
}

// SharedWorkflowDraftsFor is SharedChatsFor for saved workflows.
func SharedWorkflowDraftsFor(ctx context.Context, userID string, workflows []*core.WorkflowDraft) []*core.WorkflowDraft {
	return Visible(ctx, userID, workflows, func(ctx context.Context, userID string, w *core.WorkflowDraft) bool {
		return isViewer(ctx, userID, workflowResource(w))
	})
}

// WorkflowVisibility is who besides its owner may read a saved workflow,
// for display.
func WorkflowVisibility(workflow *core.WorkflowDraft) core.Visibility {
	return workflowResource(workflow).visibility
}

// CanWriteWorkflow reports whether userID may change, rename, publish or
// delete a saved workflow definition. nil is false.
func CanWriteWorkflow(ctx context.Context, userID string, workflow *core.WorkflowDraft) bool {
	return decide(ctx, userID, workflowResource(workflow))
}

func triggerResource(t *core.Trigger) resource {
	if t == nil {
		return resource{}
	}
	return resource{present: true, ownerUserID: t.UserID, orgID: orgOf(t.OrgID)}
}

// CanReadTrigger reports whether userID may see trigger. nil is false.
func CanReadTrigger(ctx context.Context, userID string, trigger *core.Trigger) bool {
	return decide(ctx, userID, triggerResource(trigger))
}

// CanWriteTrigger reports whether userID may change, enable, fire, replay or
// delete trigger: anything that makes it launch runs. nil is false.
func CanWriteTrigger(ctx context.Context, userID string, trigger *core.Trigger) bool {
	return decide(ctx, userID, triggerResource(trigger))
}

// WriteTriggerDenial is why CanWriteTrigger is false: nil when it is true,
// else ErrDenied, ErrNotOrgMember or ErrMembershipUnavailable. A firing asks
// it for the trigger's own creator, whose identity its runs execute as.
func WriteTriggerDenial(ctx context.Context, userID string, trigger *core.Trigger) error {
	return deny(ctx, userID, triggerResource(trigger))
}

// CanReadTriggerEvent reports whether userID may see one firing of a trigger
// (or an ad hoc launch event). nil is false.
func CanReadTriggerEvent(ctx context.Context, userID string, event *core.TriggerEvent) bool {
	if event == nil {
		return decide(ctx, userID, resource{})
	}
	return decide(ctx, userID, resource{present: true, ownerUserID: event.UserID, orgless: true})
}

// Visible returns the rows of a list that can lets userID read, in order: a
// collection shows exactly what the single-resource read would. Membership
// is cached per org (orgs.CacheTTL), so a list costs one lookup per distinct
// org, not per row. rows is not modified.
func Visible[T any](ctx context.Context, userID string, rows []T, can func(context.Context, string, T) bool) []T {
	out := make([]T, 0, len(rows))
	for _, row := range rows {
		if can(ctx, userID, row) {
			out = append(out, row)
		}
	}
	return out
}

// CanReadOwn reports whether userID may still see a row of their own that
// belongs to org (nil: none): the org half of every decision, for a row a
// store read already scoped to its owner (a run log row, a user update),
// which carries the org of the resource it is about but not that resource.
func CanReadOwn(ctx context.Context, userID string, org *string) bool {
	return decide(ctx, userID, resource{present: true, ownerUserID: userID, orgID: orgOf(org)})
}

// OrgMemberDenial is why userID may not use something orgID owns outright,
// with no member as its owner: an org connection (control-plane
// docs/design/org-sharing.md §7.3). nil when they are a live member of orgID.
//
// It is stricter than the owner rule in one way: a Membership with no answer
// (IsMember's ok=false: a deployment without orgs) is a refusal, because an
// org-owned thing has no owner to fall back to. Otherwise it denies as deny
// does: ErrDenied for an empty id or a credential bound to another org,
// ErrNotOrgMember for a non-member, ErrMembershipUnavailable for an outage or
// a context with no Membership (logged at ERROR: a path never wired).
func OrgMemberDenial(ctx context.Context, userID, orgID string) error {
	if endUserBound(ctx) {
		return ErrDenied
	}
	return OrgMembershipDenial(ctx, userID, orgID)
}

// OrgMembershipDenial checks live app membership for entitlement admission,
// not permission to act on an org resource. It preserves credential confinement.
func OrgMembershipDenial(ctx context.Context, userID, orgID string) error {
	if userID == "" || orgID == "" {
		return ErrDenied
	}
	if bound, ok := boundOrg(ctx); ok && bound != orgID {
		logging.InfoContext(ctx, "[authz] a credential bound to another org; denying an org resource", "user_id", userID, "credential_org", bound, "org_id", orgID)
		recordCredentialRefusal(ctx, orgID)
		return ErrDenied
	}
	m := membershipOf(ctx)
	if m == nil {
		logging.ErrorContext(ctx, "[authz] no membership on the context; denying an org resource (a path was never wired with authz.WithMembership)",
			"user_id", userID, "org_id", orgID)
		return ErrMembershipUnavailable
	}
	member, ok, err := m.IsMember(ctx, userID, orgID)
	if err != nil {
		logging.WarnContext(ctx, "[authz] could not check org membership; denying", "user_id", userID, "org_id", orgID, "error", err)
		return ErrMembershipUnavailable
	}
	if !ok || !member {
		return ErrNotOrgMember
	}
	return nil
}

// CanAccessPersonal reports whether userID owns a personal resource whose
// owner is ownerUserID. Personal resources are never shared, so there is no
// read/write split and no org: only the owner. An empty caller owns nothing,
// and an end-user session (WithEndUser) owns no personal resource: they are
// the app's, never one end user's.
//
// The caller checks presence (a nil row) itself, since these rows have no
// common type.
func CanAccessPersonal(ctx context.Context, userID, ownerUserID string) bool {
	return userID != "" && ownerUserID == userID && !endUserBound(ctx)
}

// orgRoles is a Membership that also names a member's role in an org, asked
// of control-plane now rather than from a cache. *orgs.Resolver is one. role
// is "owner", "admin" or "member" for a live member and "" otherwise; ok is
// false when the role is unknown (no orgs, or a control plane that predates
// the role), and err is an outage.
type orgRoles interface {
	RoleFresh(ctx context.Context, userID, orgID string) (role string, ok bool, err error)
}

// ErrNotOrgAdmin is the denial of an admin-only action to a caller who is not
// an owner or admin of the org: a member, a non-member, or a caller whose role
// control-plane could not name (an older control plane answers no role, and
// an unknown role is never guessed upward).
var ErrNotOrgAdmin = errors.New("authz: not an owner or admin of the organization")

// RequireOrgAdmin decides an action only an org's administrators may take
// (clearing a member's share, creating an org connection, adopting a departed
// member's automation; control-plane docs/design/org-sharing.md §3.4): nil when
// userID is an owner or admin of orgID right now.
//
// The role is asked fresh (RoleFresh), never from the membership cache, so a
// just-demoted admin cannot act on a stale answer. Only a person may
// administer (ErrPersonRequired for any other credential, WithCredentialKind).
// It fails closed: a credential bound to another org is ErrDenied, a context with no Membership
// or one that cannot name roles and an outage are ErrMembershipUnavailable,
// and anything but owner or admin (unknown included) is ErrNotOrgAdmin.
func RequireOrgAdmin(ctx context.Context, userID, orgID string) error {
	if userID == "" || orgID == "" || endUserBound(ctx) {
		return ErrDenied
	}
	// Administering an org is a person's act (org-sharing.md §3.4): an
	// agent's shell holds its admin's CLI login, and must not wield it.
	if !personCredential(ctx) {
		return ErrPersonRequired
	}
	return RequireOrgAdminRole(ctx, userID, orgID)
}

// RequireOrgAdminRole is RequireOrgAdmin without its person check: nil when
// userID is an owner or admin of orgID right now, asked fresh, whatever
// credential the request came with. It is for the few admin actions whose
// caller decides for itself which credentials may administer (the pipeline's
// enrolment admits a personal access token, internal/handlers/pipeline);
// every other admin action is RequireOrgAdmin's. It fails closed as
// RequireOrgAdmin does.
func RequireOrgAdminRole(ctx context.Context, userID, orgID string) error {
	if userID == "" || orgID == "" || endUserBound(ctx) {
		return ErrDenied
	}
	if bound, ok := boundOrg(ctx); ok && bound != orgID {
		logging.InfoContext(ctx, "[authz] a credential bound to another org; denying an admin action", "user_id", userID, "credential_org", bound, "org_id", orgID)
		recordCredentialRefusal(ctx, orgID)
		return ErrDenied
	}
	m := membershipOf(ctx)
	if m == nil {
		logging.ErrorContext(ctx, "[authz] no membership on the context; denying an admin action (a path was never wired with authz.WithMembership)",
			"user_id", userID, "org_id", orgID)
		return ErrMembershipUnavailable
	}
	roles, ok := m.(orgRoles)
	if !ok {
		logging.ErrorContext(ctx, "[authz] the membership on the context cannot name roles; denying an admin action",
			"user_id", userID, "org_id", orgID)
		return ErrMembershipUnavailable
	}
	role, known, err := roles.RoleFresh(ctx, userID, orgID)
	if err != nil {
		logging.WarnContext(ctx, "[authz] could not read the org role; denying an admin action", "user_id", userID, "org_id", orgID, "error", err)
		return ErrMembershipUnavailable
	}
	if known && (role == "owner" || role == "admin") {
		return nil
	}
	if !known {
		logging.InfoContext(ctx, "[authz] the org role is unknown (an older control plane?); denying an admin action", "user_id", userID, "org_id", orgID)
	}
	return ErrNotOrgAdmin
}

// orgMemberSince is a Membership that also says when a member's CURRENT
// membership of an org began (a rejoin's time). *orgs.Resolver is one. ok is
// false when there is no such time to give (a non-member, no orgs, a control
// plane that predates the field); err is an outage.
type orgMemberSince interface {
	MemberSince(ctx context.Context, userID, orgID string) (since time.Time, ok bool, err error)
}

// MemberSince is when userID's CURRENT membership of orgID began: a person
// who left and rejoined has the rejoin's time. It is how a decision made
// during one membership is bound to it, so a rejoin cannot revive it. known
// is false when no time can be given (a non-member, a context whose
// Membership cannot say, an older control plane); err is
// ErrMembershipUnavailable on an outage or a context with no Membership.
func MemberSince(ctx context.Context, userID, orgID string) (since time.Time, known bool, err error) {
	if userID == "" || orgID == "" {
		return time.Time{}, false, nil
	}
	m := membershipOf(ctx)
	if m == nil {
		return time.Time{}, false, ErrMembershipUnavailable
	}
	src, ok := m.(orgMemberSince)
	if !ok {
		return time.Time{}, false, nil
	}
	since, known, err = src.MemberSince(ctx, userID, orgID)
	if err != nil {
		logging.WarnContext(ctx, "[authz] could not read when the org membership began", "user_id", userID, "org_id", orgID, "error", err)
		return time.Time{}, false, ErrMembershipUnavailable
	}
	return since, known, nil
}

// orgDepartedAt is a Membership that also says when a non-member last left an
// org. *orgs.Resolver is one. ok is false when there is no such time to give
// (a member, someone who never left, no orgs, a control plane that predates
// the field); err is an outage.
type orgDepartedAt interface {
	DepartedAt(ctx context.Context, userID, orgID string) (at time.Time, ok bool, err error)
}

// DepartedAt is when userID's MOST RECENT departure from orgID began: a
// person who left, rejoined and left again has the second departure's time.
// It is how a decision made while a person was away is bound to that absence,
// so a return in between cannot be missed once they are gone again. known is
// false when no time can be given (a member, someone who never left, a
// context whose Membership cannot say, an older control plane); err is
// ErrMembershipUnavailable on an outage or a context with no Membership.
func DepartedAt(ctx context.Context, userID, orgID string) (at time.Time, known bool, err error) {
	if userID == "" || orgID == "" {
		return time.Time{}, false, nil
	}
	m := membershipOf(ctx)
	if m == nil {
		return time.Time{}, false, ErrMembershipUnavailable
	}
	src, ok := m.(orgDepartedAt)
	if !ok {
		return time.Time{}, false, nil
	}
	at, known, err = src.DepartedAt(ctx, userID, orgID)
	if err != nil {
		logging.WarnContext(ctx, "[authz] could not read when the org departure began", "user_id", userID, "org_id", orgID, "error", err)
		return time.Time{}, false, ErrMembershipUnavailable
	}
	return at, known, nil
}

// orgScopes is a Membership that also names the org-administration scopes a
// member is granted org-wide, asked of control-plane now rather than from a
// cache. *orgs.Resolver is one. member is false for a non-member and when the
// deployment has no orgs; err is an outage.
type orgScopes interface {
	ScopesFresh(ctx context.Context, userID, orgID string) (scopes []string, member bool, err error)
}

// ErrNotOrgMemberRead is the denial of an org read to a caller who is not a
// live member of the org (another org's admin included).
var ErrNotOrgMemberRead = errors.New("authz: not a member of the organization")

// ErrMissingOrgScope is the denial of an org read to a member who does not
// hold the org-administration scope it needs (billing:read, ...).
var ErrMissingOrgScope = errors.New("authz: the member does not hold the organization grant this needs")

// RequireOrgScope decides a read an org gates on an explicit grant
// (billing:read for the org's usage, control-plane
// docs/design/org-provider-accounts.md §5): nil when userID is a live member
// of orgID holding scope there right now.
//
// The grant is asked fresh (ScopesFresh), never from the membership cache,
// so a revoked grant stops the next read. It fails closed: a credential bound
// to another org is ErrDenied, a non-member ErrNotOrgMemberRead, a member without
// the grant (or of a control plane that cannot name grants) ErrMissingOrgScope,
// and a context with no Membership, or one that cannot name scopes, and an
// outage are ErrMembershipUnavailable. Which credentials may ask at all is the
// caller's to decide (this package cannot see a machine token's own scopes).
func RequireOrgScope(ctx context.Context, userID, orgID, scope string) error {
	if userID == "" || orgID == "" || scope == "" || endUserBound(ctx) {
		return ErrDenied
	}
	if bound, ok := boundOrg(ctx); ok && bound != orgID {
		logging.InfoContext(ctx, "[authz] a credential bound to another org; denying an org read", "user_id", userID, "credential_org", bound, "org_id", orgID)
		recordCredentialRefusal(ctx, orgID)
		return ErrDenied
	}
	m := membershipOf(ctx)
	if m == nil {
		logging.ErrorContext(ctx, "[authz] no membership on the context; denying an org read (a path was never wired with authz.WithMembership)",
			"user_id", userID, "org_id", orgID)
		return ErrMembershipUnavailable
	}
	sc, ok := m.(orgScopes)
	if !ok {
		logging.ErrorContext(ctx, "[authz] the membership on the context cannot name grants; denying an org read",
			"user_id", userID, "org_id", orgID)
		return ErrMembershipUnavailable
	}
	held, member, err := sc.ScopesFresh(ctx, userID, orgID)
	if err != nil {
		logging.WarnContext(ctx, "[authz] could not read the org grants; denying an org read", "user_id", userID, "org_id", orgID, "error", err)
		return ErrMembershipUnavailable
	}
	if !member {
		return ErrNotOrgMemberRead
	}
	for _, s := range held {
		if s == scope {
			return nil
		}
	}
	return ErrMissingOrgScope
}

// Refusals of a visibility change (ChatShareChange, ProjectShareChange,
// WorkflowShareChange)
// beyond ErrDenied (the call site's NotFound), ErrNotOrgAdmin and
// ErrMembershipUnavailable.
var (
	// ErrPersonRequired: sharing, and every admin action (RequireOrgAdmin),
	// are a person's acts, never an agent's (the credential is software's).
	ErrPersonRequired = errors.New("authz: only a person signed in to the app may do this")
	// ErrShareNeedsOrg: a resource that belongs to no organization has no
	// one to be shared with.
	ErrShareNeedsOrg = errors.New("authz: the resource belongs to no organization")
	// ErrOnlyOwnerShares: a viewer (an admin included) asked to share what
	// is not theirs. Disclosure is the owner's act alone.
	ErrOnlyOwnerShares = errors.New("authz: only the owner can share it")
	// ErrInvalidVisibility: a visibility this build does not know.
	ErrInvalidVisibility = errors.New("authz: unknown visibility")
)

// ChatShareChange decides userID setting chat's visibility to to
// (control-plane docs/design/org-sharing.md §2): the change to apply, with its
// action, or why it is refused.
//
//   - The owner (CanOwnChat; for a project, any owner) may make it private
//     with any credential, and may share it only as a person and only when it
//     belongs to an org.
//   - Anyone who may not read it is ErrDenied (NotFound: it does not exist for
//     them).
//   - A viewer may never share it (ErrOnlyOwnerShares); a viewer who is an
//     admin or owner of its org, asked fresh and acting as a person, may make
//     it private (ShareActionAdminUnshare). Any other viewer is ErrNotOrgAdmin.
//
// The returned change carries the row's owner and org, so applying it after
// either moved writes nothing (store.ApplyShareChange). Whether it changes
// anything (already shared, already private) is the store's to say.
func ChatShareChange[C chatRecord](ctx context.Context, userID string, chat C, id string, to core.Visibility) (core.ShareChange, error) {
	return shareChange(ctx, userID, chatResource(chat), core.ShareKindChat, id, to)
}

// ProjectShareChange is ChatShareChange for a project.
func ProjectShareChange(ctx context.Context, userID string, project *core.Project, to core.Visibility) (core.ShareChange, error) {
	id := ""
	if project != nil {
		id = project.ID
	}
	return shareChange(ctx, userID, projectResource(project), core.ShareKindProject, id, to)
}

// WorkflowShareChange is ChatShareChange for a saved workflow
// (org-sharing.md §8.5).
func WorkflowShareChange(ctx context.Context, userID string, workflow *core.WorkflowDraft, to core.Visibility) (core.ShareChange, error) {
	id := ""
	if workflow != nil {
		id = workflow.ID
	}
	return shareChange(ctx, userID, workflowResource(workflow), core.ShareKindWorkflow, id, to)
}

func shareChange(ctx context.Context, userID string, r resource, kind core.ShareKind, id string, to core.Visibility) (core.ShareChange, error) {
	if !to.Valid() {
		return core.ShareChange{}, ErrInvalidVisibility
	}
	if endUserBound(ctx) {
		// Who reads a row is never an end user's to change.
		return core.ShareChange{}, ErrPersonRequired
	}
	c := core.ShareChange{Kind: kind, ResourceID: id, OrgID: r.orgID, OwnerUserID: r.ownerUserID, ActorUserID: userID}
	err := manageDeny(ctx, userID, r)
	if err == nil {
		if to == core.VisibilityPrivate {
			c.Action = core.ShareActionUnshare
			return c, nil
		}
		if !personCredential(ctx) {
			return core.ShareChange{}, ErrPersonRequired
		}
		if r.orgID == "" {
			return core.ShareChange{}, ErrShareNeedsOrg
		}
		c.Action = core.ShareActionShare
		return c, nil
	}
	if r.ownedProjectID != "" && r.ownerUserID != userID && errors.Is(err, ErrMembershipUnavailable) {
		// Whether the caller owns the project could not be read: they are not
		// told that only an owner may.
		return core.ShareChange{}, ErrMembershipUnavailable
	}
	if r.ownerUserID == userID || !isViewer(ctx, userID, r) {
		// The owner who may not write it (removed from its org) and every
		// non-reader get what they would get for any other change.
		return core.ShareChange{}, ErrDenied
	}
	if to == core.VisibilityOrg {
		return core.ShareChange{}, ErrOnlyOwnerShares
	}
	if !personCredential(ctx) {
		return core.ShareChange{}, ErrPersonRequired
	}
	if err := RequireOrgAdmin(ctx, userID, r.orgID); err != nil {
		return core.ShareChange{}, err
	}
	c.Action = core.ShareActionAdminUnshare
	return c, nil
}
