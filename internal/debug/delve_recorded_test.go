package debug

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// The recorded session in testdata/dlv-v1.27.2-session.jsonl is a real
// conversation with `dlv exec --headless --api-version=2` v1.27.2 (what forge's
// `go install .../cmd/dlv@latest` installed when it was recorded) debugging a -N -l build of this program, saved as
// dbgfixture/main.go:
//
//	package main
//
//	import (
//		"fmt"
//		"time"
//	)
//
//	func compute(i int, label string) int {
//		a := i * 2
//		raw := string([]byte{0xff, 'o', 'k'})
//		b := a + len(raw) + len(label)
//		return b
//	}
//
//	func main() {
//		go func() {
//			for {
//				time.Sleep(20 * time.Millisecond)
//			}
//		}()
//		for i := 0; ; i++ {
//			fmt.Println(compute(i, "tick"))
//			time.Sleep(50 * time.Millisecond)
//		}
//	}
//
// Each line holds one call: the method, the request a raw JSON-RPC client
// sent (only its non-zero fields), and dlv's response byte for byte. The
// replay below serves those responses to forge's own client and checks that
// every request forge sends carries the same non-zero fields under the same
// names, so the owned wire types in dlvapi are proven against what dlv
// actually accepts and sends, with no dlv on the machine. To re-record after
// a dlv upgrade, replay the requests against the new dlv and save the
// responses the same way.
const recordedSession = "testdata/dlv-v1.27.2-session.jsonl"

type recordedCall struct {
	Method   string          `json:"method"`
	Request  json.RawMessage `json:"request"`
	Response json.RawMessage `json:"response"`

	params   any // the request's params[0], zero fields pruned
	consumed bool
}

// replayDlv serves a recorded session over JSON-RPC. A call is answered by
// the first unconsumed recording of the same method whose non-zero request
// fields equal the call's. State is answered from the target's current
// state, which a Command's recorded reply moves, as dlv's own does: forge
// reads the state before most operations, more often than the recording did.
type replayDlv struct {
	t     *testing.T
	mu    sync.Mutex
	calls []*recordedCall
	state json.RawMessage // {"State": ...}, State's reply
}

func loadRecordedSession(t *testing.T) *replayDlv {
	t.Helper()
	b, err := os.ReadFile(recordedSession)
	if err != nil {
		t.Fatal(err)
	}
	r := &replayDlv{t: t}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		c := new(recordedCall)
		if err := json.Unmarshal(sc.Bytes(), c); err != nil {
			t.Fatalf("%s: %v", recordedSession, err)
		}
		var req struct{ Params []any }
		if err := json.Unmarshal(c.Request, &req); err != nil || len(req.Params) != 1 {
			t.Fatalf("%s: %s request %s: %v", recordedSession, c.Method, c.Request, err)
		}
		c.params = pruneZero(req.Params[0])
		if c.Method == "State" {
			if r.state == nil {
				r.state = resultOf(t, c.Response)
			}
			continue
		}
		r.calls = append(r.calls, c)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return r
}

func resultOf(t *testing.T, response json.RawMessage) json.RawMessage {
	t.Helper()
	var resp struct{ Result json.RawMessage }
	if err := json.Unmarshal(response, &resp); err != nil {
		t.Fatal(err)
	}
	return resp.Result
}

// pruneZero drops false, 0, "", null and empty objects and arrays, the
// values a field decodes to when it is absent.
func pruneZero(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			if p := pruneZero(e); p != nil {
				out[k] = p
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	case []any:
		if len(x) == 0 {
			return nil
		}
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = pruneZero(e)
		}
		return out
	case bool:
		if !x {
			return nil
		}
	case float64:
		if x == 0 {
			return nil
		}
	case string:
		if x == "" {
			return nil
		}
	}
	return v
}

func (r *replayDlv) serve(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go r.serveConn(conn)
	}
}

func (r *replayDlv) serveConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	dec := json.NewDecoder(conn)
	enc := json.NewEncoder(conn)
	for {
		var req struct {
			Method string
			Params []any
			ID     json.RawMessage
		}
		if err := dec.Decode(&req); err != nil {
			return
		}
		reply := r.answer(strings.TrimPrefix(req.Method, "RPCServer."), req.Params)
		reply["id"] = req.ID
		if err := enc.Encode(reply); err != nil {
			return
		}
	}
}

func (r *replayDlv) answer(method string, params []any) map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	if method == "State" {
		return map[string]any{"result": r.state, "error": nil}
	}
	var sent any
	if len(params) == 1 {
		sent = pruneZero(params[0])
	}
	for _, c := range r.calls {
		if c.consumed || c.Method != method || !reflect.DeepEqual(c.params, sent) {
			continue
		}
		c.consumed = true
		var resp map[string]any
		if err := json.Unmarshal(c.Response, &resp); err != nil {
			r.t.Errorf("recorded %s response: %v", method, err)
		}
		if method == "Command" {
			r.state = resultOf(r.t, c.Response)
		}
		return resp
	}
	got, _ := json.Marshal(sent)
	r.t.Errorf("forge sent %s %s, which the recorded session has no unconsumed call for", method, got)
	return map[string]any{"result": nil, "error": "unexpected call"}
}

