package engine_end_user_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/endusers"
	engine_end_user "github.com/reliant-labs/reliant/internal/handlers/engine_end_user"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
)

// fixture is the service over a real database and the in-memory token
// authority, with an app key of org acme (and one of globex).
type fixture struct {
	svc       *engine_end_user.Service
	env       *storetest.Env
	authority *tokenauthority.Memory
	users     endusers.Service
	shred     *recordingShredder
	acmeKey   tokenauthority.Minted
	globexKey tokenauthority.Minted
}

type recordingShredder struct{ shredded []string }

func (r *recordingShredder) ShredEndUser(_ context.Context, orgID, endUserID string) error {
	r.shredded = append(r.shredded, orgID+"/"+endUserID)
	return nil
}

func newFixture(t *testing.T, tokens engine_end_user.Tokens) *fixture {
	t.Helper()
	f := &fixture{env: storetest.New(t), authority: tokenauthority.NewMemory(), shred: &recordingShredder{}}
	f.users = endusers.New(endusers.Deps{Store: store.NewEngineEndUserExtStore(f.env.ORM)})
	if tokens == nil {
		tokens = f.authority
	}
	f.svc = engine_end_user.NewTestEngineEndUser(t, engine_end_user.WithEngineEndUserDeps(engine_end_user.Deps{
		Logger: testkit.Logger(t), Config: config.Defaults(),
		EndUsers: f.users, Tokens: tokens, Shredder: f.shred,
		Lifecycle: store.NewEngineEndUserExtStore(f.env.ORM), Gate: gate{},
	}))
	var err error
	f.acmeKey, err = tokenauthority.MintMemoryServiceAccountKey(f.authority, "acme", "svc-acme", fat.ScopeRunsStart, fat.ScopeRunsRead)
	require.NoError(t, err)
	f.globexKey, err = tokenauthority.MintMemoryServiceAccountKey(f.authority, "globex", "svc-globex", fat.ScopeRunsStart, fat.ScopeRunsRead)
	require.NoError(t, err)
	return f
}

// as is the context the API's interceptor installs for bearer: introspected
// by the authority, verified and bound (auth.ClaimsForAccessToken, Bind).
func (f *fixture) as(t *testing.T, bearer string) context.Context {
	t.Helper()
	claims, p, err := auth.ClaimsForAccessToken(context.Background(), f.authority, bearer)
	require.NoError(t, err)
	return auth.VerifiedAccessToken(claims, p, authn.ChannelAuthorization).Bind(context.Background())
}

func (f *fixture) session(t *testing.T, endUserID string, scopes ...fat.Scope) tokenauthority.EndUserSession {
	t.Helper()
	s, err := f.authority.ExchangeEndUserSessionToken(context.Background(), tokenauthority.EndUserSessionRequest{
		SubjectTokenID: f.acmeKey.TokenID, OrgID: "acme", EndUserID: endUserID, Scopes: scopes,
	})
	require.NoError(t, err)
	return s
}

func requireCode(t *testing.T, err error, code connect.Code, reason string) {
	t.Helper()
	require.Equal(t, code, svcerr.Code(err), "%v", err)
	if reason != "" {
		got, _ := svcerr.ReasonOf(err)
		require.Equal(t, reason, got, "%v", err)
	}
}

// allRPCs calls every rpc of the service on ctx and returns each error.
func allRPCs(ctx context.Context, svc *engine_end_user.Service, endUserID string) map[string]error {
	errs := map[string]error{}
	_, errs["UpsertEndUser"] = svc.UpsertEndUser(ctx, connect.NewRequest(&pb.UpsertEndUserRequest{ExternalId: "cust-x"}))
	_, errs["GetEndUser"] = svc.GetEndUser(ctx, connect.NewRequest(&pb.GetEndUserRequest{EndUser: &pb.GetEndUserRequest_EndUserId{EndUserId: endUserID}}))
	_, errs["ListEndUsers"] = svc.ListEndUsers(ctx, connect.NewRequest(&pb.ListEndUsersRequest{}))
	_, errs["DeleteEndUser"] = svc.DeleteEndUser(ctx, connect.NewRequest(&pb.DeleteEndUserRequest{EndUser: &pb.DeleteEndUserRequest_EndUserId{EndUserId: endUserID}}))
	_, errs["CreateSessionToken"] = svc.CreateSessionToken(ctx, connect.NewRequest(&pb.CreateSessionTokenRequest{
		EndUser: &pb.CreateSessionTokenRequest_EndUserId{EndUserId: endUserID}, Scopes: []string{"runs:read"},
	}))
	return errs
}

