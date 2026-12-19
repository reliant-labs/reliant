// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// An empty id is refused before any query, as the facade read it replaced did.
func TestReadsRefuseAnEmptyID(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	r := Of(repo)
	_, err := r.GetDaemon(context.Background(), "")
	require.EqualError(t, err, "daemon ID cannot be empty")
}

// A missing machine is NotFound, and a handle with no database fails every read.
func TestReadsMissingAndNoDatabase(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	_, err := Of(repo).GetDaemon(ctx, "no-such-daemon")
	require.True(t, svcerr.IsNotFound(err), "got %v", err)

	_, err = Reads{}.GetDaemon(ctx, "any")
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = WithRepo(nil).GetDaemon(ctx, "any")
	require.ErrorIs(t, err, ErrNoDatabase)
}

// The wrapped repository answers the machine read the facade no longer has.
func TestWithRepoReadsAMachine(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	require.NoError(t, Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: "d1", UserID: "u1"}))

	got, err := WithRepo(repo).GetDaemon(ctx, "d1")
	require.NoError(t, err)
	require.Equal(t, "u1", got.UserID)
}

// poolMethods are *db.Repo's methods a Repo does not carry: the pool, its
// lifecycle and the repository's own publisher. A Repo is a database handle
// (orm.Context) and the publisher it was built with, nothing more, so a
// consumer cannot close the pool or reach a session through it.
var poolMethods = map[string]bool{
	"BunDB": true, "Close": true, "DBTX": true, "InTx": true, "ORM": true, "Ping": true,
	"SQLConn": true, "SessionPool": true, "SetUpdatePublisher": true, "WithSessionPool": true,
}

