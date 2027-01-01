package imagesign

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/observe"
)

// The environment keyless signing reads its OIDC identity token from.
const (
	// EnvSigstoreIDToken is a token handed to forge directly: any CI's OIDC
	// token for the identity delivery_policy.signing trusts, minted with the
	// audience "sigstore".
	EnvSigstoreIDToken = "SIGSTORE_ID_TOKEN"
	// EnvActionsTokenURL and EnvActionsToken are what GitHub Actions sets in
	// a job with `permissions: id-token: write`: forge asks that endpoint
	// for a token with the audience "sigstore".
	EnvActionsTokenURL = "ACTIONS_ID_TOKEN_REQUEST_URL"
	EnvActionsToken    = "ACTIONS_ID_TOKEN_REQUEST_TOKEN"
)

// sigstoreAudience is the audience Fulcio requires of an identity token.
const sigstoreAudience = "sigstore"

// TokenSource asks a CI's token endpoint (requestURL, authorized by
// requestToken) for an OIDC token with audience.
type TokenSource func(ctx context.Context, requestURL, requestToken, audience string) (string, error)

// identityToken is the OIDC token keyless signing presents to Fulcio:
// SIGSTORE_ID_TOKEN when it is set, else GitHub Actions' when the job may
// mint one, else ErrNoIdentityToken. forge never falls back to cosign's
// interactive browser flow: a cut runs unattended.
func (c Cosign) identityToken(ctx context.Context) (string, error) {
	getenv := c.Getenv
	if getenv == nil {
		// A library reads no ambient environment: the caller says where
		// the token comes from (forge's cut passes os.Getenv).
		getenv = func(string) string { return "" }
	}
	if t := strings.TrimSpace(getenv(EnvSigstoreIDToken)); t != "" {
		return t, nil
	}
	reqURL, reqToken := strings.TrimSpace(getenv(EnvActionsTokenURL)), strings.TrimSpace(getenv(EnvActionsToken))
	if reqURL == "" || reqToken == "" {
		return "", ErrNoIdentityToken
	}
	fetch := c.Token
	if fetch == nil {
		fetch = actionsToken
	}
	t, err := fetch(ctx, reqURL, reqToken, sigstoreAudience)
	if err != nil {
		return "", fmt.Errorf("ask GitHub Actions for an OIDC token (%s): %w", EnvActionsTokenURL, err)
	}
	if strings.TrimSpace(t) == "" {
		return "", fmt.Errorf("GitHub Actions answered an empty OIDC token: %w", ErrNoIdentityToken)
	}
	return t, nil
}

// actionsToken is GitHub Actions' token request: GET the request URL with
// the audience added, the request token as a bearer credential, answered
// {"value": "<jwt>"}.
func actionsToken(ctx context.Context, requestURL, requestToken, audience string) (string, error) {
	u, err := url.Parse(requestURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("audience", audience)
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "bearer "+requestToken)
	req.Header.Set("Accept", "application/json")
	resp, err := observe.NewHTTPClient(observe.HTTPClientOptions{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var answer struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(body, &answer); err != nil {
		return "", fmt.Errorf("read the token response: %w", err)
	}
	return answer.Value, nil
}
