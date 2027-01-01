package runbookgen

// alertScope says what an alert fires for, which decides the pages its page
// links to.
type alertScope int

const (
	// scopeProject fires for the env or project as a whole.
	scopeProject alertScope = iota
	// scopeServices fires per service (its service label).
	scopeServices
	// scopeFrontends fires per web frontend.
	scopeFrontends
	// scopeIssues fires per issue, of a service or a frontend.
	scopeIssues
	// scopeTelemetry fires per declared telemetry system.
	scopeTelemetry
)

// alertText is what a generated alert page says about one built-in alert:
// what it means and how to diagnose it. It names only what forge ships, and
// holds no telemetry: a generated page is static text.
type alertText struct {
	scope    alertScope
	meaning  string
	diagnose string
}

// alertTexts is keyed by the built-in alert's ID (obsdash.AlertDefaultIDs).
// TestEveryBuiltInAlertHasText fails when a new built-in has no entry.
var alertTexts = map[string]alertText{
	"error-rate": {scopeServices,
		`More than 5% of a service's requests failed with a server error over 5
minutes. User errors (bad input, not found, permission) and cancellations do
not count.`,
		`1. The service's dashboard: which rpc, and which ` + "`code`" + `.
2. Its errors: ` + "`forge obs traces <env> --service <service> --errors`" + `, then
   one ` + "`trace_id`" + ` into the trace to see which call failed, and its logs at
   ERROR (` + "`forge obs logs <env> --service <service> --severity error`" + `).
3. ` + "`forge env status <env>`" + `: did a release just roll out? ` + "`forge obs check <env>`" + `
   judges the last one.`},
	"p95-latency": {scopeServices,
		`p95 rpc latency above 1s over 5 minutes.`,
		`1. The service's dashboard: latency by rpc, and the database panel.
2. A slow trace (` + "`forge obs traces <env> --service <service> --slow`" + `): every
   SQL statement is a span, named by its operation and table.
3. The Go runtime panel: CPU, GC pauses, goroutines.`},
	"service-silent": {scopeServices,
		`A service that normally serves traffic has served none for 10 minutes.`,
		"`forge env status <env>` (is it running and healthy?), then whatever routes\ntraffic to it."},
	"frontend-js-errors": {scopeFrontends,
		`Browser errors rose against their baseline: over 3 times the rate of the
hour before, and at least 10 errors.`,
		`The frontend dashboard and the errors' stack traces in Observability
(` + "`forge obs issues <env> --service <frontend service>`" + `); check which release
introduced them.`},
	"frontend-lcp-poor": {scopeFrontends,
		`The frontend's Largest Contentful Paint p75 is over 4 seconds (Core Web
Vitals' "poor"): most visitors wait too long for the page's main content.
It is informational and never pages.`,
		`The frontend dashboard's web vitals panels, by route. A release that grew
the bundle, a slow API call on the first render, or a large image above the
fold are the usual causes.`},
	"ai-error-rate": {scopeServices,
		`More than 10% of a service's model and tool calls (GenAI spans) failed
over 15 minutes, with at least 50 calls. A cancelled call does not count.`,
		`1. The AI hub's Errors & retries dashboard: which model or tool, and its
   ` + "`error.type`" + ` (a provider's 429s and 5xx, a timeout, a tool).
2. ` + "`forge obs traces <env> --service <service> --errors`" + `, then one trace with
   ` + "`forge obs trace <id> --transcript`" + ` for the failing call in its run.
3. ` + "`forge env status <env>`" + `: did a release just roll out? ` + "`forge obs check <env>`" + `
   judges its AI calls (` + "`ai_error_rate`" + `).`},
	"ai-tool-errors": {scopeServices,
		`One tool of a service's agent failed more than a quarter of its calls
over 30 minutes, with at least 20 calls. The alert's ` + "`tool`" + ` label names it.`,
		`The AI hub's Tools dashboard for the tool's failures and where it ran,
then a failing call's trace (` + "`forge obs traces <env> --service <service> --errors`" + `):
the tool's own span and logs say why it failed.`},
	"ai-latency": {scopeServices,
		`The p95 of a service's model calls over 15 minutes is more than twice its
p95 over the 2 hours before, with at least 50 calls in each.`,
		`The AI hub's Models & providers dashboard: one model or provider, or
all of them? A provider's slowdown, a model switch, longer answers (output
tokens) or a bigger prompt (input tokens) are the usual causes.`},
	"ai-cost-spike": {scopeServices,
		`A service's model calls spent over 3 times their usual tokens in the last
hour (input and output tokens against the hourly mean of the day before),
with at least 200,000 tokens.`,
		`The AI cost dashboard by workflow, user and agent: a loop, a runaway agent
run or one user's traffic usually stands out. ` + "`forge obs traces <env> --service <service>`" + `
finds the runs; a run's transcript shows the repeated calls.`},
	"new-issue": {scopeIssues,
		`The issue registry opened a new issue: an error group no release had
reported before. The alert's ` + "`issue_id`, `service` and `console_url`" + ` labels
name it.`,
		"Open `console_url` (or `forge obs issue <id>`) for the issue's stack trace\nand events; `first_build` says which release introduced it."},
	"issue-regressed": {scopeIssues,
		`A resolved issue came back in a later release.`,
		"`forge obs issue <id>`: which release it came back in, and its new events.\nThe fix that resolved it, and what the release changed, are where to look."},
	"issue-spike": {scopeIssues,
		`An open issue's error rate spiked against its previous day: over 5 times
its rate the day before.`,
		"`forge obs issue <id>` for the events and who they hit; `forge obs changes <env>`\nfor what changed around when it started."},
	"release-regressed": {scopeProject,
		`A promotion's health window closed and the release-health verdict is FAIL:
the release made the env worse (an error-rate rise, new or regressed issues,
an alert that opened after it) by the env's ` + "`release_health.fail_on`" + `. It
fires once per promotion; a rollback is a new promotion and is judged on its
own.`,
		`The alert carries a ` + "`why`" + ` payload (observed vs baseline, the findings, the
release and its commit range, the top issues, and the commands to run next).
` + "`forge obs check <env> --release <version>`" + ` reproduces the verdict;
` + "`forge obs issues <env> --since-release <version>`" + ` lists what it opened.`},
	"service-anomaly": {scopeServices,
		`A service's request rate, error rate or p95 latency left what is usual for
this hour of the week: it is compared with the same 15 minute slot of the
hours over the previous 4 weeks, so a normal Monday peak does not fire. It
fires only above absolute floors, only for a service with 7 days of history,
and it is a warning that never pages.`,
		`The alert carries a ` + "`why`" + ` payload (observed, baseline and spread, the window,
the releases and activity in it, the top issues, and the commands to run
next). ` + "`forge obs status <env> --service <service>`" + ` shows it now;
` + "`forge obs traces <env> --service <service> --errors`" + ` lists the failing
requests.`},
	"release-skew": {scopeServices,
		`A service keeps answering pages loaded from another release than the one
it runs, well after a promotion: from 30 minutes after it, at least 5% of the
calls whose caller named its release were skewed (another release) or
outdated (refused by the service's ` + "`skew.min_client_release`" + ` floor), held
for 15 minutes. Open tabs are not reloading (a frontend whose ` + "`skew.reload`" + `
is ` + "`off`" + `, or a runtime without the handshake), or a pod still runs an old
release. A warning that never pages.`,
		"`forge obs skew <env>` lists the releases the callers run, with their sessions\nand share; `forge env status <env>` shows whether every workload runs the\nlive release; `forge obs traces <env> --filter span.attr.forge.release.skew=skewed`\nlists the mismatched requests."},
	"uptime-check-failing": {scopeProject,
		`The platform's prober requested the check's address several times in a
row and got no acceptable answer: no response, a status the check does not
accept, or a body without the expected text. Three failures in a row is a
warning (UptimeCheckFailing), ten a critical UptimeCheckDown. The route checks
of one backend are one alert (label ` + "`backend`" + `); any other check has its own
(label ` + "`check`" + `). The summary names what fails.`,
		`Most routes of the backend failing (` + "`scope=backend`" + ` on UptimeCheckDown)
points at the service; fewer (` + "`scope=route`" + `) at those routes.
The ` + "`why`" + ` payload names each one's last status (or how the probe failed: ` + "`timeout`" + `,
` + "`dns`, `connect`, `tls`, `status`, `body`" + `), the latency and when the failures
began. ` + "`forge obs metrics query <env> uptime.check.up --group-by check --since 3h`" + `
shows the run. A failure that started at a promotion points at that release
(` + "`forge obs check <env>`" + `).`},
	"certificate-expiring": {scopeProject,
		`The certificate an https uptime check last saw expires within 14 days
(warning) or 3 days (critical). A platform-managed hostname renews itself; a
custom domain or a certificate you supply is the one to check.`,
		"`forge obs metrics query <env> tls.cert.expiry_seconds --group-by check`\nshows the time left per check."},
	"telemetry-target-down": {scopeTelemetry,
		`Scraping a declared telemetry target (forge.Telemetry) has failed for 5
minutes (` + "`up = 0`" + `): the target is down, the scrape times out, or it returns
more samples than its ` + "`sample_limit`" + `. The rule is named for the system
(` + "`<Service>TargetDown`" + `).`,
		`Is the system itself up? Then the endpoint the scrape names, from where the
collector runs, and its sample count against ` + "`sample_limit`" + `.`},
	"telemetry-check-failing": {scopeTelemetry,
		`A declared telemetry system's TCP or HTTP check has not succeeded once in
5 minutes. The rule is named for the system (` + "`<Service>CheckFailing`" + `).`,
		`Is the system itself up and reachable from where the collector runs? The
check's address and expected answer are in the env's forge.Telemetry.`},
	"crash-loop": {scopeServices,
		`The platform saw a container restart repeatedly.`,
		"The workload's logs just before each restart (`forge obs logs <env> --service <service>`),\nand `forge obs workloads <env>` for its restarts and exit reasons. A crash at\nstart is often configuration: a missing secret or an unreachable dependency."},
	"oom-killed": {scopeServices,
		`A container was killed for running out of memory.`,
		"The memory panel on its dashboard, and `forge obs workloads <env>`. Raise its\nresources in the workload's KCL if the usage is real; look for a leak (a\nheap profile: `forge obs profile`) if it only grows."},
	"memory-near-limit": {scopeServices,
		`A container has run close to its memory limit (90% by default) for 10
minutes.`,
		"The memory panel on its dashboard. Raise the limit in the workload's KCL if\nthe usage is real, before it is OOM-killed."},
	"image-pull-failed": {scopeServices,
		`A workload cannot pull its image, so it cannot start.`,
		"`forge env status <env>` for the release and image it is bound to. The usual\ncauses are an image that was never pushed, a wrong tag or digest, or\nregistry credentials the cluster lacks."},
	"evicted": {scopeServices,
		`A pod was evicted: the node ran short of memory or disk, or the pod used
more ephemeral storage than allowed.`,
		"`forge obs workloads <env>` for the eviction reason. Set requests that match\nreal usage, and keep scratch data off the container's filesystem."},
	"cron-run-failed": {scopeProject,
		`A cron job's latest scheduled run failed. It clears when a later run
completes.`,
		"The run's logs (`forge obs logs <env> --service <cron>`), and\n`forge obs workloads <env>`, which lists failed runs with their reasons."},
	"cron-missed-schedule": {scopeProject,
		`A cron job did not start a scheduled run. It clears when a later run
starts.`,
		"`forge obs workloads <env> --jobs all`: a previous run still going (with no\noverlap allowed), a suspended CronJob, or a cluster that could not schedule\nthe pod."},
	"heartbeat": {scopeProject,
		`A declared heartbeat has no ok check-in within its every + grace window (or,
with a schedule, since its last due run once grace has passed), including one
that never checked in, or its newest check-in reports error.
The alert's ` + "`heartbeat`" + ` label names the job; ` + "`reason`" + ` is missed or failed.
The next ok check-in clears it.`,
		`Check the job's scheduler and logs: did it run, and did it succeed? Then
check its OTLP endpoint and ingest headers, the env and checkin name, and
whether it sent an ok check-in. ` + "`forge obs logs <env>`" + ` shows the check-in
records; the env's forge.Alerts.heartbeats declares every (or schedule and
timezone) and grace.`},
	"ml-remediation-proposed": {scopeProject,
		`The control plane proposed an ML remediation action (cordon a node, replace
or resume a run) under the env's forge.Remediation, and it waits for a person.`,
		"`forge ml remediations --env <env> --state proposed`, then\n`forge ml remediations get <id> --env <env>` for its commands and evidence.\nApprove or decline it in the console before it expires."},
	"ml-remediation-failed": {scopeProject,
		`An ML remediation action was attempted and did not take effect, or was
refused as stale.`,
		"`forge ml remediations get <id> --env <env> --json`: its reason and evidence.\n`forge ml remediation plan <env>` shows what the planner would do now."},
	"ml-remediation-storm": {scopeProject,
		`The env's max_actions_per_hour was reached: the executor halted and every
later trigger becomes a proposal until a person resumes it.`,
		"`forge ml remediations --env <env> --state suppressed`. Many faulty nodes at\nonce usually mean a driver rollout or a fabric problem, not bad GPUs: find\nthe cause before resuming."},
	"deploy-failed": {scopeProject,
		`A promoted release did not converge.`,
		"`forge env status <env>`. To roll back, deploy the previous release:\n`forge env deploy <env> <release>`."},
	"observability-quota": {scopeProject,
		`This org's observability usage is at or over its monthly allowance
(warning from 100%, critical from 150%); the gateway is limiting ingest, so
new telemetry may be dropped.`,
		"Which service sends the most (`forge obs status <env>`), and whether a log\nline or span is noisier than it is useful. Lower sampling in the env's\nforge.Observability, or raise the allowance."},
}
