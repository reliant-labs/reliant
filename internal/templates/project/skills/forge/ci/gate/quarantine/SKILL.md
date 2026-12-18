---
name: ci/gate/quarantine
description: Quarantined tests in full — a test in ci/quarantine/go/ still runs and is recorded, and `forge test capture` forgives its failure (exit 0, a QUARANTINED FAIL line, `PASS (N quarantined failures)` in `forge ci gate`) only when every failure in the stream was a quarantined test's; what keeps a lane red anyway (any panic or timeout included); entry owners and expiry; the quarantine-overdue and quarantine-unowned lint rules; turning it off; the deprecated skip-regex. Use when a lane passed with QUARANTINED FAIL lines, when quarantining or un-quarantining a flaky test, or when forge lint reports an overdue entry.
---

# Quarantined tests: run, record, forgive

Flaky = delete or fix. Quarantine is the gap between finding a flake and doing
that, not a parking lot.

## An entry

`forge test quarantine add <test> --owner <who> --issue <url>` writes
`ci/quarantine/go/<pkg dir>/<Test>.yaml` (`_root` for the module's root
package), one file per top-level test, so two quarantine changes never
conflict. `--owner` defaults to `git config user.email`; the entry expires 48h
after it is written (`--expires`). `forge test quarantine list [--overdue]
[--json]` shows owner, expiry and issue; `forge test quarantine remove <test>`
deletes the entry, in the change that deletes the test or makes it
deterministic.

## What capture forgives

Every scaffolded lane runs `go test -json` through `forge test capture`. When
the command fails and every failure in its stream is a quarantined test's (a
subtest's failure, and the parent that failed with it, count as the top-level
test's), capture exits 0 and prints on stderr, per test:

    QUARANTINED FAIL <pkg> <Test> (owner <who>, expires <when>[, OVERDUE])

The record is unchanged: `results.json` keeps the failure and `capture.json`
keeps the command's `exit_code` (its `quarantined` lists the forgiven tests),
so flake scoring and reports still see it. `forge ci gate` shows the row as
`PASS (1 quarantined failure)`, and `--json` as `quarantined_failures` /
`quarantined_overdue`.

The lane stays red, with a line saying why, when any failure is not a
quarantined test's: another test failed; a package did not build; a package
failed with no failing test (TestMain, a leak check) or printed package-level
output nothing explains; a test never finished with no panic to say why
(`os.Exit`); any test panicked or timed out; the stream stopped before a
package finished; the exit status is not 1; or the run used `-failfast`.

A panic or timeout is never forgiven, even in a quarantined test: it ends the
package's test binary, so the package's tests after it never ran, and a gate
does not pass on tests that did not run (a skip is not a pass). Delete or fix
a quarantined test that panics or hangs.

An overdue entry is still forgiven — no surprise reds — and lint reports it.

## Turning it off

`forge test capture --quarantine off …` or `FORGE_TEST_QUARANTINE=off` keeps
the command's status, always. `go test -skip "$(forge test quarantine
skip-regex go)"` still works for lanes that do not go through capture, and is
deprecated for those that do: a skipped test leaves no evidence of whether it
still flakes.

## The graveyard guard: lint

`forge lint` reports `quarantine-overdue` for every entry past its
`expires_at` (named with its owner and issue) and `quarantine-unowned` for an
entry with no `owner:`. `quarantine-overdue` warns for a release, then gates;
`quarantine-unowned` is a warning. Both are `lint.rules` dials.
