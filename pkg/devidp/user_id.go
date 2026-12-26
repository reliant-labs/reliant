package devidp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
)

// The id a created account gets (Client.UserIDFormat, LoginPolicy.UserIDFormat).
//
// By default the issuer chooses it: Zitadel issues a numeric snowflake
// ("312345678901234567"). An app whose accounts must also live in a store that
// keys users by UUID — a second identity provider during a migration, a
// database column typed uuid — declares "uuid" instead, and every account the
// broker creates gets a random UUIDv4 the broker supplies. Existing accounts
// keep the id they have: the setting governs creation only.
const (
	// UserIDFormatIssuer lets the issuer choose the id. The default; ""
	// means the same.
	UserIDFormatIssuer = "issuer"
	// UserIDFormatUUID creates every account with a random UUIDv4
	// (lower-case, hyphenated) the caller supplies.
	UserIDFormatUUID = "uuid"
)

// validUserIDFormat reports whether f is a format this package creates
// accounts with.
func validUserIDFormat(f string) bool {
	return f == "" || f == UserIDFormatIssuer || f == UserIDFormatUUID
}

// newUserID is the id a new account is created with: chosen when the caller
// chose one, a fresh UUIDv4 under UserIDFormatUUID, else "" (the issuer
// chooses).
func (c *Client) newUserID(chosen string) (string, error) {
	if chosen = strings.TrimSpace(chosen); chosen != "" {
		return chosen, nil
	}
	switch c.UserIDFormat {
	case "", UserIDFormatIssuer:
		return "", nil
	case UserIDFormatUUID:
		id, err := uuid.NewRandom()
		if err != nil {
			return "", fmt.Errorf("choose a user id: %w", err)
		}
		return id.String(), nil
	default:
		return "", fmt.Errorf("unknown user id format %q (expected %q or %q)", c.UserIDFormat, UserIDFormatIssuer, UserIDFormatUUID)
	}
}

// createHuman POSTs a new human account (req) and returns its id. id is the
// id req asks for, "" when the issuer chooses.
//
// A CHOSEN ID MAKES THE CREATE IDEMPOTENT. A request whose answer was lost (a
// transport error: the account may or may not exist) is sent once more with
// the same id, and an id the issuer already holds FOR THIS SAME ADDRESS is an
// earlier attempt having landed, so it is that account. Any other refusal
// comes back as it was: a username another account holds is still the
// "already exists" error callers branch on (isAlreadyExists). With no chosen
// id nothing is resent, because a second POST would create a second account.
func (c *Client) createHuman(ctx context.Context, req map[string]any, id, email string) (string, error) {
	if id != "" {
		req["userId"] = id
	}
	body, err := c.postJSON(ctx, "/v2/users/human", req)
	if err != nil && id != "" && isTransportError(err) && ctx.Err() == nil {
		body, err = c.postJSON(ctx, "/v2/users/human", req)
	}
	if err != nil {
		// Zitadel refuses a taken id FailedPrecondition (HTTP 400), checked
		// before the username's uniqueness (ALREADY_EXISTS, 409).
		if id != "" && isUserIDTaken(err) && c.holdsAccount(ctx, id, email) {
			return id, nil
		}
		return "", err
	}
	var out struct {
		UserID string `json:"userId"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("decode created user: %w", err)
	}
	if out.UserID == "" {
		return "", errNoUserID
	}
	if id != "" && out.UserID != id {
		return "", fmt.Errorf("the issuer created account %q where %q was asked for", out.UserID, id)
	}
	return out.UserID, nil
}

// errNoUserID is a create the issuer answered without an id.
var errNoUserID = errors.New("the issuer created an account but returned no user id")

// holdsAccount reports whether the issuer holds account id with address
// email: the earlier attempt of a create that chose id. It waits out the
// issuer's projection lag (its reads trail its writes) for a few moments.
func (c *Client) holdsAccount(ctx context.Context, id, email string) bool {
	wait := 50 * time.Millisecond
	for {
		u, err := c.FindUserByID(ctx, id)
		if err == nil {
			return strings.EqualFold(strings.TrimSpace(u.Email), strings.TrimSpace(email))
		}
		if !errors.Is(err, ErrUserNotFound) || wait > 800*time.Millisecond {
			return false
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return false
		case <-t.C:
		}
		wait *= 2
	}
}

// isUserIDTaken reports the issuer's refusal of a create whose userId an
// account already has (Zitadel COMMAND-7yiox1isql / COMMAND-k2unb,
// Errors.User.AlreadyExisting, FailedPrecondition), as distinct from a taken
// username (Errors.User.AlreadyExists).
func isUserIDTaken(err error) bool {
	var apiErr *apiError
	if !errors.As(err, &apiErr) {
		return false
	}
	text := strings.ToLower(apiErr.body)
	return strings.Contains(text, "command-7yiox1isql") || strings.Contains(text, "command-k2unb") ||
		strings.Contains(text, "user.alreadyexisting")
}

// isTransportError reports a request that got no answer from the issuer, so
// whether it took effect is unknown.
func isTransportError(err error) bool {
	var urlErr *url.Error
	return errors.As(err, &urlErr)
}