// Only an app key (a service account's key with no end-user binding) manages
// end users and mints their session tokens. A person's session, a person's
// access token and an end-user session token are PermissionDenied
// app_key_required on every rpc, minting included.
func TestOnlyAnAppKeyManagesEndUsers(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	eu, err := f.users.Resolve(context.Background(), "acme", "cust-1")
	require.NoError(t, err)

	personToken, err := f.authority.MintForUser(context.Background(), tokenauthority.MintRequest{
		UserID: "person-1", Name: "cli", Scopes: []fat.Scope{fat.ScopeReliantAPI, fat.ScopeRunsStart, fat.ScopeRunsRead},
	})
	require.NoError(t, err)
	callers := map[string]context.Context{
		"a person's session":      engine_end_user.AuthedContext(t),
		"a person's access token": f.as(t, personToken.Plaintext),
		"an end-user session":     f.as(t, f.session(t, eu.ID, fat.ScopeRunsRead).Plaintext),
		"no caller":               context.Background(),
	}
	for name, ctx := range callers {
		for rpc, err := range allRPCs(ctx, f.svc, eu.ID) {
			require.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "%s → %s: %v", name, rpc, err)
			reason, _ := svcerr.ReasonOf(err)
			require.Equal(t, engine_end_user.ReasonAppKeyRequired, reason, "%s → %s", name, rpc)
		}
	}
	// The end user is untouched.
	_, err = f.users.Get(context.Background(), "acme", eu.ID)
	require.NoError(t, err)
}

// An app key of one org cannot Get, List, Delete or mint for an end user of
// another: NotFound, as for one that does not exist.
func TestAnotherOrgsEndUserIsNotFound(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	ctx := context.Background()
	theirs, err := f.users.Resolve(ctx, "globex", "cust-1")
	require.NoError(t, err)
	acme := f.as(t, f.acmeKey.Plaintext)

	_, err = f.svc.GetEndUser(acme, connect.NewRequest(&pb.GetEndUserRequest{EndUser: &pb.GetEndUserRequest_EndUserId{EndUserId: theirs.ID}}))
	requireCode(t, err, connect.CodeNotFound, "")
	_, err = f.svc.GetEndUser(acme, connect.NewRequest(&pb.GetEndUserRequest{EndUser: &pb.GetEndUserRequest_ExternalId{ExternalId: "cust-1"}}))
	requireCode(t, err, connect.CodeNotFound, "")
	_, err = f.svc.DeleteEndUser(acme, connect.NewRequest(&pb.DeleteEndUserRequest{EndUser: &pb.DeleteEndUserRequest_EndUserId{EndUserId: theirs.ID}}))
	requireCode(t, err, connect.CodeNotFound, "")
	_, err = f.svc.CreateSessionToken(acme, connect.NewRequest(&pb.CreateSessionTokenRequest{
		EndUser: &pb.CreateSessionTokenRequest_EndUserId{EndUserId: theirs.ID}, Scopes: []string{"runs:read"},
	}))
	requireCode(t, err, connect.CodeNotFound, "")
	list, err := f.svc.ListEndUsers(acme, connect.NewRequest(&pb.ListEndUsersRequest{}))
	require.NoError(t, err)
	require.Empty(t, list.Msg.GetEndUsers(), "another org's end users are never listed")

	_, err = f.users.Get(ctx, "globex", theirs.ID)
	require.NoError(t, err, "and it is untouched")
	require.Empty(t, f.shred.shredded)

	// The same external id in acme is acme's own end user.
	up, err := f.svc.UpsertEndUser(acme, connect.NewRequest(&pb.UpsertEndUserRequest{ExternalId: "cust-1"}))
	require.NoError(t, err)
	require.True(t, up.Msg.GetCreated())
	require.NotEqual(t, theirs.ID, up.Msg.GetEndUser().GetId())
}

