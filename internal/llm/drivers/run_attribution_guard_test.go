// Copyright (c) 2025 Reliant Labs
package drivers

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A run's attribution assertion is signed with the internal-service secret
// and names the run, its org and its end user: only Reliant's own gateway may
// receive it. So only the gateway driver (internal/llm/drivers/reliant) may
// put it on a request; a shared transport or any other driver that did would
// hand it to a third-party provider. The guard reads every file under
// internal/llm itself, so its cached result follows those files.
func TestOnlyTheGatewayDriverSendsRunAttribution(t *testing.T) {
	markers := []string{"RunAttributionAssertion", "RunAttributionHeader", "X-Reliant-Run-Attribution"}
	allowed := map[string]bool{
		// The ctx value and the signer the gateway driver calls.
		filepath.Join("..", "run_attribution.go"): true,
	}
	var offenders []string
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		if allowed[path] || filepath.Dir(path) == filepath.Join("..", "drivers", "reliant") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, m := range markers {
			if strings.Contains(string(src), m) {
				offenders = append(offenders, path)
				break
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(offenders) > 0 {
		t.Errorf("only internal/llm/drivers/reliant may send the run-attribution assertion; found in %v", offenders)
	}
}
