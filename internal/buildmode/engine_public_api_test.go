// Copyright (c) 2026 Reliant Labs
package buildmode_test

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	_ "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
)

// engineAPIFile is Reliant Engine's public-API allowlist (design §3.9).
const engineAPIFile = "proto/engine-public-api.txt"

// Every reliant.engine.v1 service is classified in engine-public-api.txt
// exactly once, and the file names no service that does not exist: nothing
// in Engine's API becomes public by accident.
func TestEnginePublicAPIClassifiesEveryService(t *testing.T) {
	t.Parallel()
	f, err := os.Open(filepath.Join(repoRoot(t), engineAPIFile))
	if err != nil {
		t.Fatalf("open %s: %v", engineAPIFile, err)
	}
	defer f.Close()
	listed := map[string]string{}
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 || (fields[0] != "export" && fields[0] != "withhold") {
			t.Fatalf("%s:%d: want `export <Service>` or `withhold <Service>`, got %q", engineAPIFile, n, line)
		}
		if prev, dup := listed[fields[1]]; dup {
			t.Fatalf("%s:%d: %s is listed twice (%s, %s)", engineAPIFile, n, fields[1], prev, fields[0])
		}
		listed[fields[1]] = fields[0]
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}

	declared := map[string]bool{}
	protoregistry.GlobalFiles.RangeFilesByPackage("reliant.engine.v1", func(fd protoreflect.FileDescriptor) bool {
		for i := 0; i < fd.Services().Len(); i++ {
			declared[string(fd.Services().Get(i).Name())] = true
		}
		return true
	})
	if len(declared) == 0 {
		t.Fatal("no reliant.engine.v1 service is registered: the generated package did not load")
	}
	for svc := range declared {
		if _, ok := listed[svc]; !ok {
			t.Errorf("reliant.engine.v1.%s is not classified in %s: add `export %s` or `withhold %s`", svc, engineAPIFile, svc, svc)
		}
	}
	for svc := range listed {
		if !declared[svc] {
			t.Errorf("%s lists %s, which reliant.engine.v1 does not declare", engineAPIFile, svc)
		}
	}
}
