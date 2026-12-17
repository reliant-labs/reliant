# Flake quarantine

Flaky = delete (owner, 2026-11-01). An entry here is the gap between finding a
flake and deleting (or rewriting deterministic) the test, never a parking lot.

- One file per test: `go/<package dir>/<Test>.yaml` (`_root` for the module
  root), written by `forge test quarantine add`; the test name is the file name.
  Flat `key: value` lines: lang, package, test, owner, issue, reason,
  signature, quarantined_at, expires_at (+48h), commit, run.
- Every gate skips the tests listed here (`go test -skip`, through GOFLAGS:
  `scripts/quarantine.sh`) and names them in its summary: the merge gate, the
  release gate. A quarantined test cannot turn a gate red.
- Past `expires_at` the entry is overdue and still skipped: control-plane's pr
  sweep opens the PR that deletes the test and its entry (`forge lint`'s
  quarantine-overdue rule only warns, `forge.yaml`).
- Delete the entry in the change that deletes or fixes the test.
