// Copyright (c) 2026 Reliant Labs

// Package memory is Reliant's memory store (MEMORY_DESIGN.md): typed facts
// with provenance and citations, scoped to a person, a project, a repository
// or an org, filed per workflow namespace, superseded rather than
// overwritten, and searched with Postgres full-text search. It sits beside —
// never instead of — the human-written rule files (reliant.md, global and
// repo memory), which internal/config and call_llm keep injecting as before.
//
// call_llm injects the core memory block (CoreBlock) into every turn not
// excluded from ambient memory, under the run's namespace policy
// (internal/memory/mempolicy). The daily brief's consolidation step reaches
// it through the memory server actions (consolidate.go, actions.go); the RPC
// and the agent tools bind to the rest. There is no feature gate: memory is
// on for everyone.
//
// Access control lives in ScopeFor, the only constructor of a ReadScope, and
// in the one SQL predicate the store applies it with: no caller can read
// memory unscoped. Writes are checked against the same scope, and then
// against internal/authz for what may be changed (canRevise, canApprove).
package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/pkg/config"
)

// Limits on what one call reads or writes.
const (
	MaxRecallLimit     = 20
	DefaultRecallLimit = 10
	MaxListLimit       = 200
	DefaultListLimit   = 50
	MaxSubjectLen      = 200
	MaxBodyLen         = 2000
	MaxTags            = 16
	MaxTagLen          = 100
	MaxExcerptLen      = 500
	// MaxKeyLen bounds a keyed fact's key (RememberRequest.Key).
	MaxKeyLen = 200
	// recallCandidates is how many full-text hits are ranked before the
	// limit: ranking folds in recency, confidence and namespace, which the
	// database's order does not know.
	recallCandidates = 50
)

// Expiry defaults (§3.3): agent-written facts expire unless reinforced; a
// person's own facts do not.
const (
	AgentFactTTL     = 90 * 24 * time.Hour
	UntrustedFactTTL = 30 * 24 * time.Hour
)

// Initial confidence by author (§3.4); a ranking input, not a gate.
const (
	ConfidencePerson       = 0.95
	ConfidenceAgentCited   = 0.8
	ConfidenceAgent        = 0.6
	ConfidenceConsolidator = 0.5
	ConfidenceConfirmStep  = 0.1
)

// Deps holds dependencies for the memory package.
type Deps struct {
	// forge:optional-dep
	Logger *slog.Logger
	// forge:optional-dep
	Config *config.Config
	// DB is reliant's database. nil: every call answers ErrUnavailable.
	// forge:optional-dep
	DB orm.Context
	// Now is the clock (expiry, ranking, the sharing cache); nil is time.Now.
	// forge:optional-dep
	Now func() time.Time
	// NewID mints row ids; nil is a ULID.
	// forge:optional-dep
	NewID func() string
}

//forge:contract
type service struct {
	deps   Deps
	shares *shareCache
	// clock and newID are Deps.Now and Deps.NewID, defaulted.
	clock func() time.Time
	newID func() string
}

// New creates a new memory service instance.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	clock, newID := deps.Now, deps.NewID
	if clock == nil {
		clock = time.Now
	}
	if newID == nil {
		newID = func() string { return ulid.Make().String() }
	}
	return &service{deps: deps, shares: &shareCache{answers: map[string]shareAnswer{}}, clock: clock, newID: newID}, nil
}

func (s *service) now() time.Time { return s.clock() }

