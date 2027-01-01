// yours: scaffolded once, never touched again — forge will not overwrite this file.
// Native sign-in: the browser POSTs credentials to THIS server, which runs the OIDC flow against
// the identity provider and answers with an HttpOnly cookie; the browser never contacts the IdP.
// NEVER forward a request body to devidp.CreateSession: build it from typed fields, or a login form
// becomes an impersonation endpoint (a no-password session is valid). Depth: `auth`.
package app

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/forge/pkg/devidp"
	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/session"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/runenv"
	"github.com/reliant-labs/reliant/internal/signedin"
)

// The routes the sign-in screen posts to. Constants because the scaffolded
// frontend is written against these exact paths — change one and change
// both.
const (
	LoginPath          = "POST /auth/login"
	RegisterPath       = "POST /auth/register"
	LogoutPath         = "POST /auth/logout"
	SessionPath        = "GET /auth/session"
	PasswordPolicyPath = "GET /auth/password-policy" //nolint:gosec // G101: a route pattern, not a credential
	OptionsPath        = "GET /auth/options"
	ForgotPath         = "POST /auth/forgot"
	ResetPath          = "POST /auth/reset"
)

// The sign-in methods a LOGIN_POLICY document turns on (identity v2). Each is
// mounted only when the policy offers it — see mountSignInMethods. The
// handlers are devidp.SignInRoutes, tested in forge against a fake issuer;
// this file decides which are served and supplies the session cookie.
const (
	PasskeyBeginPath          = devidp.PasskeyBeginPath
	PasskeyFinishPath         = devidp.PasskeyFinishPath
	PasskeyRegisterBeginPath  = devidp.PasskeyRegisterBeginPath
	PasskeyRegisterFinishPath = devidp.PasskeyRegisterFinishPath
	PasskeysPath              = devidp.PasskeysPath
	MagicRequestPath          = devidp.MagicRequestPath
	MagicConsumePath          = devidp.MagicConsumePath
	SocialStartPath           = devidp.SocialStartPath
	SocialCallbackPath        = devidp.SocialCallbackPath
	InviteAcceptPath          = devidp.InviteAcceptPath
	VerifyPath                = devidp.VerifyPath
	VerifyResendPath          = devidp.VerifyResendPath
)

// The sign-in handoff: a signed-in session here gives the desktop app a NEW
// session of its own (devidp.HandoffRoutes, PKCE one-time codes). Mounted only
// when handoff_redirects lists a redirect — see mountHandoff. Depth:
// `forge skill load auth/handoff`.
const (
	HandoffStartPath     = devidp.HandoffStartPath
	HandoffAuthorizePath = devidp.HandoffAuthorizePath
	HandoffConsentPath   = devidp.HandoffConsentPath
	HandoffRedeemPath    = devidp.HandoffRedeemPath
)

// SessionCookieName holds the session: an opaque server-side session id
// (forge/pkg/session) when the broker is mounted WithSessions, else the
// access token itself.
//
// A COOKIE, not a JSON field, and that is the load-bearing decision: it is
// HttpOnly, so no script can read it, which is what keeps the credential out
// of reach of an XSS. Returning it in a response body would hand it straight
// back to JavaScript and forfeit the main reason this flow exists.
//
// The names are internal/auth's, which the API's authenticator reads
// (auth.CredentialFromHeader): the cookie the broker sets is the one the
// interceptor accepts as a browser session.
const SessionCookieName = auth.SessionCookieName

// SecureSessionCookieName is the cookie's name wherever it is Secure.
const SecureSessionCookieName = auth.SecureSessionCookieName

// sessionCookie is the session cookie's name as this deployment sets it:
// __Host- prefixed wherever it is Secure, so it is host-only and no sibling
// site can set one the browser would send here.
func (b *loginBroker) sessionCookie() string {
	if b.secureCookie {
		return SecureSessionCookieName
	}
	return SessionCookieName
}

// BrokerOption configures RegisterLoginBroker.
type BrokerOption func(*loginBroker)

// WithSessions keeps sessions SERVER-SIDE in m: the cookie holds an opaque
// session id, the access and refresh tokens stay on the server, the access
// token is renewed before it expires (so nobody is signed out mid-task), and
// sign-out deletes the session and revokes its refresh token at the issuer.
// providers.go's NewSessions builds m over the app's database; the
// interceptor resolves the same ids (Authenticator.UseSessions).
//
// Without it (nil m included) the cookie holds the access token itself and
// the session ends when that token expires: the refresh token is discarded,
// because there is nowhere safe to keep it.
func WithSessions(m *session.Manager) BrokerOption {
	return func(b *loginBroker) { b.sessions = m }
}

// RegisterLoginBroker mounts the native sign-in API.
func RegisterLoginBroker(appMux *http.ServeMux, cfg *config.ApiServerConfig, logger *slog.Logger, opts ...BrokerOption) {
	// ── Every route below refuses a cross-site request ───────────────────
	//
	// A page on another site can POST to these routes from the victim's
	// browser — as text/plain, which needs no CORS preflight — and create an
	// account, request mail, or sign the browser into the attacker's
	// account. devidp.GuardMux mounts each handler behind net/http's
	// CrossOriginProtection (Sec-Fetch-Site, else Origin against Host),
	// trusting this app's own public origin (from idp_login_uri) for a
	// frontend served from another origin than this API. Mount new auth
	// routes through `mux` too.
	mux := devidp.GuardMux(appMux, appBaseFrom(cfg.IdpLoginUri))
	// ── Which sign-in methods and sign-up mode: the LOGIN_POLICY ─────────
	//
	// Delivered by the identity converge into idp_login_policy. ABSENT is
	// the legacy policy, today's exact behaviour: password only, sign-up as
	// development and auth_self_signup decide. PRESENT, it is the only
	// source. PRESENT BUT UNUSABLE (malformed, a version this forge does not
	// know, or methods this broker cannot serve) fails CLOSED, logged at
	// ERROR: password sign-in only, NO sign-up, and a verified address for
	// every session, whatever development and auth_self_signup say. What the
	// document restricted is unknown, so nothing it might have restricted is
	// opened.
	policy, policyErr := devidp.ParseLoginPolicy(cfg.IdpLoginPolicy)
	if policyErr != nil {
		logger.Error("idp_login_policy is unusable; sign-up is OFF and every session needs a verified address until it is fixed", "error", policyErr)
	}

	broker := &loginBroker{
		client: brokerClient(cfg),
		flow: devidp.FlowConfig{
			ClientID:    cfg.OidcClientId,
			RedirectURI: cfg.OidcRedirectUri,
			// No session for an unverified address, when the policy says so
			// or when a delivered policy could not be read.
			RequireVerifiedEmail: policy.RequireVerifiedEmail || policyErr != nil,
		},
		policy: policy,
		logger: logger,
		// Rate limits key on the client address the outermost trusted
		// proxy saw (trusted_proxy_hops; 0 is the connection's peer).
		proxyHops: int(cfg.TrustedProxyHops),
		// Marks a new account's address verified without a mail round trip.
		// A dev stack has no mail server, so an unverified address strands
		// the account behind a step nothing can deliver.
		devMode: runenv.IsDev(),
		// Public sign-up: on in local development, OFF in every deployed
		// environment unless its config opts in. See the RegisterPath mount
		// below before turning it on.
		legacySelfSignup: runenv.IsDev() || cfg.AuthSelfSignup,
		// Secure cookies everywhere except local development, where the
		// dev server is plain http and a Secure cookie would be dropped.
		secureCookie: !runenv.IsDev(),
		appBase:      appBaseFrom(cfg.IdpLoginUri),

		forgotByAddress: newAttemptLimiter(3, time.Hour),
		forgotByIP:      newAttemptLimiter(10, time.Hour),
		resetByUser:     newAttemptLimiter(5, time.Hour),
		resetByIP:       newAttemptLimiter(20, time.Hour),
	}
	for _, opt := range opts {
		opt(broker)
	}
	if broker.sessions != nil {
		// A session can outlive its access token only with a refresh
		// token, which the issuer grants for offline_access.
		broker.flow.Scopes = sessionScopes(cfg.OidcScopes)
	}
	// With a policy, it alone decides sign-up (open or domain, and only
	// where the form can end in a session). An unusable one allows none.
	broker.selfSignup = broker.legacySelfSignup
	if policyErr != nil {
		broker.selfSignup = false
	}
	if policy.Present {
		broker.selfSignup = policy.RegisterServed()
		if cfg.AuthSelfSignup {
			logger.Warn("auth_self_signup is ignored: idp_login_policy decides sign-up (forge.ManagedIdentity.signup)")
		}
	}
	broker.mountSignInMethods(mux, cfg)
	// The sign-in handoff, OFF unless handoff_redirects lists where a
	// handoff may go (an exact allowlist): the desktop app's loopback.
	broker.mountHandoff(mux, cfg.HandoffRedirects)
	mux.Handle(LoginPath, http.HandlerFunc(broker.handleLogin))
	mux.Handle(LogoutPath, http.HandlerFunc(broker.handleLogout))
	mux.Handle(SessionPath, http.HandlerFunc(broker.handleSession))
	// What a password must contain, so the sign-up and reset forms can say
	// so BEFORE the person types one. Public by design — see handlePasswordPolicy.
	mux.Handle(PasswordPolicyPath, http.HandlerFunc(broker.handlePasswordPolicy))

	// ── Sign-up: OFF OUTSIDE DEVELOPMENT UNLESS auth_self_signup ──────────
	//
	// With RegisterPath mounted, anyone who can reach the app can create an
	// account and is signed straight in — under an address they TYPED and
	// nobody has proven they own (outside development the issuer records it
	// unverified; see handleRegister). That is the right default for a
	// product anyone may join, provided nothing in it trusts an address it
	// did not see verified, and the wrong one for an invite-only product.
	//
	// BEFORE SETTING auth_self_signup: true, check every place the app binds
	// something to a user BY EMAIL — an invitation, a tenant membership, a
	// pre-created record. Each must first require the address verified
	// (devidp.Client.FindUserByID(ctx, claims.Subject) → User.EmailVerified),
	// or registering someone else's address claims whatever was waiting for
	// them. `forge skill load auth/authorization` has the check.
	//
	// `forge lint` warns about a broker that mounts RegisterPath without a
	// condition. GET /auth/options tells the sign-in screen whether to offer
	// "Create an account", so the screen follows this one switch.
	//
	// INVITE-ONLY IS THEREFORE THE DEPLOYED DEFAULT. The issuer still creates
	// accounts — the control plane's invitation action and the identity's
	// declared owners do — just not from a public form.
	//
	// WITH A LOGIN_POLICY (forge.ManagedIdentity.signup / methods), the
	// policy decides instead: `signup = "open"` or `"domain"` serves this
	// route, which then creates the account UNVERIFIED, mails a verification
	// link and issues no session until the address is proven; invitations
	// arrive by mail and land on /auth/invite (InviteAcceptPath).
	//
	// Under the legacy policy an invitation does not email anyone unless
	// the environment's identity declares `smtp` (forge.ManagedIdentity.smtp)
	// or the platform delivers its mail. To hand one over yourself, create
	// the account (`forge cloud identity invite`), give the person a code
	// from devidp.MintPasswordResetCode and send them
	// <your app>/auth/reset?userID=<id>&code=<code> by a channel you control.
	// `forge skill load deploy/managed-identity` has the sketch.
	if broker.selfSignup {
		mux.Handle(RegisterPath, http.HandlerFunc(broker.handleRegister))
	}
	// Which optional routes and sign-in methods this deployment serves.
	// Public by design — see handleOptions.
	mux.Handle(OptionsPath, http.HandlerFunc(broker.handleOptions))

	// ── Self-serve password reset ─────────────────────────────────────────
	//
	// /auth/forgot asks the issuer to EMAIL the person a link to /auth/reset;
	// /auth/reset redeems the code in that link. Delete both lines (and the
	// forgot/reset pages) for an app that never lets people reset their own
	// password.
	//
	// WHETHER THAT EMAIL ARRIVES IS NOT UP TO THIS FILE. The issuer sends
	// mail only when its instance has an SMTP provider, and a customer
	// instance has none unless the environment declares `smtp`
	// (forge.ManagedIdentity.smtp). Without it /auth/forgot succeeds, says so
	// truthfully ("if that address has an account…"), and nothing is
	// delivered — the issuer has no way to tell this handler. See
	// handleForgot for delivering the code another way.
	mux.Handle(ForgotPath, http.HandlerFunc(broker.handleForgot))
	mux.Handle(ResetPath, http.HandlerFunc(broker.handleReset))
}

