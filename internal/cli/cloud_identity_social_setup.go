package cli

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"

	"github.com/reliant-labs/forge/pkg/release"
)

// showIdentitySocialSetup reads the existing status and combines it with the
// selected identity's declaration. It does not read the env's secret store or
// start an OAuth intent. One identity per invocation keeps callbacks and store
// keys from different instances out of the same set of instructions.
func showIdentitySocialSetup(ctx context.Context, out io.Writer, client cloudCaller, req map[string]any, env, requested string, identities []release.ShapeIdentity) error {
	names := identityNames(identities)
	name, err := pickIdentity(env, requested, names)
	if err != nil {
		return err
	}
	idx := slices.Index(names, name)
	if idx < 0 {
		fmt.Fprintln(out, "No managed identity declared locally. Declare Google or GitHub in ManagedIdentity.social before setting up OAuth.")
		return nil
	}
	id := identities[idx]
	if id.Runtime == release.IdentityRuntimeHost {
		fmt.Fprintln(out, "This identity runs on the host. Use the callback printed by forge env up for this checkout's own dev IdP.")
		return nil
	}
	if id.Runtime != release.IdentityRuntimeHosted {
		fmt.Fprintln(out, "This identity has no known hosted runtime. For a local identity, use the callback printed by forge env up for this checkout's own dev IdP.")
		return nil
	}
	if id.ShareWith != "" {
		fmt.Fprintf(out, "This identity is shared from environment %q. Run --setup-social in the owning environment; do not set provider credentials in the sharer.\n", id.ShareWith)
		return nil
	}
	if len(id.Social) == 0 {
		fmt.Fprintln(out, "No social providers declared locally for this identity. Add forge.IdentityGoogle or forge.IdentityGitHub to ManagedIdentity.social first.")
		return nil
	}
	sel, err := identitySelector(ctx, client, env, name, names)
	if err != nil {
		return err
	}
	docs, _, err := identityStatuses(ctx, client, req, []string{sel}, false, "")
	if err != nil {
		return err
	}
	doc := docs[0]
	ownerID := doc.OwnerEnvironmentID
	if doc.OwnerEnvironment != nil && doc.OwnerEnvironment.ID != "" {
		ownerID = doc.OwnerEnvironment.ID
	}
	if ownerID != "" && ownerID != fmt.Sprint(req["environmentId"]) {
		fmt.Fprintln(out, "The control plane reports a shared instance. Run --setup-social in the owning environment; do not set provider credentials here.")
		return nil
	}
	if !doc.HasInstance || doc.Refused != "" {
		fmt.Fprintln(out, "No usable hosted identity instance reported. Run status without --setup-social to diagnose the instance; do not register an OAuth callback yet.")
		return nil
	}
	callback := socialCallbackFor(doc)
	// The callback is an issuer URL, not a place to carry credentials, state,
	// or codes. Do not echo a malformed value supplied by the control plane.
	u, err := url.Parse(callback)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path != "/idps/callback" {
		fmt.Fprintln(out, "No usable HTTPS issuer callback reported. Verify the hosted identity and public /idps/callback route before registering an OAuth app.")
		return nil
	}
	writeIdentitySocialSetup(out, env, id, callback)
	return nil
}

func writeIdentitySocialSetup(out io.Writer, env string, id release.ShapeIdentity, callback string) {
	fmt.Fprintf(out, "OAuth setup for %s / %s (instructions only)\n", env, id.Name)
	fmt.Fprintf(out, "Callback: %s\nRegister this exact issuer URL, not the app's /auth/social/callback page.\n", callback)
	emitted := false
	for _, provider := range id.Social {
		switch provider.Type {
		case release.IdentitySocialGoogle:
			fmt.Fprintln(out, "\nGoogle: Google Auth Platform → Clients → Web application. Set Authorized redirect URIs to the callback above; configure the consent audience for intended users.")
			fmt.Fprintln(out, "Sign-in scopes: openid and email for identity and verified email; profile supplies display metadata. Do not request Google API scopes or offline access just to sign in.")
		case release.IdentitySocialGitHub:
			fmt.Fprintln(out, "\nGitHub: Settings → Developer settings → OAuth Apps. Set Authorization callback URL to the callback above.")
			fmt.Fprintln(out, "Sign-in scopes: read:user and user:email for profile and verified email. Repository and organization scopes are not needed for sign-in.")
		case release.IdentitySocialApple:
			fmt.Fprintln(out, "\nApple: Certificates, Identifiers & Profiles → Identifiers → Services IDs → your web sign-in Services ID → Sign in with Apple → Configure. Add the callback above to Return URLs and its host to Domains. One Services ID takes several Return URLs, so keep the ones already there.")
			fmt.Fprintf(out, "Private key: the .p8 file of key %s (team %s), whole, with --from-file. Apple lets you download it once. The issuer signs its own client secrets with it, so there is none to renew.\n", provider.KeyID, provider.TeamID)
			fmt.Fprintln(out, "Sign-in scopes: name and email. Apple sends the name at a person's first sign-in only, and a private relay address when they choose Hide My Email.")
		default:
			fmt.Fprintf(out, "\nProvider %q is unsupported by this setup guide; no configuration instructions are provided for it. Configure it separately.\n", provider.Type)
			continue
		}
		emitted = true
		fmt.Fprintf(out, "Declared scopes: %s\n", strings.Join(provider.Scopes, " "))
		if provider.ClientIDSecret == "" {
			fmt.Fprintln(out, "Client ID is declared as a public literal in KCL; no client-ID store key is needed.")
		}
		for _, key := range []string{provider.ClientIDSecret, provider.ClientSecretSecret} {
			if key == "" {
				continue
			}
			fmt.Fprintf(out, "  %s secret set --env %s -- %s\n", Name(), shellQuote(env), shellQuote(key))
			// A hosted identity's inputs belong under the reserved prefix,
			// the names the control plane's reconciler reads. A name
			// elsewhere under RELIANT_IDENTITY_ still works; say where it
			// belongs before anyone stores a value under it.
			if want := release.IdentityInputSecretName(key); want != key {
				fmt.Fprintf(out, "  (rename %s to %s in the declaration first: a hosted identity's inputs belong under %s; then set that name)\n", key, want, release.IdentityInputSecretPrefix)
			}
		}
	}
	if !emitted {
		return
	}
	fmt.Fprintln(out, "\nAn authorized operator runs the commands from this project's checkout, providing each value via stdin or --from-file. Never put a value in argv, KCL, or chat. The guide does not read or set secrets.")
	fmt.Fprintf(out, "After the providers show applied, run:\n  %s cloud identity status --identity %s --check-social -- %s\n", Name(), shellQuote(id.Name), shellQuote(env))
	fmt.Fprintln(out, "Optionally add --app <broker-base> before -- to start the intents through your app. --check-social checks the provider authorize URL and redirect_uri; it does not complete consent or the callback, prove a signed-in session, or verify repository access. Finish each provider flow in a browser separately.")
}
