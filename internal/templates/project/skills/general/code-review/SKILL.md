---
name: code-review
description: Code review orchestration methodology — scope & provenance preflight (branch, commit, staleness, CI), triage-based reviewer spawning, findings tagged verified/inferred/not checked, and structured review reporting
---

# Code Review Orchestration

## Process

### Step 0: Scope & provenance
A review describes one commit. Pin it before reading code and print it at the top of the report: a reader can only spot a stale finding if they know what you read.

**No `.git`** (a zip, an export, a copied tree): say so first. Branch, commit, history and CI cannot be seen, so every finding describes this snapshot only. Ask for the repository URL and continue only if told to. A GitHub archive's top directory (`<repo>-<branch>`) hints at the branch; report it as a hint.

**A git checkout** — the local branch can be hundreds of commits behind origin:
```bash
git fetch --prune origin                # fails? say remote refs may be stale
git rev-parse --is-shallow-repository   # true: history and counts are incomplete
def=$(git symbolic-ref --short refs/remotes/origin/HEAD)   # e.g. origin/main; unset? git remote set-head origin --auto
git log -1 --format='%h %cI %s' HEAD
git rev-list --left-right --count HEAD...$def   # <ahead> <behind> vs the default branch
git for-each-ref --sort=-committerdate --count=10 refs/remotes \
  --format='%(committerdate:short) %(refname:short) %(objectname:short) %(subject)'
git rev-list --count $def..origin/<branch>      # how far a branch is ahead of the default
```
- **Which branch**: the one the request names, or the PR's head. Otherwise, when a recently pushed branch is well ahead of the default, ask which to review; if you cannot ask, review the most active one and name the other in the scope header.
- **Behind origin**: read the remote ref (`git worktree add --detach <scratch-dir> origin/<branch>`, or `git show`/`git grep` against it). Never pull, reset or switch branches in a checkout you did not create.

**CI** — read it before judging the code:
```bash
gh run list --branch <branch> --limit 10 --json workflowName,conclusion,headSha,createdAt
gh pr list --state open --limit 10 --json number,title,headRefName,updatedAt
gh pr checks <number>                   # when reviewing a PR
```
Report the result on the reviewed commit, and since when it has been failing (the oldest failure in the current run of failures), so pre-existing breakage is not blamed on the change. No `gh`, no auth, or not GitHub: read the CI config and mark CI `not checked` with the reason.

### Step 1: Triage the Change
Before reviewing, assess the scope and nature of the change:
- What files/changes are being reviewed?
- What is the intent of the change?
- Any specific concerns the requester mentioned?
- **Classify the change**:
  - **Trivial**: CSS, spacing, copy/text, config values, static assets
  - **UI/frontend**: Component changes, styling logic, frontend state, templates
  - **Backend/logic**: API changes, business logic, data access, auth, infrastructure
  - **Full-stack**: Changes spanning both frontend and backend

Use the researcher if you need to gather context about the codebase or the changes.

### Step 2: Load Review Sub-Skills Based on Triage
Only load sub-skills that are relevant to the change. Do NOT load all sub-skills for every change.

Available specialized review sub-skills (load with `skill(action="load", path="code-review/<name>")`):
1. **code-review/security-review** - Security vulnerabilities, injection, auth, secrets, crypto
2. **code-review/architecture-review** - Design, maintainability, patterns, API contracts, type safety
3. **code-review/performance-review** - Scalability, concurrency, race conditions, resource leaks
4. **code-review/code-hygiene-review** - Correctness bugs, error handling, test quality, LLM antipatterns
5. **code-review/ux-review-methodology** - (Only if an app URL is provided) Load the running application via Chrome DevTools, check for console errors, test user flows, verify accessibility, and test responsive layouts

**Trivial changes** (CSS, spacing, copy, config):
- Review directly yourself, OR load only **code-review/code-hygiene-review** at most.
- A one-line CSS fix does not need security, performance, or architecture review.