// Every consumer that was handed a *db.Repo and is now handed a Repo chooses
// optional roles with interface assertions (store.(Iface)). Those answer the
// same as before exactly when the wrapper's method set holds every method of
// *db.Repo with the same signature, but for the pool's (poolMethods), which no
// production assertion names. So this is the whole proof: the wrapper loses
// only those, and what it adds is the reads the facade gave up.
func TestRepoKeepsTheWholeFacadeMethodSet(t *testing.T) {
	facade := reflect.ValueOf(&db.Repo{})
	wrapped := reflect.ValueOf(Repo{})
	ft := facade.Type()
	for i := 0; i < ft.NumMethod(); i++ {
		name := ft.Method(i).Name
		w := wrapped.MethodByName(name)
		if poolMethods[name] {
			require.False(t, w.IsValid(), "rowreads.Repo carries the pool method %s", name)
			continue
		}
		require.True(t, w.IsValid(), "rowreads.Repo lost the facade method %s", name)
		require.Equal(t, facade.Method(i).Type(), w.Type(), "rowreads.Repo changed the signature of %s", name)
	}
	for _, name := range []string{"GetDaemon", "ListReposByProject", "GetProject", "GetWorktree", "GetThread",
		"CreateRepo", "GetRepo", "GetRepoByProjectAndPath", "DeleteRepo", "SetRepoForgeApps", "ListRepoForgeAppsByProject",
		"ListReposHoldingForgeApp", "ListReposByProjects", "ListRepoForgeAppsByProjects",
		"GetWorkflowDraft", "GetWorkflowDraftBySlug", "GetWorkflowDraftsBySlugs",
		"CreateTriggerEvent", "GetTriggerEventByDedupe", "PriorTriggerFailures",
		"GetSettingValue", "CreateSetting", "GetSetting", "ListSettings", "ListSettingsByKey", "UpdateSetting", "DeleteSetting",
		"CreatePreset", "GetPresetBySlug", "GetPresetBySlugAndProject", "ListPresetsByTag", "UpdatePreset", "DeletePreset",
		"GetToolCall", "UpsertToolCall", "UpsertToolCallResult", "ListToolCallsByIDs", "ListToolCallsByMessageIDs", "ListLiveToolCallsByChat",
		"CreateProject", "ListProjectsByIDs", "GetProjectByPathAndUser", "GetProjectByRemoteURLAndUser", "AssignUnassignedOrg",
		"ListProjects", "UpdateProject", "SetProjectForgeName", "TouchProject", "DeleteProject", "EnsureGeneralChatProject",
		"UpsertProjectDaemon", "RecordObservedProjectDaemonInScope", "UpsertQueuedProjectDaemon", "MarkProjectDaemonInstalledInScope",
		"FailProjectDaemonInstallInScope", "SettleProjectDaemonFromNestedReposInScope", "RecordFailedProjectDaemonRestoreInScope",
		"ListProjectDaemonsForProject", "ListProjectDaemonsForProjects", "DeleteProjectDaemon",
		"EnsureMainWorktree", "CreateWorktree", "GetLiveWorktreeByName", "ListWorktreesByBranch", "ListFailedWorktreesForDaemon",
		"ListWorktrees", "ListWorktreesByIDs", "ListMainWorktreesForUser", "UpdateWorktree", "UpdateWorktreeCleanupMetadata",
		"MergeWorktreeCleanupMetadata", "AdoptWorktreeDaemon", "ArchiveWorktree", "UnarchiveWorktree", "GetLiveChatIDForWorktree",
		"ListWorktreeIDsWithRunningChat", "GetLiveBoundThreadRunForWorktree", "BeginCheckoutTeardown", "SettleCheckoutTeardown",
		"CreateContextWindow", "AllocateContextWindowSequence", "GetContextWindow", "GetLatestContextWindow",
		"GetContextWindowBySequence", "ListForkedThreadIDs", "GetMaxSequenceForThread", "SetCompactionSummaryMessage",
		"UpsertDaemon", "ApplyDaemonLifecycle", "SetDefaultDaemon", "ListDaemonsByUserID", "ListDaemonsByMachineFingerprint",
		"UpsertDaemonAttachment", "ListDaemonLocalModels", "SetDaemonStorageState", "GetDaemonStorageState", "ListDaemonStorageState",
		"DaemonLastSeenAt", "DeleteStaleDaemonAttachments", "IsDaemonAttached", "ClaimOfflineDaemon", "IsDaemonIDAttached",
		"ListAllDaemonAttachments", "ListFreshDaemonAttachmentsForUser", "ListAttachedDaemonIDsForUser",
		"GetUsableWorkflowBySlug", "ListUserPresetsByProject",
		"CreateStepExecution", "ListRunNodeExecutions", "GetStepExecutionsForChat", "GetBasicStepExecutionsForChat", "ListRuns",
		"SetString", "CreateAttachment", "GetAttachment", "GetAttachmentsByIDs",
		"ListVisibilityOverrides", "SetVisibilityOverride", "ListHiddenItemDefaults", "GetQuestionByID",
		"GetMessage", "ListMessages", "ListMessagesByIDs", "CountMessagesInChat", "CountMessagesInChatOutsideThread",
		"CountMessagesByContextWindow", "CountMessagesByContextWindowUpToSeq", "CountMessagesInThread", "GetEffectiveMessageCount",
		"ListRecentTranscriptMessagesInContextWindowBeforeSeq", "ListTranscriptSiblingMessagesInRange",
		"GetLatestMessageInThread", "ThreadAwaitsReply", "GetLatestMessageWithTokensInThread", "GetMessagesByContextWindow",
		"GetContentBlockByToolCallID", "ListContentBlocks", "ListContentBlocksForMessages", "ListContentBlocksByIDs",
		"GetThreadTokenCount", "GetContextUsage",
		"GetChat", "ChatPersonTurnAt", "ListPendingApprovalsByChat", "ResolveThreadAmbientMemoryExclusion",
		"CreateMessage", "CreateMessageOnce", "AllocateMessageOrder", "CreateNumberedMessage", "CreateContentBlock",
		"DeleteMessage", "SaveMessageAtomic", "SeedSeqCounterForFork",
		"CreateChat", "UpdateChat", "DeleteChat", "RecordChatPersonTurn", "UpdateChatState", "MoveChatToProject", "PinChatDaemonIfUnset",
		"SetChatAdopted", "SetChatDaemonBlocked", "SetChatQueuedForMachine", "QueueChatForMachine", "UpdateChatUnread"} {
		require.True(t, wrapped.MethodByName(name).IsValid(), "rowreads.Repo has no %s", name)
		require.False(t, facade.MethodByName(name).IsValid(), "the facade still has %s: delete it", name)
	}
}

