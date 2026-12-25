// Copyright (c) 2026 Reliant Labs
package previewtunnel

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/websocket"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"

	"github.com/reliant-labs/reliant/internal/previewtunnel/previewtunneltest"
)

// reachCounter is a machine that counts the requests reaching it.
func reachCounter(reached *atomic.Int32) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Add(1)
		_, _ = w.Write([]byte("reached"))
	})
}

// send is a GET of path for machine daemonID carrying authz ("" none).
func (g *gateway) send(t *testing.T, path, daemonID, authz string) (int, string, string) {
	t.Helper()
	resp := g.request(t, http.MethodGet, path, daemonID, authz, nil)
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get(HeaderError), string(b)
}

// Each claim, missing or wrong, refuses the request before it reaches the
// machine; the answer names why and never repeats the grant.
func TestAGrantWithAMissingOrWrongClaimIsRefused(t *testing.T) {
	g := newGateway(t, Config{}, nil)
	var reached atomic.Int32
	g.attach(t, "m-1", reachCounter(&reached))

	now := time.Now()
	for name, tc := range map[string]struct {
		change func(jwt.MapClaims)
		reason string
	}{
		"no iss":               {func(c jwt.MapClaims) { delete(c, "iss") }, GrantBadClaims},
		"another iss":          {func(c jwt.MapClaims) { c["iss"] = "someone-else" }, GrantWrongIssuer},
		"no aud":               {func(c jwt.MapClaims) { delete(c, "aud") }, GrantBadClaims},
		"another aud":          {func(c jwt.MapClaims) { c["aud"] = "another-audience" }, GrantWrongAudience},
		"two audiences":        {func(c jwt.MapClaims) { c["aud"] = []string{previewtunneltest.Audience, "another"} }, GrantWrongAudience},
		"no machine_id":        {func(c jwt.MapClaims) { delete(c, ClaimMachineID) }, GrantBadClaims},
		"empty machine_id":     {func(c jwt.MapClaims) { c[ClaimMachineID] = "" }, GrantBadClaims},
		"no port":              {func(c jwt.MapClaims) { delete(c, ClaimPort) }, GrantBadClaims},
		"port as a string":     {func(c jwt.MapClaims) { c[ClaimPort] = "5173" }, GrantBadClaims},
		"port with a fraction": {func(c jwt.MapClaims) { c[ClaimPort] = 5173.5 }, GrantBadClaims},
		"port zero":            {func(c jwt.MapClaims) { c[ClaimPort] = 0 }, GrantBadClaims},
		"port past 65535":      {func(c jwt.MapClaims) { c[ClaimPort] = 70000 }, GrantBadClaims},
		"no iat":               {func(c jwt.MapClaims) { delete(c, "iat") }, GrantBadClaims},
		"no exp":               {func(c jwt.MapClaims) { delete(c, "exp") }, GrantBadClaims},
		"another machine":      {func(c jwt.MapClaims) { c[ClaimMachineID] = "m-2" }, GrantOtherMachine},
		"another port":         {func(c jwt.MapClaims) { c[ClaimPort] = 5174 }, GrantOtherPort},
		"expired": {func(c jwt.MapClaims) {
			c["iat"], c["exp"] = now.Add(-2*time.Minute).Unix(), now.Add(-time.Minute).Unix()
		}, GrantExpired},
		"issued in the future":  {func(c jwt.MapClaims) { c["iat"], c["exp"] = now.Add(time.Minute).Unix(), now.Add(2*time.Minute).Unix() }, GrantNotYetValid},
		"lives too long":        {func(c jwt.MapClaims) { c["exp"] = now.Add(GrantMaxLifetime + time.Second).Unix() }, GrantTooLong},
		"expires before issued": {func(c jwt.MapClaims) { c["exp"] = now.Add(-time.Second).Unix(); c["iat"] = now.Unix() }, GrantTooLong},
		"another environment": {func(c jwt.MapClaims) {
			c["iss"], c["aud"] = "reliant-control-plane:prod", "reliant-preview-tunnel:prod"
		}, GrantWrongIssuer},
		"another environment aud": {func(c jwt.MapClaims) { c["aud"] = "reliant-preview-tunnel:prod" }, GrantWrongAudience},
		// Times are whole seconds: 120.8 s must not pass as 120.
		"lives 120.8 s": {func(c jwt.MapClaims) {
			c["iat"], c["exp"] = float64(now.Unix())+0.1, float64(now.Unix())+120.9
		}, GrantBadClaims},
		"iat with a fraction":  {func(c jwt.MapClaims) { c["iat"] = float64(now.Unix()) + 0.5 }, GrantBadClaims},
		"exp written as n.0":   {func(c jwt.MapClaims) { c["exp"] = json.Number(fmt.Sprintf("%d.0", now.Add(time.Minute).Unix())) }, GrantBadClaims},
		"exp with an exponent": {func(c jwt.MapClaims) { c["exp"] = json.Number(fmt.Sprintf("%de0", now.Add(time.Minute).Unix())) }, GrantBadClaims},
		"nbf with a fraction":  {func(c jwt.MapClaims) { c["nbf"] = float64(now.Unix()) - 0.5 }, GrantBadClaims},
		"nbf as null":          {func(c jwt.MapClaims) { c["nbf"] = nil }, GrantBadClaims},
	} {
		claims := previewtunneltest.Claims("m-1", 5173, now)
		tc.change(claims)
		grant := g.key.Sign(t, claims)
		status, tunnelErr, body := g.send(t, "/5173/", "m-1", "Bearer "+grant)
		want := http.StatusUnauthorized
		if tc.reason == GrantOtherMachine || tc.reason == GrantOtherPort {
			want = http.StatusForbidden
		}
		require.Equal(t, want, status, name)
		require.Equal(t, ErrorGrant, tunnelErr, name)
		require.Contains(t, body, tc.reason, name)
		require.NotContains(t, body, grant, name)
	}
	require.Zero(t, reached.Load(), "a refused request never reaches the machine")

	// The edges themselves pass: two minutes exactly, and clocks a few
	// seconds apart.
	for name, change := range map[string]func(jwt.MapClaims){
		"two minutes":        func(c jwt.MapClaims) { c["exp"] = now.Add(GrantMaxLifetime).Unix() },
		"iat a little ahead": func(c jwt.MapClaims) { c["iat"], c["exp"] = now.Add(3*time.Second).Unix(), now.Add(time.Minute).Unix() },
		"exp just past, in leeway": func(c jwt.MapClaims) {
			c["iat"], c["exp"] = now.Add(-time.Minute).Unix(), now.Add(-2*time.Second).Unix()
		},
		"nbf in whole seconds": func(c jwt.MapClaims) { c["nbf"] = now.Unix() },
	} {
		claims := previewtunneltest.Claims("m-1", 5173, now)
		change(claims)
		status, _, body := g.send(t, "/5173/", "m-1", "Bearer "+g.key.Sign(t, claims))
		require.Equal(t, http.StatusOK, status, "%s: %s", name, body)
	}
}

