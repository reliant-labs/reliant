package deploy

import (
	"errors"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// A hosted pod with sidecars is judged as the pod: the band on its total, and
// the fix is the main container's block that puts the total back on it.
func TestCheckHostedWorkloadResourcesJudgesThePod(t *testing.T) {
	t.Parallel()
	res := func(cpu, mem int64) v1alpha1.Resources {
		return v1alpha1.Resources{CPURequestMillicores: cpu, MemoryRequestBytes: mem}
	}
	spec := func(main v1alpha1.Resources, sidecars ...v1alpha1.Resources) v1alpha1.WorkloadSpec {
		s := v1alpha1.WorkloadSpec{Resources: main}
		for i, r := range sidecars {
			s.Sidecars = append(s.Sidecars, v1alpha1.Container{Name: string(rune('a' + i)), Resources: r})
		}
		return s
	}
	gib := int64(1) << 30

	// No sidecars: exactly the main container's band, as before.
	if err := CheckHostedWorkloadResourcesWithin(HostedPlanStandard, ClaimableLimits{}, spec(res(250, gib))); err != nil {
		t.Fatalf("an on-band main container: %v", err)
	}
	// 200m / 768 MiB + 50m / 256 MiB is a 250m / 1 GiB pod: on the band,
	// though neither container is on it alone. The sum is what is judged.
	if err := CheckHostedWorkloadResourcesWithin(HostedPlanStandard, ClaimableLimits{}, spec(res(200, 768*mib), res(50, 256*mib))); err != nil {
		t.Fatalf("an on-band pod: %v", err)
	}
	// Main on the band, a small sidecar takes the pod off it.
	off := spec(res(250, gib), res(50, 64*mib))
	err := CheckHostedWorkloadResourcesWithin(HostedPlanStandard, ClaimableLimits{}, off)
	var r *ResourcesRefusal
	if !errors.As(err, &r) || !strings.Contains(r.Reason, "the main container plus 1 sidecar(s)") {
		t.Fatalf("err = %v, want a ResourcesRefusal naming the pod total", err)
	}
	// The fix, applied to the main container, puts the pod on the band.
	fixed := off
	fixed.Resources = r.Want
	if err := CheckShapeBand(PodResources(fixed)); err != nil {
		t.Fatalf("Want %+v leaves the pod off the band: %v", r.Want, err)
	}
	if r.Want.CPURequestMillicores < 250 || r.Want.MemoryRequestBytes < gib {
		t.Errorf("Want %+v shrinks the main container", r.Want)
	}
	// A memory-heavy sidecar: the fix grows CPU, never yields a negative block.
	heavy := spec(res(250, gib), res(50, 4*gib))
	if err := CheckHostedWorkloadResourcesWithin(HostedPlanStandard, ClaimableLimits{}, heavy); !errors.As(err, &r) {
		t.Fatalf("a lopsided pod was admitted: %v", err)
	}
	heavy.Resources = r.Want
	if err := CheckShapeBand(PodResources(heavy)); err != nil || r.Want.MemoryRequestBytes <= 0 {
		t.Fatalf("Want %+v: %v", r.Want, err)
	}

	// The anonymous plan runs one container.
	caps := ClaimableLimits{WorkloadCPUMillicores: 125, WorkloadMemoryBytes: 128 * mib}
	if err := CheckHostedWorkloadResourcesWithin(HostedPlanClaimable, caps, spec(res(100, 64*mib), res(10, 16*mib))); err == nil ||
		!strings.Contains(err.Error(), "one container") {
		t.Fatalf("claimable with a sidecar: err = %v, want a one-container refusal", err)
	}
}
