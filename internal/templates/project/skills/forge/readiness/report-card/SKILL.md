---
name: readiness/report-card
description: The scored report card the readiness review ends with. The points for each result, how to work out each area score and the overall score, the Markdown template (score, unanswered questions, at a glance, fix these first, every check in five parts, how sure we are), a worked example, and the checks to make before handing it over.
emit: both
applies: any
---

# The readiness report card

Step 5 of `readiness`. Fill this in after the results have been challenged.

## Points

`readiness/checks` says when to use each result.

| Result | Points | Key check |
|---|---|---|
| **In place** | 1 of 1 | 2 of 2 |
| **Partly** | 0.5 of 1 | 1 of 2 |
| **Gap** | 0 of 1 | 0 of 2 |
| **Not visible** | left out | left out |
| **Does not apply** | left out | left out |

## Scores

1. **Area score** = points earned ÷ points possible × 100, on the checks you
   could assess: In place, Partly or Gap.
2. **An area needs at least 3 settled checks, and at least 2 of them must be
   assessed.** Settled means assessed or Does not apply. Otherwise the area is
   **"Not scored"** and stays out of the overall score, so one result never sets
   an area's score. Still list its checks. The score can't show a Gap here, so
   name any key one beside the overall score.
3. **Overall score** = all points earned ÷ all points possible, across the
   scored areas. It isn't the average of the area scores.
4. **Always write the overall score with "based on X of Y checks".** X counts
   only the checks that affect the score: In place, Partly or Gap, in a scored
   area. Y is all 57, minus those that don't apply.
5. **List every key check that's still Not visible right beside the overall
   score**, in any area, scored or not. This is an owner's review, so call them
   "Unanswered questions" and say how to find each answer. Leaving a check out
   can make a score look better than it should.
6. Round to whole numbers, and show the points so the reader can redo the sum.

No letter grades, and no comparison with other companies. If no area can be
scored, give no overall score.

**Points don't show how serious a gap is.** A small gap costs as much as a bigger
one, unless the bigger one is a key check. That's deliberate, so nobody picks
weights to suit a result. "Fix these first" ranks by effect on users instead.

## Every check has five parts

| Part | What to write |
|---|---|
| **Check** | Its name, as in `readiness/checks`, with "(key)" if it is one |
| **Result** | One of the five |
| **What we saw** | The evidence, with a link or `file:line`. For In place, when it was last seen working. For a Gap, what you searched. For an owner's answer, "The owner told us" |
| **Why it matters** | What it costs this product's users: time, money or data |
| **How to fix** | The smallest change that works. For In place, "Nothing to do". For Not visible, what to look for and where |

If the fix is a setting, a tool they already have or a free one, say so.

## Template

```markdown
# Production readiness report card: <product>

**Overall: <score> out of 100, based on <X> of <Y> checks** (<earned> of <possible> points)

**Unanswered questions:** <how many, or "None">. These key checks aren't in the score.

- <The key check, as a question.> <Where to look, or who to ask.>

<If an area that isn't scored has a key Gap: "Not in the score: <check>, a Gap".>

**Date:** <date>
**Covers:** <repos and commits, environments, live site>

<What you read, what you ran with approval, and what you didn't run. Say that
this is a review, not a penetration test or a compliance audit.>

## At a glance

| Area | Score | Points | Checks assessed | In one line |
|---|---|---|---|---|
| Change management | **<score>** | <earned> of <possible> | <n> of <n that apply> | <the most useful fact> |
| Linting | | | | |
| Testing | | | | |
| Releases | | | | |
| Compatibility | | | | |
| Data | | | | |
| Security practices | | | | |
| Observability | | | | |
| Website and analytics | | | | |
| **Overall** | **<score>** | <earned> of <possible> | <X> of <Y> | |

Key checks count double. Checks we couldn't see are left out of the score.
<If an area is "Not scored", write that as its score and put "–" for its points.
Say that its points and assessed checks aren't in the Overall row, but its checks
still count in Y.>

## Fix these first

1. **<The fix, as an action.>** <Why it matters, in one sentence.>

## Details

### <Area>: <score, or "Not scored">

| Check | Result | What we saw | Why it matters | How to fix |
|---|---|---|---|---|
| <one row for every check in the area> | | | | |

### Security findings

<Real problems, each with file:line, effect and fix. Not part of the score.
Never print a secret's value. Write "None found" or "Not looked for".>

## How sure we are

<Who challenged the results, and how many changed. What rests on reading alone.
What the owner told you, and which checks it affects. Which checks were Not
visible or Does not apply, and why.>
```