type loginBroker struct {
	client *devidp.Client
	flow   devidp.FlowConfig
	// sessions keeps sessions server-side (WithSessions); nil keeps the
	// access token in the cookie.
	sessions *session.Manager
	// accounts reads the person's control-plane account for /auth/session
	// (WithAccounts); nil reports none.
	accounts AccountReader
	// sessionSeen is told of each session whose account was read
	// (WithSessionSeen); nil tells nothing.
	sessionSeen  SessionSeen
	logger       *slog.Logger
	devMode      bool
	secureCookie bool
	// selfSignup is whether RegisterPath is served at all: the policy's
	// signup mode when a policy is present, else legacySelfSignup
	// (development, or auth_self_signup).
	selfSignup       bool
	legacySelfSignup bool

	// policy is the LOGIN_POLICY in force (legacy when none was delivered),
	// and methods the handlers for what it turns on; nil under the legacy
	// policy.
	policy  devidp.LoginPolicy
	methods *devidp.SignInRoutes

	// proxyHops is how many trusted reverse proxies append to
	// X-Forwarded-For (devidp.ClientIP). 0 keys rate limits on the
	// connection's peer, which behind a proxy makes every per-IP budget a
	// global one: safe, if blunt.
	proxyHops int

	// appBase is the app's public origin plus any base path, with no trailing
	// slash — the prefix of every link this app emails. Derived from
	// idp_login_uri (the converged "<app>/auth/sign-in"), never from a request
	// header: a Host or Origin the caller controls would let anyone mail a
	// victim a reset link that lands on a site they own.
	appBase string

	passwordRules policyCache

	// identities caches who each session is, for GET /auth/session (see
	// sessionIdentity).
	identities identityCache

	// Reset-flow limits. In process: with N replicas the budgets are N times
	// larger, which is still small (see attemptLimiter).
	forgotByAddress *attemptLimiter
	forgotByIP      *attemptLimiter
	resetByUser     *attemptLimiter
	// resetByIP admits reset attempts per client before any is charged to
	// a user id.
	resetByIP *attemptLimiter
}

// credentials is what the sign-in form posts.
//
// EXPLICIT FIELDS, not a passthrough map. This struct is the reason a
// caller cannot choose which factors get checked — see the file header.
type credentials struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	// TOTP is optional, and only meaningful for an account with TOTP
	// enrolled. It ADDS to the password check rather than replacing it.
	TOTP string `json:"totp,omitempty"`
}

// registration is what the sign-up form posts. Names are optional: the
// issuer needs something for its required profile fields, and asking for a
// surname before someone has signed up is a question most products do not
// want on that form.
type registration struct {
	Email      string `json:"email"`
	Password   string `json:"password"`
	GivenName  string `json:"givenName,omitempty"`
	FamilyName string `json:"familyName,omitempty"`
}

// mountSignInMethods mounts the routes the LOGIN_POLICY turns on, each only
// when it is offered: a declaration this broker did not converge is never
// half-served. Under the legacy policy it mounts nothing.
//
// Drop a line to stop serving a method; wrap a handler to add to it. The
// handlers follow one rule worth keeping if you replace one: every privileged
// call follows a proof (an emailed code, a passkey assertion, a provider
// intent, a validated session) for the same user in the same request.
func (b *loginBroker) mountSignInMethods(mux *devidp.GuardedMux, cfg *config.ApiServerConfig) {
	if !b.policy.Present {
		return
	}
	methods, err := devidp.NewSignInRoutes(devidp.SignInRoutesConfig{
		Client:  b.client,
		Flow:    b.flow,
		Policy:  b.policy,
		AppBase: b.appBase,
		// The identity project, which a signup_role is granted on.
		ProjectID:        cfg.JwtAudience,
		CookiePrefix:     ".",
		SecureCookie:     b.secureCookie,
		Logger:           b.logger,
		TrustedProxyHops: b.proxyHops,
		SignedInRequest: func(w http.ResponseWriter, r *http.Request, tokens devidp.Tokens) (any, error) {
			if err := b.setSession(w, r, tokens); err != nil {
				return nil, err
			}
			return identityFrom(tokens.IDToken), nil
		},
		// The access token the session cookie stands for, "" when none.
		SessionToken: func(r *http.Request) string {
			token, _ := b.accessToken(r)
			return token
		},
		PasswordPolicy: b.passwordPolicy,
		RejectPassword: b.writePasswordRejection,
	})
	if err != nil {
		// Fail CLOSED rather than serve half a policy: password sign-in
		// only, no sign-up, and the verified-email gate kept on. Never the
		// legacy switches — they would open sign-up an invite-only policy
		// closed, and drop the gate a verified-email policy set.
		b.logger.Error("the LOGIN_POLICY sign-in methods are OFF: sign-up is OFF and every session needs a verified address until the policy is fixed", "error", err)
		b.policy, b.selfSignup = devidp.LegacyLoginPolicy(), false
		b.flow.RequireVerifiedEmail = true
		return
	}
	b.methods = methods
	if b.policy.Offers(devidp.MethodPasskey) {
		mux.Handle(PasskeyBeginPath, http.HandlerFunc(methods.HandlePasskeyBegin))
		mux.Handle(PasskeyFinishPath, http.HandlerFunc(methods.HandlePasskeyFinish))
		mux.Handle(PasskeyRegisterBeginPath, http.HandlerFunc(methods.HandlePasskeyRegisterBegin))
		mux.Handle(PasskeyRegisterFinishPath, http.HandlerFunc(methods.HandlePasskeyRegisterFinish))
		mux.Handle(PasskeysPath, http.HandlerFunc(methods.HandlePasskeys))
	}
	if b.policy.Offers(devidp.MethodMagicLink) {
		mux.Handle(MagicRequestPath, http.HandlerFunc(methods.HandleMagicRequest))
		mux.Handle(MagicConsumePath, http.HandlerFunc(methods.HandleMagicConsume))
	}
	if len(b.policy.Social) > 0 {
		mux.Handle(SocialStartPath, http.HandlerFunc(methods.HandleSocialStart))
		mux.Handle(SocialCallbackPath, http.HandlerFunc(methods.HandleSocialCallback))
	}
	// Invitations (owners, declared members, `forge cloud identity invite`)
	// and address verification work under every signup mode.
	mux.Handle(InviteAcceptPath, http.HandlerFunc(methods.HandleInviteAccept))
	mux.Handle(VerifyPath, http.HandlerFunc(methods.HandleVerify))
	mux.Handle(VerifyResendPath, http.HandlerFunc(methods.HandleVerifyResend))
}

