# Rehearse live Google and GitHub sign-in

This is the operator procedure for the [R4 cutover gate](forge-identity-cutover.md#evidence-required-before-switching-sign-in). It is not authorization to create apps, configure an environment, or change production. Forge's `--check-social` stops at the authorize URL; a person must finish each provider's flow in a browser.

## 1. Confirm the target and discover the callback

No dedicated, approved hosted Reliant end-user rehearsal target is declared in the checked-in [Reliant identity](../deploy/kcl/identity.k) or [control-plane bindings](https://github.com/reliant-labs/control-plane/blob/main/deploy/kcl/prod/main.k). The Reliant host-only `dev` identity is for local tests, not a hosted provider round-trip target. Do not substitute tenant zero, the shared dev environment, or production. **Stop until the owner names an already approved, isolated non-production target.** Then fill in these values from its declaration and release record:

| Shell variable | Where to find it |
| --- | --- |
| `PROJECT_DIR` | Checkout that declares that environment (`deploy/kcl/<env>/main.k`). |
| `CANARY_ENV`, `CANARY_IDENTITY` | Environment name and exact `ManagedIdentity.name` of its **end-user** instance. |
| `APP_ORIGIN` | Approved test app's HTTPS origin, no trailing `/`. Confirm its `config.js` has `AUTH_PROVIDER=forge`. |
| `BROKER_BASE` | The app's same-origin Reliant API base. Resolve `apis.reliant` in `config.js` against `APP_ORIGIN`, or use `APP_ORIGIN/_api/@reliant` when absent. Refuse a different origin. Do not use the app root or append `/auth` to the base. |

With a signed-in member of the target org (for scoped credentials: `identity:read` for the status/check verbs), run:

```sh
reliant forge -C "$PROJECT_DIR" cloud identity status "$CANARY_ENV" \
  --identity "$CANARY_IDENTITY"
```

Confirm the ready instance belongs to the approved target. Copy the exact **Social callback** URL this reports. It is the public issuer's `https://<issuer-host>/idps/callback`, **not** the product browser route `/auth/social/callback`, or GitHub Connect's `/auth/github/callback`. If the status has no callback, have the platform operator verify the target's identity declaration and public callback routing before creating either app. In the hosted control plane that route is admitted by `identity.social_enabled` (`IDENTITY_SOCIAL_ENABLED`); do not enable a shared switch for this rehearsal.

## 2. Provider setup and secret delivery (authorized operators only)

Use a separate OAuth client per provider for this target, with only synthetic accounts. Do not reuse Supabase, production, or integrations OAuth clients.

| Provider | Console setup | Sign-in scopes and limits |
| --- | --- | --- |
| Google | Google Auth Platform → Audience: restrict the testing audience to the named synthetic test users. Under Clients create a **Web application** OAuth client and put the discovered callback under **Authorized redirect URIs**. | Use Forge's `openid profile email` defaults. `openid` identifies the account and `email` is needed for the verified-address/link check; `profile` supplies display metadata only. No Drive, Calendar, Sheets, or offline access. |
| GitHub | Settings → Developer settings → **OAuth Apps**. Use the test app as Homepage URL and the discovered callback as **Authorization callback URL**. | Use Forge's `read:user user:email` defaults. `read:user` supplies read-only profile access; `user:email` supplies email-address access for the verified-address/link check, including private email. No `repo`, `public_repo`, or `read:org` for sign-in. Do not widen scopes to make the repo proof pass. |

Use the target's approved `forge.IdentityGoogle` and `forge.IdentityGitHub` declarations: `client_id` may be a literal public client ID or a `forge.ManagedSecret` name; `client_secret` must be a `forge.ManagedSecret` name. Use the **actual names in that declaration**. Forge's [social setup guide](https://github.com/reliant-labs/forge/blob/main/internal/templates/project/skills/forge/deploy/managed-identity/social/SKILL.md) uses `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`, `GITHUB_CLIENT_ID`, and `GITHUB_CLIENT_SECRET`. These are store keys, **not** environment variables to inject into workloads. The hosted identity reconciler reads them from the target environment's managed secret store; it does not deliver the client secrets to the broker, browser, or runtime `config.js`.

An authorized secret writer (org admin, or `secret:write` on that target) supplies one value per invocation from an approved password-manager/secret-store input over stdin. Example with a protected file reference; `KEY` is a **name**, and `PROTECTED_INPUT` is a **local path**, never the secret value:

```sh
reliant forge -C "$PROJECT_DIR" secret set --env "$CANARY_ENV" \
  "$KEY" --from-file "$PROTECTED_INPUT"
```

Never paste a value into chat, a command argument, or a PR; do not echo/read back values or use a traced shell. After the target reconciles, confirm both providers are `applied` and preflight the exact broker-facing route:

```sh
reliant forge -C "$PROJECT_DIR" cloud identity status "$CANARY_ENV" \
  --identity "$CANARY_IDENTITY" --check-social --app "$BROKER_BASE"
```

Expect both providers to pass, with `redirect_uri` exactly matching what was registered and the reported scopes matching the approved sign-in scopes. This diagnoses URL construction and broker wiring, **not** provider consent, callback completion, or a signed-in account.

## 3. Complete the provider flows and compare subjects

Repeat separately for Google and GitHub. Use a fresh browser profile without a Reliant session (or log out and close all private windows). Use a synthetic account with a known subject: ideally the UUID from the approved synthetic import fixture with the provider link already seeded (Google provider `sub`, GitHub numeric user ID, not the login name). Alternatively, use a pre-existing synthetic password account with a matching verified address, record its subject from the password session first, then sign out. Matching email or a display name is **not** proof of an unchanged subject.

1. Visit `$APP_ORIGIN/auth/sign-in`, choose the provider, and complete consent in the same browser. Confirm the provider returns through the issuer `/idps/callback` and then the app `/auth/social/callback` to a signed-in page. Do not copy a callback query string or export a network trace.
2. In the signed-in app tab, run this in the browser console. Supply the **approved same-origin** broker path and the known synthetic UUID in the two prompts; this prints only booleans and status, not the identity payload. Run the same check after a second sign-out and provider sign-in. All booleans must be true and `protectedRPC` must be 200.

   ```javascript
   await (async () => {
     const path = prompt("Approved same-origin broker path", "/_api/@reliant");
     const expected = prompt("Expected synthetic subject UUID");
     if (!path?.startsWith("/") || !expected) throw new Error("Missing fixture inputs");
     const base = new URL(path.replace(/\/+$/, "") + "/", location.origin);
     if (base.origin !== location.origin) throw new Error("Broker must be same-origin");
     const opts = { credentials: "same-origin", cache: "no-store", redirect: "error" };
     const session = await fetch(new URL("auth/session", base), opts);
     if (!session.ok) throw new Error(`Session status ${session.status}`);
     const me = await session.json();
     const rpc = await fetch(new URL("reliant.v1.ChatService/ListChats", base), {
       ...opts, method: "POST", headers: { "Content-Type": "application/json" }, body: "{}",
     });
     return { authenticated: me.authenticated === true, sameSubject: me.subject === expected,
       protectedRPC: rpc.status };
   })()
   ```

3. Check that the environment's Identity user list still has one matching synthetic account. If an import fixture was used, the original UUID must match on **both** sign-ins. Record provider, release, pass/fail and failure category only; do not record subject IDs, emails, tokens, cookies or consent URLs.

## 4. GitHub repo access is a separate, currently blocked proof

Use an owner-approved **private, disposable repository** with synthetic contents. Discover its HTTPS URL and default branch from the test repo owner; do not point at a product repo or choose a public repo that an anonymous clone could read. The synthetic GitHub account should have access only to that test repo (read is enough for clone). Start without a saved GitHub credential, PAT, SSH key, existing clone, or org installation that could independently authorize the clone. Once the approved sign-in-to-credential path exists, sign in with GitHub **once**, then use the app's **Clone repository** action on the isolated test machine and verify it opened the expected test branch/content. A **Connect GitHub** prompt or a second OAuth flow is a failure of this gate, even if cloning eventually works.

**Current stop condition:** [Forge rejects `pass_tokens` on hosted identities](https://github.com/reliant-labs/forge/blob/main/kcl/render.k), and the [Reliant broker's social callback wiring](../internal/app/login_broker.go) does not install a hook that stores the GitHub upstream credential. The existing [Supabase credential bridge](../frontends/web/src/lib/githubCredentialSync.ts) is not that hook. A hosted GitHub **sign-in** can be rehearsed separately, but cannot pass the one-sign-in private-clone gate with current wiring. Do not add a classic OAuth `repo` scope (it is broad, not repository-scoped), use an existing credential, or change the approved design to work around this. Keep the gate open.

**Who acts:** The owner names the isolated target and approves the test repository and synthetic accounts; an authorized platform operator verifies identity/callback readiness; the Google and GitHub app owners register the exact callbacks; an authorized secret writer populates the target store; and a tester completes consent and compares the evidence. None of these actions changes production or authorizes a cutover.
