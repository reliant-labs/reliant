package obsbackend

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"
)

func TestSpanKeyAttributes(t *testing.T) {
	for _, tc := range []struct {
		name string
		span Span
		want string
	}{
		{"a canceled rpc, its error.type the same code", Span{Name: "a.v1.S/Get", Attributes: map[string]string{
			"rpc.method": "a.v1.S/Get", "rpc.response.status_code": "CANCELED", "error.type": "CANCELED"}}, "rpc=CANCELED"},
		{"an ok rpc says nothing", Span{Name: "a.v1.S/Get", Attributes: map[string]string{"rpc.grpc.status_code": "0"}}, ""},
		{"http", Span{Name: "POST x", Attributes: map[string]string{"http.response.status_code": "403", "error.type": "403"}}, "http=403"},
		{"a ClickHouse read", Span{Name: "SELECT t.otel_logs", Attributes: map[string]string{
			"db.query.summary": "SELECT t.otel_logs", "db.clickhouse.read_rows": "14012832", "db.clickhouse.read_bytes": "3221225472",
			"db.response.returned_rows": "12", "db.clickhouse.query_id": "q-1", "error.type": "TIMEOUT_EXCEEDED"}},
			"error.type=TIMEOUT_EXCEEDED read_rows=14.0M read_bytes=3.0GiB rows=12 query_id=q-1"},
		{"a bare operation shows its statement", Span{Name: "SELECT", Attributes: map[string]string{"db.query.text": "SELECT a FROM (SELECT ...)"}},
			`db="SELECT a FROM (SELECT ...)"`},
		{"a named statement does not repeat it", Span{Name: "SELECT users", Attributes: map[string]string{"db.query.text": "SELECT * FROM users"}}, ""},
	} {
		if got := FormatKVs(SpanKeyAttributes(tc.span)); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestLogReasonAndAttributes(t *testing.T) {
	attrs := map[string]string{"error": "canceled: the request was canceled", "cause": "context canceled", "code": "canceled",
		"log.file.path": "/var/log/pods/x/0.log", "logtag": "F", "procedure": "/a.v1.S/Get"}
	if got := FormatKVs(LogReason(attrs)); got != `error="canceled: the request was canceled" cause="context canceled" code=canceled` {
		t.Errorf("reason = %s", got)
	}
	kept := LogAttributes(attrs)
	if _, ok := kept["log.file.path"]; ok || kept["procedure"] != "/a.v1.S/Get" || len(kept) != 4 {
		t.Errorf("attributes = %v", kept)
	}
	if LogAttributes(map[string]string{"logtag": "F"}) != nil {
		t.Error("nothing left is nil")
	}
}

func TestSpanMessage(t *testing.T) {
	s := Span{StatusMessage: "status says", Events: []SpanEvent{{Name: "exception", Attributes: map[string]string{"exception.type": "*errors.x", "exception.message": "boom"}}}}
	if got := SpanMessage(s); got != "*errors.x: boom" {
		t.Errorf("%q", got)
	}
	s.Events = nil
	if got := SpanMessage(s); got != "status says" {
		t.Errorf("%q", got)
	}
}

func TestSpanForensics(t *testing.T) {
	event := func(attrs map[string]string) Span {
		return Span{Events: []SpanEvent{{Name: "exception"}, {Name: "forge.forensics", Attributes: attrs}}}
	}
	if f := SpanForensics(Span{Events: []SpanEvent{{Name: "exception"}}}); f != nil {
		t.Errorf("a span without the event: %v", f)
	}

	longEnum := "SUBSCRIPTION_STATUS_PAST_DUE_AWAITING_PAYMENT_METHOD"
	longType := "[type=*checkout.SubscriptionReconciliationOptionsForLegacyAccounts]"
	f := SpanForensics(event(map[string]string{
		"forensics.reason": "error", "forensics.truncated": "true", "other": "x",
		"forensics.arg.orderID": "0190b6f2-7c1e-7d3a-9f41-2b6d0c5e8a77", "forensics.arg.req.qty": "2", "forensics.arg.note": "[len=42]",
		"forensics.arg.req.state": longEnum, "forensics.arg.opts": longType, "forensics.arg.index": "[type=map[string]int]",
		// Stored before the recorder checked an ID's value.
		"forensics.arg.req.customer_id": "jane@example.com",
		"forensics.arg.blob_id":         strings.Repeat("Ab1", 20),
	}))
	want := map[string]string{
		"orderID": "0190b6f2-7c1e-7d3a-9f41-2b6d0c5e8a77", "req.qty": "2", "note": "[len=42]",
		"req.state": longEnum, "opts": longType, "index": "[type=map[string]int]",
		"req.customer_id": "[len=16]", "blob_id": "[len=60]",
	}
	if f.Reason != "error" || !f.Truncated || !maps.Equal(f.Arguments, want) {
		t.Errorf("forensics = %+v, want arguments %v", f, want)
	}
	// Historical IDs can impersonate recorder shapes or enum names: under an
	// ID's name neither escapes any check, the opaque-run one included.
	for _, value := range []string{
		"[type=jane@example.com]", "[type=password=hunter2]",
		"[type=192.168.1.20]", "[type=2001:db8::1]",
		"[type=Bearer abcdefgh12345678]", "[type=ghp_abcdefgh12345678]",
		"[type=postgres://user:password@host]",
		"[type=eyJabcde.abcdefgh.abcdefgh]",
		"AKIA1234567890ABCDEF_STATUS",
		"[type=" + strings.Repeat("aB3", 14) + "]", "[type=2fd4e1c67a2d28fced849ee1bb76e7391b93eb12]",
		"A1B2C3D4E5F6A7B8C9_D1E2F3A4B5C6D7E8F9_A1B2C3D4E5",
	} {
		t.Run(value, func(t *testing.T) {
			f := SpanForensics(event(map[string]string{
				"forensics.reason": "error", "forensics.arg.customer_id": value,
			}))
			want := fmt.Sprintf("[len=%d]", len(value))
			if got := f.Arguments["customer_id"]; got != want {
				t.Fatalf("id = %q, want %q", got, want)
			}
			if got := f.String(); got != "arguments (error): customer_id="+want {
				t.Errorf("text = %q", got)
			}
			data, err := json.Marshal(f)
			if err != nil {
				t.Fatal(err)
			}
			if got := string(data); got != `{"reason":"error","arguments":{"customer_id":"`+want+`"}}` {
				t.Errorf("JSON = %s", got)
			}
		})
	}

	// Under any other name a stored value is exempt from the opaque-run check
	// alone, and every ID-shaped spelling the recorders ever used is an ID.
	token := "[type=" + strings.Repeat("aB3", 14) + "]"
	for name, want := range map[string]string{
		"req.opts": token, "customer_id.opts": token,
		"id": "[len=49]", "req.ORDERID": "[len=49]", "req.pin_id": "[len=49]", "orderIds": "[len=49]", "req.order_uuid": "[len=49]",
	} {
		if got := SpanForensics(event(map[string]string{"forensics.arg." + name: token})).Arguments[name]; got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	for _, v := range []string{"[type=password=hunter2]", "[type=192.168.1.20]", "[type=2001:db8::1]"} {
		if got := SpanForensics(event(map[string]string{"forensics.arg.opts": v})).Arguments["opts"]; got != fmt.Sprintf("[len=%d]", len(v)) {
			t.Errorf("opts = %q", got)
		}
	}

	for _, tc := range []struct {
		f    Forensics
		want string
	}{
		{Forensics{Reason: "slow", Arguments: map[string]string{"n": "2", "note": "[len=42]", "id": "a b\x1b[2J", "at": "[type=Time]"}}, `arguments (slow): at=[type=Time] id="a b\x1b[2J" n=2 note=[len=42]`},
		{Forensics{Reason: "error", Arguments: map[string]string{"id": ""}, Truncated: true}, `arguments (error): id="" … (more were not recorded)`},
		{Forensics{Reason: "error"}, "arguments (error): none recorded"},
		// A shape does not carry an escape sequence or a line break to the terminal.
		{Forensics{Reason: "error", Arguments: map[string]string{"id": "[type=a\x1b[2J\nerrors: none]"}}, `arguments (error): id="[type=a\x1b[2J\nerrors: none]"`},
	} {
		if got := tc.f.String(); got != tc.want {
			t.Errorf("%q, want %q", got, tc.want)
		}
	}
}