// Only ES256 under a configured kid verifies: "none", an HMAC keyed with the
// public key, another curve, RSA, an unknown or absent kid and a key the
// listener does not hold are all refused.
func TestOnlyAnES256GrantUnderAKnownKeyIsAccepted(t *testing.T) {
	g := newGateway(t, Config{}, nil)
	var reached atomic.Int32
	g.attach(t, "m-1", reachCounter(&reached))
	claims := previewtunneltest.Claims("m-1", 5173, time.Now())

	sign := func(method jwt.SigningMethod, kid string, key any) string {
		tok := jwt.NewWithClaims(method, claims)
		if kid != "" {
			tok.Header["kid"] = kid
		}
		s, err := tok.SignedString(key)
		require.NoError(t, err)
		return s
	}
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	pub, err := g.key.Private.PublicKey.Bytes()
	require.NoError(t, err)
	stranger := previewtunneltest.NewKey(t, "key-1") // the same kid, another key

	for name, tc := range map[string]struct {
		grant  string
		reason string
	}{
		"none":                      {sign(jwt.SigningMethodNone, "key-1", jwt.UnsafeAllowNoneSignatureType), GrantAlgorithmRefused},
		"HS256 with the public key": {sign(jwt.SigningMethodHS256, "key-1", pub), GrantAlgorithmRefused},
		"ES384":                     {sign(jwt.SigningMethodES384, "key-1", p384), GrantAlgorithmRefused},
		"RS256":                     {sign(jwt.SigningMethodRS256, "key-1", rsaKey), GrantAlgorithmRefused},
		"unknown kid":               {sign(jwt.SigningMethodES256, "key-9", g.key.Private), GrantUnknownKey},
		"no kid":                    {sign(jwt.SigningMethodES256, "", g.key.Private), GrantUnknownKey},
		"another key, same kid":     {stranger.Sign(t, claims), GrantBadSignature},
		"not a JWT":                 {"not-a-grant", GrantMalformed},
		"a critical extension":      {critical(t, g.key, claims), GrantMalformed},
		"padded base64":             {padded(g.key.Sign(t, claims)), GrantMalformed},
	} {
		status, tunnelErr, body := g.send(t, "/5173/", "m-1", "Bearer "+tc.grant)
		require.Equal(t, http.StatusUnauthorized, status, name)
		require.Equal(t, ErrorGrant, tunnelErr, name)
		require.Contains(t, body, tc.reason, name)
	}
	for name, authz := range map[string]string{
		"missing":      "",
		"not bearer":   strings.TrimPrefix(g.key.Grant(t, "m-1", 5173), "Bearer "),
		"lower bearer": "bearer " + strings.TrimPrefix(g.key.Grant(t, "m-1", 5173), "Bearer "),
	} {
		status, _, body := g.send(t, "/5173/", "m-1", authz)
		require.Equal(t, http.StatusUnauthorized, status, name)
		require.Contains(t, body, GrantMissing, name)
	}
	require.Zero(t, reached.Load())
	require.EqualValues(t, 13, g.sum(t, RefusalsMetric, attribute.String("reason", "unauthorized")))
}

