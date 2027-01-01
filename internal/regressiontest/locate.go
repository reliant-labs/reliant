package regressiontest

import (
	"errors"
	"slices"
	"strings"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/svcerr"
)

// call is the failing call, as recorded. Its strings are untrusted: resolve
// matches them against the project and nothing prints them.
type call struct {
	// procedure is an rpc's "/pkg.Service/Method"; function a component's
	// "<import path>.<Interface>.<Method>". One is set.
	procedure, function string
	spanID              string
	args                *obsbackend.Forensics
	deps                []failedCall
	// spans are the target's failing spans and those beneath them.
	spans []obsbackend.Span
}

type failedCall struct{ function, class string }

// errNoTarget: nothing in the telemetry says what failed in this project.
var errNoTarget = errors.New("neither the issue's newest event nor its trace names a failing rpc handler or component of this project; " +
	"regression tests cover Go handlers and components only")

// locate lists the failing operations, deepest first: the call nearest the
// cause, whose test depends on the least. One that recorded no arguments (a
// panic, or a rate-limited event) keeps its place: testing its caller instead
// would replace the code that failed with a mock.
//
// A trace can hold several failures, so only operations above or below the
// span the issue's event belongs to count.
func locate(module string, issue obsbackend.GetIssueResult, trace obsbackend.TraceResult) []call {
	t := newSpanTree(trace.Spans)
	event := ""
	if issue.LatestEvent != nil {
		event = issue.LatestEvent.SpanID
	}
	failing := obsbackend.ErrorSpans(trace.Spans)
	slices.SortStableFunc(failing, func(a, b obsbackend.Span) int { return t.depth(b.SpanID) - t.depth(a.SpanID) })
	var out []call
	for _, s := range failing {
		class := s.Attributes[observe.ErrorClassKey]
		if class == svcerr.ClassUser.String() || class == svcerr.ClassCanceled.String() || !t.related(s.SpanID, event) {
			continue
		}
		c := call{procedure: serverProcedure(s), function: componentFunction(module, s), spanID: s.SpanID, args: obsbackend.SpanForensics(s)}
		if c.procedure == "" && c.function == "" {
			continue
		}
		for _, d := range failing {
			if t.under(d.SpanID, s.SpanID) {
				c.spans = append(c.spans, d)
			}
			if fn, _ := obsbackend.SpanCode(d); fn != "" && d.ParentID == s.SpanID {
				c.deps = append(c.deps, failedCall{fn, d.Attributes[observe.ErrorClassKey]})
			}
		}
		out = append(out, c)
	}
	if len(out) == 0 && issue.LatestEvent != nil && issue.LatestEvent.Attributes[obsquery.LogKeyProcedure] != "" {
		// The trace is gone, or names nothing that failed: the event is a log
		// record, which names the rpc.
		out = []call{{procedure: issue.LatestEvent.Attributes[obsquery.LogKeyProcedure], spanID: event}}
	}
	for i, c := range out {
		// Without a request on the server's span, the nearest browser
		// ancestor that made this call may have recorded it. A sibling
		// request to the same procedure is not this call's input.
		id := c.spanID
		for range len(t) + 1 {
			s, ok := t[id]
			if !ok || c.procedure == "" || out[i].args != nil {
				break
			}
			if procedureOf(s) == c.procedure && s.Attributes["forge.rpc.client"] == "true" {
				out[i].args = obsbackend.SpanForensics(s)
				break
			}
			id = s.ParentID
		}
	}
	return out
}

// procedureOf is an rpc span's "/<service>/<method>": its attributes' (the
// browser runtime splits the two, otelconnect writes both as rpc.method), or
// its name, which observe.TracingInterceptor sets to the procedure.
func procedureOf(s obsbackend.Span) string {
	switch svc, m := s.Attributes["rpc.service"], s.Attributes["rpc.method"]; {
	case strings.Contains(m, "/"):
		return "/" + strings.TrimPrefix(m, "/")
	case svc != "" && m != "":
		return "/" + svc + "/" + m
	}
	if strings.HasPrefix(s.Name, "/") && strings.Count(s.Name, "/") == 2 {
		return s.Name
	}
	return ""
}

func serverProcedure(s obsbackend.Span) string {
	if strings.EqualFold(s.Kind, "client") || s.Attributes["forge.rpc.client"] == "true" {
		return ""
	}
	return procedureOf(s)
}

func componentFunction(module string, s obsbackend.Span) string {
	if fn, _ := obsbackend.SpanCode(s); s.Attributes[observe.AttrForgeOp] != "" && strings.HasPrefix(fn, module+"/") {
		return fn
	}
	return ""
}

// spanTree answers how a trace's spans nest.
type spanTree map[string]obsbackend.Span

func newSpanTree(spans []obsbackend.Span) spanTree {
	t := spanTree{}
	for _, s := range spans {
		t[s.SpanID] = s
	}
	return t
}

// under reports whether id is top or beneath it. The walk is bounded: a
// trace is untrusted, and its parents may form a loop.
func (t spanTree) under(id, top string) bool {
	for range len(t) + 1 {
		if id == top {
			return true
		}
		id = t[id].ParentID
	}
	return false
}

func (t spanTree) related(a, b string) bool {
	if _, ok := t[b]; !ok {
		return true // the event's span was not read
	}
	return t.under(a, b) || t.under(b, a)
}

func (t spanTree) depth(id string) int {
	n := 0
	for s, ok := t[id]; ok && n <= len(t); s, ok = t[s.ParentID] {
		n++
	}
	return n
}
