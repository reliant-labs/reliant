// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// The scope of an LLM call (org-provider-accounts §4.1) is decided at the
// activity edge, from the chat row, its agent.start_run lineage and whether a
// person has taken a turn in it, and reaches every account read the call
// makes. Every trigger predates the unattended-funding stamp (P11), so an
// unattended run may still draw on every source (UnattendedAnySource).

// attendanceStore is an in-memory AttendanceStore.
type attendanceStore struct {
	chats   map[string]*db.Chat
	parents map[string]string // agent.start_run chat -> parent_chat_id
	turns   map[string]time.Time
	// stamps is each trigger's unattended funding; a trigger not named reads
	// as one that predates the stamp (NULL).
	stamps     map[string]core.UnattendedFunding
	triggerErr error // returned by GetTrigger when set
	err        error // returned by every read when set
	// authors is each chat's latest human turn (LatestHumanTurnAuthor): a
	// member's id, or "" for the owner's own message; a chat not named has
	// none. authorErr fails that read.
	authors   map[string]string
	authorErr error
}

func (s *attendanceStore) LatestHumanTurnAuthor(_ context.Context, chatID string) (string, bool, error) {
	if s.err != nil {
		return "", false, s.err
	}
	if s.authorErr != nil {
		return "", false, s.authorErr
	}
	author, ok := s.authors[chatID]
	return author, ok, nil
}

func (s *attendanceStore) GetTrigger(_ context.Context, id string) (*core.Trigger, error) {
	if s.err != nil {
		return nil, s.err
	}
	if s.triggerErr != nil {
		return nil, s.triggerErr
	}
	return &core.Trigger{ID: id, UnattendedFunding: s.stamps[id]}, nil
}

func (s *attendanceStore) GetChat(_ context.Context, id string) (*db.Chat, error) {
	if s.err != nil {
		return nil, s.err
	}
	if c, ok := s.chats[id]; ok {
		return c, nil
	}
	return nil, errors.New("chat not found")
}

func (s *attendanceStore) GetTriggerEventByChat(_ context.Context, kind core.TriggerEventKind, chatID string) (*core.TriggerEvent, error) {
	if s.err != nil {
		return nil, s.err
	}
	parent, ok := s.parents[chatID]
	if !ok || kind != core.TriggerEventKindAgentStartRun {
		return nil, core.ErrTriggerEventNotFound
	}
	return &core.TriggerEvent{Kind: kind, ChatID: &chatID, Payload: map[string]any{"parent_chat_id": parent}}, nil
}

func (s *attendanceStore) ChatPersonTurnAt(_ context.Context, chatID string) (*time.Time, error) {
	if s.err != nil {
		return nil, s.err
	}
	if at, ok := s.turns[chatID]; ok {
		return &at, nil
	}
	return nil, nil
}

func chatOf(id, kind string, trigger *string) *db.Chat {
	return &db.Chat{ID: id, UserID: "u1", OrgID: strPtr("o1"), LaunchKind: kind, TriggerID: trigger}
}

// storedOrigin is c with the origin its row holds.
func storedOrigin(c *db.Chat, origin core.ChatOrigin) *db.Chat {
	c.Origin = origin
	return c
}