// critical is a grant otherwise valid whose header names a critical
// extension.
func critical(t *testing.T, key *previewtunneltest.Key, claims jwt.Claims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	tok.Header["kid"] = key.ID
	tok.Header["crit"] = []string{"exp"}
	s, err := tok.SignedString(key.Private)
	require.NoError(t, err)
	return s
}

// padded re-encodes a grant's signature with base64 padding.
func padded(grant string) string {
	return grant + "="
}

// During a rotation the listener holds both keys, and a grant signed by
// either passes.
func TestBothKeysVerifyDuringARotation(t *testing.T) {
	current, next := previewtunneltest.NewKey(t, "2026-12"), previewtunneltest.NewKey(t, "2027-01")
	g := newGateway(t, Config{Grants: grantConfig(current, next)}, nil)
	g.attach(t, "m-1", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	for _, key := range []*previewtunneltest.Key{current, next} {
		status, _, body := g.send(t, "/5173/", "m-1", key.Grant(t, "m-1", 5173))
		require.Equal(t, http.StatusOK, status, "%s: %s", key.ID, body)
	}
	retired := previewtunneltest.NewKey(t, "2026-11")
	status, _, body := g.send(t, "/5173/", "m-1", retired.Grant(t, "m-1", 5173))
	require.Equal(t, http.StatusUnauthorized, status)
	require.Contains(t, body, GrantUnknownKey)
}

// Without keys, or with keys it cannot use, the listener refuses everything,
// a well-formed grant included.
func TestWithoutUsableKeysEveryRequestIsRefused(t *testing.T) {
	key := previewtunneltest.NewKey(t, "key-1")
	priv := previewtunneltest.KeySet(key)
	priv = strings.Replace(priv, `"crv"`, fmt.Sprintf(`"d":%q,"crv"`, "c2VjcmV0"), 1)
	for name, cfg := range map[string]GrantConfig{
		"no keys":          {},
		"no issuer":        {Keys: previewtunneltest.KeySet(key), Audience: previewtunneltest.Audience},
		"no audience":      {Keys: previewtunneltest.KeySet(key), Issuer: previewtunneltest.Issuer},
		"not a key set":    {Keys: "{", Issuer: previewtunneltest.Issuer, Audience: previewtunneltest.Audience},
		"a private key":    {Keys: priv, Issuer: previewtunneltest.Issuer, Audience: previewtunneltest.Audience},
		"a duplicated kid": {Keys: `{"keys":[` + jwkJSON(key) + `,` + jwkJSON(key) + `]}`, Issuer: previewtunneltest.Issuer, Audience: previewtunneltest.Audience},
	} {
		r, err := NewRegistry(Config{Grants: cfg}, nil)
		require.NoError(t, err, "a preview key problem never stops the gateway")
		srv := httptest.NewServer(r)
		req, err := http.NewRequest(http.MethodGet, srv.URL+"/5173/", nil)
		require.NoError(t, err)
		req.Header.Set(HeaderDaemon, "m-1")
		req.Header.Set(HeaderAuthorization, key.Grant(t, "m-1", 5173))
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		srv.Close()
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode, name)
		require.Contains(t, string(b), GrantNoKeys, name)
	}
}

func jwkJSON(k *previewtunneltest.Key) string {
	set := previewtunneltest.KeySet(k)
	return strings.TrimSuffix(strings.TrimPrefix(set, `{"keys":[`), `]}`)
}

