---
name: deploy/unsupported-setting
description: A build or deploy that stops because the env's control plane doesn't support a declared setting ("it does not advertise …", "does not judge", "does not enforce it yet"). What stops, why a rollback goes on with a warning, and the ways out. Use on such a refusal, on a "[declare] Warning" naming a setting, or when CI starts failing after a forge upgrade.
---

# The control plane doesn't support a declared setting

forge asks the env's control plane what it supports before it records what the
env declares. A setting it doesn't support stops `forge env build` and
`forge env deploy` before anything is promoted, because the setting would
otherwise look as if it was in force. Earlier versions usually warned and went on.

## Get past it

1. Read the error: it names the setting and the way out.
2. Pick one, and tell the user which protection is missing meanwhile:
   - upgrade the control plane;
   - `mode = "audit"`, where the control has one;
   - remove the setting until the control plane supports it.
3. Declared in a release's sealed bundle? Editing the checkout doesn't change it.
   Cut a new release, or replace the bundle from the edited checkout:
   `forge env deploy <env> <version> --rerecord-bundle` (not for a composed release).
   That replaces the whole bundle, manifests included: run it from the release's
   own commit, with only that setting changed.

Never remove an approval, a signature check or another gate just to get a deploy
through: ask the user first.

A control plane offers the license gate, the analytics mode and telemetry exports only while it can enforce or deliver them. If one of these worked for the environment before, try again in a few minutes.

## Rollbacks go on

Deploying a release the env has already run warns and goes on. The env keeps the
declaration it had. When the env's history can't be read, the deploy goes on too
and says so. Re-running `forge env build` for such a release still stops for most
settings, so roll back with `forge env deploy <env> <version>`, not a rebuild.

Not recognised as a rollback: a new release from a `git revert`, or an older
release that never ran in this env. A private flag the control plane doesn't
support stops a rollback too (`observability/changes`), and so does an
unsupported setting met while a bundle is written or a hosted workload is
published.

When the control plane can't be reached, this check only warns; a later step that
needs it can still fail.

## CI started failing after a forge upgrade

Pin the previous forge version, sort the setting out, then upgrade again
(`migration-upgrade`).
