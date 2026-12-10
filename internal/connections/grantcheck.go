// Copyright (c) 2025 Reliant Labs

package connections

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
)

// The grant check of a grants-mode connection (access_mode 'grants'): it is
// used only by a principal an administrator granted it to. The principal comes
// from the run's own record, never from the caller: the root workflow's source
// as the worker recorded it when the run started (workflow_source_json), the
// closure digest recorded with it, and the call's own facts (attended or not,
// acting as a person or not).
//
//	root source "user"     -> that account workflow (its draft id) at its digest
//	root source "project"  -> that project file (project id, path) at its digest
//	root source "builtin"  -> the attended agent, and only for a person's own
//	                          chat turn; never a workflow grant
//
// The check runs after the ownership rule (mayUse) and before any secret is
// read. A source kind, a draft id or a path is part of the principal, so a
// project file named like a granted account workflow (or the reverse) matches
// nothing.

// GrantMatcher finds the live grant of a connection for exactly one
// principal. store.ConnectionGrantExtStore satisfies it.
type GrantMatcher interface {
	MatchGrant(ctx context.Context, connectionID string, p core.GrantPrincipal) (*core.ConnectionGrant, error)
}

// DraftReader reads an account workflow by its owner and slug.
// store.WorkflowDraftExtStore satisfies it.
type DraftReader interface {
	FindWorkflowDraftBySlug(ctx context.Context, userID, slug string) (*core.WorkflowDraft, error)
}

// AttendanceJudge says whether nobody is behind a chat's calls: the server's
// one rule for it (a stored trigger's run, or an agent.start_run lineage that
// ends in one, stays unattended until a person-credential turn is recorded in
// the chat; a verdict that cannot be reached is unattended too).
// handlers.Attendance satisfies it.
type AttendanceJudge interface {
	ChatUnattended(ctx context.Context, chat *core.Chat) bool
}

// GrantRequestFiler records that a run was refused a grants-mode connection,
// so an administrator can grant the workflow version it ran as. It is
// idempotent for one (connection, principal, digest) and never waits on an
// answer. A nil filer, or one that fails, changes nothing for the caller: the
// use is refused either way.
type GrantRequestFiler interface {
	File(ctx context.Context, connectionID string, principal core.GrantPrincipal, runID, chatID string) error
}

// fileTimeout bounds the filing of a request, which runs on a refused use's
// path.
const fileTimeout = 10 * time.Second

// maxRunDepth bounds the walk from a run to its root.
const maxRunDepth = 64

// recordedRunSource is the part of the run's recorded source (db.RunWorkflowSource)
// a grant reads. A test pins its field names to that type.
type recordedRunSource struct {
	Root struct {
		Ref           string `json:"ref"`
		Source        string `json:"source"`
		Path          string `json:"path"`
		ClosureDigest string `json:"closure_digest"`
		ClosureReason string `json:"closure_reason"`
		ProjectID     string `json:"project_id"`
		DraftID       string `json:"draft_id"`
	} `json:"root"`
}

// useGate carries what the grant check needs of one use: the call, and the
// attribution of its audit rows. The principal is worked out once per gate.
type useGate struct {
	call CallSite
	ev   core.ConnectionEvent

	done bool
	pr   *principalInfo
	err  error
}

func (g *useGate) principal(ctx context.Context, r *Resolver, a actor) (*principalInfo, error) {
	if !g.done {
		g.pr, g.err = r.principalOf(ctx, a, g.call)
		g.done = true
	}
	return g.pr, g.err
}

// principalInfo is who a use is, for a grant check.
type principalInfo struct {
	principal core.GrantPrincipal
	// display names the workflow in a refusal's message.
	display string
	// reason, when set, is why no principal can be formed: the use is
	// refused with it; detail is the recorded cause of a missing digest.
	reason string
	detail string
	// attended: the principal is the attended agent; attendedOK: this call
	// may be one (a person's own turn of a built-in workflow).
	attended   bool
	attendedOK bool
	// fileable: the principal is a complete workflow principal an access
	// request can be filed for.
	fileable bool
	// runID and chatID name the call's own run row, for the request.
	runID, chatID string
}

func missing(err error) bool {
	return err != nil && (svcerr.IsNotFound(err) || errors.Is(err, sql.ErrNoRows) ||
		errors.Is(err, core.ErrChatNotFound) || errors.Is(err, core.ErrConnectionNotFound))
}

