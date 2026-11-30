package deploy

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// TestGoldenManagedDatabase pins RenderManagedDatabase's complete output
// with and without a platform placement, so any change to the Cluster is a
// reviewed diff. "managed_database" is what forge's own cluster path renders
// (it passes no placement); "managed_database_placement" is the hosted shape
// with every placement field set.
// Regenerate with: go test ./pkg/deploy -run TestGoldenManagedDatabase -update
func TestGoldenManagedDatabase(t *testing.T) {
	placed := goldenCtx
	placed.DatabasePlacement = &DatabasePlacement{
		NodeSelector: map[string]string{"cloud.google.com/gke-nodepool": "default-pool"},
		Tolerations: []v1alpha1.Toleration{{
			Key: "reliant.dev/data", Operator: v1alpha1.TolerationOpExists, Effect: v1alpha1.TaintNoSchedule,
		}},
		ZoneSpread:         true,
		StorageClass:       "standard-rwo",
		ResizeInUseVolumes: true,
	}
	for _, c := range []struct {
		golden string
		ctx    Context
	}{
		{"managed_database", goldenCtx},
		{"managed_database_placement", placed},
	} {
		t.Run(c.golden, func(t *testing.T) {
			objs, err := RenderManagedDatabase("orders", v1alpha1.ManagedDatabaseSpec{Instances: 3, StorageGiB: 10}, c.ctx)
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			for _, o := range objs {
				b, err := yaml.Marshal(o.Object)
				if err != nil {
					t.Fatal(err)
				}
				buf.WriteString("---\n")
				buf.Write(b)
			}
			path := filepath.Join("testdata", c.golden+".golden.yaml")
			if *updateGolden {
				if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (regenerate with -update)", err)
			}
			if !bytes.Equal(want, buf.Bytes()) {
				t.Errorf("%s differs from the render (-update to accept):\n--- got\n%s", path, buf.String())
			}
		})
	}
}
