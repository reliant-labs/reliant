// Copyright (c) 2025 Reliant Labs
package ghaccess

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/accessrefresh"
	"github.com/reliant-labs/reliant/internal/netguard"
)

const (
	// DefaultAPIBaseURL is GitHub's REST API.
	DefaultAPIBaseURL = "https://api.github.com"

	// maxPages bounds one listing (100 per page): 5,000 installations or
	// repositories per installation. A listing longer than this is an
	// error, never a silently partial set.
	maxPages = 50
	perPage  = 100
	// maxBody bounds one response.
	maxBody = 8 << 20

	apiVersion = "2022-11-28"
	userAgent  = "reliant-trigger-access"
)

// Options configure a Refresher.
type Options struct {
	// APIBaseURL overrides GitHub's API (tests). Empty is DefaultAPIBaseURL.
	APIBaseURL string
	// HTTPClient performs the calls. nil is an SSRF-guarded client with a
	// 30s timeout.
	HTTPClient *http.Client
	Logger     *slog.Logger
}

// Refresher re-reads users' GitHub access. The schedule, leases, what a
// success or a failure does to the grants, and pruning are accessrefresh's
// (Refresh, RefreshDue, Run); this type reads GitHub for it.
type Refresher struct {
	*accessrefresh.Refresher

	tokens TokenSource
	base   string
	client *http.Client
	now    func() time.Time
}

// New builds a Refresher.
func New(grants accessrefresh.Grants, refreshes accessrefresh.Refreshes, tokens TokenSource, opts Options) *Refresher {
	base := strings.TrimSuffix(strings.TrimSpace(opts.APIBaseURL), "/")
	if base == "" {
		base = DefaultAPIBaseURL
	}
	client := opts.HTTPClient
	if client == nil {
		client = observe.NewHTTPClient(observe.HTTPClientOptions{Timeout: 30 * time.Second, Base: netguard.New().Transport()})
	}
	r := &Refresher{tokens: tokens, base: base, client: client, now: time.Now}
	r.Refresher = accessrefresh.New(accessrefresh.Config{
		IntegrationID: IntegrationID,
		Label:         "GitHub",
		Package:       "ghaccess",
		Source:        source{r},
		Grants:        grants,
		Refreshes:     refreshes,
		Logger:        opts.Logger,
		Now:           func() time.Time { return r.now() },
	})
	return r
}

// source is the Refresher as accessrefresh reads it.
type source struct{ r *Refresher }

var _ accessrefresh.Source = source{}

func (s source) Read(ctx context.Context, userID string) ([]core.IntegrationAccessGrant, string, error) {
	return s.r.read(ctx, userID)
}

func (source) IsPermanent(err error) bool { return IsPermanent(err) }

// ReadAccess lists what userID's own token can access now, and records nothing.
//
// Refresh is what stores an answer, and a stored grant does more than say what
// a person can see: it routes the repository's events to their triggers and
// lets them enrol the repository. A page that only asks what its reader may
// see must cause neither, so it reads here and keeps the answer itself.
func (r *Refresher) ReadAccess(ctx context.Context, userID string) ([]core.IntegrationAccessGrant, error) {
	grants, _, err := r.read(ctx, userID)
	return grants, err
}

