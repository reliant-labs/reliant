package devidp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ── A create that another request won ─────────────────────────────────
//
// The issuer's user search trails its writes, as its session API does
// (new_user_session.go). So a second request for a new address, moments
// after the first, finds no account, tries to create it, and is refused
// because the username is taken (isAlreadyExists). That refusal is not a
// failure: the request waits for the account to show and goes on as for
// any existing account.
//
// The username can also be taken by an account that does not have the
// address. No wait finds that one, so it is told apart first
// (usernameNamesAnother) and refused at once: waiting would answer later
// than ResponseFloor for as long as that account exists.

// newAccountSearchableWithin bounds that wait. A new account was measured
// unknown to another issuer pod for 1.0 to 2.2 s. A request that waits
// may answer later than ResponseFloor. A var so tests shrink it.
var newAccountSearchableWithin = 3 * time.Second

// awaitAccount is find(email) after the issuer refused to create the
// address's account as taken; refused when the account is someone else's,
// or does not show in time.
func (r *SignInRoutes) awaitAccount(ctx context.Context, email string, refused error,
	find func(context.Context, string) (User, error)) (User, error) {
	other, err := r.cfg.Client.usernameNamesAnother(ctx, email)
	if err != nil {
		return User{}, err
	}
	if other {
		return User{}, refused
	}
	return awaitCreated(ctx, refused, func() (User, error) { return find(ctx, email) })
}

// usernameNamesAnother reports whether the address is the username of an
// account that does not have it (another person's, or a machine's).
func (c *Client) usernameNamesAnother(ctx context.Context, email string) (bool, error) {
	hits, err := searchAll[humanUser](ctx, c, "/v2/users", map[string]any{
		"queries": []any{map[string]any{"userNameQuery": map[string]any{
			"userName": email,
			"method":   "TEXT_QUERY_METHOD_EQUALS_IGNORE_CASE",
		}}},
	}, "result", true)
	if err != nil {
		return false, fmt.Errorf("search users by username: %w", err)
	}
	for _, h := range hits {
		if u, ok := h.user(); !ok || !strings.EqualFold(u.Email, email) {
			return true, nil
		}
	}
	return false, nil
}

// awaitCreated runs find, waiting 50 ms and doubling to 500 ms between
// runs, until it answers something other than ErrUserNotFound. After
// newAccountSearchableWithin it returns refused, the create's own error.
func awaitCreated(ctx context.Context, refused error, find func() (User, error)) (User, error) {
	deadline := time.Now().Add(newAccountSearchableWithin)
	for wait := 50 * time.Millisecond; ; wait = min(wait*2, 500*time.Millisecond) {
		u, err := find()
		if !errors.Is(err, ErrUserNotFound) {
			return u, err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return User{}, refused
		}
		t := time.NewTimer(min(wait, left))
		select {
		case <-ctx.Done():
			t.Stop()
			return User{}, ctx.Err()
		case <-t.C:
		}
	}
}
