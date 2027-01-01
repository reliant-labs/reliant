package adminaction

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	connectv2 "connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/reliant-labs/forge/pkg/auth"
	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/reliant-labs/forge/pkg/svcerr"
)

const (
	testIssuer  = "https://cp.test/admin-actions"
	testEnv     = "env-1"
	testRelease = "rel-1"
	testPod     = "api-7f9c-a"

	procRefund = "/shop.v1.OrderService/RefundOrder" // admin; impersonate + dry run allowed
	procDelete = "/shop.v1.OrderService/DeleteOrder" // admin; strictest policy
	procGet    = "/shop.v1.OrderService/GetOrder"    // served, but not an admin action
)

var testActions = Procedures{
	procRefund: {Impersonate: true, DryRun: true},
	procDelete: {},
}

// envKey is one env's signing key.
type envKey struct {
	kid    string
	key    *ecdsa.PrivateKey
	signer Signer
}

func newEnvKey(t *testing.T, kid string) envKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewKeySigner(kid, key)
	if err != nil {
		t.Fatal(err)
	}
	return envKey{kid: kid, key: key, signer: s}
}

// keySet is the delivered snapshot document holding keys, dated delivered.
func keySet(t *testing.T, delivered time.Time, keys ...envKey) string {
	t.Helper()
	ks := KeySet{Issuer: testIssuer, DeliveredAt: delivered}
	for _, k := range keys {
		j, err := NewJWK(k.kid, &k.key.PublicKey)
		if err != nil {
			t.Fatal(err)
		}
		ks.Keys = append(ks.Keys, j)
	}
	raw, err := ks.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// testClock is a settable clock, starting at the current second.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newClock() *testClock { return &testClock{now: time.Now().Truncate(time.Second)} }

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// app is one pod of an app's admin listener: guard → connect v2 server with
// the admin interceptor, over a real HTTP server.
type app struct {
	t     *testing.T
	url   string
	clock *testClock
	key   envKey

	mu    sync.Mutex
	calls int
	seen  []seenCall
}

// seenCall is what a handler observed.
type seenCall struct {
	operator *Operator
	user     *auth.Claims
	userErr  error
	dryRun   bool
}

type appOpts struct {
	instance      string
	release       string
	keys          string // the delivered snapshot; default: fresh, holding the app's key
	impersonation bool
	redact        RedactFunc
	jti           JTIStore
	clock         *testClock
}

func newApp(t *testing.T, key envKey, o appOpts) *app {
	t.Helper()
	if o.clock == nil {
		o.clock = newClock()
	}
	if o.instance == "" {
		o.instance = testPod
	}
	if o.keys == "" {
		o.keys = keySet(t, time.Now(), key)
	}
	v, err := NewVerifier(VerifierConfig{
		Keys:     auth.JWKSSnapshot{Inline: o.keys},
		Issuer:   testIssuer,
		Audience: AudienceFor(testEnv),
		Release:  o.release,
		Instance: o.instance,
		JTI:      o.jti,
		Now:      o.clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	a := &app{t: t, clock: o.clock, key: key}
	ic, err := NewInterceptor(InterceptorConfig{Actions: testActions, Impersonation: o.impersonation, Redact: o.redact})
	if err != nil {
		t.Fatal(err)
	}
	order := orderDescriptor(t)
	serve := func(ctx context.Context, spec connectv2.Spec, stream connectv2.ServerStream) error {
		var req structpb.Struct
		if err := stream.Receive(&req); err != nil {
			return err
		}
		op, _ := authn.GetOperatorV2(ctx)
		user, userErr := authn.GetUserV2(ctx)
		a.mu.Lock()
		a.calls++
		a.seen = append(a.seen, seenCall{operator: op, user: user, userErr: userErr, dryRun: IsDryRun(ctx)})
		a.mu.Unlock()
		return stream.Send(newOrder(order, req.GetFields()["order_id"].GetStringValue()))
	}
	srv := connectv2.NewServer(ic)
	for _, p := range []string{procRefund, procDelete, procGet} {
		srv.Register(connectv2.Method{Spec: connectv2.Spec{StreamType: connectv2.StreamTypeUnary, Procedure: p}, Handler: serve})
	}
	mux := http.NewServeMux()
	connecthttp.Mount(mux, srv)
	g, err := NewGuard(GuardConfig{Verifier: v, Actions: testActions}, mux)
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(g)
	t.Cleanup(hs.Close)
	a.url = hs.URL
	return a
}

func (a *app) handlerCalls() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls
}

func (a *app) lastSeen() seenCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.seen) == 0 {
		a.t.Fatal("the handler never ran")
	}
	return a.seen[len(a.seen)-1]
}

// claimsFor are valid claims for proc and body, minted now by the app's clock.
func (a *app) claimsFor(proc string, body []byte) Claims {
	return Claims{
		Issuer:        testIssuer,
		Audience:      AudienceFor(testEnv),
		Subject:       "reliant:user:9b2f",
		Operator:      OperatorInfo{Email: "ana@acme.test", Roles: []string{"support"}, Via: "console", RunID: "run-1"},
		Procedure:     proc,
		RequestSHA256: BodyHash(body),
		Release:       testRelease,
		Instance:      testPod,
		Reason:        "customer asked for a refund",
		IssuedAt:      a.clock.Now(),
	}
}