// read lists what userID's token can see.
func (r *Refresher) read(ctx context.Context, userID string) ([]core.IntegrationAccessGrant, string, error) {
	token, err := r.tokens.Token(ctx, userID)
	if err != nil {
		return nil, "", err
	}
	if token == "" {
		return nil, "", fmt.Errorf("%w: empty token", ErrNotConnected)
	}
	var me struct {
		ID int64 `json:"id"`
	}
	if _, err := r.get(ctx, token, r.base+"/user", &me); err != nil {
		return nil, "", err
	}
	if me.ID == 0 {
		return nil, "", errors.New("ghaccess: GitHub returned no user id")
	}

	var installations []int64
	err = r.paginate(ctx, token, r.base+"/user/installations", func(body []byte) (int, error) {
		var page struct {
			Installations []struct {
				ID int64 `json:"id"`
			} `json:"installations"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return 0, err
		}
		for _, in := range page.Installations {
			if in.ID != 0 {
				installations = append(installations, in.ID)
			}
		}
		return len(page.Installations), nil
	})
	if err != nil {
		return nil, "", err
	}

	var grants []core.IntegrationAccessGrant
	for _, id := range installations {
		account := strconv.FormatInt(id, 10)
		err := r.paginate(ctx, token, r.base+"/user/installations/"+account+"/repositories", func(body []byte) (int, error) {
			var page struct {
				Repositories []struct {
					ID       int64  `json:"id"`
					FullName string `json:"full_name"`
				} `json:"repositories"`
			}
			if err := json.Unmarshal(body, &page); err != nil {
				return 0, err
			}
			for _, repo := range page.Repositories {
				if repo.ID != 0 {
					grants = append(grants, core.IntegrationAccessGrant{
						AccountKey: account, ResourceKey: strconv.FormatInt(repo.ID, 10), ResourceLabel: repo.FullName,
					})
				}
			}
			return len(page.Repositories), nil
		})
		var se *statusError
		if errors.As(err, &se) && (se.status == http.StatusNotFound || se.status == http.StatusForbidden) {
			// The installation went away (or the user's access to it) between
			// the two listings: it contributes nothing.
			continue
		}
		if err != nil {
			return nil, "", err
		}
	}
	return grants, strconv.FormatInt(me.ID, 10), nil
}

// paginate GETs first and every rel="next" page, handing each body to page,
// which returns how many items it held.
func (r *Refresher) paginate(ctx context.Context, token, first string, page func([]byte) (int, error)) error {
	next := withPerPage(first)
	for i := 0; next != ""; i++ {
		if i == maxPages {
			return fmt.Errorf("ghaccess: %s has more than %d pages", pathOf(first), maxPages)
		}
		var raw json.RawMessage
		h, err := r.get(ctx, token, next, &raw)
		if err != nil {
			return err
		}
		if _, err := page(raw); err != nil {
			return fmt.Errorf("ghaccess: %s: %w", pathOf(first), err)
		}
		next, err = r.nextPage(h.Get("Link"))
		if err != nil {
			return err
		}
	}
	return nil
}

var linkNext = regexp.MustCompile(`<([^>]+)>\s*;\s*rel="next"`)

// nextPage is the rel="next" URL of a Link header, which must stay on the API
// host: following a link elsewhere would send the user's token there.
func (r *Refresher) nextPage(link string) (string, error) {
	m := linkNext.FindStringSubmatch(link)
	if m == nil {
		return "", nil
	}
	next, err := url.Parse(m[1])
	if err != nil {
		return "", fmt.Errorf("ghaccess: bad next link: %w", err)
	}
	base, _ := url.Parse(r.base)
	if !strings.EqualFold(next.Host, base.Host) || next.Scheme != base.Scheme {
		return "", fmt.Errorf("ghaccess: next link leaves %s", base.Host)
	}
	return next.String(), nil
}

type statusError struct {
	path   string
	status int
}

func (e *statusError) Error() string {
	return fmt.Sprintf("ghaccess: GitHub answered %s with %d", e.path, e.status)
}

// get performs one authenticated GET and decodes the JSON body into out.
// Errors never carry the token.
func (r *Refresher) get(ctx context.Context, token, rawURL string, out any) (http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("ghaccess: build request for %s: %w", pathOf(rawURL), err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := r.client.Do(req)
	if err != nil {
		// A transport error can quote the URL, never the header.
		return nil, fmt.Errorf("ghaccess: GET %s: %w", pathOf(rawURL), err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("ghaccess: read %s: %w", pathOf(rawURL), err)
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, fmt.Errorf("%w (%s)", ErrTokenRejected, pathOf(rawURL))
	case resp.StatusCode == http.StatusForbidden && pathOf(rawURL) == "/user/installations":
		// A token that is not an App user token (a PAT) cannot list them.
		return nil, fmt.Errorf("%w (%s answered 403)", ErrUnsupportedToken, pathOf(rawURL))
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return nil, &statusError{path: pathOf(rawURL), status: resp.StatusCode}
	}
	if len(body) > maxBody {
		return nil, fmt.Errorf("ghaccess: %s response exceeds %d bytes", pathOf(rawURL), maxBody)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return nil, fmt.Errorf("ghaccess: decode %s: %w", pathOf(rawURL), err)
	}
	return resp.Header, nil
}

func withPerPage(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	q.Set("per_page", strconv.Itoa(perPage))
	u.RawQuery = q.Encode()
	return u.String()
}

func pathOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "?"
	}
	return u.Path
}
