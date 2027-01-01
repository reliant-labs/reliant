package regressiontest

import (
	"encoding/json"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/goexec"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/scratchmod"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const module = "example.com/shop"

// shop copies testdata/shop, a small project with a connect-go v1 handler, a
// v2 one and a component, into a module that builds against this checkout.
func shop(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("type-checks and compiles a module; runs in task test")
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("testdata/shop")); err != nil {
		t.Fatal(err)
	}
	forge, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	if err := scratchmod.Write(forge, dir, module); err != nil {
		t.Fatal(err)
	}
	return dir
}

func goTest(dir string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = goexec.WithTrimpath(append(os.Environ(), "GOFLAGS=-mod=mod", "GOPROXY=off", "GOWORK=off"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

type attrs = map[string]string

func span(id, parent string, a attrs, events ...obsbackend.SpanEvent) obsbackend.Span {
	return obsbackend.Span{SpanID: id, ParentID: parent, StatusCode: "error", Attributes: a, Events: events}
}

func event(name string, a attrs) obsbackend.SpanEvent {
	return obsbackend.SpanEvent{Name: name, Attributes: a}
}

func component(function string, more attrs) attrs {
	a := attrs{"forge.op": "x.Y", "code.function.name": function, "error_class": "server"}
	for k, v := range more {
		a[k] = v
	}
	return a
}

func issue(id string, event *obsbackend.IssueEvent) obsbackend.GetIssueResult {
	return obsbackend.GetIssueResult{Issue: obsbackend.Issue{ID: id}, LatestEvent: event}
}

const chargeStack = "goroutine 7 [running]:\nruntime/debug.Stack()\npanic({0x1, 0x2})\n\t/go/src/runtime/panic.go:1 +0x1\n" +
	"example.com/shop/internal/charge.(*service).Charge(0xc000, {0x1, 0x2})\n\t/src/internal/charge/service.go:37 +0x1\n"

var orderArgs = attrs{
	"forensics.reason":              "error",
	"forensics.arg.customer_id":     "3f0c4bd2-77aa-4c1e-9d56-0a8f6f1f2b11",
	"forensics.arg.referrer_id":     "3f0c4bd2-77aa-4c1e-9d56-0a8f6f1f2b11",
	"forensics.arg.coupon_id":       "SUMMER24",
	"forensics.arg.card_id":         "card_9f",
	"forensics.arg.note":            "[len=142]",
	"forensics.arg.receipt":         "[len=5]",
	"forensics.arg.amount":          "4155550123",
	"forensics.arg.quantity":        "4294967295",
	"forensics.arg.discount":        "37.7749",
	"forensics.arg.gift":            "true",
	"forensics.arg.status":          "STATUS_CANCELLED",
	"forensics.arg.previous_status": "STATUS_UNSPECIFIED",
	"forensics.arg.items":           "[count=240]",
	"forensics.arg.tags":            "[count=1]",
	"forensics.arg.labels":          "[count=2]",
	"forensics.arg.address.street":  "[len=11]",
	"forensics.arg.address.floor":   "-3",
	"forensics.arg.deliver_at":      "[type=Timestamp]",
}

type scenario struct {
	name  string
	issue obsbackend.GetIssueResult
	spans []obsbackend.Span
	// fails is what running the generated test prints.
	fails string
}

func scenarios() []scenario {
	return []scenario{
		{
			// A failed rpc whose request a forge browser frontend recorded.
			name:  "connect_v1",
			issue: issue("7f3a91c2-0000-4000-8000-000000000001", &obsbackend.IssueEvent{SpanID: "s", Attributes: attrs{"exception.type": "*pgconn.PgError"}}),
			spans: []obsbackend.Span{
				span("c", "", attrs{"rpc.service": "services.orders.v1.OrdersService", "rpc.method": "PlaceOrder", "forge.rpc.client": "true"}, event("forge.forensics", orderArgs)),
				span("s", "c", attrs{"rpc.method": "services.orders.v1.OrdersService/PlaceOrder", "error_class": "server"},
					event("exception", attrs{"exception.message": `duplicate key "jane@example.com" (SQLSTATE 23505)`})),
			},
			fails: "server fault: origin=example.com/shop/internal/handlers/orders.(*Service).PlaceOrder type=",
		},
		{
			// Nothing recorded but the failure of a dependency; the harness
			// cannot fill one of the handler's.
			name:  "connect_v2",
			issue: issue("sfp1-8b04d1f39a77c012", &obsbackend.IssueEvent{SpanID: "s"}),
			spans: []obsbackend.Span{
				span("s", "", attrs{"rpc.service": "services.refunds.v1.RefundsService", "rpc.method": "Refund", "error_class": "server"}),
				span("g", "s", attrs{"code.function.name": "example.com/shop/internal/gateway.Service.Pay", "error_class": "user"}),
			},
			fails: "not set up yet: supply Deps.Vault (*refunds.Vault), then delete this line",
		},
		{
			// A panic in a component, after its dependency failed.
			name:  "component",
			issue: issue("c0ffee00-0000-4000-8000-000000000002", &obsbackend.IssueEvent{SpanID: "s", Attributes: attrs{"exception.type": "runtime.errorString", "exception.stacktrace": chargeStack}}),
			spans: []obsbackend.Span{
				span("s", "", attrs{"rpc.service": "services.orders.v1.OrdersService", "rpc.method": "PlaceOrder", "error_class": "server"}),
				span("p", "s", component("example.com/shop/internal/charge.Service.Charge", nil), event("forge.forensics", attrs{
					"forensics.reason": "error", "forensics.truncated": "true",
					"forensics.arg.orderID": "ord_1042", "forensics.arg.cents": "0", "forensics.arg.at": "[type=Time]", "forensics.arg.req.amount": "250000", "forensics.arg.retryIDs": "[count=3]",
				})),
				span("g", "p", component("example.com/shop/internal/gateway.Service.Pay", nil)),
			},
			fails: "server fault: origin=example.com/shop/internal/charge.(*service).Charge type=runtime.errorString",
		},
	}
}

// The golden files are the tests users get. Each compiles, and run as it is
// it fails for the reason it should: production's failure where the recorded
// inputs are enough, otherwise "not set up yet".
func TestGenerate(t *testing.T) {
	dir := shop(t)
	for _, tc := range scenarios() {
		spec, file, err := Generate(dir, tc.issue, obsbackend.TraceResult{Spans: tc.spans})
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if tc.name == "connect_v1" && spec.Failure.Type != "*pgconn.PgError" {
			t.Errorf("dependency error type lost: %+v", spec.Failure)
		}
		if tc.name == "component" && spec.Failure.Type != "runtime.errorString" {
			t.Errorf("runtime error type lost: %+v", spec.Failure)
		}
		doc, err := json.MarshalIndent(spec, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		golden(t, tc.name+"_test.go.golden", file.Content)
		golden(t, tc.name+".json", append(doc, '\n'))
		if err := os.WriteFile(filepath.Join(dir, file.Path), file.Content, 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := goTest(dir, "test", "./"+filepath.Dir(file.Path), "-run", "^TestRegression_"+shortID(tc.issue.Issue.ID)+"$")
		if err == nil || !strings.Contains(out, tc.fails) {
			t.Errorf("%s: the generated test did not fail with %q:\n%s", tc.name, tc.fails, out)
		}
		// Who reads the output, person or tool, tells a reproduced failure
		// from a missing dependency by which of the two it says.
		for _, says := range []string{"server fault:", "not set up yet:"} {
			if strings.Contains(out, says) != strings.HasPrefix(tc.fails, says) {
				t.Errorf("%s: the output says %q: %v:\n%s", tc.name, says, strings.Contains(out, says), out)
			}
		}
	}
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", "golden", name)
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("%s changed (-update rewrites it):\n%s", name, got)
	}
}

func TestGenerateRefuses(t *testing.T) {
	dir := shop(t)
	rpc := func(service, method string) []obsbackend.Span {
		return []obsbackend.Span{span("s", "", attrs{"rpc.service": service, "rpc.method": method, "error_class": "server"})}
	}
	for name, tc := range map[string]struct {
		spans []obsbackend.Span
		want  string
	}{
		"nothing failed here":       {nil, "names a failing rpc handler or component"},
		"a user error":              {[]obsbackend.Span{span("s", "", attrs{"rpc.service": "a.B", "rpc.method": "C", "error_class": "user"})}, "names a failing rpc handler or component"},
		"another project's rpc":     {rpc("jane.v1.DoeService", "Get"), errNotInCheckout.Error()},
		"a stream":                  {rpc("services.orders.v1.OrdersService", "WatchOrders"), "unary rpcs only"},
		"a component with no New":   {[]obsbackend.Span{span("s", "", component("example.com/shop/internal/gateway.Service.Pay", nil))}, "no New(Deps)"},
		"a component outside it":    {[]obsbackend.Span{span("s", "", component("example.com/shop/../../jane.Service.Pay", nil))}, errNotInCheckout.Error()},
		"a component it has not":    {[]obsbackend.Span{span("s", "", component("example.com/shop/internal/jane.Service.Pay", nil))}, errNotInCheckout.Error()},
		"a method the type has not": {[]obsbackend.Span{span("s", "", component("example.com/shop/internal/charge.Service.Jane", nil))}, errNotInCheckout.Error()},
	} {
		_, _, err := Generate(dir, issue("abcd1234", nil), obsbackend.TraceResult{Spans: tc.spans})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		} else if strings.Contains(strings.ToLower(err.Error()), "jane") {
			t.Errorf("%s: the error quotes a recorded name: %v", name, err)
		}
	}
}

// No recorded value reaches the test or the spec, whatever is recorded and
// wherever: every string telemetry carries is set to a value of its own, and
// none may appear in the output.
func TestNoRecordedValueIsWritten(t *testing.T) {
	dir := shop(t)
	rng := rand.New(rand.NewPCG(1, 2))
	for _, tc := range scenarios() {
		tgt, located, err := firstTestable(dir, module, locate(module, tc.issue, obsbackend.TraceResult{Spans: tc.spans}))
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, p := range tgt.params {
			prefix := p.name
			if p.kind == kindMessage {
				if prefix != "" {
					prefix += "."
				}
				for _, f := range p.fields() {
					names = append(names, prefix+f.name)
				}
			}
			names = append(names, p.name)
		}
		for range 400 {
			var secrets []string
			secret := func() string {
				s := randomValue(rng)
				secrets = append(secrets, s)
				return s
			}
			args := attrs{"forensics.reason": secret(), "forensics.arg." + secret(): secret()}
			for _, n := range names {
				args["forensics.arg."+n] = secret()
			}
			is := tc.issue
			is.Issue.Title, is.Issue.Culprit, is.Issue.Service, is.Issue.ExceptionType = secret(), secret(), secret(), secret()
			is.LatestEvent = &obsbackend.IssueEvent{SpanID: tc.issue.LatestEvent.SpanID, Message: secret(), URLPath: secret(), Attributes: attrs{
				"exception.message": secret() + " (SQLSTATE JANE1)", "error": secret(), "user.id": secret(),
				"exception.stacktrace": "goroutine 1 [running]:\n" + module + "/internal/charge." + secret() + "(...)\n" + module + "/" + secret() + ".F(...)\n",
			}}
			var spans []obsbackend.Span
			for _, s := range tc.spans {
				s.Name, s.StatusMessage, s.Service = secret(), secret(), secret()
				s.Events = []obsbackend.SpanEvent{event("forge.forensics", args), event("exception", attrs{"exception.type": secret(), "exception.message": secret()})}
				spans = append(spans, s)
			}
			var c call
			for _, l := range locate(module, is, obsbackend.TraceResult{Spans: spans}) {
				if l.procedure == located.procedure && l.function == located.function {
					c = l
				}
			}
			if c.args == nil {
				t.Fatal("the target was not located again")
			}
			spec, file, err := generate(tc.issue.Issue.ID, module, is, tgt, c)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			doc, err := json.Marshal(spec)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range secrets {
				if strings.Contains(string(file.Content), s) || strings.Contains(string(doc), s) {
					t.Fatalf("%s: the recorded value %q is in the output:\n%s\n%s", tc.name, s, file.Content, doc)
				}
			}
		}
	}
}

// randomValue is a value nobody would write by chance, in one of the forms
// telemetry has.
func randomValue(rng *rand.Rand) string {
	word := func() string {
		b := make([]byte, 8)
		for i := range b {
			b[i] = byte('a' + rng.IntN(26))
		}
		return string(b)
	}
	switch rng.IntN(9) {
	case 0:
		return word() + "@example.com"
	case 1:
		return "*" + word() + "." + strings.ToUpper(word())
	case 2:
		return fmt.Sprintf("%08x-%04x-4%03x-8%03x-%012x", rng.Uint32(), rng.IntN(1<<16), rng.IntN(1<<12), rng.IntN(1<<12), rng.Int64N(1<<48))
	case 3:
		return fmt.Sprint(1_100_000 + rng.Int64N(900_000_000)) // a number, of no width's limit
	case 4:
		return fmt.Sprintf("%.4f", rng.Float64()*1e6+2000)
	case 5:
		return "STATUS_" + strings.ToUpper(word())
	case 6:
		return `"` + word() + "\"\n\tpanic(`" + word() + "`) // «os|os»"
	case 7:
		return "[type=" + word() + "]"
	}
	return word()
}

func TestSanitizer(t *testing.T) {
	s := newSanitizer(map[string]string{"a": "id-1", "b": "10000"})
	for in, want := range map[string]string{
		"0": "0", "-1000": "-1000", "1000": "1000", "1001": "1000", "-54321": "-10000", "54321": "10001",
		"32768": "32768", "-32769": "-32769", "2147483647": "2147483647", "9223372036854775807": "9223372036854775807",
		"18446744073709551615": "18446744073709551615", "4155550123": "1000000000",
	} {
		if got, kept := s.integer(in); got != want || kept != (got == in) {
			t.Errorf("integer(%s) = %s, %v; want %s", in, got, kept, want)
		}
	}
	for in, want := range map[float64]string{0: "0", 0.25: "0.5", -0.25: "-0.5", 37.7749: "37.5", 5: "5", -123456.7: "-100000.5"} {
		if got, _ := s.float(in); got != want {
			t.Errorf("float(%v) = %s, want %s", in, got, want)
		}
	}
	if a, b, again := s.id("x"), s.id("y"), s.id("x"); a != again || a == b || a == "id-1" || b == "id-1" {
		t.Errorf("placeholders %s, %s, %s: want one per ID, and none that was recorded", a, b, again)
	}
	if got := s.id("3F0C4BD2-77AA-4C1E-9D56-0A8F6F1F2B11"); !uuidRe.MatchString(got) {
		t.Errorf("a UUID's placeholder is %s", got)
	}
}

func TestGenerateNonFiniteFloats(t *testing.T) {
	dir := shop(t)
	for i, value := range []string{"NaN", "+Inf", "-Inf"} {
		is := issue(fmt.Sprintf("float%d", i), &obsbackend.IssueEvent{SpanID: "s"})
		spans := []obsbackend.Span{span("s", "", component(module+"/internal/floats.Service.Check", nil), event("forge.forensics", attrs{
			"forensics.reason": "error", "forensics.arg.x": value, "forensics.arg.y": value, "forensics.arg.z": value,
		}))}
		_, file, err := Generate(dir, is, obsbackend.TraceResult{Spans: spans})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, file.Path), file.Content, 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := goTest(dir, "test", "./"+filepath.Dir(file.Path), "-run", "^TestRegression_"+shortID(is.Issue.ID)+"$"); err != nil {
			t.Fatalf("%s: generated test failed: %v\n%s\n%s", value, err, out, file.Content)
		}
	}
}

// Only a recorded function with a telling error is a strong match.
func TestFailureMatch(t *testing.T) {
	for want, facts := range map[string][]Failure{
		MatchStrong: {{Origin: "a.F", Type: "*net.DNSError"}, {Origin: "a.F", SQLState: "23505"}, {Origin: "a.F", Type: "runtime.errorString"}},
		MatchWeak:   {{Type: "*errors.errorString"}, {Origin: "a.F", Type: "*errors.errorString"}, {Origin: "a.F"}, {Type: "*net.DNSError"}, {SQLState: "23505"}},
		MatchNone:   {{}},
	} {
		for _, f := range facts {
			if got := f.match(); got != want {
				t.Errorf("%+v is a %s match, want %s", f, got, want)
			}
		}
	}
}

func TestLocateBrowserRequestAncestry(t *testing.T) {
	client := func(id, value string) obsbackend.Span {
		return span(id, "", attrs{"rpc.service": "a.B", "rpc.method": "C", "forge.rpc.client": "true"}, event("forge.forensics", attrs{
			"forensics.reason": "error", "forensics.arg.quantity": value,
		}))
	}
	spans := []obsbackend.Span{
		client("other-client", "1"),
		span("other-server", "other-client", attrs{"rpc.method": "a.B/C", "error_class": "server"}),
		client("selected-client", "2"),
		span("bridge", "selected-client", nil),
		span("selected-server", "bridge", attrs{"rpc.method": "a.B/C", "error_class": "server"}),
	}
	is := issue("i", &obsbackend.IssueEvent{SpanID: "selected-server"})
	got := locate(module, is, obsbackend.TraceResult{Spans: spans})
	if len(got) != 1 || got[0].spanID != "selected-server" || got[0].args == nil || got[0].args.Arguments["quantity"] != "2" {
		t.Fatalf("did not select the failing call's browser request: %+v", got)
	}
	// A missing parent is not permission to use another call's arguments.
	spans[len(spans)-1].ParentID = "missing"
	got = locate(module, is, obsbackend.TraceResult{Spans: spans})
	if len(got) != 1 || got[0].args != nil {
		t.Fatalf("used unrelated browser arguments: %+v", got)
	}
}

// The deepest failure is tested; one of another branch of the trace is not.
func TestLocate(t *testing.T) {
	charge, audit := module+"/internal/charge.Service.Charge", module+"/internal/audit.Service.Write"
	spans := []obsbackend.Span{
		span("root", "loop", attrs{"rpc.service": "a.v1.B", "rpc.method": "C", "error_class": "server"}),
		span("loop", "root", component(charge, nil)), // untrusted parents may form a loop
		span("other", "", component(audit, nil)),
	}
	got := locate(module, issue("i", &obsbackend.IssueEvent{SpanID: "root", Time: time.Now()}), obsbackend.TraceResult{Spans: spans})
	if len(got) != 2 {
		t.Fatalf("located %d calls, want the event's two", len(got))
	}
	for _, c := range got {
		if c.function == audit {
			t.Error("a failure the issue's event is no part of was located")
		}
	}
	gone := locate(module, issue("i", &obsbackend.IssueEvent{Attributes: attrs{"procedure": "/a.v1.B/C"}}), obsbackend.TraceResult{})
	if len(gone) != 1 || gone[0].procedure != "/a.v1.B/C" {
		t.Errorf("without a trace, the event's rpc is %v", gone)
	}
}