func TestChatAttendance(t *testing.T) {
	const apiStarted = "a run started through the API names no parent and fails closed"
	scheduled := string(core.TriggerEventKindSchedule)
	started := string(core.TriggerEventKindAgentStartRun)
	for _, tc := range []struct {
		name  string
		chat  *db.Chat
		store *attendanceStore
		want  attendanceVerdict
	}{
		{"a person's chat is attended", chatOf("c", string(core.TriggerEventKindChatStart), nil), nil, verdictAttended},
		{"Run now of a workflow is attended", chatOf("c", string(core.TriggerEventKindManualRun), nil), nil, verdictAttended},
		{"a branch, or a chat that predates launch events, is attended", storedOrigin(chatOf("c", "", nil), core.ChatOriginUser), nil, verdictAttended},
		{"a call for no stored chat is attended", chatOf("c", "", nil), nil, verdictAttended},
		{"an automation's run whose launch event is gone is unattended",
			storedOrigin(chatOf("c", "", nil), core.ChatOriginAutomation), &attendanceStore{}, verdictUnattended},
		{"I2: one a person took a turn in is attended",
			storedOrigin(chatOf("c", "", nil), core.ChatOriginAutomation), &attendanceStore{turns: map[string]time.Time{"c": time.Now()}}, verdictAttended},
		{"an agent-started run whose launch event is gone fails closed",
			storedOrigin(chatOf("c", "", nil), core.ChatOriginAgent), &attendanceStore{}, verdictUnknown},
		{"a command-line run whose launch event is gone is attended", storedOrigin(chatOf("c", "", nil), core.ChatOriginCLI), nil, verdictAttended},
		{"a kind this build does not know is its stored origin's, an automation's",
			storedOrigin(chatOf("c", "added.later", nil), core.ChatOriginAutomation), &attendanceStore{}, verdictUnattended},
		{"a kind this build does not know is its stored origin's, a person's",
			storedOrigin(chatOf("c", "added.later", nil), core.ChatOriginUser), &attendanceStore{}, verdictAttended},
		{"a known kind decides before the stored origin",
			storedOrigin(chatOf("c", scheduled, strPtr("t1")), core.ChatOriginUser), &attendanceStore{}, verdictUnattended},
		{"a trigger's run whose trigger was deleted is still unattended", chatOf("c", scheduled, nil), &attendanceStore{}, verdictUnattended},
		{"a scheduled trigger's run is unattended", chatOf("c", scheduled, strPtr("t1")), &attendanceStore{}, verdictUnattended},
		{"a webhook trigger's run is unattended",
			chatOf("c", string(core.TriggerEventKindWebhook), strPtr("t1")), &attendanceStore{}, verdictUnattended},
		{"I2: a trigger's chat a person took a turn in is attended",
			chatOf("c", scheduled, strPtr("t1")), &attendanceStore{turns: map[string]time.Time{"c": time.Now()}}, verdictAttended},
		{"I1: a run a person's chat started is attended",
			chatOf("child", started, nil), &attendanceStore{
				chats:   map[string]*db.Chat{"root": chatOf("root", string(core.TriggerEventKindChatStart), nil)},
				parents: map[string]string{"child": "root"},
			}, verdictAttended},
		{"I1: a run a trigger's run started is unattended, at any depth",
			chatOf("grandchild", started, nil), &attendanceStore{
				chats: map[string]*db.Chat{
					"child": chatOf("child", started, nil),
					"root":  chatOf("root", scheduled, strPtr("t1")),
				},
				parents: map[string]string{"grandchild": "child", "child": "root"},
			}, verdictUnattended},
		{"I1+I2: a sub-agent of a trigger's chat a person took a turn in is attended",
			chatOf("child", started, nil), &attendanceStore{
				chats:   map[string]*db.Chat{"root": chatOf("root", scheduled, strPtr("t1"))},
				parents: map[string]string{"child": "root"},
				turns:   map[string]time.Time{"root": time.Now()},
			}, verdictAttended},
		{"an agent-started run with no launch event fails closed",
			chatOf("child", started, nil), &attendanceStore{}, verdictUnknown},
		{apiStarted,
			chatOf("child", started, nil), &attendanceStore{parents: map[string]string{"child": ""}}, verdictUnknown},
		{"an agent-started run whose parent is gone fails closed",
			chatOf("child", started, nil), &attendanceStore{parents: map[string]string{"child": "gone"}}, verdictUnknown},
		{"a lineage cycle fails closed",
			chatOf("a", started, nil), &attendanceStore{
				chats:   map[string]*db.Chat{"a": chatOf("a", started, nil), "b": chatOf("b", started, nil)},
				parents: map[string]string{"a": "b", "b": "a"},
			}, verdictUnknown},
		{"a failed read fails closed",
			chatOf("c", scheduled, strPtr("t1")), &attendanceStore{err: errors.New("db down")}, verdictUnknown},
		{"no store fails closed", chatOf("c", scheduled, strPtr("t1")), nil, verdictUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var store AttendanceStore
			var trig AttendanceTriggers
			if tc.store != nil {
				store, trig = tc.store, tc.store
			}
			assert.Equal(t, tc.want, chatAttended(context.Background(), store, trig, tc.chat))
			who := chatAttendance(context.Background(), store, trig, tc.chat)
			assert.Equal(t, tc.want == verdictAttended, who.attended)
			chats := Attendance{Store: store, Triggers: trig}
			assert.Equal(t, tc.want != verdictAttended, chats.ChatUnattended(context.Background(), tc.chat))
			assert.Equal(t, tc.want != verdictAttended && tc.name != apiStarted, chats.AutomationsChat(context.Background(), tc.chat),
				"whoever started a run through the API can be asked; nobody else who attends no chat can")
			// A deleted trigger has no stamp to read: the org's sources only.
			triggerGone := tc.chat.TriggerID == nil && tc.chat.LaunchKind != string(core.TriggerEventKindAgentStartRun)
			assert.Equal(t, tc.want == verdictUnattended && !triggerGone, who.anySource,
				"a resolved automation spends what its NULL stamp allows (I4); an undecided run, or one whose trigger is gone, the org's only")
		})
	}
	t.Run("no chat is the person's own", func(t *testing.T) {
		assert.Equal(t, "", chatOrgID(nil))
		assert.True(t, chatAttendance(context.Background(), nil, nil, nil).attended)
	})
}

