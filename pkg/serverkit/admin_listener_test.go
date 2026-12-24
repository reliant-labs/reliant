package serverkit_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	connectv2 "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/reliant-labs/forge/pkg/adminaction"
	"github.com/reliant-labs/forge/pkg/auth"
	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/reliant-labs/forge/pkg/forgepb"
	"github.com/reliant-labs/forge/pkg/mcpkit"
	"github.com/reliant-labs/forge/pkg/mountkit"
	"github.com/reliant-labs/forge/pkg/serverkit"
	"github.com/reliant-labs/forge/pkg/svcerr"
)

// The fixture service, admintest.v1.OrderService:
//
//	rpc RefundOrder  — admin {roles: [billing], impersonate, dry_run}; returns a Receipt
//	rpc DeleteOrder  — admin {}                 (operator-only)
//	rpc LookupOrder  — admin {user_callable}    (operators AND end users)
//	rpc GetOrder     — not an admin action
//
//	message Receipt {
//	  string refund_id  = 1;
//	  string card_last4 = 2 [(forge.v1.admin_field) = {redact: true}];
//	  string email      = 3 [debug_redact = true];
//	}
const (
	adminSvc        = "admintest.v1.OrderService"
	adminRefundProc = "/admintest.v1.OrderService/RefundOrder"
	adminDeleteProc = "/admintest.v1.OrderService/DeleteOrder"
	adminLookupProc = "/admintest.v1.OrderService/LookupOrder"
	adminGetProc    = "/admintest.v1.OrderService/GetOrder"

	adminIssuer = "https://cp.test/admin-actions"
	adminEnvID  = "env-7"
	adminPod    = "api-7f9c-a" // the pod every fixture token is bound to
)

var adminReceipt protoreflect.MessageDescriptor

var registerAdminService = sync.OnceFunc(func() {
	adminOpt := func(a *forgepb.AdminAction) *descriptorpb.MethodOptions {
		o := &descriptorpb.MethodOptions{}
		proto.SetExtension(o, forgepb.E_Method, &forgepb.MethodOptions{Admin: a})
		return o
	}
	method := func(name, out string, o *descriptorpb.MethodOptions) *descriptorpb.MethodDescriptorProto {
		return &descriptorpb.MethodDescriptorProto{Name: proto.String(name), InputType: proto.String(".google.protobuf.Struct"), OutputType: proto.String(out), Options: o}
	}
	redactField := &descriptorpb.FieldOptions{}
	proto.SetExtension(redactField, forgepb.E_AdminField, &forgepb.AdminFieldOptions{Redact: true})
	str := descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()
	opt := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum()
	fdp := &descriptorpb.FileDescriptorProto{
		Name: proto.String("admintest/v1/orders.proto"), Package: proto.String("admintest.v1"), Syntax: proto.String("proto3"),
		Dependency: []string{"google/protobuf/struct.proto"},
		MessageType: []*descriptorpb.DescriptorProto{{
			Name: proto.String("Receipt"),
			Field: []*descriptorpb.FieldDescriptorProto{
				{Name: proto.String("refund_id"), Number: proto.Int32(1), Type: str, Label: opt, JsonName: proto.String("refundId")},
				{Name: proto.String("card_last4"), Number: proto.Int32(2), Type: str, Label: opt, JsonName: proto.String("cardLast4"), Options: redactField},
				{Name: proto.String("email"), Number: proto.Int32(3), Type: str, Label: opt, JsonName: proto.String("email"), Options: &descriptorpb.FieldOptions{DebugRedact: proto.Bool(true)}},
			},
		}},
		Service: []*descriptorpb.ServiceDescriptorProto{{
			Name: proto.String("OrderService"),
			Method: []*descriptorpb.MethodDescriptorProto{
				method("RefundOrder", ".admintest.v1.Receipt", adminOpt(&forgepb.AdminAction{Roles: []string{"billing"}, Impersonate: true, DryRun: true})),
				method("DeleteOrder", ".google.protobuf.Struct", adminOpt(&forgepb.AdminAction{})),
				method("LookupOrder", ".google.protobuf.Struct", adminOpt(&forgepb.AdminAction{UserCallable: true})),
				method("GetOrder", ".google.protobuf.Struct", nil),
			},
		}},
	}
	fd, err := protodesc.NewFile(fdp, protoregistry.GlobalFiles)
	if err != nil {
		panic(err)
	}
	if err := protoregistry.GlobalFiles.RegisterFile(fd); err != nil {
		panic(err)
	}
	adminReceipt = fd.Messages().ByName("Receipt")
})