// The app key manages its end users: Upsert, Get by either id, List.
func TestAppKeyManagesItsEndUsers(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	ctx := f.as(t, f.acmeKey.Plaintext)
	name := "Ada"
	up, err := f.svc.UpsertEndUser(ctx, connect.NewRequest(&pb.UpsertEndUserRequest{
		ExternalId: "cust-1", DisplayName: &name, Metadata: map[string]string{"plan": "pro"},
	}))
	require.NoError(t, err)
	require.True(t, up.Msg.GetCreated())
	got, err := f.svc.GetEndUser(ctx, connect.NewRequest(&pb.GetEndUserRequest{EndUser: &pb.GetEndUserRequest_ExternalId{ExternalId: "cust-1"}}))
	require.NoError(t, err)
	require.Equal(t, up.Msg.GetEndUser().GetId(), got.Msg.GetEndUser().GetId())
	require.Equal(t, "Ada", got.Msg.GetEndUser().GetDisplayName())
	require.Equal(t, map[string]string{"plan": "pro"}, got.Msg.GetEndUser().GetMetadata())

	again, err := f.svc.UpsertEndUser(ctx, connect.NewRequest(&pb.UpsertEndUserRequest{
		ExternalId: "cust-1", DisplayName: &name, Metadata: map[string]string{"plan": "pro"},
	}))
	require.NoError(t, err)
	require.False(t, again.Msg.GetCreated())

	_, err = f.svc.GetEndUser(ctx, connect.NewRequest(&pb.GetEndUserRequest{}))
	requireCode(t, err, connect.CodeInvalidArgument, "")
	_, err = f.svc.UpsertEndUser(ctx, connect.NewRequest(&pb.UpsertEndUserRequest{}))
	requireCode(t, err, connect.CodeInvalidArgument, "")
}

// CreateSessionToken mints a token bound to the end user, in the key's org,
// with the asked scopes and lifetime. It expires, it cannot itself mint, and
// it is never broader than the session scopes.
func TestCreateSessionToken(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	app := f.as(t, f.acmeKey.Plaintext)
	eu, err := f.users.Resolve(context.Background(), "acme", "cust-1")
	require.NoError(t, err)

	resp, err := f.svc.CreateSessionToken(app, connect.NewRequest(&pb.CreateSessionTokenRequest{
		EndUser: &pb.CreateSessionTokenRequest_ExternalId{ExternalId: "cust-1"},
		Scopes:  []string{"runs:read", "approvals:decide"},
		Ttl:     durationpb.New(10 * time.Minute),
	}))
	require.NoError(t, err)
	msg := resp.Msg
	require.Equal(t, eu.ID, msg.GetEndUserId())
	require.NotEmpty(t, msg.GetTokenId())
	require.ElementsMatch(t, []string{"runs:read", "approvals:decide"}, msg.GetScopes())
	require.WithinDuration(t, time.Now().Add(10*time.Minute), msg.GetExpiresAt().AsTime(), time.Minute)

	account, err := f.authority.IntrospectAccount(context.Background(), msg.GetToken())
	require.NoError(t, err)
	require.True(t, account.ServiceAccount)
	require.Equal(t, eu.ID, account.EndUserID)
	require.Equal(t, "acme", account.Principal.OrgID)

	// The session token cannot mint another, through this service.
	bound := f.as(t, msg.GetToken())
	_, err = f.svc.CreateSessionToken(bound, connect.NewRequest(&pb.CreateSessionTokenRequest{
		EndUser: &pb.CreateSessionTokenRequest_EndUserId{EndUserId: eu.ID}, Scopes: []string{"runs:read"},
	}))
	requireCode(t, err, connect.CodePermissionDenied, engine_end_user.ReasonAppKeyRequired)

	// Never broader than the session scopes, and never longer than an hour.
	for _, scopes := range [][]string{nil, {"runs:start"}, {"reliant:api"}, {"token:write"}, {"runs:read", "runs:read"}} {
		_, err := f.svc.CreateSessionToken(app, connect.NewRequest(&pb.CreateSessionTokenRequest{
			EndUser: &pb.CreateSessionTokenRequest_EndUserId{EndUserId: eu.ID}, Scopes: scopes,
		}))
		requireCode(t, err, connect.CodeInvalidArgument, "")
	}
	for _, ttl := range []time.Duration{0, time.Hour + time.Second, -time.Second} {
		_, err := f.svc.CreateSessionToken(app, connect.NewRequest(&pb.CreateSessionTokenRequest{
			EndUser: &pb.CreateSessionTokenRequest_EndUserId{EndUserId: eu.ID}, Scopes: []string{"runs:read"},
			Ttl: durationpb.New(ttl),
		}))
		requireCode(t, err, connect.CodeInvalidArgument, "")
	}
}

