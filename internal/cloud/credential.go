// Package cloud resolves the two things forge needs to talk to a hosted
// control plane, and keeps them apart on purpose:
//
//   - the ENDPOINT, which is a per-environment fact declared in that
//     environment's KCL (forge.ControlPlane) and lives in git.
//   - the CREDENTIAL, which is an opaque bearer string that must never
//     live in git, resolved at call time from a flag, an environment
//     variable, or this machine's sign-in: the credential helper a host
//     application names (forge/pkg/cloudcred), or, with no host, the shared
//     credentials file `forge login` writes (forge/pkg/credentials) keyed by
//     THAT endpoint.
//
// This split mirrors internal/secrets: KCL emits the DECLARATION, Go
// resolves the VALUE. It is also why there is no `forge context use`.
// A stateful "current endpoint" would make the answer to "which server
// did that command hit" depend on machine-local state that never appears
// in a diff; deriving it from the env argument makes the answer a
// property of the repository instead.
//
// Nothing here imports control-plane or reliant, and nothing may. The
// endpoint is an arbitrary URL and the credential an opaque string — the
// same relationship forge's External deploy target has with flyctl, which
// needs FLY_API_TOKEN without forge linking Fly's SDK.
//
//forge:lint-disable-next-line forge-exclude-contract-outbound-io: Client (client.go) is an outbound HTTP adapter owned by the CLI command layer; converting it to a contract.go adapter is tracked as CONTRACTS follow-up F2
//forge:exclude-contract: CLI-internal credential/endpoint resolution plus the control-plane HTTP client the forge CLI builds per command
package cloud

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/cloudcred"
	"github.com/reliant-labs/forge/pkg/credentials"
)

// DefaultTokenEnv is the environment variable forge reads a control-plane
// credential from when an environment's ControlPlane declaration does not
// name a different one.
const DefaultTokenEnv = "FORGE_CONTROL_PLANE_TOKEN"

// CredentialSource says where a resolved credential came from. Commands
// print it so "which credential did that use" never requires guessing —
// the single most common confusion when a CI run and a laptop disagree.
type CredentialSource string

// The places a credential can come from. An explicit flag beats the
// environment, and the environment beats this machine's sign-in, which is
// exactly ONE of the last two: the host application's session when
// $FORGE_CREDENTIAL_HELPER is set, else the file `forge login` writes.
const (
	SourceFlag  CredentialSource = "flag"             // --token
	SourceEnv   CredentialSource = "env"              // the declared token_env
	SourceLogin CredentialSource = "credentials file" // written by `forge login`
	// SourceHelper is a token the credential helper named by
	// $FORGE_CREDENTIAL_HELPER minted from a host application's session
	// (pkg/cloudcred). forge does not know which application; Credential.From
	// carries the helper's own description of it.
	SourceHelper CredentialSource = "credential helper"
	// SourceCIIdentity is a short-lived token the control plane minted for
	// this CI job's own identity (a GitHub Actions OIDC token, exchanged in
	// ghoidc.go). Only ResolveCredentialFor produces one, and only for a
	// federatable scope.
	SourceCIIdentity CredentialSource = "CI identity"
)

// Credential is a resolved bearer token plus where it came from.
type Credential struct {
	Kind   string
	Token  string
	Source CredentialSource
	// From is the human-readable origin: the flag name, the env var name,
	// the credentials file path, or the helper's description of the
	// session it used. Safe to print; never the token itself.
	From string
	// ExpiresAt is when the token stops being accepted, when known: a
	// helper's tokens and a stored login carry one; nil means unknown.
	ExpiresAt *time.Time
	// Scopes the issuer reported granting, when known (a stored login records
	// them). Informational — the server decides.
	Scopes []string
	// helperScopes is what a SourceHelper credential's helper was asked
	// for, so a refresh asks for the same; nil means LoginScopes.
	helperScopes []string
}

// Identity names the credential WITHOUT its secret: the issuer's display
// prefix for an `rlat_` access token ("rlat_A3f9Kd2p…" — what the console's
// token list shows, so a human can match it), else only its length.
//
// Every human-facing line that says WHICH credential was used prints this,
// never Token. An agent or a person who cannot tell which credential failed
// opens the credentials file to find out, and the file holds the secret —
// which is how a forge credential came to be pasted into a session log.
func (c Credential) Identity() string {
	return TokenIdentity(c.Token)
}

// TokenIdentity is Credential.Identity for a bare token string.
func TokenIdentity(token string) string {
	if p := displayPrefix(token); strings.HasPrefix(p, "rlat_") {
		return p + "…"
	}
	if token == "" {
		return "(none)"
	}
	return fmt.Sprintf("(a %d-character token; not an rlat_ access token)", len(token))
}

