// Copyright (c) 2026 Reliant Labs

package tools

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/chatattach"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/llm/drivers/imagegen"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// endUserRun is a chat of one end user's, started as Reliant Engine starts one,
// and the calls its run makes.
type endUserRun struct {
	*heldChat
	endUser string
	// silent: the run says nothing of whom it was started for.
	silent bool
}

// attributed is ctx as the worker hands it to the run's activities.
func (r *endUserRun) attributed(ctx context.Context) context.Context {
	if r.silent {
		return ctx
	}
	return authz.WithRunEndUser(ctx, r.endUser)
}

func newEndUserRun(t *testing.T) *endUserRun {
	t.Helper()
	r := &endUserRun{heldChat: newHeldChat(t), endUser: uuid.NewString()}
	ctx := context.Background()
	_, err := r.repo.ORM().Bun().NewRaw(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES (?, 'org', ?)`,
		r.endUser, r.endUser).Exec(ctx)
	require.NoError(t, err)
	_, err = r.repo.ORM().Bun().NewRaw(`UPDATE chats SET end_user_id = ? WHERE id = ?`, r.endUser, r.chat).Exec(ctx)
	require.NoError(t, err)
	require.NoError(t, rowreads.WorkflowsOf(r.repo).CreateWorkflow(ctx, &db.Workflow{ID: r.chat, ChatID: r.chat,
		Thread: r.chat, WorkflowName: "test-workflow", CreatedAt: time.Now().UTC()}))
	require.NoError(t, store.RecordEngineRun(ctx, r.repo.ORM(), store.EngineRun{RunID: r.chat, UserID: "test-user",
		OrgID: "org", Workflow: "test-workflow", EndUser: r.endUser}))
	return r
}

// call is one tool call of the run.
func (r *endUserRun) call(toolCallID string) *rctx.ToolContext {
	r.t.Helper()
	tc := videoCtx(r.t, toolCallID)
	tc.ChatID = r.chat
	tc.Context = r.attributed(tc.Context)
	return tc
}

func (r *endUserRun) deleteEndUser() {
	r.t.Helper()
	deleted, err := store.DeleteEngineEndUserInOrg(context.Background(), r.repo.ORM(), "org", r.endUser)
	require.NoError(r.t, err)
	require.True(r.t, deleted)
}

// storedFor is the end user of every stored file, "" for none.
func (r *endUserRun) storedFor() []string {
	r.t.Helper()
	var got []string
	require.NoError(r.t, r.repo.ORM().Bun().NewRaw(`SELECT COALESCE(end_user_id, '') FROM attachments`).
		Scan(context.Background(), &got))
	return got
}

// requireStoredForTheEndUser is that the call's one file was stored, and as
// the end user's.
func (r *endUserRun) requireStoredForTheEndUser() {
	r.t.Helper()
	assert.Equal(r.t, []string{r.endUser}, r.storedFor())
}

// unbind leaves the chat naming no end user, as a deletion made while
// chats.end_user_id had a foreign key did.
func (r *endUserRun) unbind() {
	r.t.Helper()
	_, err := r.repo.ORM().Bun().NewRaw(`UPDATE chats SET end_user_id = NULL WHERE id = ?`, r.chat).Exec(context.Background())
	require.NoError(r.t, err)
}

type waitingImageGenerator struct {
	*fakeImageGenerator
	meanwhile func()
}

func (g waitingImageGenerator) GenerateImage(ctx context.Context, req imagegen.Request) (*imagegen.Response, error) {
	g.meanwhile()
	return g.fakeImageGenerator.GenerateImage(ctx, req)
}

type waitingDaemon struct {
	*imageFileDaemon
	meanwhile func()
}

func (d waitingDaemon) ReadBinaryFile(ctx context.Context, path string, maxBytes int64) ([]byte, error) {
	d.meanwhile()
	return d.imageFileDaemon.ReadBinaryFile(ctx, path, maxBytes)
}

// A call that waits (on a provider, a machine, a vendor) stores its file for
// the end user it was made for, also when they are deleted while it waits.
func TestAttachments_AFileIsStoredForItsEndUserAfterAWait(t *testing.T) {
	t.Parallel()
	calls := map[string]func(t *testing.T, r *endUserRun, meanwhile func()){
		"generate_image": func(t *testing.T, r *endUserRun, meanwhile func()) {
			generator := waitingImageGenerator{okGenerator(), meanwhile}
			tool := &generateImageTool{repo: rowreads.WithRepo(r.repo), resolve: resolverFor(generator)}
			_, err := tool.Execute(r.call("tc-image"), GenerateImageParams{Prompt: "a red bicycle"})
			require.NoError(t, err)
			require.Equal(t, 1, generator.calls, "the provider was asked")
		},
		"generate_video": func(t *testing.T, r *endUserRun, meanwhile func()) {
			generator := &fakeVideoGenerator{caps: veoCaps(), onFirstPoll: meanwhile}
			tool := newVideoTool(nil, newFakeVideoJobs(), generator)
			tool.repo = rowreads.WithRepo(r.repo)
			_, err := tool.Execute(r.call("tc-video"), GenerateVideoParams{Prompt: "a red ball bouncing, single continuous shot"})
			require.NoError(t, err)
			require.Equal(t, 1, generator.submits, "the render was submitted")
		},
		"attach_file": func(t *testing.T, r *endUserRun, meanwhile func()) {
			ctx := saveAttachmentCtx(t)
			ctx.ChatID = r.chat
			ctx.Context = r.attributed(ctx.Context)
			ctx = ctx.WithDaemon(waitingDaemon{&imageFileDaemon{files: map[string][]byte{"/workspace/a.md": []byte("notes")}}, meanwhile})
			_, err := (&attachFileTool{repo: rowreads.WithRepo(r.repo)}).Execute(ctx, AttachFileParams{Path: "/workspace/a.md"})
			require.NoError(t, err)
		},
		"present_image": func(t *testing.T, r *endUserRun, meanwhile func()) {
			ctx := saveAttachmentCtx(t)
			ctx.ChatID = r.chat
			ctx.Context = r.attributed(ctx.Context)
			ctx = ctx.WithDaemon(waitingDaemon{&imageFileDaemon{files: map[string][]byte{"/workspace/a.png": pngBytes}}, meanwhile})
			_, err := (&presentImageTool{repo: rowreads.WithRepo(r.repo)}).Execute(ctx, PresentImageParams{Paths: []string{"/workspace/a.png"}})
			require.NoError(t, err)
		},
		"a fetched file": func(t *testing.T, r *endUserRun, meanwhile func()) {
			ctx := r.attributed(context.Background())
			attachments := chatattach.ForChat(rowreads.WithRepo(r.repo), r.chat)
			meanwhile() // the download, between the call's binding and its save
			_, _ = attachments.Save(ctx, httpaction.AttachmentFile{Filename: "a.txt", Content: []byte("fetched")})
		},
	}
	for name, call := range calls {
		for run, silent := range map[string]bool{"attributed": false, "not attributed": true} {
			t.Run(name+"/"+run+"/the end user stays", func(t *testing.T) {
				t.Parallel()
				r := newEndUserRun(t)
				r.silent = silent
				call(t, r, func() {})
				require.Equal(t, []string{r.endUser}, r.storedFor())
			})
			t.Run(name+"/"+run+"/the end user is deleted meanwhile", func(t *testing.T) {
				t.Parallel()
				r := newEndUserRun(t)
				r.silent = silent
				deleted := false
				call(t, r, func() {
					r.deleteEndUser()
					deleted = true
				})
				require.True(t, deleted)
				r.requireStoredForTheEndUser()
			})
		}
	}
}

// save stores one file the way a run of the chat does.
func (r *endUserRun) save(ctx context.Context) error {
	r.t.Helper()
	_, err := chatattach.ForChat(rowreads.WithRepo(r.repo), r.chat).
		Save(ctx, httpaction.AttachmentFile{Filename: "a.txt", Content: []byte("a")})
	return err
}

// A chat started for an end user that names none stores nothing: its runs say
// whom they were started for (engine_runs), and no file of such a chat is
// stored as no end user's.
func TestAttachments_AChatStartedForAnEndUserThatNamesNoneStoresNothing(t *testing.T) {
	t.Parallel()
	for name, run := range map[string]func(t *testing.T, r *endUserRun) context.Context{
		"a run loaded from the chat": func(_ *testing.T, _ *endUserRun) context.Context {
			return authz.WithRunEndUser(context.Background(), "")
		},
		// A person's run for an end user: its chat names no Engine app.
		"a later run in the chat": func(t *testing.T, r *endUserRun) context.Context {
			var apps []string
			require.NoError(t, r.repo.ORM().Bun().NewRaw(`SELECT COALESCE(engine_app_id, '') FROM chats WHERE id = ?`, r.chat).
				Scan(context.Background(), &apps))
			require.Equal(t, []string{""}, apps)
			require.NoError(t, rowreads.WorkflowsOf(r.repo).CreateWorkflow(context.Background(), &db.Workflow{ID: uuid.NewString(),
				ChatID: r.chat, Thread: r.chat, WorkflowName: "test-workflow", CreatedAt: time.Now().UTC()}))
			return authz.WithRunEndUser(context.Background(), "")
		},
		"a run that is not attributed": func(*testing.T, *endUserRun) context.Context { return context.Background() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newEndUserRun(t)
			r.deleteEndUser()
			r.unbind()
			require.Error(t, r.save(run(t, r)))
			require.Empty(t, r.storedFor())
		})
	}
}

// The run and its chat have to agree on the end user, whichever of them names
// one.
func TestAttachments_ARunAndAChatThatDisagreeStoreNothing(t *testing.T) {
	t.Parallel()
	for name, chatKeepsIt := range map[string]bool{"only the chat names one": true, "only the run names one": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newEndUserRun(t)
			runs := r.endUser
			if chatKeepsIt {
				runs = ""
			} else {
				r.unbind()
			}
			require.Error(t, r.save(authz.WithRunEndUser(context.Background(), runs)))
			require.Empty(t, r.storedFor())
		})
	}
}

// A chat started for no end user stores its files as it always did.
func TestAttachments_AChatWithNoEndUserStores(t *testing.T) {
	t.Parallel()
	for name, engine := range map[string]bool{"a person's chat": false, "an Engine run without an end user": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHeldChat(t)
			r := &endUserRun{heldChat: h}
			ctx := context.Background()
			if engine {
				require.NoError(t, rowreads.WorkflowsOf(h.repo).CreateWorkflow(ctx, &db.Workflow{ID: h.chat, ChatID: h.chat,
					Thread: h.chat, WorkflowName: "test-workflow", CreatedAt: time.Now().UTC()}))
				require.NoError(t, store.RecordEngineRun(ctx, h.repo.ORM(), store.EngineRun{RunID: h.chat, UserID: "test-user",
					OrgID: "org", Workflow: "test-workflow"}))
			}
			require.NoError(t, r.save(authz.WithRunEndUser(ctx, "")))
			require.NoError(t, r.save(ctx))
			require.Equal(t, []string{"", ""}, r.storedFor())
		})
	}
}

// Clearing engine_runs.end_user for a deleted end user's runs, found by the id
// their runs carry, leaves both kinds of chat safe: one that names the end user
// answers for itself, and one that no longer names them keeps its row, which
// the check on its runs still reads.
func TestAttachments_ClearingADeletedEndUsersRuns(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ unbound bool }{
		"the chat names the end user":   {unbound: false},
		"the chat no longer names them": {unbound: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newEndUserRun(t)
			ctx := context.Background()
			r.deleteEndUser()
			if tc.unbound {
				r.unbind()
				_, err := r.repo.ORM().Bun().NewRaw(`UPDATE workflows SET end_user_id = NULL WHERE chat_id = ?`, r.chat).Exec(ctx)
				require.NoError(t, err)
			}
			_, err := r.repo.ORM().Bun().NewRaw(`UPDATE engine_runs er SET end_user = NULL FROM workflows w
				WHERE w.id = er.run_id AND w.end_user_id = ?`, r.endUser).Exec(ctx)
			require.NoError(t, err)

			err = r.save(context.Background())

			if tc.unbound {
				require.Error(t, err)
				require.Empty(t, r.storedFor())
				return
			}
			require.NoError(t, err)
			require.Equal(t, []string{r.endUser}, r.storedFor())
		})
	}
}