// The saved-workflow reads the facade gave up are answered by the wrapper, the
// batch one included: launch.PrefetchWorkflowDrafts finds it only by asserting
// the store, so a wrapper without it would still compile and silently read
// every draft one at a time. Each read stays scoped to its user.
func TestRepoAnswersTheDraftReads(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Now().UTC()
	mine := &db.WorkflowDraft{ID: uuid.NewString(), UserID: "u1", Name: "Flow", Slug: "flow-" + uuid.NewString()[:8], Definition: "name: flow\n", Status: db.WorkflowDraftStatusComplete, CreatedAt: now, UpdatedAt: now, Version: 1}
	require.NoError(t, workflowdraftstest.New(t, repo).CreateWorkflowDraft(ctx, mine))

	type draftReads interface {
		GetWorkflowDraft(ctx context.Context, id string) (*db.WorkflowDraft, error)
		GetWorkflowDraftBySlug(ctx context.Context, userID, slug string) (*db.WorkflowDraft, error)
		GetWorkflowDraftsBySlugs(ctx context.Context, userID string, slugs []string) (*db.WorkflowDraftsBySlug, error)
		GetUsableWorkflowBySlug(ctx context.Context, userID, slug string) (*db.WorkflowDraft, error)
	}
	reads, ok := any(WithRepo(repo)).(draftReads)
	require.True(t, ok, "rowreads.Repo does not answer the draft reads")

	got, err := reads.GetWorkflowDraft(ctx, mine.ID)
	require.NoError(t, err)
	require.Equal(t, mine.Slug, got.Slug)
	got, err = reads.GetWorkflowDraftBySlug(ctx, "u1", mine.Slug)
	require.NoError(t, err)
	require.Equal(t, mine.ID, got.ID)
	got, err = reads.GetWorkflowDraftBySlug(ctx, "u2", mine.Slug)
	require.NoError(t, err)
	require.Nil(t, got, "another user's slug lookup")

	got, err = reads.GetUsableWorkflowBySlug(ctx, "u1", mine.Slug)
	require.NoError(t, err)
	require.Equal(t, mine.ID, got.ID)
	got, err = reads.GetUsableWorkflowBySlug(ctx, "u2", mine.Slug)
	require.NoError(t, err)
	require.Nil(t, got, "another user's runnable slug lookup")

	batch, err := reads.GetWorkflowDraftsBySlugs(ctx, "u1", []string{mine.Slug})
	require.NoError(t, err)
	got, err = batch.Draft(ctx, mine.Slug)
	require.NoError(t, err)
	require.Equal(t, mine.ID, got.ID)

	_, err = any(WithRepo(nil)).(draftReads).GetWorkflowDraftBySlug(ctx, "u1", mine.Slug)
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = any(WithRepo(nil)).(draftReads).GetUsableWorkflowBySlug(ctx, "u1", mine.Slug)
	require.ErrorIs(t, err, ErrNoDatabase)
}

