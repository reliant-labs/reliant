package mleval

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestHeaderSubject(t *testing.T) {
	cases := []struct {
		name string
		h    Header
		kind SubjectKind
		id   string
	}{
		{"model digest", Header{ModelDigest: "sha256:m", Model: "support"}, SubjectModel, "sha256:m"},
		{"model name only", Header{Model: "support"}, SubjectModel, "support"},
		{"release", Header{Release: "v1.4.0", ReleaseDigest: "sha256:r", ModelDigest: "sha256:m"}, SubjectRelease, "v1.4.0"},
		{"release digest only", Header{ReleaseDigest: "sha256:r"}, SubjectRelease, "sha256:r"},
		{"change variant on a release", Header{Release: "v1.4.0", ChangeKey: "support-system-prompt", ChangeVariant: "v4"}, SubjectChangeVariant, "support-system-prompt=v4"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := c.h.Subject()
			if s == nil || s.Kind != c.kind || s.ID != c.id {
				t.Fatalf("Subject() = %+v, want kind %s id %s", s, c.kind, c.id)
			}
		})
	}
	if s := (Header{EvalSetDigest: "sha256:x"}).Subject(); s != nil {
		t.Fatalf("a header naming nothing has no subject, got %+v", s)
	}
}

func TestParseChange(t *testing.T) {
	k, v, err := ParseChange("support-system-prompt=v4")
	if err != nil || k != "support-system-prompt" || v != "v4" {
		t.Fatalf("ParseChange = %q %q %v", k, v, err)
	}
	for _, bad := range []string{"", "x", "=v", "k="} {
		if _, _, err := ParseChange(bad); err == nil {
			t.Errorf("ParseChange(%q) accepted", bad)
		}
	}
}

func TestStampHeader(t *testing.T) {
	block := `{"schema":"forge.eval-results/v1","eval_set_digest":"sha256:e","custom":7}` + "\n" + `{"item_id":"a","metrics":{"m":1}}`
	out, err := StampHeader(block, map[string]string{"release": "v2", "change_key": "", "change_variant": ""})
	if err != nil {
		t.Fatal(err)
	}
	res, err := ParseResults(strings.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if res.Header.Release != "v2" || res.Header.ChangeKey != "" || len(res.Items) != 1 {
		t.Fatalf("stamped header = %+v, %d items", res.Header, len(res.Items))
	}
	var head map[string]any
	_ = json.Unmarshal([]byte(strings.SplitN(out, "\n", 2)[0]), &head)
	if head["custom"] != float64(7) {
		t.Fatalf("the harness's own header key was dropped: %v", head)
	}
	if !strings.HasSuffix(out, `{"item_id":"a","metrics":{"m":1}}`) {
		t.Fatalf("item lines changed: %q", out)
	}

	// Nothing to fill: the block is returned unchanged.
	if same, err := StampHeader(block, map[string]string{"release": ""}); err != nil || same != block {
		t.Fatalf("an empty fill changed the block: %v", err)
	}
	// A header naming another subject is refused.
	conflict := `{"schema":"forge.eval-results/v1","eval_set_digest":"sha256:e","release":"v1"}`
	if _, err := StampHeader(conflict, map[string]string{"release": "v2"}); err == nil || !strings.Contains(err.Error(), `"v1"`) {
		t.Fatalf("a conflicting release was accepted: %v", err)
	}
}

func TestDatasetParseDigestAppend(t *testing.T) {
	data := []byte(`{"schema":"forge.eval-dataset/v1","name":"support"}` + "\n" +
		`{"item_id":"q1","input":"How do I reset my password?","expected":"Settings > Security","segments":["account"]}` + "\n" +
		`{"item_id":"q2","input":{"messages":[{"role":"user","content":"refund?"}]},"segments":["billing"]}` + "\n")
	ds, err := ParseDataset(data)
	if err != nil {
		t.Fatal(err)
	}
	if ds.Header == nil || ds.Header.Name != "support" || len(ds.Items) != 2 {
		t.Fatalf("parsed %+v", ds)
	}
	if got := ds.Segments(); strings.Join(got, ",") != "account,billing" {
		t.Fatalf("segments = %v", got)
	}
	if ds.Digest != DatasetDigest(data) || !strings.HasPrefix(ds.Digest, "sha256:") {
		t.Fatalf("digest = %s", ds.Digest)
	}

	next, err := AppendItem(data, DatasetItem{ID: "q3", Input: json.RawMessage(`"cancel my plan"`), Source: "api"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(next), string(data)) {
		t.Fatal("appending rewrote earlier items")
	}
	nds, err := ParseDataset(next)
	if err != nil || len(nds.Items) != 3 || nds.Digest == ds.Digest {
		t.Fatalf("after append: %d items, digest %s (was %s), %v", len(nds.Items), nds.Digest, ds.Digest, err)
	}
	if _, err := AppendItem(next, DatasetItem{ID: "q1"}); err == nil {
		t.Fatal("an existing item_id was appended again")
	}
	// A file with no trailing newline still appends on its own line.
	noNL, err := AppendItem([]byte(`{"item_id":"a"}`), DatasetItem{ID: "b"})
	if err != nil || string(noNL) != "{\"item_id\":\"a\"}\n{\"item_id\":\"b\"}\n" {
		t.Fatalf("append without newline = %q, %v", noNL, err)
	}
}

func TestDatasetRefusals(t *testing.T) {
	for name, data := range map[string]string{
		"no id":        `{"input":"x"}`,
		"duplicate id": `{"item_id":"a"}` + "\n" + `{"item_id":"a"}`,
		"other schema": `{"schema":"forge.eval-results/v1","eval_set_digest":"sha256:x"}`,
		"not json":     `{item_id`,
	} {
		if _, err := ParseDataset([]byte(data)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestReferenceHarnessDatasetReads: the reference harness's eval set (no
// header, its own prompt/answer keys) is a dataset as it stands.
func TestReferenceHarnessDatasetReads(t *testing.T) {
	data, err := os.ReadFile("testdata/harness/dataset.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	ds, err := ParseDataset(data)
	if err != nil || len(ds.Items) != 10 || ds.Header != nil {
		t.Fatalf("reference dataset: %d items, header %v, %v", len(ds.Items), ds.Header, err)
	}
}
