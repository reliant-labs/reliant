// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/machinecatalog"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflow/closuredigest"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

const closureLeaf = "name: %s\napiVersion: v2\nentry: [x]\nnodes:\n  - id: x\n    type: save_message\n    args: {role: assistant, content: hi}\n"

// A run records a closure digest of its root and every workflow it runs, in
// the same row as the rest of its source: the digest is stable for one pin,
// follows an edit to a child, and is empty (not wrong) for a root that runs
// a workflow chosen at run time.
func TestLoadWorkflowActivity_RootLoadRecordsAClosureDigest(t *testing.T) {
	t.Parallel()

	repo := db.NewTestRepo(t)
	defer repo.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	userID := "user-" + uuid.NewString()
	projectID := "project-" + uuid.NewString()
	cicd := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: cicd, UserID: userID}))
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: userID, Name: "labs", Path: t.TempDir(),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))

	root := func(comment string) string {
		return "# " + comment + "\nname: release\napiVersion: v2\nentry: [s]\nnodes:\n" +
			"  - id: s\n    type: workflow\n    ref: step\n" +
			"  - id: b\n    type: workflow\n    ref: builtin://agent\n" + "edges:\n  - from: s\n    default: b\n"
	}
	dynamic := "name: dyn\napiVersion: v2\ninputs:\n  flow: {type: string, default: step}\nentry: [s]\nnodes:\n  - id: s\n    type: workflow\n    ref: \"{{ inputs.flow }}\"\n"
	push := func(rootYAML, stepYAML string) {
		t.Helper()
		wj, err := projectconfig.EncodeCatalogJSON([]projectconfig.StoredWorkflow{
			{Slug: "release", Name: "release", RelativePath: ".reliant/workflows/release.yaml", YAMLContent: rootYAML},
			{Slug: "dyn", Name: "dyn", RelativePath: ".reliant/workflows/dyn.yaml", YAMLContent: dynamic},
			{Slug: "step", Name: "step", RelativePath: ".reliant/workflows/step.yaml", YAMLContent: stepYAML},
		})
		require.NoError(t, err)
		db.HoldProjectOnMachineForTest(t, repo, projectID, cicd)
		_, err = machinecatalog.NewFromORM(repo.ORM(), repo).SyncProjectConfigSnapshot(ctx, &db.ProjectConfigRecord{
			ProjectID: projectID, DaemonID: cicd, ProjectWorkflowsJSON: wj, PushedAt: time.Now().UTC(),
		}, true, nil)
		require.NoError(t, err)
	}
	step := func(v string) string { return strings.Replace(closureLeaf, "%s", "step", 1) + "# " + v + "\n" }
	push(root("v1"), step("v1"))

	chatID := "chat-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID: chatID, UserID: userID, ProjectID: projectID, Title: "run",
		State: db.ChatStateIdle, ActiveDaemonID: &cicd,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	loads := NewLoadWorkflowActivity(catalogpintest.Repo(t, repo), workspaceRowsOf(repo)).WithSources(store.NewWorkflowExtStore(repo.ORM()))
	statuses := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, repo)))
	start := func(ref, pin string) (*LoadWorkflowOutput, *db.RunWorkflowSource) {
		t.Helper()
		out, err := loads.Execute(ctx, LoadWorkflowInput{ChatID: chatID, WorkflowName: ref, CatalogPin: pin, Root: true})
		require.NoError(t, err)
		runID := uuid.NewString()
		_, err = statuses.Execute(ctx, WorkflowStatusInput{
			ChatID: chatID, WorkflowID: runID, WorkflowName: ref, Status: "started", Thread: runID,
			WorkflowSource: out.WorkflowSource,
		})
		require.NoError(t, err)
		recorded, err := readRunSource(ctx, repo, runID)
		require.NoError(t, err)
		require.NotNil(t, recorded)
		return out, recorded
	}

	first, recorded := start("release", "")
	digest := recorded.Root.ClosureDigest
	require.True(t, strings.HasPrefix(digest, closuredigest.Prefix), "recorded on the run: %q", digest)
	assert.Equal(t, first.WorkflowSource.Root.ClosureDigest, digest)

	// Stable: a second start of the same catalog, and a successor that
	// carries the run's pin after the machine pushed a new child.
	_, again := start("release", "")
	assert.Equal(t, digest, again.Root.ClosureDigest, "the same catalog, the same digest")
	push(root("v1"), step("v2"))
	_, pinned := start("release", first.CatalogPin)
	assert.Equal(t, digest, pinned.Root.ClosureDigest, "a pinned successor keeps the closure the run started with")

	// An edit to a child, which leaves the root's own text alone, is a new
	// closure when a run starts afresh.
	_, edited := start("release", "")
	assert.Equal(t, first.WorkflowSource.Root.ContentHash, edited.Root.ContentHash, "the root's own hash did not move")
	assert.NotEqual(t, digest, edited.Root.ClosureDigest, "a changed child changes the closure digest")

	// The root enters by the exact bytes the server parsed and ran: an edit
	// to a comment, which the parsed (re-marshaled) definition drops,
	// still changes the digest.
	push(root("v2"), step("v2"))
	commentOnly, commentRec := start("release", "")
	assert.NotEqual(t, edited.Root.ClosureDigest, commentRec.Root.ClosureDigest, "the digest hashes the authored bytes")
	assert.Equal(t, projectconfig.DefinitionHash([]byte(root("v2"))), commentRec.Root.ContentHash)
	assert.NotContains(t, string(commentOnly.YAML), "# v2", "the executed YAML is the re-marshaled one; the digest does not read it")

	// A root that runs a workflow chosen at run time has no digest, and its
	// run still starts and records the rest of its source.
	_, dyn := start("dyn", "")
	assert.Empty(t, dyn.Root.ClosureDigest)
	assert.Equal(t, "dyn", dyn.Root.Ref)
	assert.NotEmpty(t, dyn.CatalogPin)

}

