package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/memory"
)

func TestMLModelPushPrintsDigestPinnedRefAndWarnsOnPickle(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"pytorch_model.bin": "w", "config.json": "{}"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store := memory.New()
	prev := mlModelTarget
	t.Cleanup(func() { mlModelTarget = prev })
	var gotRepo string
	mlModelTarget = func(repo string) (content.Storage, error) { gotRepo = repo; return store, nil }

	var out, errOut bytes.Buffer
	o := mlModelPushOptions{name: "support-assistant", repository: "registry.example/acme/models/support-assistant", jsonOut: true}
	if err := runMLModelPush(context.Background(), &out, &errOut, dir, o); err != nil {
		t.Fatal(err)
	}
	var res mlModelPushResult
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("--json is not one document: %v\n%s", err, out.String())
	}
	if gotRepo != o.repository || !strings.HasPrefix(res.Ref, o.repository+"@sha256:") || res.Ref != o.repository+"@"+res.Digest {
		t.Fatalf("ref %q digest %q repo %q", res.Ref, res.Digest, gotRepo)
	}
	if len(res.Files) != 2 || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "pytorch_model.bin") || errOut.Len() != 0 {
		t.Fatalf("files %v warnings %v stderr %q", res.Files, res.Warnings, errOut.String())
	}

	out.Reset()
	o.jsonOut = false
	if err := runMLModelPush(context.Background(), &out, &errOut, dir, o); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), res.Ref) || !strings.Contains(errOut.String(), "warning: pytorch_model.bin") {
		t.Fatalf("human output: %s / %s", out.String(), errOut.String())
	}
}

func TestMLModelPushRefusesBadInput(t *testing.T) {
	dir := t.TempDir()
	for _, o := range []mlModelPushOptions{{name: "Bad_Name", repository: "r.example/m"}, {name: "m"}} {
		if err := runMLModelPush(context.Background(), &bytes.Buffer{}, &bytes.Buffer{}, dir, o); err == nil {
			t.Errorf("%+v accepted", o)
		}
	}
}