// A call that answers a chat member's message draws on org-funded accounts
// only (control-plane docs/design/chat-collaboration.md §5.3 rule 2): from the
// member's message to the owner's next one, through the chat's agent-started
// runs, failing closed, and whoever launched the run.
func TestChatAttendance_CollaboratorSpan(t *testing.T) {
	personal := string(core.TriggerEventKindChatStart)
	started := string(core.TriggerEventKindAgentStartRun)
	scheduled := string(core.TriggerEventKindSchedule)
	for _, tc := range []struct {
		name  string
		chat  *db.Chat
		store *attendanceStore
		want  bool
	}{
		{"a chat nobody else wrote in is the owner's", chatOf("c", personal, nil), &attendanceStore{}, false},
		{"the owner's latest message is the owner's", chatOf("c", personal, nil),
			&attendanceStore{authors: map[string]string{"c": ""}}, false},
		{"a member's latest message opens the span", chatOf("c", personal, nil),
			&attendanceStore{authors: map[string]string{"c": "dana"}}, true},
		{"the owner's id as the author is the owner's", chatOf("c", personal, nil),
			&attendanceStore{authors: map[string]string{"c": "u1"}}, false},
		{"an unreadable author fails closed", chatOf("c", personal, nil),
			&attendanceStore{authorErr: errors.New("db down")}, true},
		{"a chat in no org has no members", &db.Chat{ID: "c", UserID: "u1", LaunchKind: personal},
			&attendanceStore{authors: map[string]string{"c": "dana"}}, false},
		{"a run an agent started in a member's span is in it",
			chatOf("child", started, nil), &attendanceStore{
				chats:   map[string]*db.Chat{"root": chatOf("root", personal, nil)},
				parents: map[string]string{"child": "root"},
				authors: map[string]string{"root": "dana"},
			}, true},
		{"a run an agent started after the owner spoke is not",
			chatOf("child", started, nil), &attendanceStore{
				chats:   map[string]*db.Chat{"root": chatOf("root", personal, nil)},
				parents: map[string]string{"child": "root"},
				authors: map[string]string{"root": ""},
			}, false},
		{"a member's message in an automation's chat is the org's too",
			chatOf("c", scheduled, strPtr("t1")), &attendanceStore{authors: map[string]string{"c": "dana"}}, true},
		{"B4: an agent-started run whose owner spoke in it is theirs, whatever its parent's span",
			chatOf("child", started, nil), &attendanceStore{
				chats:   map[string]*db.Chat{"root": chatOf("root", personal, nil)},
				parents: map[string]string{"child": "root"},
				authors: map[string]string{"root": "dana", "child": ""},
			}, false},
		{"an agent-started run whose member spoke in it is in their span, whatever its parent's",
			chatOf("child", started, nil), &attendanceStore{
				chats:   map[string]*db.Chat{"root": chatOf("root", personal, nil)},
				parents: map[string]string{"child": "root"},
				authors: map[string]string{"root": "", "child": "dana"},
			}, true},
		{"an agent-started run that names no parent fails closed",
			chatOf("child", started, nil), &attendanceStore{
				parents: map[string]string{"child": ""},
			}, true},
		{"so does one whose launch event is gone", storedOrigin(chatOf("child", "", nil), core.ChatOriginAgent), &attendanceStore{}, true},
		{"an automation's run whose launch event is gone is in no span", storedOrigin(chatOf("c", "", nil), core.ChatOriginAutomation), &attendanceStore{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			who := chatAttendance(context.Background(), tc.store, tc.store, tc.chat)
			assert.Equal(t, tc.want, who.collaborator)
			if tc.want {
				assert.False(t, who.anySource, "a member's span never spends any source")
				spec := llmCallSpec{UserID: "u1", OrgID: chatOrgID(tc.chat), Attended: who.attended, UnattendedAnySource: who.anySource, Collaborator: who.collaborator}
				assert.True(t, spec.scope().OrgFundedOnly(), "a member's span draws on org-funded accounts only")
			}
		})
	}

	t.Run("the owner's own next message ends the span", func(t *testing.T) {
		store := &attendanceStore{authors: map[string]string{"c": "dana"}}
		chat := chatOf("c", personal, nil)
		require.True(t, chatAttendance(context.Background(), store, store, chat).collaborator)
		store.authors["c"] = ""
		who := chatAttendance(context.Background(), store, store, chat)
		assert.False(t, who.collaborator)
		assert.True(t, who.attended)
	})
}