// With no project there is no pin, so nothing freezes the children: a root
// that runs a builtin still has a digest (builtin children enter by ref), and
// one that runs an account workflow has none, since that workflow could
// change under the run.
func TestLoadWorkflowActivity_UnpinnedRootDigestsOnlyBuiltinChildren(t *testing.T) {
	t.Parallel()
	const withBuiltin = "name: a\napiVersion: v2\nentry: [s]\nnodes:\n  - id: s\n    type: workflow\n    ref: builtin://agent\n"
	const withAccount = "name: b\napiVersion: v2\nentry: [s]\nnodes:\n  - id: s\n    type: workflow\n    ref: kid\n"
	kid := "name: kid\n" + strings.SplitN(closureLeaf, "\n", 2)[1]
	chat := &db.Chat{ID: "c", UserID: "u"}
	store := withChatLoadWorkflow{GetChatFunc: func(context.Context, string) (*db.Chat, error) { return chat, nil }, MockLoadWorkflowStore: &MockLoadWorkflowStore{
		GetUsableWorkflowBySlugFunc: func(_ context.Context, _, slug string) (*db.WorkflowDraft, error) {
			switch slug {
			case "a":
				return &db.WorkflowDraft{Definition: withBuiltin}, nil
			case "b":
				return &db.WorkflowDraft{Definition: withAccount}, nil
			case "kid":
				return &db.WorkflowDraft{Definition: kid}, nil
			}
			return nil, nil
		},
		GetWorkflowDraftBySlugFunc: func(context.Context, string, string) (*db.WorkflowDraft, error) { return nil, nil },
	}}
	loads := NewLoadWorkflowActivity(store, &MockProjectWorktreeReader{})
	digest := func(ref string) string {
		out, err := loads.Execute(context.Background(), LoadWorkflowInput{ChatID: "c", WorkflowName: ref, Root: true})
		require.NoError(t, err)
		require.NotNil(t, out.WorkflowSource)
		return out.WorkflowSource.Root.ClosureDigest
	}
	assert.True(t, strings.HasPrefix(digest("a"), closuredigest.Prefix))
	assert.Empty(t, digest("b"))
}