**Fix these first** holds at most three items. They must be confirmed and matter
to users. Rank them by effect, not by points: a serious security finding comes
before a cheap way to raise the score. Write "Nothing urgent" if none qualify.

## A worked example

Acme Invoices is an invented product, reviewed on 12 March. Four rows from its
report:

| Check | Result | What we saw | Why it matters | How to fix |
|---|---|---|---|---|
| End-to-end tests run in CI (key) | **Partly** | `e2e/pay.spec.ts:12` skips unless `E2E_URL` is set, and CI doesn't set it. The other 6 tests ran | A broken payment page would reach customers | Set `E2E_URL` in the CI job. It's a one-line change |
| Backups are on (key) | **In place** | The owner showed us a backup from 11 March in the database host's console | Without one, a mistake would lose every invoice | Nothing to do |
| A restore has been tested (key) | **Gap** | The owner told us nobody has tried one | If the data is lost, nobody knows whether the backup works, or how long customers would wait | Restore last night's backup to a new database and time it |
| Flaky tests are tracked | **Not visible** | The CI history we could read covers only 7 days, and the owner wasn't sure | People stop trusting tests that fail at random | Look for re-runs in the last 3 months of CI history |

The sum, as if a report had only these two areas:

| Testing | Result | Points |
|---|---|---|
| Tests run on every change (key) | In place | 2 of 2 |
| The main branch stays green | Partly | 0.5 of 1 |
| Supported versions and platforms are tested | Does not apply | left out |
| End-to-end tests run in CI (key) | Partly | 1 of 2 |
| Coverage is reported | Gap | 0 of 1 |
| Flaky tests are tracked | Not visible | left out |
| Performance is checked for regressions | Gap | 0 of 1 |
| **Testing: 50** | 5 of 6 checks | **3.5 of 7** |

| Data | Result | Points |
|---|---|---|
| Backups are on (key) | In place | 2 of 2 |
| Point-in-time recovery | Not visible | left out |
| A restore has been tested (key) | Gap | 0 of 2 |
| Audit trail of who changed what | Not visible | left out |
| Customer data can be exported and deleted | In place | 1 of 1 |
| **Data: 60** | 3 of 5 checks | **3 of 5** |

Overall: 3.5 + 3 = 6.5 points earned, of 7 + 5 = 12 possible. 6.5 ÷ 12 = **54**,
based on 8 of 11 checks. The 11 leaves out the one check that doesn't apply. A
full report does the same sum across all nine areas.

**Unanswered questions:** none here, as all four key checks have a result. If
nobody could say whether backups are on, the report would list this beside the
score:

> - Are backups on? Look for the latest backup in your database host's console.

**Working alone:** Acme has one developer, so "A second person reviews changes"
doesn't apply. The area still has 3 settled checks, and 2 of them are assessed,
so it gets a score:

| Change management | Result | Points |
|---|---|---|
| A second person reviews changes (key) | Does not apply | left out |
| Checks run on every change | In place | 1 of 1 |
| Checks must pass before merging (key) | Partly | 1 of 2 |
| **Change management: 67** | 2 of 2 checks | **2 of 3** |

## Before you hand it over

- Every check has a row and all five parts. Every area has a row too.
- The points add up, and the overall score says how many checks it's based on.
- Every In place says when it was last seen working, and every Gap says what was
  searched or what the owner told us.
- Each check names the app or release path it scores, if there's more than one,
  and says if a private part wasn't seen.
- Every Not visible was asked about first. The key ones are listed beside the
  overall score, with how to find each answer.
- No secret values, customer data or passwords appear anywhere.
- Nothing claims the app meets or fails a standard.
- Scans and tests that didn't run say "not run".
- Links and line numbers match the commit named at the top.
- The top fixes still apply on the latest commit.

Then go back to `readiness`: offer to fix the first item (step 5), and make a web
page only if the owner wants one (step 6).