func grantsUnavailable(err error) error {
	return &Error{Code: CodeUnavailable, Message: "could not check whether the connection is granted; try again", Err: err}
}

// runRowOf is the workflow row a run id names: the id itself, else the
// workflow of the thread it names. A thread that names no workflow has no
// recorded source to judge, and nothing else stands in for it (not the chat's
// root run). nil with no error is a run with no row.
func (r *Resolver) runRowOf(ctx context.Context, runID string) (*core.Workflow, error) {
	run, err := r.runs.LoadWorkflow(ctx, runID)
	if err == nil && run != nil {
		return run, nil
	}
	if err != nil && !missing(err) {
		return nil, err
	}
	thread, err := r.owners.GetThread(ctx, runID)
	if err != nil {
		if missing(err) {
			return nil, nil
		}
		return nil, err
	}
	if thread == nil || thread.WorkflowID == nil || *thread.WorkflowID == "" {
		return nil, nil
	}
	run, err = r.runs.LoadWorkflow(ctx, *thread.WorkflowID)
	if err != nil {
		if missing(err) {
			return nil, nil
		}
		return nil, err
	}
	return run, nil
}

// rootOf follows a run up to the root of its tree, whose load recorded the
// run's source.
func (r *Resolver) rootOf(ctx context.Context, run *core.Workflow) (*core.Workflow, error) {
	cur := run
	for i := 0; cur.ParentID != nil && *cur.ParentID != ""; i++ {
		if i >= maxRunDepth {
			return nil, nil
		}
		parent, err := r.runs.LoadWorkflow(ctx, *cur.ParentID)
		if err != nil {
			if missing(err) {
				return nil, nil
			}
			return nil, err
		}
		if parent == nil {
			return nil, nil
		}
		cur = parent
	}
	return cur, nil
}

func refused(reason string) *principalInfo { return &principalInfo{reason: reason} }

// principalOf works out who a use is from the run's record. An error is a
// failure to READ (the use is unavailable, never allowed); a principalInfo
// with a reason is a run that has no principal a grant could name.
func (r *Resolver) principalOf(ctx context.Context, a actor, call CallSite) (*principalInfo, error) {
	if r.runs == nil || r.owners == nil {
		return refused(core.ConnectionReasonNoRunSource), nil
	}
	run, err := r.runRowOf(ctx, call.RunID)
	if err != nil {
		return nil, grantsUnavailable(err)
	}
	if run == nil {
		return refused(core.ConnectionReasonNoRunSource), nil
	}
	root, err := r.rootOf(ctx, run)
	if err != nil {
		return nil, grantsUnavailable(err)
	}
	if root == nil {
		return refused(core.ConnectionReasonNoRunSource), nil
	}
	raw, err := r.runs.GetWorkflowSourceJSON(ctx, root.ID)
	if err != nil {
		if missing(err) {
			return refused(core.ConnectionReasonNoRunSource), nil
		}
		return nil, grantsUnavailable(err)
	}
	if raw == nil || *raw == "" {
		return refused(core.ConnectionReasonNoRunSource), nil
	}
	var src recordedRunSource
	if err := json.Unmarshal([]byte(*raw), &src); err != nil {
		return refused(core.ConnectionReasonNoRunSource), nil
	}

	info := &principalInfo{runID: run.ID, chatID: run.ChatID, display: displayOf(src.Root.Ref, src.Root.Path)}
	switch src.Root.Source {
	case string(workflowref.SourceBuiltin):
		// A plain chat. A non-builtin root never gets here, so it can never
		// match the attended agent.
		info.principal = core.GrantPrincipal{Kind: core.GrantPrincipalAttendedAgent}
		info.attended = true
		if !call.Automation && call.ActingPerson {
			ok, err := r.attendedChat(ctx, run.ChatID)
			if err != nil {
				return nil, grantsUnavailable(err)
			}
			info.attendedOK = ok
		}
		return info, nil
	case string(workflowref.SourceUser):
		if src.Root.ClosureDigest == "" {
			return noDigest(src.Root.ClosureReason), nil
		}
		draftID := src.Root.DraftID
		if draftID == "" {
			// A record that predates the pinned id: the owner's workflow of
			// that slug, now.
			var err error
			draftID, err = r.accountWorkflowID(ctx, a.userID, src.Root.Ref)
			if err != nil {
				return nil, grantsUnavailable(err)
			}
		}
		info.principal = core.GrantPrincipal{
			Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceAccount,
			WorkflowID: draftID, Digest: src.Root.ClosureDigest,
		}
		info.fileable = draftID != ""
		return info, nil
	case string(workflowref.SourceProject):
		if src.Root.ClosureDigest == "" {
			return noDigest(src.Root.ClosureReason), nil
		}
		projectID := src.Root.ProjectID
		if projectID == "" {
			// A record that predates the pinned project: the root's chat.
			chat, err := r.owners.GetChat(ctx, root.ChatID)
			if err != nil {
				if missing(err) {
					return refused(core.ConnectionReasonNoRunSource), nil
				}
				return nil, grantsUnavailable(err)
			}
			if chat == nil {
				return refused(core.ConnectionReasonNoRunSource), nil
			}
			projectID = chat.ProjectID
		}
		if projectID == "" {
			return refused(core.ConnectionReasonNoRunSource), nil
		}
		info.principal = core.GrantPrincipal{
			Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceProject,
			ProjectID: projectID, Path: src.Root.Path, Digest: src.Root.ClosureDigest,
		}
		info.fileable = info.principal.Validate() == nil
		return info, nil
	}
	return refused(core.ConnectionReasonNoRunSource), nil
}

