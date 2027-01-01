// Copyright (c) 2026 Reliant Labs

package memory

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/memory/memscope"
)

// ReadScope is what one actor may read in one context. ScopeFor is its only
// constructor; every memory query takes one (memscope's package doc).
type ReadScope = memscope.ReadScope

// Scope is who may see a fact (MEMORY_DESIGN.md §3.2).
type Scope string

// The scopes, narrowest first.
const (
	ScopeUser    Scope = "user"
	ScopeProject Scope = "project"
	ScopeRepo    Scope = "repo"
	ScopeOrg     Scope = "org"
)

func (s Scope) valid() bool {
	switch s {
	case ScopeUser, ScopeProject, ScopeRepo, ScopeOrg:
		return true
	}
	return false
}

// Kind is what sort of fact it is.
type Kind string

// The kinds a fact can be.
const (
	KindPreference Kind = "preference"
	KindFact       Kind = "fact"
	KindDecision   Kind = "decision"
	KindFeedback   Kind = "feedback"
	KindPointer    Kind = "pointer"
	KindNote       Kind = "note"
	KindGotcha     Kind = "gotcha"
)

func (k Kind) valid() bool {
	switch k {
	case KindPreference, KindFact, KindDecision, KindFeedback, KindPointer, KindNote, KindGotcha:
		return true
	}
	return false
}

// Status is where a fact is in its life (§3.3). Only active facts are
// injected; candidates are recallable, labelled unconfirmed.
type Status string

// The statuses.
const (
	StatusCandidate  Status = "candidate"
	StatusActive     Status = "active"
	StatusSuperseded Status = "superseded"
	StatusRetired    Status = "retired"
	StatusRejected   Status = "rejected"
)

// AuthorKind is who wrote a fact.
type AuthorKind string

// The authors.
const (
	AuthorUser         AuthorKind = "user"
	AuthorAgent        AuthorKind = "agent"
	AuthorConsolidator AuthorKind = "consolidator"
	AuthorImport       AuthorKind = "import"
)

// SourceKind is the surface a fact was learned or acted on through.
type SourceKind string

// The surfaces.
const (
	SourceChat SourceKind = "chat"
	SourceTool SourceKind = "tool"
	// SourceWorkflow is a workflow's own step writing for the run's owner.
	SourceWorkflow      SourceKind = "workflow"
	SourceVoice         SourceKind = "voice"
	SourceConsolidation SourceKind = "consolidation"
	SourceImportFile    SourceKind = "import_file"
	SourceUserUI        SourceKind = "user_ui"
	SourceAPI           SourceKind = "api"
	SourceReview        SourceKind = "review"
)

func (k SourceKind) valid() bool {
	switch k {
	case SourceChat, SourceTool, SourceWorkflow, SourceVoice, SourceConsolidation, SourceImportFile, SourceUserUI, SourceAPI, SourceReview:
		return true
	}
	return false
}

// CitationKind is what a citation anchors a fact to (§3.5).
type CitationKind string

// The citation kinds.
const (
	CiteCode   CitationKind = "code"
	CiteObs    CitationKind = "obs"
	CiteDeploy CitationKind = "deploy"
	CiteSkill  CitationKind = "skill"
	CitePR     CitationKind = "pr"
	CiteIssue  CitationKind = "issue"
	CiteChat   CitationKind = "chat"
	CiteURL    CitationKind = "url"
)

// Citation anchors a fact to a source of truth. Ref's keys depend on Kind;
// Validate names what each needs.
type Citation struct {
	Kind CitationKind   `json:"kind"`
	Ref  map[string]any `json:"ref"`
	// ContentHash is sha256 of the cited lines (code only).
	ContentHash  string     `json:"content_hash,omitempty"`
	Verification string     `json:"verification,omitempty"`
	VerifiedAt   *time.Time `json:"verified_at,omitempty"`
}

// citationNeeds is the keys each kind's Ref must carry.
var citationNeeds = map[CitationKind][]string{
	CiteCode:   {"repo_key", "path"},
	CiteObs:    {"env", "service"},
	CiteDeploy: {"env"},
	CiteSkill:  {"name"},
	CitePR:     {"repo", "number"},
	CiteIssue:  {"repo", "number"},
	CiteChat:   {"chat_id"},
	CiteURL:    {"url"},
}

// Validate checks a citation's shape for its kind. A URL must be https.
func (c Citation) Validate() error {
	needs, ok := citationNeeds[c.Kind]
	if !ok {
		return svcerr.InvalidArgument(fmt.Sprintf("unknown citation kind %q", c.Kind))
	}
	for _, k := range needs {
		v, ok := c.Ref[k]
		if !ok || v == nil || v == "" {
			return svcerr.InvalidArgument(fmt.Sprintf("a %s citation needs %s", c.Kind, k))
		}
	}
	if c.Kind == CiteCode {
		start, hasStart := asInt(c.Ref["line_start"])
		end, hasEnd := asInt(c.Ref["line_end"])
		if hasStart != hasEnd || (hasStart && (start < 1 || end < start)) {
			return svcerr.InvalidArgument("a code citation's lines are line_start ≤ line_end, from 1")
		}
	}
	if c.Kind == CiteURL {
		s, _ := c.Ref["url"].(string)
		u, err := url.Parse(s)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return svcerr.InvalidArgument("a url citation is an https URL")
		}
	}
	if _, err := json.Marshal(c.Ref); err != nil {
		return svcerr.InvalidArgument("a citation's ref must be JSON")
	}
	return nil
}

