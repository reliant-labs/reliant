package obsquery

import (
	"strings"
	"testing"
)

// A span exception is projected into a log-shaped record the sfp rules read:
// the span name as the scope, the message as the body, the rpc or route as the
// procedure, and only the attributes that are set.
func TestSpanExceptionRecordProjectsTheSpanIntoALogRecord(t *testing.T) {
	rpc := SpanExceptionRecord(SpanException{ServiceName: "api", SpanName: "jobs.v1.JobService/ListJobs",
		SpanAttributes:  map[string]string{"rpc.service": "jobs.v1.JobService", "rpc.method": "ListJobs", "http.route": "/ignored", "user.id": "u1", "other": "dropped"},
		EventAttributes: map[string]string{"exception.type": "*pgconn.PgError", "exception.message": "relation does not exist", "exception.stacktrace": "frames"}})
	if rpc.ServiceName != "api" || rpc.ScopeName != "jobs.v1.JobService/ListJobs" || rpc.Body != "relation does not exist" {
		t.Errorf("record = %+v", rpc)
	}
	want := map[string]string{
		LogKeyProcedure: "/jobs.v1.JobService/ListJobs", LogKeyExceptionType: "*pgconn.PgError", LogKeyExceptionMessage: "relation does not exist",
		LogKeyExceptionStacktrace: "frames", "user.id": "u1", LogKeyIssueInput: IssueInputSpanException,
	}
	if len(rpc.Attributes) != len(want) {
		t.Errorf("attributes = %v, want %v", rpc.Attributes, want)
	}
	for k, v := range want {
		if rpc.Attributes[k] != v {
			t.Errorf("attributes[%s] = %q, want %q", k, rpc.Attributes[k], v)
		}
	}

	route := SpanExceptionRecord(SpanException{ServiceName: "py", SpanName: "POST /orders",
		SpanAttributes:  map[string]string{"http.route": "/orders", "rpc.method": "no-service", "code.function": "create_order", "code.filepath": "orders.py"},
		EventAttributes: map[string]string{"exception.type": "KeyError", "exception.message": "'sku'"}})
	if route.Attributes[LogKeyProcedure] != "/orders" || route.Attributes[LogKeyCodeFunction] != "create_order" || route.Attributes[LogKeyCodeFile] != "orders.py" {
		t.Errorf("an http span's procedure is its route, and the old code.* keys are read: %v", route.Attributes)
	}
	if ServerIssueCulprit(route) != "orders.py in create_order" {
		t.Errorf("culprit = %q", ServerIssueCulprit(route))
	}
	bare := SpanExceptionRecord(SpanException{ServiceName: "py", SpanName: "parse_amount", EventAttributes: map[string]string{"exception.type": "ValueError", "exception.message": "bad 'x'"}})
	if ServerIssueCulprit(bare) != "parse_amount" || ServerTitle(bare) != "ValueError: bad <str>" {
		t.Errorf("with no code location the span name is the culprit: %q, %q", ServerIssueCulprit(bare), ServerTitle(bare))
	}
	// The span name stands where the logger scope does: two spans throwing the
	// same exception are two issues, one span throwing it with changing ids one.
	other := SpanExceptionRecord(SpanException{ServiceName: "py", SpanName: "parse_quantity", EventAttributes: bare.Attributes})
	again := SpanExceptionRecord(SpanException{ServiceName: "py", SpanName: "parse_amount", EventAttributes: map[string]string{"exception.type": "ValueError", "exception.message": "bad 'y'"}})
	if ServerFingerprint(bare) == ServerFingerprint(other) || ServerFingerprint(bare) != ServerFingerprint(again) {
		t.Error("span exceptions must group by span and message template")
	}
}

// Every server-issue statement, and local release health's new issues, read
// the span exception records beside otel_logs, with each duplicate rule.
func TestServerIssueStatementsReadSpanExceptionRecords(t *testing.T) {
	fp := "0123456789abcdef"
	stmts := map[string]func() (Stmt, error){
		"issues":       ServerIssues{Scope: issueScope(), Limit: 5}.Compile,
		"events":       ServerIssueEvents{Scope: issueScope(), Fingerprint: fp, Limit: 5}.Compile,
		"versions":     ServerIssueVersions{Scope: issueScope(), Fingerprint: fp}.Compile,
		"co-occurring": ServerIssueCoOccurring{Scope: issueScope(), Fingerprint: fp}.Compile,
		"incidents":    ServerIssueIncidents{Scope: issueScope()}.Compile,
	}
	for name, compile := range stmts {
		st, err := compile()
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"FROM default.otel_traces",
			"has(`Events.Name`, 'exception')",
			// 2, 3, 4 and 5 of the rules
			"(TraceId, ServiceName) IN (SELECT TraceId, ServiceName FROM default.otel_traces",
			"WITH RECURSIVE exception_ancestors AS (",
			"INNER JOIN exception_ancestors AS a ON (p.TraceId, p.SpanId, p.ServiceName) = (a.TraceId, a.SpanId, a.ServiceName)",
			"WHERE p.ParentSpanId != '' AND NOT has(a.path, p.SpanId)",
			"(TraceId, ServiceName) NOT IN (SELECT TraceId, ServiceName FROM default.otel_logs",
			IssueRecordsCoverSQL,
			"SpanAttributes['forge.probe'] = 'true'",
		} {
			if !strings.Contains(st.SQL, want) {
				t.Errorf("%s lacks %q:\n%s", name, want, st.SQL)
			}
		}
		if strings.Contains(st.SQL, "FROM default.otel_logs\nWHERE") {
			t.Errorf("%s still reads otel_logs alone:\n%s", name, st.SQL)
		}
	}
	// Scope.EnvIDColumn: both halves carry the column the env filter reads.
	s := issueScope()
	s.EnvIDColumn = true
	st, err := ServerIssues{Scope: s, Limit: 5}.Compile()
	if err != nil {
		t.Fatal(err)
	}
	// The logs half, the span half and the span half's inner select.
	if n := strings.Count(st.SQL, "ResourceAttributes, EnvId"); n != 3 {
		t.Errorf("EnvId must be selected by both halves (%d of 3):\n%s", n, st.SQL)
	}
}

// The log record wins over the span: what covers a trace is every issue
// failure record and every record forge's error-class policy classed, so a
// caller's deadline logged at WARN keeps its span exception out too.
func TestIssueRecordsCoverWhatTheLogPolicyClassed(t *testing.T) {
	for _, want := range []string{ServerFailureOrCrashFilterSQL, "LogAttributes['error_class'] != ''"} {
		if !strings.Contains(IssueRecordsCoverSQL, want) {
			t.Errorf("IssueRecordsCoverSQL lacks %q: %s", want, IssueRecordsCoverSQL)
		}
	}
}
