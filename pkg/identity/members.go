package identity

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/devidp"
)

type grantObj struct {
	ID       string   `json:"id"`
	UserID   string   `json:"userId"`
	UserName string   `json:"userName"`
	Email    string   `json:"email"`
	UserType string   `json:"userType"`
	RoleKeys []string `json:"roleKeys"`
}

func (g grantObj) machine() bool { return g.UserType == "TYPE_MACHINE" }

func (p *run) listGrants(ctx context.Context) ([]grantObj, error) {
	return pageAll[grantObj](ctx, p.c, "/management/v1/users/grants/_search", map[string]any{
		"queries": []any{map[string]any{"projectIdQuery": map[string]any{"projectId": p.projectID}}},
	}, idem)
}

// ensureMembers converges who holds each project role.
//
// A Declared role's holders are a SET: the declared humans plus the machine
// users that list the role. A holder outside it loses THIS role only (a grant
// is a list of role keys, and the others in it are kept). A role that is not
// Declared is never touched, so a console-managed role keeps its console
// managed members. Revocations run first, so a removed operator loses access
// even if a later grant in the same pass fails. Accounts are never deleted:
// that would destroy audit history and is not reversible from config.
func (p *run) ensureMembers(ctx context.Context) error {
	declared := map[string]bool{}
	for _, r := range p.spec.Roles {
		if r.Declared {
			declared[r.Key] = true
		}
	}
	wantHuman := map[string]map[string]bool{} // email -> declared roles
	for _, r := range p.spec.Roles {
		for _, m := range r.Members {
			e := strings.ToLower(strings.TrimSpace(m))
			if wantHuman[e] == nil {
				wantHuman[e] = map[string]bool{}
			}
			wantHuman[e][r.Key] = true
		}
	}
	// A seed user's roles are wanted state too. Without this a seed user who
	// holds a Declared role would be revoked, then re-granted, on every pass.
	for _, u := range p.spec.SeedUsers {
		e := strings.ToLower(strings.TrimSpace(u.Email))
		for _, r := range u.Roles {
			if wantHuman[e] == nil {
				wantHuman[e] = map[string]bool{}
			}
			wantHuman[e][r] = true
		}
	}
	wantMachine := map[string]map[string]bool{}
	for _, m := range p.spec.MachineUsers {
		for _, r := range m.Roles {
			if wantMachine[m.Username] == nil {
				wantMachine[m.Username] = map[string]bool{}
			}
			wantMachine[m.Username][r] = true
		}
	}
	if len(declared) == 0 && len(wantMachine) == 0 {
		return nil
	}

	var grants []grantObj
	if p.projectID != "" {
		var err error
		if grants, err = p.listGrants(ctx); err != nil {
			return objErr("role members", p.spec.Project.Name, err)
		}
	}
	byUser := map[string]grantObj{}
	for _, g := range grants {
		byUser[g.UserID] = g
	}

	var errs []error
	fail := func(kind, name string, err error) { errs = append(errs, objErr(kind, name, err)) }

	// Revoke first.
	for _, g := range grants {
		var want map[string]bool
		label := g.Email
		// A declared machine user's roles are entirely declared state: a role
		// it holds and does not list is withdrawn, whether or not the role
		// itself is Declared. Every other holder only loses Declared roles.
		allDeclared := false
		if g.machine() {
			want, label = wantMachine[g.UserName], g.UserName
			allDeclared = p.declaredMachine(g.UserName)
		} else {
			want = wantHuman[strings.ToLower(g.Email)]
		}
		var keep, drop []string
		for _, k := range g.RoleKeys {
			if (declared[k] || allDeclared) && !want[k] {
				drop = append(drop, k)
			} else {
				keep = append(keep, k)
			}
		}
		if len(drop) == 0 {
			continue
		}
		sort.Strings(drop)
		p.rep.change(Revoked, "role grant", label, strings.Join(drop, ", "))
		if p.dry() {
			continue
		}
		var err error
		if len(keep) == 0 {
			err = p.c.call(ctx, http.MethodDelete, "/management/v1/users/"+url.PathEscape(g.UserID)+"/grants/"+url.PathEscape(g.ID), nil, nil, idem)
			if isNotFound(err) {
				err = nil
			}
		} else {
			err = p.c.call(ctx, http.MethodPut, "/management/v1/users/"+url.PathEscape(g.UserID)+"/grants/"+url.PathEscape(g.ID), map[string]any{"roleKeys": keep}, nil, idem)
			if isNoChange(err) {
				err = nil
			}
		}
		if err != nil {
			fail("role grant", label, fmt.Errorf("revoke %s: %w", strings.Join(drop, ", "), err))
		}
	}

	seeded := map[string]bool{}
	for _, u := range p.spec.SeedUsers {
		seeded[strings.ToLower(strings.TrimSpace(u.Email))] = true
	}
	for _, email := range sortedKeys(wantHuman) {
		if seeded[email] {
			continue // created with its password, and granted, by ensureSeedUsers
		}
		uid, err := p.ensureHuman(ctx, email)
		if err != nil {
			fail("member", email, err)
			continue
		}
		if err := p.grantRoles(ctx, email, uid, byUser[uid], wantHuman[email]); err != nil {
			fail("member", email, err)
		}
		if p.o.SignInCodes && uid != "" && p.write() {
			if err := p.ensureSignInPath(ctx, email, uid); err != nil {
				fail("member", email, err)
			}
		}
	}
	for _, name := range sortedKeys(wantMachine) {
		uid := p.users[name]
		if uid == "" {
			continue // dry run: the user does not exist yet
		}
		if err := p.grantRoles(ctx, name, uid, byUser[uid], wantMachine[name]); err != nil {
			fail("machine user", name, err)
		}
	}
	return errors.Join(errs...)
}

