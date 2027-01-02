package approval_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	forgeauth "github.com/reliant-labs/forge/pkg/auth"
	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	approval "github.com/reliant-labs/reliant/internal/handlers/approval"
)

// freeChat is the signaler of a chat nothing holds.
func freeChat() *approval.MockSignaler {
	return &approval.MockSignaler{SaveDecisionFunc: func(ctx context.Context, _ string, save func(context.Context) error) error { return save(ctx) }}
}

// personRepo is a repository holding one pending approval in a chat the
// test user owns, recording what the handler reads and writes.
func personApprovals() *approval.MockApprovals {
	return &approval.MockApprovals{
		GetApprovalFunc: func(_ context.Context, id string) (*db.Approval, error) {
			return &db.Approval{ID: id, ChatID: "chat-1", Status: int32(pb.ApprovalStatus_APPROVAL_STATUS_PENDING),
				ApprovalType: int32(pb.ApprovalType_APPROVAL_TYPE_TOOL_CALL)}, nil
		},
		ListPendingApprovalsByChatFunc: func(context.Context, string) ([]*db.Approval, error) { return nil, nil },
	}
}

func personRepo() *approval.MockRepository {
	return &approval.MockRepository{
		RunTxFunc:            func(ctx context.Context, _ orm.TxPolicy, f func(context.Context) error) error { return f(ctx) },
		CreateChatUpdateFunc: func(context.Context, string, pb.ChatUpdateType, string, string) error { return nil },
	}
}

// personWrites resolves personRepo's approval, recording nothing.
func personWrites() *approval.MockApprovalWriter {
	return &approval.MockApprovalWriter{
		GetApprovalFunc: personApprovals().GetApprovalFunc,
		DecideApprovalFunc: func(context.Context, string, int32, *string, *string, *string, string) error {
			return nil
		},
	}
}

// personChats is the chat reader for personRepo: the chat is the test user's.
func personChats() *approval.MockChats {
	return &approval.MockChats{GetChatRowFunc: func(_ context.Context, id string) (*db.ChatRow, error) {
		return &db.ChatRow{ID: id, UserID: "test-user"}, nil
	}}
}

// decisions are the four RPCs that resolve an approval.
var decisions = []struct {
	name string
	call func(*approval.Service, context.Context) error
}{
	{"Approve", func(s *approval.Service, ctx context.Context) error {
		_, err := s.Approve(ctx, connect.NewRequest(&pb.ApproveRequest{RequestId: "a-1"}))
		return err
	}},
	{"Deny", func(s *approval.Service, ctx context.Context) error {
		_, err := s.Deny(ctx, connect.NewRequest(&pb.DenyRequest{RequestId: "a-1"}))
		return err
	}},
	{"BatchApprove", func(s *approval.Service, ctx context.Context) error {
		_, err := s.BatchApprove(ctx, connect.NewRequest(&pb.BatchApproveRequest{RequestIds: []string{"a-1", "a-2"}}))
		return err
	}},
	{"BatchDeny", func(s *approval.Service, ctx context.Context) error {
		_, err := s.BatchDeny(ctx, connect.NewRequest(&pb.BatchDenyRequest{RequestIds: []string{"a-1", "a-2"}}))
		return err
	}},
}

func asCaller(c auth.Credential) context.Context {
	return auth.WithCredential(auth.WithUser(context.Background(), "test-user", "authenticated", ""), c)
}

// asToken is a context authenticated by the access token p, as the auth
// interceptor leaves it.
func asToken(p *fat.Principal) context.Context {
	return auth.WithMachineToken(asCaller(auth.CredentialAccessToken), p)
}

// asBrowserSession is a context the authenticator leaves for a person's
// sign-in cookie: a server-side session id read from the cookie.
func asBrowserSession() context.Context {
	return asMethod(auth.CredentialBrowserSession, authn.Method{Channel: authn.ChannelCookie, Credential: forgeauth.CredentialSession})
}

func asMethod(c auth.Credential, m authn.Method) context.Context {
	return authn.ContextWithAuthMethod(asCaller(c), m)
}

func principal(res *fat.Resource, scopes ...fat.Scope) *fat.Principal {
	return &fat.Principal{TokenID: "tok-1", ActingUserID: "test-user", Scopes: fat.SetOf(scopes...), Resource: res}
}