func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), n == float64(int(n))
	}
	return 0, false
}

// Source is one place a fact was learned or acted on.
type Source struct {
	Kind      SourceKind `json:"kind"`
	ChatID    string     `json:"chat_id,omitempty"`
	ThreadID  string     `json:"thread_id,omitempty"`
	MessageID string     `json:"message_id,omitempty"`
	RunID     string     `json:"run_id,omitempty"`
	Excerpt   string     `json:"excerpt,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

// Memory is one version of a fact, as its reader may see it.
type Memory struct {
	ID          string     `json:"id"`
	Scope       Scope      `json:"scope"`
	Namespace   string     `json:"namespace"`
	OwnerUserID string     `json:"owner_user_id"`
	OrgID       string     `json:"org_id,omitempty"`
	ProjectID   string     `json:"project_id,omitempty"`
	RepoKey     string     `json:"repo_key,omitempty"`
	Kind        Kind       `json:"kind"`
	Subject     string     `json:"subject"`
	Body        string     `json:"body"`
	Tags        []string   `json:"tags"`
	Status      Status     `json:"status"`
	Pinned      bool       `json:"pinned"`
	AuthorKind  AuthorKind `json:"author_kind"`
	ApprovedBy  string     `json:"approved_by,omitempty"`
	ApprovedAt  *time.Time `json:"approved_at,omitempty"`
	// Untrusted marks a fact derived from outside-authored text (email,
	// webhooks, web pages): render it through internal/untrusted.
	Untrusted      bool       `json:"untrusted"`
	Confidence     float64    `json:"confidence"`
	ValidFrom      *time.Time `json:"valid_from,omitempty"`
	ValidTo        *time.Time `json:"valid_to,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	RetiredAt      *time.Time `json:"retired_at,omitempty"`
	SupersededBy   string     `json:"superseded_by,omitempty"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	LastUsedAt     *time.Time `json:"last_used_at,omitempty"`
	UseCount       int        `json:"use_count"`
	LastVerifiedAt *time.Time `json:"last_verified_at,omitempty"`
	LastReviewedAt *time.Time `json:"last_reviewed_at,omitempty"`
	ContentHash    string     `json:"content_hash"`
	Citations      []Citation `json:"citations,omitempty"`
	Sources        []Source   `json:"sources,omitempty"`
}

// Episode is one thread's digest (L3). It is exactly as visible as its chat;
// ChatID and ThreadID open the chat it summarises.
type Episode struct {
	ID        string
	ChatID    string
	ThreadID  string
	Namespace string
	Title     string
	// Goal is what the thread set out to do; "" for a digest written
	// before goals were recorded.
	Goal    string
	Summary string
	Outcome string
	// OpenEnds is what it left unfinished or undecided.
	OpenEnds []string
	// Refs is what it touched: files, pull requests, deploys, issues.
	Refs      []EpisodeRef
	StartedAt *time.Time
	EndedAt   *time.Time
}

// ScopeRequest is the context a ReadScope is resolved for.
type ScopeRequest struct {
	// ActorUserID is the person reading, or the person an agent acts for.
	ActorUserID string
	// ChatID is the chat the read happens in; "" for the actor's own
	// surfaces (the Memory page, a run acting for its owner).
	ChatID string
	// ThreadID picks the thread whose memory policy sets the default read
	// set; "" uses general.
	ThreadID string
	// ProjectID narrows a chat-less read to one project.
	ProjectID string
	// Namespaces overrides the read set (purpose, not security: scope still
	// applies). nil = the thread's policy, else general.
	Namespaces []string
	// Review resolves the actor's own facts in every namespace, plus the org
	// proposals they may approve: the weekly review. Chat and project are
	// ignored.
	Review bool
}

// RecallRequest searches what Actor may read in a context (§6.1).
type RecallRequest struct {
	ActorUserID string
	ChatID      string
	// ThreadID, with ChatID, records which facts this turn saw
	// (memory_uses) and picks the read set's policy.
	ThreadID  string
	ProjectID string
	Query     string
	// Namespaces nil = the thread's policy, else general.
	Namespaces      []string
	Kinds           []Kind
	Scopes          []Scope
	IncludeEpisodes bool
	Since           *time.Time
	// Tags are all required (a workflow's own tags).
	Tags []string
	// Key, when set, finds only the fact kept under that key (RememberRequest.Key)
	// in each namespace of the read set.
	Key string
	// Limit is at most MaxRecallLimit (default 10).
	Limit int
}

// RecallResult is what Recall found, best first.
type RecallResult struct {
	Memories []*Memory
	Episodes []*Episode
}

// RememberRequest writes one fact (§6.1).
type RememberRequest struct {
	ActorUserID string
	ChatID      string
	ThreadID    string
	MessageID   string
	RunID       string
	ProjectID   string
	Source      SourceKind
	// ByPerson is true only for a person's direct act (the UI, voice
	// "remember that"). It approves what it writes.
	ByPerson bool
	// Scope "" is inferred: a preference or feedback is the person's own,
	// a fact with a repo is the repo's, else the project's, else personal.
	Scope Scope
	// Namespace "" is the thread's write namespace, else general.
	Namespace string
	Kind      Kind
	RepoKey   string
	Subject   string
	Body      string
	// Tags are keys a workflow matches facts on, each 1 to 100
	// characters. They are the workflow's own; memory reads no meaning in them.
	Tags      []string
	Citations []Citation
	// Supersedes replaces that fact atomically with this one.
	Supersedes string
	ValidFrom  *time.Time
	ValidTo    *time.Time
	// ExpiresAt is when the fact stops being served, read-time and with no
	// job (a snooze's "until"); it must be in the future. nil takes the
	// author's default: none for a person, 90 days for an agent, 30 for
	// untrusted input.
	ExpiresAt *time.Time
	// neverExpires is a routine preference's (RoutineFact.NeverExpires).
	// It does not override the lifetime of untrusted input.
	neverExpires bool
	// Untrusted marks a fact derived from outside-authored text: it stays a
	// candidate until a person approves it.
	Untrusted      bool
	Excerpt        string
	IdempotencyKey string
	// Key makes the fact a workflow's keyed state ("the last PR seen"): the
	// one live fact the actor keeps under Key in its namespace. A write under
	// a key supersedes the fact the key held, and a write that says the same
	// only renews it. A key is 1 to MaxKeyLen characters; Supersedes is
	// refused beside it.
	Key string
	// Namespaces is the read set a write is checked against, overriding the
	// thread's policy (a workflow step's run policy): an agent or a step
	// writes only into a namespace its run reads. nil = the thread's policy,
	// else general.
	Namespaces []string
}

// ReviseAction is what Revise does to a fact.
type ReviseAction string

// The revisions.
const (
	// ReviseConfirm refreshes a fact: verified now, expiry renewed.
	ReviseConfirm ReviseAction = "confirm"
	// ReviseSupersede replaces its text with a new version.
	ReviseSupersede ReviseAction = "supersede"
	// ReviseMove files it in another namespace (a supersede).
	ReviseMove ReviseAction = "move"
	// ReviseRetire stops believing it.
	ReviseRetire ReviseAction = "retire"
	// ReviseApprove is a person approving an org proposal or an untrusted
	// candidate, or promoting an author-only fact to the team.
	ReviseApprove ReviseAction = "approve"
	// ReviseReject is a person turning a candidate down.
	ReviseReject ReviseAction = "reject"
)

// ReviseRequest changes one fact.
type ReviseRequest struct {
	ActorUserID string
	ChatID      string
	ThreadID    string
	ID          string
	Action      ReviseAction
	// NewSubject and NewBody are the new text (supersede); "" keeps that part.
	NewSubject string
	NewBody    string
	// Namespace is the move's target.
	Namespace string
	Reason    string
	Source    SourceKind
	// ByPerson is a person's own act: required to approve or reject, and it
	// lets a move name any namespace.
	ByPerson bool
}

// ListRequest pages what Actor may read (the Memory page, a run).
type ListRequest struct {
	ActorUserID string
	ChatID      string
	ProjectID   string
	// Namespaces nil = every namespace on the actor's own surfaces (no
	// chat), else the thread policy's read set.
	Namespaces []string
	Scopes     []Scope
	Kinds      []Kind
	// Statuses nil = candidate and active.
	Statuses []Status
	// Query searches with the UI's AND semantics.
	Query  string
	Limit  int
	Offset int
}

// ListResult is one page; NextOffset is 0 after the last.
type ListResult struct {
	Memories   []*Memory
	NextOffset int
}

// Errors the service returns, beside svcerr's.
var (
	// ErrUnavailable answers every call of a service built with no database.
	ErrUnavailable = svcerr.Unavailable("memory is not available on this server")
	// ErrDenied is a context the actor may not read, or a change they may
	// not make. A fact they may not read is NotFound instead.
	ErrDenied = svcerr.PermissionDenied("not allowed")
	// ErrNotLearning refuses an agent's write for a person who chose "don't
	// learn"; their own writes still work.
	ErrNotLearning = svcerr.FailedPrecondition("memory learning is turned off for this person")
	// ErrEndUserRun is a write to memory from an end user's chat, or from one
	// whose run was started from an end user's run.
	ErrEndUserRun = svcerr.FailedPrecondition("an end user's run has no shared memory, nor has a run started from one")
)

func trimmed(s string) string { return strings.TrimSpace(s) }