// adminHandlers records what each handler call observed.
type adminHandlers struct {
	mu    sync.Mutex
	calls []adminCall
}

type adminCall struct {
	procedure string
	operator  *authn.Operator
	userErr   error
	dryRun    bool
}

func (h *adminHandlers) record(ctx context.Context, proc string) {
	op, _ := authn.OperatorFromContext(ctx)
	_, userErr := authn.GetUser(ctx)
	h.mu.Lock()
	h.calls = append(h.calls, adminCall{procedure: proc, operator: op, userErr: userErr, dryRun: adminaction.IsDryRun(ctx)})
	h.mu.Unlock()
}

func (h *adminHandlers) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.calls)
}

func (h *adminHandlers) last(t *testing.T) adminCall {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.calls) == 0 {
		t.Fatal("no handler ran")
	}
	return h.calls[len(h.calls)-1]
}

func newReceipt() *dynamicpb.Message {
	m := dynamicpb.NewMessage(adminReceipt)
	f := adminReceipt.Fields()
	m.Set(f.ByName("refund_id"), protoreflect.ValueOfString("rf_1"))
	m.Set(f.ByName("card_last4"), protoreflect.ValueOfString("4242"))
	m.Set(f.ByName("email"), protoreflect.ValueOfString("ada@acme.test"))
	return m
}

// routes is the fixture service as a connect-go v1 route set.
func (h *adminHandlers) routes() serverkit.Routes {
	registerAdminService()
	return serverkit.RoutesFunc(func(mux *http.ServeMux, opts ...connect.HandlerOption) []string {
		echo := func(proc string) http.Handler {
			return connect.NewUnaryHandler(proc, func(ctx context.Context, req *connect.Request[structpb.Struct]) (*connect.Response[structpb.Struct], error) {
				h.record(ctx, proc)
				return connect.NewResponse(req.Msg), nil
			}, opts...)
		}
		mux.Handle(adminRefundProc, connect.NewUnaryHandler(adminRefundProc, func(ctx context.Context, _ *connect.Request[structpb.Struct]) (*connect.Response[dynamicpb.Message], error) {
			h.record(ctx, adminRefundProc)
			return connect.NewResponse(newReceipt()), nil
		}, opts...))
		for _, p := range []string{adminDeleteProc, adminLookupProc, adminGetProc} {
			mux.Handle(p, echo(p))
		}
		return []string{adminSvc}
	})
}

// routesV2 is the fixture service as a connect-go v2 route set.
func (h *adminHandlers) routesV2() serverkit.RoutesV2 {
	registerAdminService()
	return serverkit.RoutesFuncV2(func(m *mountkit.MuxV2) []string {
		m.Register(func(srv *connectv2.Server) {
			for _, p := range []string{adminRefundProc, adminDeleteProc, adminLookupProc, adminGetProc} {
				proc := p
				srv.Register(connectv2.Method{Spec: connectv2.Spec{StreamType: connectv2.StreamTypeUnary, Procedure: proc}, Handler: func(ctx context.Context, _ connectv2.Spec, stream connectv2.ServerStream) error {
					var req structpb.Struct
					if err := stream.Receive(&req); err != nil {
						return err
					}
					h.record(ctx, proc)
					if proc == adminRefundProc {
						return stream.Send(newReceipt())
					}
					return stream.Send(&req)
				}})
			}
		})
		return []string{adminSvc}
	})
}

// anyBearer is a user authenticator that admits ANY bearer token — a dev
// validator — so a test proves the public listener refuses an operator token
// on its own, not because a validator happened to.
type anyBearer struct{}

