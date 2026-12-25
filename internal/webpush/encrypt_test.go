// Copyright (c) 2026 Reliant Labs
package webpush

import (
	"crypto/ecdh"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func b64(t *testing.T, s string) []byte {
	t.Helper()
	raw, err := decodeKey(s)
	require.NoError(t, err)
	return raw
}

// The worked example of RFC 8291 §5: its keys, salt and text give its body.
func TestSeal_MatchesTheRFC8291Example(t *testing.T) {
	t.Parallel()
	const body = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27ml" +
		"mlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPT" +
		"pK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	sub := Subscription{
		P256dh: "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4",
		Auth:   "BTBZMqHH6r4Tts7J_aSIgg",
	}
	sender, err := ecdh.P256().NewPrivateKey(b64(t, "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	require.NoError(t, err)

	got, err := seal(sub, []byte("When I grow up, I want to be a watermelon"), sender, b64(t, body)[:saltLen])
	require.NoError(t, err)
	require.Equal(t, body, base64.RawURLEncoding.EncodeToString(got))
}

func TestSeal_PayloadLimit(t *testing.T) {
	t.Parallel()
	sub := newBrowser(t).sub
	body, err := encrypt(sub, []byte(strings.Repeat("a", MaxPayload)))
	require.NoError(t, err)
	require.Len(t, body, recordSize, "the longest payload fills the 4096 bytes push services accept")
	_, err = encrypt(sub, []byte(strings.Repeat("a", MaxPayload+1)))
	require.ErrorContains(t, err, "over the limit")
}