func (p *run) declaredMachine(username string) bool {
	for _, m := range p.spec.MachineUsers {
		if m.Username == username {
			return true
		}
	}
	return false
}

// grantRoles makes sure uid holds every role in want, keeping the others it
// already has.
func (p *run) grantRoles(ctx context.Context, label, uid string, cur grantObj, want map[string]bool) error {
	have := map[string]bool{}
	for _, k := range cur.RoleKeys {
		have[k] = true
	}
	var add []string
	for k := range want {
		if !have[k] {
			add = append(add, k)
		}
	}
	if len(add) == 0 {
		return nil
	}
	sort.Strings(add)
	p.rep.change(Granted, "role grant", label, strings.Join(add, ", "))
	if p.dry() || uid == "" {
		return nil
	}
	if cur.ID != "" {
		keys := append(append([]string{}, cur.RoleKeys...), add...)
		err := p.c.call(ctx, http.MethodPut, "/management/v1/users/"+url.PathEscape(uid)+"/grants/"+url.PathEscape(cur.ID), map[string]any{"roleKeys": keys}, nil, idem)
		if err != nil && !isNoChange(err) {
			return fmt.Errorf("grant %s: %w", strings.Join(add, ", "), err)
		}
		return nil
	}
	err := p.c.call(ctx, http.MethodPost, "/management/v1/users/"+url.PathEscape(uid)+"/grants", map[string]any{
		"projectId": p.projectID, "roleKeys": add,
	}, nil, mint)
	// The grants search lags the write that created it; the grant is there.
	if err != nil && !isAlreadyExists(err) {
		return fmt.Errorf("grant %s: %w", strings.Join(add, ", "), err)
	}
	return nil
}

// humanUser is a v2 user search hit.
type humanUser struct {
	UserID   string `json:"userId"`
	Username string `json:"username"`
	Human    *struct {
		Email struct {
			Email      string `json:"email"`
			IsVerified bool   `json:"isVerified"`
		} `json:"email"`
	} `json:"human"`
}

func (h humanUser) verified() bool { return h.Human != nil && h.Human.Email.IsVerified }

