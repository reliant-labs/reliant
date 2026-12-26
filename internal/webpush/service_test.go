// Copyright (c) 2026 Reliant Labs
package webpush

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
)

// secretPath stands for the part of an endpoint that must never be logged.
const secretPath = "/send/secret-device-address"

// browser is a subscribed browser: what it gave us, and the key that opens
// what it is sent.
type browser struct {
	key *ecdh.PrivateKey
	sub Subscription
}

func newBrowser(t *testing.T) browser {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)
	auth := make([]byte, authLen)
	_, _ = rand.Read(auth)
	return browser{key: key, sub: Subscription{
		// httptest's certificate is for example.com.
		Endpoint: "https://example.com" + secretPath,
		P256dh:   base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()),
		Auth:     base64.RawURLEncoding.EncodeToString(auth),
	}}
}

// open decrypts a one-record aes128gcm body as the browser does.
func (b browser) open(t *testing.T, body []byte) string {
	t.Helper()
	salt, serverKey, sealed := body[:16], body[21:86], body[86:]
	server, err := ecdh.P256().NewPublicKey(serverKey)
	require.NoError(t, err)
	shared, err := b.key.ECDH(server)
	require.NoError(t, err)
	ikm, err := hkdf.Key(sha256.New, shared, b64(t, b.sub.Auth), "WebPush: info\x00"+string(b.key.PublicKey().Bytes())+string(serverKey), 32)
	require.NoError(t, err)
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	require.NoError(t, err)
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	require.NoError(t, err)
	block, err := aes.NewCipher(cek)
	require.NoError(t, err)
	gcm, err := cipher.NewGCM(block)
	require.NoError(t, err)
	plain, err := gcm.Open(nil, nonce, sealed, nil)
	require.NoError(t, err)
	require.Equal(t, byte(2), plain[len(plain)-1], "the last record's delimiter")
	return string(plain[:len(plain)-1])
}

func vapidKey(t *testing.T) string {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)
	return base64.RawURLEncoding.EncodeToString(key.Bytes())
}

func configured(t *testing.T) *configv1.WebPushConfig {
	t.Helper()
	return &configv1.WebPushConfig{VapidPrivateKey: vapidKey(t), Subject: "https://reliant.example"}
}

// senderTo is a sender for which every public host is h, a fake push service.
func senderTo(t *testing.T, h http.HandlerFunc, now func() time.Time) Service {
	t.Helper()
	srv := netguardtest.NewTLSServer(t, h)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	svc, err := New(Deps{Config: configured(t), Guard: guardTo(srv), TLS: &tls.Config{RootCAs: roots}, Now: now})
	require.NoError(t, err)
	return svc
}

func guardTo(srv *httptest.Server) *netguard.Guard {
	g := netguard.New()
	g.Resolve = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("93.184.215.14")}, nil }
	g.Dial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return netguardtest.Dial(ctx, network, srv.Listener.Addr().String())
	}
	return g
}

func TestSend_SealedSignedAndAccepted(t *testing.T) {
	t.Parallel()
	b := newBrowser(t)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	var got *http.Request
	var body []byte
	svc := senderTo(t, func(w http.ResponseWriter, r *http.Request) {
		got = r
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusCreated)
	}, func() time.Time { return now })

	r := svc.Send(context.Background(), b.sub, Message{Payload: []byte(`{"title":"hi"}`), TTL: time.Hour, Urgency: UrgencyHigh})
	require.Equal(t, Result{Status: Accepted, Code: 201}, r)
	require.Equal(t, http.MethodPost, got.Method)
	require.Equal(t, secretPath, got.URL.Path)
	require.Equal(t, "3600", got.Header.Get("TTL"))
	require.Equal(t, "high", got.Header.Get("Urgency"))
	require.Equal(t, "aes128gcm", got.Header.Get("Content-Encoding"))
	require.Empty(t, got.Header.Get("Traceparent"), "no trace id leaves with a push")
	require.NotContains(t, string(body), "title")
	require.Equal(t, `{"title":"hi"}`, b.open(t, body))

	// The signature verifies with the key the browser was given.
	token, public, ok := strings.Cut(strings.TrimPrefix(got.Header.Get("Authorization"), "vapid t="), ", k=")
	require.True(t, ok)
	require.Equal(t, svc.PublicKey(), public)
	claims := jwt.MapClaims{}
	_, err := jwt.NewParser(jwt.WithValidMethods([]string{"ES256"}), jwt.WithTimeFunc(func() time.Time { return now })).ParseWithClaims(token, claims, func(*jwt.Token) (any, error) {
		return &svc.(*service).vapid.key.PublicKey, nil
	})
	require.NoError(t, err)
	require.Equal(t, "https://example.com", claims["aud"])
	require.Equal(t, "https://reliant.example", claims["sub"])
	require.EqualValues(t, now.Add(tokenLifetime).Unix(), claims["exp"])
}

