---
name: readiness/checks
description: The index of the 57 checks behind the readiness score. The nine areas, which checks are key, which sub-skill holds each area, how to pick a result, the commands that read CI history and merge rules, and the traps that make a green build misleading. Any language, host or CI.
emit: both
applies: any
---

# Readiness checks

Step 2 of `readiness`. Its rules apply here: read by default, and ask before you
run anything, use the owner's login or contact a live system.

## The areas

Load all three sub-skills. Each lists its checks with why they matter, how to
check them and the usual fix.

| Load | Area | Checks | Key checks | Most points |
|---|---|---|---|---|
| `readiness/checks/code` | Change management | 3 | 2 | 5 |
| | Linting | 6 | 2 | 8 |
| | Testing | 7 | 2 | 9 |
| `readiness/checks/shipping` | Releases | 10 | 2 | 12 |
| | Compatibility | 6 | 4 | 10 |
| | Data | 5 | 2 | 7 |
| `readiness/checks/running` | Security practices | 6 | 1 | 7 |
| | Observability | 8 | 3 | 11 |
| | Website and analytics | 6 | 0 | 6 |
| | **All** | **57** | **18** | **75** |

Key checks are marked **(key)** and count double. Don't add, drop or re-weight
checks to suit a result.

## Pick a result

| Result | Use it when |
|---|---|
| **In place** | You saw it working, within about the last 3 months |
| **Partly** | It exists with a real gap: it runs only on laptops, covers some of the code, or was last seen working too long ago |
| **Gap** | You looked where it would be and it isn't there, or it's there and failing |
| **Not visible** | You couldn't see it, even after asking the owner |
| **Does not apply** | The product has no use for it, or another check already covers the same fact. Say why |

- **A Gap needs a search that would have found it.** Write down what you
  searched. After a light search, the result is Not visible.
- **Date the evidence.** For In place, say when it was last seen working. If
  that's more than about 3 months ago, or the setup has changed since, use
  Partly unless something newer supports it. For a merge rule or a public page,
  the date is the day you looked.
- **One fact scores once.** If it fits two checks, use the one where it matters
  most. If the other check then has no evidence of its own, it does not apply:
  say which check covers it. For example, a missing list of required checks
  counts only under "Checks must pass before merging".
- **No CI at all?** A check that asks for a CI step is a Gap, or Partly if the
  tool runs only on laptops. "The main branch stays green" and "CI steps are
  pinned to exact versions" have nothing to judge, so they don't apply.
- **More than one repo, app or way to release?** Score each check on the weakest
  one users depend on, and name it. An app counts on its own when users install
  or call it separately. Commands that ship inside a package are part of that
  package. A thin wrapper that only installs or starts another app counts for
  release checks only. If a part is private, score the weakest part you can see,
  and say so.
- **Not a hosted service?** Checks on a running service, such as uptime, don't
  apply to a library. An app people install, unless it's a thin wrapper, still
  needs its errors collected, and its release health can come from crash or issue
  reports.
- **Never happened?** If nothing was removed in the last year, the deprecation
  check does not apply. If nothing has been released yet, release checks are
  Partly at most.
- **Ask before you leave anything Not visible.** "No" is a Gap. A specific
  answer counts: what, when, and where to see it. Mark it "the owner told us",
  and date it like any other evidence.
  A bare "yes" or "I think so" stays Not visible, and a key check left that way
  is listed beside the overall score.

## Read CI history and merge rules

These use the owner's login, so get approval first. Replace `main` with the
default branch. On another host, use its API or web pages, or ask for an export.

```bash
# GitHub
gh pr list --state merged --base main --limit 40 --json number,title,author,mergedBy,latestReviews,statusCheckRollup
gh pr checks <number> --required                          # which checks had to pass
git log --first-parent -40 --format='%h %an %s' origin/main   # includes direct pushes
gh api 'repos/{owner}/{repo}/commits/<sha>/pulls'         # empty: that commit had no pull request
gh api 'repos/{owner}/{repo}/branches/main' --jq .protection   # required checks set by branch protection
gh api 'repos/{owner}/{repo}/rules/branches/main'         # rules set by rulesets
gh api 'repos/{owner}/{repo}/branches/main/protection'    # the full settings, for admins
gh run list --branch main --event push --limit 100 --json workflowName,event,conclusion,attempt,createdAt,url
gh run list --event schedule --limit 50 --json workflowName,conclusion,createdAt,url
gh run view <run id> --log                                # read it for green runs too
gh run view <run id> --attempt 1                          # the first try of a re-run

# GitLab
glab api 'projects/:id/merge_requests?state=merged&target_branch=main&order_by=merged_at&per_page=40'
glab api 'projects/:id/merge_requests/<number>/approvals'
glab api 'projects/:id/merge_requests/<number>/pipelines'
glab api 'projects/:id'     # only_allow_merge_if_pipeline_succeeds, allow_merge_on_skipped_pipeline
glab api 'projects/:id/protected_branches'
glab api 'projects/:id/pipelines?ref=main&per_page=100'
glab api 'projects/:id/pipelines?source=schedule&per_page=50'
```

- **A repo can use branch protection, rulesets or both, so read both.** An empty
  list from one doesn't mean nothing is required. A 404 on the full settings can
  mean you lack access.
- **A direct push to the main branch is a change nobody reviewed.** Count it with
  the merged ones.
- **Say which dates the runs cover.** On a busy repo, 100 runs may be one day: add
  `--workflow <name>` for the test workflow.
- **GitLab has one setting for the whole pipeline**, not a list of required checks.

## Traps: when green isn't green

Check these before you give any CI check **In place**.

| Trap | How to catch it |
|---|---|
| A job passes while its log is full of failures | Open the log of a green run. Look for `\|\| true`, `continue-on-error` and `allow_failure` |
| `continue-on-error` means different things in different places | On a step it hides the failure, but on a job the job's own check still fails, so it blocks a merge if it's required |
| A test step passes but ran nothing | Look for "skipped", "0 collected" or "no tests" in its log, and compare the number that ran with the number that exist |
| One failure looks like many | Count distinct failures, not log lines. The same one can be logged several times |
| A job starts commands in the background, then waits | A plain shell `wait` succeeds even if they failed. Each one must be waited for by its ID |
| Browser tests skip in CI unless a variable is set | Compare how many tests ran with how many exist. Search the tests for skips that read the environment |
| A word in the commit message skips the tests | Search recent commits for `[skip ci]`, and the CI files for conditions on the message |
| Re-runs hide first failures | Look for runs with more than one attempt, and open the first |
| A check runs but isn't required | Compare each check with the required list. Ask if you can't see every rule |
| A required job is skipped | Some hosts count a skipped job as passed. Check the conditions on the job |

## Next

Go back to `readiness` for step 3 (ask the owner) and step 4 (try to disprove
each result). Don't work out the score before both.
