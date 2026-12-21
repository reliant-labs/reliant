package v1alpha1

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// TestManagedDatabaseFeaturesDefaultOnlyWhenDeclared: a spec that declares
// none of the optional features keeps them nil through WithDefaults (an older
// declaration is unchanged), and a declared empty block gets its documented
// defaults.
func TestManagedDatabaseFeaturesDefaultOnlyWhenDeclared(t *testing.T) {
	plain := ManagedDatabaseSpec{}.WithDefaults()
	if plain.Backup != nil || plain.StorageAutogrow != nil || plain.Pooler != nil || plain.Synchronous != nil {
		t.Fatalf("WithDefaults invented an optional feature: %+v", plain)
	}
	if got := plain.Features(); got != nil {
		t.Fatalf("Features() of a plain spec = %v, want nil", got)
	}
	raw, err := json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"backup", "storageAutogrow", "pooler", "synchronous"} {
		if strings.Contains(string(raw), `"`+k+`"`) {
			t.Errorf("a plain spec encodes %q: %s", k, raw)
		}
	}

	d := ManagedDatabaseSpec{Instances: 2, Backup: &DatabaseBackupSpec{}, Pooler: &DatabasePooler{}, Synchronous: &DatabaseSynchronous{}}.WithDefaults()
	if d.Backup.RetentionDays != DefaultDatabaseRetentionDays || DefaultDatabaseRetentionDays != 7 {
		t.Errorf("backup = %+v, want retentionDays 7", d.Backup)
	}
	if d.Pooler.Mode != DatabasePoolerTransaction || d.Pooler.Instances != 1 {
		t.Errorf("pooler = %+v, want transaction x1", d.Pooler)
	}
	if d.Synchronous.DataDurability != DatabaseDurabilityPreferred {
		t.Errorf("synchronous = %+v, want preferred", d.Synchronous)
	}
	if err := d.Validate(); err != nil {
		t.Errorf("defaulted features fail Validate: %v", err)
	}
	want := []DatabaseFeature{DatabaseFeatureBackupRetention, DatabaseFeaturePooler, DatabaseFeatureSynchronous}
	if got := d.Features(); !reflect.DeepEqual(got, want) {
		t.Errorf("Features() = %v, want %v", got, want)
	}
}

// TestManagedDatabaseFeaturesValidate: each new field's bounds and the
// cross-field rules, refused rather than clamped.
func TestManagedDatabaseFeaturesValidate(t *testing.T) {
	cases := map[string]struct {
		spec ManagedDatabaseSpec
		want string // "" = valid
	}{
		"retention floor":            {ManagedDatabaseSpec{Backup: &DatabaseBackupSpec{RetentionDays: 1}}, ""},
		"retention ceiling":          {ManagedDatabaseSpec{Backup: &DatabaseBackupSpec{RetentionDays: 35}}, ""},
		"retention above ceiling":    {ManagedDatabaseSpec{Backup: &DatabaseBackupSpec{RetentionDays: 36}}, "backup.retentionDays 36 must be 1-35"},
		"retention negative":         {ManagedDatabaseSpec{Backup: &DatabaseBackupSpec{RetentionDays: -1}}, "backup.retentionDays -1"},
		"autogrow at storage":        {ManagedDatabaseSpec{StorageGiB: 20, StorageAutogrow: &DatabaseStorageAutogrow{MaxGiB: 20}}, ""},
		"autogrow default storage":   {ManagedDatabaseSpec{StorageAutogrow: &DatabaseStorageAutogrow{MaxGiB: 50}}, ""},
		"autogrow below storage":     {ManagedDatabaseSpec{StorageGiB: 20, StorageAutogrow: &DatabaseStorageAutogrow{MaxGiB: 19}}, "storageAutogrow.maxGiB 19 is below storageGiB 20"},
		"autogrow below default":     {ManagedDatabaseSpec{StorageAutogrow: &DatabaseStorageAutogrow{MaxGiB: 5}}, "below storageGiB 10"},
		"autogrow no ceiling":        {ManagedDatabaseSpec{StorageAutogrow: &DatabaseStorageAutogrow{}}, "storageAutogrow.maxGiB is required"},
		"autogrow above max":         {ManagedDatabaseSpec{StorageAutogrow: &DatabaseStorageAutogrow{MaxGiB: 501}}, "storageAutogrow.maxGiB 501 must be 1-500"},
		"pooler session x3":          {ManagedDatabaseSpec{Pooler: &DatabasePooler{Mode: DatabasePoolerSession, Instances: 3}}, ""},
		"pooler statement":           {ManagedDatabaseSpec{Pooler: &DatabasePooler{Mode: "statement"}}, `pooler.mode "statement" must be session or transaction`},
		"pooler too many":            {ManagedDatabaseSpec{Pooler: &DatabasePooler{Instances: 4}}, "pooler.instances 4 must be 1-3"},
		"synchronous on 2":           {ManagedDatabaseSpec{Instances: 2, Synchronous: &DatabaseSynchronous{}}, ""},
		"synchronous on default 1":   {ManagedDatabaseSpec{Synchronous: &DatabaseSynchronous{}}, "synchronous needs instances >= 2 (it has 1)"},
		"required on 3":              {ManagedDatabaseSpec{Instances: 3, Synchronous: &DatabaseSynchronous{DataDurability: DatabaseDurabilityRequired}}, ""},
		"required on 2":              {ManagedDatabaseSpec{Instances: 2, Synchronous: &DatabaseSynchronous{DataDurability: DatabaseDurabilityRequired}}, "required needs instances >= 3 (it has 2)"},
		"synchronous unknown":        {ManagedDatabaseSpec{Instances: 2, Synchronous: &DatabaseSynchronous{DataDurability: "eventual"}}, `synchronous.dataDurability "eventual" must be preferred or required`},
		"every feature at its bound": {ManagedDatabaseSpec{Instances: 3, StorageGiB: 500, Backup: &DatabaseBackupSpec{RetentionDays: 35}, StorageAutogrow: &DatabaseStorageAutogrow{MaxGiB: 500}, Pooler: &DatabasePooler{Instances: 3}, Synchronous: &DatabaseSynchronous{DataDurability: DatabaseDurabilityRequired}}, ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			err := c.spec.Validate()
			if c.want == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Validate() = %v, want it to contain %q", err, c.want)
			}
		})
	}
}