func TestLLMCallSpecScope(t *testing.T) {
	assert.Equal(t, drivers.PersonalScope("u1"), llmCallSpec{UserID: "u1"}.scope(), "no org: the personal scope, attended")
	assert.Equal(t, drivers.PersonalScope("u1"), llmCallSpec{UserID: "u1", Attended: false}.scope(), "no org stays attended")
	assert.Equal(t, drivers.Scope{UserID: "u1", OrgID: "o1"}, llmCallSpec{UserID: "u1", OrgID: "o1"}.scope())
	member := llmCallSpec{UserID: "u1", OrgID: "o1", Attended: true, Collaborator: true}.scope()
	assert.True(t, member.OrgFundedOnly(), "a member's span is org-funded only")
	assert.True(t, member.Attended, "and stays attended: org policy and tools treat the owner's chat as a person's")
}

// scopeRecorder records the scope of every account read of a call.
type scopeRecorder struct {
	mu     sync.Mutex
	scopes []drivers.Scope
}

func (r *scopeRecorder) record(s drivers.Scope) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.scopes = append(r.scopes, s)
}

func (r *scopeRecorder) all() []drivers.Scope {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]drivers.Scope(nil), r.scopes...)
}

func recordLookups(t *testing.T, avail models.AvailableDrivers) *scopeRecorder {
	t.Helper()
	rec := &scopeRecorder{}
	orig := lookupAvailableDrivers
	lookupAvailableDrivers = func(_ context.Context, s drivers.Scope) (models.AvailableDrivers, error) {
		rec.record(s)
		return avail, nil
	}
	t.Cleanup(func() { lookupAvailableDrivers = orig })
	return rec
}

// The registry's candidates and the default-account fallback read the same
// scope: the fallback can never pick from a different set than resolution.
func TestResolveLLMCall_EveryAccountReadTakesTheSpecsScope(t *testing.T) {
	want := drivers.Scope{UserID: "u1", OrgID: "o1", Attended: false}
	lookups := recordLookups(t, driversWith(apiKeyAccount("a", "alice@acme.com", 0)))
	captured := &capturedDriverOptions{}
	orig := drivers.GetDriver
	drivers.GetDriver = captureDriverOptionsResolver(captured)
	t.Cleanup(func() { drivers.GetDriver = orig })

	_, err := resolveLLMCall(context.Background(), nil, llmCallSpec{
		UserID: "u1", OrgID: "o1", Attended: false, SessionID: "s",
		Selector: models.ModelSelector{ID: "claude-4.5-haiku@anthropic"},
	})
	require.NoError(t, err)
	require.NotEmpty(t, lookups.all())
	for _, s := range lookups.all() {
		assert.Equal(t, want, s, "resolution reads the run's scope")
	}
	assert.Equal(t, want, captured.Scope, "the default-account fallback reads the same scope")
}

