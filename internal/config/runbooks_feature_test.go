package config

import (
	"strings"
	"testing"
)

// features.runbooks derives from observability, so a project that pins
// nothing keeps the pages it has always had.
func TestRunbooksFeature_DerivesFromObservability(t *testing.T) {
	on, err := loadTreeWith(t, serviceTree(t), "")
	if err != nil {
		t.Fatal(err)
	}
	if !on.Features.ObservabilityEnabled() || !on.Features.RunbooksEnabled() || on.Features.Pinned(FeatureRunbooks) {
		t.Errorf("a server derives observability and runbooks on, unpinned")
	}

	// No server sources: both derive off.
	off, err := loadTreeWith(t, cliTree(t), "")
	if err != nil {
		t.Fatal(err)
	}
	if off.Features.ObservabilityEnabled() || off.Features.RunbooksEnabled() {
		t.Error("with no server sources observability and runbooks derive off")
	}

	// Observability pinned on in such a tree: runbooks follow it.
	pinnedOn, err := loadTreeWith(t, cliTree(t), "features:\n  observability: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if !pinnedOn.Features.RunbooksEnabled() {
		t.Error("runbooks must follow an observability pinned on")
	}

	// Observability pinned off takes the derived runbooks with it, without a
	// feature-graph error against a value nobody wrote.
	obsOff, err := loadTreeWith(t, serviceTree(t), "features:\n  observability: false\n")
	if err != nil {
		t.Fatalf("pinning observability off must not fail the load: %v", err)
	}
	if obsOff.Features.RunbooksEnabled() {
		t.Error("runbooks must follow observability off")
	}
}

func TestRunbooksFeature_PinOffKeepsObservability(t *testing.T) {
	cfg, err := loadTreeWith(t, serviceTree(t), "features:\n  runbooks: false\n")
	if err != nil {
		t.Fatalf("features.runbooks must parse: %v", err)
	}
	if cfg.Features.RunbooksEnabled() || !cfg.Features.Pinned(FeatureRunbooks) {
		t.Error("runbooks: false must pin the pages off")
	}
	if !cfg.Features.ObservabilityEnabled() {
		t.Error("pinning runbooks off must leave observability on")
	}
	if !cfg.Features.EffectiveFeatures()[FeatureObservability] || cfg.Features.EffectiveFeatures()[FeatureRunbooks] {
		t.Errorf("EffectiveFeatures = %v", cfg.Features.EffectiveFeatures())
	}

	// Pinned on survives a tree that would derive it off, as every pin does.
	on, err := loadTreeWith(t, serviceTree(t), "features:\n  runbooks: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if !on.Features.RunbooksEnabled() {
		t.Error("runbooks: true must be on")
	}
}

func TestRunbooksFeature_RequiresObservability(t *testing.T) {
	_, err := loadTreeWith(t, serviceTree(t), "features:\n  observability: false\n  runbooks: true\n")
	if err == nil || !strings.Contains(err.Error(), `feature "runbooks" requires "observability"`) {
		t.Fatalf("pinning runbooks on with observability pinned off must fail naming both, got %v", err)
	}
	if deps := FeatureDependencies(FeatureRunbooks); len(deps) != 1 || deps[0] != FeatureObservability {
		t.Errorf("runbooks deps = %v, want [observability]", deps)
	}
}

func TestRunbooksFeature_PinAndTypo(t *testing.T) {
	var f FeaturesConfig
	if g, ok := f.Pin(FeatureRunbooks, false); !ok || !g.Pinned(FeatureRunbooks) || g.RunbooksEnabled() {
		t.Error("Pin must pin runbooks")
	}
	if !f.RunbooksEnabled() {
		t.Error("a feature set with no derivation context has runbooks on, like every default-on feature")
	}
	_, err := loadTreeWith(t, serviceTree(t), "features:\n  runbook: false\n")
	if err == nil || !strings.Contains(err.Error(), `did you mean "runbooks"`) {
		t.Fatalf("a misspelled feature must suggest runbooks, got %v", err)
	}
}
