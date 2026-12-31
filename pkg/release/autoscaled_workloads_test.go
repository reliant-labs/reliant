package release

import (
	"slices"
	"strings"
	"testing"
)

// An autoscaled hosted workload is refused to a control plane that does not
// apply HorizontalPodAutoscalers, never sent: it would ignore the field and
// run the workload at one replica.
func TestBundleReader_CheckAutoscaledWorkloads(t *testing.T) {
	workloads := []string{"api", "indexer"}
	for name, r := range map[string]*BundleReader{
		"machine ledger (nil reader)": nil,
		"applies them":                {Features: []string{CapabilityAutoscalesWorkloads}},
	} {
		if err := r.CheckAutoscaledWorkloads(workloads); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, r := range map[string]*BundleReader{
		"predates it":                      {},
		"a pin bump: every decode feature": {Features: BundleDocFeatures()},
	} {
		err := r.CheckAutoscaledWorkloads(workloads)
		if err == nil {
			t.Fatalf("%s: CheckAutoscaledWorkloads = nil, want a refusal", name)
		}
		for _, w := range workloads {
			want := `workload "` + w + `" declares autoscale, but this control plane does not apply HorizontalPodAutoscalers yet (it does not advertise "autoscales-workloads"); set replicas instead until it is upgraded`
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: CheckAutoscaledWorkloads = %v, want it to contain %q", name, err, want)
			}
		}
	}
	if err := (&BundleReader{}).CheckAutoscaledWorkloads(nil); err != nil {
		t.Errorf("no workload autoscales, yet refused: %v", err)
	}
	if CapabilityAutoscalesWorkloads != "autoscales-workloads" {
		t.Errorf("CapabilityAutoscalesWorkloads = %q; the wire string is frozen", CapabilityAutoscalesWorkloads)
	}
	// Applying is added by hand, never claimed by a pin bump.
	if slices.Contains(BundleDocFeatures(), CapabilityAutoscalesWorkloads) {
		t.Errorf("BundleDocFeatures claims %s", CapabilityAutoscalesWorkloads)
	}
}

// A hosted workload's emptyDir is refused to a control plane that does not
// admit one, never sent: it would refuse the workload after the release is
// recorded.
func TestBundleReader_CheckScratchVolumes(t *testing.T) {
	workloads := []string{"memos"}
	for name, r := range map[string]*BundleReader{
		"machine ledger (nil reader)": nil,
		"admits them":                 {Features: []string{CapabilityMountsScratchVolumes}},
	} {
		if err := r.CheckScratchVolumes(workloads); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, r := range map[string]*BundleReader{
		"predates it":                      {},
		"a pin bump: every decode feature": {Features: BundleDocFeatures()},
	} {
		if err := r.CheckScratchVolumes(workloads); err == nil || !strings.Contains(err.Error(), `workload "memos" mounts an emptyDir volume`) {
			t.Errorf("%s: CheckScratchVolumes = %v, want a refusal naming memos", name, err)
		}
	}
	if CapabilityMountsScratchVolumes != "mounts-scratch-volumes" {
		t.Errorf("CapabilityMountsScratchVolumes = %q; the wire string is frozen", CapabilityMountsScratchVolumes)
	}
	if slices.Contains(BundleDocFeatures(), CapabilityMountsScratchVolumes) {
		t.Errorf("BundleDocFeatures claims %s", CapabilityMountsScratchVolumes)
	}
}

// A hosted job's backoffLimit is refused to a control plane that does not take
// it, never sent: it would record the release and then never converge it.
func TestBundleReader_CheckJobBackoffLimits(t *testing.T) {
	jobs := []string{"migrate"}
	for name, r := range map[string]*BundleReader{
		"machine ledger (nil reader)": nil,
		"takes it":                    {Features: []string{CapabilityJobBackoffLimit}},
	} {
		if err := r.CheckJobBackoffLimits(jobs); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, r := range map[string]*BundleReader{
		"predates it":                      {},
		"a pin bump: every decode feature": {Features: BundleDocFeatures()},
	} {
		if err := r.CheckJobBackoffLimits(jobs); err == nil || !strings.Contains(err.Error(), `job "migrate" declares backoffLimit`) {
			t.Errorf("%s: CheckJobBackoffLimits = %v, want a refusal naming migrate", name, err)
		}
	}
	if CapabilityJobBackoffLimit != "job-backoff-limit" {
		t.Errorf("CapabilityJobBackoffLimit = %q; the wire string is frozen", CapabilityJobBackoffLimit)
	}
	if slices.Contains(BundleDocFeatures(), CapabilityJobBackoffLimit) {
		t.Errorf("BundleDocFeatures claims %s", CapabilityJobBackoffLimit)
	}
}