// attendedChat reports whether a person is behind the calls of the chat, by
// the server's rule (AttendanceJudge). With no judge, or a chat that cannot be
// read as one, it is not.
func (r *Resolver) attendedChat(ctx context.Context, chatID string) (bool, error) {
	if r.attendance == nil || chatID == "" {
		return false, nil
	}
	chat, err := r.owners.GetChat(ctx, chatID)
	if err != nil {
		if missing(err) {
			return false, nil
		}
		return false, err
	}
	if chat == nil {
		return false, nil
	}
	return !r.attendance.ChatUnattended(ctx, chat), nil
}

// noDigest is the principal of a run whose workflow has no closure digest. A
// sub-workflow chosen at run time says so; any other cause is named by what
// the run recorded.
func noDigest(recorded string) *principalInfo {
	if recorded == closureReasonDynamicRef {
		return refused(core.ConnectionReasonDynamicRef)
	}
	p := refused(core.ConnectionReasonNoDigest)
	p.detail = recorded
	return p
}

// closureReasonDynamicRef is closuredigest.ReasonDynamicRef.
const closureReasonDynamicRef = "dynamic_ref"

// accountWorkflowID is the draft id the root ref names among the owner's
// account workflows. A run records the ref it started with (a slug or a name),
// and a grant binds the draft id: (user, slug) is unique, so the answer is one
// draft or none, and none (the workflow was deleted or renamed since) matches
// no grant. A ref that does not name an account workflow at all (a repo
// qualified name) is none as well.
func (r *Resolver) accountWorkflowID(ctx context.Context, userID, ref string) (string, error) {
	if r.drafts == nil || userID == "" {
		return "", nil
	}
	parsed, err := workflowref.Parse(ref)
	if err != nil || parsed.Kind == workflowref.Builtin {
		return "", nil
	}
	slug := workflowref.QualifiedSlug(parsed.Name)
	if slug == "" {
		return "", nil
	}
	if _, _, qualified := workflowref.SplitQualifiedSlug(slug); qualified {
		return "", nil
	}
	draft, err := r.drafts.FindWorkflowDraftBySlug(ctx, userID, slug)
	if err != nil {
		if missing(err) {
			return "", nil
		}
		return "", err
	}
	if draft == nil || draft.UserID != userID {
		return "", nil
	}
	return draft.ID, nil
}

// displayOf names a root workflow in a refusal: its project file, else its
// ref, cut and stripped of control characters (it is a definition's text).
func displayOf(ref, path string) string {
	s := path
	if s == "" {
		s = ref
	}
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80]) + "..."
	}
	return s
}