// Compaction is served in the chat's scope, as its turns are.
func TestCompaction_ReadsTheChatsScope(t *testing.T) {
	lookups := recordLookups(t, driversWith(claudeAccount("a", "alice@acme.com", 0)))
	chat := &db.Chat{ID: "chat-1", UserID: "u1", OrgID: strPtr("o1"), LaunchKind: string(core.TriggerEventKindSchedule), TriggerID: strPtr("t1")}
	_, _ = summarizeAfter(t, newRoutingEnv(t).routing, chat, "thread-1", turnOn(&reliantv1.ModelSelector{Id: routeModel}), RuntimeContext{})
	require.NotEmpty(t, lookups.all())
	for _, s := range lookups.all() {
		assert.Equal(t, drivers.Scope{UserID: "u1", OrgID: "o1", Attended: false}, s)
	}
}

// A chat's title is resolved in the chat's scope; a title for no chat in the
// person's own.
func TestGenerateTitle_ResolvesInTheChatsScope(t *testing.T) {
	lookups := recordLookups(t, driversWith(apiKeyAccount("a", "alice@acme.com", 0)))
	orig := drivers.GetDriver
	drivers.GetDriver = captureDriverOptionsResolver(&capturedDriverOptions{})
	t.Cleanup(func() { drivers.GetDriver = orig })
	activity := NewGenerateTitleActivity(nil, nil, nil)

	chat := &db.Chat{ID: "c1", UserID: "u1", OrgID: strPtr("o1"), LaunchKind: string(core.TriggerEventKindChatStart)}
	_, _ = activity.generateTitleForChat(context.Background(), chat, "rename the billing page")
	require.NotEmpty(t, lookups.all())
	assert.Equal(t, drivers.Scope{UserID: "u1", OrgID: "o1", Attended: true}, lookups.all()[0])

	lookups.mu.Lock()
	lookups.scopes = nil
	lookups.mu.Unlock()
	_, _ = activity.generateTitle(context.Background(), "u1", "rename the billing page")
	require.NotEmpty(t, lookups.all())
	assert.Equal(t, drivers.PersonalScope("u1"), lookups.all()[0])
}

// The failover's alternative is chosen from the scope the refused call was
// routed over.
func TestFallbackModel_ReadsTheCallsScope(t *testing.T) {
	lookups := recordLookups(t, models.AvailableDrivers{})
	want := drivers.Scope{UserID: "u1", OrgID: "o1", Attended: true}
	(&AccountRouting{}).fallbackModel(context.Background(), usageLimitContext{
		Scope: want, Driver: "claude", Policy: types.FailoverPolicy{FallbackModel: "gpt-5.5@codex"},
	})
	assert.Equal(t, []drivers.Scope{want}, lookups.all())
}

// personalOnlyStore is an AvailabilityStore holding one of the person's own
// API keys and nothing of any org's.
type personalOnlyStore struct{}

func (personalOnlyStore) ListProviderAccountsWithSecrets(context.Context, string) ([]core.AccountWithSecrets, error) {
	return []core.AccountWithSecrets{{
		ProviderAccount: core.ProviderAccount{ID: "mine", UserID: "u1", OwnerKind: core.AccountOwnerUser, Provider: "anthropic", AuthKind: core.AuthKindAPIKey},
		Secrets:         core.AccountSecrets{Secret: "sk-mine"},
	}}, nil
}
func (personalOnlyStore) ListAccountLimits(context.Context, string) (map[string]core.LimitState, error) {
	return nil, nil
}
func (personalOnlyStore) ListOwnedProviderAccountsWithSecrets(context.Context, core.AccountOwner) ([]core.AccountWithSecrets, error) {
	return nil, nil
}
func (personalOnlyStore) ListOwnedAccountLimits(context.Context, core.AccountOwner) (map[string]core.LimitState, error) {
	return nil, nil
}
func (personalOnlyStore) ListMemberAccountGrants(context.Context, string, string) (map[string]time.Time, error) {
	return nil, nil
}