// mountHandoff serves the sign-in handoff when redirects (handoff_redirects,
// comma-separated) lists where a handoff may go: loopback
// http://127.0.0.1/<path> (any port), exact https URIs of sibling hosts and
// private-use schemes. Empty is OFF, which is the default.
//
// The desktop app (electron/src/forge-handoff.js) starts a handoff, the person
// approves it on the web app's consent page (/auth/handoff: it reads
// HandoffAuthorizePath and posts HandoffConsentPath), and the app redeems the
// one-time code for a NEW session: a native (loopback) redirect gets an fs_
// session id, which the app keeps in its main process's cookie jar and sends
// as this broker's session cookie. It needs server-side sessions
// (WithSessions) and the auth_handoffs table.
func (b *loginBroker) mountHandoff(mux *devidp.GuardedMux, redirects string) {
	allowed := devidp.SplitHandoffRedirects(redirects)
	if len(allowed) == 0 {
		return
	}
	if b.sessions == nil {
		b.logger.Error("handoff_redirects is set but sessions are not kept server-side (WithSessions): the sign-in handoff is OFF")
		return
	}
	store, ok := b.sessions.Store().(session.HandoffStore)
	if !ok {
		b.logger.Error("the session store keeps no handoffs (session.HandoffStore): the sign-in handoff is OFF")
		return
	}
	routes, err := devidp.NewHandoffRoutes(devidp.HandoffConfig{
		Client:           b.client,
		Flow:             b.flow,
		Sessions:         b.sessions,
		Store:            store,
		AppBase:          b.appBase,
		Redirects:        allowed,
		TrustedProxyHops: b.proxyHops,
		Logger:           b.logger,
		// The approving session: this browser's session cookie.
		PrimarySession: func(r *http.Request) string {
			c, err := r.Cookie(b.sessionCookie())
			if err != nil || !session.IsID(c.Value) {
				return ""
			}
			return c.Value
		},
		// An https redeem signs the redeeming host's browser in, exactly
		// as a sign-in here does.
		SignedIn: func(w http.ResponseWriter, r *http.Request, issued session.Issued) error {
			b.endPreviousSession(r)
			b.writeSessionCookie(w, issued.ID, int(time.Until(issued.ExpiresAt).Seconds()))
			return nil
		},
	})
	if err != nil {
		// An allowlist entry that is not exact (a wildcard, http off
		// loopback, …) turns the whole handoff off rather than serve part.
		b.logger.Error("handoff_redirects is unusable: the sign-in handoff is OFF", "error", err)
		return
	}
	mux.Handle(HandoffStartPath, http.HandlerFunc(routes.HandleStart))
	mux.Handle(HandoffAuthorizePath, http.HandlerFunc(routes.HandleAuthorize))
	mux.Handle(HandoffConsentPath, http.HandlerFunc(routes.HandleConsent))
	mux.Handle(HandoffRedeemPath, http.HandlerFunc(routes.HandleRedeem))
}

// identity is the ONLY thing the browser learns about the session: who is
// signed in, for rendering. Never a token.
//
// Name is the best display name the issuer has: `name`, else given and
// family name, else `preferred_username` when it is not just the address
// again. Picture is the `picture` claim, http(s) only. The header's user
// menu renders Name and Email and falls back to Subject only when both are
// empty.
type identity struct {
	Authenticated bool   `json:"authenticated"`
	Email         string `json:"email,omitempty"`
	Name          string `json:"name,omitempty"`
	Picture       string `json:"picture,omitempty"`
	Subject       string `json:"subject,omitempty"`
	// Account is the person's control-plane account (WithAccounts), what
	// onboarding decides from; absent without a control plane, or while it
	// cannot be read.
	Account *sessionAccount `json:"account,omitempty"`
}

// sessionAccount is the control-plane account /auth/session reports: the
// fields the web app's onboarding reads (its current user), in the shape
// control-plane's UserService.GetCurrentUser gives them. created_at is the
// account's, not the identity's: an imported user's identity record is as
// old as the import (design-auth-swap R2).
type sessionAccount struct {
	ID                  string `json:"id"`
	Email               string `json:"email,omitempty"`
	Name                string `json:"name,omitempty"`
	CreatedAt           string `json:"created_at,omitempty"`
	OnboardingCompleted bool   `json:"onboarding_completed"`
}

// AccountReader reads the control-plane account of the person token signs
// in.
type AccountReader func(ctx context.Context, token string) (*controlplane.Account, error)

// WithAccounts makes /auth/session report the signed-in person's
// control-plane account beside the identity's claims.
func WithAccounts(read AccountReader) BrokerOption {
	return func(b *loginBroker) { b.accounts = read }
}

// SessionSeen is told of each /auth/session whose control-plane account was
// read, with ctx bound to the session's person (their user id and a browser
// session credential), the browser's time zone (the `tz` query parameter,
// as the app sends it) and the account. It must return at once:
// signedin.Observer.Seen.
type SessionSeen func(ctx context.Context, userID, timezone string, account signedin.AccountFunc)

// WithSessionSeen makes /auth/session tell seen of each session it reads an
// account for. Only with server-side sessions (WithSessions): then the token
// is the session store's, and the account the control plane verified it for.
func WithSessionSeen(seen SessionSeen) BrokerOption {
	return func(b *loginBroker) { b.sessionSeen = seen }
}

// account is the person's control-plane account, or nil when there is no
// reader or it cannot be read: the session itself is unaffected.
func (b *loginBroker) account(ctx context.Context, token, subject string) *sessionAccount {
	return presentAccount(b.readAccount(ctx, token, subject))
}

// readAccount is the person's control-plane account as the control plane
// answered it, or nil (see account).
func (b *loginBroker) readAccount(ctx context.Context, token, subject string) *controlplane.Account {
	if b.accounts == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, identityLookupTimeout)
	defer cancel()
	a, err := b.accounts(ctx, token)
	if err != nil || a == nil {
		b.logger.DebugContext(ctx, "the control-plane account could not be read; the session reports none", "error", err)
		return nil
	}
	// The control plane answered for the caller its own token proves, and
	// keys the account on that token's subject (its external id; the account
	// id is control-plane's own). An answer naming another subject is not
	// this person's.
	if a.ExternalID != "" && a.ExternalID != subject {
		b.logger.WarnContext(ctx, "the control plane answered for another account; the session reports none")
		return nil
	}
	return a
}

// presentAccount is what /auth/session reports of a: nil for nil.
func presentAccount(a *controlplane.Account) *sessionAccount {
	if a == nil {
		return nil
	}
	out := &sessionAccount{ID: a.ID, Email: a.Email, Name: a.Name, OnboardingCompleted: a.OnboardingCompleted}
	if !a.CreatedAt.IsZero() {
		out.CreatedAt = a.CreatedAt.UTC().Format(time.RFC3339)
	}
	return out
}

