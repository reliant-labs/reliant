// Package phasehook lets a package below internal/cli time a phase of the
// command that called it, without knowing who records it.
//
// `forge env deploy`, `forge env up` and `forge env build` record their phases
// as spans in the context (internal/cli up_timings.go). Most of a deploy's
// wall clock is spent below cli, though: the frontend install and build, the
// static tree's assembly and source maps (internal/deploytarget), a tool
// download (internal/toolfetch), the hosted readiness wait. Those packages
// cannot import cli, so cli arms the context with a Starter (With) and they
// open spans through it (Start). A context nobody armed yields a no-op span,
// so a test or a command that records nothing pays one context lookup.
//
//forge:exclude-contract: a context-carried hook. Span is one concrete type whose behaviour is the Hooks a recorder hands it, so there is no interface to substitute; a test arms the context with a Recorder
package phasehook

import (
	"context"
	"sync"
)

// Span is one timed phase. End closes it, failed when err is non-nil; a
// second End is ignored. Add accumulates a counter on it (BytesDownloaded,
// Files, Maps, …); Target names what the phase worked on (a frontend, a
// tool), which stays in the local record only. A nil or zero Span does
// nothing.
type Span struct {
	hooks Hooks
	once  sync.Once
}

// Hooks are what a recorder does when a Span is used. A nil hook is skipped.
type Hooks struct {
	Add    func(counter string, n int64)
	Target func(name string)
	End    func(err error)
}

// NewSpan is a Span that calls hooks: a Starter's return value.
func NewSpan(hooks Hooks) *Span { return &Span{hooks: hooks} }

// Add accumulates n on the span's counter.
func (s *Span) Add(counter string, n int64) {
	if s != nil && s.hooks.Add != nil {
		s.hooks.Add(counter, n)
	}
}

// Target names what the span worked on.
func (s *Span) Target(name string) {
	if s != nil && s.hooks.Target != nil {
		s.hooks.Target(name)
	}
}

// End closes the span, once.
func (s *Span) End(err error) {
	if s == nil {
		return
	}
	s.once.Do(func() {
		if s.hooks.End != nil {
			s.hooks.End(err)
		}
	})
}

// Counter names shared by every recorder, so a reader sums like with like.
const (
	// BytesDownloaded is the body bytes a download received.
	BytesDownloaded = "bytes_downloaded"
	// BytesPushed is the bytes a push sent to a registry.
	BytesPushed = "bytes_pushed"
	// BytesPacked is the size of an artifact the phase produced.
	BytesPacked = "bytes_packed"
	// Files is how many files the phase wrote or read.
	Files = "files"
	// Maps is how many source maps the phase handled.
	Maps = "source_maps"
)

// Starter opens a span named name under ctx's current span and returns the
// context its children open from.
type Starter func(ctx context.Context, name string) (context.Context, *Span)

type ctxKey struct{}

// With arms ctx so Start records through start. A nil start leaves ctx as it is.
func With(ctx context.Context, start Starter) context.Context {
	if start == nil {
		return ctx
	}
	return context.WithValue(ctx, ctxKey{}, start)
}

// Start opens a span named name. With no Starter in ctx it returns ctx and a
// span whose methods do nothing.
func Start(ctx context.Context, name string) (context.Context, *Span) {
	if ctx != nil {
		if start, ok := ctx.Value(ctxKey{}).(Starter); ok {
			if c, s := start(ctx, name); s != nil {
				return c, s
			}
		}
	}
	return ctx, &Span{}
}

// Run runs fn as a span named name, failed when fn returns an error.
func Run(ctx context.Context, name string, fn func(context.Context) error) error {
	c, s := Start(ctx, name)
	err := fn(c)
	s.End(err)
	return err
}
