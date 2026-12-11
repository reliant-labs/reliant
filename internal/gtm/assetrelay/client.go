// Copyright (c) 2026 Reliant Labs

package assetrelay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/observe"

	"github.com/reliant-labs/reliant/internal/gtm"
)

// clientTimeout bounds one relayed call, a write of up to
// gtm.MaxCopiedAssetBytes included.
const clientTimeout = 2 * time.Minute

type client struct {
	base string
	sign func() (string, error)
	http *http.Client
}

// New validates d and builds the relay client. The URL must be an http or
// https base URL with no path, query or credentials, and there must be a
// signer: a worker told to relay never falls back to anything else.
func New(d Deps) (Service, error) {
	if d.Sign == nil {
		return nil, errors.New("assetrelay: no internal-service signer (INTERNAL_SERVICE_SECRET)")
	}
	raw := d.Worker.GetGtmAssetsApiUrl()
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("assetrelay: %q is not an API server base URL (scheme://host[:port])", raw)
	}
	h := *observe.NewHTTPClient(observe.HTTPClientOptions{Timeout: clientTimeout})
	if d.HTTPClient != nil {
		h = *d.HTTPClient
	}
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client{base: u.Scheme + "://" + u.Host, sign: d.Sign, http: &h}, nil
}

// orgOf is the org an asset key belongs to (gtm/<org>/...).
func orgOf(key string) string {
	rest, _ := strings.CutPrefix(key, "gtm/")
	org, _, _ := strings.Cut(rest, "/")
	return org
}

func (c *client) Put(ctx context.Context, key string, r io.Reader, opts gtm.PutOptions) error {
	q := url.Values{
		"org_id":       {orgOf(key)},
		"key":          {key},
		"content_type": {opts.ContentType},
		"size":         {strconv.FormatInt(opts.Size, 10)},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+PutPath+"?"+q.Encode(), r)
	if err != nil {
		return fmt.Errorf("assetrelay: put %q: %w", key, err)
	}
	req.ContentLength = opts.Size
	req.Header.Set("Content-Type", "application/octet-stream")
	return c.do(req, "put", key)
}

func (c *client) Delete(ctx context.Context, key string) error {
	body, err := json.Marshal(DeleteRequest{OrgID: orgOf(key), Key: key})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+DeletePath, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("assetrelay: delete %q: %w", key, err)
	}
	req.Header.Set("Content-Type", "application/json")
	return c.do(req, "delete", key)
}

func (c *client) do(req *http.Request, op, key string) error {
	token, err := c.sign()
	if err != nil {
		return fmt.Errorf("assetrelay: %s %q: signing the internal-service token: %w", op, key, err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("assetrelay: %s %q: %w", op, key, err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusNoContent || res.StatusCode == http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		return nil
	}
	msg, _ := io.ReadAll(io.LimitReader(res.Body, 512))
	if res.StatusCode == http.StatusServiceUnavailable {
		return fmt.Errorf("assetrelay: %s %q: %w (API server: %s)", op, key, gtm.ErrAssetsUnavailable, strings.TrimSpace(string(msg)))
	}
	return fmt.Errorf("assetrelay: %s %q: API server answered %s: %s", op, key, res.Status, strings.TrimSpace(string(msg)))
}
