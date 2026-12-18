---
name: deploy/hosting/throwaway
description: Where a hosted deploy made only to try something goes (a smoke test, a probe, a demo, a sandbox for a guide): an organization kept for throwaway deploys, never the one holding the team's real apps. Only when using Reliant's credential helper does RELIANT_FORGE_ORG select the sandbox; explicit tokens and stored logins take precedence. Alternatively use an explicit sandbox credential. Keep the same credential selection for later commands and teardown.
---

# Throwaway deploys: a sandbox org, not your team's

A deploy made only to try something (a smoke test of a forge feature, a probe,
a demo, a sandbox for a guide you are writing) goes to an organization kept for
throwaway deploys, never to the one that holds the team's real apps. There it
is one more app, and one more project, that a person has to find and delete by
hand.

## Deploy into the sandbox org

First check which credential will be used. forge resolves an explicit `--token`
(where supported), then the env's declared token variable
(`FORGE_CONTROL_PLANE_TOKEN` by default), then a stored `forge login` for the
endpoint, and only then the credential helper. Being signed in to Reliant in
an agent's shell or terminal does not override those earlier credentials.
`RELIANT_FORGE_ORG` affects only Reliant's helper, not an explicit token or
stored login.

Before using the helper recipe, omit explicit token flags, unset the declared
token variable, and remove any stored login for the target endpoint with
`forge logout --endpoint <control-plane URL>`. Logout leaves pasted delegated
tokens alone: check that the credentials file has no remaining credential for
that endpoint without exposing its secrets. Ensure Reliant's credential
helper is configured (`FORGE_CREDENTIAL_HELPER`). If you cannot establish that
no higher-priority credential remains, use an explicit sandbox token as
described below instead; do not deploy with the org variable alone.

With those checks complete, name the org for one command:

```bash
RELIANT_FORGE_ORG=<sandbox org id> reliant forge env deploy prod
```

forge mints its token through Reliant's credential helper, and the helper mints
it in the org the variable names. You must be a member of that org; your
permissions there are the ones that apply. Nothing else changes: your session,
the daemon and other commands keep their own org.

Every later command on that app needs the same helper selection and org
variable. Recheck that no higher-priority credential has been introduced;
otherwise the command can act in another org:

```bash
RELIANT_FORGE_ORG=<sandbox org id> reliant forge env status prod
RELIANT_FORGE_ORG=<sandbox org id> reliant forge obs check prod --wait --json
RELIANT_FORGE_ORG=<sandbox org id> reliant forge app teardown
```

`--org` on `forge env deploy` does not do this: it picks the owner of a project
that a person's own `forge login` creates, and is refused for a token that
already acts in one org (which the helper's token is).

## Use an explicit sandbox token instead

With or without Reliant, an org token minted in the sandbox org also works.
On Reliant Cloud, select the sandbox organization in the web app, open
Settings → API tokens, and create the token there with the needed scopes
(`deploy:read,deploy:write` for deploying). A `forge login` session or delegated
token cannot administer tokens on Reliant Cloud.

Store the sandbox token in the env's declared token variable
(`FORGE_CONTROL_PLANE_TOKEN` by default), using your secret store rather than
committing it or printing it. Omit any explicit token flag that would override
it. Keep that same sandbox credential for every later command, including
teardown; `RELIANT_FORGE_ORG` does not retarget this token.

Only on control planes that support CLI token administration, use an authorized
human session to mint it instead:

```bash
forge cloud token create --env prod --org <sandbox org id> --name smoke --scopes deploy:read,deploy:write
```

Store the returned token in the declared token variable as above.

## When you are done

Tear the app down: `forge app teardown` deletes every env, so nothing runs or
bills. Do it even where the sandbox deletes idle apps on its own; that is a
backstop for the deploys nobody cleaned up, not the plan.

Pick an app name (forge.yaml `name`) that says what it is for (`kvs-smoke`,
`guide-static-site`): a sandbox shared by many agents is read by name.