// noteSessionSeen tells sessionSeen of a session whose account was read.
func (b *loginBroker) noteSessionSeen(r *http.Request, id identity, a *controlplane.Account) {
	if b.sessionSeen == nil || b.sessions == nil || a == nil || id.Subject == "" || a.ExternalID != id.Subject {
		return
	}
	ctx := auth.WithCredential(auth.WithUser(r.Context(), id.Subject, "", id.Email), auth.CredentialBrowserSession)
	b.sessionSeen(ctx, id.Subject, r.URL.Query().Get("tz"), func(context.Context) (*controlplane.Account, error) { return a, nil })
}

func (b *loginBroker) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req credentials
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "malformed request")
		return
	}
	// A LOGIN_POLICY that does not offer passwords refuses them here, not
	// only in the UI: an account that has a password must not sign in with
	// the method the policy excluded. The legacy policy offers passwords.
	if b.refusePassword(w) {
		return
	}

	tokens, err := b.client.SignIn(r.Context(), b.flow, devidp.Credentials{
		LoginName: strings.TrimSpace(req.Email),
		Password:  req.Password,
		TOTP:      strings.TrimSpace(req.TOTP),
	})
	if errors.Is(err, devidp.ErrEmailUnverified) {
		// The password was RIGHT, so saying so leaks nothing: only someone
		// holding it gets here. The screen offers to resend the link.
		writeAuthJSON(w, http.StatusForbidden, map[string]string{
			"error": "Confirm your email address first: use the link we sent, or ask for a new one.",
			"code":  "email_unverified",
		})
		return
	}
	if err != nil {
		// The issuer's message names precisely what it rejected — a bad
		// password, a locked account, a missing second factor — and is
		// logged in full. The BROWSER gets a generic answer: a login form
		// that distinguishes "no such user" from "wrong password" is a
		// user-enumeration oracle.
		b.logger.WarnContext(r.Context(), "sign-in rejected", "email", req.Email, "error", err)
		writeAuthError(w, http.StatusUnauthorized, "Those credentials were not accepted.")
		return
	}

	if err := b.setSession(w, r, tokens); err != nil {
		b.sessionUnavailable(w, r, err)
		return
	}
	writeAuthJSON(w, http.StatusOK, identityFrom(tokens.IDToken))
}

// refusePassword answers 403 method_not_offered, and reports true, when the
// LOGIN_POLICY in force excludes passwords. Every route that authenticates
// with a password, or sets one, calls it: /auth/login, and /auth/forgot and
// /auth/reset, whose reset signs the person in with the password it just set.
// Guarding only /auth/login would leave reset as a password sign-in the
// policy excluded. The legacy policy offers passwords.
func (b *loginBroker) refusePassword(w http.ResponseWriter) bool {
	if !b.policy.Present || b.policy.Offers(devidp.MethodPassword) {
		return false
	}
	writeAuthJSON(w, http.StatusForbidden, map[string]string{
		"error": "That sign-in method is not offered here.",
		"code":  devidp.CodeMethodNotOffered,
	})
	return true
}

// handleOptions reports which optional sign-in routes are served, so the
// screen offers only what will work rather than a button that answers 404.
//
// UNAUTHENTICATED, like the password policy: whether sign-up is open is
// something anyone could learn by trying it.
//
// It also lists the sign-in methods, social buttons and whether mail is
// delivered, so the screen offers passkeys, "email me a link" and "continue
// with Google" only where they work.
func (b *loginBroker) handleOptions(w http.ResponseWriter, _ *http.Request) {
	opts := devidp.OptionsFor(b.policy, b.selfSignup)
	opts.SelfSignup = b.selfSignup
	writeAuthJSON(w, http.StatusOK, opts)
}

// handleRegister creates an account and signs it in. Mounted only when
// selfSignup is set — see RegisterLoginBroker.
//
// The new address is UNVERIFIED outside development: the person typed it,
// and nothing has proven it is theirs. The session this hands back is
// therefore proof of a password, not of an address.
//
// Under a LOGIN_POLICY (open or domain sign-up) the policy's handler answers
// instead: the account is created unverified, a verification link is mailed,
// and NO session is issued until the address is proven.
func (b *loginBroker) handleRegister(w http.ResponseWriter, r *http.Request) {
	if b.methods != nil {
		b.methods.HandleRegister(w, r)
		return
	}
	var req registration
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "malformed request")
		return
	}

	tokens, err := b.client.SignUp(r.Context(), b.flow, devidp.Registration{
		Email:         strings.TrimSpace(req.Email),
		Password:      req.Password,
		GivenName:     req.GivenName,
		FamilyName:    req.FamilyName,
		EmailVerified: b.devMode,
	})
	if err != nil {
		// Unlike sign-in, the reason IS surfaced: "that address is already
		// registered" and "the password needs a symbol" are things the
		// person filling in the form must read to fix it, and neither
		// leaks anything a sign-up form does not already reveal by
		// accepting or rejecting the address.
		//
		// The issuer's own error is logged in full, here and only here: the
		// browser gets a sentence, and "could not be created" names no cause.
		b.logger.WarnContext(r.Context(), "registration rejected", "email", req.Email, "error", err)
		var policyErr *devidp.PasswordPolicyError
		if errors.As(err, &policyErr) {
			b.writePasswordRejection(r.Context(), w, req.Password, policyErr)
			return
		}
		if errors.Is(err, devidp.ErrSignInAfterSignUp) {
			// The account EXISTS; only the sign-in after it failed. Saying
			// "could not be created" would send the person back to sign up,
			// where the address is now "already registered".
			writeAuthJSON(w, http.StatusBadGateway, map[string]string{
				"error": "Your account was created, but signing you in failed. Sign in with the password you chose.",
				"code":  "signed_up_not_signed_in",
			})
			return
		}
		writeAuthError(w, http.StatusBadRequest, registrationMessage(err))
		return
	}
	b.logger.InfoContext(r.Context(), "account created", "email", req.Email)

	if err := b.setSession(w, r, tokens); err != nil {
		b.sessionUnavailable(w, r, err)
		return
	}
	writeAuthJSON(w, http.StatusOK, identityFrom(tokens.IDToken))
}

// handleSession reports whether this browser has a session, for rendering.
//
// It exists so the app can decide what to show without reading a cookie it
// deliberately cannot read. The answer is an identity, never a token.
func (b *loginBroker) handleSession(w http.ResponseWriter, r *http.Request) {
	token, err := b.accessToken(r)
	native := false
	var nativeSubject string
	// Preserve cookie precedence, including an invalid cookie: a bearer must
	// never change which identity an existing browser request observes.
	if _, cookieErr := r.Cookie(b.sessionCookie()); cookieErr != nil && err == nil {
		native = true
		token, nativeSubject, err = b.nativeSessionToken(r)
	}
	if errors.Is(err, session.ErrNoSession) && !native {
		// The session ended (expired, revoked, signed out elsewhere): drop
		// the cookie that names it.
		b.clearSessionCookie(w)
	}
	if err != nil && !errors.Is(err, session.ErrNoSession) {
		// The store or the issuer is unreachable. The session may be fine,
		// so it is not cleared; the screen renders signed out until it is
		// reachable again.
		b.logger.ErrorContext(r.Context(), "the session could not be read", "error", err)
		writeAuthError(w, http.StatusServiceUnavailable, "Sign-in is unavailable right now. Please try again.")
		return
	}
	if token == "" {
		writeAuthJSON(w, http.StatusOK, identity{Authenticated: false})
		return
	}
	id := b.sessionIdentity(r.Context(), token)
	if native && (!id.Authenticated || id.Subject == "" || id.Subject != nativeSubject) {
		writeAuthJSON(w, http.StatusOK, identity{Authenticated: false})
		return
	}
	if id.Authenticated {
		a := b.readAccount(r.Context(), token, id.Subject)
		id.Account = presentAccount(a)
		if !native {
			b.noteSessionSeen(r, id, a)
		}
	}
	writeAuthJSON(w, http.StatusOK, id)
}

// nativeSessionToken accepts only server-issued native handoffs. Forge seals
// ChannelHandoff on every handoff and sets Approver only on native redeems;
// browser handoffs and ordinary browser sessions are not bearer credentials
// for this endpoint. Info checks the store even when AccessToken is cached.
func (b *loginBroker) nativeSessionToken(r *http.Request) (string, string, error) {
	id, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || b.sessions == nil || !session.IsID(id) {
		return "", "", nil
	}
	info, err := b.sessions.Info(r.Context(), id)
	if err != nil {
		return "", "", err
	}
	if info.Channel != session.ChannelHandoff || info.Approver == "" || info.Subject == "" {
		return "", "", nil
	}
	token, err := b.sessions.AccessToken(r.Context(), id)
	return token, info.Subject, err
}

