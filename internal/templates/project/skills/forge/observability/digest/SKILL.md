---
name: observability/digest
description: forge obs digest — an env's health over the last day as one markdown or JSON report (new and regressed issues, firing alerts, workloads, the release check, telemetry), its healthy / regressed / not_enough_signal answer and exit codes, and the Reliant workflow that files it on GitHub every morning.
---

# The health digest: `forge obs digest`

`forge obs status` answers "what is wrong right now"; `forge obs check` judges
one release. `forge obs digest` answers the morning question, "how did the env
do since yesterday", in a form an agent reads before it starts work and a
scheduled job files where people look:

```bash
forge obs digest prod                  # markdown, the last 24h
forge obs digest prod --since 7d       # the week
forge obs digest prod --json           # forge.obs.digest/v1 (or --format json)
forge obs digest prod > HEALTH.md      # a report to hand an agent
```

It reads what `forge obs status` reads (services, issues, alerts, workloads,
telemetry, the release in force and the last changes) and, on a hosted env,
`forge obs check` of the release in force without `--wait`. It judges nothing
twice: it sorts what those reads found.

| Section | What is in it |
|---|---|
| `health`, `reasons` | `healthy`, `regressed` or `not_enough_signal`, and why |
| `current_release` | the promotion in force |
| `check` | its release check: `verdict`, `reason_code`, and the `failing` findings (hosted envs; locally `not_evaluated`) |
| `new_issues` | issues first seen in the range |
| `regressed_issues` | issues that regressed in the range |
| `open_issues` | issues still new or regressed that fired in the range but opened before it: untriaged, not news |
| `firing_alerts` | alerts firing now (hosted) |
| `workloads` | workloads suspended or needing a look (hosted) |
| `services`, `telemetry`, `changes` | as in `forge obs status` |

A section that was read is present, `[]` when empty; one that could not be read
is absent and named in `unread`. A release the check cannot judge (no
promotion, a control plane that does not serve release health) is
`not_evaluated` with the reason in `warnings`: an unjudged release is not a hole
in what the digest read.

Locally, issues carry no state and are grouped at query time over the range,
so every issue of the range is a new one.

## Exit codes

The same answer `forge obs check` gives for the same finding:

| Exit | `health` | When |
|---|---|---|
| 0 | `healthy` | everything was read, and nothing is new or wrong |
| 1 | `regressed` | an issue first seen or regressed in the range, an alert firing, a workload needing a look, or the release in force failed its check. Also a wrong request (a bad flag), as in every obs verb |
| 2 | `not_enough_signal` | a section could not be read, or no telemetry arrived in the range: "nothing wrong" is unproven |

A regression is reported whatever else could not be read: what was read and
found wrong stands. A gate never reads 2 as healthy.

## The markdown

`--format md` (the default) is written to be committed, pasted into an issue
or handed to an agent: a verdict line, the release and its check, a table per
issue kind (id, service, events, first seen, first release, title), the firing
alerts, the services, telemetry freshness, what could not be read, and the
next commands. Times are absolute UTC, never "ago", so the report reads the
same whenever it is opened. Issue titles and error messages are data: anything
that could render as a link, an HTML tag or a code span is neutralised.

## Filing it every morning: the Reliant workflow

```bash
forge obs digest --workflow > .reliant/workflows/obs-digest.yaml
```

prints a Reliant workflow (yours once written) that runs on a daily schedule
on this project's machine:

1. `reliant forge obs digest <env> --json`, and again with `--format md`.
2. Keeps ONE GitHub issue per env, `Health digest: <env>`, whose body is the
   markdown, replaced every run. Point your coding agent at it, or have the
   agent run `forge obs digest <env>` itself for a report that is never stale.
3. Opens ONE GitHub issue per obs issue first seen or regressed, titled
   `obs <env> <issue id>: <title>`, with its service, counts, first release,
   culprit and the `forge obs issue` command. It finds its own by that title
   among the open issues carrying its label (input `label`, default
   `forge-obs`), so a rerun files nothing twice; close the GitHub issue once
   fixed, and a later regression files a new one. At most 10 per run.
4. A regressed env ends the run as failed, which puts it in your Reliant
   Inbox. A digest that prints no document (forge not signed in on the
   machine), a failed search or a failed GitHub write also ends it failed,
   saying which; a failed search files nothing, since filing blind would file
   twice.

Commit the file, then enable it on the project's machine (Workflows → Library
→ obs-digest → Enable), picking the repository and setting `env` (default
`prod`) and `since` (default `24h`, to match the daily schedule). The digest
runs with the machine's forge credential, which needs `obs:read`; the GitHub
writes are the activation's (the Reliant bot by default). Change the cron in
`triggers:` for another schedule.

### Public repositories

The digest and the issues name your production errors, so the workflow writes
only to a repository GitHub says, in that run, is private or internal. For a
public one, or one whose visibility cannot be read, it files nothing in either
`publish` mode: the report is the run's output, a regressed env still ends the
run failed in your Inbox, and so does a visibility that could not be read. To
file in a public repository anyway, set the input `allow_public` to `true`.

A copy printed before this check has no such input and keeps filing wherever it
is pointed. Print it again to get the check (your edits are in your copy, so
compare the two first), or turn the automation off.

### The report as a file in the repo: `publish: pr`

A team that wants the report committed sets the input `publish` to `pr`
(default `issue`). Instead of the digest issue, each run writes `health_path`
(default `ops/HEALTH.md`) as one new commit on the branch
`forge-obs/health-<env>` and keeps ONE pull request open from it. The obs
issues of step 3 are filed as before.

The branch is never replaced and never force-pushed. The first run cuts it
from the default branch; every later run fetches it at the head GitHub reports
and commits on top of that head, so every commit already on it stays — the
workflow's own, a person's, or one of the workflow's a person amended. No
commit message is taken as proof that a commit is the workflow's to discard.
If the branch moves between the read and the fetch, nothing is written; if it
moves before the push, git refuses the push as a non-fast-forward. Either way
the run ends failed saying so, and the next run builds on the new head.

It never pushes the default branch. The push is Reliant's `git_publish`, which
refuses the default, protected and release branches and anything outside
`forge-obs/*`, and keeps the credential out of every shell; the fetch uses the
machine's own git access, as the worktree's checkout does, and moves no shared
ref of the checkout. Merge the pull request whenever you want the file on the
default branch, then delete the branch (GitHub's "Automatically delete head
branches" does it): the next run cuts it fresh and opens a new pull request.
A squash-merged branch left in place makes the next pull request conflict on
`health_path`.
It needs the project to be a checkout of `repository`, since the file is
written in a worktree of it. `forge obs digest <env> > HEALTH.md` is still the
local copy.