// A setting round-trips through the reads: written, read by
// scope and by key pattern, rewritten, and deleted. The guards of the
// repository methods it replaces still refuse before any query, and a handle
// with no database fails every call.
func TestSettingRows(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)

	_, ok := r.GetSettingValue(ctx, "u1", "theme")
	require.False(t, ok)
	_, err := r.GetSetting(ctx, "u1", nil, "theme")
	require.True(t, svcerr.IsNotFound(err), "got %v", err)

	s := &db.Setting{ID: "s1", UserID: "u1", Key: "theme", Value: "dark", ValueType: "string"}
	require.NoError(t, r.CreateSetting(ctx, s))
	v, ok := r.GetSettingValue(ctx, "u1", "theme")
	require.True(t, ok)
	require.Equal(t, "dark", v)
	byKey, err := r.ListSettingsByKey(ctx, "u1", "the%")
	require.NoError(t, err)
	require.Len(t, byKey, 1)

	s.Value = "light"
	require.NoError(t, r.UpdateSetting(ctx, s))
	listed, err := r.ListSettings(ctx, "u1", nil)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Equal(t, "light", listed[0].Value)

	require.NoError(t, r.DeleteSetting(ctx, "s1"))
	_, ok = r.GetSettingValue(ctx, "u1", "theme")
	require.False(t, ok)

	require.EqualError(t, r.CreateSetting(ctx, &db.Setting{ID: "s2", Key: "k"}), "setting user_id cannot be empty")
	require.EqualError(t, r.UpdateSetting(ctx, &db.Setting{}), "setting ID cannot be empty")
	require.EqualError(t, r.DeleteSetting(ctx, ""), "setting ID cannot be empty")
	_, err = r.GetSetting(ctx, "", nil, "k")
	require.EqualError(t, err, "user_id cannot be empty")
	_, err = r.ListSettingsByKey(ctx, "u1", "")
	require.EqualError(t, err, "key pattern cannot be empty")

	require.ErrorIs(t, Reads{}.CreateSetting(ctx, s), ErrNoDatabase)
	_, err = Reads{}.ListSettings(ctx, "u1", nil)
	require.ErrorIs(t, err, ErrNoDatabase)
	_, ok = Reads{}.GetSettingValue(ctx, "u1", "theme")
	require.False(t, ok)
}

// A preset round-trips through the reads, globally and scoped to
// a project, and a handle with no database fails every call.
func TestPresetRows(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)
	project := "p1"

	saved, err := r.CreatePreset(ctx, &db.Preset{ID: "pr1", UserID: "u1", Name: "Fast", Slug: "fast", Tag: "agent", Params: map[string]interface{}{"model": "m"}})
	require.NoError(t, err)
	_, err = r.CreatePreset(ctx, &db.Preset{ID: "pr2", UserID: "u1", ProjectID: &project, Name: "Scoped", Slug: "fast", Tag: "agent", Params: map[string]interface{}{}})
	require.NoError(t, err)

	got, err := r.GetPresetBySlug(ctx, "u1", "fast")
	require.NoError(t, err)
	require.Equal(t, "pr1", got.ID)
	got, err = r.GetPresetBySlugAndProject(ctx, "u1", "fast", project)
	require.NoError(t, err)
	require.Equal(t, "pr2", got.ID)
	tagged, err := r.ListPresetsByTag(ctx, "u1", "agent", project)
	require.NoError(t, err)
	require.Len(t, tagged, 2)
	byProject, err := r.ListUserPresetsByProject(ctx, "u1", project)
	require.NoError(t, err)
	require.Len(t, byProject, 2)

	saved.Name = "Faster"
	updated, err := r.UpdatePreset(ctx, saved)
	require.NoError(t, err)
	require.Equal(t, "Faster", updated.Name)

	require.NoError(t, r.DeletePreset(ctx, "pr1"))
	_, err = r.GetPresetBySlug(ctx, "u1", "fast")
	require.True(t, svcerr.IsNotFound(err), "got %v", err)

	_, err = Reads{}.GetPresetBySlug(ctx, "u1", "fast")
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = Reads{}.ListUserPresetsByProject(ctx, "u1", project)
	require.ErrorIs(t, err, ErrNoDatabase)
	require.ErrorIs(t, Reads{}.DeletePreset(ctx, "pr2"), ErrNoDatabase)
}