// ErrNoCredential is returned when no credential could be resolved. Use
// errors.Is to detect it; the message is already actionable (it names the
// remedy for this machine — `forge login`, or signing in to the host
// application — and the environment variable), so callers should surface it
// as-is rather than wrapping it in a generic auth failure.
var ErrNoCredential = errors.New("no control-plane credential")

// NoAccountHint is the last line of the signed-out ErrNoCredential message:
// the no-account deploy, named generically because this package knows
// neither the command nor the env. A caller that does know them (a deploy of
// one env) replaces this line with a concrete one.
const NoAccountHint = "no account? `forge env deploy <env> --claimable` publishes a deploy anyone can claim within 72h; " +
	"give the claim link it prints to your user"

// helperTimeout bounds one run of the credential helper. A helper usually
// answers from its own cache in milliseconds; when it has to mint it makes
// one round trip. Anything slower is broken, and a hung helper must not hang
// a deploy.
const helperTimeout = 60 * time.Second

// helperReuseMargin is how close to its expiry a helper token may be and still
// be reused within this process. Past it the helper is asked again — it, not
// forge, decides whether that means a cache hit or a fresh mint.
const helperReuseMargin = time.Minute

// ResolveCredential returns the bearer credential for ep, in this order:
//
//  1. flagToken              — an explicit --token on the command line
//  2. os.Getenv(ep.TokenEnv) — the env var the environment DECLARED
//  3. this machine's sign-in, which is exactly one of:
//     - the credential helper $FORGE_CREDENTIAL_HELPER, when set: a host
//     application (Reliant sets it) holding the user's session, minting a
//     short-lived token for ep on demand;
//     - otherwise the credentials file: what `forge login` stored FOR ep.URL.
//
// A flag is typed for one command and can mean nothing else, so it wins: that
// is what makes a one-off override possible, and a bug report reproducible
// ("run it with --token X"). The env var comes next because CI is where it is
// used: a pipeline has no browser and no persistent home directory.
//
// ONE SIGN-IN, NO FALLBACK. Under a host the user is signed in once, to the
// host, so its helper is asked and the credentials file is not read: a login
// left there for another account would otherwise act in the host's place, as
// somebody the user does not think they are. A helper that yields no token is
// therefore the error, never a reason to try the file.
//
// The file lookup is keyed by the endpoint. A login to staging can never be
// presented to prod: a prod command finds no entry and says so, instead of
// sending staging's token to prod's server and failing with an
// indistinguishable 401. The helper is asked FOR ep, and refuses an endpoint
// its session does not belong to — the endpoint comes from a project's KCL,
// and a repository is not a trusted party.
func ResolveCredential(flagToken string, ep Endpoint) (Credential, error) {
	return ResolveCredentialScoped(flagToken, ep, nil)
}

// ResolveCredentialScoped is ResolveCredential for a command that needs only
// scopes: the credential helper is asked for exactly those instead of
// LoginScopes (nil or empty asks for LoginScopes). Everything else resolves as
// ResolveCredential does.
//
// A narrow request matters to a host whose helper picks among sessions: it
// mints from the first one that grants EVERY scope asked for. Asking for six
// scopes when two are needed can pass over the person's own sign-in for a
// session bound to one resource, which a control plane refuses for an action
// only a person may take (deleting an app). The helper's token, and a refresh
// of it, carry the same request.
func ResolveCredentialScoped(flagToken string, ep Endpoint, scopes []string) (Credential, error) {
	if c, ok := claimableCredentialFor(ep); ok {
		return c, nil
	}
	if t := strings.TrimSpace(flagToken); t != "" {
		return Credential{Token: t, Source: SourceFlag, From: "--token"}, nil
	}
	tokenEnv := ep.TokenEnv
	if tokenEnv == "" {
		tokenEnv = DefaultTokenEnv
	}
	if t := strings.TrimSpace(os.Getenv(tokenEnv)); t != "" {
		return Credential{Token: t, Source: SourceEnv, From: tokenEnv}, nil
	}
	return resolveStoredCredential(ep, tokenEnv, "", "", scopes)
}

