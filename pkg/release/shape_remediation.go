package release

import (
	"fmt"
	"slices"
	"strings"

	"github.com/reliant-labs/forge/pkg/mlremediate"
)

// validateRemediation checks the shape of [Shape.Remediation]: every entry is
// a policy document of the schema and a mode this package knows, for a named
// cluster, and no cluster is declared twice.
//
// It deliberately does not run [mlremediate.Policy.Validate]. That check is
// what the planner can honour, and it is narrower than what forge.Remediation
// renders (gpu_conditions = ["*"] renders and does not validate), so running
// it here would refuse the release of an env that deploys today. A reader
// that plans from an entry validates it first, as it does the ConfigMap's
// document.
func validateRemediation(ps []mlremediate.Policy) error {
	seen := map[string]bool{}
	for i, p := range ps {
		if p.Schema != mlremediate.Schema {
			return fmt.Errorf("%w: shape remediation[%d]: schema %q is not %q", ErrInvalid, i, p.Schema, mlremediate.Schema)
		}
		if strings.TrimSpace(p.Cluster) == "" {
			return fmt.Errorf("%w: shape remediation[%d] names no cluster", ErrInvalid, i)
		}
		if seen[p.Cluster] {
			return fmt.Errorf("%w: shape remediation declares cluster %q twice", ErrInvalid, p.Cluster)
		}
		seen[p.Cluster] = true
		switch p.Mode {
		case mlremediate.ModeOff, mlremediate.ModeRecommend, mlremediate.ModeAct:
		default:
			return fmt.Errorf("%w: shape remediation of cluster %q: mode %q is not off, recommend or act", ErrInvalid, p.Cluster, p.Mode)
		}
	}
	return nil
}

// canonicalRemediation sorts the policies by cluster, nil when there is none.
// The lists inside a policy keep their order: a rule's actions run in it, and
// each entry stays the document the env's ConfigMap carries.
func canonicalRemediation(ps []mlremediate.Policy) []mlremediate.Policy {
	if len(ps) == 0 {
		return nil
	}
	out := slices.Clone(ps)
	slices.SortStableFunc(out, func(a, b mlremediate.Policy) int { return strings.Compare(a.Cluster, b.Cluster) })
	return out
}
