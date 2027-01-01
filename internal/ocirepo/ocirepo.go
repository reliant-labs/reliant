// Package ocirepo is the registry client every in-process push of forge goes
// through: static sites, source maps, file copies, mirrored images, bundles,
// SBOMs, cut journals and models.
//
// It is oras's remote.Repository with one difference: a blob upload the
// registry lost is started again from the beginning.
//
// WHY ORAS'S OWN RETRY IS NOT ENOUGH. A blob is pushed in two requests: a POST
// opens an upload session, a PUT to the session's URL sends the bytes. oras
// retries in the HTTP transport (retry.Transport), which sees one request at a
// time, so a PUT answered 5xx is sent again to the SAME session URL. A
// registry that fails to commit an upload deletes the session, so every one of
// those retries is addressed to something that no longer exists, and a storage
// error that lasted a moment fails the push. Only a new POST can recover, and
// only the caller of the two requests can send it. That is [Repository.Push].
package ocirepo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/errcode"
	"oras.land/oras-go/v2/registry/remote/retry"
)

// MaxAttempts is how many times one push is tried, the first included.
const MaxAttempts = 4

// backoff is the pause before each new attempt: about 1s, 3s, 9s.
var backoff = retry.ExponentialBackoff(time.Second, 3, 0.1)

// Pause waits before attempt number next (2 for the first repeat), longer each
// time, and returns early with ctx's error when ctx ends.
func Pause(ctx context.Context, next int) error {
	timer := time.NewTimer(backoff(next-2, nil))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// HTTPClient is the transport under a [Repository]: oras's retrying default,
// except for two answers it returns at once. A 5xx to an upload's PUT means its
// session is gone, so [Repository.Push] opens another instead; a 507 to the
// POST that opens a session is the registry out of space or over quota.
func HTTPClient() *http.Client { return httpClient }

var httpClient = &http.Client{Transport: &retry.Transport{Policy: func() retry.Policy { return policy }}}

var policy retry.Policy = &retry.GenericPolicy{
	Retryable: func(resp *http.Response, err error) (bool, error) {
		if err == nil && resp.Request != nil {
			if resp.StatusCode >= 500 && isUploadPut(resp.Request.Method, resp.Request.URL) {
				return false, nil
			}
			if resp.StatusCode == http.StatusInsufficientStorage && resp.Request.Method == http.MethodPost {
				return false, nil
			}
		}
		return retry.DefaultPredicate(resp, err)
	},
	Backoff:  retry.DefaultBackoff,
	MinWait:  200 * time.Millisecond,
	MaxWait:  3 * time.Second,
	MaxRetry: 5,
}

// Repository is a remote.Repository whose blob pushes survive a lost upload
// session.
type Repository struct {
	*remote.Repository
}

// New is repo sending through [HTTPClient] with credential, its pushes
// restarting a lost upload.
func New(repo *remote.Repository, credential auth.CredentialFunc) *Repository {
	repo.Client = &auth.Client{Client: httpClient, Cache: auth.NewCache(), Credential: credential}
	return &Repository{Repository: repo}
}

// Fetch is the embedded Fetch with a body [Repository.Push] can read again, so
// a blob copied from one registry to another survives a lost upload too.
func (r *Repository) Fetch(ctx context.Context, target ocispec.Descriptor) (io.ReadCloser, error) {
	rc, err := r.Repository.Fetch(ctx, target)
	if err != nil {
		return nil, err
	}
	return &fetched{ReadCloser: rc, reopen: func() (io.Reader, error) { return r.Repository.Fetch(ctx, target) }}, nil
}

// fetched is a blob being read from a registry, and how to read it afresh.
type fetched struct {
	io.ReadCloser
	reopen func() (io.Reader, error)
}

// Push pushes content, opening a new upload session when the registry lost the
// last one ([sessionLost]), at most [MaxAttempts] in all. Content that cannot
// be read a second time ([replay]) is pushed once.
func (r *Repository) Push(ctx context.Context, expected ocispec.Descriptor, content io.Reader) error {
	first, again := replay(content, expected.Size)
	err := r.Repository.Push(ctx, expected, first)
	for attempt := 2; again != nil && sessionLost(err); attempt++ {
		if attempt > MaxAttempts {
			return fmt.Errorf("gave up after %d uploads: %w", MaxAttempts, err)
		}
		fmt.Fprintf(os.Stderr, "registry: the upload of %s to %s failed (%s); starting a new one (%d of %d)\n",
			expected.Digest, r.Reference.Repository, status(err), attempt, MaxAttempts)
		if perr := Pause(ctx, attempt); perr != nil {
			return errors.Join(err, perr)
		}
		body, oerr := again()
		if oerr != nil {
			return errors.Join(err, fmt.Errorf("read the content again: %w", oerr))
		}
		err = r.Repository.Push(ctx, expected, body)
		if c, ok := body.(io.Closer); ok {
			_ = c.Close()
		}
	}
	return err
}

// sessionLost reports whether err is an upload's PUT failing in a way a new
// session can recover from: a 5xx, or a 404 for the session itself.
//
// The POST that opens a session is not one of them. Its 5xx was already
// retried by the transport, and its 404 means the repository does not exist.
//
// Nor is a refusal, whatever status carries it: an answer naming an access or
// quota error code, or a 507 the registry itself explained. A 507 with no
// registry error is a proxy that ran out of buffer replaying the PUT, which
// says nothing about storage.
func sessionLost(err error) bool {
	var resp *errcode.ErrorResponse
	if !errors.As(err, &resp) || !isUploadPut(resp.Method, resp.URL) {
		return false
	}
	if slices.ContainsFunc(resp.Errors, func(e errcode.Error) bool {
		return e.Code == errcode.ErrorCodeDenied || e.Code == errcode.ErrorCodeUnauthorized || e.Code == "TOOMANYREQUESTS"
	}) {
		return false
	}
	if resp.StatusCode == http.StatusInsufficientStorage {
		return len(resp.Errors) == 0
	}
	return resp.StatusCode >= 500 || resp.StatusCode == http.StatusNotFound
}

// isUploadPut reports whether a request oras sent is the PUT that sends a
// blob's bytes. oras PUTs only blobs and manifests, and a manifest is told by
// its path: an upload's is whatever URL the registry chose.
func isUploadPut(method string, u *url.URL) bool {
	return method == http.MethodPut && u != nil && path.Base(path.Dir(u.Path)) != "manifests"
}

// status is err's HTTP status, without the URL: an upload's URL carries the
// session's signed state.
func status(err error) string {
	var resp *errcode.ErrorResponse
	if !errors.As(err, &resp) {
		return "no response"
	}
	return fmt.Sprintf("HTTP %d", resp.StatusCode)
}

// replay returns the reader to push first and a function giving the same
// content afresh, nil when content can be read only once.
//
// Every reader is INDEPENDENT of the others. Seeking one back instead would
// race: net/http may still be reading a request's body after the response
// arrived, which is what an early 5xx looks like. It also closes a body that
// is a Closer, so a file is never handed over itself.
func replay(content io.Reader, size int64) (first io.Reader, again func() (io.Reader, error)) {
	switch c := content.(type) {
	case *fetched:
		return c, c.reopen
	case *bytes.Reader:
		// Copied rather than sectioned: net/http knows how to resend a
		// *bytes.Reader, which the transport's own retries need.
		start := *c
		return c, func() (io.Reader, error) { r := start; return &r, nil }
	case *os.File:
		start, err := c.Seek(0, io.SeekCurrent)
		if err != nil {
			return c, nil // a pipe
		}
		section := func() (io.Reader, error) { return io.NewSectionReader(c, start, size), nil }
		first, _ = section()
		return first, section
	}
	return content, nil
}