// ResolveCredentialFor is ResolveCredential for a command that needs exactly
// scope. When scope is federatable (accesstoken.FederationOf) and nothing more
// explicit is set, a CI identity — a GitHub Actions job's OIDC token — is
// exchanged for a short-lived token carrying it. The order is
// ResolveCredential's with that one step inserted:
//
//  1. flagToken
//  2. os.Getenv(ep.TokenEnv) — a token CI set still wins
//  3. the CI identity, for a federatable scope only (ghoidc.go)
//  4. this machine's sign-in: the credential helper, or the credentials file
//
// WHY BEFORE THE SIGN-IN. In CI, CI's credential must beat whatever a cached
// runner image holds. On a self-hosted runner the credentials file may be a
// PERSON's login, and the repository's own identity is the right one for its
// job.
//
// WHY SCOPE-AWARE. Every other command keeps ResolveCredential: `forge env
// deploy` in a job granted `id-token: write` must still ask for
// FORGE_CONTROL_PLANE_TOKEN, not succeed at an exchange that yields
// tests:write and then fail for want of deploy:write.
//
// A control plane that refuses the exchange (or predates it) makes this
// ErrNoCredential carrying its remedy, not a fall-through to a person's login.
func ResolveCredentialFor(flagToken string, ep Endpoint, scope accesstoken.Scope) (Credential, error) {
	return processCIIdentity.resolveCredentialFor(flagToken, ep, scope)
}

func (ci *ciIdentity) resolveCredentialFor(flagToken string, ep Endpoint, scope accesstoken.Scope) (Credential, error) {
	if c, ok := claimableCredentialFor(ep); ok {
		return c, nil
	}
	if t := strings.TrimSpace(flagToken); t != "" {
		return Credential{Token: t, Source: SourceFlag, From: "--token"}, nil
	}
	tokenEnv := ep.TokenEnv
	if tokenEnv == "" {
		tokenEnv = DefaultTokenEnv
	}
	if t := strings.TrimSpace(ci.getenv(tokenEnv)); t != "" {
		return Credential{Token: t, Source: SourceEnv, From: tokenEnv}, nil
	}
	if accesstoken.FederationOf(scope) == accesstoken.FederationNone {
		return resolveStoredCredential(ep, tokenEnv, "", "", nil)
	}
	cred, ok, hint, err := ci.credential(ep, scope)
	if err != nil {
		return Credential{}, err
	}
	if ok {
		return cred, nil
	}
	ciHelp := fmt.Sprintf("    permissions: id-token: write   in GitHub Actions — forge exchanges the job's OIDC token for %s, no secret\n", scope)
	return resolveStoredCredential(ep, tokenEnv, ciHelp, hint, nil)
}

// ResolveSignIn resolves only this machine's sign-in for ep: the credential
// helper's answer when a host signs in, else what `forge login` stored for
// ep.URL. Both are bound to the endpoint they were issued for. A token in an
// environment variable is not: nothing says which control plane it belongs to.
// So a command that talks to a control plane the project did not declare (a bug
// report goes to Reliant whatever the project deploys to) resolves its
// credential here, and never sends one control plane's token to another.
func ResolveSignIn(ep Endpoint) (Credential, error) {
	return resolveStoredCredential(ep, DefaultTokenEnv, "", "", nil)
}

// resolveStoredCredential is resolution past the flag and the env var: this
// machine's one sign-in, the helper's when a host names one, else the
// credentials file. ciHelp is a help line naming the CI identity, and hint why
// this CI job has none; both are empty for a scope no CI identity can carry.
// helperScopes is what the helper is asked for (nil: LoginScopes).
func resolveStoredCredential(ep Endpoint, tokenEnv, ciHelp, hint string, helperScopes []string) (Credential, error) {
	if HostSignsIn() {
		argv, err := cloudcred.ParseCommand(os.Getenv(cloudcred.HelperEnv))
		if err != nil {
			return Credential{}, fmt.Errorf("%w for %s: %v", ErrNoCredential, ep.URL, err)
		}
		cred, err := helperCredentialFor(argv, ep, helperRequest(helperScopes))
		if err != nil {
			return Credential{}, helperFailure(ep, tokenEnv, err)
		}
		return cred, nil
	}

	path, err := CredentialsPath()
	if err != nil {
		return Credential{}, err
	}
	stored, lookupErr := lookupCredential(path, ep.URL)
	switch {
	case lookupErr == nil && !stored.Expired(time.Now()):
		return Credential{Kind: stored.Kind, Token: stored.Token, Source: SourceLogin, From: path,
			ExpiresAt: stored.ExpiresAt, Scopes: stored.Scopes}, nil
	case lookupErr == nil:
		return Credential{}, fmt.Errorf("%w\nthe forge login for %s stored in %s expired at %s\nfix: %s",
			ErrNoCredential, ep.URL, path, stored.ExpiresAt.Format(time.RFC3339), loginHint(ep))
	case !errors.Is(lookupErr, credentials.ErrNotFound):
		// A file that exists but cannot be read is an ERROR, not "not
		// logged in": the user did log in, and telling them otherwise
		// sends them round a loop that cannot fix it.
		return Credential{}, lookupErr
	}

	hintSuffix := ""
	if hint != "" {
		hintSuffix = ": " + hint
	}
	return Credential{}, fmt.Errorf(
		"%w for %s%s\nforge needs a bearer credential to reach the hosted control plane.\n"+
			"fix, in the order forge checks them:\n"+
			"    --token <token>        explicit, wins over everything (one-off / debugging)\n"+
			"    export %s=<token>      for CI — a pipeline has no browser\n"+
			"%s"+
			"    %s        for a human — opens a browser and stores the credential\n"+
			"%s",
		ErrNoCredential, ep.URL, hintSuffix, tokenEnv, ciHelp, loginHint(ep), NoAccountHint)
}

