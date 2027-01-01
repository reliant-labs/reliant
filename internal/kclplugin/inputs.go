package kclplugin

// MethodInput says what a plugin function's answer depends on in a read-only
// evaluation, besides its arguments.
type MethodInput int

const (
	// InputsUnknown is a function this list does not have.
	InputsUnknown MethodInput = iota
	// InputsStable is a function that answers from its arguments, or from a
	// file the evaluation cache covers (internal/cli, kclHostInputs).
	InputsStable
	// InputsLive is a function that looks at the machine: two calls can
	// differ with no file changed.
	InputsLive
)

// methodInputs has every registered function; TestMethodInputsCoverEveryMethod
// holds it to that.
var methodInputs = map[string]MethodInput{
	// A read-only evaluation has no block allocator: the base port.
	"allocate_port": InputsStable,
	"derive_jwk":    InputsStable,
	// The dev-stack registry (devstack.RegistryPath).
	"dev_stacks":      InputsStable,
	"lower_container": InputsStable,
	"probe":           InputsStable,
	// The port store, then which ports are free right now.
	"resolve_port":        InputsLive,
	"telemetry_collector": InputsStable,
	// Read-only, it writes nothing and returns its path.
	"write_file": InputsStable,
}

// MethodInputs is what the function kcl_plugin.forge.<name> depends on.
func MethodInputs(name string) MethodInput { return methodInputs[name] }
