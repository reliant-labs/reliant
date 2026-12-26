package cli

import "testing"

// skillSearchInventory is the discoverability inventory: for each user-facing
// forge feature, the phrases a user or agent types when they want it, and the
// skill `forge skill search` must put first. docs/skills/discoverability.md is
// the same table with the measurement that motivated it. A phrase that starts
// landing elsewhere means a new or edited skill took it: fix that skill's
// keywords or description, or move the phrase here if the new skill is the
// better answer.
var skillSearchInventory = []struct {
	feature string
	want    string
	queries []string
}{
	{"Site speed, Core Web Vitals", "observability/site-speed", []string{"speed insights", "page speed", "core web vitals", "web vitals", "obs vitals", "lighthouse", "slow page loads"}},
	{"SEO and accessibility (site audit)", "deploy/static-site/seo", []string{"seo", "google ranking", "search engine optimization", "sitemap", "open graph tags", "site audit", "accessibility", "a11y", "wcag", "screen reader", "alt text"}},
	{"Product analytics", "observability/product-analytics", []string{"product analytics", "who uses my app", "page views", "funnel", "retention", "google analytics", "active users", "conversion rate"}},
	{"Custom product events", "observability/product-events", []string{"track custom events", "track a button click"}},
	{"Session replay", "frontend-runtime/telemetry/replay", []string{"session replay"}},
	{"User sessions", "observability/sessions", []string{"user sessions", "what did the user do", "fullstory"}},
	{"Error tracking (issues)", "observability/query/issues", []string{"error tracking", "sentry", "exceptions in production", "crash reports", "grouped errors"}},
	{"Logs and traces", "observability/query", []string{"logs", "search logs", "tail logs", "production logs", "traces", "distributed tracing", "slow endpoints", "apm"}},
	{"Metrics", "observability/metrics", []string{"custom metrics", "prometheus metrics"}},
	{"Continuous profiling", "observability/profiles", []string{"profiling", "cpu profile", "flame graph", "memory leak", "pprof"}},
	{"Alerts", "observability/alerts", []string{"alerts", "alerting", "pagerduty", "slack alerts", "notify me when errors spike"}},
	{"Uptime checks", "observability/uptime", []string{"uptime", "uptime monitoring", "is my site down", "pingdom", "certificate expiry", "uptime results", "availability", "downtime", "outages", "is my site up", "obs uptime"}},
	{"Status page", "observability/status-page", []string{"status page", "statuspage"}},
	{"Cron heartbeats", "observability/heartbeats", []string{"cron monitoring", "heartbeat", "dead man's switch", "missed scheduled job"}},
	{"Dashboards", "observability/dashboards", []string{"dashboards", "grafana"}},
	{"DORA metrics", "observability/dora", []string{"dora metrics", "dora", "deployment frequency", "lead time for changes", "lead time", "change failure rate", "time to restore", "mttr", "obs dora"}},
	{"Deploy verification", "observability/check", []string{"did my deploy work", "verify a deploy", "canary analysis"}},
	{"Release health", "observability/release-health", []string{"release health"}},
	{"Audit log", "observability/audit-log", []string{"audit log", "audit trail", "who changed what"}},
	{"LLM observability", "observability/ai", []string{"llm observability", "token usage"}},
	{"AI evals", "observability/ai/evals", []string{"ai evals"}},
	{"Edge and bot traffic", "observability/edge", []string{"bot traffic", "ai crawlers"}},
	{"Telemetry export", "observability/destination", []string{"datadog", "export telemetry"}},
	{"Digest", "observability/digest", []string{"weekly digest"}},
	{"Feature flags and experiments", "observability/changes", []string{"feature flags", "feature flag", "a/b test", "ab testing", "experiments", "launchdarkly", "gradual rollout", "remote config"}},
	{"Experiment results", "observability/changes", []string{"experiment results", "a/b test results", "is my experiment significant", "experiment readout", "obs experiments"}},
	{"Test results and analytics", "ci/test-report", []string{"test results", "test analytics", "test history", "slowest tests"}},
	{"Code coverage", "testing/code-coverage", []string{"code coverage", "coverage", "diff coverage", "codecov", "untested code", "coverage report"}},
	{"Flaky tests", "testing/flakes", []string{"flaky tests", "flaky", "intermittent test failures", "test flakes"}},
	{"Test quarantine", "ci/gate/quarantine", []string{"quarantine a test"}},
	{"Retrying failed tests", "ci/retry-failed", []string{"retry failed tests"}},
	{"Dependency vulnerabilities, SBOM", "vuln", []string{"vulnerabilities", "dependency vulnerabilities", "cve", "snyk", "sbom", "vulnerable packages"}},
	{"Security scan (secrets, licenses, supply chain)", "vuln/security-scan", []string{"security scan", "secret scanning", "leaked secrets", "gitleaks", "supply chain security"}},
	{"Secrets", "secrets", []string{"secrets", "secret management", "store a password", "vault", ".env file"}},
	{"Database backups and restore", "db/backups", []string{"backups", "database backup", "restore database", "point in time recovery", "pitr"}},
	{"Rate limiting", "api/rate-limit", []string{"rate limit", "rate limiting", "throttling", "too many requests"}},
	{"Transactional email", "deploy/email", []string{"email", "send email", "transactional email", "smtp", "sendgrid"}},
	{"Pricing and cost", "compare", []string{"pricing", "hosting cost", "how much does it cost", "vercel alternative"}},
	{"Billing holds", "deploy/hosted-capacity", []string{"billing", "deploy queued on billing"}},
	{"Custom domains", "deploy/domains", []string{"custom domain", "dns", "https certificate"}},
	{"Preview environments", "deploy/preview", []string{"preview environments", "pr previews", "preview deployments"}},
	{"Rollback (roll forward)", "deploy/release", []string{"rollback", "roll back a deploy"}},
	{"Querying prod data", "db/query", []string{"query production database", "read prod data"}},
	{"Seed data", "db/seeding", []string{"seed data", "fake data"}},
	{"Migration lock analysis", "db/analyze", []string{"migration locks", "zero downtime migration"}},
	{"File uploads, object storage", "storage/blobstore", []string{"file upload", "s3", "object storage"}},
	{"Redis, cache, queues", "deploy/key-value-store", []string{"redis", "cache", "job queue"}},
	{"Cron jobs", "deploy/hosting/cron", []string{"cron", "scheduled job"}},
	{"Managed Postgres hosting", "deploy/hosting", []string{"managed postgres", "database hosting"}},
	{"Authentication", "auth", []string{"authentication", "login"}},
	{"Sign-in methods", "auth/frontend", []string{"passkeys", "magic link"}},
	{"API keys", "auth/api-keys", []string{"api keys"}},
	{"Calling an LLM", "llm", []string{"call an llm", "openai"}},
	{"Debugger", "debug", []string{"debugger", "breakpoint"}},
	{"License compliance", "ci/license", []string{"license compliance"}},
	{"CI workflows", "ci", []string{"github actions"}},
	{"Production readiness review", "readiness", []string{"production readiness", "production ready", "readiness review", "report card", "scorecard", "launch checklist", "ready to launch"}},
}

// An agent that searches for a feature by the words it knows (a third-party
// product, a synonym, a question) must land on the forge skill that has it,
// or it reaches outside forge for something forge already does.
func TestSkillSearchInventoryLandsOnFeatureSkills(t *testing.T) {
	for _, f := range skillSearchInventory {
		for _, q := range f.queries {
			results, err := searchSkills(q)
			if err != nil {
				t.Fatal(err)
			}
			if len(results) == 0 {
				t.Errorf("%s: search %q: no skills, want %s", f.feature, q, f.want)
				continue
			}
			if top := results[0]; top.Skill.Path != f.want {
				t.Errorf("%s: search %q: first is %s (score %d), want %s", f.feature, q, top.Skill.Path, top.Score, f.want)
			}
		}
	}
}