// findHuman returns the account a declared address adopts: the one whose
// address is verified, else one holding no credential (a sign-up still
// waiting for its proof: nothing on it to inherit). Adopting that one marks
// its address verified (adoptPending): a declared address is the admin's
// assertion, as for an account converge creates, and the login broker sets
// no password on an unverified account. An UNVERIFIED account
// holding a credential is never adopted. Nobody proved who set that
// credential — whoever registered the address first — so granting it a
// declared role would hand the role to them (forge#2121). It is moved out of
// the address's way instead (supersedeUnproven), nothing on it deleted, and
// the declared account is created beside it.
func (p *run) findHuman(ctx context.Context, email string) (string, error) {
	hits, err := pageAll[humanUser](ctx, p.c, "/v2/users", map[string]any{
		"queries": []any{map[string]any{"emailQuery": map[string]any{
			"emailAddress": email, "method": "TEXT_QUERY_METHOD_EQUALS_IGNORE_CASE",
		}}},
	}, idem)
	if err != nil {
		return "", fmt.Errorf("search users: %w", err)
	}
	for _, h := range hits {
		if h.verified() {
			return h.UserID, nil
		}
	}
	var adopt *humanUser
	for i, h := range hits {
		var methods struct {
			AuthMethodTypes []string `json:"authMethodTypes"`
		}
		if err := p.c.call(ctx, http.MethodGet, "/v2/users/"+url.PathEscape(h.UserID)+"/authentication_methods", nil, &methods, idem); err != nil {
			return "", fmt.Errorf("read the sign-in methods of user %s: %w", h.UserID, err)
		}
		if len(methods.AuthMethodTypes) == 0 {
			if adopt == nil {
				adopt = &hits[i]
			}
			continue
		}
		if err := p.supersedeUnproven(ctx, email, h); err != nil {
			return "", err
		}
	}
	if adopt == nil {
		return "", nil
	}
	if err := p.adoptPending(ctx, email, *adopt); err != nil {
		return "", err
	}
	return adopt.UserID, nil
}

// adoptPending marks the address of an unverified, credential-less account a
// declared address adopts as verified — what converge does for an account it
// creates ("isVerified": true), and for the same reason: the address comes
// from reviewed config, not from a sign-up form. Without it the account's
// first sign-in path could add no passkey or social link: the login broker
// adds no credential to an unverified account but a presented reset code's
// password (devidp ProvenCredentialsOnly, forge#2121). It is devidp.Client.AdoptPendingAccount, the step every
// administrator's flow shares: only a CREDENTIAL-LESS account is ever
// verified, and one holding credentials is refused (here it is superseded
// instead, by supersedeUnproven).
func (p *run) adoptPending(ctx context.Context, email string, h humanUser) error {
	p.rep.change(Updated, "user", email, "adopted an unverified account holding no credential: address marked verified (declared)")
	if p.dry() {
		return nil
	}
	token, err := p.c.cred.bearer(ctx, p.c)
	if err != nil {
		return objErr("user", email, fmt.Errorf("a token to adopt the account: %w", err))
	}
	dc := &devidp.Client{Base: p.c.base, Host: p.c.host, Token: token}
	if _, err := dc.AdoptPendingAccount(ctx, h.UserID); err != nil {
		return objErr("user", email, fmt.Errorf("adopt the pending account: %w", err))
	}
	p.logf(ctx, "adopted an unverified, credential-less account for a declared address; marked it verified", "user_id", h.UserID)
	return nil
}

// supersedeUnproven moves an unverified account holding unproven credentials
// out of a declared address's way, as the login broker does when an
// address's owner proves into a fresh account (devidp's fresh_account.go):
// record what it was (forge.superseded_email, forge.superseded_by), then
// rename its username and email so the address names it nowhere. Nothing on
// it is deleted; it keeps its credentials, under a name nobody types, and it
// still cannot sign in where a verified address is required.
func (p *run) supersedeUnproven(ctx context.Context, email string, h humanUser) error {
	p.rep.change(Updated, "user", h.UserID, "unverified, holding credentials nobody proved: renamed out of "+email+"'s way, nothing deleted")
	if p.dry() {
		return nil
	}
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	base := "/v2/users/" + url.PathEscape(h.UserID)
	if err := p.c.call(ctx, http.MethodPost, base+"/metadata", map[string]any{"metadata": []any{
		map[string]any{"key": "forge.superseded_email", "value": b64(email)},
		map[string]any{"key": "forge.superseded_by", "value": b64("declared:" + email)},
	}}, nil, idem); err != nil {
		return objErr("user", h.UserID, fmt.Errorf("record the superseded address: %w", err))
	}
	if strings.EqualFold(h.Username, email) {
		if err := p.c.call(ctx, http.MethodPut, "/v2/users/human/"+url.PathEscape(h.UserID),
			map[string]any{"username": "forge-superseded-" + h.UserID}, nil, idem); err != nil {
			return objErr("user", h.UserID, fmt.Errorf("rename the superseded account: %w", err))
		}
	}
	if err := p.c.call(ctx, http.MethodPost, base+"/email", map[string]any{
		"email": "superseded-" + h.UserID + "@forge.invalid", "returnCode": map[string]any{},
	}, nil, idem); err != nil {
		return objErr("user", h.UserID, fmt.Errorf("move the superseded account's address: %w", err))
	}
	p.logf(ctx, "superseded an unverified account holding unproven credentials", "user_id", h.UserID)
	return nil
}

