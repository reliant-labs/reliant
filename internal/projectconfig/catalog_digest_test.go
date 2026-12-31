package projectconfig

import "testing"

func TestCatalogDigest_IgnoresOrderAndIsContentSensitive(t *testing.T) {
	a := `[{"slug":"pr-review","relative_path":"control-plane/.reliant/workflows/pr-review.yaml","yaml_content":"x","content_hash":"h1"},{"slug":"cp-merge","yaml_content":"y","content_hash":"h2"}]`
	b := `[{"slug":"cp-merge","yaml_content":"y","content_hash":"h2"},{"slug":"pr-review","relative_path":"control-plane/.reliant/workflows/pr-review.yaml","yaml_content":"x","content_hash":"h1"}]`
	c := `[{"slug":"cp-merge","yaml_content":"y","content_hash":"h3"},{"slug":"pr-review","relative_path":"control-plane/.reliant/workflows/pr-review.yaml","yaml_content":"x","content_hash":"h1"}]`
	da, err := CatalogDigest(&a, nil)
	if err != nil {
		t.Fatal(err)
	}
	db, _ := CatalogDigest(&b, nil)
	dc, _ := CatalogDigest(&c, nil)
	if da != db {
		t.Fatal("order changed the digest")
	}
	if da == dc {
		t.Fatal("a content change did not change the digest")
	}
	if d, _ := CatalogDigest(nil, nil); d != "" {
		t.Fatalf("no catalog = %q, want empty", d)
	}
	bad := "{"
	if _, err := CatalogDigest(&bad, nil); err == nil {
		t.Fatal("malformed JSON accepted")
	}
}
