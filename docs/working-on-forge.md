# Working on forge itself

This is the detail behind the short rules in the repo-root `reliant.md`, which every agent
session loads. The testing and CI detail is in `docs/ci.md`, semver in `docs/versioning.md`,
the changelog and release train in `docs/releasing.md`, and formatting in `CONTRIBUTING.md`.

## You are running INSIDE forge: do not kill it

The agent session reading this is itself hosted by a forge process. Commands
that stop forge, or that match processes by name, terminate **your own
session** and every agent working alongside you; nothing gets reported back.
Never run `pkill forge`, `killall forge`, `pkill -f forge` or any
pattern-matched kill, nor `kill` against a PID you did not personally start.

`forge env down <env>` / `--all` will not stop the process running it or any
of its ancestors (it walks its own parent chain first and reports what it
skipped), but it still stops every OTHER stack it reaches, including ones other
agents depend on: run `--all` only when you mean every stack on the machine, and
prefer `forge env down <env>` from inside the project you started.

**To clean up, be surgical.** Remove only containers you created, by explicit
name (`docker rm -fv <name>`: `-v` also removes the anonymous volumes every
image that declares a `VOLUME`, postgres included, leaves behind). Stop only a
PID you started and recorded; leave every pre-existing container, process and
stack alone (another agent almost certainly depends on it). **Leaving a stack
running is the correct outcome**: it costs a little memory; a pattern-kill costs
the session, the other agents, and the work.

## Philosophy

> Forge is your LLM's best friend. It aims to scaffold a production app from day
> 0, with hooks and seams that allow the LLM to introspect, and connect your app
> to best practices like middlewares, deployments, env promotion, monitoring and
> more. It must support the happy-path 80/20 rule: 80% of users get out of the
> box happy path, but the last 20% of users are never disempowered. We provide
> escape hatches and primitives for users to build upon.

Read this before proposing a design. It rules out whole categories of answer:

- **Production from day 0, not a toy that graduates.** A scaffold that works
  only in dev, and must be replaced before shipping, has not saved anyone work
  — it has deferred it to the moment they can least afford it. What forge
  scaffolds on day 0 is the same thing that runs in prod, configured
  differently.
- **Declarative over imperative.** The state of the world is DECLARED in files
  under version control, and something converges reality to it. A setup step
  that must be _run_, in order, against a live system, is a step that can be
  skipped, half-completed, or lost when a teammate clones the repo. If a
  provisioning story requires a CLI invocation, that is a smell to be designed
  out, not documented around.
- **Primitives, not modes.** An enum of three blessed configurations is not a
  primitive; it is three products, none of which is the one a given user needs,
  and it leaves dead branches in every project that picked one. Ship the real
  thing wired up, and expose the seams that let it be rewired.
- **Working defaults, not empty ones.** A scaffolded field left blank is not
  neutral — it is a broken app plus a scavenger hunt. Scaffold values that make
  the thing RUN, and make replacing them a one-line edit in a file that already
  exists.
- **The 20% are never disempowered.** Every default is overridable, every
  generated file has an owned seam beside it, and no convenience is implemented
  as a wall.
- **Never stand in for another tool.** forge never parses, interprets or
  emulates a Dockerfile, or any other tool's input format, to do that tool's
  job: a re-implementation drifts from the real semantics and becomes a second
  builder to maintain. If docker or buildx is missing, fail with a clear error
  naming the fix.

## Package boundaries: the worked example in this repo

The framework guide's package-boundary idioms apply here first. Concretely:
`templates.Render` serves eleven unrelated template categories. It knows only
the one-method `selfDefaulting` interface, declared at the consumer — not any
payload's shape. An earlier version type-asserted one concrete struct and
reached into another domain's package, which made the shared renderer the
obvious place for every domain to special-case. See
`internal/templates/self_defaulting_test.go`, which pins the boundary rather
than the behaviour. A reach for a third interface method is the signal to ask
whether you are modelling the consumer's need or the implementation.

## New lint rules warn before they gate

A new lint rule or lane, or a severity raised from warning to error, must not
turn a consumer's gate red the day they pin the release that ships it. Every
rule `lint.rules` can grade has a row in `internal/cli/lint/lint_rollout_table.go`:
write `IntroducedIn: nextRelease`, never a version, and a `Grace` with a reason. The
release that ships the rule fills in which one it is, and `GatesFrom` is the minor
after that. Do not name either version in a skill or doc: a pull request cannot
know it. Below `GatesFrom` a project sees the findings as warnings with a "new in vX; gates from vY" note, in every output mode; at `GatesFrom` they
gate. `lint.rules` still wins (`{rule: error}` opts in early, `{rule: warn}`
extends the grace). `TestEveryGradableRuleDeclaresItsRollout` fails a rule with
no row. Tightening an existing rule is the same act: move its ID from
`shippedRules` to a `nextRelease` row in `newRules`, and if
`internal/releasekey/released.txt` lists the rule, delete that line. A rule that
must gate on arrival breaks every pinned consumer: that is the owner's call, so ask first.
Mechanism: `internal/cli/lint/lint_rollout.go`; consumer-facing: the `ci` skill;
how rollout rows meet the release cut: `docs/releasing.md`.

## A fix to a template a project owns ships a codemod

A scaffold-once file (an internal package's `observe_chain.go`, `cmd/<bin>/cmd/serve.go`)
is the project's from birth, and an edited Tier-2 starter (`Taskfile.yml`,
`.golangci.yml`) is too: changing its template reaches only projects scaffolded
after the change. So a template change existing projects need ships, in the same
PR or right after it, a template-fix codemod (`internal/codemod/templatefix.go`:
`registerTemplateFix`, its version `releasekey.Next`) that turns the old output into the
new. `forge project upgrade` applies it on the crossing, and an uncached `forge generate`
names the files still in the old shape (`Advise`). Its test renders today's
template, reverts the fix, and requires the codemod to restore the render byte for
byte, so the two cannot drift. A cosmetic change (a comment) needs none.
