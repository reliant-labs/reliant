// Copyright (c) 2025 Reliant Labs
package secretprepare

import "testing"

func TestBoundedBufferCutsAtACharacter(t *testing.T) {
	b := &boundedBuffer{limit: 4}
	_, _ = b.Write([]byte("abé"))  // 4 bytes, fits
	_, _ = b.Write([]byte("cdef")) // dropped
	if s, tr := b.text(); s != "abé" || !tr {
		t.Fatalf("got %q %v", s, tr)
	}
	b = &boundedBuffer{limit: 3}
	_, _ = b.Write([]byte("abé"))
	if s, tr := b.text(); s != "ab" || !tr {
		t.Fatalf("got %q %v", s, tr)
	}
}
