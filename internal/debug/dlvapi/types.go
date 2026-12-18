// Package dlvapi declares the part of Delve's JSON-RPC API (API version 2)
// that forge speaks to a dlv server.
//
// forge runs the external `dlv` binary and talks to it over JSON-RPC, so it
// needs Delve's wire shapes, not Delve: importing
// github.com/go-delve/delve/service/api for them linked delve's pkg/proc,
// DWARF readers and eBPF support (cilium/ebpf, x/arch) into the forge binary,
// about 5.5 MB stripped, for a handful of structs.
//
// Each type mirrors the same-named type in delve v1.27.2 service/api/types.go
// (the dlv release `go install github.com/go-delve/delve/cmd/dlv@latest`
// installs as of this writing, and the one the recorded-session test
// replays; API version 2 is stable across dlv releases),
// with only the fields forge reads or writes. The JSON names are delve's
// exactly: a delve field without a json tag is encoded under its Go name, so
// a field here keeps delve's Go name, or carries delve's tag. A field delve
// sends that is not declared here is ignored on decode; a request field
// omitted here decodes on the server as its zero value, which is what forge
// sent before. Add a field by copying it, tag and all, from delve.
//
//forge:exclude-contract: Delve's JSON-RPC wire types, a data vocabulary internal/debug encodes and decodes; the only exported methods are on those values (Function.Name, Variable's json.Unmarshaler), and nothing substitutes them
package dlvapi

import "encoding/json"

// API version 2 command names for RPCServer.Command (DebuggerCommand.Name).
// types.go:498-535.
const (
	Continue = "continue"
	Step     = "step"
	StepOut  = "stepOut"
	Next     = "next"
	Halt     = "halt"
)

// DebuggerState is the debugger's current context. types.go:21.
type DebuggerState struct {
	// Running is true while the target executes; nothing else is filled in.
	Running bool
	// CurrentThread is the currently selected thread.
	CurrentThread *Thread `json:"currentThread,omitempty"`
	// SelectedGoroutine is the currently selected goroutine.
	SelectedGoroutine *Goroutine `json:"currentGoroutine,omitempty"`
	// Threads lists every thread of the target.
	Threads []*Thread
	// Exited reports that the target process has exited.
	Exited     bool `json:"exited"`
	ExitStatus int  `json:"exitStatus"`
}

// Breakpoint is a breakpoint or tracepoint. types.go:81.
type Breakpoint struct {
	ID           int    `json:"id"`
	File         string `json:"file"`
	Line         int    `json:"line"`
	FunctionName string `json:"functionName,omitempty"`
	// Cond is the breakpoint condition.
	Cond string
	// Tracepoint marks a tracepoint: delve logs the hit and continues.
	Tracepoint bool `json:"continue"`
	// TraceReturn marks a breakpoint at a traced function's return.
	TraceReturn bool `json:"traceReturn"`
	// TotalHitCount is how many times the breakpoint has been reached.
	TotalHitCount uint64 `json:"totalHitCount"`
}

// Thread is a thread of the target. types.go:177.
type Thread struct {
	File     string    `json:"file"`
	Line     int       `json:"line"`
	Function *Function `json:"function,omitempty"`
	// Breakpoint is the breakpoint this thread is stopped at, if any.
	Breakpoint *Breakpoint `json:"breakPoint,omitempty"`
}

// Location is a program location. types.go:208.
type Location struct {
	File     string    `json:"file"`
	Line     int       `json:"line"`
	Function *Function `json:"function,omitempty"`
}

// Stackframe is one frame of a stack trace. types.go:218.
type Stackframe struct {
	Location
	Locals    []Variable
	Arguments []Variable
}

// Function is function information at a location. types.go:258.
type Function struct {
	Name_ string `json:"name"` //nolint:revive // delve's Go name; its json tag is what the wire carries
}

// Name returns the function name, "???" for a nil Function (types.go:269).
func (fn *Function) Name() string {
	if fn == nil {
		return "???"
	}
	return fn.Name_
}

// kindString is reflect.String, the value delve sends in Variable.Kind for a
// string. Spelled out so the wire value is visible here.
const kindString = 24

// Variable is a variable, struct member or element. types.go:316.
type Variable struct {
	Name string `json:"name"`
	Type string `json:"type"`
	// Kind is the variable's reflect.Kind.
	Kind uint `json:"kind"`
	// Value is the variable's value, a string capped by LoadConfig.
	Value string `json:"value"`
	// StringValueBytes is Value for a string that is not valid UTF-8, which
	// JSON would otherwise alter; UnmarshalJSON folds it back into Value.
	StringValueBytes []byte
	// Children are elements, members, map keys and values.
	Children []Variable `json:"children"`
}

// UnmarshalJSON decodes a Variable as delve's own does (types.go:390): a
// string sent as StringValueBytes, because it is not valid UTF-8, becomes
// Value byte for byte.
func (v *Variable) UnmarshalJSON(buf []byte) error {
	type plain Variable
	if err := json.Unmarshal(buf, (*plain)(v)); err != nil {
		return err
	}
	if v.Kind == kindString && len(v.StringValueBytes) > 0 {
		v.Value = string(v.StringValueBytes)
		v.StringValueBytes = nil
	}
	return nil
}

// LoadConfig says how much of a value to load from target memory.
// types.go:402.
type LoadConfig struct {
	FollowPointers     bool
	MaxVariableRecurse int
	MaxStringLen       int
	MaxArrayValues     int
	MaxStructFields    int
}

// Goroutine is a goroutine of the target. types.go:417.
type Goroutine struct {
	ID         int64    `json:"id"`
	CurrentLoc Location `json:"currentLoc"`
	// UserCurrentLoc is CurrentLoc excluding frames inside the runtime.
	UserCurrentLoc Location `json:"userCurrentLoc"`
	Status         uint64   `json:"status"`
}

// DebuggerCommand is RPCServer.Command's argument. types.go:444.
type DebuggerCommand struct {
	Name string `json:"name"`
}

// EvalScope is the goroutine and frame an evaluation runs in. types.go:492.
type EvalScope struct {
	GoroutineID  int64
	Frame        int
	DeferredCall int
}

// SetAPIVersionIn is RPCServer.SetApiVersion's argument. types.go:586.
type SetAPIVersionIn struct {
	APIVersion int
}

// SetAPIVersionOut is RPCServer.SetApiVersion's (empty) reply. types.go:591.
type SetAPIVersionOut struct{}