// An approval means a person decided it (reliant #2123; owner decision
// 2026-11-19: approvals need a cookie session): a credential an agent or a
// script can hold — the CLI login and API tokens, an OAuth client's token,
// the managed identity's token, a browser-session credential with no cookie
// session behind it, or a context nothing classified — is refused before anything is read or written, on every RPC that
// resolves one, even for the chat's owner.
func TestDecisionsRefuseCredentialsSoftwareHolds(t *testing.T) {
	t.Parallel()
	for _, cred := range []auth.Credential{auth.CredentialAccessToken, auth.CredentialOAuthClient, auth.CredentialIdentityToken, auth.CredentialBrowserSession, auth.CredentialUnknown} {
		for _, d := range decisions {
			t.Run(d.name+" with "+cred.String(), func(t *testing.T) {
				t.Parallel()
				repo, approvals, writes := personRepo(), personApprovals(), personWrites()
				svc := approval.NewTestApproval(t, approval.WithApprovalDeps(approval.Deps{Repo: repo, ApprovalWrites: writes, Deliveries: personDeliveries(), Approvals: approvals, Chats: personChats()}))

				err := d.call(svc, asCaller(cred))

				require.Error(t, err)
				require.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "err = %v", err)
				ce := svcerr.ToConnect(err)
				require.Equal(t, auth.ReasonPersonRequired, ce.Meta().Get(svcerr.ReasonHeader))
				require.Contains(t, ce.Message(), "Reliant app")
				require.Zero(t, approvals.CallCount("GetApproval"), "nothing is read for a refused caller")
				require.Zero(t, writes.CallCount("DecideApproval"), "nothing is written for a refused caller")
			})
		}
	}
}

// A person signed in to the app decides approvals as before, and so does the
// self-host shared key, which cannot tell a person from an agent at all.
func TestDecisionsAcceptAPerson(t *testing.T) {
	t.Parallel()
	for _, cred := range []auth.Credential{auth.CredentialSession, auth.CredentialSharedKey} {
		for _, d := range decisions {
			t.Run(d.name+" with "+cred.String(), func(t *testing.T) {
				t.Parallel()
				repo, approvals, writes := personRepo(), personApprovals(), personWrites()
				svc := approval.NewTestApproval(t, approval.WithApprovalDeps(approval.Deps{Repo: repo, ApprovalWrites: writes, Deliveries: personDeliveries(), Approvals: approvals, Chats: personChats(), Signals: freeChat()}))

				require.NoError(t, d.call(svc, asCaller(cred)))
				require.NotZero(t, writes.CallCount("DecideApproval"))
			})
		}
	}
}

// Listing approvals is not deciding one: the CLI's `workflow follow` and
// `supervise` read them with the CLI login.
func TestListApprovalsAcceptsAnAccessToken(t *testing.T) {
	t.Parallel()
	repo, approvals := personRepo(), personApprovals()
	svc := approval.NewTestApproval(t, approval.WithApprovalDeps(approval.Deps{Repo: repo, ApprovalWrites: personWrites(), Deliveries: personDeliveries(), Approvals: approvals, Chats: personChats()}))

	_, err := svc.ListApprovalsByChat(asCaller(auth.CredentialAccessToken),
		connect.NewRequest(&pb.ListApprovalsByChatRequest{ChatId: "chat-1"}))
	require.NoError(t, err)
}

