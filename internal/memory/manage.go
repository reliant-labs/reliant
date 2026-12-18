// Copyright (c) 2026 Reliant Labs

package memory

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/store"
)

// What the Memory page ("what Reliant knows about me", MEMORY_DESIGN.md §5.5)
// needs beyond recall, list and revise: one fact with its history, erasing a
// fact, forgetting a chat, the namespace switcher and the switches. Every
// read of a fact goes through ScopeFor, as everywhere else in this package.

// FactDetail is one fact and the versions it replaced, newest first.
type FactDetail struct {
	Memory  *Memory
	History []*Memory
}

// DeleteRequest erases a fact.
type DeleteRequest struct {
	ActorUserID string
	ID          string
	// ByPerson: the caller is a person (an app session). Only a person
	// erases memory.
	ByPerson bool
}

// ForgetChatRequest retires what was learned in one chat.
type ForgetChatRequest struct {
	ActorUserID string
	ChatID      string
	ByPerson    bool
}

// ForgetChatResult is what ForgetChat did.
type ForgetChatResult struct {
	// Retired are the facts it retired.
	Retired []string
	// Kept counts facts learned in the chat the actor may not change.
	Kept int
}

// NamespaceCount is one namespace of the switcher.
type NamespaceCount struct {
	BuiltinNamespace
	Builtin bool
	// Count is how many live facts the actor may see in it.
	Count int
}

// SettingsUpdate changes a person's own switches; nil keeps a value.
type SettingsUpdate struct {
	Mode          *Mode
	ReviewEnabled *bool
	ReviewWeekday *time.Weekday
	UnusedDays    *int
	MaxItems      *int
}

// OrgSettings is an org's memory settings as one member sees them.
type OrgSettings struct {
	OrgID             string
	ShareLearnedFacts bool
	UpdatedBy         string
	UpdatedAt         *time.Time
	// CanEdit: the member may change them (an owner or admin, as a person).
	CanEdit bool
}

// ownSurfaces is the actor's own surfaces (no chat) in every namespace: the
// Memory page's view.
func (s *service) ownSurfaces(ctx context.Context, actor string) (ReadScope, error) {
	scope, err := s.ScopeFor(ctx, ScopeRequest{ActorUserID: actor})
	if err != nil {
		return ReadScope{}, err
	}
	return scope.WithNamespaces(nil, true), nil
}

// GetMemory reads one fact actorUserID may see on their own surfaces, in any
// status, with the versions it replaced (as far as they may see them).
// Retiring or superseding never erases a fact, so a retired fact still reads.
// One they may not see is NotFound.
func (s *service) GetMemory(ctx context.Context, actorUserID, id string) (*FactDetail, error) {
	if s.deps.DB == nil {
		return nil, ErrUnavailable
	}
	if trimmed(id) == "" {
		return nil, svcerr.InvalidArgument("id is required")
	}
	scope, err := s.ownSurfaces(ctx, trimmed(actorUserID))
	if err != nil {
		return nil, err
	}
	rows, err := store.ListMemoryLineage(ctx, s.deps.DB, scope, id)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 || rows[0].ID != id {
		return nil, svcerr.NotFound("memory")
	}
	ms := toMemories(rows)
	if err := s.attachProvenance(ctx, scope, ms); err != nil {
		return nil, err
	}
	return &FactDetail{Memory: ms[0], History: ms[1:]}, nil
}

// DeleteMemory erases a fact for good (§5.5 "hard delete"): every version of
// it the actor wrote, with their sources and citations; another author's
// version stays. Only the fact's author erases it, and only as a person.
// Anyone else who may change it retires it instead (Revise), which keeps its
// history. It returns how many versions went.
func (s *service) DeleteMemory(ctx context.Context, req DeleteRequest) (int, error) {
	if s.deps.DB == nil {
		return 0, ErrUnavailable
	}
	if !req.ByPerson {
		return 0, svcerr.PermissionDenied("only a person deletes memory")
	}
	actor := trimmed(req.ActorUserID)
	scope, err := s.ownSurfaces(ctx, actor)
	if err != nil {
		return 0, err
	}
	m, err := store.GetMemoryItemScoped(ctx, s.deps.DB, scope, req.ID)
	if err != nil {
		return 0, err
	}
	if !authz.CanAccessPersonal(ctx, actor, m.OwnerUserID) {
		return 0, svcerr.PermissionDenied("only its author deletes a fact; retire it instead")
	}
	n, err := store.DeleteMemoryLineage(ctx, s.deps.DB, scope, m.ID)
	return int(n), err
}