// helperFailure words a helper that produced no token. A helper's REFUSAL is
// the host's own advice ("sign in to …") and is shown verbatim: under a host,
// sending the user to `forge login` would be the wrong fix — they are meant to
// be signed in once, there. CI's route is named too, because a pipeline that
// inherited a helper variable still has no browser.
func helperFailure(ep Endpoint, tokenEnv string, err error) error {
	var b strings.Builder
	var refusal *cloudcred.HelperError
	if errors.As(err, &refusal) {
		fmt.Fprintf(&b, "%v for %s\n%s", ErrNoCredential, ep.URL, refusal.Message)
	} else {
		fmt.Fprintf(&b, "%v for %s\nthe credential helper ($%s) did not produce one: %v",
			ErrNoCredential, ep.URL, cloudcred.HelperEnv, err)
	}
	fmt.Fprintf(&b, "\nfor CI or a one-off, a token bypasses the helper: export %s=<token>, or --token <token>", tokenEnv)
	return &helperResolveError{msg: b.String(), cause: err}
}

// helperResolveError is ErrNoCredential (errors.Is) whose message is the
// helper's, and which still unwraps to the helper's own error (errors.As
// reaches a *cloudcred.HelperError for its code).
type helperResolveError struct {
	msg   string
	cause error
}

func (e *helperResolveError) Error() string   { return e.msg }
func (e *helperResolveError) Unwrap() []error { return []error{ErrNoCredential, e.cause} }

// helperMemo remembers the helper's token per (endpoint, helper command) for
// the life of this process. One forge command resolves its credential in
// several places (the deploy, the registry login, the rollout wait), and the
// helper — a separate process — need not run for each. It is only a
// per-process memo: across processes, caching is the helper's job, because
// the helper is what knows when its session changed.
var helperMemo = struct {
	sync.Mutex
	entries map[string]Credential
}{entries: map[string]Credential{}}

// helperRequest is the scopes a helper is asked for: scopes, or LoginScopes
// when none are named.
func helperRequest(scopes []string) []string {
	if len(scopes) == 0 {
		return LoginScopes()
	}
	return scopes
}

// helperMemoKey is the memo slot for one (endpoint, helper, scopes) request.
// The default request (LoginScopes) keeps the historical key.
func helperMemoKey(endpointKey string, argv, scopes []string) string {
	key := endpointKey + "\x00" + cloudcred.FormatCommand(argv)
	if strings.Join(scopes, " ") != strings.Join(LoginScopes(), " ") {
		key += "\x00" + strings.Join(scopes, " ")
	}
	return key
}

// helperCredentialFor runs the helper for ep, asking for scopes, or returns
// this process's memo of its last answer to that request while that is not
// about to expire.
func helperCredentialFor(argv []string, ep Endpoint, scopes []string) (Credential, error) {
	endpointKey, err := credentials.Normalize(ep.URL)
	if err != nil {
		return Credential{}, err
	}
	memoKey := helperMemoKey(endpointKey, argv, scopes)

	helperMemo.Lock()
	defer helperMemo.Unlock()
	if cached, ok := helperMemo.entries[memoKey]; ok {
		tok := cloudcred.Token{ExpiresAt: cached.ExpiresAt}
		if !tok.Expired(time.Now(), helperReuseMargin) {
			return cached, nil
		}
		delete(helperMemo.entries, memoKey)
	}

	ctx, cancel := context.WithTimeout(context.Background(), helperTimeout)
	defer cancel()
	tok, err := cloudcred.Exec(ctx, argv, cloudcred.Request{
		Endpoint: endpointKey,
		Scopes:   scopes,
	})
	if err != nil {
		return Credential{}, err
	}
	from := strings.TrimSpace(tok.Source)
	if from == "" {
		from = "$" + cloudcred.HelperEnv + " (" + argv[0] + ")"
	}
	cred := Credential{Token: tok.Token, Source: SourceHelper, From: from, ExpiresAt: tok.ExpiresAt, Scopes: tok.Scopes,
		helperScopes: slices.Clone(scopes)}
	helperMemo.entries[memoKey] = cred
	return cred, nil
}