// accessToken is the access token the request's session cookie stands for:
// the cookie's own value, or — when it holds a server-side session id — the
// token that session holds, renewed first if it is about to expire. "" with
// no error is no cookie; session.ErrNoSession is a session that has ended.
func (b *loginBroker) accessToken(r *http.Request) (string, error) {
	cookie, err := r.Cookie(b.sessionCookie())
	if err != nil || cookie.Value == "" {
		return "", nil
	}
	if b.sessions == nil {
		return cookie.Value, nil
	}
	if !session.IsID(cookie.Value) {
		// With server-side sessions the cookie holds a session id and
		// nothing else: anything else in it (a token replayed as the cookie,
		// one from before the switch) is no session, so /auth/session
		// reports signed out and clears it — as the API's authenticator
		// refuses it (auth.Authenticator.CheckChannel).
		return "", session.ErrNoSession
	}
	return b.sessions.AccessToken(r.Context(), cookie.Value)
}

// sessionIdentity is who the session's access token belongs to, with the
// name and address filled from the issuer's userinfo endpoint when the token
// does not carry them.
//
// ── Why the lookup ─────────────────────────────────────────────────────
//
// The cookie holds the ACCESS token, and Zitadel's access tokens carry a
// subject, an audience and roles but no `email` or `name`: those are profile
// claims, served at userinfo. Decoding the cookie alone gives the UI nothing
// but a numeric subject id to show.
//
// ── Why it is safe ─────────────────────────────────────────────────────
//
// Userinfo is asked WITH the token, so the issuer validates it and answers
// for the token's own holder; a forged or expired cookie gets an error and
// keeps the decoded claims it brought, exactly what it got before. The answer
// is cached under a hash of the whole token, never under the subject, so a
// forged token naming someone else's subject never reads their entry. A
// failed lookup is remembered for identityRetry, so an unreachable issuer
// costs one request per session per interval, not one per page load.
func (b *loginBroker) sessionIdentity(ctx context.Context, token string) identity {
	claims, ok := presentationClaimsFrom(token)
	if !ok {
		return identity{Authenticated: false}
	}
	id := claims.identity()
	if id.Email != "" && id.Name != "" {
		return id
	}
	now := time.Now()
	expires := now.Add(identityTTL)
	if claims.Exp > 0 {
		exp := time.Unix(claims.Exp, 0)
		if !now.Before(exp) {
			// Expired: the next RPC is a 401 whatever this says.
			return id
		}
		if exp.Before(expires) {
			expires = exp
		}
	}
	key := sha256.Sum256([]byte(token))
	if cached, ok := b.identities.get(key, now); ok {
		return cached
	}

	lookupCtx, cancel := context.WithTimeout(ctx, identityLookupTimeout)
	defer cancel()
	info, err := b.client.UserInfo(lookupCtx, token)
	if err == nil && info.Subject != claims.Sub {
		err = errors.New("userinfo answered for a different subject")
	}
	if err != nil {
		b.logger.DebugContext(ctx, "userinfo lookup failed; the session shows the token's own claims", "error", err)
		b.identities.put(key, id, now.Add(identityRetry))
		return id
	}
	id = presentationClaims{
		Sub:               claims.Sub,
		Email:             firstNonEmpty(claims.Email, info.Email),
		Name:              firstNonEmpty(claims.Name, info.Name),
		GivenName:         firstNonEmpty(claims.GivenName, info.GivenName),
		FamilyName:        firstNonEmpty(claims.FamilyName, info.FamilyName),
		PreferredUsername: firstNonEmpty(claims.PreferredUsername, info.PreferredUsername),
		Picture:           firstNonEmpty(claims.Picture, info.Picture),
	}.identity()
	b.identities.put(key, id, expires)
	return id
}

const (
	// identityTTL is how long a session's userinfo answer is reused: a
	// renamed account shows its new name within this long.
	identityTTL = 5 * time.Minute
	// identityRetry is how long a failed lookup is remembered.
	identityRetry = 30 * time.Second
	// identityLookupTimeout bounds one userinfo request.
	identityLookupTimeout = 3 * time.Second
	// identityMaxEntries bounds the cache; past it the cache starts over.
	identityMaxEntries = 10000
)

// identityCache holds userinfo answers, keyed by a hash of the access token.
type identityCache struct {
	mu      sync.Mutex
	entries map[[sha256.Size]byte]identityEntry
}

type identityEntry struct {
	id      identity
	expires time.Time
}

func (c *identityCache) get(key [sha256.Size]byte, now time.Time) (identity, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || !now.Before(e.expires) {
		return identity{}, false
	}
	return e.id, true
}

