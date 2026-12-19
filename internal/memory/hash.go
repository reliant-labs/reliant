// Copyright (c) 2026 Reliant Labs

package memory

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strings"

	"golang.org/x/text/unicode/norm"
)

// ContentHash is the dedupe key of a fact's content (memory_items.content_hash):
// sha256 of the normalised subject, a newline, and the normalised body.
// Normalising is NFC, whitespace runs collapsed to one space, trimmed and
// lowercased, so "Prod DB is  PG16" and "prod db is PG16 " are one fact. The
// stored text keeps its case and spacing; only the hash folds them.
func ContentHash(subject, body string) string {
	sum := sha256.Sum256([]byte(normaliseForHash(subject) + "\n" + normaliseForHash(body)))
	return hex.EncodeToString(sum[:])
}

// keyedContentHash encodes fields separately and preserves every byte of state.
func keyedContentHash(ref, subject, body string) string {
	encoded := []byte("keyed-state")
	for _, field := range []string{ref, subject, body} {
		encoded = binary.BigEndian.AppendUint64(encoded, uint64(len(field)))
		encoded = append(encoded, field...)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func normaliseForHash(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(norm.NFC.String(s)), " "))
}
