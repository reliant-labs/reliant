package release

import (
	"strings"
	"testing"
)

func TestCheckManagedDatabaseFeatures(t *testing.T) {
	uses := []DatabaseFeatureUse{
		{Subject: `managed database "orders"`, Feature: "pooler"},
		{Subject: `managed database "orders"`, Feature: "backup.retentionDays"},
	}
	if err := (*BundleReader)(nil).CheckManagedDatabaseFeatures(uses); err != nil {
		t.Errorf("the nil reader (this forge's own ledger) refused: %v", err)
	}
	if err := (&BundleReader{}).CheckManagedDatabaseFeatures(nil); err != nil {
		t.Errorf("no use refused: %v", err)
	}

	err := (&BundleReader{Features: []string{CapabilityAppliesDatabaseRetention}}).CheckManagedDatabaseFeatures(uses)
	if err == nil || !strings.Contains(err.Error(), `managed database "orders" declares pooler, but this control plane does not apply it yet (it does not advertise "pools-database-connections")`) {
		t.Fatalf("pooler without its capability = %v", err)
	}
	if strings.Contains(err.Error(), "retentionDays") {
		t.Errorf("refused retention, whose capability is advertised: %v", err)
	}

	all := &BundleReader{Features: []string{CapabilityAppliesDatabaseRetention, CapabilityAutogrowsDatabaseStorage, CapabilityPoolsDatabaseConnections, CapabilityReplicatesDatabaseSynchronously}}
	for f := range databaseFeatureCapabilities {
		if err := all.CheckManagedDatabaseFeatures([]DatabaseFeatureUse{{Subject: "x", Feature: f}}); err != nil {
			t.Errorf("%s refused by a reader advertising every capability: %v", f, err)
		}
	}

	// A feature this forge cannot gate is refused, never waved through.
	if err := all.CheckManagedDatabaseFeatures([]DatabaseFeatureUse{{Subject: "x", Feature: "replicas.crossRegion"}}); err == nil {
		t.Error("an unknown feature passed")
	}
}

// The capabilities are hand-advertised: none may ride BundleDocFeatures,
// which a control plane gains on any pin bump without applying anything.
func TestDatabaseFeatureCapabilitiesAreNotDecodeFeatures(t *testing.T) {
	decode := map[string]bool{}
	for _, f := range BundleDocFeatures() {
		decode[f] = true
	}
	for feature, c := range databaseFeatureCapabilities {
		if decode[c] {
			t.Errorf("%s's capability %q is in BundleDocFeatures: a pin bump would claim to apply it", feature, c)
		}
	}
}
