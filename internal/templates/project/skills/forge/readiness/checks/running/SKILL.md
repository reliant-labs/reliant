---
name: readiness/checks/running
description: Readiness checks for security practices, observability, and the website and analytics. Code and dependency scanning in CI, secrets, pinned CI steps, scheduled jobs, errors, logs, traces, alerts, real-user monitoring, profiling, 404s, link previews and product analytics, each with why it matters, how to check it and the usual fix, plus the security findings to list beside the score.
emit: both
applies: any
---

# Readiness checks: security practices, observability, website

`readiness/checks` has the results, the CI commands and the traps that apply to
every area. Read it first.

## Security practices

This is a review, not a penetration test. Say so in the report.

| Check | Why it matters | How to check | Usual fix |
|---|---|---|---|
| **Code and dependencies are scanned in CI (key)** | Attackers look for known mistakes, in your code and in the packages you use | Find both scan steps. Does each cover every language, and can it block? | Add the one that's missing: see below |
| **Dependencies get updated automatically** | Old versions make an urgent fix slow | Look for Dependabot or Renovate. Are its changes merged, or piling up? | Turn it on, and group small updates |
| **Dependency versions are locked** | Otherwise two builds of the same code can differ | Is the lockfile committed, and does CI refuse to change it? | Commit it, and use the locked install in CI |
| **Commits are checked for secrets** | A leaked key works until someone revokes it | Look for a scan in CI or push protection on the Git host | Turn on push protection, or add Gitleaks to CI |
| **CI steps are pinned to exact versions** | A changed step can steal the release keys | Do third-party steps and images name a full commit or digest? | Pin them, and let the update tool move the pins |
| **There is a private way to report a problem** | A finder with no contact may go public | Look for `SECURITY.md`, `security.txt`, or private reporting on the host | Add `SECURITY.md` with an address someone reads |

**Scoring the scans:** code scanning reads your own code, dependency scanning
checks the packages it uses. Both is In place, one is Partly, neither is a Gap.
Both is still only Partly if a main language is missed or a finding can't block.
A scan can be switched on in the host's settings with no file in the repo, so
look at the checks on a recent pull request, or ask.
Semgrep's community edition is a free code scanner for most languages. CodeQL is
free on public GitHub repos. The table lists free dependency scanners. Ask before
you run one: `npm audit` sends the list of packages to the registry, and
`pip-audit` can run code from the packages it checks.

| Language | Lockfile | Install that refuses to change it | Dependency scanner |
|---|---|---|---|
| JavaScript, TypeScript | `package-lock.json`, `pnpm-lock.yaml`, `yarn.lock` | `npm ci`, `--frozen-lockfile` | `npm audit` |
| Python | `uv.lock`, `poetry.lock`, pinned requirements | `uv sync --locked`, `--require-hashes` | pip-audit |
| Go | `go.sum` | the default | govulncheck |
| Java, Kotlin | Gradle lockfiles | Gradle's strict lock mode | OWASP Dependency-Check |
| Ruby | `Gemfile.lock` | Bundler's frozen setting | bundler-audit |
| Rust | `Cargo.lock` | `--locked` | cargo-audit |

If the repo already has a scanner, read its latest results first. Otherwise,
with approval, this one needs no forge project. It checks dependencies in all of
these languages, and looks for secrets. It isn't a code scanner:

```bash
forge security scan . --json             # exit 0: nothing blocks, 1: a finding blocks, 2: something didn't run
forge security scan . --history --json   # look for secrets in every commit; run the plain scan as well
forge vuln patch . --dry-run             # for fixing: the updates it would make (npm, Python, Go and more)
```

Exit 2 is never a pass. Exit 1 can also hide a scanner that didn't run, so read
`coverage` in the JSON every time. The report leaves out secret values; check
that any other scanner you use does too.

### Security findings, listed beside the score

The checks above score whether a practice exists. Also look for real problems.
List each one with `file:line`, its effect and the fix. They don't change the
score, but a serious one goes first under "Fix these first".

| Look for | How |
|---|---|
| **Access** | Pick a few routes that read or change customer data. Does each check who is asking **and** that the record is theirs? Look for admin routes with no check, and database access rules that are off |
| **Secrets** | List suspicious file names without opening them (below) |
| **CI access** | What can its tokens do? Does code from outside contributors ever run with secrets? |
| **Defaults** | Default passwords, debug modes and open ports in install and deploy files |
| **Input** | SQL or shell commands built from user input, uploads, and URLs the server fetches for a user |
| **Live site, if approved** | Security headers, cookie flags, public source maps. Email: `dig +short TXT <domain>` and `dig +short TXT _dmarc.<domain>` |

```bash
git ls-files | grep -iE '(^|/)\.env($|\.)|\.(pem|p12|pfx|key)$|credentials|service-account'
```

**Good:** every request for customer data is checked against its owner, secrets
stay out of git, and known serious vulnerabilities get fixed or have a written
reason.

**Traps:**

- Some keys are public by design: Stripe `pk_`, Firebase web config, Supabase
  anon keys, Sentry DSNs. For Firebase and Supabase, check the access rules
  behind the key instead.
- The plain scan reads files on disk, including ones git ignores. Run
  `git ls-files <file>` before you call a secret committed. Use `--history` to
  check past commits.
