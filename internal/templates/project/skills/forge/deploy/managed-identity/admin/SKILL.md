---
name: admin
description: Administer a hosted env's managed-identity users with forge cloud identity — status, users, invite, set-roles, reset, lock/unlock, revoke-sessions, delete, export, the identity line of env status/deploy, the identity:read/manage scopes, password-set codes and --return-code, public sign-up, forge:identity-subject columns.
---

# Administer a hosted env's users

After deploying the environment, use the public control-plane management API (`controlplane.v1.IdentityService`) through Forge:

```bash
forge cloud identity status prod                  # state, issuer, apps, deliveries, Mail: none|smtp|platform|sandbox, social callback, owners pending
forge cloud identity status prod --check-social   # per social provider: redirect_uri == the callback?
forge cloud identity users prod --query person@example.com --page-size 20 --json
forge cloud identity invite prod --email person@example.com --role member [--role operator] [--return-code]
forge cloud identity set-roles prod --user person@example.com --role member   # --none removes every console role
forge cloud identity reset prod --user person@example.com [--return-code]
forge cloud identity lock|unlock prod --user person@example.com
forge cloud identity revoke-sessions prod --user person@example.com
forge cloud identity delete prod --user person@example.com                     # asks; --yes skips the question
forge cloud identity export prod                  # export every user now; prints a short-lived download URL
# Continue a listing: forge cloud identity users prod --page-token <nextPageToken> --json
```

`users` shows each user's last sign-in (the newest successful password, passkey or IdP check Zitadel recorded; `-` for none) and how many users match across every page. `status` says why there is no instance (not declared, refused, or created on the reconciler's next pass) and names the owner and sharer environments.

