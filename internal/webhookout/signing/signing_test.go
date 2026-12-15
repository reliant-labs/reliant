// Copyright (c) 2025 Reliant Labs
package signing

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// The vectors of the Standard Webhooks reference Go library
// (github.com/standard-webhooks/standard-webhooks, libraries/go/webhook_test.go,
// TestWebhookSign), which every conforming implementation produces.
const (
	vectorSecret    = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
	vectorMsgID     = "msg_p5jXN8AQM9LWM0D4loKWxJek"
	vectorTimestamp = 1614265330
	vectorPayload   = `{"test": 2432232314}`
	vectorSignature = "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE="
)

func vectorKey(t *testing.T) []byte {
	t.Helper()
	key, err := DecodeSecret(vectorSecret)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestSign_MatchesTheSpecVector(t *testing.T) {
	got := Sign(vectorKey(t), vectorMsgID, time.Unix(vectorTimestamp, 0), []byte(vectorPayload))
	if got != vectorSignature {
		t.Fatalf("Sign = %s, want the spec's %s", got, vectorSignature)
	}
}

func TestDecodeSecret_PrefixIsOptional(t *testing.T) {
	a, err := DecodeSecret(vectorSecret)
	if err != nil {
		t.Fatal(err)
	}
	b, err := DecodeSecret(strings.TrimPrefix(vectorSecret, SecretPrefix))
	if err != nil || string(a) != string(b) {
		t.Fatalf("unprefixed secret decoded to %q, %v; want %q", b, err, a)
	}
	for _, bad := range []string{"", SecretPrefix, "whsec_not base64!"} {
		if _, err := DecodeSecret(bad); err == nil {
			t.Errorf("DecodeSecret(%q) accepted an invalid secret", bad)
		}
	}
}

func TestHeaders_SignWithEveryKeyAndVerifyWithEither(t *testing.T) {
	old := vectorKey(t)
	fresh, err := NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	newKey, err := DecodeSecret(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if len(newKey) != SecretBytes || !strings.HasPrefix(fresh, SecretPrefix) {
		t.Fatalf("NewSecret = %q (%d bytes), want whsec_ and %d bytes", fresh, len(newKey), SecretBytes)
	}
	now := time.Unix(vectorTimestamp, 0)
	h := http.Header{}
	if err := Headers(h, [][]byte{newKey, old}, vectorMsgID, now, []byte(vectorPayload)); err != nil {
		t.Fatal(err)
	}
	if h.Get(HeaderID) != vectorMsgID || h.Get(HeaderTimestamp) != "1614265330" {
		t.Fatalf("headers = %v", h)
	}
	sigs := strings.Split(h.Get(HeaderSignature), " ")
	if len(sigs) != 2 || sigs[1] != vectorSignature {
		t.Fatalf("signature header = %q, want two signatures, the old key's being the spec vector", h.Get(HeaderSignature))
	}
	for name, key := range map[string][]byte{"new": newKey, "old": old} {
		if err := Verify(key, h, []byte(vectorPayload), now, 5*time.Minute); err != nil {
			t.Errorf("a receiver holding the %s secret cannot verify: %v", name, err)
		}
	}
	if err := Verify(old, h, []byte(vectorPayload+" "), now, 5*time.Minute); err == nil {
		t.Error("a modified payload verified")
	}
	if err := Verify(old, h, []byte(vectorPayload), now.Add(10*time.Minute), 5*time.Minute); err == nil {
		t.Error("a stale timestamp verified")
	}
}

// A receiver refuses a delivery whose signed headers were tampered with, one
// signed under a key it does not hold, one stamped too far ahead or behind,
// and one missing a header: the id and timestamp are inside the signed
// content, so changing either breaks every signature.
func TestVerify_RefusesTamperedHeadersAndForeignKeys(t *testing.T) {
	key := vectorKey(t)
	now := time.Unix(vectorTimestamp, 0)
	signed := func() http.Header {
		h := http.Header{}
		if err := Headers(h, [][]byte{key}, vectorMsgID, now, []byte(vectorPayload)); err != nil {
			t.Fatal(err)
		}
		return h
	}
	if err := Verify(key, signed(), []byte(vectorPayload), now, 5*time.Minute); err != nil {
		t.Fatalf("an untouched delivery did not verify: %v", err)
	}

	foreign, err := NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	foreignKey, err := DecodeSecret(foreign)
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		key    []byte
		mutate func(http.Header)
	}{
		"another message id":     {key, func(h http.Header) { h.Set(HeaderID, "msg_other") }},
		"an earlier timestamp":   {key, func(h http.Header) { h.Set(HeaderTimestamp, "1614265329") }},
		"a future timestamp":     {key, func(h http.Header) { h.Set(HeaderTimestamp, "1614266330") }},
		"a garbled timestamp":    {key, func(h http.Header) { h.Set(HeaderTimestamp, "soon") }},
		"a forged signature":     {key, func(h http.Header) { h.Set(HeaderSignature, "v1,"+strings.Repeat("A", 43)+"=") }},
		"no signature":           {key, func(h http.Header) { h.Del(HeaderSignature) }},
		"no message id":          {key, func(h http.Header) { h.Del(HeaderID) }},
		"no timestamp":           {key, func(h http.Header) { h.Del(HeaderTimestamp) }},
		"a key the sender lacks": {foreignKey, func(http.Header) {}},
	} {
		h := signed()
		tc.mutate(h)
		if err := Verify(tc.key, h, []byte(vectorPayload), now, 5*time.Minute); err == nil {
			t.Errorf("%s: verified", name)
		}
	}
}

func TestHeaders_RefusesAMessageIDWithADot(t *testing.T) {
	if err := Headers(http.Header{}, [][]byte{vectorKey(t)}, "msg.1", time.Unix(0, 0), nil); err == nil {
		t.Fatal("a message id containing '.' was signed")
	}
	if err := Headers(http.Header{}, nil, "msg_1", time.Unix(0, 0), nil); err == nil {
		t.Fatal("signed with no key")
	}
}
