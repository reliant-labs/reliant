package mcpkit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// An InvalidArgument carrying protovalidate's violations names each field,
// so a model can correct its arguments.
func TestConnectErrorViolations(t *testing.T) {
	vs := &validate.Violations{Violations: []*validate.Violation{{
		Field:   &validate.FieldPath{Elements: []*validate.FieldPathElement{{FieldName: proto.String("name")}}},
		Message: proto.String("value is required"),
	}}}
	raw, _ := proto.Marshal(vs)
	body, _ := json.Marshal(map[string]any{
		"code": "invalid_argument", "message": "validation failed",
		"details": []map[string]string{{"type": "buf.validate.Violations", "value": base64.RawStdEncoding.EncodeToString(raw)}},
	})
	ce := decodeConnectError(400, body)
	got := ce.violations()
	if ce.Code != "invalid_argument" || len(got) != 1 || got[0] != "name: value is required" {
		t.Fatalf("%+v %v", ce, got)
	}
	if r := errorResult(ce.Code, ce.Message, got); !r.IsError {
		t.Fatal("not an error result")
	}
	if ce := decodeConnectError(503, []byte("down")); ce.Code != "unavailable" || ce.Message != "down" {
		t.Fatalf("bare status: %+v", ce)
	}
}

func TestAuthenticatedLimitsIgnoreUnrelatedCookies(t *testing.T) {
	for _, mode := range []string{"rate", "concurrency", "identity", "peer"} {
		t.Run(mode, func(t *testing.T) {
			cfg := Config{RequestsPerMinute: -1, MaxInFlight: 1, AuthenticatedKey: func(r *http.Request) string {
				return r.Header.Get("Authorization")
			}}
			if mode == "rate" {
				cfg.RequestsPerMinute, cfg.Burst, cfg.MaxInFlight = 1, 1, -1
			}
			if mode == "identity" || mode == "peer" {
				cfg.AuthenticatedKey = nil
			}
			h, err := New(cfg, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer good" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				if mode == "identity" {
					w.Header().Set(limitIdentityHeader, "user-1")
				}
				_, _ = w.Write([]byte("{}"))
			}))
			if err != nil {
				t.Fatal(err)
			}
			for i, cookie := range []string{"irrelevant=one", "irrelevant=two"} {
				r, _ := http.NewRequest(http.MethodPost, "http://localhost/mcp", nil)
				r.Header.Set("Authorization", "Bearer good")
				r.Header.Set("Cookie", cookie)
				c := &caller{req: r, credentials: true}
				if _, err := h.checkCredential(r, c); err != nil {
					t.Fatal(err)
				}
				release, ok := h.limits.acquire(h.limitKey(c))
				if i == 0 {
					if !ok {
						t.Fatal("first call refused")
					}
					defer release()
				} else if ok {
					release()
					t.Fatal("varying ignored cookie bypassed limit")
				}
			}
			if len(h.limits.keys) != 1 {
				t.Fatal("ignored cookies allocated limiter entries")
			}
		})
	}
}

func TestToolCancellationReleasesLimit(t *testing.T) {
	started := make(chan struct{})
	finished := make(chan struct{})
	h, err := New(Config{RequestsPerMinute: -1, MaxInFlight: 1}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		close(started)
		<-r.Context().Done()
		_, _ = w.Write([]byte(`{}`))
		close(finished)
	}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	outer, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/mcp", nil)
	c := &caller{req: outer, identity: "user"}
	done := make(chan struct{})
	go func() {
		// Deliberately independent of the outer HTTP context, as SDK callbacks
		// may be: caller cancellation must still reach the relay.
		_, _ = h.toolHandler(c, &Tool{Name: "test", Procedure: "/test"})(context.Background(),
			&mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Arguments: json.RawMessage(`{}`)}})
		close(done)
	}()
	testkit.Receive(t, "the relay to start", started)
	if release, ok := h.limits.acquire(h.limitKey(c)); ok {
		release()
		t.Fatal("active call did not hold the in-flight permit")
	}
	cancel()
	testkit.Receive(t, "caller cancellation to terminate the call", done)
	testkit.Receive(t, "caller cancellation to terminate the handler", finished)
	release, ok := h.limits.acquire(h.limitKey(c))
	if !ok {
		t.Fatal("canceled call retained the in-flight permit")
	}
	release()
}

func TestLimiter(t *testing.T) {
	l := newLimiter(-1, 0, 2)
	r1, ok1 := l.acquire("k")
	_, ok2 := l.acquire("k")
	if _, ok3 := l.acquire("k"); !ok1 || !ok2 || ok3 {
		t.Fatal("in-flight bound not applied")
	}
	if _, ok := l.acquire("other"); !ok {
		t.Fatal("keys share a bound")
	}
	r1()
	if _, ok := l.acquire("k"); !ok {
		t.Fatal("release did not free a slot")
	}
	b := newLimiter(60, 2, -1)
	_, a := b.acquire("k")
	_, c := b.acquire("k")
	if _, d := b.acquire("k"); !a || !c || d {
		t.Fatal("burst not applied")
	}
}

func TestNewRefusesBadTables(t *testing.T) {
	up := nopHandler{}
	if _, err := New(Config{Tools: []Tool{{Name: "a", Procedure: "/p"}, {Name: "a", Procedure: "/q"}}}, up); err == nil {
		t.Fatal("duplicate accepted")
	}
	if _, err := New(Config{Tools: []Tool{{Name: "a"}}}, up); err == nil {
		t.Fatal("empty procedure accepted")
	}
}

type nopHandler struct{}

func (nopHandler) ServeHTTP(http.ResponseWriter, *http.Request) {}

// The exporter observe.Setup installs removes a credential from the error a
// request's span records.
func TestRequestSpanExportsNoPlantedCredential(t *testing.T) {
	const secret = "not-a-real-" + "password"
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(observe.NewRedactSpanExporter(exp)))
	h := &Handler{tracer: tp.Tracer("t")}
	failure := errors.New("dial postgres://app:" + secret + "@db:5432/orders: connection refused")
	next := func(context.Context, string, mcp.Request) (mcp.Result, error) { return nil, failure }
	_, err := h.traceMiddleware(next)(t.Context(), "tools/call", &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: "get_order"}})
	if !errors.Is(err, failure) {
		t.Fatalf("err = %v, want the handler's own", err)
	}
	if got := fmt.Sprintf("%+v", exp.GetSpans()); strings.Contains(got, secret) || !strings.Contains(got, "@db:5432/orders") {
		t.Errorf("exported span: %s", got)
	}
}