// A session token expires: after its ttl the authority says it is not live,
// and the API's authentication refuses it.
func TestSessionTokenExpires(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	app := f.as(t, f.acmeKey.Plaintext)
	eu, err := f.users.Resolve(context.Background(), "acme", "cust-1")
	require.NoError(t, err)
	resp, err := f.svc.CreateSessionToken(app, connect.NewRequest(&pb.CreateSessionTokenRequest{
		EndUser: &pb.CreateSessionTokenRequest_EndUserId{EndUserId: eu.ID}, Scopes: []string{"runs:read"},
		Ttl: durationpb.New(time.Second),
	}))
	require.NoError(t, err)
	_, _, err = auth.ClaimsForAccessToken(context.Background(), f.authority, resp.Msg.GetToken())
	require.NoError(t, err)
	tokenauthority.SetMemoryClock(f.authority, func() time.Time { return time.Now().Add(2 * time.Second) })
	_, _, err = auth.ClaimsForAccessToken(context.Background(), f.authority, resp.Msg.GetToken())
	require.ErrorIs(t, err, auth.ErrInvalidToken, "an expired session token is refused")
}

// DeleteEndUser revokes the end user's session tokens, destroys its sealed
// data, then deletes it: its chats and runs stay, and stay an end user's.
func TestDeleteEndUser(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	ctx := context.Background()
	app := f.as(t, f.acmeKey.Plaintext)
	eu, err := f.users.Resolve(ctx, "acme", "cust-1")
	require.NoError(t, err)
	other, err := f.users.Resolve(ctx, "acme", "cust-2")
	require.NoError(t, err)
	mine := f.session(t, eu.ID, fat.ScopeRunsRead)
	theirs := f.session(t, other.ID, fat.ScopeRunsRead)

	now := time.Now().UTC()
	require.NoError(t, store.CreateChat(ctx, f.env.ORM, &store.Chat{
		ID: "chat-eu", Title: "t", ProjectID: storetest.SeedProjectID, UserID: storetest.SeedUserID,
		CreatedAt: now, UpdatedAt: now, LastActive: now, EndUserID: &eu.ID,
	}))
	require.NoError(t, store.InsertWorkflowIfAbsent(ctx, f.env.ORM, &core.Workflow{
		ID: "run-eu", ChatID: "chat-eu", WorkflowName: "builtin://agent", Thread: "run-eu", CreatedAt: now,
	}))

	require.NoError(t, store.InsertAttachment(ctx, f.env.ORM, &core.Attachment{
		ID: "file-eu", UserID: storetest.SeedUserID, EndUserID: &eu.ID, Filename: "a.txt", Size: 1,
		MimeType: "text/plain", AttachmentType: "file_reference", CreatedAt: now, UpdatedAt: now,
	}))

	resp, err := f.svc.DeleteEndUser(app, connect.NewRequest(&pb.DeleteEndUserRequest{EndUser: &pb.DeleteEndUserRequest_ExternalId{ExternalId: "cust-1"}}))
	require.NoError(t, err)
	require.Equal(t, eu.ID, resp.Msg.GetEndUserId())
	require.EqualValues(t, 1, resp.Msg.GetRevokedTokens())
	require.Equal(t, []string{"acme/" + eu.ID}, f.shred.shredded, "the crypto-shred seam ran")

	_, err = f.users.Get(ctx, "acme", eu.ID)
	require.True(t, svcerr.IsNotFound(err), "the row is gone")
	_, err = f.authority.Introspect(ctx, mine.Plaintext)
	require.ErrorIs(t, err, tokenauthority.ErrInactive, "its session token is dead")
	_, err = f.authority.Introspect(ctx, theirs.Plaintext)
	require.NoError(t, err, "another end user's lives on")

	chat, err := store.GetChatRow(ctx, f.env.ORM, "chat-eu")
	require.NoError(t, err)
	require.Equal(t, &eu.ID, chat.EndUserID, "the chat keeps the id")
	run, err := store.LoadWorkflow(ctx, f.env.ORM, "run-eu")
	require.NoError(t, err)
	require.Equal(t, &eu.ID, run.EndUserID, "the run keeps the id")
	file, err := store.GetAttachment(ctx, f.env.ORM, "file-eu")
	require.NoError(t, err)
	require.NotNil(t, file, "the file stays")
	require.Equal(t, &eu.ID, file.EndUserID, "and keeps the id")

	// No token can be minted for them, so what only they may decide stays.
	for name, req := range map[string]*pb.CreateSessionTokenRequest{
		"by id":          {EndUser: &pb.CreateSessionTokenRequest_EndUserId{EndUserId: eu.ID}},
		"by external id": {EndUser: &pb.CreateSessionTokenRequest_ExternalId{ExternalId: "cust-1"}},
	} {
		req.Scopes = []string{string(fat.ScopeRunsRead)}
		_, err = f.svc.CreateSessionToken(app, connect.NewRequest(req))
		require.Equal(t, connect.CodeNotFound, connect.CodeOf(err), "%s: %v", name, err)
	}

	// The same external id is a new end user, with another id.
	again, err := f.users.Resolve(ctx, "acme", "cust-1")
	require.NoError(t, err)
	require.NotEqual(t, eu.ID, again.ID)

	_, err = f.svc.DeleteEndUser(app, connect.NewRequest(&pb.DeleteEndUserRequest{EndUser: &pb.DeleteEndUserRequest_EndUserId{EndUserId: eu.ID}}))
	requireCode(t, err, connect.CodeNotFound, "")
}

