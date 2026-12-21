---
name: deploy/gate-run
description: Turn any command — a simulation suite, a script, a test runner in another language — into a gate a promotion can carry, with `forge gate run <name> -- <cmd>`. It runs the command, records its exit status as a gate document (.forge/gates/<name>.json), and exits with the command's own status; `forge env deploy --gate <file>` then attaches it, and `forge.RequiredGates` judges it. Use when delivery_policy.required_gates names a check forge has no verb for, or when a CI step's result should travel with the release.
applies: any
---

# Gate a promotion on any command

`required_gates` (`deploy/delivery-policy`) refuses a promote that does not
carry a `passed` gate of each required name. forge's own verbs write gate
documents with `--gate-json`; for every other check, `forge gate run` does:

```bash
forge gate run sims -- python sims/run.py            # writes .forge/gates/sims.json
forge env deploy prod "$VERSION" --yes --gate .forge/gates/sims.json
```

Everything after `--` is the command, run directly with no shell (use
`sh -c '…'` for shell syntax), with stdin, stdout, stderr and the working
directory yours. forge's own one-line verdict goes to stderr.

## The verdict

| the command | gate status | `forge gate run` exits |
|---|---|---|
| exits 0 | `passed` | 0 |
| exits N | `failed` | N |
| is not found / not executable | `error` | 127 / 126 |
| is killed by a signal S (Windows has none: a killed process exits with a code) | `error` | 128+S |
| outlives `--timeout` | `error` | 124 |

`error` means forge has no verdict from the command, which is not the same as
the release being bad. The step fails like the check would have.

**73** is forge's own failure: the command ran, but the document could not be
written (or `--record` could not record it). It outranks the command's status,
and the message carries that status.

## The document

`name`, `status`, a one-line `summary` (`python sims/run.py exited 1`), the
command's start and finish, the CI run identity, and as `details` the `command`
argv (verbatim, bounded), `exit_code` and `duration_ms`. It attests that this
command exited with this status. It does not attest that the command checks
anything, so a required name is only as strong as the script behind it. Pass
secrets through the environment, never as arguments: argv is recorded.

## Flags

- `--out <file>`: where to write it (default `.forge/gates/<name>.json` in the
  project; `.forge/*` is gitignored). A name with `/` nests; `:` becomes `_`.
- `--record <env>`: also append the gate to that env's current promotion, as
  `forge gate record <env> --from <file>` would (a control-plane env only).
- `--timeout <d>`: stop the command (SIGTERM, then SIGKILL after 10s).

The name follows the `required_gates` rule (letters, digits, `. _ : / -`, at
most 64) and cannot be `health_gate`, `required_gates` or `approval_hook`.