// What each verdict lets a call spend, through the loader every scope goes
// through: an undecided run never reaches the person's own account; a
// resolved automation (no stamp yet, I4) and an attended run do.
func TestChatAttendance_UndecidedRunNeverSpendsThePersonsOwnAccount(t *testing.T) {
	trigger := chatOf("c", string(core.TriggerEventKindSchedule), strPtr("t1"))
	for _, tc := range []struct {
		name     string
		store    AttendanceStore
		personal bool
	}{
		{"undecided: the turn read failed", &attendanceStore{err: errors.New("db down")}, false},
		{"undecided: no store", nil, false},
		{"resolved automation, before P11's stamp", &attendanceStore{}, true},
		{"attended: the person took a turn", &attendanceStore{turns: map[string]time.Time{"c": time.Now()}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var trig AttendanceTriggers
			if as, ok := tc.store.(*attendanceStore); ok {
				trig = as
			}
			who := chatAttendance(context.Background(), tc.store, trig, trigger)
			scope := llmCallSpec{UserID: "u1", OrgID: "o1", Attended: who.attended, UnattendedAnySource: who.anySource}.scope()
			avail, err := drivers.BuildAvailableDrivers(context.Background(), personalOnlyStore{}, scope)
			require.NoError(t, err)
			if tc.personal {
				assert.Len(t, avail.Accounts["anthropic"], 1, "the person's own account serves")
			} else {
				assert.Empty(t, avail.Accounts["anthropic"], "the person's own account is refused")
				assert.True(t, scope.OrgFundedOnly())
			}
		})
	}
}

// A resolved unattended run spends what its trigger's stamp allows (§11.3,
// I4): every source for "any" and for a trigger that predates the stamp, the
// org's own for "org_only", and the org's own when the trigger cannot be read.
// An agent-started run follows its lineage root's trigger.
func TestChatAttendance_UnattendedRunFollowsTheTriggersStamp(t *testing.T) {
	scheduled := string(core.TriggerEventKindSchedule)
	started := string(core.TriggerEventKindAgentStartRun)
	for _, tc := range []struct {
		name  string
		chat  *db.Chat
		store *attendanceStore
		any   bool
	}{
		{"a trigger that predates the stamp (NULL) keeps every source", chatOf("c", scheduled, strPtr("t1")), &attendanceStore{}, true},
		{"a trigger stamped any keeps every source", chatOf("c", scheduled, strPtr("t1")),
			&attendanceStore{stamps: map[string]core.UnattendedFunding{"t1": core.UnattendedFundingAny}}, true},
		{"a trigger stamped org_only spends the org's own only", chatOf("c", scheduled, strPtr("t1")),
			&attendanceStore{stamps: map[string]core.UnattendedFunding{"t1": core.UnattendedFundingOrgOnly}}, false},
		{"a trigger that cannot be read spends the org's own only", chatOf("c", scheduled, strPtr("t1")),
			&attendanceStore{triggerErr: errors.New("db down")}, false},
		{"a trigger deleted since it fired spends the org's own only", chatOf("c", scheduled, nil), &attendanceStore{}, false},
		{"an agent-started run follows its root trigger's org_only", chatOf("child", started, nil), &attendanceStore{
			chats:   map[string]*db.Chat{"root": chatOf("root", scheduled, strPtr("t1"))},
			parents: map[string]string{"child": "root"},
			stamps:  map[string]core.UnattendedFunding{"t1": core.UnattendedFundingOrgOnly},
		}, false},
		{"an agent-started run follows its root trigger's any", chatOf("child", started, nil), &attendanceStore{
			chats:   map[string]*db.Chat{"root": chatOf("root", scheduled, strPtr("t1"))},
			parents: map[string]string{"child": "root"},
			stamps:  map[string]core.UnattendedFunding{"t1": core.UnattendedFundingAny},
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			who := chatAttendance(context.Background(), tc.store, tc.store, tc.chat)
			assert.False(t, who.attended)
			assert.Equal(t, tc.any, who.anySource)
			scope := llmCallSpec{UserID: "u1", OrgID: "o1", Attended: who.attended, UnattendedAnySource: who.anySource}.scope()
			avail, err := drivers.BuildAvailableDrivers(context.Background(), personalOnlyStore{}, scope)
			require.NoError(t, err)
			if tc.any {
				assert.Len(t, avail.Accounts["anthropic"], 1, "the owner's own account serves, as today")
			} else {
				assert.Empty(t, avail.Accounts["anthropic"], "never the owner's own account")
			}
		})
	}
}
