package worktreesweep

import (
	"os"
	"testing"

	"github.com/reliant-labs/reliant/internal/gitutil"
)

// The daemon installs the git runner at start; these tests run its code
// without one.
func TestMain(m *testing.M) {
	gitutil.InstallRunner()
	os.Exit(m.Run())
}
