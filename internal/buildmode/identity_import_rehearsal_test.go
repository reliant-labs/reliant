package buildmode_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// Run the stdlib-only orchestration suite in the normal Go test lane. Read
// both Python inputs here so changes invalidate Go's subprocess test cache.
func TestIdentityImportRehearsal(t *testing.T) {
	root := repoRoot(t)
	tools := filepath.Join(root, ".reliant", "tools")
	for _, name := range []string{"identity-import-rehearsal.py", "test_identity_import_rehearsal.py"} {
		_, err := os.ReadFile(filepath.Join(tools, name))
		require.NoError(t, err)
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 unavailable; run the rehearsal regression suite on a Python-equipped host")
	}
	cmd := exec.Command(python, "-B", filepath.Join(tools, "test_identity_import_rehearsal.py"))
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
}