// A request whose port or machine is ambiguous is refused before its grant is
// looked at: the port the grant names must be the one the machine reads.
func TestAmbiguousPathsAndHeadersAreRefused(t *testing.T) {
	g := newGateway(t, Config{}, nil)
	var reached atomic.Int32
	g.attach(t, "m-1", reachCounter(&reached))
	grant := g.key.Grant(t, "m-1", 5173)

	for _, target := range []string{
		"/05173/", "/+5173/", "/-5173/", "/5173.0/", "/%35173/", "/051730/", "/70000/", "/0/",
		"//5173/", "/5173%2f../", "/5173/a%2Fb", "/5173/a%5cb", "/5173/../5174/", "/5173/./x",
		"/5173/%2e%2e/5174/", "/5173/.%2E/x", "/x/5173/", "/", "/5173a/",
		"http://gateway/5173/", "*",
	} {
		status := rawRequest(t, g.url, "GET "+target+" HTTP/1.1\r\nHost: gateway\r\n"+
			HeaderDaemon+": m-1\r\n"+HeaderAuthorization+": "+grant+"\r\nConnection: close\r\n\r\n")
		require.Equal(t, http.StatusBadRequest, status, target)
	}
	for name, headers := range map[string]string{
		"two grants":   HeaderAuthorization + ": " + grant + "\r\n" + HeaderAuthorization + ": " + grant + "\r\n" + HeaderDaemon + ": m-1\r\n",
		"two machines": HeaderAuthorization + ": " + grant + "\r\n" + HeaderDaemon + ": m-1\r\n" + HeaderDaemon + ": m-2\r\n",
		"no machine":   HeaderAuthorization + ": " + grant + "\r\n",
	} {
		status := rawRequest(t, g.url, "GET /5173/ HTTP/1.1\r\nHost: gateway\r\n"+headers+"Connection: close\r\n\r\n")
		require.Equal(t, http.StatusBadRequest, status, name)
	}
	require.Zero(t, reached.Load())

	// The same request, unambiguous, goes through: the refusals above are
	// the form, not the grant.
	status := rawRequest(t, g.url, "GET /5173/x/y?z=1 HTTP/1.1\r\nHost: gateway\r\n"+
		HeaderDaemon+": m-1\r\n"+HeaderAuthorization+": "+grant+"\r\nConnection: close\r\n\r\n")
	require.Equal(t, http.StatusOK, status)
}

// rawRequest writes request to the server at url as bytes, so the request
// line reaches it exactly as written, and returns the status.
func rawRequest(t *testing.T, url, request string) int {
	t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(url, "http://"))
	require.NoError(t, err)
	defer conn.Close()
	_, err = conn.Write([]byte(request))
	require.NoError(t, err)
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	_ = resp.Body.Close()
	return resp.StatusCode
}

// What reaches the machine carries no tunnel header, and its path starts
// with the port the grant named.
func TestTheMachineSeesTheGrantedPortAndNoTunnelHeaders(t *testing.T) {
	g := newGateway(t, Config{}, nil)
	seen := make(chan *http.Request, 1)
	g.attach(t, "m-1", http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen <- r }))

	status := rawRequest(t, g.url, "GET /5173/a%41/b?c=d HTTP/1.1\r\nHost: gateway\r\n"+
		HeaderDaemon+": m-1\r\n"+HeaderAuthorization+": "+g.key.Grant(t, "m-1", 5173)+"\r\nConnection: close\r\n\r\n")
	require.Equal(t, http.StatusOK, status)
	r := testkit.Receive(t, "the forwarded request", (<-chan *http.Request)(seen))
	seg, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	require.Equal(t, "5173", seg)
	require.Equal(t, "/5173/a%41/b", r.URL.EscapedPath())
	require.Empty(t, r.Header.Values(HeaderAuthorization))
	require.Empty(t, r.Header.Values(HeaderDaemon))
}

// wsMachine is a machine whose server upgrades every request to a WebSocket
// and greets it.
func wsMachine() http.Handler {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.WriteMessage(websocket.TextMessage, []byte("hello"))
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	})
}

func (g *gateway) dialWebSocket(t *testing.T, daemonID string, port int) *websocket.Conn {
	t.Helper()
	header := http.Header{}
	header.Set(HeaderDaemon, daemonID)
	header.Set(HeaderAuthorization, g.key.Grant(t, daemonID, port))
	ws, resp, err := websocket.DefaultDialer.Dial(fmt.Sprintf("ws://%s/%d/hmr", strings.TrimPrefix(g.url, "http://"), port), header)
	require.NoError(t, err)
	_ = resp.Body.Close()
	t.Cleanup(func() { _ = ws.Close() })
	_, msg, err := ws.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, "hello", string(msg))
	return ws
}