// ensureHuman finds a user by email, creating a credential-less account when
// absent. The email is marked verified because the address came from reviewed,
// version-controlled config rather than a sign-up form, so the thing
// verification proves is already established; leaving it unverified would also
// block the first sign-in behind a mail round trip that dev cannot complete.
func (p *run) ensureHuman(ctx context.Context, email string) (string, error) {
	if uid, ok := p.users[email]; ok {
		return uid, nil
	}
	uid, err := p.findHuman(ctx, email)
	if err != nil {
		return "", err
	}
	if uid == "" {
		p.rep.change(Created, "user", email, "")
		if p.dry() {
			return "", nil
		}
		var out struct {
			UserID string `json:"userId"`
		}
		body := map[string]any{
			"username":     email,
			"organization": map[string]any{"orgId": p.c.orgID},
			"profile":      profileFromEmail(email),
			"email":        map[string]any{"email": email, "isVerified": true},
		}
		if err := p.chooseUserID(body); err != nil {
			return "", err
		}
		err := p.c.call(ctx, http.MethodPost, "/v2/users/human", body, &out, mint)
		if err != nil {
			return "", fmt.Errorf("create user: %w", err)
		}
		uid = out.UserID
		p.createdHumans[email] = true
		p.logf(ctx, "created user", "user_id", uid)
	}
	p.users[email] = uid
	return uid, nil
}

// chooseUserID sets the id of an account body creates, when the declaration
// asks for one (SignIn.UserIDFormat): a random UUIDv4. Otherwise the instance
// chooses. The create is not retried (a lost answer would be resent with a
// new id); the next pass finds the account by its address instead.
func (p *run) chooseUserID(body map[string]any) error {
	if p.spec.SignIn == nil || p.spec.SignIn.UserIDFormat != UserIDFormatUUID {
		return nil
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return fmt.Errorf("choose a user id: %w", err)
	}
	body["userId"] = id.String()
	return nil
}

// profileFromEmail derives the names Zitadel REQUIRES on a human from the
// address, the only thing a declaration gives. They are placeholders, not an
// attempt at identity: the person can correct them at first sign-in. Refusing
// to create the account for want of a surname would be worse.
func profileFromEmail(email string) map[string]any {
	local := email
	if at := strings.IndexByte(local, '@'); at > 0 {
		local = local[:at]
	}
	given, family := local, local
	if dot := strings.IndexByte(local, '.'); dot > 0 && dot < len(local)-1 {
		given, family = local[:dot], local[dot+1:]
	}
	return map[string]any{"givenName": given, "familyName": family}
}

