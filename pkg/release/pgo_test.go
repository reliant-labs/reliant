package release

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestValidatePGO(t *testing.T) {
	t.Parallel()
	ok := map[string]ImagePGO{"ghcr.io/a/b": {Binaries: map[string]string{"./cmd/a": PGOOff, "./cmd/b": "sha256:" + string(bytes.Repeat([]byte("a"), 64))}}}
	if err := ValidatePGO(ok); err != nil {
		t.Errorf("ValidatePGO(%v) = %v", ok, err)
	}
	for name, bad := range map[string]map[string]ImagePGO{
		"no image": {"": {}},
		"a word":   {"x": {Binaries: map[string]string{"./cmd/a": "on"}}},
		"no name":  {"x": {Binaries: map[string]string{"": PGOOff}}},
	} {
		if ValidatePGO(bad) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestOlderDecoderIgnoresPGO is the semver proof for Release.PGO, as
// TestOlderDecoderIgnoresComponentVersions is for component versions. Nor is
// it identity: a re-cut with another record is the same release.
func TestOlderDecoderIgnoresPGO(t *testing.T) {
	t.Parallel()
	r := componentsRelease(nil)
	plain, _ := json.Marshal(r)
	if bytes.Contains(plain, []byte(`"pgo"`)) {
		t.Fatalf("a release without a record names the field: %s", plain)
	}
	with := r
	with.PGO = map[string]ImagePGO{"api": {Binaries: map[string]string{"./cmd/api": PGOOff}}}
	line, err := json.Marshal(with)
	if err != nil {
		t.Fatal(err)
	}
	var old preTestsRelease
	if err := json.Unmarshal(line, &old); err != nil || old.Version != r.Version {
		t.Fatalf("an older decoder refused the line: %v %+v", err, old)
	}
	if !r.SameContent(with) {
		t.Error("the PGO record changed the release's identity")
	}
}
