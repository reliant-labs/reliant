package checksums

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScaffoldLedger_DirectoryAliasesShareState(t *testing.T) {
	for _, ancestor := range []bool{false, true} {
		layout := "project-link"
		if ancestor {
			layout = "ancestor-link"
		}
		for _, linkFirst := range []bool{false, true} {
			order := "real-first"
			if linkFirst {
				order = "link-first"
			}
			for _, deferred := range []bool{false, true} {
				mode := "immediate"
				if deferred {
					mode = "deferred"
				}
				t.Run(layout+"/"+order+"/"+mode, func(t *testing.T) {
					ResetScaffoldLedgerCache()
					t.Cleanup(ResetScaffoldLedgerCache)
					parent := t.TempDir()
					real := filepath.Join(parent, "shop")
					if err := os.Mkdir(real, 0o755); err != nil {
						t.Fatal(err)
					}
					link := filepath.Join(t.TempDir(), "link")
					target := real
					if ancestor {
						target = parent
					}
					if err := os.Symlink(target, link); err != nil {
						t.Skipf("no symlinks here: %v", err)
					}
					if ancestor {
						link = filepath.Join(link, "shop")
					}
					first, second := real, link
					if linkFirst {
						first, second = link, real
					}
					var flush func()
					if deferred {
						// Start before either ledger is loaded: batches must also
						// establish a shared identity, independently of the cache.
						flush = DeferScaffoldLedger(first)
						defer func() { flush() }()
					}
					for _, root := range []string{second, first} {
						if ScaffoldRecorded(root, "born.txt") {
							t.Fatal("recorded before birth")
						}
					}
					RecordScaffold(first, "born.txt")
					DeclineScaffold(second, "declined.txt", "not wanted")
					check := func() {
						t.Helper()
						for _, root := range []string{first, second} {
							if !ScaffoldRecorded(root, "born.txt") {
								t.Errorf("%s lost the birth", root)
							}
							if reason, ok := ScaffoldDeclined(root, "declined.txt"); !ok || reason != "not wanted" {
								t.Errorf("%s lost the decline: %q, %v", root, reason, ok)
							}
						}
					}
					check()
					if deferred {
						if b := ledgerFileBytes(t, real); b != nil {
							t.Fatalf("alias bypassed the deferred batch:\n%s", b)
						}
						flush()
						// The deferred cleanup must not close the batch twice.
						flush = func() {}
					}
					// Save from both previously loaded spellings, then reload
					// from disk: neither save may drop the other's entries.
					RecordScaffold(first, "another.txt")
					RecordScaffold(second, "last.txt")
					ResetScaffoldLedgerCache()
					check()
				})
			}
		}
	}
}
