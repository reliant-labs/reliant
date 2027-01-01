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

	all := &BundleReader{Features: []string{CapabilityAppliesDatabaseRetention, CapabilityAutogrowsDatabaseStorage, CapabilityPoolsDatabaseConnections, CapabilityReplicatesDatabaseSynchronously, CapabilityBranchesDatabases, CapabilityMasksDatabaseBranches}}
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

// A control plane that branches databases but keeps no masked base takes a
// schema branch and refuses a masked one, on either side.
func TestCheckManagedDatabaseFeatures_Branches(t *testing.T) {
	branches := &BundleReader{Features: []string{CapabilityBranchesDatabases}}
	if err := branches.CheckManagedDatabaseFeatures([]DatabaseFeatureUse{{Subject: "x", Feature: "branchFrom"}, {Subject: "y", Feature: "branching"}}); err != nil {
		t.Errorf("schema/full branches refused by a reader that branches: %v", err)
	}
	for _, f := range []string{"branchFrom.masked", "branching.masked"} {
		err := branches.CheckManagedDatabaseFeatures([]DatabaseFeatureUse{{Subject: "x", Feature: f}})
		if err == nil || !strings.Contains(err.Error(), `does not advertise "masks-database-branches"`) {
			t.Errorf("%s on a reader without masking = %v", f, err)
		}
	}
	if err := (&BundleReader{}).CheckManagedDatabaseFeatures([]DatabaseFeatureUse{{Subject: "x", Feature: "branchFrom"}}); err == nil || !strings.Contains(err.Error(), `"branches-databases"`) {
		t.Errorf("branchFrom on a reader that does not branch = %v", err)
	}
}