// Recall searches the facts (and, with IncludeEpisodes, the past threads)
// req.ActorUserID may read in req's context, best first. Words are OR'ed, so
// "postgres version" finds "reliant-pg runs Postgres 16"; ranking folds in
// confidence, recency, pin and the namespace's place in the read set, and one
// fact per content is kept. Personal facts never come back in a chat another
// person can see. Each fact returned counts as used, and in a chat's thread
// the turn's uses are recorded (memory_uses).
func (s *service) Recall(ctx context.Context, req RecallRequest) (*RecallResult, error) {
	if s.deps.DB == nil {
		return nil, ErrUnavailable
	}
	limit := req.Limit
	switch {
	case limit <= 0:
		limit = DefaultRecallLimit
	case limit > MaxRecallLimit:
		limit = MaxRecallLimit
	}
	scope, err := s.ScopeFor(ctx, ScopeRequest{ActorUserID: req.ActorUserID, ChatID: req.ChatID, ThreadID: req.ThreadID,
		ProjectID: req.ProjectID, Namespaces: req.Namespaces})
	if err != nil {
		return nil, err
	}
	out := &RecallResult{}
	if scope.Empty() {
		return out, nil
	}
	tags, err := cleanTags(req.Tags)
	if err != nil {
		return nil, err
	}
	read, _ := scope.Namespaces()
	search := store.MemorySearch{
		Query: req.Query, Kinds: kindStrings(req.Kinds), Scopes: scopeStrings(req.Scopes), Since: req.Since, Tags: tags, Limit: recallCandidates,
	}
	if req.Key != "" {
		key, err := cleanKey(req.Key)
		if err != nil {
			return nil, err
		}
		search.OwnerOnly = true
		search.Refs = make([]string, 0, len(read))
		for _, ns := range read {
			search.Refs = append(search.Refs, keyedRef(ns, key))
		}
	}
	hits, err := store.SearchMemoryItems(ctx, s.deps.DB, scope, search)
	if err != nil {
		return nil, err
	}
	now := s.now()
	hasQuery := trimmed(req.Query) != ""
	rs := make([]ranked, 0, len(hits))
	for _, h := range hits {
		m := toMemory(&h.MemoryItem)
		rs = append(rs, ranked{m: m, score: score(m, h.Rank, hasQuery, read, now)})
	}
	out.Memories = rankAndCollapse(rs, limit)
	if err := s.attachProvenance(ctx, scope, out.Memories); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(out.Memories))
	for _, m := range out.Memories {
		ids = append(ids, m.ID)
	}
	if err := store.RecordMemoryRecall(ctx, s.deps.DB, scope, ids, req.ChatID, req.ThreadID, s.newID); err != nil {
		return nil, err
	}
	if req.IncludeEpisodes {
		if out.Episodes, err = s.episodes(ctx, scope, req.Query, req.Since, limit); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// episodes are thread digests both the actor and destination may read:
// source-chat access never overrides destination privacy or org confinement.
func (s *service) episodes(ctx context.Context, scope ReadScope, query string, since *time.Time, limit int) ([]*Episode, error) {
	rows, err := store.SearchMemoryEpisodes(ctx, s.deps.DB, scope, query, since, limit*2)
	if err != nil {
		return nil, err
	}
	ctx = authz.WithViewerReads(ctx)
	readable := map[string]bool{}
	var out []*Episode
	for _, e := range rows {
		ok, seen := readable[e.ChatID]
		if !seen {
			chat, err := store.GetChatRow(ctx, s.deps.DB, e.ChatID)
			if err == nil {
				_, err = authz.ReadChatAccess(ctx, scope.Actor(), chat)
			}
			ok = err == nil
			if ok {
				// Source access alone does not permit disclosure to the
				// destination's audience. Only org-visible chats can travel
				// into a non-personal context, and never across orgs.
				if org, confined := scope.PersonalOrg(); confined {
					ok = deref(chat.OrgID) == org
				}
				if !scope.Personal() {
					org, confined := scope.PersonalOrg()
					ok = ok && confined && deref(chat.OrgID) == org && chat.Visibility == "org"
				}
			}
			readable[e.ChatID] = ok
		}
		if !ok {
			continue
		}
		out = append(out, toEpisode(e))
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

// ListMemories pages the facts req.ActorUserID may read, newest first (or
// by relevance with a Query, AND semantics), filtered by namespace, scope,
// kind and status: the Memory page and the brief's digest.
func (s *service) ListMemories(ctx context.Context, req ListRequest) (*ListResult, error) {
	if s.deps.DB == nil {
		return nil, ErrUnavailable
	}
	limit := req.Limit
	switch {
	case limit <= 0:
		limit = DefaultListLimit
	case limit > MaxListLimit:
		limit = MaxListLimit
	}
	scope, err := s.ScopeFor(ctx, ScopeRequest{ActorUserID: req.ActorUserID, ChatID: req.ChatID, ProjectID: req.ProjectID,
		Namespaces: req.Namespaces})
	if err != nil {
		return nil, err
	}
	if req.Namespaces == nil && req.ChatID == "" {
		scope = scope.WithNamespaces(nil, true)
	}
	out := &ListResult{}
	if scope.Empty() {
		return out, nil
	}
	statuses := make([]string, 0, len(req.Statuses))
	for _, st := range req.Statuses {
		statuses = append(statuses, string(st))
	}
	hits, err := store.SearchMemoryItems(ctx, s.deps.DB, scope, store.MemorySearch{
		Query: req.Query, UIQuery: true, Kinds: kindStrings(req.Kinds), Scopes: scopeStrings(req.Scopes),
		Statuses: statuses, Limit: limit + 1, Offset: req.Offset,
	})
	if err != nil {
		return nil, err
	}
	if len(hits) > limit {
		hits = hits[:limit]
		out.NextOffset = max(req.Offset, 0) + limit
	}
	for _, h := range hits {
		out.Memories = append(out.Memories, toMemory(&h.MemoryItem))
	}
	if err := s.attachProvenance(ctx, scope, out.Memories); err != nil {
		return nil, err
	}
	return out, nil
}

// Remember writes one fact (§6.1) at the scope and namespace req names (or
// infers), and returns it as stored: check Status. The same fact already
// live for its author (same scope keys, namespace and content) or written
// under the same IdempotencyKey is returned instead, with the new source
// added. Supersedes replaces a fact atomically. An org fact from anything but
// a person's own act, and anything derived from untrusted text, is stored as
// a candidate a person must approve. A personal fact cannot be written from a
// chat another person can see.
func (s *service) Remember(ctx context.Context, req RememberRequest) (*Memory, error) {
	return s.remember(ctx, req, "")
}

// remember optionally gives a dated note its own dedupe identity. Ordinary
// facts still deduplicate by content; dated notes deduplicate only by date.
func (s *service) remember(ctx context.Context, req RememberRequest, datedIdentity string) (*Memory, error) {
	if s.deps.DB == nil {
		return nil, ErrUnavailable
	}
	actor := trimmed(req.ActorUserID)
	subject, body := trimmed(req.Subject), trimmed(req.Body)
	if req.Key != "" {
		// State is opaque: whitespace and case are part of its value.
		subject, body = req.Subject, req.Body
	}
	switch {
	case actor == "":
		return nil, svcerr.InvalidArgument("actor_user_id is required")
	case !req.Kind.valid():
		return nil, svcerr.InvalidArgument("kind is one of preference, fact, decision, feedback, pointer, note, gotcha")
	case subject == "" || len(subject) > MaxSubjectLen:
		return nil, svcerr.InvalidArgument("subject is 1 to 200 characters")
	case body == "" || len(body) > MaxBodyLen:
		return nil, svcerr.InvalidArgument("fact is 1 to 2000 characters")
	case len(req.Tags) > MaxTags:
		return nil, svcerr.InvalidArgument("at most 16 tags")
	case req.Scope != "" && !req.Scope.valid():
		return nil, svcerr.InvalidArgument("scope is user, project, repo or org")
	case req.ValidFrom != nil && req.ValidTo != nil && !req.ValidTo.After(*req.ValidFrom):
		return nil, svcerr.InvalidArgument("valid_to is after valid_from")
	case req.ExpiresAt != nil && !req.ExpiresAt.After(s.now()):
		// An expiry is when a fact stops being served (a snooze's end): one
		// already past would write a fact no read ever returns.
		return nil, svcerr.InvalidArgument("expires_at is in the future")
	}
	tags, err := cleanTags(req.Tags)
	if err != nil {
		return nil, err
	}
	req.Tags = tags
	source := req.Source
	if source == "" {
		source = SourceTool
		if req.ByPerson {
			source = SourceUserUI
		}
	}
	if !source.valid() {
		return nil, svcerr.InvalidArgument("unknown source")
	}
	for _, c := range req.Citations {
		if err := c.Validate(); err != nil {
			return nil, err
		}
	}
	var key string
	if req.Key != "" {
		if req.Supersedes != "" {
			return nil, svcerr.InvalidArgument("a keyed fact replaces what its key held; name a key or supersedes, not both")
		}
		if key, err = cleanKey(req.Key); err != nil {
			return nil, err
		}
	}
	st, err := s.userSettings(ctx, actor)
	if err != nil {
		return nil, err
	}
	if st.Mode == ModeOff {
		return nil, svcerr.FailedPrecondition("memory is turned off for this person")
	}
	if st.Mode == ModeNoLearn && !req.ByPerson {
		return nil, ErrNotLearning
	}
	scope, err := s.ScopeFor(ctx, ScopeRequest{ActorUserID: actor, ChatID: req.ChatID, ThreadID: req.ThreadID, ProjectID: req.ProjectID,
		Namespaces: req.Namespaces})
	if err != nil {
		return nil, err
	}
	ns, writeScope, err := s.writeNamespace(ctx, scope, req.ChatID, req.ThreadID, req.Namespace, agentPath(req.ByPerson, source))
	if err != nil {
		return nil, err
	}
	w, err := s.newWrite(ctx, scope, writeInput{
		actor: actor, chatID: req.ChatID, projectID: req.ProjectID, scope: req.Scope, namespace: ns, kind: req.Kind,
		repoKey: req.RepoKey, subject: subject, body: body, tags: req.Tags, citations: req.Citations,
		byPerson: req.ByPerson, source: source, untrusted: req.Untrusted, validFrom: req.ValidFrom, validTo: req.ValidTo,
		expiresAt: req.ExpiresAt, neverExpires: req.neverExpires, idempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		return nil, err
	}
	if datedIdentity != "" {
		w.Item.ContentHash = ContentHash("dated-note", datedIdentity)
	}
	if key != "" {
		// The key is part of the fact's identity: two keys holding the same
		// text are two facts, and neither dedupes into an unkeyed one.
		ref := keyedRef(ns, key)
		w.Item.LegacyRef = &ref
		w.Item.ContentHash = keyedContentHash(ref, subject, body)
	}
	w.Source = s.sourceRow(source, req.ChatID, req.ThreadID, req.MessageID, req.RunID, req.Excerpt)
	var row *store.MemoryItem
	if key != "" {
		row, err = store.PutKeyedMemoryItem(ctx, s.deps.DB, writeScope, w)
		if err != nil {
			return nil, classify(err)
		}
	} else if req.Supersedes != "" {
		r := reviser{s: s, actor: actor, chatID: req.ChatID, threadID: req.ThreadID, byPerson: req.ByPerson, source: source, via: source}
		r.scope, r.all = scope, scope.WithNamespaces(nil, true)
		old, err := store.GetMemoryItemScoped(ctx, s.deps.DB, r.all, req.Supersedes)
		if err != nil {
			return nil, err
		}
		if err := r.canRevise(ctx, old); err != nil {
			return nil, err
		}
		row, err = store.SupersedeMemoryItem(ctx, s.deps.DB, writeScope, old.ID, w, false)
		if err != nil {
			return nil, classify(err)
		}
	} else {
		row, _, err = store.InsertMemoryItem(ctx, s.deps.DB, writeScope, w)
		if err != nil {
			return nil, classify(err)
		}
	}
	m := toMemory(row)
	if err := s.attachProvenance(ctx, writeScope, []*Memory{m}); err != nil {
		return nil, err
	}
	return m, nil
}

// cleanTags trims each tag and drops repeats, keeping the first order. A tag
// is a key the daily brief matches on ("brief:snooze",
// "brief-item:<key>"), so an empty or overlong one is refused, not dropped.
func cleanTags(tags []string) ([]string, error) {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		t = trimmed(t)
		if t == "" || len(t) > MaxTagLen {
			return nil, svcerr.InvalidArgument("a tag is 1 to 100 characters")
		}
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out, nil
}

// KeyedRefPrefix starts the legacy_ref of a workflow's keyed state:
// "state:<namespace>:<key>", one live fact per owner and ref.
const KeyedRefPrefix = "state:"

func keyedRef(ns, key string) string { return KeyedRefPrefix + ns + ":" + key }

// cleanKey trims a keyed fact's key and refuses an empty or overlong one.
func cleanKey(key string) (string, error) {
	key = trimmed(key)
	if key == "" || len(key) > MaxKeyLen {
		return "", svcerr.InvalidArgument(fmt.Sprintf("a key is 1 to %d characters", MaxKeyLen))
	}
	return key, nil
}

// agentPath is a write an agent made in a chat (the remember tool), as
// opposed to a person's own act or a service writing for its owner (the
// brief, an import). Namespaces are strict for agents (owner decision O4): an
// agent writes only into its run's read set.
func agentPath(byPerson bool, source SourceKind) bool {
	return !byPerson && (source == SourceChat || source == SourceTool)
}

// writeNamespace resolves where a write goes and the scope to write it
// through: the named namespace, else the thread's write namespace. An agent
// may only write into its read set; a person or a service may name any valid
// namespace.
func (s *service) writeNamespace(ctx context.Context, scope ReadScope, chatID, threadID, ns string, agent bool) (string, ReadScope, error) {
	if ns == "" {
		pol, err := s.policyFor(ctx, chatID, threadID)
		if err != nil {
			return "", ReadScope{}, err
		}
		ns = pol.Write
	}
	if !ValidNamespace(ns) {
		return "", ReadScope{}, svcerr.InvalidArgument("namespace is lowercase letters, digits and '-', starting with a letter, at most 32")
	}
	if agent {
		if !scope.ReadsNamespace(ns) {
			return "", ReadScope{}, svcerr.PermissionDenied("namespace " + ns + " is not one this run reads")
		}
		return ns, scope, nil
	}
	return ns, scope.WithNamespaces(nil, true), nil
}

type writeInput struct {
	actor, chatID, projectID string
	scope                    Scope
	namespace                string
	kind                     Kind
	repoKey                  string
	subject, body            string
	tags                     []string
	citations                []Citation
	byPerson                 bool
	source                   SourceKind
	untrusted                bool
	validFrom, validTo       *time.Time
	expiresAt                *time.Time
	neverExpires             bool
	idempotencyKey           string
	// keep* carry an existing fact's identity through a move.
	keepAuthor   AuthorKind
	keepApproved *store.MemoryItem
	keepScope    *store.MemoryItem
}

// newWrite builds the row a write inserts: its scope keys checked against the
// read scope and authz, its status, approval, confidence and expiry by who
// wrote it (§5.4's table).
func (s *service) newWrite(ctx context.Context, scope ReadScope, in writeInput) (store.MemoryWrite, error) {
	now := s.now()
	author := AuthorAgent
	switch {
	case in.keepAuthor != "":
		author = in.keepAuthor
	case in.byPerson:
		author = AuthorUser
	case in.source == SourceConsolidation:
		author = AuthorConsolidator
	case in.source == SourceImportFile:
		author = AuthorImport
	}
	it := &store.MemoryItem{
		ID: s.newID(), OwnerUserID: in.actor, Kind: string(in.kind), Subject: in.subject, Body: in.body,
		Tags: slices.Clone(in.tags), AuthorKind: string(author), UntrustedSource: in.untrusted,
		ValidFrom: in.validFrom, ValidTo: in.validTo, ContentHash: ContentHash(in.subject, in.body),
	}
	if it.Tags == nil {
		it.Tags = []string{}
	}
	ns := in.namespace
	it.Namespace = &ns
	if in.idempotencyKey != "" {
		k := in.idempotencyKey
		it.IdempotencyKey = &k
	}
	if in.keepScope != nil {
		k := in.keepScope
		it.Scope, it.OrgID, it.ProjectID, it.RepoKey = k.Scope, k.OrgID, k.ProjectID, k.RepoKey
	} else if err := s.placeWrite(ctx, scope, in, it); err != nil {
		return store.MemoryWrite{}, err
	}

	status := StatusActive
	switch {
	case in.untrusted:
		status = StatusCandidate
	case author == AuthorConsolidator:
		status = StatusCandidate
	case it.Scope == string(ScopeOrg) && !in.byPerson && in.keepApproved == nil:
		status = StatusCandidate
	}
	if in.byPerson && !in.untrusted {
		if it.Scope == string(ScopeOrg) {
			if err := canApproveOrg(ctx, in.actor, in.actor, *it.OrgID); err != nil {
				return store.MemoryWrite{}, err
			}
		}
		by := in.actor
		it.ApprovedBy, it.ApprovedAt = &by, &now
	}
	if k := in.keepApproved; k != nil && k.ApprovedBy != nil {
		it.ApprovedBy, it.ApprovedAt = k.ApprovedBy, k.ApprovedAt
	}
	// Moves preserve lifecycle independently of whether approval exists.
	if in.keepApproved != nil && in.keepScope != nil {
		status = Status(in.keepScope.Status)
	}
	it.Status = string(status)

	conf := ConfidenceAgent
	switch {
	case author == AuthorUser:
		conf = ConfidencePerson
	case author == AuthorConsolidator:
		conf = ConfidenceConsolidator
	case len(in.citations) > 0:
		conf = ConfidenceAgentCited
	}
	it.Confidence = &conf

	switch {
	case in.expiresAt != nil:
		e := *in.expiresAt
		it.ExpiresAt = &e
	case in.untrusted:
		e := now.Add(UntrustedFactTTL)
		it.ExpiresAt = &e
	case author != AuthorUser && !in.neverExpires:
		e := now.Add(AgentFactTTL)
		it.ExpiresAt = &e
	}

	cites := make([]*store.MemoryCitation, 0, len(in.citations))
	for _, c := range in.citations {
		ref, err := json.Marshal(c.Ref)
		if err != nil {
			return store.MemoryWrite{}, svcerr.InvalidArgument("a citation's ref must be JSON")
		}
		row := &store.MemoryCitation{ID: s.newID(), MemoryID: it.ID, RefKind: string(c.Kind), Ref: ref, Verification: "unverified"}
		if c.ContentHash != "" {
			h := c.ContentHash
			row.ContentHash = &h
		}
		cites = append(cites, row)
	}
	return store.MemoryWrite{Item: it, Citations: cites}, nil
}

// placeWrite sets a new fact's scope and scope keys: the narrowest correct
// scope when none is named (§3.2 rule 3), each checked against what the
// actor may write.
func (s *service) placeWrite(ctx context.Context, scope ReadScope, in writeInput, it *store.MemoryItem) error {
	sc := in.scope
	var project string
	if in.projectID != "" {
		project = in.projectID
	} else if in.chatID != "" {
		chat, err := store.GetChatRow(ctx, s.deps.DB, in.chatID)
		if err != nil {
			return err
		}
		project = chat.ProjectID
	}
	if sc == "" {
		switch {
		case in.kind == KindPreference || in.kind == KindFeedback:
			sc = ScopeUser
		case in.repoKey != "" && project != "":
			sc = ScopeRepo
		case project != "" && scope.HasProject(project):
			sc = ScopeProject
		default:
			sc = ScopeUser
		}
	}
	it.Scope = string(sc)
	switch sc {
	case ScopeUser:
		if !scope.Personal() {
			return svcerr.PermissionDenied("personal memory cannot be written from a chat another person can see")
		}
		// A preference travels everywhere personal; anything else learned in
		// an org stays read in that org (§3.2 rule 2).
		if org, ok := scope.PersonalOrg(); ok && in.kind != KindPreference {
			it.OrgID = &org
		}
	case ScopeProject, ScopeRepo:
		if project == "" || !scope.HasProject(project) {
			return svcerr.PermissionDenied("the project is not readable here")
		}
		p, err := store.GetProject(ctx, s.deps.DB, project)
		if err != nil {
			return err
		}
		if !authz.CanWriteProject(ctx, in.actor, p) {
			return svcerr.PermissionDenied("only a person who may change the project writes its memory")
		}
		it.ProjectID = &p.ID
		if sc == ScopeRepo {
			key := in.repoKey
			if key == "" && p.RemoteKey != nil {
				key = *p.RemoteKey
			}
			if key == "" {
				return svcerr.InvalidArgument("a repo fact names its repository (the project has no remote)")
			}
			it.RepoKey = &key
		}
	case ScopeOrg:
		org, err := s.orgOf(ctx, in.chatID, project)
		if err != nil {
			return err
		}
		if org == "" || !scope.HasOrg(org) {
			return svcerr.PermissionDenied("org memory is written in a chat of that org, by a live member")
		}
		it.OrgID = &org
	}
	return nil
}

func (s *service) orgOf(ctx context.Context, chatID, projectID string) (string, error) {
	if chatID != "" {
		chat, err := store.GetChatRow(ctx, s.deps.DB, chatID)
		if err != nil {
			return "", err
		}
		if chat.OrgID != nil {
			return *chat.OrgID, nil
		}
		return "", nil
	}
	if projectID != "" {
		p, err := store.GetProject(ctx, s.deps.DB, projectID)
		if err != nil {
			return "", err
		}
		if p.OrgID != nil {
			return *p.OrgID, nil
		}
	}
	return "", nil
}

func (s *service) sourceRow(kind SourceKind, chatID, threadID, messageID, runID, excerpt string) *store.MemorySource {
	src := &store.MemorySource{ID: s.newID(), SourceKind: string(kind)}
	set := func(v string) *string {
		if v == "" {
			return nil
		}
		return &v
	}
	src.ChatID, src.ThreadID, src.MessageID, src.RunID = set(chatID), set(threadID), set(messageID), set(runID)
	if excerpt = trimmed(excerpt); excerpt != "" {
		if r := []rune(excerpt); len(r) > MaxExcerptLen {
			excerpt = string(r[:MaxExcerptLen])
		}
		src.Excerpt = &excerpt
	}
	return src
}

// canApproveOrg is THE rule for who may make an org fact active (owner
// decision O1, the owner's rule): the fact's owner, as a person, or an owner
// or admin of the org (authz.RequireOrgAdmin, which refuses any credential
// but a person's). Admin-only publishing is this one predicate.
func canApproveOrg(ctx context.Context, actor, factOwner, orgID string) error {
	if authz.CanAccessPersonal(ctx, actor, factOwner) && authz.OrgMemberDenial(ctx, actor, orgID) == nil {
		return nil
	}
	if err := authz.RequireOrgAdmin(ctx, actor, orgID); err != nil {
		return ErrDenied
	}
	return nil
}

// Revise changes one fact (§6.1): confirm refreshes it; supersede and move
// write a new version and supersede the old one in one transaction (a move
// keeps its sources and citations); retire ends it; approve and reject are a
// person's decision on a candidate (an org proposal, an untrusted fact) or a
// promotion of an author-only fact. Retiring a retired fact, or approving an
// approved one, changes nothing.
func (s *service) Revise(ctx context.Context, req ReviseRequest) (*Memory, error) {
	if s.deps.DB == nil {
		return nil, ErrUnavailable
	}
	actor := trimmed(req.ActorUserID)
	if actor == "" || req.ID == "" {
		return nil, svcerr.InvalidArgument("actor_user_id and id are required")
	}
	src := req.Source
	if src == "" {
		src = SourceTool
		if req.ByPerson {
			src = SourceUserUI
		}
	}
	if !src.valid() {
		return nil, svcerr.InvalidArgument("unknown source")
	}
	r := reviser{s: s, actor: actor, chatID: req.ChatID, threadID: req.ThreadID, byPerson: req.ByPerson, source: src, via: src}
	if err := r.init(ctx); err != nil {
		return nil, err
	}
	old, err := store.GetMemoryItemScoped(ctx, s.deps.DB, r.all, req.ID)
	if err != nil {
		return nil, err
	}
	var row *store.MemoryItem
	switch req.Action {
	case ReviseConfirm:
		row, err = r.confirm(ctx, old, false)
	case ReviseRetire:
		row, err = r.end(ctx, old, StatusRetired)
	case ReviseReject:
		row, err = r.end(ctx, old, StatusRejected)
	case ReviseApprove:
		row, err = r.approve(ctx, old)
	case ReviseSupersede:
		row, err = r.supersede(ctx, old, req.NewSubject, req.NewBody)
	case ReviseMove:
		row, err = r.move(ctx, old, req.Namespace)
	default:
		return nil, svcerr.InvalidArgument("action is confirm, supersede, move, retire, approve or reject")
	}
	if err != nil {
		return nil, err
	}
	m := toMemory(row)
	if err := s.attachProvenance(ctx, r.all, []*Memory{m}); err != nil {
		return nil, err
	}
	return m, nil
}

// reviser applies one actor's changes to facts.
type reviser struct {
	s                *service
	actor            string
	chatID, threadID string
	byPerson         bool
	// source is the kind recorded on a new version's source row; via is
	// the surface the person acted through.
	source, via SourceKind
	scope       ReadScope // the context's scope, its read set as resolved
	all         ReadScope // the same, every namespace: an id is found wherever it is filed
	// unusedDays is the person's review threshold (a review "keep").
	unusedDays int
}

func (r *reviser) init(ctx context.Context) error {
	if !r.byPerson {
		settings, err := r.s.userSettings(ctx, r.actor)
		if err != nil {
			return err
		}
		if settings.Mode == ModeNoLearn {
			return ErrNotLearning
		}
	}
	scope, err := r.s.ScopeFor(ctx, ScopeRequest{ActorUserID: r.actor, ChatID: r.chatID, ThreadID: r.threadID})
	if err != nil {
		return err
	}
	r.scope, r.all = scope, scope.WithNamespaces(nil, true)
	return nil
}

// canRevise is who may supersede, move or retire a fact: its author; for a
// project or repo fact, whoever may change the project; for an org fact, an
// org owner or admin.
func (r *reviser) canRevise(ctx context.Context, m *store.MemoryItem) error {
	if authz.CanAccessPersonal(ctx, r.actor, m.OwnerUserID) {
		return nil
	}
	switch m.Scope {
	case string(ScopeProject), string(ScopeRepo):
		p, err := store.GetProject(ctx, r.s.deps.DB, deref(m.ProjectID))
		if err == nil && authz.CanWriteProject(ctx, r.actor, p) {
			return nil
		}
	case string(ScopeOrg):
		if authz.RequireOrgAdmin(ctx, r.actor, deref(m.OrgID)) == nil {
			return nil
		}
	}
	return ErrDenied
}

// canApprove is who may approve or reject a candidate, or promote an
// author-only fact: a person, never an agent. An org fact: canApproveOrg. An
// untrusted fact: its owner (an org one, also an org admin). A project or
// repo fact: its author or any person who can read the project (promotion
// only widens it to people who could already read the project), or an
// admin of its org. A personal fact: its owner.
func (r *reviser) canApprove(ctx context.Context, m *store.MemoryItem) error {
	if !r.byPerson {
		return svcerr.PermissionDenied("only a person approves memory")
	}
	owner := authz.CanAccessPersonal(ctx, r.actor, m.OwnerUserID)
	switch {
	case m.Scope == string(ScopeOrg):
		return canApproveOrg(ctx, r.actor, m.OwnerUserID, deref(m.OrgID))
	case m.UntrustedSource || m.Scope == string(ScopeUser):
		if owner {
			return nil
		}
	case owner:
		return nil
	default:
		p, err := store.GetProject(ctx, r.s.deps.DB, deref(m.ProjectID))
		if err != nil {
			return ErrDenied
		}
		if _, err := authz.ReadProjectAccess(authz.WithViewerReads(ctx), r.actor, p); err == nil {
			return nil
		}
		if p.OrgID != nil && authz.RequireOrgAdmin(ctx, r.actor, *p.OrgID) == nil {
			return nil
		}
	}
	return ErrDenied
}

func (r *reviser) confirm(ctx context.Context, m *store.MemoryItem, reviewed bool) (*store.MemoryItem, error) {
	if err := r.canRevise(ctx, m); err != nil {
		return nil, err
	}
	if agentPath(r.byPerson, r.source) && !r.scope.ReadsNamespace(deref(m.Namespace)) {
		return nil, svcerr.PermissionDenied("namespace is not one this run reads")
	}
	c := store.MemoryConfirm{Verified: !reviewed, Reviewed: reviewed, Used: !reviewed, ConfidenceDelta: ConfidenceConfirmStep}
	if m.AuthorKind != string(AuthorUser) && m.ExpiresAt != nil {
		e := r.s.now().Add(AgentFactTTL)
		c.SetExpires, c.ExpiresAt = true, &e
	}
	row, err := store.ConfirmMemoryItem(ctx, r.s.deps.DB, r.all, m.ID, c)
	return row, classify(err)
}

func (r *reviser) end(ctx context.Context, m *store.MemoryItem, to Status) (*store.MemoryItem, error) {
	from := []string{string(StatusCandidate), string(StatusActive)}
	if to == StatusRejected {
		if err := r.canApprove(ctx, m); err != nil {
			return nil, err
		}
		from = []string{string(StatusCandidate)}
	} else if err := r.canRevise(ctx, m); err != nil {
		return nil, err
	}
	if m.Status == string(to) || (to == StatusRetired && !slices.Contains(from, m.Status)) {
		return m, nil // already ended: a second click is harmless
	}
	row, _, err := store.SetMemoryItemStatus(ctx, r.s.deps.DB, r.all, m.ID, from, string(to))
	return row, classify(err)
}

func (r *reviser) approve(ctx context.Context, m *store.MemoryItem) (*store.MemoryItem, error) {
	if err := r.canApprove(ctx, m); err != nil {
		return nil, err
	}
	if m.Status == string(StatusActive) && m.ApprovedBy != nil {
		return m, nil
	}
	row, err := store.ApproveMemoryItem(ctx, r.s.deps.DB, r.all, m.ID, r.actor)
	return row, classify(err)
}

func (r *reviser) supersede(ctx context.Context, m *store.MemoryItem, subject, body string) (*store.MemoryItem, error) {
	if err := r.canRevise(ctx, m); err != nil {
		return nil, err
	}
	if subject = trimmed(subject); subject == "" {
		subject = m.Subject
	}
	if body = trimmed(body); body == "" {
		body = m.Body
	}
	if len(subject) > MaxSubjectLen || len(body) > MaxBodyLen {
		return nil, svcerr.InvalidArgument("subject is at most 200 characters and fact at most 2000")
	}
	writeScope := r.all
	if agentPath(r.byPerson, r.source) {
		writeScope = r.scope
		if !writeScope.ReadsNamespace(deref(m.Namespace)) {
			return nil, svcerr.PermissionDenied("namespace is not one this run reads")
		}
	}
	w, err := r.s.newWrite(ctx, writeScope, writeInput{
		actor: r.actor, namespace: deref(m.Namespace), kind: Kind(m.Kind), subject: subject, body: body, tags: m.Tags,
		byPerson: r.byPerson, source: r.source, untrusted: m.UntrustedSource && !r.byPerson,
		validFrom: m.ValidFrom, validTo: m.ValidTo, keepScope: m,
	})
	if err != nil {
		return nil, err
	}
	w.Source = r.s.sourceRow(r.source, r.chatID, r.threadID, "", "", "")
	row, err := store.SupersedeMemoryItem(ctx, r.s.deps.DB, writeScope, m.ID, w, false)
	return row, classify(err)
}

func (r *reviser) move(ctx context.Context, m *store.MemoryItem, ns string) (*store.MemoryItem, error) {
	if err := r.canRevise(ctx, m); err != nil {
		return nil, err
	}
	if !ValidNamespace(ns) {
		return nil, svcerr.InvalidArgument("namespace is lowercase letters, digits and '-', starting with a letter, at most 32")
	}
	if agentPath(r.byPerson, r.source) && !r.scope.ReadsNamespace(ns) {
		return nil, svcerr.PermissionDenied("namespace " + ns + " is not one this run reads")
	}
	if ns == deref(m.Namespace) {
		return m, nil
	}
	w, err := r.s.newWrite(ctx, r.all, writeInput{
		actor: r.actor, namespace: ns, kind: Kind(m.Kind), subject: m.Subject, body: m.Body, tags: m.Tags,
		byPerson: false, source: r.source, untrusted: m.UntrustedSource, validFrom: m.ValidFrom, validTo: m.ValidTo,
		expiresAt: m.ExpiresAt, neverExpires: m.ExpiresAt == nil, keepAuthor: AuthorKind(m.AuthorKind), keepApproved: m, keepScope: m,
	})
	if err != nil {
		return nil, err
	}
	conf := 0.0
	if m.Confidence != nil {
		conf = *m.Confidence
	}
	w.Item.Confidence = &conf
	row, err := store.SupersedeMemoryItem(ctx, r.s.deps.DB, r.all, m.ID, w, true)
	return row, classify(err)
}

// resolveFact applies a review decision on one fact.
func (r *reviser) resolveFact(ctx context.Context, kind ReviewKind, id string, req ResolveReviewRequest) (*ResolveReviewResult, error) {
	m, err := store.GetMemoryItemScoped(ctx, r.s.deps.DB, r.all, id)
	if err != nil {
		return nil, err
	}
	live := m.Status == string(StatusActive) || m.Status == string(StatusCandidate)
	if !live {
		return &ResolveReviewResult{Facts: []*Memory{toMemory(m)}}, nil
	}
	var row *store.MemoryItem
	switch req.Action {
	case ReviewKeep:
		if err := r.canRevise(ctx, m); err != nil {
			return nil, err
		}
		// Kept already: no longer an item of this kind, so nothing to do.
		if kind == ReviewUnused && m.LastReviewedAt != nil && m.LastReviewedAt.After(r.s.now().Add(-time.Duration(r.unusedDays)*24*time.Hour)) {
			return &ResolveReviewResult{Facts: []*Memory{toMemory(m)}}, nil
		}
		if kind == ReviewStaleCitation {
			ms := []*Memory{toMemory(m)}
			if err := r.s.attachCitations(ctx, r.all, ms); err != nil {
				return nil, err
			}
			if !slices.ContainsFunc(ms[0].Citations, func(c Citation) bool { return c.Verification == "stale" }) {
				return &ResolveReviewResult{Facts: ms}, nil
			}
		}
		if kind == ReviewStaleCitation {
			if err := store.MarkMemoryCitationsUnverifiable(ctx, r.s.deps.DB, r.all, m.ID); err != nil {
				return nil, err
			}
		}
		row, err = r.confirm(ctx, m, true)
	case ReviewRetire:
		row, err = r.end(ctx, m, StatusRetired)
	case ReviewReject:
		row, err = r.end(ctx, m, StatusRejected)
	case ReviewApprove:
		if m.ApprovedBy != nil && m.Status == string(StatusActive) {
			return &ResolveReviewResult{Facts: []*Memory{toMemory(m)}}, nil
		}
		row, err = r.approve(ctx, m)
	case ReviewEdit:
		row, err = r.supersede(ctx, m, req.NewSubject, req.NewBody)
		if err == nil && kind == ReviewProposal && row.Status == string(StatusCandidate) {
			row, err = r.approve(ctx, row)
		}
	}
	if err != nil {
		return nil, err
	}
	r.note(ctx, row.ID, req.ChatID)
	return &ResolveReviewResult{Facts: []*Memory{toMemory(row)}, Changed: true}, nil
}

// resolveFlag applies a review decision on a conflict or duplicate pair.
func (r *reviser) resolveFlag(ctx context.Context, kind ReviewKind, id string, req ResolveReviewRequest) (*ResolveReviewResult, error) {
	var result *ResolveReviewResult
	err := r.s.deps.DB.RunTransaction(ctx, orm.ReadCommitted, func(tx orm.Context) error {
		svc := *r.s
		svc.deps.DB = tx
		tr := *r
		tr.s = &svc
		// Serialize decisions before reading the flag or either fact.
		var locked string
		if err := tx.QueryRow(ctx, `SELECT id FROM memory_review_flags WHERE id = $1 FOR UPDATE`, id).Scan(&locked); err != nil {
			return err
		}
		var err error
		result, err = tr.resolveFlagLocked(ctx, kind, id, req)
		return err
	})
	return result, err
}

func (r *reviser) resolveFlagLocked(ctx context.Context, kind ReviewKind, id string, req ResolveReviewRequest) (*ResolveReviewResult, error) {
	f, err := store.GetMemoryReviewFlag(ctx, r.s.deps.DB, r.all, id)
	if err != nil {
		return nil, err
	}
	facts := func() ([]*Memory, error) {
		var out []*Memory
		for _, fid := range []string{f.AID, f.BID} {
			m, err := store.GetMemoryItemScoped(ctx, r.s.deps.DB, r.all, fid)
			if err != nil {
				return nil, err
			}
			out = append(out, toMemory(m))
		}
		return out, nil
	}
	if f.ResolvedAt != nil || f.Kind != string(kind) {
		ms, err := facts()
		return &ResolveReviewResult{Facts: ms}, err
	}
	a, err := store.GetMemoryItemScoped(ctx, r.s.deps.DB, r.all, f.AID)
	if err != nil {
		return nil, err
	}
	b, err := store.GetMemoryItemScoped(ctx, r.s.deps.DB, r.all, f.BID)
	if err != nil {
		return nil, err
	}
	// Resolving the flag itself changes shared review state, even when
	// KeepBoth leaves both facts untouched. Match the review listing rule.
	if !reviewable(ctx, r.all, a) && !reviewable(ctx, r.all, b) {
		return nil, ErrDenied
	}
	// Authorize every affected fact before making any change.
	var affected []*store.MemoryItem
	switch req.Action {
	case ReviewKeepA:
		affected = []*store.MemoryItem{b}
	case ReviewKeepB:
		affected = []*store.MemoryItem{a}
	case ReviewEdit, ReviewMerge:
		affected = []*store.MemoryItem{a, b}
	}
	for _, m := range affected {
		if err := r.canRevise(ctx, m); err != nil {
			return nil, err
		}
	}
	var resolution string
	switch req.Action {
	case ReviewKeepA:
		resolution = "retired_b"
		if err = r.retireLive(ctx, b); err == nil {
			err = r.noteAtomic(ctx, a.ID, req.ChatID)
		}
	case ReviewKeepB:
		resolution = "retired_a"
		if err = r.retireLive(ctx, a); err == nil {
			err = r.noteAtomic(ctx, b.ID, req.ChatID)
		}
	case ReviewKeepBoth:
		resolution = "kept_both"
	case ReviewEdit:
		resolution = "edited"
		var row *store.MemoryItem
		if row, err = r.supersede(ctx, a, req.NewSubject, req.NewBody); err == nil {
			if err = r.retireLive(ctx, b); err == nil {
				err = r.noteAtomic(ctx, row.ID, req.ChatID)
			}
		}
	case ReviewMerge:
		resolution = "merged"
		keep, drop := a, b
		if b.CreatedAt.Before(a.CreatedAt) {
			keep, drop = b, a
		}
		if err = r.canRevise(ctx, drop); err == nil {
			if err = store.MoveMemorySources(ctx, r.s.deps.DB, r.all, drop.ID, keep.ID); err == nil {
				if err = r.retireLive(ctx, drop); err == nil {
					err = r.noteAtomic(ctx, keep.ID, req.ChatID)
				}
			}
		}
	}
	if err != nil {
		return nil, err
	}
	if _, _, err := store.ResolveMemoryReviewFlag(ctx, r.s.deps.DB, r.all, f.ID, resolution); err != nil {
		return nil, err
	}
	ms, err := facts()
	return &ResolveReviewResult{Facts: ms, Changed: true}, err
}

// retireLive retires a fact that is still live; an ended one is left alone.
func (r *reviser) retireLive(ctx context.Context, m *store.MemoryItem) error {
	if m.Status != string(StatusActive) && m.Status != string(StatusCandidate) {
		return nil
	}
	_, err := r.end(ctx, m, StatusRetired)
	return err
}

func (r *reviser) noteAtomic(ctx context.Context, memoryID, chatID string) error {
	src := r.s.sourceRow(SourceReview, chatID, "", "", "", "")
	src.MemoryID = memoryID
	return store.AddMemorySource(ctx, r.s.deps.DB, r.all, src)
}

// note records a review decision as a source on the fact it kept or changed.
// It is provenance, so a failure to write it is logged, not returned: the
// decision itself has landed.
func (r *reviser) note(ctx context.Context, memoryID, chatID string) {
	src := r.s.sourceRow(SourceReview, chatID, "", "", "", "")
	src.MemoryID = memoryID
	if err := store.AddMemorySource(ctx, r.s.deps.DB, r.all, src); err != nil && r.s.deps.Logger != nil {
		r.s.deps.Logger.WarnContext(ctx, "memory: could not record a review decision's source", "memory_id", memoryID, "error", err)
	}
}

// classify maps a write the schema refused to the caller's error: a CHECK is
// bad input, a lost uniqueness race is AlreadyExists.
func classify(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrMemoryConflict):
		return err
	case orm.IsCheckViolation(err):
		return svcerr.InvalidArgument("memory refused by the schema: " + orm.ConstraintName(err))
	case orm.IsUniqueViolation(err):
		return svcerr.AlreadyExists("that memory already exists")
	}
	return err
}

// attachProvenance loads the citations and sources of ms.
func (s *service) attachProvenance(ctx context.Context, scope ReadScope, ms []*Memory) error {
	if err := s.attachCitations(ctx, scope, ms); err != nil {
		return err
	}
	if len(ms) == 0 {
		return nil
	}
	byID := map[string]*Memory{}
	ids := make([]string, 0, len(ms))
	for _, m := range ms {
		byID[m.ID] = m
		ids = append(ids, m.ID)
	}
	srcs, err := store.ListMemorySources(ctx, s.deps.DB, scope, ids)
	if err != nil {
		return err
	}
	for _, src := range srcs {
		if m := byID[src.MemoryID]; m != nil {
			m.Sources = append(m.Sources, Source{Kind: SourceKind(src.SourceKind), ChatID: deref(src.ChatID),
				ThreadID: deref(src.ThreadID), MessageID: deref(src.MessageID), RunID: deref(src.RunID),
				Excerpt: deref(src.Excerpt), CreatedAt: src.CreatedAt})
		}
	}
	return nil
}

func (s *service) attachCitations(ctx context.Context, scope ReadScope, ms []*Memory) error {
	if len(ms) == 0 {
		return nil
	}
	byID := map[string]*Memory{}
	ids := make([]string, 0, len(ms))
	for _, m := range ms {
		byID[m.ID] = m
		ids = append(ids, m.ID)
	}
	cites, err := store.ListMemoryCitations(ctx, s.deps.DB, scope, ids)
	if err != nil {
		return err
	}
	for _, c := range cites {
		m := byID[c.MemoryID]
		if m == nil {
			continue
		}
		var ref map[string]any
		_ = json.Unmarshal(c.Ref, &ref)
		m.Citations = append(m.Citations, Citation{Kind: CitationKind(c.RefKind), Ref: ref, ContentHash: deref(c.ContentHash),
			Verification: c.Verification, VerifiedAt: c.VerifiedAt})
	}
	return nil
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func toMemories(rows []*store.MemoryItem) []*Memory {
	out := make([]*Memory, 0, len(rows))
	for _, r := range rows {
		out = append(out, toMemory(r))
	}
	return out
}

func toMemory(r *store.MemoryItem) *Memory {
	m := &Memory{
		ID: r.ID, Scope: Scope(r.Scope), Namespace: NamespaceGeneral, OwnerUserID: r.OwnerUserID, OrgID: deref(r.OrgID),
		ProjectID: deref(r.ProjectID), RepoKey: deref(r.RepoKey), Kind: Kind(r.Kind), Subject: r.Subject, Body: r.Body,
		Tags: slices.Clone(r.Tags), Status: Status(r.Status), Pinned: r.Pinned, AuthorKind: AuthorKind(r.AuthorKind),
		ApprovedBy: deref(r.ApprovedBy), ApprovedAt: r.ApprovedAt, Untrusted: r.UntrustedSource, ValidFrom: r.ValidFrom,
		ValidTo: r.ValidTo, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, RetiredAt: r.RetiredAt,
		SupersededBy: deref(r.SupersededBy), ExpiresAt: r.ExpiresAt, LastUsedAt: r.LastUsedAt, UseCount: int(r.UseCount),
		LastVerifiedAt: r.LastVerifiedAt, LastReviewedAt: r.LastReviewedAt, ContentHash: r.ContentHash,
	}
	if r.Namespace != nil {
		m.Namespace = *r.Namespace
	}
	if r.Confidence != nil {
		m.Confidence = *r.Confidence
	}
	return m
}

func kindStrings(ks []Kind) []string {
	out := make([]string, 0, len(ks))
	for _, k := range ks {
		out = append(out, string(k))
	}
	return out
}

func scopeStrings(ss []Scope) []string {
	out := make([]string, 0, len(ss))
	for _, s := range ss {
		out = append(out, string(s))
	}
	return out
}