// The account workflow a run's root resolves to has a digest too, and a
// project file of the same bytes at another source is another principal.
func TestLoadWorkflowActivity_AccountRootHasAClosureDigest(t *testing.T) {
	t.Parallel()

	repo := db.NewTestRepo(t)
	defer repo.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	userID := "user-" + uuid.NewString()
	projectID := "project-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: userID, Name: "labs", Path: t.TempDir(),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	chatID := "chat-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID: chatID, UserID: userID, ProjectID: projectID, Title: "run", State: db.ChatStateIdle,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	child := "name: kid\n" + strings.SplitN(closureLeaf, "\n", 2)[1]
	parent := "name: sync\napiVersion: v2\nentry: [s]\nnodes:\n  - id: s\n    type: workflow\n    ref: kid\n"
	create := func(name, def string) *db.WorkflowDraft {
		d := &db.WorkflowDraft{
			ID: uuid.NewString(), UserID: userID, Name: name, Slug: name, Version: 1, Definition: def,
			Status: db.WorkflowDraftStatusComplete, CreatedAt: now, UpdatedAt: now,
		}
		require.NoError(t, workflowdraftstest.New(t, repo).CreateWorkflowDraft(ctx, d))
		return d
	}
	create("kid", child)
	create("sync", parent)

	loads := NewLoadWorkflowActivity(catalogpintest.Repo(t, repo), workspaceRowsOf(repo)).WithSources(store.NewWorkflowExtStore(repo.ORM()))
	digestOf := func() string {
		out, err := loads.Execute(ctx, LoadWorkflowInput{ChatID: chatID, WorkflowName: "sync", Root: true})
		require.NoError(t, err)
		require.Equal(t, "user", out.WorkflowSource.Root.Source)
		return out.WorkflowSource.Root.ClosureDigest
	}
	before := digestOf()
	require.True(t, strings.HasPrefix(before, closuredigest.Prefix))
	assert.Equal(t, before, digestOf())

	kid, err := workflowdraftstest.New(t, repo).GetWorkflowDraftBySlug(ctx, userID, "kid")
	require.NoError(t, err)
	kid.Definition += "# edited\n"
	require.NoError(t, workflowdraftstest.New(t, repo).UpdateWorkflowDraft(ctx, kid))
	assert.NotEqual(t, before, digestOf(), "an edit to an account child changes the digest of the account root")
}