func (c *identityCache) put(key [sha256.Size]byte, id identity, expires time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil || len(c.entries) >= identityMaxEntries {
		c.entries = map[[sha256.Size]byte]identityEntry{}
	}
	c.entries[key] = identityEntry{id: id, expires: expires}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

func (b *loginBroker) handleLogout(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	subject := ""
	presented, found := "", false
	if c, err := r.Cookie(b.sessionCookie()); err == nil {
		presented, found = c.Value, true
	} else if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && session.IsID(bearer) {
		// A native client signed in by a handoff may hold its session as a
		// bearer credential, not a cookie: it signs out the same way.
		presented, found = bearer, true
	}
	if found {
		if b.sessions != nil && session.IsID(presented) {
			// Sign-out is a DELETE: the session stops working on the next
			// request (on another replica, within its cache TTL), and the
			// refresh token it held is revoked at the issuer, so no copy
			// of it can mint access tokens either.
			tokens, info, err := b.sessions.Revoke(ctx, presented)
			switch {
			case err == nil:
				subject = info.Subject
				b.revokeAtIssuer(ctx, tokens)
			case !errors.Is(err, session.ErrNoSession):
				// The browser still forgets the cookie below; the stored
				// session ends at its idle or absolute expiry.
				b.logger.ErrorContext(ctx, "sign-out could not delete the session", "error", err)
			}
		} else if claims, ok := presentationClaimsFrom(presented); ok {
			// An access-token cookie: whom it was for, presentation-only
			// (as identityFrom).
			subject = claims.Sub
		}
	}
	// auth_signed_out, the one auth event devidp cannot see. No count
	// depends on it; product_events = False in the env switches it off with
	// forge's other automatic events.
	if subject != "" && observe.AutoProductEvents() {
		observe.TrackAuth(ctx, observe.AuthSignedOut, subject, observe.WithProvider(observe.AuthProviderForge))
	}
	b.clearSessionCookie(w)
	writeAuthJSON(w, http.StatusOK, identity{Authenticated: false})
}

// revokeAtIssuer revokes a signed-out session's refresh token (RFC 7009).
// Best effort, bounded, and detached from the request: the session is already
// gone, and the browser's sign-out must not wait on, or fail with, the issuer.
func (b *loginBroker) revokeAtIssuer(ctx context.Context, tokens session.Tokens) {
	if tokens.RefreshToken == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := b.client.RevokeToken(ctx, b.flow, tokens.RefreshToken, "refresh_token"); err != nil {
		b.logger.DebugContext(ctx, "sign-out: the issuer did not revoke the refresh token", "error", err)
	}
}

// clearSessionCookie tells the browser to forget the session cookie.
func (b *loginBroker) clearSessionCookie(w http.ResponseWriter) {
	//nolint:gosec // G124: HttpOnly and SameSite are set; Secure is off only in local development (plain http)
	http.SetCookie(w, &http.Cookie{
		Name:     b.sessionCookie(),
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   b.secureCookie,
		SameSite: http.SameSiteLaxMode,
	})
}

// setSession signs the browser in with tokens: an HttpOnly cookie holding
// a server-side session id (WithSessions), or the access token itself.
//
// WITH SESSIONS the tokens stay on the server (forge/pkg/session): the store
// holds them sealed under a key derived from the id, renews the access token
// before it expires, and ends the session after Lifetime, or IdleTimeout
// unused (see NewSessions in providers.go). The cookie lives as long as the
// session may. A session the request already carried is ended first, so a
// sign-in never leaves the previous one behind.
//
// WITHOUT, the cookie expires exactly when the access token does and the
// refresh token is discarded: the person signs in again every token lifetime.
func (b *loginBroker) setSession(w http.ResponseWriter, r *http.Request, tokens devidp.Tokens) error {
	value, maxAge := tokens.AccessToken, tokens.ExpiresIn
	if maxAge <= 0 {
		maxAge = int(time.Hour.Seconds())
	}
	if b.sessions != nil {
		subject := identityFrom(tokens.IDToken).Subject
		if subject == "" {
			subject = identityFrom(tokens.AccessToken).Subject
		}
		// The issuer session the sign-in finalized is sealed with the
		// tokens (devidp.SessionTokens); its id is kept as a reference, and
		// it is what lets a handoff mint this person a second token set.
		issued, err := b.sessions.Create(r.Context(), devidp.SessionTokens(tokens, time.Now()),
			session.Meta{Subject: subject, UserAgent: r.UserAgent(), IssuerSession: tokens.IssuerSession.ID})
		if err != nil {
			return err
		}
		b.endPreviousSession(r)
		value, maxAge = issued.ID, int(time.Until(issued.ExpiresAt).Seconds())
	}
	b.writeSessionCookie(w, value, maxAge)
	return nil
}

// endPreviousSession ends the server-side session the request's cookie
// names, if any: a new sign-in never leaves the previous one behind.
func (b *loginBroker) endPreviousSession(r *http.Request) {
	if old, err := r.Cookie(b.sessionCookie()); err == nil && session.IsID(old.Value) {
		if prev, _, err := b.sessions.Revoke(r.Context(), old.Value); err == nil {
			b.revokeAtIssuer(r.Context(), prev)
		}
	}
}

// writeSessionCookie sets the session cookie to value for maxAge seconds.
func (b *loginBroker) writeSessionCookie(w http.ResponseWriter, value string, maxAge int) {
	//nolint:gosec // G124: HttpOnly and SameSite are set; Secure is off only in local development (plain http)
	http.SetCookie(w, &http.Cookie{
		// Host-only: no Domain, ever, so the cookie goes to this host
		// alone; __Host- prefixed when Secure (sessionCookie).
		Name:  b.sessionCookie(),
		Value: value,
		Path:  "/",
		// HttpOnly is the whole point — see SessionCookieName.
		HttpOnly: true,
		Secure:   b.secureCookie,
		// Lax, not Strict: Strict withholds the cookie on a top-level
		// navigation FROM another site, so following a link into the app
		// would show a signed-out page to a signed-in user.
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	})
}

// sessionUnavailable answers a sign-in whose credentials were right but whose
// session could not be stored: no cookie, and a sentence the screen shows.
func (b *loginBroker) sessionUnavailable(w http.ResponseWriter, r *http.Request, err error) {
	b.logger.ErrorContext(r.Context(), "the session could not be stored", "error", err)
	writeAuthError(w, http.StatusBadGateway, "Sign-in is unavailable right now. Please try again.")
}

// sessionScopes is what a sign-in asks for when its session is kept
// server-side: oidc_scopes (comma-separated) with offline_access added,
// since a refresh token is what lets the session outlive its access token.
func sessionScopes(configured string) []string {
	scopes := []string{}
	for _, s := range strings.Split(configured, ",") {
		if s = strings.TrimSpace(s); s != "" {
			scopes = append(scopes, s)
		}
	}
	if len(scopes) == 0 {
		scopes = []string{"openid", "profile", "email"}
	}
	for _, s := range scopes {
		if s == "offline_access" {
			return scopes
		}
	}
	return append(scopes, "offline_access")
}

// identityFrom decodes the claims a UI needs from a JWT.
//
// PRESENTATION ONLY, and NOT signature-verified here. That is safe because
// this value decides what to SHOW, never what is ALLOWED: every RPC still
// validates the same token's signature against the issuer's JWKS. The
// token was also just received from the issuer over TLS by this process,
// not supplied by a caller.
func identityFrom(token string) identity {
	claims, ok := presentationClaimsFrom(token)
	if !ok {
		return identity{Authenticated: false}
	}
	return claims.identity()
}

// presentationClaims are the claims an identity is built from, as a JWT or
// the userinfo endpoint spells them.
type presentationClaims struct {
	Sub               string `json:"sub"`
	Email             string `json:"email"`
	Name              string `json:"name"`
	GivenName         string `json:"given_name"`
	FamilyName        string `json:"family_name"`
	PreferredUsername string `json:"preferred_username"`
	Picture           string `json:"picture"`
	Exp               int64  `json:"exp"`
}

// presentationClaimsFrom decodes a JWT's claims WITHOUT verifying it — see
// identityFrom for why that is safe here.
func presentationClaimsFrom(token string) (presentationClaims, bool) {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return presentationClaims{}, false
	}
	raw, err := decodeSegment(parts[1])
	if err != nil {
		return presentationClaims{}, false
	}
	var claims presentationClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return presentationClaims{}, false
	}
	return claims, true
}

func (c presentationClaims) identity() identity {
	email := strings.TrimSpace(c.Email)
	name := firstNonEmpty(c.Name, strings.TrimSpace(c.GivenName)+" "+strings.TrimSpace(c.FamilyName))
	if name == "" && !strings.EqualFold(strings.TrimSpace(c.PreferredUsername), email) {
		// Zitadel's preferred_username is the login name, usually the
		// address itself; only a different one is worth showing as a name.
		name = strings.TrimSpace(c.PreferredUsername)
	}
	return identity{
		Authenticated: true,
		Email:         email,
		Name:          name,
		Picture:       pictureURL(c.Picture),
		Subject:       c.Sub,
	}
}

// pictureURL keeps a `picture` claim only when it is an absolute http(s) URL:
// it lands in an <img src>, and nothing else belongs there.
func pictureURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return ""
	}
	return u.String()
}

func writeAuthJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	// No caching, ever: these responses describe a session.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeAuthError(w http.ResponseWriter, status int, message string) {
	writeAuthJSON(w, status, map[string]string{"error": message})
}

// registrationMessage turns a non-password rejection into something a person
// can act on. A rejected PASSWORD never reaches here: the caller answers it
// with writePasswordRejection, which names the unmet rules.
func registrationMessage(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "already exists"), strings.Contains(msg, "AlreadyExists"):
		return "That email address is already registered."
	default:
		return "That account could not be created."
	}
}

// passwordRejection is the body of a 400 caused by the password alone.
//
// `unmet` is the machine-readable half the forms render as a checklist;
// `error` is the same thing as a sentence for a client that only reads that.
// Both come from the ISSUER's policy, which stays the authority — the
// browser's own checks while typing are guidance.
type passwordRejection struct {
	Error string                `json:"error"`
	Code  string                `json:"code"`
	Unmet []devidp.PasswordRule `json:"unmet"`
	Rules devidp.PasswordPolicy `json:"policy"`
}

// writePasswordRejection answers a password the issuer refused, naming every
// rule it breaks.
//
// The issuer reports only the FIRST broken rule ("Password is too short"). The
// policy is read and evaluated here so the person learns all of them at once,
// rather than fixing one and meeting the next. If the policy cannot be read,
// or the password breaks none of the rules this file knows (a rule a newer
// issuer added), the issuer's own reason is the answer: still specific, just
// not a checklist.
func (b *loginBroker) writePasswordRejection(ctx context.Context, w http.ResponseWriter, password string, rejected *devidp.PasswordPolicyError) {
	policy, perr := b.passwordPolicy(ctx)
	var unmet []devidp.PasswordRule
	if perr == nil {
		unmet = policy.Unmet(password)
	}
	if len(unmet) == 0 && rejected.Rule != "" {
		unmet = []devidp.PasswordRule{rejected.Rule}
	}

	message := "That password was not accepted: " + rejected.Reason + "."
	if perr == nil && len(unmet) > 0 {
		message = "That password needs " + policy.Describe(unmet) + "."
	}
	writeAuthJSON(w, http.StatusBadRequest, passwordRejection{
		Error: message, Code: "password_policy", Unmet: unmet, Rules: policy,
	})
}

// ── Password policy ────────────────────────────────────────────────────

// policyTTL is how long the issuer's password policy is reused. Short enough
// that an operator changing the policy is reflected within a minute, long
// enough that a public, unauthenticated endpoint cannot be turned into a
// stream of calls to the issuer.
const policyTTL = time.Minute

// policyCache holds the last policy read and when it expires. A failed read
// is not cached, so the next request retries. An issuer that does not serve
// its policy at all (unavailable) is cached like a policy: asking again within
// the minute would get the same 404.
type policyCache struct {
	mu          sync.Mutex
	policy      devidp.PasswordPolicy
	unavailable bool
	expires     time.Time
}

