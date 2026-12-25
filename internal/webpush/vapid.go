// Copyright (c) 2026 Reliant Labs
package webpush

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	// tokenLifetime is how long a VAPID token is valid (at most 24h, RFC 8292
	// §2), and tokenReuse how long one is sent: Apple asks senders not to mint
	// one more than once an hour.
	tokenLifetime = 12 * time.Hour
	tokenReuse    = 6 * time.Hour
	// maxTokens bounds the cache: an audience is the origin of an endpoint a
	// browser supplied, so their number is not ours to choose.
	maxTokens = 256
)

// vapid signs this server's messages (RFC 8292).
type vapid struct {
	key     *ecdsa.PrivateKey
	public  string
	subject string

	mu     sync.Mutex
	tokens map[string]vapidToken
}

type vapidToken struct {
	value    string
	mintedAt time.Time
}

// newVAPID reads the private key (base64url of its 32 bytes). Its error never
// holds the key.
func newVAPID(privateKey, subject string) (*vapid, error) {
	raw, err := decodeKey(strings.TrimSpace(privateKey))
	if err != nil {
		return nil, errors.New("webpush: the VAPID private key is not base64url")
	}
	key, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	if err != nil {
		return nil, errors.New("webpush: the VAPID private key is not a P-256 private key")
	}
	pub, err := key.PublicKey.Bytes()
	if err != nil {
		return nil, errors.New("webpush: the VAPID private key has no public key")
	}
	if !strings.HasPrefix(subject, "https://") && !strings.HasPrefix(subject, "mailto:") {
		return nil, errors.New("webpush: the VAPID subject must be an https: URL or a mailto: address")
	}
	return &vapid{key: key, public: base64.RawURLEncoding.EncodeToString(pub), subject: subject, tokens: map[string]vapidToken{}}, nil
}

// authorization is the Authorization header for a push service (its origin).
func (v *vapid) authorization(audience string, now time.Time) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	t, ok := v.tokens[audience]
	if !ok || now.Sub(t.mintedAt) >= tokenReuse {
		signed, err := jwt.NewWithClaims(jwt.SigningMethodES256, jwt.MapClaims{
			"aud": audience,
			"exp": now.Add(tokenLifetime).Unix(),
			"sub": v.subject,
		}).SignedString(v.key)
		if err != nil {
			return "", fmt.Errorf("webpush: sign the VAPID token: %w", err)
		}
		if len(v.tokens) >= maxTokens {
			clear(v.tokens)
		}
		t = vapidToken{value: signed, mintedAt: now}
		v.tokens[audience] = t
	}
	return "vapid t=" + t.value + ", k=" + v.public, nil
}