// The project's presets are part of the closure of a workflow that chooses
// one, as the run's pin froze them: editing one changes the digest of an
// agent workflow, not of one with no agent, and a later push does not reach a
// run pinned before it.
func TestLoadWorkflowActivity_ClosureDigestCoversPinnedProjectPresets(t *testing.T) {
	t.Parallel()

	repo := db.NewTestRepo(t)
	defer repo.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	userID := "user-" + uuid.NewString()
	projectID := "project-" + uuid.NewString()
	cicd := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: cicd, UserID: userID}))
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: userID, Name: "labs", Path: t.TempDir(),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	agent := "name: agent\napiVersion: v2\nentry: [s]\nnodes:\n  - id: s\n    type: workflow\n    ref: step\n    presets: {default: impl}\n"
	plain := "name: plain\napiVersion: v2\nentry: [s]\nnodes:\n  - id: s\n    type: workflow\n    ref: step\n"
	step := "name: step\n" + strings.SplitN(closureLeaf, "\n", 2)[1]
	push := func(presets ...projectconfig.StoredPreset) {
		t.Helper()
		wj, err := projectconfig.EncodeCatalogJSON([]projectconfig.StoredWorkflow{
			{Slug: "agent", Name: "agent", RelativePath: ".reliant/workflows/agent.yaml", YAMLContent: agent},
			{Slug: "plain", Name: "plain", RelativePath: ".reliant/workflows/plain.yaml", YAMLContent: plain},
			{Slug: "step", Name: "step", RelativePath: ".reliant/workflows/step.yaml", YAMLContent: step},
		})
		require.NoError(t, err)
		pj, err := projectconfig.EncodeCatalogJSON(presets)
		require.NoError(t, err)
		db.HoldProjectOnMachineForTest(t, repo, projectID, cicd)
		_, err = machinecatalog.NewFromORM(repo.ORM(), repo).SyncProjectConfigSnapshot(ctx, &db.ProjectConfigRecord{
			ProjectID: projectID, DaemonID: cicd, ProjectWorkflowsJSON: wj, ProjectPresetsJSON: pj, PushedAt: time.Now().UTC(),
		}, true, nil)
		require.NoError(t, err)
	}
	preset := func(name, model string) projectconfig.StoredPreset {
		return projectconfig.StoredPreset{Name: name, RelativePath: ".reliant/presets/" + name + ".yaml", YAMLContent: "name: " + name + "\nparams:\n  model: " + model + "\n"}
	}
	push(preset("impl", "a"))

	chatID := "chat-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID: chatID, UserID: userID, ProjectID: projectID, Title: "run",
		State: db.ChatStateIdle, ActiveDaemonID: &cicd,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	loads := NewLoadWorkflowActivity(catalogpintest.Repo(t, repo), workspaceRowsOf(repo)).WithSources(store.NewWorkflowExtStore(repo.ORM()))
	start := func(ref, pin string) (string, string) {
		t.Helper()
		out, err := loads.Execute(ctx, LoadWorkflowInput{ChatID: chatID, WorkflowName: ref, CatalogPin: pin, Root: true})
		require.NoError(t, err)
		return out.WorkflowSource.Root.ClosureDigest, out.CatalogPin
	}

	agentV1, pin := start("agent", "")
	plainV1, _ := start("plain", "")
	require.NotEmpty(t, agentV1)
	require.NotEmpty(t, plainV1)

	push(preset("impl", "b"))
	agentV2, _ := start("agent", "")
	plainV2, _ := start("plain", "")
	assert.NotEqual(t, agentV1, agentV2, "editing a project preset changes an agent workflow's digest")
	assert.Equal(t, plainV1, plainV2, "a workflow that chooses no preset is unaffected")

	pinned, _ := start("agent", pin)
	assert.Equal(t, agentV1, pinned, "a run pinned before the push keeps the presets it started with")

	push(preset("impl", "b"), preset("review", "c"))
	agentV3, _ := start("agent", "")
	assert.NotEqual(t, agentV2, agentV3, "a preset added to the project is part of the set")

	// Builtin presets are by name: no project presets, no entry.
	push()
	noPresets, _ := start("agent", "")
	assert.NotEmpty(t, noPresets)
	assert.NotEqual(t, agentV1, noPresets)
}

// A source that cannot be fully described (the store cannot read the run's
// pinned catalog) is still sent, with no closure digest, so that recording it
// overwrites whatever digest the row held rather than leaving it standing.
func TestLoadWorkflowActivity_UndescribableSourceStillClearsTheDigest(t *testing.T) {
	t.Parallel()
	const root = "name: a\napiVersion: v2\nentry: [s]\nnodes:\n  - id: s\n    type: workflow\n    ref: builtin://agent\n"
	chat := &db.Chat{ID: "c", UserID: "u"}
	describeReads := 0
	store := withChatLoadWorkflow{GetChatFunc: func(context.Context, string) (*db.Chat, error) { return chat, nil }, MockLoadWorkflowStore: &MockLoadWorkflowStore{
		GetUsableWorkflowBySlugFunc: func(context.Context, string, string) (*db.WorkflowDraft, error) {
			return &db.WorkflowDraft{Definition: root}, nil
		},
		GetWorkflowDraftBySlugFunc: func(context.Context, string, string) (*db.WorkflowDraft, error) { return nil, nil },
		GetPinnedProjectCatalogFunc: func(context.Context, string) (*db.PinnedCatalog, bool, error) {
			describeReads++
			return nil, false, errors.New("catalog store down")
		},
	}}
	loads := NewLoadWorkflowActivity(store, &MockProjectWorktreeReader{})
	out, err := loads.Execute(context.Background(), LoadWorkflowInput{ChatID: "c", WorkflowName: "a", CatalogPin: "pin", Root: true})
	require.NoError(t, err)
	require.Equal(t, 1, describeReads, "the source could not be described")
	require.NotNil(t, out.WorkflowSource, "the source is sent even though it could not be fully described")
	assert.Equal(t, "a", out.WorkflowSource.Root.Ref)
	assert.Empty(t, out.WorkflowSource.Root.ClosureDigest, "no digest is sent for a source that could not be described")
}