// ensureSignInPath mints a one-time sign-in (password reset) code for a member
// who has NO credential of any kind, and leaves everyone else untouched.
//
// The condition is "has no credential", not "was just created": the account may
// have arrived by any route (seeded, created by a run that failed before the
// grant, added in a console), and the created-only rule stranded exactly such
// an account in prod. Asking what credentials the account HAS is also strictly
// more conservative: a member who set a password, passkey or IdP link is
// skipped, so a working credential is never invalidated. Any method counts,
// not only a password. A member the caller still holds a live code for
// (Options.HeldSignInCode) keeps it.
//
// An account THIS pass created is not asked: it was created with no
// credential, so the answer is known, and Zitadel's v2 user reads are served
// from projections that trail the write. Asking right after the create
// answered 404 "User could not be found" under load and failed the pass (a
// real-Zitadel smoke in control-plane's ci:full, 2026-10-25). The code itself
// is a command, which the write model serves at once.
func (p *run) ensureSignInPath(ctx context.Context, email, uid string) error {
	if !p.createdHumans[email] {
		var methods struct {
			AuthMethodTypes []string `json:"authMethodTypes"`
		}
		if err := p.c.call(ctx, http.MethodGet, "/v2/users/"+url.PathEscape(uid)+"/authentication_methods", nil, &methods, idem); err != nil {
			return fmt.Errorf("read authentication methods: %w", err)
		}
		if len(methods.AuthMethodTypes) > 0 {
			p.rep.Credentialed = append(p.rep.Credentialed, email)
			return nil
		}
	}
	if p.o.HeldSignInCode != nil && p.o.HeldSignInCode(email) {
		return nil
	}
	// A code minted while the generator's expiry is not the declared one
	// would live longer, or shorter, than the ExpiresAt reported with it.
	// Withhold it; the next pass that converges the generator issues it.
	if p.codeLifetimeErr != nil {
		return fmt.Errorf("withheld a sign-in code: the password reset code generator is not at the declared lifetime: %w", p.codeLifetimeErr)
	}
	var out struct {
		VerificationCode string `json:"verificationCode"`
	}
	// return_code, not the default send: where nothing can deliver mail a sent
	// code has nowhere to go.
	err := p.c.call(ctx, http.MethodPost, "/v2/users/"+url.PathEscape(uid)+"/password_reset", map[string]any{"returnCode": map[string]any{}}, &out, mint)
	if err != nil {
		return fmt.Errorf("issue a sign-in code: %w", err)
	}
	if out.VerificationCode == "" {
		return errors.New("the instance accepted the password-reset request but returned no code")
	}
	p.rep.change(Issued, "sign-in code", email, "")
	p.rep.SignInCodes = append(p.rep.SignInCodes, SignInCode{Email: email, Code: out.VerificationCode, ExpiresAt: p.o.Now().Add(p.spec.codeLifetime())})
	return nil
}

// ---------------------------------------------------------------------------
// seed users
// ---------------------------------------------------------------------------

// ensureSeedUsers creates throwaway accounts. The password is set at creation
// and never again, so a seed user who changed theirs is not reset on every
// pass. Roles are granted additively and never revoked.
func (p *run) ensureSeedUsers(ctx context.Context) error {
	if len(p.spec.SeedUsers) == 0 {
		return nil
	}
	var grants []grantObj
	if p.projectID != "" {
		var err error
		if grants, err = p.listGrants(ctx); err != nil {
			return objErr("seed users", p.spec.Project.Name, err)
		}
	}
	byUser := map[string]grantObj{}
	for _, g := range grants {
		byUser[g.UserID] = g
	}
	var errs []error
	for _, u := range p.spec.SeedUsers {
		email := strings.ToLower(strings.TrimSpace(u.Email))
		uid, err := p.findHuman(ctx, email)
		if err != nil {
			errs = append(errs, objErr("seed user", u.Email, err))
			continue
		}
		if uid == "" {
			p.rep.change(Created, "seed user", u.Email, "")
			if p.dry() {
				continue
			}
			given, family := u.GivenName, u.FamilyName
			if given == "" || family == "" {
				prof := profileFromEmail(email)
				if given == "" {
					given = prof["givenName"].(string)
				}
				if family == "" {
					family = prof["familyName"].(string)
				}
			}
			var out struct {
				UserID string `json:"userId"`
			}
			body := map[string]any{
				"username":     email,
				"organization": map[string]any{"orgId": p.c.orgID},
				"profile":      map[string]any{"givenName": given, "familyName": family},
				"email":        map[string]any{"email": email, "isVerified": true},
				"password":     map[string]any{"password": u.Password, "changeRequired": false},
			}
			if err := p.chooseUserID(body); err != nil {
				errs = append(errs, objErr("seed user", u.Email, err))
				continue
			}
			err := p.c.call(ctx, http.MethodPost, "/v2/users/human", body, &out, mint)
			if err != nil {
				errs = append(errs, objErr("seed user", u.Email, err))
				continue
			}
			uid = out.UserID
		}
		if len(u.Roles) == 0 {
			continue
		}
		want := map[string]bool{}
		for _, r := range u.Roles {
			want[r] = true
		}
		if err := p.grantRoles(ctx, u.Email, uid, byUser[uid], want); err != nil {
			errs = append(errs, objErr("seed user", u.Email, err))
		}
	}
	return errors.Join(errs...)
}