// The credential matrix of the decision rpcs, at the handler: the authority,
// whatever the interceptor in front of it did.
func TestDecisionsCredentialMatrix(t *testing.T) {
	t.Parallel()
	daemon := &fat.Resource{Kind: fat.ResourceDaemon, ID: "daemon-1"}
	cases := []struct {
		name   string
		ctx    context.Context
		reason string // "" = allowed
		scopes string // the scope_missing header
	}{
		{"supabase session (until cutover)", asCaller(auth.CredentialSession), "", ""},
		{"shared key", asCaller(auth.CredentialSharedKey), "", ""},
		{"browser session", asBrowserSession(), "", ""},
		// A browser-session credential with no cookie-session method behind it
		// is a context nothing authenticated as one: refused.
		{"browser session credential without its method", asCaller(auth.CredentialBrowserSession), auth.ReasonPersonRequired, ""},
		{"browser session credential, bearer method", asMethod(auth.CredentialBrowserSession, authn.Method{Channel: authn.ChannelAuthorization, Credential: forgeauth.CredentialSession}), auth.ReasonPersonRequired, ""},
		{"browser session credential, token in the cookie", asMethod(auth.CredentialBrowserSession, authn.Method{Channel: authn.ChannelCookie, Credential: forgeauth.CredentialToken}), auth.ReasonPersonRequired, ""},
		{"identity bearer token", asCaller(auth.CredentialIdentityToken), auth.ReasonPersonRequired, ""},
		// rlat_ never decides (owner decision 2026-11-19), approvals:decide included.
		{"approvals:decide", asToken(principal(nil, fat.ScopeApprovalsDecide)), auth.ReasonPersonRequired, ""},
		{"approvals:decide with other scopes", asToken(principal(nil, fat.ScopeApprovalsDecide, fat.ScopeInboxManage, fat.ScopeRunsControl)), auth.ReasonPersonRequired, ""},
		{"reliant:api", asToken(principal(nil, fat.ScopeReliantAPI)), auth.ReasonPersonRequired, ""},
		{"wrong scope", asToken(principal(nil, fat.ScopeInboxManage, fat.ScopeQuestionsAnswer)), auth.ReasonPersonRequired, ""},
		{"daemon-bound reliant:api", asToken(principal(daemon, fat.ScopeReliantAPI)), auth.ReasonMachineCredentialCannotDecide, ""},
		{"daemon-bound approvals:decide", asToken(principal(daemon, fat.ScopeApprovalsDecide)), auth.ReasonMachineCredentialCannotDecide, ""},
		{"daemon PAT", asToken(principal(nil, fat.ScopeDaemonConnect, fat.ScopeApprovalsDecide)), auth.ReasonMachineCredentialCannotDecide, ""},
		{"wildcard daemon credential", asToken(&fat.Principal{ActingUserID: "test-user", AllScopes: true, Scopes: fat.SetOf(fat.ScopeApprovalsDecide, fat.ScopeReliantAPI)}), auth.ReasonMachineCredentialCannotDecide, ""},
		{"access token with no principal", asCaller(auth.CredentialAccessToken), auth.ReasonPersonRequired, ""},
		{"oauth client", asCaller(auth.CredentialOAuthClient), auth.ReasonPersonRequired, ""},
	}
	for _, tc := range cases {
		for _, d := range decisions {
			t.Run(tc.name+"/"+d.name, func(t *testing.T) {
				t.Parallel()
				repo, approvals, writes := personRepo(), personApprovals(), personWrites()
				svc := approval.NewTestApproval(t, approval.WithApprovalDeps(approval.Deps{Repo: repo, ApprovalWrites: writes, Deliveries: personDeliveries(), Approvals: approvals, Chats: personChats(), Signals: freeChat()}))

				err := d.call(svc, tc.ctx)

				if tc.reason == "" {
					require.NoError(t, err)
					require.NotZero(t, writes.CallCount("DecideApproval"))
					return
				}
				require.Error(t, err)
				require.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "err = %v", err)
				ce := svcerr.ToConnect(err)
				require.Equal(t, tc.reason, ce.Meta().Get(svcerr.ReasonHeader))
				require.Equal(t, tc.scopes, ce.Meta().Get(fat.ScopesHeader))
				require.Zero(t, approvals.CallCount("GetApproval"), "nothing is read for a refused caller")
				require.Zero(t, writes.CallCount("DecideApproval"), "nothing is written for a refused caller")
			})
		}
	}
}

// An unbound wildcard (a daemon's credential) whose resolved scopes hold
// approvals:decide and no daemon scope is refused as a machine on the
// production path: the principal the control-plane introspection adapter
// builds must keep the wildcard marker the gate reads.
func TestDecisionsRefuseAnIntrospectedWildcard(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"active":true,"tokenId":"tok-1","orgId":"org-1","actingUserId":"test-user",
			"scopes":["approvals:decide","reliant:api"],"allScopes":true}`))
	}))
	t.Cleanup(srv.Close)
	client := accesstokenclient.New(accesstokenclient.Deps{BaseURL: srv.URL, Sign: func() (string, error) { return "signed", nil }})
	p, err := client.Introspect(context.Background(), fat.Prefix+strings.Repeat("A1b2", 8))
	require.NoError(t, err)
	require.Nil(t, p.Resource)
	require.True(t, p.Scopes.Has(fat.ScopeApprovalsDecide))
	require.False(t, p.Scopes.Has(fat.ScopeDaemonConnect) || p.Scopes.Has(fat.ScopeDaemonResume))

	for _, d := range decisions {
		t.Run(d.name, func(t *testing.T) {
			t.Parallel()
			repo, approvals, writes := personRepo(), personApprovals(), personWrites()
			svc := approval.NewTestApproval(t, approval.WithApprovalDeps(approval.Deps{Repo: repo, ApprovalWrites: writes, Deliveries: personDeliveries(), Approvals: approvals, Chats: personChats()}))

			err := d.call(svc, asToken(p))

			require.Error(t, err)
			require.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "err = %v", err)
			require.Equal(t, auth.ReasonMachineCredentialCannotDecide, svcerr.ToConnect(err).Meta().Get(svcerr.ReasonHeader))
			require.Zero(t, writes.CallCount("DecideApproval"), "nothing is written for a refused caller")
		})
	}
}

// personDeliveries records and settles the debt of a decision, which these tests
// do not look at.
func personDeliveries() *approval.MockDecisionDeliveries {
	return &approval.MockDecisionDeliveries{
		OweDecisionDeliveryFunc:    func(context.Context, string, time.Time) error { return nil },
		SettleDecisionDeliveryFunc: func(context.Context, string) error { return nil },
	}
}
