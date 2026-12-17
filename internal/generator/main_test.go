package generator

import (
	"os"
	"testing"

	"github.com/reliant-labs/forge/internal/atomicfile"
)

// TestMain marks the temp dir a scratch tree, so atomicfile.WriteFile skips
// the fsync under every t.TempDir() these tests render into. The writes stay
// atomic; only the durability no throwaway tree needs is dropped. A -short run
// of this package made ~9,300 fsyncs: well under 2s on an idle disk, but over
// the 10-minute go test budget on the pr check runner's contended storage,
// where each one blocked in os.File.Sync (forge#2957, #2982).
func TestMain(m *testing.M) {
	unmark := atomicfile.MarkScratch(os.TempDir())
	code := m.Run()
	unmark()
	os.Exit(code)
}