- A vulnerable package may not be used at run time. Say what you know.
- A security policy can be set in a `<meta>` tag or by the proxy, not only in
  the app.
- Exemptions can hide findings. List any you find in `.gitleaksignore`,
  `.gitleaks.toml`, `gitleaks:allow` comments, a `forge.yaml` or another
  scanner's settings.
- A library may leave its lockfile out on purpose. Check that its CI still
  installs known versions.
- If you didn't run a scan, write "not run". That isn't a clean result.

## Observability

Much of this lives in other tools, so ask before you score it.

| Check | Why it matters | How to check | Usual fix |
|---|---|---|---|
| **Failed scheduled jobs get noticed (key)** | A job can fail, or never start, for weeks | Read the history of each scheduled job. Has one been failing for days? Who is told? | Send failures to a channel someone reads, and alert when a job doesn't run |
| **Errors are collected (key)** | You hear about a crash before the customer writes | Trace one real failure from the code to where someone would see it | Add an error tracker, or connect the one they pay for |
| **Metrics and logs** | They show what broke, and when | Can you follow one request by its ID? Are passwords and personal data left out? | Write structured logs with a request ID |
| **Traces** | They show which part of a slow request is slow | Look for OpenTelemetry or a vendor's library, and a recent trace | Turn on automatic OpenTelemetry |
| **Alerts reach a person (key)** | A graph nobody is watching helps nobody | Ask what alerts exist, who gets them, and when one last fired | Add one alert on errors in the tool they already use, and test it |
| **Real-user monitoring (RUM)** | Your laptop isn't your customer's phone | Look for speed and error data from real browsers | Send web-vitals to the tool they already use |
| **Profiling** | It shows which code uses the time and memory | Can someone get a profile from production, or a copy of it? | Turn on the language's own profiler |
| **Uptime checks or a status page** | You learn it's down from outside, not from users | Ask what checks the site from outside, and where customers look | Add a free uptime check on the main page and API |

```bash
# file names only, because a matching line can hold a key
rg -l -i --hidden -g '!.git' -g '!node_modules' 'opentelemetry|\botel|sentry|bugsnag|rollbar|datadog|newrelic|prometheus|web-vitals' .
rg -n -i 'pprof|py-spy|async-profiler|pyroscope' .
rg -nU 'catch\s*(\([^)]*\))?\s*\{\s*\}|except[^\n]*:\s*pass\b|rescue nil' .   # errors thrown away
```

| Language | Structured logs | Profiler |
|---|---|---|
| JavaScript, TypeScript | pino, winston | `node --cpu-prof` |
| Python | structlog, JSON logging | py-spy |
| Go | slog, zap | pprof |
| Java, Kotlin | Logback with JSON | async-profiler, Java Flight Recorder |
| Ruby | semantic_logger | stackprof |

OpenTelemetry covers traces in all five. Its data can go to the tool they
already have. Reliant's hosted observability also takes errors, logs, metrics
and traces from any app, with an account (`observability/monitoring-only`).

**Good:** the team hears about a failure before a customer reports it, and can
find the cause from the logs.

**Trap:** alerts often live in a cloud console or a monitoring tool. Write "the
code has no alert rules", never "there are no alerts", until the owner has
answered. A library in the package list proves nothing: look for data it sent.
A health check may prove only that the process is running.

## Website and analytics

Get approval first. Load a few pages one at a time, as a visitor would: home,
pricing, one feature page, one article, and one made-up address.

| Check | Why it matters | How to check | Usual fix |
|---|---|---|---|
| **Missing pages return 404** | Search engines list error pages as real ones | Load a made-up address and read the status | Return 404 from the server or the host's settings |
| **Links show a preview when shared** | A bare link gets fewer clicks | Look for title, description and image tags in the HTML as served | Add Open Graph tags on the server or at build time |
| **The first load is light** | Slow pages lose people on phones | Add up the compressed size of the scripts and images | Split the code, shrink images, load the rest later |
| **HTTPS is enforced** | Visitors and passwords stay private | Does the `http://` address redirect? | Turn on the redirect at the host |
| **Privacy policy and terms are public and up to date** | Customers and app stores ask for them, and rely on what they say | Find them, and compare them with what the product does and the services it sends data to | Publish or update them, and get a lawyer to read them |
| **Product analytics on key steps** | You can see where people give up | Follow sign-up and the main task. Is each step recorded once? Does anyone look? | Record three to five steps that answer a real question |

With approval, this checks titles, previews, broken links and missing pages on
any site, with no forge project:

```bash
forge site audit https://example.com --max-pages 20   # a live site; it also checks up to 350 links
forge site audit dist                                 # a build directory, with no live requests
```

Accessibility is scored only with `--browser` and axe-core installed. Otherwise
write "not run". `--json` leaves out the notes about skipped pages and links, so
read the plain output too. It doesn't measure speed: use the browser's own
Lighthouse for that.

**Privacy policy and terms:** In place means public and consistent with what the
product does. Public but out of date is Partly. If you could check only that
they're public, say so.

**Good:** pages load quickly, shared links look right, missing pages say so, and
a few events answer real questions.

**Trap:** load a page twice before you report it. Tests, caches and consent
banners change what each visit shows. A page that builds itself in the browser
can look empty in the raw HTML. Analytics can run on the server or only after
consent, so an absent script proves nothing. Never say the app meets or fails a
law or a standard.
