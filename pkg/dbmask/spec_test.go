package dbmask

import (
	"reflect"
	"slices"
	"testing"

	v1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/release"
)

// The spec's closed vocabularies are this package's: a strategy the KCL
// accepts is one a copy can apply, and the reverse.
func TestSpecVocabulariesMatchThePackage(t *testing.T) {
	var spec, shape []string
	for _, s := range v1alpha1.MaskStrategies {
		spec = append(spec, string(s))
	}
	shape = release.ShapeMaskStrategies
	var ours []string
	for _, s := range Strategies {
		ours = append(ours, string(s))
	}
	if !slices.Equal(spec, ours) || !slices.Equal(shape, ours) {
		t.Errorf("strategies differ:\n  dbmask   %v\n  v1alpha1 %v\n  release  %v", ours, spec, shape)
	}
	for _, u := range []v1alpha1.DatabaseMaskingUnclassified{v1alpha1.MaskingUnclassifiedMask, v1alpha1.MaskingUnclassifiedCopy, v1alpha1.MaskingUnclassifiedRefuse} {
		if err := (Policy{Unclassified: Unclassified(u)}).Validate(); err != nil {
			t.Errorf("unclassified %q: %v", u, err)
		}
	}
	for _, r := range []v1alpha1.TableMaskingRows{v1alpha1.TableRowsAll, v1alpha1.TableRowsNone} {
		if err := (Policy{Tables: map[string]TablePolicy{"t": {Rows: Rows(r)}}}).Validate(); err != nil {
			t.Errorf("rows %q: %v", r, err)
		}
	}
}

func TestPolicyFromSpec(t *testing.T) {
	if got := PolicyFromSpec(nil); !reflect.DeepEqual(got, Policy{}) {
		t.Errorf("nil spec = %+v, want the default policy", got)
	}
	got := PolicyFromSpec(&v1alpha1.DatabaseMasking{Tables: map[string]v1alpha1.TableMasking{
		"audit_logs": {Rows: v1alpha1.TableRowsNone},
		"orders":     {Where: "created_at > now() - interval '90 days'"},
		"users":      {Columns: map[string]v1alpha1.MaskStrategy{"bio": "text", "stripe_customer_id": "hash"}},
	}})
	want := Policy{Unclassified: UnclassifiedMask, Tables: map[string]TablePolicy{
		"audit_logs": {Rows: RowsNone},
		"orders":     {Rows: RowsAll, Where: "created_at > now() - interval '90 days'"},
		"users":      {Rows: RowsAll, Columns: map[string]Strategy{"bio": StrategyText, "stripe_customer_id": StrategyHash}},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("PolicyFromSpec = %+v\nwant %+v", got, want)
	}
	if err := got.Validate(); err != nil {
		t.Errorf("a converted spec does not validate: %v", err)
	}
}