func (r *replayDlv) unconsumed() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, c := range r.calls {
		if !c.consumed {
			out = append(out, c.Method+" "+string(c.Request))
		}
	}
	return out
}

// TestDelveDebugger_RecordedDlvSession drives every DelveDebugger operation
// `forge debug` and the MCP debug tools use against dlv v1.27.2's recorded
// replies: connect, function and line breakpoints (with a failing spelling),
// list, continue to a breakpoint, stack, locals, args, eval, step, goroutines,
// clear, stop.
func TestDelveDebugger_RecordedDlvSession(t *testing.T) {
	r := loadRecordedSession(t)
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go r.serve(ln)

	d := NewDelveDebugger()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(what string, got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %#v\nwant %#v", what, got, want)
		}
	}

	must(d.Connect(ln.Addr().String()))
	check("pid", d.PID(), 86514)

	bp, err := d.SetFunctionBreakpoint("main.compute", "i >= 2")
	must(err)
	check("function breakpoint", *bp, BreakpointInfo{ID: 1, File: "dbgfixture/main.go", Line: 8, FunctionName: "main.compute", Condition: "i >= 2"})

	// The absolute spelling fails (dlv's error is the recorded one), then the
	// location expression resolves by suffix.
	bp, err = d.SetLineBreakpoint([]string{"/nope/missing.go"}, "main.go", 11, "")
	must(err)
	check("line breakpoint", *bp, BreakpointInfo{ID: 3, File: "dbgfixture/main.go", Line: 11, FunctionName: "main.compute"})

	bps, err := d.ListBreakpoints()
	must(err)
	ids := make([]int, len(bps))
	for i, b := range bps {
		ids[i] = b.ID
	}
	check("breakpoint ids", ids, []int{-1, -2, 1, 3})

	stop, err := d.ContinueFor(0)
	must(err)
	check("stop", *stop, StopState{File: "dbgfixture/main.go", Line: 11, Function: "main.compute", Reason: "breakpoint", GoroutineID: 1})

	frames, err := d.Stacktrace(1)
	must(err)
	raw := string([]byte{0xff, 'o', 'k'})
	check("stack", frames, []StackFrame{
		{
			Function: "main.compute", File: "dbgfixture/main.go", Line: 11,
			Args: []Variable{
				{Name: "i", Type: "int", Value: "0"},
				{Name: "label", Type: "string", Value: "tick"},
				{Name: "~r0", Type: "int", Value: "0"},
			},
			Locals: []Variable{
				{Name: "a", Type: "int", Value: "0"},
				// Not valid UTF-8: dlv sends it in StringValueBytes, and the
				// client restores it byte for byte, as delve's own does.
				{Name: "raw", Type: "string", Value: raw},
			},
		},
		{Function: "main.main", File: "dbgfixture/main.go", Line: 22, Locals: []Variable{{Name: "i", Type: "int", Value: "0"}}},
	})

	locals, err := d.Locals()
	must(err)
	check("locals", locals, []Variable{{Name: "a", Type: "int", Value: "0"}, {Name: "raw", Type: "string", Value: raw}})

	args, err := d.Args()
	must(err)
	check("args", args, frames[0].Args)

	v, err := d.Eval("label")
	must(err)
	check("eval", *v, Variable{Name: "label", Type: "string", Value: "tick"})

	stop, err = d.StepOver()
	must(err)
	check("first step", *stop, StopState{File: "dbgfixture/main.go", Line: 12, Function: "main.compute", Reason: "step", GoroutineID: 1})
	stop, err = d.StepOver()
	must(err)
	check("second step", *stop, StopState{File: "dbgfixture/main.go", Line: 22, Function: "main.main", Reason: "step", GoroutineID: 1})

	locals, err = d.Locals()
	must(err)
	check("locals after step", locals, []Variable{{Name: "i", Type: "int", Value: "0"}})

	gs, err := d.Goroutines()
	must(err)
	if len(gs) != 6 {
		t.Fatalf("goroutines = %d, want 6", len(gs))
	}
	check("main goroutine", gs[0], GoroutineInfo{ID: 1, Status: "running", Function: "main.main", CurrentFile: "dbgfixture/main.go", CurrentLine: 22})
	check("sleeping goroutine", gs[5], GoroutineInfo{ID: 6, Status: "runnable", Function: "time.Sleep", CurrentFile: "runtime/time.go", CurrentLine: 368})

	must(d.ClearBreakpoint(1))
	must(d.Stop())

	if left := r.unconsumed(); len(left) > 0 {
		t.Errorf("recorded calls forge never made:\n%s", strings.Join(left, "\n"))
	}
}

// TestDelveDebugger_RecordedDlvError checks that dlv's error reply reaches
// the caller as dlv worded it.
func TestDelveDebugger_RecordedDlvError(t *testing.T) {
	r := loadRecordedSession(t)
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go r.serve(ln)

	c, err := newRPCClient(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	in := createBreakpointIn{}
	in.Breakpoint.File, in.Breakpoint.Line = "/nope/missing.go", 11
	if _, err = c.createBreakpoint(in); err == nil || err.Error() != "could not find file /nope/missing.go" {
		t.Fatalf("err = %v, want dlv's recorded error", err)
	}
}
