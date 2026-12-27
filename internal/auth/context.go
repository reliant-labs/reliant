// Copyright (c) 2025 Reliant Labs
package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

type contextKey string

const (
	UserIDContextKey    contextKey = "user_id"
	UserRoleContextKey  contextKey = "user_role"
	UserEmailContextKey contextKey = "user_email"
	DaemonIDContextKey  contextKey = "daemon_id"
	// DaemonOrgIDContextKey is the org of the machine a daemon-bound
	// credential is bound to, as the token authority named it.
	DaemonOrgIDContextKey contextKey = "daemon_org_id"
	// CredentialOrgContextKey is the org a daemon's connecting credential
	// acts in, set by the daemon auth interceptor.
	CredentialOrgContextKey contextKey = "credential_org" //nolint:gosec // G101: a context key name, not a credential
)

// userJWTs stores the latest JWT for each authenticated user.
// Updated on every gRPC request by the auth interceptor so that
// subsystems (e.g. the Reliant LLM driver) can forward the token
// without requiring the original request context.
var (
	userJWTs   = make(map[string]string)
	userJWTsMu sync.RWMutex
)

// SetUserJWT stores the latest JWT for the given user.
func SetUserJWT(userID, token string) {
	userJWTsMu.Lock()
	userJWTs[userID] = token
	userJWTsMu.Unlock()
}

// OfferUserJWT stores token for userID like SetUserJWT, except that it keeps
// the token already held when that one is a live JWT expiring no earlier.
// A token whose subject is userID takes precedence over one for another
// subject, regardless of expiry, so worker hydration can move a member-started
// run to its owner's session without a later member offer undoing it.
// Workflow activities carry the token captured at the run's start
// (RuntimeContext.UserJWT) to whichever worker picks them up; offering it,
// rather than setting it, never replaces a fresher token a later turn already
// delivered to this process with an older one. Tokens whose expiry cannot be
// read are not compared: the offered one wins, as with SetUserJWT.
func OfferUserJWT(userID, token string) {
	if userID == "" || strings.TrimSpace(token) == "" {
		return
	}
	userJWTsMu.Lock()
	defer userJWTsMu.Unlock()
	if held, ok := userJWTs[userID]; ok {
		heldOwner, offeredOwner := jwtSub(held) == userID, jwtSub(token) == userID
		if heldOwner != offeredOwner {
			if heldOwner {
				return
			}
		} else if outlasts(held, token, time.Now()) {
			return
		}
	}
	userJWTs[userID] = token
}

// outlasts reports whether held is a live JWT whose exp is no earlier than
// offered's. Both expiries must be readable.
func outlasts(held, offered string, now time.Time) bool {
	he, okh := jwtExp(held)
	oe, oko := jwtExp(offered)
	return okh && oko && now.Before(time.Unix(he, 0)) && he >= oe
}

// GetUserJWT returns the latest JWT for the given user, unless it has
// expired. The cache outlives the session that filled it, and every caller
// treats a present token as "the user is signed in": an expired one fails at
// the receiver instead (control plane: "invalid token: token expired") and,
// worse, wins over the fallback the caller would otherwise take, such as an
// unattended run's stored automation token (automationcred.BearerFor).
func GetUserJWT(userID string) (string, bool) {
	userJWTsMu.RLock()
	token, ok := userJWTs[userID]
	userJWTsMu.RUnlock()
	if ok && jwtExpired(token, time.Now()) {
		return "", false
	}
	return token, ok
}

type runSessionKey struct{}

// runSession is the one session a run may act with: its owner's, or none.
type runSession struct{ ownerID, token string }

// WithRunSession returns ctx acting for a run of ownerID's that may use only
// the session it was given: token, or none when token is blank. SessionFor then
// never answers with a session this process holds for the owner because of
// another run or request. The token is dropped when its subject is somebody
// else.
func WithRunSession(ctx context.Context, ownerID, token string) context.Context {
	token = strings.TrimSpace(token)
	if sub := jwtSub(token); sub != "" && sub != ownerID {
		token = ""
	}
	return context.WithValue(ctx, runSessionKey{}, runSession{ownerID: ownerID, token: token})
}

// HasRunSession reports whether ctx acts for a run held to its own session
// (WithRunSession), whether or not it was given one.
func HasRunSession(ctx context.Context) bool {
	_, ok := ctx.Value(runSessionKey{}).(runSession)
	return ok
}

