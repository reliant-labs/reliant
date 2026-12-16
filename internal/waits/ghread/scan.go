// Copyright (c) 2025 Reliant Labs

package ghread

import (
	"context"
	"sync"
)

// WithScan returns ctx carrying a cache that coalesces the reads made under
// it, for one scan of the due waits:
//
//   - the same URL read as the same owner is one call, however many waits
//     ask, and concurrent askers wait for the first rather than racing it;
//   - each owner's token is asked for once;
//   - an error is the answer for the rest of the scan (a 404 or a rate limit
//     does not get better by asking again a moment later), except the
//     cancellation of the caller that made the call.
//
// A cached answer is matched to each caller's ETag: a caller already holding
// it gets NotModified, any other caller the full answer. The cache lives as
// long as the context value and nothing evicts it, so it belongs on one
// scan's context, never on a long-lived one. Reads made without it (a wait's
// registration) always call GitHub.
func WithScan(ctx context.Context) context.Context {
	return context.WithValue(ctx, scanKey{}, &scan{reads: map[readKey]*readEntry{}, tokens: map[string]*tokenEntry{}})
}

type scanKey struct{}

type scan struct {
	mu     sync.Mutex
	reads  map[readKey]*readEntry
	tokens map[string]*tokenEntry
}

type readKey struct {
	owner string
	url   string
}

// readEntry is one URL's answer this scan. Its mutex is held while the call
// is made, so a second asker waits for the first's answer.
type readEntry struct {
	mu sync.Mutex
	// full is a 200 seen this scan.
	full *answer
	// confirmed is an ETag a 304 confirmed this scan.
	confirmed string
	err       error
}

type tokenEntry struct {
	mu    sync.Mutex
	token string
	err   error
}

func scanFrom(ctx context.Context) *scan {
	s, _ := ctx.Value(scanKey{}).(*scan)
	return s
}

func (s *scan) read(key readKey) *readEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.reads[key]
	if !ok {
		e = &readEntry{}
		s.reads[key] = e
	}
	return e
}

func (s *scan) token(owner string) *tokenEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.tokens[owner]
	if !ok {
		e = &tokenEntry{}
		s.tokens[owner] = e
	}
	return e
}

// get performs req as owner, through the scan's cache when ctx carries one.
func (r *Reader) get(ctx context.Context, owner string, req request) (answer, error) {
	s := scanFrom(ctx)
	if s == nil {
		token, err := r.token(ctx, owner)
		if err != nil {
			return answer{}, err
		}
		return r.fetch(ctx, token, req)
	}
	e := s.read(readKey{owner: owner, url: r.target(req).String()})
	e.mu.Lock()
	defer e.mu.Unlock()
	switch {
	case e.err != nil:
		return answer{}, e.err
	case e.full != nil:
		return e.full.as(req.etag), nil
	case req.etag != "" && req.etag == e.confirmed:
		return answer{etag: req.etag, notModified: true, path: r.target(req).Path}, nil
	}
	token, err := s.ownerToken(ctx, r, owner)
	if err != nil {
		return answer{}, err
	}
	a, err := r.fetch(ctx, token, req)
	switch {
	case err != nil:
		if ctx.Err() == nil {
			e.err = err
		}
		return answer{}, err
	case a.notModified:
		e.confirmed = req.etag
	default:
		e.full = &a
	}
	return a, nil
}

// ownerToken is owner's token, asked for once per scan.
func (s *scan) ownerToken(ctx context.Context, r *Reader, owner string) (string, error) {
	e := s.token(owner)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.token != "" || e.err != nil {
		return e.token, e.err
	}
	token, err := r.token(ctx, owner)
	if err != nil {
		if ctx.Err() == nil {
			e.err = err
		}
		return "", err
	}
	e.token = token
	return token, nil
}