// A user's settings are theirs alone: another user reading the same key,
// scope or key pattern through the reads gets none of them. The facade
// classified these reads personal (internal/authz userScopedReads); this pins
// the owner predicate they keep here.
func TestSettingRowsAreTheirOwnersOnly(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)
	project := "p1"

	require.NoError(t, r.CreateSetting(ctx, &db.Setting{ID: "s1", UserID: "owner", Key: "theme", Value: "dark", ValueType: "string"}))
	require.NoError(t, r.CreateSetting(ctx, &db.Setting{ID: "s2", UserID: "owner", ProjectID: &project, Key: "theme", Value: "light", ValueType: "string"}))

	_, err := r.GetSetting(ctx, "other", nil, "theme")
	require.True(t, svcerr.IsNotFound(err), "another user read the owner's setting: %v", err)
	_, err = r.GetSetting(ctx, "other", &project, "theme")
	require.True(t, svcerr.IsNotFound(err), "another user read the owner's project setting: %v", err)
	_, ok := r.GetSettingValue(ctx, "other", "theme")
	require.False(t, ok, "another user read the owner's setting value")
	listed, err := r.ListSettings(ctx, "other", nil)
	require.NoError(t, err)
	require.Empty(t, listed)
	listed, err = r.ListSettings(ctx, "other", &project)
	require.NoError(t, err)
	require.Empty(t, listed)
	byKey, err := r.ListSettingsByKey(ctx, "other", "%")
	require.NoError(t, err)
	require.Empty(t, byKey)

	// The owner still reads both, so the empty answers above are the owner
	// predicate, not missing rows.
	byKey, err = r.ListSettingsByKey(ctx, "owner", "%")
	require.NoError(t, err)
	require.Len(t, byKey, 2)
}

// A user's presets are theirs alone: another user resolving the same slug,
// globally or in the same project, or listing the project's tag, gets none
// of them.
func TestPresetRowsAreTheirOwnersOnly(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)
	project := "p1"

	_, err := r.CreatePreset(ctx, &db.Preset{ID: "pr1", UserID: "owner", Name: "Fast", Slug: "fast", Tag: "agent", Params: map[string]interface{}{}})
	require.NoError(t, err)
	_, err = r.CreatePreset(ctx, &db.Preset{ID: "pr2", UserID: "owner", ProjectID: &project, Name: "Scoped", Slug: "fast", Tag: "agent", Params: map[string]interface{}{}})
	require.NoError(t, err)

	_, err = r.GetPresetBySlug(ctx, "other", "fast")
	require.True(t, svcerr.IsNotFound(err), "another user read the owner's preset: %v", err)
	_, err = r.GetPresetBySlugAndProject(ctx, "other", "fast", project)
	require.True(t, svcerr.IsNotFound(err), "another user read the owner's project preset: %v", err)
	tagged, err := r.ListPresetsByTag(ctx, "other", "agent", project)
	require.NoError(t, err)
	require.Empty(t, tagged)
	byProject, err := r.ListUserPresetsByProject(ctx, "other", project)
	require.NoError(t, err)
	require.Empty(t, byProject)

	tagged, err = r.ListPresetsByTag(ctx, "owner", "agent", project)
	require.NoError(t, err)
	require.Len(t, tagged, 2)
}

// A missing tool call is NotFound, an empty id is refused before any query,
// and a handle with no database fails the tool-call reads and writes alike.
func TestToolCallRows(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	_, err := Of(repo).GetToolCall(ctx, "toolu_missing")
	require.True(t, svcerr.IsNotFound(err), "got %v", err)
	_, err = Of(repo).GetToolCall(ctx, "")
	require.EqualError(t, err, "tool call ID cannot be empty")

	_, err = Reads{}.GetToolCall(ctx, "any")
	require.ErrorIs(t, err, ErrNoDatabase)
	require.ErrorIs(t, Reads{}.UpsertToolCall(ctx, &db.ToolCall{ID: "any", ChatID: "c"}), ErrNoDatabase)
	require.ErrorIs(t, Reads{}.UpsertToolCallResult(ctx, "c", &db.ToolCallResult{ToolCallID: "any"}), ErrNoDatabase)
	_, err = Reads{}.ListToolCallsByIDs(ctx, []string{"any"})
	require.ErrorIs(t, err, ErrNoDatabase)
}
