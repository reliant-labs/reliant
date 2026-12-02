package ciguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

func TestGoTestDropsOnlyTheAmbientSlotLease(t *testing.T) {
	testkit.Slow(t, "execs bash")
	body := readText(t, filepath.Join("..", "..", "scripts", "ci-go-test.sh"))
	root := t.TempDir()
	for name, content := range map[string]string{
		"test.sh": body,
		"go": `#!/usr/bin/env bash
if [[ ${FORGE_SLOT_HELD+x} ]]; then echo "lease reached cmd/go"; exit 1; fi
for v in FORGE_TEST_RUN FORGE_TEST_LANE FORGE_TEST_LANE_DIR GITHUB_STEP_SUMMARY CI_LOG_DIR; do
  if [[ ${!v+x} ]]; then echo "$v reached cmd/go"; exit 1; fi
done
[[ $FIXTURE_INPUT == preserved ]] || exit 2
printf '%s\n' "$*"
`,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// GO_TEST_VET (empty or unset: vet stays on) goes ahead of the caller's
	// flags, so a lane's own -vet= still wins.
	for vet, want := range map[string]string{"": "test -short ./fixture", "-vet=off": "test -vet=off -short ./fixture"} {
		cmd := exec.Command("bash", filepath.Join(root, "test.sh"), "-short", "./fixture")
		cmd.Env = append(os.Environ(), "PATH="+root+string(os.PathListSeparator)+os.Getenv("PATH"), "FORGE_SLOT_HELD=heavy:1:unique-lease", "FIXTURE_INPUT=preserved",
			// What forge test capture exports to the command it records: a new
			// run directory every time, which would key the test cache on it.
			"FORGE_TEST_RUN=/runs/01ABC", "FORGE_TEST_LANE=unit", "FORGE_TEST_LANE_DIR=/runs/01ABC/unit",
			// A step summary and a log dir of the calling run's own: the same.
			"GITHUB_STEP_SUMMARY=/tmp/step_summary_01ABC", "CI_LOG_DIR=/tmp/forge-premerge.01ABC",
			"GO_TEST_VET="+vet)
		out, err := cmd.CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != want {
			t.Fatalf("test helper, GO_TEST_VET=%q: %v\n%s\nwant %q", vet, err, out, want)
		}
	}
	for _, script := range []string{"ci-test-shard.sh", "ci-changed-tests.sh"} {
		src := readText(t, filepath.Join("..", "..", "scripts", script))
		if !strings.Contains(src, "scripts/ci-go-test.sh") {
			t.Errorf("%s must use the same test environment as the cache warmer", script)
		}
	}
}