// failingTokens is an authority whose revoke fails (an outage) or which
// predates the end-user rpcs.
type failingTokens struct{ err error }

func (f failingTokens) ExchangeEndUserSessionToken(context.Context, tokenauthority.EndUserSessionRequest) (tokenauthority.EndUserSession, error) {
	return tokenauthority.EndUserSession{}, f.err
}

func (f failingTokens) RevokeEndUserTokens(context.Context, string, string) (int64, error) {
	return 0, f.err
}

// A revoke that fails leaves the end user in place: nothing is deleted while
// a session token of it might live. An authority that cannot mint session
// tokens has none to revoke, so the delete goes on, and minting is
// FailedPrecondition, never a credential error.
func TestDeleteEndUserRevokesFirst(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	outage := newFixture(t, failingTokens{err: errors.New("control plane down")})
	eu, err := outage.users.Resolve(ctx, "acme", "cust-1")
	require.NoError(t, err)
	_, err = outage.svc.DeleteEndUser(outage.as(t, outage.acmeKey.Plaintext),
		connect.NewRequest(&pb.DeleteEndUserRequest{EndUser: &pb.DeleteEndUserRequest_EndUserId{EndUserId: eu.ID}}))
	require.Error(t, err)
	_, err = outage.users.Get(ctx, "acme", eu.ID)
	require.NoError(t, err, "nothing is deleted when the revoke fails")
	require.Empty(t, outage.shred.shredded)

	older := newFixture(t, failingTokens{err: svcerr.WithCause(accesstokenclient.ErrEndUserTokensUnsupported, errors.New("404"))})
	app := older.as(t, older.acmeKey.Plaintext)
	eu, err = older.users.Resolve(ctx, "acme", "cust-1")
	require.NoError(t, err)
	_, err = older.svc.CreateSessionToken(app, connect.NewRequest(&pb.CreateSessionTokenRequest{
		EndUser: &pb.CreateSessionTokenRequest_EndUserId{EndUserId: eu.ID}, Scopes: []string{"runs:read"},
	}))
	requireCode(t, err, connect.CodeFailedPrecondition, "")
	_, err = older.svc.DeleteEndUser(app, connect.NewRequest(&pb.DeleteEndUserRequest{EndUser: &pb.DeleteEndUserRequest_EndUserId{EndUserId: eu.ID}}))
	require.NoError(t, err)
	_, err = older.users.Get(ctx, "acme", eu.ID)
	require.True(t, svcerr.IsNotFound(err))
}

// An org without Reliant Engine (Deps.Gate) is refused before anything runs.
func TestEngineGateRefusesFirst(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	gated := engine_end_user.NewTestEngineEndUser(t, engine_end_user.WithEngineEndUserDeps(engine_end_user.Deps{
		Logger: testkit.Logger(t), Config: config.Defaults(),
		EndUsers: f.users, Tokens: f.authority, Shredder: f.shred,
		Lifecycle: store.NewEngineEndUserExtStore(f.env.ORM),
		Gate:      gate{err: svcerr.WithReason(svcerr.PermissionDenied("Reliant Engine is not enabled"), "engine_not_enabled")},
	}))
	for rpc, err := range allRPCs(f.as(t, f.acmeKey.Plaintext), gated, "eu") {
		require.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "%s: %v", rpc, err)
		reason, _ := svcerr.ReasonOf(err)
		require.Equal(t, "engine_not_enabled", reason, rpc)
	}
}

type gate struct{ err error }

func (g gate) RequireEngine(context.Context, string) error { return g.err }