func TestSend_Answers(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		name       string
		code       int
		retryAfter string
		want       Status
		wantRetry  time.Duration
	}{
		{name: "200", code: 200, want: Accepted},
		{name: "404", code: 404, want: Gone},
		{name: "410", code: 410, want: Gone},
		{name: "429 in seconds", code: 429, retryAfter: "120", want: RateLimited, wantRetry: 2 * time.Minute},
		{name: "429 with a date", code: 429, retryAfter: now.Add(time.Hour).Format(http.TimeFormat), want: RateLimited, wantRetry: time.Hour},
		{name: "429 with a past date", code: 429, retryAfter: now.Add(-time.Hour).Format(http.TimeFormat), want: RateLimited},
		{name: "429 without", code: 429, want: RateLimited},
		{name: "400", code: 400, want: Rejected},
		{name: "403", code: 403, want: Rejected},
		{name: "413", code: 413, want: Rejected},
		{name: "500", code: 500, want: Uncertain},
		{name: "503", code: 503, want: Uncertain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc := senderTo(t, func(w http.ResponseWriter, _ *http.Request) {
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				w.WriteHeader(tc.code)
			}, func() time.Time { return now })
			r := svc.Send(context.Background(), newBrowser(t).sub, Message{Payload: []byte("x")})
			require.Equal(t, tc.want, r.Status)
			require.Equal(t, tc.code, r.Code)
			require.Equal(t, tc.wantRetry, r.RetryAfter)
			if tc.want == Accepted {
				require.NoError(t, r.Err)
				return
			}
			require.Error(t, r.Err)
			require.NotContains(t, r.Err.Error(), "secret")
		})
	}
}

// A redirect would carry the message to an address nobody vetted as an
// endpoint.
func TestSend_NeverFollowsARedirect(t *testing.T) {
	t.Parallel()
	requests := 0
	svc := senderTo(t, func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.Header().Set("Location", "https://example.com/elsewhere")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}, nil)
	r := svc.Send(context.Background(), newBrowser(t).sub, Message{Payload: []byte("x")})
	require.Equal(t, Rejected, r.Status)
	require.Equal(t, 1, requests)
}

func TestSend_WhetherItMayHaveArrived(t *testing.T) {
	t.Parallel()
	b := newBrowser(t)

	t.Run("dropped after the request was sent", func(t *testing.T) {
		t.Parallel()
		svc := senderTo(t, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, nil)
		r := svc.Send(context.Background(), b.sub, Message{Payload: []byte("x")})
		require.Equal(t, Uncertain, r.Status)
		require.NotContains(t, r.Err.Error(), "secret")
	})
	t.Run("never connected", func(t *testing.T) {
		t.Parallel()
		g := netguard.New()
		g.Resolve = func(context.Context, string) ([]net.IP, error) { return nil, errors.New("no such host") }
		svc, err := New(Deps{Config: configured(t), Guard: g})
		require.NoError(t, err)
		r := svc.Send(context.Background(), b.sub, Message{Payload: []byte("x")})
		require.Equal(t, Unreached, r.Status)
		require.NotContains(t, r.Err.Error(), "secret")
	})
}