// grantFor is the grant check of a grants-mode connection for one use. It
// returns the grant that allows it and the principal it matched, or the
// refusal. quiet applies the same rule and writes nothing: no denied row and
// no access request.
func (r *Resolver) grantFor(ctx context.Context, a actor, conn *core.Connection, g *useGate, quiet bool) (*core.ConnectionGrant, *core.GrantPrincipal, error) {
	if g == nil || g.call.RunID == "" {
		// No run to be a principal: a picker, a poll, an enable-time check.
		// A use (not a read-only question) leaves its denied row, attributed
		// to whoever asked.
		if !quiet && g != nil {
			ev := g.ev
			ev.UserID = a.userID
			auditDenied(ctx, r.store, conn.ID, ev, "", core.ConnectionReasonNotGranted)
		}
		return nil, nil, notGrantedNoRun(conn)
	}
	pr, err := g.principal(ctx, r, a)
	if err != nil {
		return nil, nil, err
	}
	deny := func(reason string, p *core.GrantPrincipal, err error) (*core.ConnectionGrant, *core.GrantPrincipal, error) {
		if !quiet {
			ev := g.ev
			ev.UserID, ev.Principal = a.userID, p
			auditDenied(ctx, r.store, conn.ID, ev, "", reason)
		}
		return nil, nil, err
	}
	if pr.reason != "" {
		return deny(pr.reason, nil, refusalFor(conn, pr, pr.reason, false))
	}
	principal := pr.principal
	if pr.attended && !pr.attendedOK {
		return deny(core.ConnectionReasonNotGranted, &principal, refusalFor(conn, pr, core.ConnectionReasonNotGranted, false))
	}
	var grant *core.ConnectionGrant
	if r.grants != nil {
		grant, err = r.grants.MatchGrant(ctx, conn.ID, principal)
		if err != nil && !errors.Is(err, core.ErrGrantNotFound) {
			return nil, nil, grantsUnavailable(err)
		}
		if err != nil {
			grant = nil
		}
	}
	// What the store returned is checked again: a grant that is not this
	// connection's, this principal's, or live allows nothing.
	if grant == nil || !grant.Live() || grant.ConnectionID != conn.ID || grant.Principal != principal {
		filed := !quiet && r.fileRequest(ctx, conn, pr)
		return deny(core.ConnectionReasonNotGranted, &principal, refusalFor(conn, pr, core.ConnectionReasonNotGranted, filed))
	}
	return grant, &principal, nil
}

// fileRequest files the access request of a refused workflow use, and reports
// whether one stands. A missing or failing filer is logged and the use is
// refused anyway.
func (r *Resolver) fileRequest(ctx context.Context, conn *core.Connection, pr *principalInfo) bool {
	if r.filer == nil || !pr.fileable || pr.attended {
		return false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), fileTimeout)
	defer cancel()
	if err := r.filer.File(ctx, conn.ID, pr.principal, pr.runID, pr.chatID); err != nil {
		slog.WarnContext(ctx, "could not file the access request of a refused connection use",
			"connection_id", conn.ID, "run_id", pr.runID, "error", err)
		return false
	}
	return true
}

// notGrantedNoRun is the refusal of a use that has no run: the connection is
// used only by what an admin granted it to, and that is judged on a run.
func notGrantedNoRun(conn *core.Connection) error {
	return &Error{
		Code: CodeFailedPrecondition, Reason: core.ConnectionReasonNotGranted,
		Message: fmt.Sprintf("connection %q is used only by workflows an admin has granted it to", conn.Name),
	}
}

func whereOf(conn *core.Connection) string {
	return "Settings → Integrations → " + conn.Name + " → "
}

func adminNoun(conn *core.Connection) string {
	if conn.OwnerKind == core.ConnectionOwnerOrg {
		return "an org admin"
	}
	return "the connection's owner"
}