// SessionFor is userID's live session token, as far as ctx may use it: on a
// ctx WithRunSession marked, only the session that run was given; on any other,
// the latest one this process holds (GetUserJWT). Code that acts as the user
// reads the session here, never from GetUserJWT, which cannot tell whose work
// it is asked for (internal/architecture's guard).
func SessionFor(ctx context.Context, userID string) (string, bool) {
	own, ok := ctx.Value(runSessionKey{}).(runSession)
	if !ok {
		return GetUserJWT(userID)
	}
	if own.token == "" || own.ownerID != userID || jwtExpired(own.token, time.Now()) {
		return "", false
	}
	return own.token, true
}

// jwtExpired reports whether token is a JWT whose exp claim has passed. It
// reads the claim without verifying the signature: it only decides whether a
// token already accepted by the interceptor is still worth presenting. A value
// that is not a JWT, or carries no exp, is not judged expired.
func jwtExpired(token string, now time.Time) bool {
	exp, ok := jwtExp(token)
	if !ok {
		return false
	}
	return !now.Before(time.Unix(exp, 0))
}

// jwtExp is token's exp claim, read without verifying the signature; false
// when token is not a JWT or carries no exp.
func jwtExp(token string) (int64, bool) {
	claims, ok := unverifiedClaims(token)
	if !ok || claims.Exp == 0 {
		return 0, false
	}
	return claims.Exp, true
}

// jwtSub is token's sub claim, read without verifying the signature; "" when
// token is not a JWT or names no subject.
func jwtSub(token string) string {
	claims, _ := unverifiedClaims(token)
	return claims.Sub
}

// sessionClaims are the claims this file judges a cached session token by.
type sessionClaims struct {
	Exp int64  `json:"exp"`
	Sub string `json:"sub"`
}

// unverifiedClaims are token's sessionClaims, read without verifying the
// signature: every token judged here was accepted by the interceptor first.
func unverifiedClaims(token string) (sessionClaims, bool) {
	var claims sessionClaims
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return claims, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return claims, false
	}
	if json.Unmarshal(payload, &claims) != nil {
		return claims, false
	}
	return claims, true
}

// SessionSignalKey is the key under which a signal to a run carries the chat
// owner's session token (OwnerSession), in the map payloads of a question's
// answer (signal.question.<id>), an approval card's decision
// (signal.approval.<id>) and a paused run's resume (signal.resume). The
// thread-wake doorbell and the capacity wake carry it as their own UserJWT
// field. A run that predates it ignores the key.
const SessionSignalKey = "user_jwt"

// WithHandedSession returns ctx limited to the session its request may hand a
// run of a chat ownerID owns, and whether it may hand none. nobodyAttends says
// that nobody attends the chat, or that it cannot be told.
//
// In a chat a person attends, ctx is returned as it is. In one nobody attends,
// only the owner signed in as a person (RequirePerson) hands a run their
// session: the CLI login, an API token, another member, another run and a call
// with no caller hand it none (WithRunSession).
//
// Every place that gives a run a session, on a signal or at its start, calls
// this first (internal/architecture's guard).
func WithHandedSession(ctx context.Context, ownerID string, nobodyAttends bool) (_ context.Context, none bool) {
	caller, _ := GetUserIDFromContext(ctx)
	if !nobodyAttends || (caller != "" && caller == ownerID && isPerson(CredentialFromContext(ctx))) {
		return ctx, false
	}
	return WithRunSession(ctx, ownerID, ""), true
}

// OwnerSession is the session token a request may hand to a run of a chat
// owned by ownerID, so that the run's later activities act as the user with
// it (RuntimeContext.UserJWT) rather than with the one captured when the run
// started, which may have expired since. It is the caller's own live JWT, and
// only when the caller IS the owner: another person deciding or answering in
// the chat (an org member, a Reliant Engine end user) never hands the run
// their session, and nobody hands it the owner's. "" when there is none.
// Which of the owner's credentials may hand it is WithHandedSession's to say.
func OwnerSession(ctx context.Context, ownerID string) string {
	caller, ok := GetUserIDFromContext(ctx)
	if !ok || caller == "" || caller != ownerID {
		return ""
	}
	jwt, ok := SessionFor(ctx, caller)
	if !ok {
		return ""
	}
	return strings.TrimSpace(jwt)
}

