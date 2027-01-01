package cli

// THE READ-ONLY STATUS CREDENTIAL.
//
// A claimable (unclaimed) deploy stores an `rlat_` token for its org beside
// the claim link (cloud.StoreClaimable): deploy:read and deploy:write, nothing
// else. A signed-out machine that made one could not read it back — `forge env
// status <env>` failed "no control-plane credential" although every call it
// makes is a deploy:read call that token holds.
//
// resolveStatusCredential is the one rule that closes that gap, and it is for
// READ-ONLY verbs only (env status, --wait, --history). A login always wins,
// exactly as lifecycleTargetAt resolves it. Nothing on a deploy, promote,
// secret or lifecycle write path calls this: they keep cloud.ResolveCredential,
// so the stored token never authorizes a write it was not already used for.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
)

// statusCredentialResolver resolves the credential a control-plane read of env
// at ep is made with.
type statusCredentialResolver func(env string, ep cloud.Endpoint) (cloud.Credential, error)

// resolveWriteCredential is the ordinary resolution: a login, a token, a
// helper. A write path never falls back to a stored claimable token here.
func resolveWriteCredential(_ string, ep cloud.Endpoint) (cloud.Credential, error) {
	return cloud.ResolveCredential("", ep)
}

// resolveStatusCredential is cloud.ResolveCredential, else the claimable
// deploy token this machine stored for (project, env) at ep. The original
// error stands when there is neither.
func resolveStatusCredential(env string, ep cloud.Endpoint) (cloud.Credential, error) {
	cred, err := cloud.ResolveCredential("", ep)
	if err == nil {
		return cred, nil
	}
	if stored, ok := cloud.StoredClaimableCredential(ep, hostedProjectName(), env, claimableNow()); ok {
		return stored, nil
	}
	return cloud.Credential{}, err
}

// claimableReadOf is the claimable deploy token store was read with, nil when
// it was read with a login (or is not a control-plane ledger at all).
func claimableReadOf(store bindingStore) *cloud.Credential {
	if hs, ok := store.(*hostedStore); ok {
		return hs.claimableRead
	}
	return nil
}

// currentReadError is the failure of reading env's current promotion from
// store: the claimed / expired explanation when store was read with the
// claimable token and it was refused, else the ordinary ledger failure.
func currentReadError(env string, store bindingStore, err error) error {
	if claimableReadOf(store) != nil {
		if cf := claimableReadFailure(env, err); cf != nil {
			return cf
		}
	}
	return fmt.Errorf("read the promotion ledger for %s (%s): %w", env, store.Location(), err)
}

// credentialLabel is the document's optional `credential` field.
func credentialLabel(claimable *cloud.Credential) string {
	if claimable != nil {
		return statusCredentialClaimable
	}
	return ""
}

// printClaimableNote prints the one text line saying the read was made with
// the claimable deploy token; nothing for a login.
func printClaimableNote(claimable *cloud.Credential) {
	if claimable != nil {
		fmt.Printf("  %s\n", claimableReadNote(*claimable))
	}
}

// readError is err, or the claimed / expired explanation when the read was
// made with the claimable token and that token was refused.
func (t waitTarget) readError(env string, err error) error {
	if t.Claimable == nil {
		return err
	}
	if cf := claimableReadFailure(env, err); cf != nil {
		return cf
	}
	return err
}

// statusCredentialClaimable is the optional `credential` field of the status
// and wait documents: the read was made with the claimable deploy's token.
const statusCredentialClaimable = "claimable"

// claimableReadNote is the one text line that says a read was made with the
// stored claimable deploy token, and what that cannot do.
func claimableReadNote(cred cloud.Credential) string {
	note := "read with this machine's claimable deploy credential (read-only; identity and secrets are not read"
	if cred.ExpiresAt != nil && !cred.ExpiresAt.IsZero() {
		note += "; the deploy is deleted " + cred.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return note + "); `forge login` reads them"
}

// claimableReadFailure explains a refusal of the claimable token when err is
// one: the deploy was claimed (it belongs to someone's account now) or its
// token is no longer accepted. nil for any other error. Exit 2: forge could
// not look, which says nothing about the release.
func claimableReadFailure(env string, err error) error {
	switch {
	case err == nil:
		return nil
	case isClaimedError(err):
		return undeterminedf("env %q: this deploy was claimed, so its anonymous credential no longer reads it.\n"+
			"  sign in as the account that claimed it: forge login, then %s env status %s", env, Name(), env)
	case isDeadTokenError(err):
		return undeterminedf("env %q: this machine's claimable deploy credential is no longer accepted (the deploy expired or was deleted): %v\n"+
			"  deploy again: %s env deploy %s --claimable", env, err, Name(), env)
	}
	return nil
}

// signInToRead is the detail of a read the credential's scopes do not allow:
// a section degraded, not a status failed. "" when err is not that refusal.
func signInToRead(err error, what string) string {
	var ce *cloud.Error
	if !errors.As(err, &ce) || !ce.HasCode(cloud.CodePermissionDenied) {
		return ""
	}
	return fmt.Sprintf("not read: this credential lacks the scope to read %s (sign in with `forge login` to see it): %s",
		what, strings.TrimSpace(ce.Message))
}