// refreshedCredential asks the credential helper again after the control plane
// refused the one this client holds, and adopts the answer when it is a
// DIFFERENT token. ok is false when there is nothing new to try: the client's
// credential did not come from the helper (a flag, an env var or a login the
// user chose is never swapped for something else), the helper is gone, or it
// handed back the same token — in which case a retry could only repeat the
// refusal.
//
// The helper, not forge, knows whether its session can mint a replacement: it
// answers from its own cache when that is still good and mints when it is not.
func (c *Client) refreshedCredential() (Credential, bool) {
	cur := c.credential()
	if cur.Source != SourceHelper {
		return Credential{}, false
	}
	helperValue := os.Getenv(cloudcred.HelperEnv)
	if strings.TrimSpace(helperValue) == "" {
		return Credential{}, false
	}
	argv, err := cloudcred.ParseCommand(helperValue)
	if err != nil {
		return Credential{}, false
	}
	// The same request the credential was minted for: a narrowed one
	// (ResolveCredentialScoped) stays narrowed.
	scopes := helperRequest(cur.helperScopes)
	forgetHelperCredential(argv, c.Endpoint, scopes)
	fresh, err := helperCredentialFor(argv, c.Endpoint, scopes)
	if err != nil || fresh.Token == "" || fresh.Token == cur.Token {
		return Credential{}, false
	}
	c.credMu.Lock()
	c.Credential = fresh
	c.credMu.Unlock()
	return fresh, true
}

// forgetHelperCredential drops this process's memo of the helper's token for
// ep and scopes, so the next helperCredentialFor asks the helper rather than
// replaying a token the control plane has just refused.
func forgetHelperCredential(argv []string, ep Endpoint, scopes []string) {
	endpointKey, err := credentials.Normalize(ep.URL)
	if err != nil {
		return
	}
	helperMemo.Lock()
	defer helperMemo.Unlock()
	delete(helperMemo.entries, helperMemoKey(endpointKey, argv, scopes))
}

// HostSignsIn reports whether a host application is this process's sign-in:
// $FORGE_CREDENTIAL_HELPER is set. Then the host's session is the only sign-in
// there is, and the credentials file holds none this process uses.
func HostSignsIn() bool { return strings.TrimSpace(os.Getenv(cloudcred.HelperEnv)) != "" }

// describe names the sign-in without its secret.
func (c Credential) describe() string {
	return fmt.Sprintf("%s from %s (%s)", c.Identity(), c.From, c.Source)
}

// otherAccountFix is the line telling the reader how to act as another account
// after this one could not see a project; "" when there is nothing they can
// change (a sign-in handed to this process, as the hosted MCP connector's is).
func (c Credential) otherAccountFix(ep Endpoint) string {
	switch {
	case c.Source == SourceHelper:
		return "\n  fix: sign in to the application that provides forge's credentials ($" + cloudcred.HelperEnv + ") as an account that can see it"
	case c.Source == SourceLogin:
		return "\n  fix: `" + loginHint(ep) + "` as an account that can see it"
	case c.Source == SourceEnv, c.Source == SourceFlag && c.Kind != KindHuman:
		return "\n  fix: use a token of an account that can see it"
	}
	return ""
}

// SignInHint is the "authenticate and retry" remedy for THIS process. Under a
// host application that provides a credential helper, the user is meant to be
// signed in once, to the host — so the remedy is the host's sign-in, not a
// second login to forge. A standalone forge says `forge login`.
func SignInHint() string {
	if HostSignsIn() {
		return "sign in to the application that provides forge's credentials ($" + cloudcred.HelperEnv + ")"
	}
	return "`forge login`"
}

// loginHint is the `forge login` invocation that covers ep. An endpoint an
// env declared is covered by a bare `forge login`, which logs into every
// control plane the project declares — login never takes an env. Anything
// else is named with --endpoint.
func loginHint(ep Endpoint) string {
	if ep.Env != "" {
		return "forge login"
	}
	return "forge login --endpoint " + ep.URL
}

// CredentialsPath is where the shared credentials file lives, from
// $FORGE_HOME, $XDG_CONFIG_HOME and the home directory. forge/pkg/credentials
// owns both the precedence and the lookup (DirsFromEnv), so forge and every
// other CLI sharing the file resolve it the same way.
func CredentialsPath() (string, error) {
	return credentials.PathFromEnv()
}