// ForgetChat retires every live fact learned in chatID that the actor may
// change (§5.5 "forget everything learned from this chat"). History is kept;
// facts other people own are left as they are and counted. The actor must be
// able to read the chat (ScopeFor fails closed), and be a person.
func (s *service) ForgetChat(ctx context.Context, req ForgetChatRequest) (*ForgetChatResult, error) {
	if s.deps.DB == nil {
		return nil, ErrUnavailable
	}
	if !req.ByPerson {
		return nil, svcerr.PermissionDenied("only a person forgets memory")
	}
	actor, chatID := trimmed(req.ActorUserID), trimmed(req.ChatID)
	if chatID == "" {
		return nil, svcerr.InvalidArgument("chat_id is required")
	}
	if _, err := s.ScopeFor(ctx, ScopeRequest{ActorUserID: actor, ChatID: chatID}); err != nil {
		return nil, err
	}
	scope, err := s.ScopeFor(ctx, ScopeRequest{ActorUserID: actor})
	if err != nil {
		return nil, err
	}
	r := reviser{s: s, actor: actor, chatID: chatID, byPerson: true, source: SourceUserUI, via: SourceUserUI,
		scope: scope, all: scope.WithNamespaces(nil, true)}
	out := &ForgetChatResult{}
	var afterCreatedAt time.Time
	var afterID string
	for {
		rows, err := store.ListMemoryItemsLearnedInChat(ctx, s.deps.DB, r.all, chatID, afterCreatedAt, afterID)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			break
		}
		last := rows[len(rows)-1]
		afterCreatedAt, afterID = last.CreatedAt, last.ID
		for _, m := range rows {
			if r.canRevise(ctx, m) != nil {
				out.Kept++
				continue
			}
			if _, err := r.end(ctx, m, StatusRetired); err != nil {
				// Another change ended it first: it is no longer live either way.
				if errors.Is(err, store.ErrMemoryConflict) {
					continue
				}
				return nil, err
			}
			out.Retired = append(out.Retired, m.ID)
		}
	}
	return out, nil
}

// ListNamespaces is the Memory page's switcher: every built-in namespace in
// the registry's order, then each custom namespace holding a live fact the
// actor may see, by name, each with its count.
func (s *service) ListNamespaces(ctx context.Context, actorUserID string) ([]NamespaceCount, error) {
	if s.deps.DB == nil {
		return nil, ErrUnavailable
	}
	scope, err := s.ownSurfaces(ctx, trimmed(actorUserID))
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	if !scope.Empty() {
		rows, err := store.CountMemoryNamespaces(ctx, s.deps.DB, scope)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			counts[r.Namespace] = r.Count
		}
	}
	builtins := BuiltinNamespaces()
	out := make([]NamespaceCount, 0, len(builtins)+len(counts))
	for _, b := range builtins {
		out = append(out, NamespaceCount{BuiltinNamespace: b, Builtin: true, Count: counts[b.Name]})
	}
	var custom []string
	for ns, n := range counts {
		if n > 0 && !IsBuiltinNamespace(ns) {
			custom = append(custom, ns)
		}
	}
	slices.Sort(custom)
	for _, ns := range custom {
		out = append(out, NamespaceCount{BuiltinNamespace: BuiltinNamespace{Name: ns, DisplayName: ns}, Count: counts[ns]})
	}
	return out, nil
}

// GetSettings is actorUserID's own memory switches; with no choice made,
// memory is on (owner ruling: on by default).
func (s *service) GetSettings(ctx context.Context, actorUserID string) (UserSettings, error) {
	if s.deps.DB == nil {
		return UserSettings{}, ErrUnavailable
	}
	actor := trimmed(actorUserID)
	if actor == "" {
		return UserSettings{}, svcerr.InvalidArgument("actor_user_id is required")
	}
	return s.userSettings(ctx, actor)
}

