package symbolicate

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// FingerprintVersion is the fp_version of csfp1.
const FingerprintVersion = 1

// How many frames a fingerprint is made of: the first in-app ones, else the
// first resolved ones of a stack with no in-app frame.
const (
	fingerprintInApp = 5
	fingerprintAny   = 3
)

// Fingerprint is the csfp1 fingerprint of a symbolicated stack (see the
// package documentation): 16 lowercase hex digits, the shape of a server
// fingerprint, so one issue id grammar holds both. ok is false when no frame
// resolved: such a stack keeps the fingerprint it was grouped by before.
func Fingerprint(service, typ string, frames []Frame) (string, bool) {
	keys := FrameKeys(frames)
	if len(keys) == 0 {
		return "", false
	}
	parts := append([]string{"csfp1", service, typ}, keys...)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x1f")))
	return hex.EncodeToString(sum[:8]), true
}

// FrameKeys are the keys a fingerprint is made of.
func FrameKeys(frames []Frame) []string {
	var keys []string
	for _, f := range frames {
		if f.Symbolicated && f.InApp && f.key != "" {
			keys = append(keys, f.key)
			if len(keys) == fingerprintInApp {
				return keys
			}
		}
	}
	if len(keys) > 0 {
		return keys
	}
	for _, f := range frames {
		if f.Symbolicated && f.key != "" {
			keys = append(keys, f.key)
			if len(keys) == fingerprintAny {
				break
			}
		}
	}
	return keys
}

// Culprit is the frame an issue is attributed to: the first in-app frame
// that resolved, else the first that resolved. ok is false when none did.
func Culprit(frames []Frame) (Frame, bool) {
	for _, f := range frames {
		if f.Symbolicated && f.InApp {
			return f, true
		}
	}
	for _, f := range frames {
		if f.Symbolicated {
			return f, true
		}
	}
	return Frame{}, false
}