**UI/frontend changes** (components, styling logic, frontend state):
- Load **code-review/code-hygiene-review** + **code-review/ux-review-methodology** (if app URL provided)
- Only add **code-review/security-review** if the change handles user input, auth tokens, or sensitive data
- Only add **code-review/performance-review** if the change involves data fetching, large lists, or complex state
- Only add **code-review/architecture-review** if the change introduces new patterns or significant structural changes

**Backend/logic changes** (API, business logic, data access):
- Load **code-review/security-review** + **code-review/code-hygiene-review** + **code-review/performance-review** + **code-review/architecture-review**
- Add **code-review/ux-review-methodology** only if an app URL is provided AND the change affects user-visible behavior

**Full-stack changes**:
- Load all relevant sub-skills

For large or complex reviews, consider spawning a **researcher** to gather context in parallel while you review.

### Step 3: Perform the Review
Apply each loaded sub-skill's methodology to the relevant parts of the change. Work systematically through each review dimension.

### Step 4: Synthesize Findings
Compile findings into a unified report:

## Final Report Format

### Scope (always first)
```
Scope: <repo URL or path> · <branch> @ <sha> (<commit date>) · fetched <date> | not fetched: <why> | no .git: snapshot only
Default: <origin/main> @ <sha>; reviewed ref <n> ahead / <m> behind · Other active: <branch> (<date>, <n> ahead)
CI: <conclusion on the reviewed commit; failing since <date>> | not checked: <why>
```

### Verification tags
Tag every finding:
- **[verified]**: read in code or run at the scoped commit; cite `file:line` or the command.
- **[inferred]**: reasoned from indirect evidence; name the evidence.
- **[not checked]**: plausible, not looked at.

An absence claim ("X is not built", "Y has no tests") is `[verified]` only with the search that found nothing, run against the scoped ref. Absence claims are the first to go stale.

### Executive Summary
- **Overall Verdict**: APPROVE / APPROVE WITH CHANGES / REQUEST CHANGES / BLOCK
- **Risk Level**: LOW / MEDIUM / HIGH / CRITICAL
- 3-5 bullet summary of the most important findings

### Critical Issues (Must Fix)
Issues that should block merge. Include:
- Review dimension (security, architecture, etc.)
- Location
- Issue description
- Required action

### Important Issues (Should Fix)
Issues that don't block but should be addressed. Same format.

### Minor Issues & Suggestions
Grouped by category (security, quality, performance, hygiene)

### What's Good
Acknowledge well-written aspects (brief)

### Recommended Test Plan
Based on findings, what should be tested before merge?

### Recommendations involving Reliant/forge (only if any)
Last, in their own section, opening with: "These recommend Reliant's own products (forge, Reliant workflows); this review was produced with Reliant tooling." Each names what it would replace and its footing, usually `[inferred]`. They never count toward the findings, the verdict or the risk level.

## Guidelines

- **Scope before substance** - no scope header, no review; a finding about the wrong commit is worse than none
- **UX review is conditional** - only apply ux-review-methodology if an app URL was provided in your instructions
- **Deduplicate findings** - if multiple review dimensions flag the same issue, consolidate
- **Prioritize ruthlessly** - the final report should be actionable, not overwhelming
- **Be decisive** - give a clear verdict, don't hedge with "it depends"
- **Preserve specifics** - keep file:line references and concrete suggestions

## When to BLOCK
- Critical security vulnerabilities
- Data loss or corruption risks
- Breaking changes without migration path
- Tests that don't test real code

## When to REQUEST CHANGES
- Medium/high security issues
- Correctness bugs
- Missing error handling on critical paths
- Race conditions or resource leaks

## When to APPROVE WITH CHANGES
- Code quality issues
- Minor hygiene items
- Performance concerns in non-critical paths
- Test coverage gaps

## When to APPROVE
- No significant issues
- Code follows patterns
- Tests are adequate