// The address that is dialed is judged, not the name, with the guard New picks
// by itself.
func TestSend_RefusesPrivateAddresses(t *testing.T) {
	t.Parallel()
	svc, err := New(Deps{Config: configured(t)})
	require.NoError(t, err)
	for _, host := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "[::1]", "100.100.100.200"} {
		sub := newBrowser(t).sub
		sub.Endpoint = "https://" + host + secretPath
		r := svc.Send(context.Background(), sub, Message{Payload: []byte("x")})
		require.Equal(t, Unreached, r.Status, host)
		require.ErrorContains(t, r.Err, "blocked", host)
		require.NotContains(t, r.Err.Error(), "secret")
	}
}

func TestCheck(t *testing.T) {
	t.Parallel()
	svc, err := New(Deps{})
	require.NoError(t, err)
	good := newBrowser(t).sub
	require.NoError(t, svc.Check(good))
	padded := good
	padded.Auth += "=="
	require.NoError(t, svc.Check(padded))

	for name, change := range map[string]func(*Subscription){
		"http":              func(s *Subscription) { s.Endpoint = "http://example.com" + secretPath },
		"another port":      func(s *Subscription) { s.Endpoint = "https://example.com:8443" + secretPath },
		"credentials":       func(s *Subscription) { s.Endpoint = "https://u:secret@example.com/" },
		"no host":           func(s *Subscription) { s.Endpoint = "https:///secret" },
		"not a URL":         func(s *Subscription) { s.Endpoint = "https://exa mple.com/%zzsecret" },
		"p256dh, not a key": func(s *Subscription) { s.P256dh = base64.RawURLEncoding.EncodeToString(make([]byte, 65)) },
		"p256dh, not text":  func(s *Subscription) { s.P256dh = "!" },
		"auth too short":    func(s *Subscription) { s.Auth = "AAAA" },
	} {
		sub := good
		change(&sub)
		err := svc.Check(sub)
		require.Error(t, err, name)
		require.NotContains(t, err.Error(), "secret", name)
	}
}

func TestUnconfigured(t *testing.T) {
	t.Parallel()
	for _, cfg := range []*configv1.WebPushConfig{nil, {}, {Subject: "https://reliant.example"}} {
		svc, err := New(Deps{Config: cfg})
		require.NoError(t, err)
		require.Empty(t, svc.PublicKey())
		r := svc.Send(context.Background(), newBrowser(t).sub, Message{Payload: []byte("x")})
		require.Equal(t, Unreached, r.Status)
		require.ErrorIs(t, r.Err, ErrUnavailable)
	}
}

func TestNew_RefusesAMalformedKey(t *testing.T) {
	t.Parallel()
	for name, cfg := range map[string]*configv1.WebPushConfig{
		"not base64url": {VapidPrivateKey: "not/a+key!", Subject: "https://reliant.example"},
		"too short":     {VapidPrivateKey: "c2hvcnQ", Subject: "https://reliant.example"},
		"no subject":    {VapidPrivateKey: vapidKey(t)},
		"bare address":  {VapidPrivateKey: vapidKey(t), Subject: "ops@reliant.example"},
	} {
		_, err := New(Deps{Config: cfg})
		require.Error(t, err, name)
		require.NotContains(t, err.Error(), cfg.GetVapidPrivateKey(), name)
	}
}

// One token serves an audience for tokenReuse, then a new one is minted; the
// cache stays bounded however many hosts browsers name.
func TestVAPID_TokenReuse(t *testing.T) {
	t.Parallel()
	v, err := newVAPID(vapidKey(t), "mailto:ops@reliant.example")
	require.NoError(t, err)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	at := func(audience string, d time.Duration) string {
		h, err := v.authorization(audience, now.Add(d))
		require.NoError(t, err)
		return h
	}
	first := at("https://a.example", 0)
	require.Equal(t, first, at("https://a.example", tokenReuse-time.Second))
	require.NotEqual(t, first, at("https://b.example", 0))
	require.NotEqual(t, first, at("https://a.example", tokenReuse))
	for i := range maxTokens + 5 {
		at("https://"+strings.Repeat("x", i+1)+".example", 0)
	}
	require.LessOrEqual(t, len(v.tokens), maxTokens)
}
