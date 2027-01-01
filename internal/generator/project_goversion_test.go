package generator

import (
	"testing"
)

// TestDefaultGoVersionMatchesForgeGoMod pins the scaffold minimum to forge's
// own go directive. A scaffolded module requires forge, and cmd/go refuses to
// build a module whose go line is older than a dependency's, so a minimum
// below forge's go line scaffolds a project that does not build (raising
// forge's go directive for sigstore-go 1.4.2 is how this drifts).
func TestDefaultGoVersionMatchesForgeGoMod(t *testing.T) {
	forgeGo := goVersionFromGoMod("../..")
	if forgeGo == "" {
		t.Fatal("cannot read the go directive of forge's go.mod")
	}
	if defaultGoVersion != forgeGo {
		t.Errorf("defaultGoVersion = %q, forge's go.mod declares go %s: set defaultGoVersion to it", defaultGoVersion, forgeGo)
	}
}
