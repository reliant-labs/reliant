package templates_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// TestKeyValueStoreSkillSizingMatchesSizing holds the deploy/key-value-store
// skill's sizing table to ManagedKeyValueStoreSpec.Sizing, the one function
// forge, the hosted operator and the bill read: a tier added, or a share or
// CPU band changed, fails here until the table says so.
func TestKeyValueStoreSkillSizingMatchesSizing(t *testing.T) {
	t.Parallel()
	body, ok := shippedSkills(t)["forge/deploy/key-value-store/SKILL.md"]
	if !ok {
		t.Fatal("skills/forge/deploy/key-value-store/SKILL.md is not shipped")
	}
	for _, m := range v1alpha1.KeyValueStoreMemoryTiers {
		d := v1alpha1.ManagedKeyValueStoreSpec{MemoryMiB: m, Mode: v1alpha1.KeyValueStoreModeDurable}.Sizing()
		c := v1alpha1.ManagedKeyValueStoreSpec{MemoryMiB: m, Mode: v1alpha1.KeyValueStoreModeCache}.Sizing()
		row := fmt.Sprintf("| %d | %dm / %dm | %d / %d MiB | %d / %d GiB |",
			m, d.CPURequestMillicores, d.CPULimitMillicores, d.MaxMemoryMiB, c.MaxMemoryMiB, d.StorageGiB, d.MinStorageGiB)
		if !strings.Contains(body, row) {
			t.Errorf("the sizing table has no row %q (ManagedKeyValueStoreSpec.Sizing for memoryMiB %d)", row, m)
		}
	}
	for _, want := range []string{
		// the facts an agent must not have to rediscover
		`"durable"` + "` is the default", "No backups yet", "manages-key-value-stores",
		"forge.key_value_store_env", "forge.valkey_workload", "forge.key_value_store_secret",
		"forge.key_value_store_telemetry", "OOM command not allowed",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the skill does not say %q", want)
		}
	}
}
