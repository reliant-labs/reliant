package scaffold

import (
	"os"
	"testing"

	"github.com/reliant-labs/forge/internal/atomicfile"
)

// TestMain marks the temp dir a scratch tree, so atomicfile.WriteFile skips
// the fsync under every t.TempDir() these tests scaffold into. The writes stay
// atomic; only the durability no throwaway tree needs is dropped. On the pr
// check runner's contended storage each fsync blocked in os.File.Sync, and
// the package outran go test's 10-minute budget (forge#2957).
func TestMain(m *testing.M) {
	unmark := atomicfile.MarkScratch(os.TempDir())
	code := m.Run()
	unmark()
	os.Exit(code)
}
