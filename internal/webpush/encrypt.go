// Copyright (c) 2026 Reliant Labs
package webpush

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

const (
	saltLen = 16
	authLen = 16
	// recordSize is the aes128gcm record size (RFC 8188). A message is one
	// record: push services accept bodies up to 4096 bytes.
	recordSize = 4096
	// MaxPayload is the longest payload one record holds: the body less its
	// header (salt, record size, key length, key), the GCM tag and the
	// delimiter byte.
	MaxPayload = recordSize - (saltLen + 4 + 1 + 65) - 16 - 1
)

// decodeKey reads a browser's key, base64url with or without padding.
func decodeKey(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}

// subscriptionKeys are a subscription's p256dh and auth, checked: a point on
// P-256, and 16 bytes.
func subscriptionKeys(sub Subscription) (*ecdh.PublicKey, []byte, error) {
	raw, err := decodeKey(sub.P256dh)
	if err != nil {
		return nil, nil, errors.New("webpush: p256dh is not base64url")
	}
	pub, err := ecdh.P256().NewPublicKey(raw)
	if err != nil {
		return nil, nil, errors.New("webpush: p256dh is not a P-256 public key")
	}
	auth, err := decodeKey(sub.Auth)
	if err != nil || len(auth) != authLen {
		return nil, nil, fmt.Errorf("webpush: auth is not %d bytes of base64url", authLen)
	}
	return pub, auth, nil
}

// encrypt seals payload for sub (RFC 8291, content encoding aes128gcm) under a
// fresh key pair and salt, so only that browser can read it: the push service
// carries it sealed.
func encrypt(sub Subscription, payload []byte) ([]byte, error) {
	ephemeral, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	return seal(sub, payload, ephemeral, salt)
}

func seal(sub Subscription, payload []byte, ephemeral *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	if len(payload) > MaxPayload {
		return nil, fmt.Errorf("webpush: a payload of %d bytes is over the limit of %d", len(payload), MaxPayload)
	}
	uaPublic, auth, err := subscriptionKeys(sub)
	if err != nil {
		return nil, err
	}
	shared, err := ephemeral.ECDH(uaPublic)
	if err != nil {
		return nil, err
	}
	asPublic := ephemeral.PublicKey().Bytes()

	// RFC 8291 §3.4: the input keying material binds both public keys.
	info := "WebPush: info\x00" + string(uaPublic.Bytes()) + string(asPublic)
	ikm, err := hkdf.Key(sha256.New, shared, auth, info, 32)
	if err != nil {
		return nil, err
	}
	// RFC 8188 §2.2, §2.3.
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	body := make([]byte, 0, saltLen+4+1+len(asPublic)+len(payload)+1+gcm.Overhead())
	body = append(body, salt...)
	body = binary.BigEndian.AppendUint32(body, recordSize)
	body = append(body, byte(len(asPublic)))
	body = append(body, asPublic...)
	// 0x02 marks the last (here, the only) record.
	plain := append(append(make([]byte, 0, len(payload)+1), payload...), 2)
	return gcm.Seal(body, nonce, plain, nil), nil
}
