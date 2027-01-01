package kclplugin

import "testing"

// A function added to the plugin must say what it reads before an evaluation
// that calls it can be shared.
func TestMethodInputsCoverEveryMethod(t *testing.T) {
	for name := range methods {
		if MethodInputs(name) == InputsUnknown {
			t.Errorf("methodInputs has no entry for %s: state what its answer depends on", name)
		}
	}
	for name := range methodInputs {
		if _, ok := methods[name]; !ok {
			t.Errorf("methodInputs lists %s, which is not registered", name)
		}
	}
}