// UpdateSettings changes actorUserID's own switches and returns them. The
// row is written through the actor's own scope, so only the person it
// belongs to changes it; with memory off the scope is empty but still names
// them, so memory can be turned back on.
func (s *service) UpdateSettings(ctx context.Context, actorUserID string, u SettingsUpdate) (UserSettings, error) {
	if s.deps.DB == nil {
		return UserSettings{}, ErrUnavailable
	}
	w := store.MemoryUserSettingsWrite{ReviewEnabled: u.ReviewEnabled, UnusedDays: u.UnusedDays, MaxItems: u.MaxItems}
	if u.Mode != nil {
		switch *u.Mode {
		case ModeOn, ModeOff, ModeNoLearn:
		default:
			return UserSettings{}, svcerr.InvalidArgument("mode is on, off or no_learn")
		}
		m := string(*u.Mode)
		w.Mode = &m
	}
	if u.ReviewWeekday != nil {
		if *u.ReviewWeekday < time.Sunday || *u.ReviewWeekday > time.Saturday {
			return UserSettings{}, svcerr.InvalidArgument("review_weekday is 0 (Sunday) to 6")
		}
		d := int(*u.ReviewWeekday)
		w.ReviewWeekday = &d
	}
	if u.UnusedDays != nil && (*u.UnusedDays < 7 || *u.UnusedDays > 365) {
		return UserSettings{}, svcerr.InvalidArgument("review_unused_days is 7 to 365")
	}
	if u.MaxItems != nil && (*u.MaxItems < 1 || *u.MaxItems > 25) {
		return UserSettings{}, svcerr.InvalidArgument("review_max_items is 1 to 25")
	}
	scope, err := s.ScopeFor(ctx, ScopeRequest{ActorUserID: actorUserID})
	if err != nil {
		return UserSettings{}, err
	}
	if err := store.SetMemoryUserSettings(ctx, s.deps.DB, scope, w); err != nil {
		return UserSettings{}, err
	}
	return s.userSettings(ctx, scope.Actor())
}

// GetOrgSettings is orgID's memory settings, for a live member of it; anyone
// else gets NotFound, so an org id tells nothing to an outsider.
func (s *service) GetOrgSettings(ctx context.Context, actorUserID, orgID string) (*OrgSettings, error) {
	if s.deps.DB == nil {
		return nil, ErrUnavailable
	}
	actor := trimmed(actorUserID)
	if actor == "" || orgID == "" {
		return nil, svcerr.InvalidArgument("actor_user_id and org_id are required")
	}
	if authz.OrgMemberDenial(ctx, actor, orgID) != nil {
		return nil, svcerr.NotFound("organization")
	}
	out := &OrgSettings{OrgID: orgID, ShareLearnedFacts: true, CanEdit: authz.RequireOrgAdmin(ctx, actor, orgID) == nil}
	row, err := store.GetMemoryOrgSettingByID(ctx, s.deps.DB, orgID)
	switch {
	case svcerr.IsNotFound(err):
		return out, nil
	case err != nil:
		return nil, err
	}
	if row.ShareLearnedFacts != nil {
		out.ShareLearnedFacts = *row.ShareLearnedFacts
	}
	out.UpdatedBy = row.UpdatedBy
	at := row.UpdatedAt
	out.UpdatedAt = &at
	return out, nil
}

// UpdateOrgSettings sets orgID's "Share learned project facts with the team"
// (§3.2): an owner or admin of the org, as a person (authz.RequireOrgAdmin).
// It applies at read time to facts already written: this process at once,
// every other within ShareSettingCacheTTL.
func (s *service) UpdateOrgSettings(ctx context.Context, actorUserID, orgID string, shareLearned bool) (*OrgSettings, error) {
	if s.deps.DB == nil {
		return nil, ErrUnavailable
	}
	actor := trimmed(actorUserID)
	if actor == "" || orgID == "" {
		return nil, svcerr.InvalidArgument("actor_user_id and org_id are required")
	}
	if authz.OrgMemberDenial(ctx, actor, orgID) != nil {
		return nil, svcerr.NotFound("organization")
	}
	if authz.RequireOrgAdmin(ctx, actor, orgID) != nil {
		return nil, svcerr.PermissionDenied("only an owner or admin of the organization, signed in to the app, changes its memory settings")
	}
	if err := store.SetMemoryShareLearnedFacts(ctx, s.deps.DB, orgID, shareLearned, actor); err != nil {
		return nil, err
	}
	s.shares.mu.Lock()
	delete(s.shares.answers, orgID)
	s.shares.mu.Unlock()
	return s.GetOrgSettings(ctx, actor, orgID)
}
