// Copyright (c) 2025 Reliant Labs
package secret_exec

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/approvalclose"
	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/secretexec"
	"github.com/reliant-labs/reliant/internal/secretexec/secretprepare"
	"github.com/reliant-labs/reliant/internal/stepsecrets"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

const (
	owner       = "owner-1"
	secretValue = "cf-token-0123456789-abcdef"
	envID       = "env-prod"
	bearer      = "rlat_daemon_token"
)

// catalog is the owner's one usable secret, reliant/prod/CLOUDFLARE_API_TOKEN v7.
type catalog struct{ bearers []string }

func (c *catalog) ForBearer(b string) tools.SecretUseCatalog {
	c.bearers = append(c.bearers, b)
	return c
}

func (c *catalog) FindSecrets(_ context.Context, _ string, q tools.SecretUseQuery) ([]tools.SecretUseCandidate, error) {
	return []tools.SecretUseCandidate{{
		OrgID: "org-1", OrgName: "Reliant", Project: "reliant", Environment: "prod", EnvironmentID: envID,
		Name: "CLOUDFLARE_API_TOKEN", Protected: true, IsSet: true, Version: 7, Exec: tools.SecretExecAllowed,
	}}, nil
}

// controlPlane redeems the ticket against reliant's own store, as the real
// one does over /internal/secret-exec/redeem, and seals the value to the
// ticket's key.
func controlPlane(t *testing.T, tickets secretexec.Store) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			TicketID           string            `json:"ticket_id"`
			Refs               []stepsecrets.Ref `json:"refs"`
			ArgvSHA256         string            `json:"argv_sha256"`
			RecipientPublicKey string            `json:"recipient_public_key"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&in))
		meta, err := secretexec.Redeem(r.Context(), tickets, secretexec.RedeemRequest{
			TicketID: in.TicketID, RefsSHA256: stepsecrets.RefsDigest(stepsecrets.CanonicalRefs(in.Refs)), ArgvSHA256: in.ArgvSHA256,
		})
		if err != nil {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("ticket refused"))
			return
		}
		pub, err := secretexec.DecodeKey(meta.RecipientPublicKey)
		require.NoError(t, err)
		type value struct {
			Environment   string `json:"environment"`
			Name          string `json:"name"`
			EnvironmentID string `json:"environment_id"`
			Version       int64  `json:"version"`
			Protected     bool   `json:"protected"`
			Sealed        string `json:"sealed"`
		}
		var out struct {
			ExecID string  `json:"exec_id"`
			Values []value `json:"values"`
		}
		out.ExecID = "cp-exec-1"
		for _, ref := range in.Refs {
			sealed, err := secretexec.Seal(pub, secretexec.SecretRef{Environment: ref.Environment, Name: ref.Name}, []byte(secretValue))
			require.NoError(t, err)
			out.Values = append(out.Values, value{ref.Environment, ref.Name, ref.Environment, 7, true, sealed})
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	return srv
}

type fixture struct {
	svc      *Service
	repo     *db.TestDB
	chatID   string
	daemonID string
	dir      string
	argv     []string
	catalog  *catalog
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX script")
	}
	repo := db.NewTestRepo(t)
	ctx := context.Background()
	now := time.Now().UTC()
	projectID, chatID, daemonID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{ID: projectID, UserID: owner, Name: "p", Path: "/tmp/p", CreatedAt: now, UpdatedAt: now, LastActive: now}))
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{ID: chatID, Title: "c", ProjectID: projectID, UserID: owner, CreatedAt: now, UpdatedAt: now}))
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: daemonID, UserID: owner}))

	tickets := store.NewSecretExecTicketExtStore(repo.ORM())
	resolver, err := secretexec.New(secretexec.Deps{
		Store:  tickets,
		Worker: &configv1.WorkerConfig{HostedActionsUrl: controlPlane(t, tickets).URL},
		Sign:   func() (string, error) { return "internal", nil },
	})
	require.NoError(t, err)
	cat := &catalog{}
	svc := NewTestSecretExec(t, WithSecretExecDeps(Deps{
		Logger: slog.Default(), Config: &config.Config{},
		Repo: rowreads.WithRepo(repo), ApprovalWrites: approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)), Approvals: store.NewApprovalExtStore(repo.ORM()), Chats: store.NewChatExtStore(repo.ORM()), Threads: store.NewThreadExtStore(repo.ORM()),
		Daemons: store.NewDaemonExtStore(repo.ORM()), Closer: approvalclose.NewFromRepo(repo), Tickets: tickets,
		Catalogs: cat, Resolver: resolver,
	}))
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "deploy.sh"), []byte("#!/bin/sh\necho ok\n"), 0o700))
	return &fixture{svc: svc, repo: repo, chatID: chatID, daemonID: daemonID, dir: dir, argv: []string{"./deploy.sh", "--apply"}, catalog: cat}
}

func TestSecretExecServiceViewerMatrix(t *testing.T) {
	f := newFixture(t)
	shared := viewertest.New(t, f.repo)
	// Authenticate each caller as a daemon so the matrix tests chat ownership,
	// not merely the refusal of a non-machine credential.
	asMachine := func(ctx context.Context, userID string) context.Context {
		return auth.WithMachineToken(auth.WithCredential(ctx, auth.CredentialAccessToken), &fat.Principal{
			ActingUserID: userID, AllScopes: true,
			Resource: &fat.Resource{Kind: fat.ResourceDaemon, ID: f.daemonID},
		})
	}
	shared.Viewer = asMachine(shared.Viewer, shared.ViewerID)
	shared.Outsider = asMachine(shared.Outsider, shared.OutsiderID)
	viewertest.RunService(t, shared, f.svc, "reliant.v1.SecretExecService", nil)
}

// machineCtx is a request made with a daemon credential bound to daemonID.
func machineCtx(userID, daemonID string) context.Context {
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, userID)
	ctx = auth.WithCredential(ctx, auth.CredentialAccessToken)
	p := &fat.Principal{ActingUserID: userID, AllScopes: true}
	if daemonID != "" {
		p.Resource = &fat.Resource{Kind: fat.ResourceDaemon, ID: daemonID}
	}
	return auth.WithMachineToken(ctx, p)
}

func (f *fixture) params() tools.RunWithSecretsParams {
	return tools.RunWithSecretsParams{
		Argv: f.argv, WorkingDir: f.dir, Secrets: map[string]string{"CLOUDFLARE_API_TOKEN": "reliant/prod/CLOUDFLARE_API_TOKEN"},
		Destinations: []string{"api.cloudflare.com"}, Credentials: "none", Reason: "apply the CDN cache rules",
	}
}

func (f *fixture) prepare(t *testing.T) secretexec.PrepareResponse {
	t.Helper()
	prep, err := secretprepare.Describe(context.Background(), f.argv, f.dir)
	require.NoError(t, err)
	return prep
}

func (f *fixture) request(t *testing.T, ctx context.Context, chatID string) (*reliantv1.RequestSecretExecResponse, error) {
	t.Helper()
	return f.requestFrom(t, ctx, chatID, "")
}

func (f *fixture) requestFrom(t *testing.T, ctx context.Context, chatID, threadID string) (*reliantv1.RequestSecretExecResponse, error) {
	t.Helper()
	p := f.params()
	req := connect.NewRequest(&reliantv1.RequestSecretExecRequest{
		ChatId: chatID, ThreadId: threadID, Argv: p.Argv, WorkingDir: p.WorkingDir, Secrets: p.Secrets, Destinations: p.Destinations,
		Credentials: p.Credentials, Reason: p.Reason, Prepare: secretexec.PrepareToProto(f.prepare(t)),
	})
	req.Header().Set("Authorization", "Bearer "+bearer)
	resp, err := f.svc.RequestSecretExec(ctx, req)
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

func (f *fixture) decide(t *testing.T, id string, status reliantv1.ApprovalStatus) {
	t.Helper()
	action := "run_once"
	require.NoError(t, approvalwrite.NewFromRepo(f.repo, db.ChatActivity(f.repo)).UpdateApprovalStatus(context.Background(), id, int32(status), nil, &action, nil))
}

func (f *fixture) status(t *testing.T, ctx context.Context, id string) reliantv1.SecretExecStatus {
	t.Helper()
	got, err := f.svc.GetSecretExec(ctx, connect.NewRequest(&reliantv1.GetSecretExecRequest{ApprovalId: id}))
	require.NoError(t, err)
	return got.Msg.GetStatus()
}

func (f *fixture) resolve(ctx context.Context, id string, prep secretexec.PrepareResponse) (*reliantv1.ResolveSecretExecResponse, *[32]byte, *[32]byte, error) {
	pub, priv, err := secretexec.GenerateKey()
	if err != nil {
		return nil, nil, nil, err
	}
	resp, err := f.svc.ResolveSecretExec(ctx, connect.NewRequest(&reliantv1.ResolveSecretExecRequest{
		ApprovalId: id, RecipientPublicKey: secretexec.EncodeKey(pub), ArgvSha256: prep.ArgvSHA256, ScriptSha256: prep.ScriptSHA256,
	}))
	if err != nil {
		return nil, nil, nil, err
	}
	return resp.Msg, pub, priv, nil
}

// The card is exactly the one run_with_secrets raises for the same command on
// the same machine: payload, title, body, options and who may decide it.
func TestRequestRaisesTheToolsCard(t *testing.T) {
	f := newFixture(t)
	ctx := machineCtx(owner, f.daemonID)
	resp, err := f.request(t, ctx, f.chatID)
	require.NoError(t, err)
	assert.Equal(t, []string{bearer}, f.catalog.bearers, "the catalog asks as the caller's own credential")

	want, err := tools.PlanSecretUseCard(ctx, f.catalog, owner, f.params(), tools.SecretExecMachine{DaemonID: f.daemonID, SecretExec: true}, f.prepare(t))
	require.NoError(t, err)
	a, err := store.NewApprovalExtStore(f.repo.ORM()).GetApproval(ctx, resp.GetApprovalId())
	require.NoError(t, err)
	assert.Equal(t, int32(reliantv1.ApprovalType_APPROVAL_TYPE_TOOL_CALL), a.ApprovalType)
	assert.Equal(t, want.Title, a.Title)
	assert.Equal(t, "", a.TemporalWorkflowID, "no run waits on it; the CLI polls")
	require.NotNil(t, a.SecretUse())
	assert.Equal(t, want.Card, *a.SecretUse())
	assert.Equal(t, want.Hash, tools.SecretUseHash(*a.SecretUse()))
	var meta struct {
		Body    string `json:"body_markdown"`
		Options []struct {
			Value  string `json:"value"`
			Denies bool   `json:"denies"`
		} `json:"options"`
	}
	require.NoError(t, json.Unmarshal([]byte(*a.Metadata), &meta))
	assert.Equal(t, want.Body, meta.Body)
	require.Len(t, meta.Options, 2)
	assert.Equal(t, "run_once", meta.Options[0].Value)
	assert.True(t, meta.Options[1].Denies)
	require.NotNil(t, a.MinRole)
	assert.Equal(t, "owner", *a.MinRole)
	assert.Equal(t, f.daemonID, resp.GetCard().GetDaemonId())
	assert.Equal(t, uint32(7), resp.GetCard().GetSecrets()[0].GetVersion())
	assert.Equal(t, reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_PENDING, f.status(t, ctx, resp.GetApprovalId()))
}

// `reliant secret exec` asks in every approvals mode, skip_all included: the
// request comes from a machine, and does not say who prompted it.
func TestRequestAsksUnderSkipAll(t *testing.T) {
	f := newFixture(t)
	ctx := machineCtx(owner, f.daemonID)
	require.NoError(t, rowreads.Of(f.repo).CreateSetting(ctx, &db.Setting{ID: uuid.NewString(), UserID: owner,
		Key: automationpolicy.ApprovalSettingKey, Value: string(automationpolicy.ApprovalSkipAll), ValueType: "string"}))
	resp, err := f.request(t, ctx, f.chatID)
	require.NoError(t, err)
	assert.Equal(t, reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_PENDING, f.status(t, ctx, resp.GetApprovalId()))
	_, _, _, err = f.resolve(ctx, resp.GetApprovalId(), f.prepare(t))
	require.Error(t, err, "nothing resolves before the person decides")
}

// A card names a thread of its chat, the main one or a sub-agent's. Any other
// is not found, and raises nothing.
func TestRequestThreadIsTheChatsOwn(t *testing.T) {
	f := newFixture(t)
	ctx := machineCtx(owner, f.daemonID)
	now := time.Now().UTC()
	elsewhere := uuid.NewString()
	chat, err := store.GetChatRow(ctx, f.repo.ORM(), f.chatID)
	require.NoError(t, err)
	require.NoError(t, rowreads.Of(f.repo).CreateChat(ctx, &db.Chat{ID: elsewhere, Title: "c", ProjectID: chat.ProjectID, UserID: owner, CreatedAt: now, UpdatedAt: now}))
	thread := func(chatID string, parent *string) string {
		id := uuid.NewString()
		_, err := f.repo.ORM().Exec(ctx, `INSERT INTO threads (id, chat_id, parent_thread_id, origin, created_at) VALUES ($1, $2, $3, 'node', now())`, id, chatID, parent)
		require.NoError(t, err)
		return id
	}
	main := thread(f.chatID, nil)
	cards := func() (n int) {
		require.NoError(t, f.repo.ORM().QueryRow(ctx, `SELECT count(*) FROM approvals WHERE chat_id = $1`, f.chatID).Scan(&n))
		return n
	}

	for name, id := range map[string]string{"another chat's": thread(elsewhere, nil), "no thread": uuid.NewString()} {
		_, err := f.requestFrom(t, ctx, f.chatID, id)
		assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "%s: %v", name, err)
	}
	assert.Zero(t, cards())
	for _, id := range []string{main, thread(f.chatID, &main)} {
		resp, err := f.requestFrom(t, ctx, f.chatID, id)
		require.NoError(t, err)
		a, err := store.NewApprovalExtStore(f.repo.ORM()).GetApproval(ctx, resp.GetApprovalId())
		require.NoError(t, err)
		require.NotNil(t, a.ThreadID)
		assert.Equal(t, id, *a.ThreadID)
	}
	assert.Equal(t, 2, cards())
}

func TestRequestRefusals(t *testing.T) {
	f := newFixture(t)

	_, err := f.request(t, machineCtx(owner, ""), f.chatID)
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a token bound to no machine: %v", err)

	login := auth.WithCredential(context.WithValue(context.Background(), auth.UserIDContextKey, owner), auth.CredentialAccessToken)
	_, err = f.request(t, login, f.chatID)
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "the CLI login: %v", err)

	_, err = f.request(t, machineCtx("someone-else", f.daemonID), f.chatID)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "another user's chat: %v", err)

	_, err = f.request(t, machineCtx(owner, f.daemonID), "")
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "no chat: %v", err)

	_, err = f.request(t, machineCtx(owner, "not-my-daemon"), f.chatID)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "a machine not registered to the caller: %v", err)

	f.svc.deps.Resolver = nil
	_, err = f.request(t, machineCtx(owner, f.daemonID), f.chatID)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "no private controller: %v", err)
	assert.Contains(t, err.Error(), "not available on this server")
}

// Resolve only after a person approves, only with the card's digests, only
// for the card's machine, and only once.
func TestResolveAfterApprovalOnce(t *testing.T) {
	f := newFixture(t)
	ctx := machineCtx(owner, f.daemonID)
	resp, err := f.request(t, ctx, f.chatID)
	require.NoError(t, err)
	id := resp.GetApprovalId()
	prep := f.prepare(t)

	_, _, _, err = f.resolve(ctx, id, prep)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "pending: %v", err)

	f.decide(t, id, reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED)
	assert.Equal(t, reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_APPROVED, f.status(t, ctx, id))

	_, _, _, err = f.resolve(machineCtx(owner, uuid.NewString()), id, prep)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "another machine: %v", err)

	changed := prep
	changed.ScriptSHA256 = secretexec.FilesDigest([]secretexec.PreparedFile{{Path: "/x", SHA256: "y"}})
	_, _, _, err = f.resolve(ctx, id, changed)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "digest mismatch: %v", err)
	assert.Equal(t, reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_APPROVED, f.status(t, ctx, id), "a mismatch spends nothing")

	got, pub, priv, err := f.resolve(ctx, id, prep)
	require.NoError(t, err)
	require.Len(t, got.GetValues(), 1)
	v := got.GetValues()[0]
	assert.Equal(t, "CLOUDFLARE_API_TOKEN", v.GetEnvVar())
	assert.Equal(t, "reliant/prod/CLOUDFLARE_API_TOKEN", v.GetLabel())
	assert.NotContains(t, v.GetSealed(), secretValue)
	opened, err := secretexec.Open(pub, priv, secretexec.SecretRef{Environment: v.GetEnvironment(), Name: v.GetName()}, v.GetSealed())
	require.NoError(t, err)
	assert.Equal(t, secretValue, string(opened))

	_, _, _, err = f.resolve(ctx, id, prep)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "second use: %v", err)
	assert.Contains(t, err.Error(), "already used")
	assert.Equal(t, reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_USED, f.status(t, ctx, id))
}

func TestDeniedExpiredAndCancelledCardsNeverResolve(t *testing.T) {
	f := newFixture(t)
	ctx := machineCtx(owner, f.daemonID)
	prep := f.prepare(t)

	denied, err := f.request(t, ctx, f.chatID)
	require.NoError(t, err)
	f.decide(t, denied.GetApprovalId(), reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED)
	assert.Equal(t, reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_DENIED, f.status(t, ctx, denied.GetApprovalId()))
	_, _, _, err = f.resolve(ctx, denied.GetApprovalId(), prep)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))

	cancelled, err := f.request(t, ctx, f.chatID)
	require.NoError(t, err)
	got, err := f.svc.CancelSecretExec(ctx, connect.NewRequest(&reliantv1.CancelSecretExecRequest{ApprovalId: cancelled.GetApprovalId()}))
	require.NoError(t, err)
	assert.True(t, got.Msg.GetCancelled())
	assert.Equal(t, reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_CANCELLED, f.status(t, ctx, cancelled.GetApprovalId()))

	expired, err := f.request(t, ctx, f.chatID)
	require.NoError(t, err)
	a, err := store.NewApprovalExtStore(f.repo.ORM()).GetApproval(ctx, expired.GetApprovalId())
	require.NoError(t, err)
	var meta map[string]any
	require.NoError(t, json.Unmarshal([]byte(*a.Metadata), &meta))
	meta[cliMetadataKey].(map[string]any)["expires_at"] = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	raw, _ := json.Marshal(meta)
	_, err = f.repo.ORM().Bun().NewRaw(`UPDATE approvals SET metadata=? WHERE id=?`, string(raw), a.ID).Exec(ctx)
	require.NoError(t, err)
	assert.Equal(t, reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_EXPIRED, f.status(t, ctx, a.ID))
	a, err = store.NewApprovalExtStore(f.repo.ORM()).GetApproval(ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_EXPIRED), a.Status, "the card is closed in the app too")
}

// A card the tool raised (no CLI facts) is not reachable here.
func TestOnlyCardsThisServiceRaised(t *testing.T) {
	f := newFixture(t)
	ctx := machineCtx(owner, f.daemonID)
	meta, err := json.Marshal(map[string]any{core.ApprovalMetadataSecretUse: core.SecretUse{Argv: []string{"x"}, DaemonID: f.daemonID}})
	require.NoError(t, err)
	m := string(meta)
	a := &db.Approval{ID: uuid.NewString(), ChatID: f.chatID, ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_TOOL_CALL),
		EntityID: uuid.NewString(), Status: int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED), Title: "t", Metadata: &m, CreatedAt: time.Now().UTC()}
	require.NoError(t, approvalwrite.NewFromRepo(f.repo, db.ChatActivity(f.repo)).CreateApproval(ctx, a))
	_, err = f.svc.GetSecretExec(ctx, connect.NewRequest(&reliantv1.GetSecretExecRequest{ApprovalId: a.ID}))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
}

// No run waits on a CLI card, so a finished chat run does not close it; its
// own deadline does.
func TestStaleSweepClosesACLICardOnlyPastItsDeadline(t *testing.T) {
	f := newFixture(t)
	ctx := machineCtx(owner, f.daemonID)
	resp, err := f.request(t, ctx, f.chatID)
	require.NoError(t, err)
	id := resp.GetApprovalId()
	wfID := uuid.NewString()
	require.NoError(t, rowreads.WorkflowsOf(f.repo).CreateWorkflow(ctx, &db.Workflow{ID: wfID, ChatID: f.chatID, WorkflowName: "chat", Thread: "/main", Status: db.Active()}))
	_, err = f.repo.ORM().Bun().NewRaw(`UPDATE workflows SET state=3, stop_reason=1 WHERE id=?`, wfID).Exec(ctx)
	require.NoError(t, err)
	_, err = f.repo.ORM().Bun().NewRaw(`UPDATE chats SET workflow_id=? WHERE id=?`, wfID, f.chatID).Exec(ctx)
	require.NoError(t, err)

	stale := func() []string {
		rows, err := store.ListStaleApprovals(ctx, f.repo.ORM(), 100)
		require.NoError(t, err)
		var ids []string
		for _, r := range rows {
			ids = append(ids, r.ID)
		}
		return ids
	}
	assert.NotContains(t, stale(), id, "the chat's finished run does not close a CLI card")

	_, err = f.repo.ORM().Bun().NewRaw(`UPDATE approvals SET metadata = jsonb_set(metadata::jsonb, '{secret_exec_cli,expires_at}', to_jsonb(?::text))::text WHERE id=?`,
		time.Now().Add(-time.Minute).UTC().Format(time.RFC3339), id).Exec(ctx)
	require.NoError(t, err)
	assert.Contains(t, stale(), id, "past its deadline it is closed")
}

// A chat whose run was started from an end user's run takes no card, and a
// ticket is not minted for one raised before that was known.
func TestAChatStartedFromAnEndUsersRunTakesNoCard(t *testing.T) {
	f := newFixture(t)
	ctx := machineCtx(owner, f.daemonID)
	resp, err := f.request(t, ctx, f.chatID)
	require.NoError(t, err)
	f.decide(t, resp.GetApprovalId(), reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED)

	_, err = f.repo.ORM().Exec(context.Background(), `INSERT INTO trigger_events (id, user_id, kind, dedupe_key, occurred_at, outcome, chat_id, payload)
		VALUES ($1, $2, 'agent.start_run', $1, now(), 'launched', $3, '{"end_user_run": true}')`, uuid.NewString(), owner, f.chatID)
	require.NoError(t, err)

	_, _, _, err = f.resolve(ctx, resp.GetApprovalId(), f.prepare(t))
	require.Error(t, err)
	_, err = f.request(t, ctx, f.chatID)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
}
