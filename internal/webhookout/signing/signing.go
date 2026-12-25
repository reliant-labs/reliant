// Copyright (c) 2025 Reliant Labs

// Package signing signs outbound webhooks per the Standard Webhooks
// specification v1 (https://www.standardwebhooks.com,
// github.com/standard-webhooks/standard-webhooks spec/standard-webhooks.md):
// symmetric HMAC-SHA256 over "msg_id.timestamp.payload", sent as the
// webhook-id, webhook-timestamp and webhook-signature headers, with a secret
// serialized as "whsec_" + base64 of 24 to 64 random bytes.
//
// It is a few lines over crypto/hmac, written here rather than imported: the
// reference Go library (Apache-2.0) is a module of the spec repository with no
// tagged releases. signing_test.go checks this package against the reference
// library's published test vectors.
//
//forge:exclude-contract: pure functions over bytes; no state, no I/O, nothing to mock
package signing

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The Standard Webhooks headers.
const (
	HeaderID        = "webhook-id"
	HeaderTimestamp = "webhook-timestamp"
	HeaderSignature = "webhook-signature"
)

// SecretPrefix marks a serialized symmetric secret.
const SecretPrefix = "whsec_"

// SecretBytes is the length of a generated secret's key: 32 bytes (256 bits),
// inside the spec's 24 to 64.
const SecretBytes = 32

// ErrInvalidSecret is a secret that is not "whsec_" + base64 of 24 to 64 bytes.
var ErrInvalidSecret = errors.New("signing: invalid webhook secret")

// NewSecret returns a fresh random secret, serialized ("whsec_...").
func NewSecret() (string, error) {
	key := make([]byte, SecretBytes)
	if _, err := rand.Read(key); err != nil {
		return "", fmt.Errorf("signing: generate secret: %w", err)
	}
	return SecretPrefix + base64.StdEncoding.EncodeToString(key), nil
}

// DecodeSecret returns a serialized secret's key. The "whsec_" prefix is
// optional, as in the reference library.
func DecodeSecret(secret string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(secret, SecretPrefix))
	if err != nil || len(key) == 0 {
		return nil, ErrInvalidSecret
	}
	return key, nil
}

// Sign returns the v1 signature ("v1,<base64>") of payload sent as msgID at
// ts, under key.
func Sign(key []byte, msgID string, ts time.Time, payload []byte) string {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(msgID))
	h.Write([]byte{'.'})
	h.Write([]byte(strconv.FormatInt(ts.Unix(), 10)))
	h.Write([]byte{'.'})
	h.Write(payload)
	return "v1," + base64.StdEncoding.EncodeToString(h.Sum(nil))
}

// Headers sets the three Standard Webhooks headers on h: msgID, ts, and one
// signature per key, space delimited, so a receiver that holds either secret
// of a rotation verifies. msgID must not contain a '.' (the spec forbids it:
// it would make the signed content ambiguous).
func Headers(h http.Header, keys [][]byte, msgID string, ts time.Time, payload []byte) error {
	if msgID == "" || strings.Contains(msgID, ".") {
		return fmt.Errorf("signing: message id %q is empty or contains '.'", msgID)
	}
	if len(keys) == 0 {
		return errors.New("signing: no key to sign with")
	}
	sigs := make([]string, 0, len(keys))
	for _, k := range keys {
		if len(k) == 0 {
			return ErrInvalidSecret
		}
		sigs = append(sigs, Sign(k, msgID, ts, payload))
	}
	h.Set(HeaderID, msgID)
	h.Set(HeaderTimestamp, strconv.FormatInt(ts.Unix(), 10))
	h.Set(HeaderSignature, strings.Join(sigs, " "))
	return nil
}

// Verify reports whether h carries a v1 signature of payload under key, with a
// timestamp within tolerance of now (tolerance <= 0 skips the timestamp
// check). It is the receiver's half, for tests and for documentation of what a
// customer runs; it compares in constant time.
func Verify(key []byte, h http.Header, payload []byte, now time.Time, tolerance time.Duration) error {
	id, sigs, tsRaw := h.Get(HeaderID), h.Get(HeaderSignature), h.Get(HeaderTimestamp)
	if id == "" || sigs == "" || tsRaw == "" {
		return errors.New("signing: missing required headers")
	}
	sec, err := strconv.ParseInt(tsRaw, 10, 64)
	if err != nil {
		return errors.New("signing: invalid timestamp header")
	}
	ts := time.Unix(sec, 0)
	if tolerance > 0 && (now.Sub(ts) > tolerance || ts.After(now.Add(tolerance))) {
		return errors.New("signing: timestamp outside tolerance")
	}
	want := Sign(key, id, ts, payload)
	for _, got := range strings.Split(sigs, " ") {
		if hmac.Equal([]byte(got), []byte(want)) {
			return nil
		}
	}
	return errors.New("signing: no matching signature")
}
