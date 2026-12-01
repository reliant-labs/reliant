package codegen

import (
	"strings"
	"testing"
)

// Two services with one short name in different proto packages share
// internal/handlers/<pkg>/ and g.Svc<Name>(). Generate used to scaffold one
// into the other's package and then fail in the composition graph naming
// neither proto; the check refuses the pair by name first.
func TestCheckServiceNameCollisions(t *testing.T) {
	run := ServiceDef{Name: "RunService", Package: "reliant.v1", ProtoFile: "reliant/v1/run.proto"}
	engineRun := ServiceDef{Name: "RunService", Package: "reliant.engine.v1", ProtoFile: "reliant/engine/v1/run.proto"}
	other := ServiceDef{Name: "ChatService", Package: "reliant.v1", ProtoFile: "reliant/v1/chat.proto"}

	if err := CheckServiceNameCollisions([]ServiceDef{run, other, {Name: "EngineRunService", Package: "reliant.engine.v1", ProtoFile: "reliant/engine/v1/run.proto"}}); err != nil {
		t.Fatalf("distinct short names refused: %v", err)
	}

	err := CheckServiceNameCollisions([]ServiceDef{run, other, engineRun})
	if err == nil {
		t.Fatal("two RunServices in different packages were not refused")
	}
	for _, want := range []string{
		"internal/handlers/run/",
		"reliant.v1.RunService (reliant/v1/run.proto)",
		"reliant.engine.v1.RunService (reliant/engine/v1/run.proto)",
		"RunService → EngineRunService",
		"// " + ProtoMarkerUnmanaged,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not say %q:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), "ChatService") {
		t.Errorf("error names a service that does not collide:\n%v", err)
	}

	// "Run" and "RunService" trim to the same package too.
	if err := CheckServiceNameCollisions([]ServiceDef{run, {Name: "Run", Package: "acme.v1", ProtoFile: "acme/v1/run.proto"}}); err == nil {
		t.Error("Run and RunService share internal/handlers/run/ but were not refused")
	}
}
