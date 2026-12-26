// Command releasekeys records, for a release being cut, every lint rollout row
// and codemod this tree declares with releasekey.Next and no release has
// shipped yet, in internal/releasekey/released.txt:
//
//	go run ./internal/tools/releasekeys -version v1.50.0
//
// scripts/release-forge.sh runs it in the tagged commit's tree when the
// release moves NEXT_VERSION, and commits the ledger with the bookkeeping. The
// tag carries exactly the keys that tree declares, so nothing has to compare
// rows with tags afterwards (internal/releasekey).
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/reliant-labs/forge/internal/atomicfile"
	_ "github.com/reliant-labs/forge/internal/cli" // registers the codemods defined there
	"github.com/reliant-labs/forge/internal/cli/lint"
	"github.com/reliant-labs/forge/internal/codemod"
	"github.com/reliant-labs/forge/internal/releasekey"
)

func main() {
	root := flag.String("root", ".", "the forge checkout whose ledger is written")
	version := flag.String("version", "", "the final release being cut (vX.Y.Z)")
	flag.Parse()
	if err := record(*root, *version, unreleasedKeys(), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "releasekeys:", err)
		os.Exit(1)
	}
}

// unreleasedKeys are the keys this build declares Next and its ledger does not
// name.
func unreleasedKeys() []releasekey.Key {
	var keys []releasekey.Key
	for _, id := range lint.UnreleasedRules() {
		keys = append(keys, releasekey.Key{Kind: releasekey.LintRule, ID: id})
	}
	for _, c := range codemod.All() {
		if c.Unreleased() {
			keys = append(keys, releasekey.Key{Kind: releasekey.Codemod, ID: c.Name})
		}
	}
	return keys
}

// record writes keys into root's ledger as shipped in version.
func record(root, version string, keys []releasekey.Key, out io.Writer) error {
	path := filepath.Join(root, filepath.FromSlash(releasekey.LedgerFile))
	ledger, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	next, err := releasekey.Record(string(ledger), version, keys)
	if err != nil {
		return err
	}
	for _, k := range keys {
		fmt.Fprintf(out, "  %s %s ships in %s\n", k.Kind, k.ID, version)
	}
	if len(keys) == 0 {
		fmt.Fprintf(out, "  no unreleased lint rule or codemod to record for %s\n", version)
		return nil
	}
	return atomicfile.WriteFile(path, []byte(next), 0o644)
}