// passwordPolicy returns the issuer's password-complexity policy, cached for
// policyTTL. Concurrent callers on a cold cache each wait on the one lock
// rather than each calling the issuer.
//
// The LOGIN_POLICY's password rules come first: a hosted instance's gateway
// does not route the Settings API, and the delivered document carries the
// rules as last converged. Without them the Settings API is asked (the dev
// IdP serves it), and without that the answer is "unavailable" (204).
func (b *loginBroker) passwordPolicy(ctx context.Context) (devidp.PasswordPolicy, error) {
	if p, ok := b.policy.PasswordPolicy(); ok {
		return p, nil
	}
	b.passwordRules.mu.Lock()
	defer b.passwordRules.mu.Unlock()
	if time.Now().Before(b.passwordRules.expires) {
		if b.passwordRules.unavailable {
			return devidp.PasswordPolicy{}, devidp.ErrPasswordPolicyUnavailable
		}
		return b.passwordRules.policy, nil
	}
	p, err := b.client.PasswordPolicy(ctx)
	if errors.Is(err, devidp.ErrPasswordPolicyUnavailable) {
		b.passwordRules.policy, b.passwordRules.unavailable, b.passwordRules.expires = devidp.PasswordPolicy{}, true, time.Now().Add(policyTTL)
		return devidp.PasswordPolicy{}, err
	}
	if err != nil {
		return devidp.PasswordPolicy{}, err
	}
	b.passwordRules.policy, b.passwordRules.unavailable, b.passwordRules.expires = p, false, time.Now().Add(policyTTL)
	return p, nil
}

// handlePasswordPolicy serves what a password must contain.
//
// UNAUTHENTICATED, because the sign-up form needs it before anyone has an
// account. It discloses nothing a failed sign-up would not: the same rules
// come back in the rejection. It is cacheable by the browser for the length of
// the server's own cache, and it is GUIDANCE — the issuer enforces the policy
// when the password is set.
//
// 204 means "no checklist": the issuer does not serve its policy (a hosted
// identity instance's gateway routes only the sign-in APIs and answers 404 for
// the Settings API). That is how a hosted instance is built, not a fault, so it
// logs at DEBUG; the forms work without the checklist and the issuer still
// enforces its rules. A read that FAILED is a 502, logged as a warning: the
// forms still work, so nothing is broken for the person signing up.
func (b *loginBroker) handlePasswordPolicy(w http.ResponseWriter, r *http.Request) {
	policy, err := b.passwordPolicy(r.Context())
	switch {
	case errors.Is(err, devidp.ErrPasswordPolicyUnavailable):
		b.logger.DebugContext(r.Context(), "password policy not served by the identity provider; no checklist", "error", err)
		w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d", int(policyTTL.Seconds())))
		w.WriteHeader(http.StatusNoContent)
		return
	case err != nil:
		b.logger.WarnContext(r.Context(), "password policy could not be read", "error", err)
		writeAuthError(w, http.StatusBadGateway, "The password requirements could not be loaded right now.")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d", int(policyTTL.Seconds())))
	_ = json.NewEncoder(w).Encode(policy)
}

// ── Self-serve password reset ──────────────────────────────────────────

// forgotRequest is what the "forgot password" form posts. Just an address.
type forgotRequest struct {
	Email string `json:"email"`
}

// resetRequest is what the reset form posts. Typed fields, never a forwarded
// body: this is one dropped field away from "set anyone's password" — see
// devidp.ResetPassword.
type resetRequest struct {
	UserID   string `json:"userID"`
	Code     string `json:"code"`
	Password string `json:"password"`
}

// What the browser is told after a reset request. The same sentence whether or
// not the address has an account, and whether or not the issuer can mail: a
// reset form that answers differently is an account-enumeration oracle.
const (
	forgotAccepted = "If that address has an account, a reset link is on its way."
	forgotBusy     = "Too many reset requests. Please wait a while before trying again."

	resetFieldsRequired = "A reset link, a code and a new password are all required."
	resetCodeRejected   = "That reset link is not valid. Reset links are single-use and expire; request a new one."
	resetTooMany        = "Too many attempts with that reset link. Please wait an hour, or request a new one."
	resetUnavailable    = "The password could not be reset right now. Please try again."
)

// handleForgot requests a password-reset email.
//
// ── WHEN NO EMAIL ARRIVES ───────────────────────────────────────────────
//
// This asks the issuer to mail the link. The issuer mails only when its
// instance has an SMTP provider, which a customer instance has only if the
// environment declares `smtp` (forge.ManagedIdentity.smtp). Without it this
// handler still answers "if that address has an account, a link is on its
// way", because that is all it can truthfully say: the issuer accepts the
// request and delivers nothing, and does not report that to the caller.
//
// To deliver the code WITHOUT the issuer's mail — your own mailer, an SMS, a
// support console — replace the SendPasswordResetLink call below with
//
//	code, err := b.client.MintPasswordResetCode(ctx, user.ID)
//	// …send b.appBase+"/auth/reset?userID="+user.ID+"&code="+code to the
//	// ADDRESS ON FILE, through a channel only its owner can read.
//
// and NEVER put the code in this response. It is the credential: returning it
// to whoever typed the address turns "forgot password" into "take over any
// account". The rate limits below still apply, and still matter more: a
// handler that mints codes on request lets anyone make the account owner's
// inbox their problem.
//
// ── Limits ──────────────────────────────────────────────────────────────
//
// Per address AND per client IP, in process. The per-address budget stops one
// person's inbox being flooded; the per-IP budget stops one client sweeping
// addresses. Both are charged BEFORE the account lookup and whether or not the
// address exists, so exhausting a budget tells a guesser nothing.
func (b *loginBroker) handleForgot(w http.ResponseWriter, r *http.Request) {
	// No password to reset under a policy that excludes them: the same
	// answer for every address, so it says nothing about any account.
	if b.refusePassword(w) {
		return
	}
	var req forgotRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "malformed request")
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" || !strings.Contains(email, "@") {
		writeAuthError(w, http.StatusBadRequest, "Enter the email address of your account.")
		return
	}

	ctx := r.Context()
	if !b.forgotByIP.reserve(devidp.ClientKey(r, b.proxyHops)) || !b.forgotByAddress.reserve(email) {
		b.logger.WarnContext(ctx, "password reset request refused: rate limited")
		writeAuthError(w, http.StatusTooManyRequests, forgotBusy)
		return
	}

	// Everything past this point answers the same way. The address is never
	// logged — it is personal data; the user id identifies an account that
	// exists.
	user, err := b.client.FindUserByEmail(ctx, email)
	switch {
	case errors.Is(err, devidp.ErrUserNotFound):
		b.logger.InfoContext(ctx, "password reset requested for an address with no single account")
	case err != nil:
		b.logger.ErrorContext(ctx, "password reset: user lookup failed", "error", err)
	default:
		// The link points at THIS app's reset page. {{.UserID}}, {{.Code}} and
		// {{.OrgID}} are the issuer's placeholders, filled when it sends.
		template := ""
		if b.appBase != "" {
			template = b.appBase + "/auth/reset?userID={{.UserID}}&code={{.Code}}&orgID={{.OrgID}}"
		}
		// The issuer mails the link, in development too: the dev stack's
		// identity sends to mailpit (deploy/kcl/dev/main.k). A reset code is
		// an account-takeover credential, so it is never written to a log.
		if err := b.client.SendPasswordResetLink(ctx, user.ID, template); err != nil {
			b.logger.ErrorContext(ctx, "password reset: the issuer refused the request", "user_id", user.ID, "error", err)
		} else {
			b.logger.InfoContext(ctx, "password reset link requested", "user_id", user.ID)
		}
	}
	writeAuthJSON(w, http.StatusAccepted, map[string]string{"message": forgotAccepted})
}

