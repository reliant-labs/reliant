package secretexec

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/stepsecrets"
)

const (
	// ResolvePath is the control plane's private route that redeems a ticket
	// and returns each approved secret sealed to the exec's key.
	ResolvePath = "/internal/secrets/resolve-exec"

	maxResolveResponse = 4 << 20
	maxRefusalBytes    = 1024
	resolveTimeout     = 45 * time.Second
)

// Client is the Resolver. It is deliberately not instrumented: neither the
// request nor the response reaches a span, a log or a metric label.
type Client struct {
	store      Store
	resolveURL string
	sign       func() (string, error)
	http       *http.Client
}

var _ Resolver = (*Client)(nil)

// New builds the client. Verified HTTPS is required outside loopback
// development; a missing store or signer fails closed.
func New(d Deps) (Resolver, error) {
	baseURL, caFile := d.Worker.GetHostedActionsUrl(), d.Worker.GetHostedActionsCaFile()
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("secret exec controller URL is invalid")
	}
	ip := net.ParseIP(u.Hostname())
	loopback := u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
	if u.Scheme != "https" && (u.Scheme != "http" || !loopback || caFile != "") {
		return nil, errors.New("secret exec controller requires HTTPS")
	}
	if d.Store == nil || d.Sign == nil {
		return nil, errors.New("secret exec store and signer are required")
	}
	transport, err := controllerTransport(caFile)
	if err != nil {
		return nil, err
	}
	h := http.Client{Timeout: resolveTimeout, Transport: transport}
	if d.HTTPClient != nil {
		h = *d.HTTPClient
		if h.Timeout <= 0 {
			h.Timeout = resolveTimeout
		}
		if caFile != "" {
			h.Transport = transport
		}
	}
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{store: d.Store, resolveURL: strings.TrimRight(baseURL, "/") + ResolvePath, sign: d.Sign, http: &h}, nil
}

// Resolve implements Resolver.
func (c *Client) Resolve(ctx context.Context, in TicketInput) (Resolution, error) {
	if err := ctx.Err(); err != nil {
		return Resolution{}, errors.New("secret resolution was cancelled")
	}
	req, err := validateTicketInput(in)
	if err != nil {
		return Resolution{}, err
	}
	// Sign before minting, so a local configuration failure cannot spend the approval.
	token, err := c.sign()
	if err != nil || token == "" {
		return Resolution{}, errors.New("secret resolution authentication is unavailable")
	}
	ticket, err := mint(ctx, c.store, req)
	if err != nil {
		return Resolution{}, err
	}
	payload, err := json.Marshal(struct {
		TicketID           string            `json:"ticket_id"`
		Refs               []stepsecrets.Ref `json:"refs"`
		ArgvSHA256         string            `json:"argv_sha256"`
		RecipientPublicKey string            `json:"recipient_public_key"`
	}{ticket, req.refs, in.ArgvSHA256, in.RecipientPublicKey})
	if err != nil {
		return Resolution{}, refused("a secret reference is malformed")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.resolveURL, bytes.NewReader(payload))
	if err != nil {
		return Resolution{}, errors.New("secret resolution request could not be created")
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	// No replay body: the ticket is spent by the first send, and one approval is one run.
	request.GetBody = nil
	response, err := c.http.Do(request)
	if err != nil {
		return Resolution{}, errors.New("secret resolution unavailable; approve again")
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden:
		if line, ok := readRefusal(response.Body); ok {
			return Resolution{}, refused(line)
		}
		return Resolution{}, refused("secret ticket was not accepted; approve again")
	case http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusGatewayTimeout:
		return Resolution{}, errors.New("secret resolution unavailable; approve again")
	default:
		return Resolution{}, errors.New("secret resolution failed; approve again")
	}
	return parseResolution(response.Body, req.refs)
}

// parseResolution accepts exactly one sealed entry per requested ref, and
// nothing else.
func parseResolution(body io.Reader, refs []stepsecrets.Ref) (Resolution, error) {
	invalid := errors.New("secret resolution response is invalid; approve again")
	raw, err := io.ReadAll(io.LimitReader(body, maxResolveResponse+1))
	if err != nil || len(raw) > maxResolveResponse {
		return Resolution{}, invalid
	}
	var out struct {
		ExecID string `json:"exec_id"`
		Values []struct {
			Environment   string `json:"environment"`
			Name          string `json:"name"`
			EnvironmentID string `json:"environment_id"`
			Version       int64  `json:"version"`
			Protected     bool   `json:"protected"`
			Sealed        string `json:"sealed"`
		} `json:"values"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil || dec.Decode(new(any)) != io.EOF {
		return Resolution{}, invalid
	}
	if out.ExecID == "" || len(out.ExecID) > 256 || !printable(out.ExecID) || len(out.Values) != len(refs) {
		return Resolution{}, invalid
	}
	byRef := make(map[stepsecrets.Ref]ResolvedVar, len(out.Values))
	for _, v := range out.Values {
		ref := stepsecrets.Ref{Environment: v.Environment, Name: v.Name}
		if _, dup := byRef[ref]; dup || v.Version < 0 || len(v.EnvironmentID) > 256 || !printable(v.EnvironmentID) {
			return Resolution{}, invalid
		}
		if sealed, err := base64.StdEncoding.DecodeString(v.Sealed); err != nil || len(sealed) == 0 {
			return Resolution{}, invalid
		}
		byRef[ref] = ResolvedVar{
			Ref:           SecretRef{Environment: v.Environment, Name: v.Name},
			EnvironmentID: v.EnvironmentID, Version: v.Version, Protected: v.Protected, Sealed: v.Sealed,
		}
	}
	res := Resolution{ExecID: out.ExecID, Values: make([]ResolvedVar, 0, len(refs))}
	for _, want := range refs {
		v, ok := byRef[want]
		if !ok {
			return Resolution{}, invalid
		}
		res.Values = append(res.Values, v)
	}
	return res, nil
}

// readRefusal reads a bounded, single printable line.
func readRefusal(body io.Reader) (string, bool) {
	raw, err := io.ReadAll(io.LimitReader(body, maxRefusalBytes+1))
	if err != nil || len(raw) > maxRefusalBytes {
		return "", false
	}
	text := strings.TrimSpace(string(raw))
	if text == "" || !printable(text) {
		return "", false
	}
	return text, true
}

func printable(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// controllerTransport is internal/hosteduse's private-controller transport:
// built from scratch so no process-wide setting reaches it, never proxied,
// TLS 1.2+, and with a caFile trusting only that bundle (re-read on each new
// handshake). It never disables verification.
func controllerTransport(caFile string) (*http.Transport, error) {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	if caFile == "" {
		return tr, nil
	}
	if _, err := controllerRoots(caFile); err != nil {
		return nil, err
	}
	tr.DialTLSContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		roots, err := controllerRoots(caFile)
		if err != nil {
			return nil, err
		}
		tlsDialer := tls.Dialer{NetDialer: dialer, Config: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
		return tlsDialer.DialContext(ctx, network, addr)
	}
	return tr, nil
}

func controllerRoots(file string) (*x509.CertPool, error) {
	pem, err := os.ReadFile(file)
	if err != nil {
		return nil, errors.New("secret exec controller CA bundle cannot be read")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return nil, errors.New("secret exec controller CA bundle contains no certificates")
	}
	return roots, nil
}
