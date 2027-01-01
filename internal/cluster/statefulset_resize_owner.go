package cluster

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/internal/hostedimage"
	"github.com/reliant-labs/forge/internal/stsresize"
)

func validateResizeReleaseOwner(owner, cluster, image string, raw any) error {
	if image == "" {
		image = stsresize.DefaultImage
	}
	return validateHookReleaseOwner("StatefulSetResize", "container:resize", owner, cluster, image, raw)
}

// validateHookReleaseOwner checks the release_owner of an object forge renders
// itself (schema is the KCL schema declaring it, slot its image). It is opt-in:
// old non-snapshot renders retain their behavior. An explicit owner must name
// exactly one manifest consumer on the actual generated cluster and declare the
// hook's exact runtime image slot.
func validateHookReleaseOwner(schema, slot, owner, cluster, image string, raw any) error {
	if owner == "" {
		return nil
	}
	if strings.TrimSpace(owner) != owner {
		return fmt.Errorf("%s.release_owner must be a non-empty exact consumer name", schema)
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	var consumers []struct {
		Name    string            `json:"name"`
		Cluster string            `json:"cluster"`
		Inputs  map[string]string `json:"release_inputs"`
	}
	if err := json.Unmarshal(data, &consumers); err != nil {
		return fmt.Errorf("decode %s release consumers: %w", schema, err)
	}
	count := 0
	for _, c := range consumers {
		if c.Name != owner || c.Cluster != cluster {
			continue
		}
		count++
		declared := c.Inputs[slot]
		if !sameResizeImage(declared, image) {
			return fmt.Errorf("%s.release_owner %q on cluster %q must declare %s matching the configured hook image", schema, owner, cluster, slot)
		}
	}
	if count != 1 {
		return fmt.Errorf("%s.release_owner %q must name exactly one explicit manifest consumer on cluster %q", schema, owner, cluster)
	}
	return nil
}

// stampReleaseOwner names the consumer that owns a generated object, as
// SnapshotInventory reads it. No owner leaves the object as it is.
func stampReleaseOwner(doc map[string]any, owner string) {
	if owner == "" {
		return
	}
	owners, _ := json.Marshal([]string{owner})
	metadata, _ := doc["metadata"].(map[string]any)
	annotations, _ := metadata["annotations"].(map[string]any)
	if annotations == nil {
		annotations = map[string]any{}
	}
	annotations["forge.dev/release-owners"] = string(owners)
	metadata["annotations"] = annotations
}

func sameResizeImage(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	ai, bi := strings.IndexByte(a, '@'), strings.IndexByte(b, '@')
	return ai >= 0 && bi >= 0 && a[ai+1:] == b[bi+1:] && hostedimage.Repository(a) == hostedimage.Repository(b)
}