// handleReset redeems a reset code for a new password and signs the person in.
//
// ── THE ONE THING NOT TO CHANGE CARELESSLY ──────────────────────────────
//
// The broker's credential can set ANY user's password with no code at all, so
// this handler is one dropped field away from "set anyone's password":
//
//  1. An empty code is refused here, and again in devidp.ResetPassword,
//     before any call reaches the issuer.
//  2. The request is built from typed fields, never a forwarded body.
//  3. The issuer never burns a code on failed guesses, so a six-character code
//     is a brute-force target. resetByUser caps guesses per account; once
//     spent, even the right code is refused until the window passes.
//  4. A wrong, expired and used code are one indistinguishable answer.
func (b *loginBroker) handleReset(w http.ResponseWriter, r *http.Request) {
	// A reset sets a password and signs in with it, so a policy that
	// excludes passwords refuses it before the code is judged or charged.
	if b.refusePassword(w) {
		return
	}
	var req resetRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		writeAuthError(w, http.StatusBadRequest, "malformed request")
		return
	}
	userID := strings.TrimSpace(req.UserID)
	code := strings.TrimSpace(req.Code)
	if userID == "" || code == "" || req.Password == "" {
		writeAuthError(w, http.StatusBadRequest, resetFieldsRequired)
		return
	}

	ctx := r.Context()
	// Per-client admission first, so one client cannot charge invented user
	// ids until the per-user table is full.
	if !b.resetByIP.reserve(devidp.ClientKey(r, b.proxyHops)) {
		writeAuthError(w, http.StatusTooManyRequests, resetTooMany)
		return
	}
	if !b.resetByUser.reserve(userID) {
		b.logger.WarnContext(ctx, "password reset refused: attempt budget spent", "user_id", userID)
		writeAuthError(w, http.StatusTooManyRequests, resetTooMany)
		return
	}

	err := b.client.ResetPassword(ctx, devidp.PasswordReset{UserID: userID, Code: code, NewPassword: req.Password})
	var policyErr *devidp.PasswordPolicyError
	switch {
	case err == nil:
		b.resetByUser.forget(userID)
	case errors.As(err, &policyErr):
		// The code was RIGHT — only the password was refused, and the code
		// stays valid (verified). That attempt tested nothing an attacker
		// could use, so it is handed back.
		b.resetByUser.refund(userID)
		b.writePasswordRejection(ctx, w, req.Password, policyErr)
		return
	case errors.Is(err, devidp.ErrInvalidResetCode):
		b.logger.WarnContext(ctx, "password reset rejected: bad code", "user_id", userID, "error", err)
		if b.resetByUser.spent(userID) {
			writeAuthError(w, http.StatusTooManyRequests, resetTooMany)
			return
		}
		writeAuthError(w, http.StatusUnauthorized, resetCodeRejected)
		return
	default:
		// The issuer or the broker's credential failed; the code was never
		// judged, so the attempt is not charged.
		b.resetByUser.refund(userID)
		b.logger.ErrorContext(ctx, "password reset failed at the issuer", "user_id", userID, "error", err)
		writeAuthError(w, http.StatusBadGateway, resetUnavailable)
		return
	}
	b.logger.InfoContext(ctx, "password reset", "user_id", userID)

	// They just proved the code AND chose the password; retyping it is pure
	// friction. If the follow-up sign-in fails the password is still set —
	// say so with authenticated:false and let the form send them to sign in.
	user, err := b.client.FindUserByID(ctx, userID)
	if err == nil {
		var tokens devidp.Tokens
		// Recorded as a reset sign-in, not a password one (auth_signed_in).
		tokens, err = b.client.SignIn(devidp.WithAuthMethod(ctx, observe.AuthMethodReset), b.flow,
			devidp.Credentials{LoginName: user.LoginName, Password: req.Password})
		if err == nil {
			if err = b.setSession(w, r, tokens); err == nil {
				writeAuthJSON(w, http.StatusOK, identityFrom(tokens.IDToken))
				return
			}
		}
	}
	b.logger.WarnContext(ctx, "password reset: password set, but the follow-up sign-in failed", "user_id", userID, "error", err)
	writeAuthJSON(w, http.StatusOK, identity{Authenticated: false})
}

// appBaseFrom derives the app's public origin (plus base path) from the
// converged sign-in URI: "https://app.example.com/base/auth/sign-in" becomes
// "https://app.example.com/base". Empty when it is not an absolute http(s)
// URL, in which case the issuer's own default link is used.
func appBaseFrom(loginURI string) string {
	u, err := url.Parse(strings.TrimSpace(loginURI))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	path := strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/auth/sign-in")
	return u.Scheme + "://" + u.Host + strings.TrimRight(path, "/")
}

// attemptLimiter is a fixed-window budget of attempts per key, in memory.
//
// IN MEMORY, PER PROCESS, and that is enough for what it guards: with N
// replicas an attacker gets N times the budget per window, which against a
// code space of billions is still negligible and against an inbox is a few
// extra emails. A restart resets it the same way. A shared store would buy
// precision nobody needs at the cost of a dependency on the sign-in path.
//
// Memory is bounded: an expired window is dropped whenever the table grows
// past attemptLimiterMaxKeys, so an attacker typing endless addresses cannot
// grow it without limit. A full table never refuses a key it has not seen:
// that would let anyone who fills it with invented keys (user ids, client
// addresses) lock every real caller out. evict makes room instead.
type attemptLimiter struct {
	mu      sync.Mutex
	max     int
	window  time.Duration
	now     func() time.Time
	entries map[string]*attemptEntry
}

type attemptEntry struct {
	used  int
	since time.Time
}

const attemptLimiterMaxKeys = 10_000

func newAttemptLimiter(max int, window time.Duration) *attemptLimiter {
	return &attemptLimiter{max: max, window: window, now: time.Now, entries: map[string]*attemptEntry{}}
}

// reserve claims one attempt; false when the budget is already spent.
func (l *attemptLimiter) reserve(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	e := l.entries[key]
	if e == nil || now.Sub(e.since) > l.window {
		if len(l.entries) >= attemptLimiterMaxKeys {
			l.sweep(now)
		}
		if len(l.entries) >= attemptLimiterMaxKeys {
			l.evict()
		}
		e = &attemptEntry{since: now}
		l.entries[key] = e
	}
	if e.used >= l.max {
		return false
	}
	e.used++
	return true
}

// evict drops one window to make room for a key the table has not seen.
//
// It drops the oldest window that still has attempts left. Only when every
// window is spent does it drop the oldest spent one, which hands that key a
// fresh budget: the price of never refusing an unseen key. It is a bounded
// price. To refresh a spent window an attacker must first open and spend
// attemptLimiterMaxKeys newer windows (each one charged to a client's own
// budget), and the window dropped is the one nearest its expiry anyway.
func (l *attemptLimiter) evict() {
	var open, spent string
	var openSince, spentSince time.Time
	for k, e := range l.entries {
		if e.used < l.max {
			if open == "" || e.since.Before(openSince) {
				open, openSince = k, e.since
			}
		} else if spent == "" || e.since.Before(spentSince) {
			spent, spentSince = k, e.since
		}
	}
	if open != "" {
		delete(l.entries, open)
		return
	}
	delete(l.entries, spent)
}

// sweep drops every expired window.
func (l *attemptLimiter) sweep(now time.Time) {
	for k, e := range l.entries {
		if now.Sub(e.since) > l.window {
			delete(l.entries, k)
		}
	}
}

// spent reports whether no attempts remain.
func (l *attemptLimiter) spent(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entries[key]
	return e != nil && e.used >= l.max
}

// refund returns an attempt that did not test anything.
func (l *attemptLimiter) refund(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e := l.entries[key]; e != nil && e.used > 0 {
		e.used--
	}
}

// forget clears the budget after a success.
func (l *attemptLimiter) forget(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

// brokerClient is the broker's client for the issuer.
func brokerClient(cfg *config.ApiServerConfig) *devidp.Client {
	return &devidp.Client{
		Base: cfg.IdpBase,
		Host: cfg.IdpHost,
		// The file wins while it yields a token, and is re-read on use,
		// so a control plane can rotate the credential without a
		// restart; idp_broker_token is the fallback.
		Token:     cfg.IdpBrokerToken,
		TokenFile: cfg.IdpBrokerTokenFile,
		// No call this broker makes may add a credential to an account
		// whose address is unverified (forge#2121): a sign-up proves the
		// address before anything is set on it.
		ProvenCredentialsOnly: true,
	}
}

// SessionRefresher renews the access tokens of the sessions this broker
// creates, at the same issuer and as the same OAuth client. providers.go's
// NewSessions hands it to the session Manager.
func SessionRefresher(cfg *config.ApiServerConfig) session.Refresher {
	return brokerClient(cfg).SessionRefresher(devidp.FlowConfig{ClientID: cfg.OidcClientId, RedirectURI: cfg.OidcRedirectUri})
}

// errLoginNotConfigured names what is missing, and how to get it.
var errLoginNotConfigured = errors.New(
	"native sign-in needs idp_broker_token (or idp_broker_token_file) and oidc_client_id; " +
		"declare a forge.ManagedIdentity in deploy/kcl/<env>/main.k and run `forge env up` to converge it (see `forge skill load deploy/managed-identity`)")

// LoginBrokerConfigured reports whether this deployment can serve sign-in.
// Check it at boot: an app that renders its own login form but cannot reach
// the issuer fails at the first attempt, which is a much worse place to
// discover it.
func LoginBrokerConfigured(cfg *config.ApiServerConfig) error {
	hasToken := strings.TrimSpace(cfg.IdpBrokerToken) != ""
	if !hasToken && cfg.IdpBrokerTokenFile != "" {
		hasToken = (&devidp.Client{TokenFile: cfg.IdpBrokerTokenFile}).HasBrokerToken()
	}
	if !hasToken || strings.TrimSpace(cfg.OidcClientId) == "" {
		return errLoginNotConfigured
	}
	return nil
}

// decodeSegment decodes a JWT segment, which is base64url WITHOUT padding.
func decodeSegment(seg string) ([]byte, error) {
	if m := len(seg) % 4; m != 0 {
		seg += strings.Repeat("=", 4-m)
	}
	return base64.URLEncoding.DecodeString(seg)
}