func (anyBearer) Claims() func(context.Context) (*authn.Claims, bool) { return authn.ClaimsFromContext }

func (anyBearer) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		tok, ok := strings.CutPrefix(req.Header().Get("Authorization"), "Bearer ")
		if !ok || tok == "" {
			return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("no credential"))
		}
		return next(authn.ContextWithClaims(ctx, &authn.Claims{UserID: "user-" + tok[:min(4, len(tok))]}), req)
	}
}
func (anyBearer) WrapStreamingClient(n connect.StreamingClientFunc) connect.StreamingClientFunc {
	return n
}
func (anyBearer) WrapStreamingHandler(n connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return n
}

// operatorKey is one env's operator-token signing key.
type operatorKey struct {
	signer adminaction.Signer
	key    *ecdsa.PrivateKey
}

func newOperatorKey(t *testing.T) operatorKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := adminaction.NewKeySigner(adminEnvID+".1.1", key)
	if err != nil {
		t.Fatal(err)
	}
	return operatorKey{signer: s, key: key}
}

// keySet is the delivered JWKS snapshot holding k, delivered at delivered.
func (k operatorKey) keySet(t *testing.T, delivered time.Time) string {
	t.Helper()
	j, err := adminaction.NewJWK(k.signer.KeyID(), &k.key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := adminaction.KeySet{Issuer: adminIssuer, DeliveredAt: delivered, Keys: []adminaction.JWK{j}}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func (k operatorKey) mint(t *testing.T, proc string, body []byte, mut ...func(*adminaction.Claims)) string {
	t.Helper()
	c := adminaction.Claims{
		Issuer: adminIssuer, Audience: adminaction.AudienceFor(adminEnvID),
		Subject:       "reliant:user:9b2f",
		Operator:      adminaction.OperatorInfo{Email: "ana@acme.test", Roles: []string{"billing"}, Via: "console", RunID: "run-1"},
		Procedure:     proc,
		RequestSHA256: adminaction.BodyHash(body),
		Reason:        "customer asked",
		Instance:      adminPod,
	}
	for _, m := range mut {
		m(&c)
	}
	tok, err := adminaction.Mint(context.Background(), k.signer, c)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// adminConfig is a ready admin block for k.
func adminConfig(t *testing.T, k operatorKey) serverkit.AdminConfig {
	return serverkit.AdminConfig{
		Addr:     "127.0.0.1:0",
		Keys:     auth.JWKSSnapshot{Inline: k.keySet(t, time.Now())},
		Issuer:   adminIssuer,
		Audience: adminaction.AudienceFor(adminEnvID),
		Instance: adminPod,
	}
}

func startAdmin(t *testing.T, a *serverkit.AdminListener) string {
	t.Helper()
	if err := a.Listen(context.Background()); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_ = a.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-finished
	})
	return "http://" + a.Addr().String()
}

func newAdmin(t *testing.T, h *adminHandlers, cfg serverkit.AdminConfig) string {
	t.Helper()
	a, err := serverkit.NewAdminListener(serverkit.AdminListenerDeps{Config: cfg, Routes: h.routes(), Logger: discardLogger()})
	if err != nil {
		t.Fatal(err)
	}
	if a == nil {
		t.Fatal("NewAdminListener built no listener for routes declaring admin actions")
	}
	return startAdmin(t, a)
}

func newPublic(t *testing.T, h *adminHandlers, tools []mcpkit.Tool) string {
	t.Helper()
	chain, err := serverkit.NewChain(serverkit.ChainDeps{Auth: serverkit.AuthFor(serverkit.AudienceUser, anyBearer{}), Logger: discardLogger()})
	if err != nil {
		t.Fatal(err)
	}
	deps := serverkit.ListenerDeps{Config: loopback(), Chain: chain, Routes: h.routes(), Logger: discardLogger()}
	if tools != nil {
		deps.MCP = &mcpkit.Config{Tools: tools}
	}
	l, err := serverkit.NewListener(deps)
	if err != nil {
		t.Fatal(err)
	}
	base, _ := startListener(t, l)
	return base
}

type adminResponse struct {
	status int
	reason string
	body   string
}

func adminPost(t *testing.T, url string, body []byte, token string, headers ...string) adminResponse {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return adminResponse{status: res.StatusCode, reason: res.Header.Get(svcerr.ReasonHeader), body: string(out)}
}

func wantStatus(t *testing.T, res adminResponse, status int, reason string) {
	t.Helper()
	if res.status != status || res.reason != reason {
		t.Fatalf("got HTTP %d reason %q (%s), want HTTP %d reason %q", res.status, res.reason, res.body, status, reason)
	}
}

var orderBody = []byte(`{"order_id":"o-1"}`)

// §8 case 8: an end user calling an admin-only rpc on the public listener
// gets 404 and the handler never runs; a user_callable action and an
// ordinary rpc are served with user auth; no admin-only rpc is an MCP tool.
func TestPublicListener_AdminOnlyIs404(t *testing.T) {
	h := &adminHandlers{}
	tools := []mcpkit.Tool{
		{Name: "orders_delete_order", Procedure: adminDeleteProc, Description: "Delete."},
		{Name: "orders_get_order", Procedure: adminGetProc, Description: "Get.", ReadOnly: true},
	}
	base := newPublic(t, h, tools)

	for _, proc := range []string{adminRefundProc, adminDeleteProc} {
		res := adminPost(t, base+proc, orderBody, "user-token")
		if res.status != http.StatusNotFound {
			t.Fatalf("%s on the public listener: HTTP %d (%s), want 404", proc, res.status, res.body)
		}
	}
	if n := h.count(); n != 0 {
		t.Fatalf("an admin-only handler ran %d times on the public listener", n)
	}
	for _, proc := range []string{adminLookupProc, adminGetProc} {
		if res := adminPost(t, base+proc, orderBody, "user-token"); res.status != http.StatusOK {
			t.Fatalf("%s on the public listener: HTTP %d (%s), want 200", proc, res.status, res.body)
		}
	}

	s, err := mcpConnect(t, base, "user-token")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	names := toolNames(t, s)
	if names["orders_delete_order"] != nil {
		t.Fatal("an operator-only admin action is listed as an MCP tool on the public listener")
	}
	if names["orders_get_order"] == nil {
		t.Fatalf("the ordinary rpc's tool is missing: %v", names)
	}
}

// §8 case 5 (public half): an operator token on the public listener is
// refused, even by a user validator that would admit any bearer, and the
// handler never runs — on an admin action, a user_callable one and an
// ordinary rpc alike.
func TestPublicListener_RefusesOperatorTokens(t *testing.T) {
	h := &adminHandlers{}
	base := newPublic(t, h, nil)
	k := newOperatorKey(t)
	for _, proc := range []string{adminLookupProc, adminGetProc, adminDeleteProc} {
		res := adminPost(t, base+proc, orderBody, k.mint(t, proc, orderBody))
		wantStatus(t, res, http.StatusUnauthorized, serverkit.RefusalOperatorOnPublic)
	}
	if n := h.count(); n != 0 {
		t.Fatalf("a handler ran %d times on an operator token at the public listener", n)
	}
}

// The admin listener serves an admin action to a valid operator token: the
// handler sees the operator and no user, and redacted response fields are
// cleared.
func TestAdminListener_ServesOperator(t *testing.T) {
	h := &adminHandlers{}
	k := newOperatorKey(t)
	base := newAdmin(t, h, adminConfig(t, k))

	res := adminPost(t, base+adminRefundProc, orderBody, k.mint(t, adminRefundProc, orderBody))
	if res.status != http.StatusOK {
		t.Fatalf("HTTP %d reason %q: %s", res.status, res.reason, res.body)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(res.body), &got); err != nil {
		t.Fatalf("response %q: %v", res.body, err)
	}
	if got["refundId"] != "rf_1" || got["cardLast4"] != nil || got["email"] != nil {
		t.Fatalf("response %v: want refundId kept and the admin_field.redact and debug_redact fields cleared", got)
	}
	call := h.last(t)
	if call.operator == nil || call.operator.Email != "ana@acme.test" || call.operator.Procedure != adminRefundProc {
		t.Fatalf("handler saw operator %+v", call.operator)
	}
	if call.userErr == nil {
		t.Fatal("GetUser returned a user on a non-impersonating operator call")
	}

	// A user_callable action is served to operators too.
	if res := adminPost(t, base+adminLookupProc, orderBody, k.mint(t, adminLookupProc, orderBody)); res.status != http.StatusOK {
		t.Fatalf("user_callable action on the admin listener: HTTP %d (%s)", res.status, res.body)
	}
}

// §8 cases 1, 2 and 5 at the listener: a path that is not an admin action is
// 404 before anything is read, a token for another procedure is refused, a
// replay is refused, and a user's credential is no operator token. The
// handler never runs on any of them.
func TestAdminListener_Refusals(t *testing.T) {
	h := &adminHandlers{}
	k := newOperatorKey(t)
	base := newAdmin(t, h, adminConfig(t, k))

	res := adminPost(t, base+adminGetProc, orderBody, k.mint(t, adminGetProc, orderBody))
	if res.status != http.StatusNotFound {
		t.Fatalf("a non-admin rpc on the admin listener: HTTP %d (%s), want 404", res.status, res.body)
	}
	if res := adminPost(t, base+"/admintest.v1.Unknown/Do", orderBody, ""); res.status != http.StatusNotFound {
		t.Fatalf("an unknown path: HTTP %d, want 404", res.status)
	}
	wantStatus(t, adminPost(t, base+adminDeleteProc, orderBody, k.mint(t, adminRefundProc, orderBody)), http.StatusForbidden, adminaction.RefusalProcedure)
	wantStatus(t, adminPost(t, base+adminDeleteProc, orderBody, "user-token"), http.StatusUnauthorized, adminaction.RefusalMalformed)
	wantStatus(t, adminPost(t, base+adminDeleteProc, orderBody, ""), http.StatusUnauthorized, adminaction.RefusalMissingToken)
	if n := h.count(); n != 0 {
		t.Fatalf("a handler ran %d times on a refused call", n)
	}

	tok := k.mint(t, adminDeleteProc, orderBody)
	if res := adminPost(t, base+adminDeleteProc, orderBody, tok); res.status != http.StatusOK {
		t.Fatalf("HTTP %d (%s)", res.status, res.body)
	}
	wantStatus(t, adminPost(t, base+adminDeleteProc, orderBody, tok), http.StatusUnauthorized, adminaction.RefusalReplay)
	if n := h.count(); n != 1 {
		t.Fatalf("handler ran %d times, want 1 (the replay must not run it)", n)
	}
}

// §8 case 7: without delivered keys, or with keys older than 7 days, the
// admin listener answers Unavailable while the public listener serves as
// ever; a disabled env, or a process with no address, binds no admin
// listener at all.
func TestAdminListener_KeysAndSwitches(t *testing.T) {
	k := newOperatorKey(t)

	t.Run("not delivered", func(t *testing.T) {
		h := &adminHandlers{}
		cfg := adminConfig(t, k)
		cfg.Issuer, cfg.Audience = "", ""
		base := newAdmin(t, h, cfg)
		wantStatus(t, adminPost(t, base+adminDeleteProc, orderBody, k.mint(t, adminDeleteProc, orderBody)), http.StatusServiceUnavailable, adminaction.RefusalKeysUnavailable)
		pub := newPublic(t, h, nil)
		if res := adminPost(t, pub+adminGetProc, orderBody, "user-token"); res.status != http.StatusOK {
			t.Fatalf("the public listener is affected by the admin keys: HTTP %d", res.status)
		}
	})
	t.Run("stale", func(t *testing.T) {
		h := &adminHandlers{}
		cfg := adminConfig(t, k)
		cfg.Keys.Inline = k.keySet(t, time.Now().Add(-8*24*time.Hour))
		base := newAdmin(t, h, cfg)
		wantStatus(t, adminPost(t, base+adminDeleteProc, orderBody, k.mint(t, adminDeleteProc, orderBody)), http.StatusServiceUnavailable, adminaction.RefusalKeysUnavailable)
		if n := h.count(); n != 0 {
			t.Fatalf("handler ran on stale keys")
		}
	})
	t.Run("delivered later as files", func(t *testing.T) {
		h := &adminHandlers{}
		dir := t.TempDir()
		cfg := adminConfig(t, k)
		cfg.Issuer, cfg.Audience, cfg.Keys = "", "", auth.JWKSSnapshot{File: filepath.Join(dir, "jwks.json")}
		cfg.IssuerFile, cfg.AudienceFile = filepath.Join(dir, "issuer"), filepath.Join(dir, "audience")
		base := newAdmin(t, h, cfg)
		wantStatus(t, adminPost(t, base+adminDeleteProc, orderBody, k.mint(t, adminDeleteProc, orderBody)), http.StatusServiceUnavailable, adminaction.RefusalKeysUnavailable)
		for name, v := range map[string]string{"jwks.json": k.keySet(t, time.Now()), "issuer": adminIssuer + "\n", "audience": adminaction.AudienceFor(adminEnvID)} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(v), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if res := adminPost(t, base+adminDeleteProc, orderBody, k.mint(t, adminDeleteProc, orderBody)); res.status != http.StatusOK {
			t.Fatalf("after delivery: HTTP %d reason %q (%s)", res.status, res.reason, res.body)
		}
	})
	t.Run("off", func(t *testing.T) {
		h := &adminHandlers{}
		for name, cfg := range map[string]serverkit.AdminConfig{
			"disabled":   {Addr: "127.0.0.1:0", Disabled: true},
			"no address": {},
		} {
			a, err := serverkit.NewAdminListener(serverkit.AdminListenerDeps{Config: cfg, Routes: h.routes(), Logger: discardLogger()})
			if err != nil || a != nil {
				t.Fatalf("%s: NewAdminListener = %v, %v; want no listener and no error", name, a, err)
			}
		}
	})
}

// Routes that mount no admin action get no admin listener, and a chain
// carrying its own authenticator is refused: the admin listener's auth slot
// is always the operator's.
func TestNewAdminListener_Construction(t *testing.T) {
	k := newOperatorKey(t)
	plain := serverkit.RoutesFunc(func(mux *http.ServeMux, opts ...connect.HandlerOption) []string { return nil })
	a, err := serverkit.NewAdminListener(serverkit.AdminListenerDeps{Config: adminConfig(t, k), Routes: plain, Logger: discardLogger()})
	if err != nil || a != nil {
		t.Fatalf("no admin actions: NewAdminListener = %v, %v; want nil, nil", a, err)
	}
	h := &adminHandlers{}
	_, err = serverkit.NewAdminListener(serverkit.AdminListenerDeps{
		Config: adminConfig(t, k), Routes: h.routes(), Logger: discardLogger(),
		Chain: serverkit.ChainDeps{Auth: serverkit.AuthFor(serverkit.AudienceUser, anyBearer{})},
	})
	if err == nil || !strings.Contains(err.Error(), "Auth unset") {
		t.Fatalf("a chain with its own Auth: err = %v", err)
	}
	if _, err := serverkit.NewAdminListener(serverkit.AdminListenerDeps{Config: adminConfig(t, k)}); err == nil {
		t.Fatal("no routes: want an error")
	}
	got, err := serverkit.NewAdminListener(serverkit.AdminListenerDeps{Config: adminConfig(t, k), Routes: h.routes(), Logger: discardLogger()})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{adminDeleteProc, adminLookupProc, adminRefundProc}; strings.Join(got.Procedures(), ",") != strings.Join(want, ",") {
		t.Fatalf("Procedures() = %v, want %v", got.Procedures(), want)
	}
}

// The connect-go v2 route set is served the same way: the operator gets the
// action (with impersonation refused unless the env opts in), and the public
// listener 404s it.
func TestAdminListener_ConnectV2(t *testing.T) {
	h := &adminHandlers{}
	k := newOperatorKey(t)
	a, err := serverkit.NewAdminListener(serverkit.AdminListenerDeps{Config: adminConfig(t, k), RoutesV2: h.routesV2(), Logger: discardLogger()})
	if err != nil || a == nil {
		t.Fatalf("NewAdminListener: %v, %v", a, err)
	}
	base := startAdmin(t, a)
	res := adminPost(t, base+adminRefundProc, orderBody, k.mint(t, adminRefundProc, orderBody))
	if res.status != http.StatusOK || strings.Contains(res.body, "4242") || strings.Contains(res.body, "ada@acme.test") {
		t.Fatalf("HTTP %d: %s (want 200 with redacted fields cleared)", res.status, res.body)
	}
	if h.last(t).operator == nil {
		t.Fatal("handler saw no operator")
	}
	before := h.count()
	tok := k.mint(t, adminRefundProc, orderBody, func(c *adminaction.Claims) {
		c.Actor, c.Subject = c.Subject, "app-user-1"
	})
	wantStatus(t, adminPost(t, base+adminRefundProc, orderBody, tok), http.StatusForbidden, adminaction.RefusalImpersonation)
	if h.count() != before {
		t.Fatal("handler ran on a refused impersonation")
	}

	chain, err := serverkit.NewChainV2(serverkit.ChainDepsV2{Auth: serverkit.AuthWithCallerV2(serverkit.AudienceUser, tokenAuthV2("user-token"), authn.ClaimsFromContext), Logger: discardLogger()})
	if err != nil {
		t.Fatal(err)
	}
	l, err := serverkit.NewListener(serverkit.ListenerDeps{Config: loopback(), ChainV2: chain, RoutesV2: h.routesV2(), Logger: discardLogger()})
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := startListener(t, l)
	if res := adminPost(t, pub+adminDeleteProc, orderBody, "user-token"); res.status != http.StatusNotFound {
		t.Fatalf("v2 public listener served an operator-only action: HTTP %d", res.status)
	}
	if res := adminPost(t, pub+adminLookupProc, orderBody, "user-token"); res.status != http.StatusOK {
		t.Fatalf("v2 public listener refused a user_callable action: HTTP %d (%s)", res.status, res.body)
	}
}

// AdminConfigFromEnv reads exactly the variables forge's render sets; unset,
// it asks for no admin listener.
func TestAdminConfigFromEnv(t *testing.T) {
	// Not parallel: sets the process environment.
	for k, v := range map[string]string{
		serverkit.EnvAdminAddr: " :9444 ", serverkit.EnvAdminActionsDisabled: "", serverkit.EnvAdminImpersonation: "true",
		serverkit.EnvAdminJWKSFile: "/k/jwks.json", serverkit.EnvAdminIssuerFile: "/k/issuer", serverkit.EnvAdminAudienceFile: "/k/audience",
		serverkit.EnvAdminJWKS: "", serverkit.EnvAdminIssuer: "", serverkit.EnvAdminAudience: "",
		"FORGE_RELEASE": "rel-1", "HOSTNAME": "api-7f9c",
	} {
		t.Setenv(k, v)
	}
	got := serverkit.AdminConfigFromEnv()
	want := serverkit.AdminConfig{
		Addr: ":9444", Impersonation: true, Keys: auth.JWKSSnapshot{File: "/k/jwks.json"},
		IssuerFile: "/k/issuer", AudienceFile: "/k/audience", Release: "rel-1", Instance: "api-7f9c",
	}
	if got != want || !got.Enabled() {
		t.Fatalf("AdminConfigFromEnv = %+v, want %+v (enabled)", got, want)
	}
	t.Setenv(serverkit.EnvAdminActionsDisabled, "true")
	if serverkit.AdminConfigFromEnv().Enabled() {
		t.Fatal("FORGE_ADMIN_ACTIONS_DISABLED=true must turn the admin listener off")
	}
	t.Setenv(serverkit.EnvAdminActionsDisabled, "")
	t.Setenv(serverkit.EnvAdminAddr, "")
	if serverkit.AdminConfigFromEnv().Enabled() {
		t.Fatal("no FORGE_ADMIN_ADDR must mean no admin listener")
	}
}
