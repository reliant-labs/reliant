# A setting the control plane doesn't support

An environment can declare settings that only its control plane can enforce or
deliver, for example an approval rule or a telemetry export. forge asks the
control plane what it supports. If the control plane doesn't support a declared
setting, `forge env build` and `forge env deploy` stop with an error that names
it, and nothing is promoted. Otherwise the setting would look as if it was in
force when it isn't.

Before this, forge usually printed a warning and went on. That could leave a
promotion entry for a release that never shipped.

## What stops, and what goes on

| You run                                                                     | What forge does                    |
| --------------------------------------------------------------------------- | ---------------------------------- |
| a build or deploy of a new release                                          | stops, before anything is promoted |
| a deploy of a release this environment has already run                      | warns and goes on                  |
| `forge env build <env> --release <version>` of a release it has already run | still stops for most settings      |
| any of these while the control plane can't be reached                       | this check only warns              |
| a deploy while the environment's history can't be read                      | warns and goes on, and says both   |

To roll back, use `forge env deploy <env> <version>`. It needs no new build.

When the control plane can't be reached, a later step that needs it can still fail.

On a rollback, forge does not send the release's declaration. The environment
keeps the one it had, and the warning names the setting that is not enforced.

forge does not recognise two things as a rollback: a new release made from a
`git revert`, and an older release that never ran in this environment. Both stop
like any new release.

Some checks stop a rollback too: a private flag the control plane doesn't support
([changes.md](changes.md)), and an unsupported setting met while a bundle is
written or a hosted workload is published.

## What to do

The error names the setting and the way out. Usually one of:

- upgrade the control plane;
- set the control to `mode = "audit"`, where it has one;
- remove the setting until the control plane supports it.

If the setting is already part of a release's bundle, editing the checkout is not
enough. Cut a new release without it, or replace the bundle from the edited
checkout:

```bash
forge env deploy <env> <version> --rerecord-bundle
```

That replaces the whole bundle, manifests included. Run it from the release's own
commit, with only that setting changed.

A composed release can't be re-recorded: compose a new one.

A control plane offers the license gate, the analytics mode and telemetry exports only while it can enforce or deliver them. If one of these worked for the environment before, try again in a few minutes.

## In CI

A pipeline that upgrades forge automatically can stop at this check. Pin the
previous forge version until the setting is sorted out ([install.md](install.md)).