// An open WebSocket was checked when it opened; it ends at the listener's
// maximum connection age.
func TestAWebSocketEndsAtTheMaximumAge(t *testing.T) {
	const maxAge = 300 * time.Millisecond
	g := newGateway(t, Config{MaxConnectionAge: maxAge}, nil)
	g.attach(t, "m-1", wsMachine())

	opened := time.Now()
	ws := g.dialWebSocket(t, "m-1", 5173)
	require.NoError(t, ws.SetReadDeadline(time.Now().Add(10*time.Second)))
	_, _, err := ws.ReadMessage()
	require.Error(t, err, "the WebSocket outlived the maximum age")
	var netErr net.Error
	require.False(t, errors.As(err, &netErr) && netErr.Timeout(), "the WebSocket was ended, not left to time out")
	require.GreaterOrEqual(t, time.Since(opened), maxAge)
}

// An open WebSocket ends with its machine's tunnel.
func TestAWebSocketEndsWithItsTunnel(t *testing.T) {
	g := newGateway(t, Config{}, nil)
	m := g.attach(t, "m-1", wsMachine())
	ws := g.dialWebSocket(t, "m-1", 5173)

	m.tunnel.Close(nil)
	require.NoError(t, ws.SetReadDeadline(time.Now().Add(10*time.Second)))
	_, _, err := ws.ReadMessage()
	require.Error(t, err)
	var netErr net.Error
	require.False(t, errors.As(err, &netErr) && netErr.Timeout(), "the WebSocket outlived its tunnel")
}

// ParseGrantKeys reads what the configuration documents, and refuses the
// rest.
func TestParseGrantKeys(t *testing.T) {
	a, b := previewtunneltest.NewKey(t, "a"), previewtunneltest.NewKey(t, "b")
	keys, err := ParseGrantKeys(previewtunneltest.KeySet(a, b))
	require.NoError(t, err)
	require.Len(t, keys, 2)
	require.True(t, keys["a"].Equal(&a.Private.PublicKey))
	_, err = ParseGrantKeys(previewtunneltest.KeySet(a) + "\n")
	require.NoError(t, err, "whitespace after the set is fine")

	for name, set := range map[string]string{
		"empty set":     `{"keys":[]}`,
		"no kid":        strings.Replace(previewtunneltest.KeySet(a), `"kid":"a",`, "", 1),
		"RSA":           strings.Replace(previewtunneltest.KeySet(a), `"kty":"EC"`, `"kty":"RSA"`, 1),
		"P-384":         strings.Replace(previewtunneltest.KeySet(a), `"P-256"`, `"P-384"`, 1),
		"another alg":   strings.Replace(previewtunneltest.KeySet(a), `"ES256"`, `"ES384"`, 1),
		"not signing":   strings.Replace(previewtunneltest.KeySet(a), `"use":"sig"`, `"use":"enc"`, 1),
		"off curve":     strings.Replace(previewtunneltest.KeySet(a), a.JWK()["y"], a.JWK()["x"], 1),
		"a second set":  previewtunneltest.KeySet(a) + previewtunneltest.KeySet(b),
		"trailing text": previewtunneltest.KeySet(a) + " x",
		"a stray brace": previewtunneltest.KeySet(a) + "}",
	} {
		_, err := ParseGrantKeys(set)
		require.Error(t, err, name)
	}
}

// The vectors in testdata are grants another signer made by the contract
// (grant.go), with a key whose private half is not here: each verifies, or is
// refused, exactly as recorded.
func TestGrantVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/grant_vectors.json")
	require.NoError(t, err)
	var file struct {
		JWKS     json.RawMessage `json:"jwks"`
		Issuer   string          `json:"issuer"`
		Audience string          `json:"audience"`
		Now      int64           `json:"now"`
		Vectors  []struct {
			Name    string `json:"name"`
			Grant   string `json:"grant"`
			Machine string `json:"machine"`
			Path    string `json:"path"`
			Status  int    `json:"status"`
			Reason  string `json:"reason"`
		} `json:"vectors"`
	}
	require.NoError(t, json.Unmarshal(raw, &file))
	require.NotEmpty(t, file.Vectors)
	now := time.Unix(file.Now, 0)
	g := newGateway(t, Config{Grants: GrantConfig{
		Keys: string(file.JWKS), Issuer: file.Issuer, Audience: file.Audience,
		Now: func() time.Time { return now },
	}}, nil)
	g.attach(t, "m-test-1", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	for _, v := range file.Vectors {
		status, _, body := g.send(t, v.Path, v.Machine, "Bearer "+v.Grant)
		require.Equal(t, v.Status, status, "%s: %s", v.Name, body)
		if v.Reason != "" {
			require.Contains(t, body, v.Reason, v.Name)
		}
	}
}