// refusalFor is the typed refusal of a use with no grant. Its message names
// the connection and the workflow, and where the grant is made; never a
// value.
func refusalFor(conn *core.Connection, pr *principalInfo, reason string, filed bool) error {
	e := &Error{Code: CodeFailedPrecondition, Reason: reason}
	who, where := adminNoun(conn), whereOf(conn)
	switch {
	case reason == core.ConnectionReasonNoRunSource:
		e.Message = fmt.Sprintf("connection %q cannot be used here: this run recorded no workflow source to check a grant against", conn.Name)
	case reason == core.ConnectionReasonDynamicRef:
		e.Message = fmt.Sprintf("connection %q cannot be granted to this workflow: it loads sub-workflows chosen at run time", conn.Name)
	case reason == core.ConnectionReasonNoDigest:
		cause := ""
		if pr.detail != "" {
			cause = " (" + safeToken(pr.detail) + ")"
		}
		e.Message = fmt.Sprintf("connection %q cannot be granted to this workflow: its definition could not be fingerprinted%s", conn.Name, cause)
	case pr.attended && pr.attendedOK:
		e.Message = fmt.Sprintf("connection %q is not granted to agent chats: members' agent chats may not use it; %s can allow that in %sAccess.", conn.Name, who, where)
	case pr.attended:
		e.Message = fmt.Sprintf("connection %q cannot be used by an automated run of a built-in workflow; grant it to a workflow instead", conn.Name)
	default:
		version := pr.principal.Digest
		if n := len("wfc1:") + 8; len(version) > n {
			version = version[:n]
		}
		next := fmt.Sprintf("Ask %s to approve it: %sRequests.", who, where)
		if filed {
			next = fmt.Sprintf("%s was asked to approve it: %sRequests.", capitalize(who), where)
		}
		e.Message = fmt.Sprintf("connection %q is not granted to workflow %s (version %s…). %s", conn.Name, pr.display, version, next)
	}
	return e
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// UsableResult is what a read-only check of a connection answers: why it
// cannot be used (nil when it can), and the connection's public settings, for
// a caller that says what to fix. It carries no secret. The settings are set
// whenever the caller may use the connection at all, including when its grant
// is what is missing.
type UsableResult struct {
	Err          error
	ConnectionID string
	Name         string
	AccessMode   string
	AllowedHosts []string
}

func usableResultOf(found *usableConnection, err error) UsableResult {
	out := UsableResult{Err: err}
	if found != nil && found.conn != nil {
		c := found.conn
		out.ConnectionID, out.Name, out.AccessMode = c.ID, c.Name, c.AccessMode
		if c.AllowedHosts != nil {
			out.AllowedHosts = append([]string{}, c.AllowedHosts...)
		}
		if err == nil {
			out.Err = auditPreflight(c)
		}
	}
	return out
}

// GrantedConnection is a grants-mode connection a run may use: metadata only.
type GrantedConnection struct {
	ID           string
	Name         string
	AllowedHosts []string
}

// grantedIntegration is the one integration a grants-mode connection is used
// through: the generic HTTP request (http__request, http/request@1).
const grantedIntegration = "http"

// GrantedConnectionsFor lists the grants-mode connections of the generic HTTP
// integration the run could use right now, by the check a call of
// http__request applies (the same reference, the same lookup) and with no side
// effect (no audit row, no access request): the personal ones of the run's
// owner and those of the run's org. It is how an agent learns which connection
// ids it may name.
func (r *Resolver) GrantedConnectionsFor(ctx context.Context, call CallSite) ([]GrantedConnection, error) {
	if call.Placement != PlacementServer {
		return nil, &Error{Code: CodeFailedPrecondition, Message: ErrDaemonPlacement.Error(), Err: ErrDaemonPlacement}
	}
	a, err := r.actorOf(ctx, call.RunID)
	if err != nil {
		return nil, err
	}
	owners := []core.ConnectionOwner{core.UserConnectionOwner(a.userID)}
	if a.orgID != "" {
		owners = append(owners, core.OrgConnectionOwner(a.orgID))
	}
	g := &useGate{call: call}
	var out []GrantedConnection
	for _, owner := range owners {
		conns, err := r.store.ListOwnedConnections(ctx, owner, grantedIntegration)
		if err != nil {
			return nil, mapStoreErr(err)
		}
		for _, conn := range conns {
			if conn.AccessMode != core.ConnectionAccessGrants || conn.IntegrationID != grantedIntegration {
				continue
			}
			found, err := r.lookup(ctx, a, Ref{ConnectionID: conn.ID, IntegrationID: grantedIntegration}, true, g)
			if err != nil {
				if CodeOf(err) == CodeUnavailable {
					return nil, err
				}
				continue
			}
			if auditPreflight(found.conn) != nil {
				continue
			}
			out = append(out, GrantedConnection{ID: conn.ID, Name: conn.Name, AllowedHosts: append([]string{}, conn.AllowedHosts...)})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// safeToken is s when it is a short lower-case identifier (a reason code), else
// nothing: a recorded value is never echoed into a message as it is.
func safeToken(s string) string {
	if len(s) > 40 {
		return ""
	}
	for _, c := range s {
		if (c < 'a' || c > 'z') && c != '_' {
			return ""
		}
	}
	return s
}