// NewerJWT is the session token a run of a chat owned by owner keeps when
// offered one while holding another. Tools that act as the user act as the
// chat's owner, so the run's session is the owner's:
//
//   - an offer for any other subject is refused, whatever the run holds;
//   - an owner's token replaces a held one that is not the owner's (a run a
//     chat member started holds the member's), or that is blank;
//   - between two of the owner's tokens, the one that lasts longer wins, and
//     the held one on a tie.
//
// owner is "" for a run that does not know its owner (a history recorded
// before it did): then the rule is the one those runs had, the newer of two
// tokens of one subject, a token for another subject never replacing a held
// one, and tokens whose expiry cannot be read not compared (the offer wins,
// as with OfferUserJWT). A blank offer never replaces anything. Pure (it
// reads no clock), so workflow code may call it.
func NewerJWT(owner, held, offered string) string {
	offered = strings.TrimSpace(offered)
	if offered == "" {
		return held
	}
	if owner != "" {
		if jwtSub(offered) != owner {
			return held
		}
		if strings.TrimSpace(held) == "" || jwtSub(held) != owner {
			return offered
		}
	} else {
		if strings.TrimSpace(held) == "" {
			return offered
		}
		if hs, os := jwtSub(held), jwtSub(offered); hs != "" && os != "" && hs != os {
			return held
		}
	}
	he, okh := jwtExp(held)
	oe, oko := jwtExp(offered)
	if okh && oko && he >= oe {
		return held
	}
	return offered
}

// WithUser returns ctx carrying the authenticated caller under the keys the
// Get*FromContext readers use. The API auth interceptor installs every
// verified caller through it, and internal/middleware.ContextWithClaims (the seam
// forge's generated handler tests authenticate through) does the same, so a
// handler test sees exactly the context a real request does.
func WithUser(ctx context.Context, userID, role, email string) context.Context {
	ctx = context.WithValue(ctx, UserIDContextKey, userID)
	ctx = context.WithValue(ctx, UserRoleContextKey, role)
	return context.WithValue(ctx, UserEmailContextKey, email)
}

// GetUserIDFromContext extracts the user ID from the context
//
//forge:resolves-caller
func GetUserIDFromContext(ctx context.Context) (string, bool) {
	userID, ok := ctx.Value(UserIDContextKey).(string)
	return userID, ok
}

// MustGetUserID extracts user ID from context and panics if not found
// Use this in authenticated handlers where user_id is guaranteed to exist
//
//forge:resolves-caller
func MustGetUserID(ctx context.Context) string {
	userID, ok := GetUserIDFromContext(ctx)
	if !ok {
		panic("user_id not found in context - auth middleware not applied?")
	}
	return userID
}

// GetUserEmailFromContext extracts the user email from the context.
//
//forge:resolves-caller
func GetUserEmailFromContext(ctx context.Context) (string, bool) {
	email, ok := ctx.Value(UserEmailContextKey).(string)
	return email, ok
}

// GetDaemonIDFromContext extracts the PAT-bound daemon ID from the context.
// Returns empty string if the PAT is not bound to a daemon.
//
//forge:resolves-caller
func GetDaemonIDFromContext(ctx context.Context) string {
	daemonID, _ := ctx.Value(DaemonIDContextKey).(string)
	return daemonID
}

// GetDaemonOrgIDFromContext is the organization of the machine the daemon
// credential on ctx is bound to (control-plane's daemons.org_id, named at
// introspection), or "" when it names none: an unbound credential, a machine
// with no recorded org, a self-hosted authority, or a control plane that
// predates the field.
//
//forge:resolves-caller
func GetDaemonOrgIDFromContext(ctx context.Context) string {
	orgID, _ := ctx.Value(DaemonOrgIDContextKey).(string)
	return orgID
}

// GetCredentialOrgFromContext is the org the daemon's connecting credential
// acts in, or "" when the context carries none. Unlike
// GetDaemonOrgIDFromContext it is set for an unbound credential too: a
// self-paired machine's credential acts in the org chosen at pairing before
// any machine row records an org.
//
//forge:resolves-caller
func GetCredentialOrgFromContext(ctx context.Context) string {
	orgID, _ := ctx.Value(CredentialOrgContextKey).(string)
	return orgID
}
