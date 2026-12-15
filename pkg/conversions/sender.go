package conversions

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"github.com/reliant-labs/forge/pkg/retry"
)

// Sender uploads one conversion as one platform action.
type Sender interface {
	// Platform is the platform this Sender uploads to.
	Platform() Platform
	// Send uploads c as action. A failure is a *SendError saying whether
	// it may be retried.
	Send(ctx context.Context, action string, c Conversion) error
}

// SendError is a failed upload.
type SendError struct {
	Platform Platform
	// Status is the HTTP status, 0 for a transport error.
	Status int
	// Retryable reports whether the same upload may succeed later: a
	// transport error, 408, 429 or 5xx.
	Retryable bool
	// RetryAfter is the server's requested wait, when it named one.
	RetryAfter time.Duration
	// Message is the platform's error text, bounded. It never carries the
	// request, so never personal data or credentials.
	Message string
	err     error
}

func (e *SendError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "conversions: %s", e.Platform)
	if e.Status != 0 {
		fmt.Fprintf(&b, " HTTP %d", e.Status)
	}
	if e.Message != "" {
		fmt.Fprintf(&b, ": %s", e.Message)
	}
	if e.err != nil {
		fmt.Fprintf(&b, ": %v", e.err)
	}
	return b.String()
}

func (e *SendError) Unwrap() error { return e.err }

// Retryable reports whether err is a failure the same upload may get past
// later. A non-SendError (a validation or consent refusal) is not.
func Retryable(err error) bool {
	var se *SendError
	return errors.As(err, &se) && se.Retryable
}

// maxMessage bounds a platform's error text in a SendError.
const maxMessage = 512

func transportError(p Platform, err error) *SendError {
	return &SendError{Platform: p, Retryable: true, err: err}
}

// statusError reads a non-2xx response into a SendError.
func statusError(p Platform, resp *http.Response, message string) *SendError {
	se := &SendError{Platform: p, Status: resp.StatusCode, Message: bound(message)}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests,
		resp.StatusCode == http.StatusRequestTimeout,
		resp.StatusCode >= 500:
		se.Retryable = true
		if d, ok := retry.ParseRetryAfter(resp.Header, time.Now()); ok {
			se.RetryAfter = d
		}
	}
	return se
}

func bound(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > maxMessage {
		s = s[:maxMessage] + "…"
	}
	return s
}

// readBody reads at most 1 MiB of a response.
func readBody(r io.Reader) []byte {
	b, _ := io.ReadAll(io.LimitReader(r, 1<<20))
	return b
}

// Dispatcher sends a conversion to every platform action its event maps to.
type Dispatcher struct {
	mapping Mapping
	senders map[Platform]Sender
	limits  map[Platform]*rate.Limiter
	policy  retry.Policy
}

// DispatcherOption configures a Dispatcher.
type DispatcherOption func(*Dispatcher)

// WithRateLimit caps uploads to p at perSecond, with a burst of burst.
// Unset, each platform is capped at 10 per second, burst 10.
func WithRateLimit(p Platform, perSecond float64, burst int) DispatcherOption {
	return func(d *Dispatcher) { d.limits[p] = rate.NewLimiter(rate.Limit(perSecond), burst) }
}

// WithRetry replaces the retry policy of each upload. Its Retryable is
// always this package's (a SendError's own verdict). MaxAttempts 1 makes the
// caller's queue the only retry.
func WithRetry(p retry.Policy) DispatcherOption {
	return func(d *Dispatcher) { d.policy = p }
}

// DefaultRetry is a Dispatcher's retry policy unless WithRetry replaces it:
// 4 attempts, 1s doubling to at most 30s, full jitter, a server's
// Retry-After honoured.
func DefaultRetry() retry.Policy {
	return retry.Policy{
		Backoff:     retry.Backoff{Initial: time.Second, Max: 30 * time.Second, Jitter: retry.FullJitter()},
		MaxAttempts: 4,
	}
}

// NewDispatcher returns a Dispatcher over mapping, sending through senders
// (one per platform). A mapping action whose platform has no sender is
// refused by Send, so a missing credential is loud, not silent.
func NewDispatcher(mapping Mapping, senders []Sender, opts ...DispatcherOption) (*Dispatcher, error) {
	if err := mapping.Validate(); err != nil {
		return nil, fmt.Errorf("conversions: mapping: %w", err)
	}
	d := &Dispatcher{
		mapping: mapping,
		senders: map[Platform]Sender{},
		limits:  map[Platform]*rate.Limiter{},
		policy:  DefaultRetry(),
	}
	for _, s := range senders {
		if s == nil {
			continue
		}
		if _, dup := d.senders[s.Platform()]; dup {
			return nil, fmt.Errorf("conversions: two senders for %s", s.Platform())
		}
		d.senders[s.Platform()] = s
	}
	for _, o := range opts {
		o(d)
	}
	for _, p := range Platforms() {
		if d.limits[p] == nil {
			d.limits[p] = rate.NewLimiter(10, 10)
		}
	}
	d.policy.Retryable = Retryable
	d.policy.Name = "conversions.send"
	return d, nil
}

// Result is one platform action's outcome.
type Result struct {
	Action Action
	// Err is nil when the platform accepted the conversion.
	Err error
}

// Actions are the platform actions c's event is reported as.
func (d *Dispatcher) Actions(event string) []Action { return d.mapping.Actions(event) }

// Send uploads c to every action its event maps to, each rate-limited and
// retried, and returns one Result per action (none when the event maps to
// nothing). Without consent, or for an invalid conversion, it sends nothing
// and returns the error.
func (d *Dispatcher) Send(ctx context.Context, c Conversion) ([]Result, error) {
	if !c.Consent {
		return nil, ErrNoConsent
	}
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("conversions: %w", err)
	}
	c.ClickIDs = c.ClickIDs.Clean()
	actions := d.mapping.Actions(c.Event)
	out := make([]Result, 0, len(actions))
	for _, a := range actions {
		out = append(out, Result{Action: a, Err: d.SendAction(ctx, a, c)})
	}
	return out, nil
}

// SendAction uploads c as one action, rate-limited and retried: for a caller
// that tracks each (conversion, action) pair in its own queue row.
func (d *Dispatcher) SendAction(ctx context.Context, a Action, c Conversion) error {
	if !c.Consent {
		return ErrNoConsent
	}
	if err := c.Validate(); err != nil {
		return fmt.Errorf("conversions: %w", err)
	}
	s := d.senders[a.Platform]
	if s == nil {
		return fmt.Errorf("conversions: no sender for %s (its credentials are not configured)", a.Platform)
	}
	lim := d.limits[a.Platform]
	c.ClickIDs = c.ClickIDs.Clean()
	return retry.Do(ctx, d.policy, func(ctx context.Context) error {
		if err := lim.Wait(ctx); err != nil {
			return retry.Permanent(err)
		}
		err := s.Send(ctx, a.Action, c)
		var se *SendError
		if errors.As(err, &se) && se.RetryAfter > 0 {
			return retry.After(err, se.RetryAfter)
		}
		return err
	})
}