func (a *app) mint(c Claims) string {
	a.t.Helper()
	tok, err := Mint(context.Background(), a.key.signer, c)
	if err != nil {
		a.t.Fatal(err)
	}
	return tok
}

// response is one raw HTTP exchange.
type response struct {
	status int
	reason string
	body   string
}

// post sends body to proc as Connect unary JSON with token, plus headers.
func (a *app) post(proc string, body []byte, token string, headers map[string]string) response {
	a.t.Helper()
	req, err := http.NewRequest(http.MethodPost, a.url+proc, bytes.NewReader(body))
	if err != nil {
		a.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return response{status: res.StatusCode, reason: res.Header.Get(svcerr.ReasonHeader), body: string(out)}
}

// wantRefused asserts a refusal with reason and HTTP status, and that the
// handler did not run.
func (a *app) wantRefused(res response, status int, reason string, callsBefore int) {
	a.t.Helper()
	if res.status != status || res.reason != reason {
		a.t.Fatalf("got HTTP %d reason %q (%s), want HTTP %d reason %q", res.status, res.reason, res.body, status, reason)
	}
	if got := a.handlerCalls(); got != callsBefore {
		a.t.Fatalf("the handler ran on a refused call (%d calls, want %d)", got, callsBefore)
	}
}

func (a *app) wantOK(res response) {
	a.t.Helper()
	if res.status != http.StatusOK {
		a.t.Fatalf("got HTTP %d reason %q: %s", res.status, res.reason, res.body)
	}
}

// noteMarked is a RedactFunc marking Order.note, as forge's admin_field
// redact marker would.
func noteMarked(fd protoreflect.FieldDescriptor) bool { return fd.Name() == "note" }

// orderDescriptor builds, at runtime,
//
//	message Order {
//	  string order_id = 1;
//	  string email    = 2 [debug_redact = true];
//	  string note     = 3;           // marked by a test's RedactFunc
//	  repeated Card cards = 4;
//	  map<string, Card> by_id = 5;
//	}
//	message Card { string last4 = 1; string number = 2 [debug_redact = true]; }
func orderDescriptor(t *testing.T) protoreflect.MessageDescriptor {
	t.Helper()
	redact := &descriptorpb.FieldOptions{DebugRedact: proto.Bool(true)}
	str := descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()
	msg := descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum()
	opt := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum()
	rep := descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum()
	field := func(name string, n int32, typ *descriptorpb.FieldDescriptorProto_Type, label *descriptorpb.FieldDescriptorProto_Label, typeName string, o *descriptorpb.FieldOptions) *descriptorpb.FieldDescriptorProto {
		f := &descriptorpb.FieldDescriptorProto{Name: proto.String(name), Number: proto.Int32(n), Type: typ, Label: label, Options: o}
		if typeName != "" {
			f.TypeName = proto.String(typeName)
		}
		return f
	}
	fdp := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("adminaction_test.proto"),
		Package: proto.String("shop.v1"),
		Syntax:  proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("Order"),
				Field: []*descriptorpb.FieldDescriptorProto{
					field("order_id", 1, str, opt, "", nil),
					field("email", 2, str, opt, "", redact),
					field("note", 3, str, opt, "", nil),
					field("cards", 4, msg, rep, ".shop.v1.Card", nil),
					field("by_id", 5, msg, rep, ".shop.v1.Order.ByIdEntry", nil),
				},
				NestedType: []*descriptorpb.DescriptorProto{{
					Name: proto.String("ByIdEntry"),
					Field: []*descriptorpb.FieldDescriptorProto{
						field("key", 1, str, opt, "", nil),
						field("value", 2, msg, opt, ".shop.v1.Card", nil),
					},
					Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
				}},
			},
			{
				Name: proto.String("Card"),
				Field: []*descriptorpb.FieldDescriptorProto{
					field("last4", 1, str, opt, "", nil),
					field("number", 2, str, opt, "", redact),
				},
			},
		},
	}
	fd, err := protodesc.NewFile(fdp, nil)
	if err != nil {
		t.Fatal(err)
	}
	return fd.Messages().ByName("Order")
}

// newOrder is an Order with every field set, its id id.
func newOrder(order protoreflect.MessageDescriptor, id string) *dynamicpb.Message {
	card := order.Fields().ByName("cards").Message()
	newCard := func(last4 string) protoreflect.Value {
		c := dynamicpb.NewMessage(card)
		c.Set(card.Fields().ByName("last4"), protoreflect.ValueOfString(last4))
		c.Set(card.Fields().ByName("number"), protoreflect.ValueOfString("4111111111111111"))
		return protoreflect.ValueOfMessage(c)
	}
	m := dynamicpb.NewMessage(order)
	f := order.Fields()
	m.Set(f.ByName("order_id"), protoreflect.ValueOfString(id))
	m.Set(f.ByName("email"), protoreflect.ValueOfString("ada@acme.test"))
	m.Set(f.ByName("note"), protoreflect.ValueOfString("call the neighbour"))
	m.Mutable(f.ByName("cards")).List().Append(newCard("1111"))
	m.Mutable(f.ByName("by_id")).Map().Set(protoreflect.ValueOfString("c1").MapKey(), newCard("2222"))
	return m
}