`export` exports the instance on demand (every user, password hashes included, in Zitadel's import format; one export per 15 minutes) and prints a signed URL valid for minutes: the URL is a credential, so never paste it anywhere shared. It needs `identity:manage` and, for a person, the `identity:manage` grant as `--return-code` does; it is refused where the control plane has export switched off.

### The identity line of `env status` and `env deploy`

A hosted env that declares `forge.ManagedIdentity` gets one line in `forge env status <env>`, read from its control plane: `identity: ready`, `identity: provisioning (creating)`, `identity: degraded: <delivery>` or `identity: failed: <reason>`. It never changes `env status`'s exit code. `forge env deploy` (and `env status --wait`) **waits on it**: a release whose rollout succeeded reports `rollout succeeded; waiting on identity: …` until the identity is ready. Still provisioning at the deadline is the timed-out exit (retry the wait); failing or degraded at the deadline, or a refused declaration at once, is exit 1. A control plane that cannot be asked (no identity API, a credential without `identity:read`) is reported as `identity: unknown: …` and never holds a deploy.

`--user` takes a user id or an exact email (resolved through `users`; an ambiguous one is refused). Every verb accepts `--json`. Choose the recipient explicitly; never infer the owner's email from the agent's session. There is no password flag, bootstrap password or production seed user, and no response carries a password or token, except the one-time code `--return-code` asks for.

`set-roles` replaces the user's **console-managed** roles with exactly the `--role` values. Roles with `members_from = "declared"` are converged from KCL: naming one is refused, the ones a user holds are kept, and `delete` refuses a user who holds one (the next reconcile would recreate them). Change those in `deploy/kcl/identity.k`. `lock` is reversible with `unlock`; `delete` is not. `revoke-sessions` ends sign-in sessions; access tokens already issued stay valid until they expire.

### Who may call it

The endpoint comes from that env's `ControlPlane` KCL. Credentials resolve as for every verb: `--token`, the declared token env var, then this machine's sign-in (the host's credential helper when one is set, so under Reliant no extra login is needed; else the stored `forge login`). The org comes from the authenticated control plane and the env id is looked up by exact project/name; there is no org override.

| what | needs |
|---|---|
| `status`, `users` | the `identity:read` scope |
| every verb that changes a user (`invite`, `set-roles`, `reset`, `lock`, `unlock`, `delete`, `revoke-sessions`), `export`, and any `--return-code` | `identity:manage` (implies read), held by an **org admin** |

A person's session is checked against their org role and their identity grants (owners and admins hold both scopes). A **machine credential** (an org access token, a Reliant agent's session token) is accepted when it is scoped to the org and carries the scope; a `--return-code` from one also needs its acting user to still hold the `identity:manage` grant. A Reliant session or a `forge login` credential does not carry the identity scopes itself: when the control plane answers that one is missing, forge exchanges the credential for exactly that scope (`AccessTokenService/ExchangeToken`, for an hour, in memory only, and only while the person behind it holds the grant) and retries. A `--token` or the token env var is used exactly as given and must already carry the scope.

`status` reports the current state even while provisioning or refused. Every verb fails closed on an identity that is not ready, an unknown role, a declared/read-only role or a missing scope: fix the reported cause; do not bypass it with an internal reconciler credential.

### Getting a credential to a person

`invite` creates the account (or grants roles to an existing one, `created=false`). An account with no credential yet is issued a one-time **password-set code**, which the scaffolded `/auth/reset` page redeems (it sets the password and signs the person in). `reset` issues one for any account; their current password keeps working until it is redeemed. Codes are single use and expire within the hour unless the env declares otherwise: `ManagedIdentity.code_lifetime` (`"30m"`, `"24h"`, up to `"7d"`) sets how long that env's password-set codes live, and no per-invite flag changes it. The code works like a password, so lengthen it only where codes travel by hand (an env with no mail), and still deliver a `--return-code` link right away. The command prints when the code lapses and the `reset --return-code` that issues a fresh one; reissuing is the remedy for `Code is expired (CODE-QvUQ4P)`.

**Without mail** (no `smtp`, and the control plane's platform delivery is not on for the env, or `email.delivery = "none"`), `GetIdentityStatus` reports `mail_delivery: IDENTITY_MAIL_DELIVERY_NONE` and `status` shows `Mail: none`; with platform delivery it shows `Mail: platform` (or `sandbox` for an unclaimed org, whose mail is captured, not sent). Then the control plane **refuses** `invite` (for an account that needs a code) and `reset` with FailedPrecondition naming `smtp`, rather than succeed and send nothing. An `identity:manage` caller passes `--return-code` (`return_code` on the rpc): the code comes back, with the env's reset link already filled in (`<app>/auth/reset?userID=…&code=…&orgID=…`, built from the application's `login_uri`), and you deliver it over a channel you control (your own mailer, a message, an admin screen). With mail, the code is emailed instead.

Where the link points: an explicit `login_uri` on the application always wins. Without one, the deployed control plane builds it from the first bound domain, and an env that has neither gets the bare code with no link. **Once control-plane #1115 is deployed** (merged, not yet in a prod release), an identity's `login_uri` and its reset links default to the env's single hosted frontend, at its oldest live custom domain or else its platform hostname. An env with several hosted frontends must still declare `login_uri`.

The code is a credential: never print it into a shared log or return it from an endpoint anyone can call. **forge scaffolds no invite UI**; an admin screen of your own calls `IdentityService.InviteUser` / `SendPasswordReset` with `return_code`, or mints a code from the app's broker with `devidp.MintPasswordResetCode(ctx, userID)`.

### Public sign-up is off outside development

The scaffolded broker serves `POST /auth/register` in development only, so a deployed app is **invite-only** until the env's config sets `auth_self_signup: true`; invite as above. Opting in lets anyone who can reach the app create an account under an address nobody verified and be signed straight in, so first make every bind-by-email check `devidp.User.EmailVerified` (`auth/authorization`). The sign-in screen offers "Create an account" only when the broker serves it (`GET /auth/options`).

### App rows that belong to a user: `forge:identity-subject`

A column holding the identity user id (the token's `sub`) declares `COMMENT ON COLUMN users.external_id IS 'forge:identity-subject';` (`=email` for a login email), and the console links its rows to that user and back. Mark it only when this identity issued the values; another IdP's ids would open the wrong person. The console reads as `forge_ro`, so `forge lint` flags a subject column that role cannot read. Details: `forge project annotations --kind column`.
