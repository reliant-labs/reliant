package release

import (
	"encoding/json"
	"strings"
	"testing"
)

func fileArtifact(c *FileCopy) Artifact {
	return Artifact{Kind: KindFile, Mode: ModeShared, Version: "dist/functions.tgz", Integrity: "sha256:" + strings.Repeat("a", 64), Copy: c}
}

func TestFileCopyValidate(t *testing.T) {
	t.Parallel()
	ref := "ghcr.io/acme/edge-files@sha256:" + strings.Repeat("b", 64)
	for name, c := range map[string]*FileCopy{
		"none recorded":         nil,
		"registry":              {Store: FileCopyRegistry, Ref: ref},
		"machine":               {Store: FileCopyMachine},
		"machine after refusal": {Store: FileCopyMachine, Reason: "the registry copy failed"},
		"not kept":              {Store: FileCopyNone, Reason: "keep_copy = False"},
		"a newer forge's store": {Store: "bucket"},
	} {
		if err := fileArtifact(c).Validate("edge/dist/functions.tgz"); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, c := range map[string]*FileCopy{
		"no store":             {},
		"registry without ref": {Store: FileCopyRegistry},
		"ref without digest":   {Store: FileCopyRegistry, Ref: "ghcr.io/acme/edge-files:v1"},
		"machine with a ref":   {Store: FileCopyMachine, Ref: ref},
		"none without reason":  {Store: FileCopyNone},
		"none with a ref":      {Store: FileCopyNone, Ref: ref, Reason: "x"},
	} {
		if err := fileArtifact(c).Validate("edge/dist/functions.tgz"); err == nil {
			t.Errorf("%s: accepted %+v", name, c)
		}
	}
	image := Artifact{Kind: KindOCI, Mode: ModeShared, Digests: map[string]string{SharedVariant: "sha256:" + strings.Repeat("c", 64)},
		Copy: &FileCopy{Store: FileCopyMachine}}
	if err := image.Validate("api"); err == nil {
		t.Error("an image recorded a file copy")
	}
}

// A copy is evidence: the same bytes with or without one, or kept
// elsewhere, are the same release; and an older forge reads a release that
// records one.
func TestFileCopyIsNotIdentity(t *testing.T) {
	t.Parallel()
	kept := fileArtifact(&FileCopy{Store: FileCopyMachine})
	if !fileArtifact(nil).sameIdentity(kept) || !kept.sameIdentity(fileArtifact(&FileCopy{Store: FileCopyNone, Reason: "x"})) {
		t.Fatal("a file copy took part in the artifact's identity")
	}
	line, err := json.Marshal(Release{Version: "v1", Artifacts: map[string]Artifact{"edge/dist/functions.tgz": kept}})
	if err != nil {
		t.Fatal(err)
	}
	var older struct {
		Version   string `json:"version"`
		Artifacts map[string]struct {
			Integrity string `json:"integrity"`
		} `json:"artifacts"`
	}
	if err := json.Unmarshal(line, &older); err != nil || older.Artifacts["edge/dist/functions.tgz"].Integrity != kept.Integrity {
		t.Fatalf("an older reader: %v, %+v", err, older)
	}
	plain, _ := json.Marshal(fileArtifact(nil))
	if strings.Contains(string(plain), `"copy"`) {
		t.Errorf("a file without a copy names the field: %s", plain)
	}
}

func TestFileCopyRepository(t *testing.T) {
	t.Parallel()
	got, err := FileCopyRepository("registry.reliantlabs.io/org-1/acme/", "edge")
	if err != nil || got != "registry.reliantlabs.io/org-1/acme/edge-files" {
		t.Fatalf("FileCopyRepository = %q, %v", got, err)
	}
	for _, bad := range []struct{ base, workload string }{
		{"", "edge"}, {"r/o/p", "Edge"}, {"r/o/p", strings.Repeat("a", 60)}, {"r/o/p", "a.b"},
	} {
		if _, err := FileCopyRepository(bad.base, bad.workload); err == nil {
			t.Errorf("FileCopyRepository(%q, %q) accepted", bad.base, bad.workload)
		}
	}
	c := &FileCopy{Store: FileCopyRegistry, Ref: got + "@sha256:" + strings.Repeat("d", 64)}
	if repo, d, ok := c.SplitRef(); !ok || repo != got || !ValidDigest(d) || !c.Kept() {
		t.Errorf("SplitRef = %q %q %v", repo, d, ok)
	}
	if (&FileCopy{Store: FileCopyNone, Reason: "x"}).Kept() || (*FileCopy)(nil).Kept() || !(&FileCopy{Store: FileCopyMachine}).Kept() {
		t.Error("Kept")
	}
}
