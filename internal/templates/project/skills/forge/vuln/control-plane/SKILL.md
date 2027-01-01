---
name: vuln/control-plane
description: SBOMs and vulnerabilities on an env whose release ledger is a control plane (`forge.ControlPlane`), hosted on Reliant Cloud or running on your own cluster — the control plane as the authoritative scanner, what a deploy does there (the cut uploads SBOMs and skips the grype database and the local scan, `FORGE_VULN_DB_PULL=always` to scan locally too, the bounded wait for a pending scan before an enforced `vuln_gate` judges the promotion, the control plane's verdict printed after the rollout and `vulnerabilities.scan` in `--json`), the SBOM upload and its re-sends, and `forge vuln list|show|sbom|patch` reading the control plane's findings. Use when a deploy prints "scanned by the control plane", "scan pending", or a promotion is refused `vuln_gate_unscanned` while the scan was pending.
---

# Vulnerabilities on a control-plane env

An env that declares `forge.ControlPlane` keeps its releases there, and **the control
plane is authoritative**: it scans the SBOM it receives and its findings are the
record. That holds wherever the env runs: Reliant Cloud, or your own cluster and
registry with only the release ledger on the control plane. The control plane
enforces `vuln_gate` once it advertises `enforces-vuln-gate`; until then forge
judges a ledger-only env's promotion with the control plane's findings, and nothing
for one the control plane converges. Reliant Cloud refuses only from a recorded
`delivery_policy` (`deploy/delivery-policy/vuln-gate`). Reading findings from
a control plane needs a token with the `vuln:read` scope, which `deploy:read` does
not imply.

**What a deploy does** when the control plane advertises `vuln-sbom-upload`:

| Step | What happens |
|---|---|
| Cut | SBOMs generated and uploaded as always. **No database download and no local scan**: one line, `[build] vulnerabilities: scanned by the control plane at <url> …`. `FORGE_VULN_DB_PULL=always` scans here too (advisory; downloads the database when missing or a day old) |
| Before the promote | With `vuln_gate` enforce, no `--override-vuln-gate`, and a gate that will judge the release (a control plane that advertises `enforces-vuln-gate`, or forge for a ledger-only env), a scan still **pending** on the control plane is waited for, up to 2 minutes, so the promotion is not refused `vuln_gate_unscanned` because the scan is queued. A control plane that refuses the promote `vuln_gate_unscanned` with `vuln_scan_pending` (every unjudged scan queued or running there) is retried every few seconds within the same 2 minutes; one that predates the field refuses at once, as before. Past the budget the refusal is final, and says the scan was pending: retry once `forge vuln list <env> --release <v>` shows a verdict |
| After the rollout | With `vuln-findings`, the control plane's verdict, read as `forge vuln list` reads it: a `scan` line under the plan (counts, `vuln_gate` verdict, `→ forge vuln list <env> --release <v>`), and `vulnerabilities.scan` in `--json` (`state` scanned, pending or unread; `verdict`, `determined`, `counts`, `blocking`, `pending`, `reason`, `next`). A pending scan is waited for within 30s counted from the promote write, so the wait overlaps the rollout; past it the deploy prints `pending` and the command. Never fails the deploy; `--no-wait` reads once |

Not done for an anonymous (`--claimable`) deploy, an env whose `vuln_gate` is `off`,
or a release whose SBOMs the control plane did not keep (the cut says why).
Measured server-side: a scan takes p50 5s, p95 33s once it starts.

**A promotion can succeed with a warning**, an anonymous one included: stderr
prints `warning: Release …`, and `--json` has it as `vulnerability_warning`. These
are the control plane's own sentences about a known vulnerability, a missing scan
or a missing SBOM that it will refuse in a later release. Fix it in the next
release. For an anonymous deploy, tell your user before they claim it.

**Upload.** After a cut, forge uploads each SBOM to the control plane when it
advertises the `vuln-sbom-upload` capability (or `vuln-findings`, which implies it);
the machine ledger keeps its own copy whatever the control plane does with it, and
an index of which SBOM describes each artifact of the release
(`<ledger>/<project>/sbom-index/<release>.json`, written by every cut whichever
ledger the env uses). A control plane that does not take SBOMs yet (no such
capability, or `RecordReleaseSBOM` Unimplemented), or that could not be asked, gets
one line from the cut naming the release and how they will be re-sent, and the
release is recorded **pending** in that index. The next cut to a control plane that
takes them re-sends the pending releases first (at most 5 per cut, oldest first; a
warning per failure, never a failed cut; a release is given up on after 10 cuts).
An anonymous (`--claimable`) deploy prints none of this.

**Re-sending a release: `forge vuln sbom push --release <v>`** sends a release's
SBOMs from this machine's ledger to the env's control plane now; safe to re-run.
Statuses, how each artifact's SBOM is found, `--sbom`, exit codes and its JSON:
`vuln/sbom-push`.

**Reads.** `forge vuln list`, `show`, `sbom`, `scan --deployed` and `patch` for such an
env read the control plane's findings when it advertises `vuln-findings`, mapped into
the same `forge.dev/vuln-list/v1` document and the same exit codes. Without a sign-in,
or without `vuln:read`, they exit 4 (refused); a control plane that does not serve
findings yet exits 2, never a guess from this machine's ledger, which holds none of
its releases (`FORGE_LEDGER=machine` reads that ledger instead, for releases it
holds). `forge vuln scan --image <ref@sha256:…>` scans an image of that env yourself.