// TestEveryDatabaseFeatureIsReportedByItsField: Features() reports each
// spec-level feature from exactly its own field, and DatabaseFeatures lists
// them all (plus the pooled reference, which is a workload's).
func TestEveryDatabaseFeatureIsReportedByItsField(t *testing.T) {
	one := map[DatabaseFeature]ManagedDatabaseSpec{
		DatabaseFeatureBackupRetention: {Backup: &DatabaseBackupSpec{}},
		DatabaseFeatureStorageAutogrow: {StorageAutogrow: &DatabaseStorageAutogrow{MaxGiB: 10}},
		DatabaseFeaturePooler:          {Pooler: &DatabasePooler{}},
		DatabaseFeatureSynchronous:     {Synchronous: &DatabaseSynchronous{}},
		DatabaseFeatureBranchFrom:      {BranchFrom: &DatabaseBranchFrom{Environment: "prod", Form: DatabaseBranchSchema}},
		DatabaseFeatureBranching:       {Branching: &DatabaseBranching{Allow: []DatabaseBranchGrant{{Environments: []string{"staging"}, Forms: []DatabaseBranchForm{DatabaseBranchSchema}}}}},
	}
	// The masked variants ride beside their block: each is reported only
	// when the block asks for the masked form.
	masked := map[DatabaseFeature]ManagedDatabaseSpec{
		DatabaseFeatureBranchFromMasked: {BranchFrom: &DatabaseBranchFrom{Environment: "prod"}},
		DatabaseFeatureBranchingMasked:  {Branching: &DatabaseBranching{Allow: []DatabaseBranchGrant{{Environments: []string{"staging"}}}}},
	}
	for f, spec := range masked {
		if got := spec.Features(); len(got) != 2 || got[1] != f {
			t.Errorf("%s: Features() = %v", f, got)
		}
	}
	for f, spec := range one {
		if got := spec.Features(); !reflect.DeepEqual(got, []DatabaseFeature{f}) {
			t.Errorf("%s: Features() = %v", f, got)
		}
	}
	listed := map[DatabaseFeature]bool{}
	for _, f := range DatabaseFeatures {
		listed[f] = true
	}
	for f := range one {
		if !listed[f] {
			t.Errorf("DatabaseFeatures misses %s", f)
		}
	}
	for f := range masked {
		if !listed[f] {
			t.Errorf("DatabaseFeatures misses %s", f)
		}
	}
	if !listed[DatabaseFeaturePooledRef] || len(DatabaseFeatures) != len(one)+len(masked)+1 {
		t.Errorf("DatabaseFeatures = %v, want the spec features, their masked variants and the pooled ref", DatabaseFeatures)
	}
}
