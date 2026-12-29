package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/clientsymbols"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/symbolicate"
)

const testShopDSYM = "../../pkg/symbolicate/testdata/apple/Shop"

// stubClientSymbols states the env's render and keeps swift-demangle,
// c++filt and the declaration lookup out of the test.
func stubClientSymbols(t *testing.T, e *KCLEntities) {
	t.Helper()
	prevRender, prevDemangle, prevDemangleCXX, prevApps := clientSymbolsRender, clientSymbolsDemangle, clientSymbolsDemangleCXX, obsClientAppsLookup
	clientSymbolsRender = func(context.Context, string, string) (*KCLEntities, error) { return e, nil }
	clientSymbolsDemangle = func() symbolicate.Demangler { return nil }
	clientSymbolsDemangleCXX = func() symbolicate.Demangler { return nil }
	obsClientAppsLookup = func(context.Context, string) ([]obsbackend.ClientApp, error) {
		return []obsbackend.ClientApp{{Name: "shop", Platform: "ios", AppID: "com.example.shop"}}, nil
	}
	t.Cleanup(func() {
		clientSymbolsRender, clientSymbolsDemangle, clientSymbolsDemangleCXX, obsClientAppsLookup = prevRender, prevDemangle, prevDemangleCXX, prevApps
	})
}

// An env whose observability is not hosted keeps the build's debug files
// under .forge, where the local backend's issues read them.
func TestObsClientSymbolsUploadKeepsLocalDebugFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "forge.yaml"), []byte("name: shop\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dsym, err := filepath.Abs(testShopDSYM)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	stubClientSymbols(t, &KCLEntities{})
	var out bytes.Buffer
	if err := runObsClientSymbolsUpload(context.Background(), &out, &out, "dev", "shop", []string{dsym}, obsClientSymbolsOpts{build: "412", jsonOut: true}); err != nil {
		t.Fatalf("upload: %v\n%s", err, out.String())
	}
	var doc obsClientSymbolsDoc
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !doc.OK || doc.Store != clientSymbolsStoreLocal || len(doc.Builds) != 1 || len(doc.Builds[0].Files) != 1 || doc.Builds[0].Files[0].Kind != symbolicate.KindDSYM {
		t.Fatalf("doc = %+v", doc)
	}
	b, ok, err := clientsymbols.ForEnv(dir, "dev").Open("shop", "412")
	if err != nil || !ok || b.Manifest.Build != "412" {
		t.Fatalf("Open = %v %v %v", b, ok, err)
	}
}

// A hosted env's debug files go to the registry, keyed by app and build.
func TestObsClientSymbolsUploadPushesForAHostedEnv(t *testing.T) {
	stubClientSymbols(t, hostedEntities(nil))
	prevBase, prevPush := clientSymbolsBase, clientSymbolsPush
	clientSymbolsBase = func(context.Context, string, *KCLEntities) (string, error) { return "registry.example/org-1/shop", nil }
	var repo, tag string
	var annotations map[string]string
	clientSymbolsPush = func(_ context.Context, r, tg string, a map[string]string, layer []byte) (string, error) {
		if len(layer) == 0 {
			t.Error("pushed an empty layer")
		}
		repo, tag, annotations = r, tg, a
		return "sha256:" + strings.Repeat("7", 64), nil
	}
	t.Cleanup(func() { clientSymbolsBase, clientSymbolsPush = prevBase, prevPush })
	var out bytes.Buffer
	err := runObsClientSymbolsUpload(context.Background(), &out, &out, "prod", "shop", []string{testShopDSYM}, obsClientSymbolsOpts{build: "1.4.0+412"})
	if err != nil {
		t.Fatalf("upload: %v\n%s", err, out.String())
	}
	if repo != "registry.example/org-1/shop/shop-symbols" || tag != "1.4.0_412" || annotations["dev.forge.client_symbols.build"] != "1.4.0+412" {
		t.Errorf("pushed %s:%s %v", repo, tag, annotations)
	}
	if !strings.Contains(out.String(), "dsym") {
		t.Errorf("output:\n%s", out.String())
	}
}

// What is not a debug file is the request's fault, and nothing is filed.
func TestObsClientSymbolsUploadRefusesAFileThatIsNoDebugFile(t *testing.T) {
	stubClientSymbols(t, &KCLEntities{})
	junk := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(junk, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := runObsClientSymbolsUpload(context.Background(), &out, &out, "dev", "shop", []string{junk}, obsClientSymbolsOpts{build: "412"})
	var oe *obsbackend.Error
	if !errors.As(err, &oe) || oe.ExitCode() != obsbackend.ExitWrong {
		t.Fatalf("err = %v, want a wrong-request refusal", err)
	}
	if err := runObsClientSymbolsUpload(context.Background(), &out, &out, "dev", "shop", []string{junk}, obsClientSymbolsOpts{build: "../x"}); err == nil {
		t.Error("a build with a path separator was accepted")
	}
}
