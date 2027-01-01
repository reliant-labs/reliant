// File: internal/cli/lint/lint_rollout_table.go
//
// The rollout declaration of every rule lint.rules grades — see
// lint_rollout.go for how the project's pin reads the declaration.
//
// TestEveryGradableRuleDeclaresItsRollout fails for a rule in gradableRules
// with no row here, so a new lane cannot ship without choosing when it gates.
//
// ── Adding a rule ────────────────────────────────────────────────────────
//
// A new rule's row says nextRelease, never a version, and opts in to a warning
// window with a reason:
//
//	{IntroducedIn: nextRelease, Grace: &rolloutGrace{Reason: "Give projects time to fix existing findings"}, Rules: []string{"my-new-rule"}},
//
// It warns through the release that first ships it and gates from the minor
// after. Which release that is, the release decides: nextRelease reads as
// NEXT_VERSION until the bookkeeping of the release that carries the rule
// records it in internal/releasekey/released.txt, and as that release from
// then on. The row is never edited. A version written by hand goes wrong when
// the change merges after a tag (forge#3785, forge#3874: every later release
// was refused), so TestRolloutRowsAreWellFormed refuses one no release has cut.
//
// Tightening a rule moves its ID from shippedRules to a nextRelease row here;
// if released.txt lists the rule, the same change deletes that line.
//
// The rows with a version predate nextRelease. In them Until is exclusive: it
// becomes the effective GatesFrom used by lint and upgrade reports, and it is
// always the minor after IntroducedIn, a release whose tag really carries the
// rule (TestGraceRowsNameAReleaseThatCarriesTheirRule). No row reopens a
// window closed in #2410 (none before v1.10.0).
//
// A rule whose commit missed the tag its row names ships in the next release
// and warns through that release before it gates, which nextRelease does by
// itself. The owner decided this for the cohort first declared as v1.9.0
// (2026-11-21, forge#2638, "Move whole cohort": tag v1.9.0 predates every one
// of them, so they ship in v1.10.0 and gate from v1.11.0), and the rule holds
// for every row since: crud-table-unowned was declared v1.10.0, missed that
// tag, and ships in v1.11.0.

package lint

import (
	"slices"
	"strings"

	"github.com/reliant-labs/forge/internal/linter/callerpath"
	"github.com/reliant-labs/forge/internal/linter/migrationlint"
	"github.com/reliant-labs/forge/internal/linter/seo"
	"github.com/reliant-labs/forge/internal/linter/slowtest"
	"github.com/reliant-labs/forge/internal/linter/staticexport"
	"github.com/reliant-labs/forge/internal/linter/testwait"
	"github.com/reliant-labs/forge/internal/releasekey"
	"github.com/reliant-labs/forge/pkg/dbanalyze"
)

// nextRelease is the IntroducedIn of a rule no release has shipped yet.
const nextRelease = releasekey.Next

// rolloutGroup is a set of rules that share a declaration.
type rolloutGroup struct {
	IntroducedIn string
	Grace        *rolloutGrace
	Fix          string
	Rules        []string
	// unreleased is set by resolveRows, never declared: the row says
	// nextRelease and no release has recorded its rule.
	unreleased bool
}

// rolloutGrace explicitly grants a warning window to a newly introduced rule.
// Until is the first release that gates (left empty in a nextRelease row, which
// gates from the minor after it ships); Reason records why the rule needs grace.
type rolloutGrace struct {
	Until  string
	Reason string
}

// shippedRules have gated since they shipped. The versions are the first
// release each was found in, from comparing the rule IDs in the tagged sources
// (v0.1.40 is the oldest release the table was audited against, so it reads
// "at or before").
var shippedRules = []rolloutGroup{
	{IntroducedIn: "v0.1.40", Rules: []string{
		"banner-tier1-missing-generated-header",
		"banner-tier2-missing-scaffold-header",
		"banner-unclassified",
		"component-drift/orphan-entry",
		"component-drift/undeclared-component",
		"cross-tier-derived-symbol",
		"destructive-change",
		"duplicate-migration-version",
		"forge-config-deps",
		"forge-config-unreachable",
		"forge-generated-file-edited",
		"forge-generated-file-unverified",
		"forge-optional-deps-guard",
		"forge-proto-markers",
		"forge-proto-options",
		"forge-time-bucket-session-tz",
		"forge-vendored-proto-drift",
		"forgeconv-computed-field-unwritten",
		"forgeconv-create-request-nullability",
		"forgeconv-deps-are-interfaces",
		"forgeconv-frontend-env-forge-owned",
		"forgeconv-frontend-hook-test-shape",
		"forgeconv-frontend-hook-tests",
		"forgeconv-frontend-process-env",
		"forgeconv-frontend-stores-no-server-data",
		"forgeconv-guarded-field-written",
		"forgeconv-handler-file-size",
		"forgeconv-handler-tests-use-tdd",
		"forgeconv-internal-package-contract-names",
		"forgeconv-internal-package-missing-contract",
		"forgeconv-one-service-per-file",
		"forgeconv-optional-dep-marker-position",
		"forgeconv-outbound-io-no-rpc",
		"forgeconv-read-only-field-unwritten",
		"forgeconv-service-dir-consistency",
		"forgeconv-unwrapped-domain-error",
		"gen-missing-header",
		"gen-missing-source",
		"generated-code-ignored",
		"machine-local-state-tracked",
		"no-dotenv",
		"no-down-migration",
		"non-timestamp-migration-version",
		"scaffold-not-customized",
		"set-not-null-without-backfill",
		"shellbuild-tokens/retired-token",
		"typed-config-guardrail",
		"unsafe-add-not-null-column",
		"volatile-default",
		"workaround-cmd-not-in-binaries",
		"workaround-testing-extras",
	}},
	{IntroducedIn: "v0.1.44", Rules: []string{
		"forge-fixture-rejected",
		"forge-fixture-unverified",
		"forgeconv-config-service-name",
		"forgeconv-list-filter-optional",
		"hosted-image-base/host-bearing-image",
		"migration-version-below-merged-head",
		"pdb-blocks-drain",
		// forge lint --static-export
		"static-export-config-routes",
		"static-export-dynamic-config",
		"static-export-dynamic-segment",
		"static-export-middleware",
		"static-export-next-headers",
		"static-export-next-image",
		"static-export-not-exported",
		"static-export-route-handler",
		"static-export-server-action",
		"static-export-trailing-slash",
	}},
	{IntroducedIn: "v0.1.45", Rules: []string{
		"enum-value-used-before-commit",
		"invalid-adopts-directive",
		"non-transactional-statement",
	}},
	{IntroducedIn: "v0.1.46", Rules: []string{
		"flux-force-on-data",
		"flux-job-ttl",
		"flux-job-unhashed",
		"forgeconv-bun-dollar-placeholder",
		"forgeconv-bun-literal-question-mark",
		"identity-share-with",
		"migration-compat-conflict",
		"migration-compat-reason",
		"migration-compat-undeclared",
	}},

	// The rules below joined `forge lint` (or were tightened) after warn-first
	// existed, and each warned for a grace window. #2410 closed those
	// windows, so these rows no longer soften findings at any pin.

	// Tightened: a warning until v0.1.46, a gate since.
	{IntroducedIn: "v1.0.0", Rules: []string{
		"forge-column-markers", // #1042: COMMENT ON TABLE/VIEW markers, and the lane now gates
	}},
	// Tightened: no longer silenced by an svcerr import (#1112).
	{IntroducedIn: "v1.0.0", Rules: []string{
		"forgeconv-no-handler-error-mapping",
	}},

	// forge lint --closed-sets (#1082).
	{IntroducedIn: "v1.0.0", Rules: []string{"forge-closed-set"}},
	// forge lint --db-grants (#1172).
	{IntroducedIn: "v1.0.0", Rules: []string{
		"forge-db-grants-undecided", "forge-db-grants-unverified",
	}},
	// Commit policy: a generated file only tooling reads (the proto
	// descriptor) is never committed.
	{IntroducedIn: "v1.0.10", Rules: []string{"tool-derived-file-tracked"}},
	// forge lint --go-markers (#1039).
	{IntroducedIn: "v1.0.0", Rules: []string{"forge-go-markers"}},
	// forge lint --graph (#968, #1017).
	{IntroducedIn: "v1.0.0", Rules: []string{
		"forge-graph-assemble", "forge-graph-audience", "forge-graph-unreachable",
	}},
	// forge lint --slow-tests (#925).
	{IntroducedIn: "v1.0.0", Rules: []string{
		"forge-slow-test-inputs", "forge-slow-test-unmarked",
	}},
	// forge lint --tracing (#993).
	{IntroducedIn: "v1.0.0", Rules: []string{
		"forge-tracing-log-without-ctx",
	}},
	{IntroducedIn: "v1.0.0", Rules: []string{
		"forge-tracing-contract-uninstrumented", "forge-tracing-raw-http-client", "forge-tracing-raw-sql-open",
	}},
	// forge lint --secrets (#1131).
	{IntroducedIn: "v1.0.0", Rules: []string{
		"openbao-wildcard-read",
		"secrets-cluster-kind", "secrets-env-not-rendered", "secrets-es-policy", "secrets-escrow-in-cluster",
		"secrets-immutable-pin", "secrets-key-coverage", "secrets-out-of-band-reason", "secrets-single-owner",
		"secrets-unreferenced-key",
	}},
	// Least-knowledge Deps rules (#968, #996, #1173) and the D3 / tx / error rules.
	{IntroducedIn: "v1.0.0", Rules: []string{
		"forgeconv-deps-surface",
	}},
	{IntroducedIn: "v1.0.0", Rules: []string{
		"forgeconv-activity-declared", // D3: every mutating rpc declares its activity (#936)
		"forgeconv-deps-no-downcast",
		"forgeconv-deps-root-config",
		"forgeconv-no-container-deps",
		"forgeconv-no-getenv",
		"forgeconv-tx-lock-under-serializable", // #1069
	}},
	{IntroducedIn: "v1.0.0", Rules: []string{
		"forgeconv-handler-connect-error", // #1112
	}},

	// The golangci-lint build-tag passes (#1205, #1224): findings in files
	// behind a project build tag, which `forge lint` used to not see at all.
	// The pass has no rule ID of its own; see lint_rollout.go.
	{IntroducedIn: "v1.0.0", Rules: []string{rolloutGolangciBuildTags}},
	// The frontend lockfile lane: package.json ranges the lockfile does not record.
	{IntroducedIn: "v1.0.0", Rules: []string{"forge-frontend-lock-drift"}},
	// A workload whose args select no command of the project binary (the
	// per-service workloads a graph-composed project was scaffolded with).
	{IntroducedIn: "v1.0.3", Rules: []string{ruleComponentDriftNoCommand}},
	// A login broker that mounts public sign-up in every environment. The
	// lane is advisory (its findings are warnings at any pin); the row is
	// what lets lint.rules raise it.
	{IntroducedIn: "v1.0.16", Rules: []string{ruleOpenSignup}},
	// forgeconv-allocate-port-spacing: graded since v0.1.40 but no lane ran
	// it until the conventions lane did (bug 13245924), so it warns first.
	{IntroducedIn: "v1.1.0", Rules: []string{"forgeconv-allocate-port-spacing"}},
	// Commit policy: the birth ledger and the other committed .forge/ state
	// must not be gitignored (a `.forge/` line voids the scaffold's
	// re-includes, and deleted scaffolds come back in every fresh clone).
	{IntroducedIn: "v1.1.0", Rules: []string{"forge-state-ignored"}},
	// An owner-scoping wrapper whose owner source disagrees with its
	// siblings' (growth: appended Lists scoped tenant_id by claims.UserID).
	{IntroducedIn: "v1.1.0", Rules: []string{"forgeconv-crud-owner-resolver"}},
	// Identity v2: a declared sign-in method or sign-up mode the login
	// broker does not serve, which would be converged and silently ignored.
	{IntroducedIn: "v1.1.0", Rules: []string{ruleIdentityMethods}},
	// A forge:identity-subject column the read-only role cannot read
	// (forge:secret, or a credential-shaped name with no forge:readable): the
	// console never sees it, so the identity link is never drawn.
	{IntroducedIn: "v1.2.0", Rules: []string{ruleIdentitySubjectUnreadable}},
	// A deployed sign-up whose address nobody proves (email delivery "none",
	// or auth_self_signup outside development): its email is a contact
	// field no proof ever claims (forge#2121).
	{IntroducedIn: "v1.8.0", Rules: []string{ruleUnprovenSignup}},
	// Defaulting to true enables unproven sign-up in every env that omits it.
	{IntroducedIn: "v1.9.0", Rules: []string{ruleUnprovenSignupDefault}},
	// forge lint --test-waits: a test that waits on the wall clock where it
	// should wait on an event — the shapes that flake on a loaded machine.
	{IntroducedIn: "v1.5.0", Rules: []string{
		testwait.RuleFixedSleep, testwait.RuleTightDeadline, testwait.RuleWallClockBound,
	}},
	// A product event property whose key names personal data (email, name,
	// ip, url, path, token). Advisory; --strict raises it.
	{IntroducedIn: "v1.5.0", Rules: []string{"forgeconv-product-event-pii"}},
	// forge db analyze: what a migration measurably does on a real
	// postgres — rewrites, ACCESS EXCLUSIVE across a scan, validation scans
	// under write-blocking locks, blocking index builds, timeouts.
	{IntroducedIn: "v1.7.0", Rules: dbanalyze.MigrationRuleIDs()},
	// forge lint --proto-format: a .proto `buf format` would rewrite — the
	// scaffolded pre-commit hook's own check, which lint used to pass while
	// the hook refused the commit.
	{IntroducedIn: "v1.8.0", Rules: []string{ruleProtoFormat}},
	// A handler file implementing more than one custom rpc. Its findings
	// stay advisory at any pin; the row lets lint.rules raise them.
	{IntroducedIn: "v1.9.0", Rules: []string{"forgeconv-one-rpc-per-file"}},
	// forge lint --migration-safety: a plain CREATE INDEX on a table that
	// may hold rows (NS FG-35), the static twin of db analyze's
	// db-analyze-blocking-index-build. A warning at any pin (it cannot see
	// the table's size); the row lets lint.rules raise it.
	{IntroducedIn: "v1.9.0", Rules: []string{"blocking-index-build"}},
	// A reason-required Go marker (forge:auth-unscoped-ok, …) written with
	// no reason, which its recognizer silently ignored (FG-32). Advisory at
	// any pin; the row lets lint.rules raise it.
	{IntroducedIn: "v1.9.0", Rules: []string{ruleGoMarkersReasonMissing}},
	// `forge ci gate`'s flake-check step: a test the change adds or edits
	// failed one of its three runs (`forge test flakes gate`). Advisory at
	// any pin — for customers it reports and never fails; the row lets
	// lint.rules raise it (`flake-check: error`), as forge, control-plane
	// and reliant do.
	{IntroducedIn: "v1.9.0", Rules: []string{RuleFlakeCheck}},
}

// newRules holds the rules introduced with explicit grace, each row keyed to
// the release that really ships it.
var newRules = []rolloutGroup{
	// A delivery_policy block with only default values, which forge does not
	// record (lint_policy_block.go). The lane is advisory (its findings are
	// warnings at any pin); the row is what lets lint.rules raise it.
	{
		IntroducedIn: nextRelease,
		Grace:        &rolloutGrace{Reason: "A block that only spells out the defaults was never reported; warn for a release so each project can state a value of its own or drop the block"},
		Rules:        []string{rulePolicyBlockNotRecorded},
	},
	// (forge.v1.admin_field).row_subject (forge skill load api-admin): a
	// row list naming a subject no admin action declares, on a field that
	// is not a repeated message, or on a request field.
	{
		IntroducedIn: "v1.50.0",
		Grace:        &rolloutGrace{Until: "v1.51.0", Reason: "row_subject is new; a project that marks response lists needs a release to declare the matching action subjects before the rule gates"},
		Rules:        []string{"forgeconv-admin-row-subject"},
	},
	// The admin actions lane (forge skill load api-admin): the rpcs a project
	// offers operators with (forge.v1.method).admin, judged for help text,
	// roles, declaration shape and the subject table. Every rule warns for a
	// release; `forge generate` itself refuses only what cannot be an action
	// (a streaming rpc, a bulk bound past 1000).
	{
		IntroducedIn: "v1.40.0",
		Grace:        &rolloutGrace{Until: "v1.41.0", Reason: "Admin action declarations are new; a project that declares actions needs a release to write help text, name roles and fix subjects before the admin rules gate"},
		Rules:        []string{"forgeconv-admin-described", "forgeconv-admin-roles", "forgeconv-admin-shape", "forgeconv-admin-subject"},
	},
	// Which process serves each admin action in a project that composes its
	// servers by hand and declares them in forge.processes.yaml (forge skill
	// load api-admin): a declaration that does not decode, is ignored beside
	// //forge:roots, names an unknown service, or leaves an action unserved.
	// #3874 merged after the v1.49.0 tag, while NEXT_VERSION still named
	// v1.49.0, so it first ships in v1.50.0 and is keyed there.
	{
		IntroducedIn: "v1.50.0",
		Grace:        &rolloutGrace{Until: "v1.51.0", Reason: "Declared processes are new; a hand-composed project that declares admin actions needs a release to write forge.processes.yaml before the rule gates"},
		Rules:        []string{"forgeconv-admin-processes"},
	},
	// The MCP lane (docs/proposals/mcp-from-rpcs.md §6): the rpcs a project
	// opts in to serving as MCP tools, judged for description, the
	// mutating acknowledgement and shape. Tool count stays a warning. The
	// row was first declared v1.13.0, but the lane (#3100, reverted in #3215,
	// relanded in #3216) merged after the commit tagged v1.14.0, so neither
	// tag carries it: it first ships in v1.15.0 and gates from v1.16.0.
	{
		IntroducedIn: "v1.15.0",
		Grace:        &rolloutGrace{Until: "v1.16.0", Reason: "MCP declarations are new; a project that opts rpcs in needs a release to write tool descriptions and field comments before the MCP rules gate"},
		Rules:        []string{"forgeconv-mcp-described", "forgeconv-mcp-mutating", "forgeconv-mcp-shape"},
	},
	// forge lint --telemetry: declared telemetry (forge.Telemetry) judged for
	// what it collects. Only the uncollected dashboard series is an error;
	// the other three are advisory at any pin, and the row is what lets
	// lint.rules raise them.
	{IntroducedIn: "v1.10.0", Grace: &rolloutGrace{Until: "v1.11.0", Reason: "A project that already declares telemetry may have dashboards naming series nothing collects; warn for a release before telemetry-dashboard-metric-uncollected gates"}, Rules: []string{
		ruleTelemetryScrapeUnbounded, ruleTelemetryMetricUncollected, ruleTelemetryRateOnGauge, ruleTelemetryHighCardinality,
	}},
	{
		IntroducedIn: "v1.10.0",
		Grace:        &rolloutGrace{Until: "v1.11.0", Reason: "CI that relied on implicit installs needs time to add an explicit install step"},
		Fix:          "forge lint --install",
		Rules:        []string{ruleFrontendNoInstall},
	},
	{
		IntroducedIn: "v1.10.0",
		Grace:        &rolloutGrace{Until: "v1.11.0", Reason: "Give existing Vite sites time to align build output and base paths with their deployment"},
		Rules:        []string{staticexport.RuleViteOutDir, staticexport.RuleViteBase},
	},
	// The vulnerability gate (rollout_grade.go): an env's `vuln_gate =
	// enforce` is judged as audit until it gates — at the cut, at a
	// self-hosted promote and in the vuln-sbom gate step — and
	// `provenance_sbom = enforce` refuses a promotion whose artifacts have no
	// SBOM. First shipped in v1.10.0 as an opt-in (forge#2468 §1.8, gating
	// from v1.11.0); v1.14.0 makes enforce the DEFAULT for both (owner,
	// 2026-11-26: vulnerability scanning gates every release by default, as
	// lint and tests do). A tightened rule moves to the tightening release,
	// so the window reopens: every pinned project, declared or not, is warned
	// "would block" through v1.14.0 and refused from v1.15.0.
	{
		IntroducedIn: "v1.14.0",
		Grace:        &rolloutGrace{Until: "v1.15.0", Reason: "enforce becomes the default vuln_gate and provenance_sbom of every env; a project that declared neither blocked nothing, so it warns \"would block\" for one release before it refuses a promotion"},
		Rules:        []string{RuleVulnGate, RuleSBOMRequired},
	},
	// The license-check gate step made real: the pinned go-licenses ran with
	// no GOROOT, took every package for the standard library and passed
	// having checked nothing. With GOROOT set it judges the dependencies,
	// so its findings are new to every project; they warn for a release.
	{
		IntroducedIn: "v1.11.0",
		Grace:        &rolloutGrace{Until: "v1.12.0", Reason: "license-check passed without loading a dependency before forge set GOROOT for go-licenses; its findings are new to every project, so they warn \"would fail\" for one release before they fail the gate"},
		Rules:        []string{RuleLicenseCheck},
	},
	{
		IntroducedIn: "v1.10.0",
		Grace:        &rolloutGrace{Until: "v1.11.0", Reason: "A Next.js frontend that turns on cacheComponents (create-next-app's default) needs time to drop it before the lane gates"},
		Rules:        []string{staticexport.RulePartialPrerender},
	},
	// forge lint --seo (Site insights F3): site insights' raw-HTML rules
	// over a static site's pages. Only the error findings (a missing title,
	// a canonical to another host, noindex where indexing is expected) would
	// gate, and every existing site meets them for the first time here. The
	// row was first declared v1.12.0, but the lane (#3005) missed both the
	// v1.12.0 and v1.13.0 tags and first ships in v1.14.0, so it is keyed
	// there and gates from v1.15.0 (forge#3135).
	{
		IntroducedIn: "v1.14.0",
		Grace:        &rolloutGrace{Until: "v1.15.0", Reason: "Every existing static site meets the SEO rules for the first time; its missing titles, foreign canonicals and stray noindex warn for a release before they gate"},
		Rules:        seo.RuleIDs(),
	},
	{
		IntroducedIn: "v1.10.0",
		Grace:        &rolloutGrace{Until: "v1.11.0", Reason: "Give projects time to review and index newly diagnosed query shapes"},
		Rules:        dbanalyze.QueryRuleIDs(),
	},
	// forge lint --crud-ownership: a table served by generated CRUD on an
	// authenticated rpc that declares no owner (forge:owner=, a forge:owner
	// column) and no forge:public / forge:unscoped reason. Declared v1.10.0,
	// but #2461 merged after that tag, so it ships in v1.11.0.
	// forge lint --caller-paths: a source path from runtime.Caller used to
	// locate files, which -trimpath (forge's default build mode from
	// v1.11.0) makes module-relative.
	{IntroducedIn: "v1.11.0", Grace: &rolloutGrace{Until: "v1.12.0", Reason: "Existing tests that find testdata or the repository root from runtime.Caller's file pass in an untrimmed build; warn for a release so each can resolve paths against the package directory (or check filepath.IsAbs) before the rule gates"}, Rules: []string{callerpath.RuleID}},
	// forge lint --graph: a consumer field an optional component
	// (//forge:optional-component) fills must be // forge:optional-dep.
	// Tightened to follow a variant wrapper's accessor to the fields it fills
	// (e5e9b7da), so this row covers it. #2711 merged after the v1.11.0 tag,
	// so the rule ships in v1.12.0.
	{IntroducedIn: "v1.12.0", Grace: &rolloutGrace{Until: "v1.13.0", Reason: "The optional-component marker is new; a project adopting it marks its consumers' fields optional during the release before the rule gates"}, Rules: []string{"forge-graph-optional-component"}},
	{IntroducedIn: "v1.11.0", Grace: &rolloutGrace{Until: "v1.12.0", Reason: "Existing projects, and every table forge scaffold births without an owner field (the birth declares no exemption for its author), serve unowned tables through generated CRUD; warn for a release so each author can declare forge:owner= or a reasoned forge:unscoped / forge:public before the rule gates"}, Rules: []string{ruleCRUDTableUnowned}},
	// forge lint --idempotency: an rpc's idempotency_level must agree with
	// its name (lint_idempotency.go).
	{IntroducedIn: "v1.11.0", Grace: &rolloutGrace{Until: "v1.12.0", Reason: "Most existing protos declare no idempotency_level on their reads, forge's own entity scaffold included before this release; warn for a release so each read can declare NO_SIDE_EFFECTS (and each read-named write forge:mutation with a reason) before the rules gate"}, Rules: []string{ruleIdempotencyReadUndeclared, ruleIdempotencyWriteAsRead}},
	// An rpc that requires a signed-in caller in a project nobody can sign
	// in to (`forge project new --auth-mode none`): it answers 401 to every
	// browser caller (lint_auth_no_sign_in.go). The lane is advisory (its
	// findings are warnings at any pin); the row is what lets lint.rules
	// raise it, and the window applies only to a project that does. #2778
	// merged after the v1.11.0 tag, so the rule ships in v1.12.0.
	{IntroducedIn: "v1.12.0", Grace: &rolloutGrace{Until: "v1.13.0", Reason: "Every --auth-mode none project scaffolded before this release was born with auth_required: true on its CRUD rpcs; warn for a release so each author can publish them or say who calls them before a project that raises the rule sees it gate"}, Rules: []string{ruleAuthRequiredNoSignIn}},
	// forge lint --idempotency: a read whose response carries a secret or a
	// per-call value never declares NO_SIDE_EFFECTS (lint_idempotency_secret.go).
	{IntroducedIn: "v1.11.0", Grace: &rolloutGrace{Until: "v1.12.0", Reason: "Reads that return a token, a presigned URL or a one-time link already declare NO_SIDE_EFFECTS in existing protos, some because forge-idempotency-read-undeclared asked them to; warn for a release so each can move to forge:mutation with a reason before the rule gates"}, Rules: []string{ruleIdempotencySecretResponse}},
	// Forge Changes declared by a pinned source (docs/proposals/changes-from-sources.md):
	// a change key two declarations give different definitions (the root and
	// a GitSource frontend's changes.yaml, or two sources). Graded outside
	// forge lint, at `forge env shape` and every bundle write (rollout_grade.go).
	{IntroducedIn: "v1.12.0", Grace: &rolloutGrace{Until: "v1.13.0", Reason: "Before this release a pinned source's changes.yaml was never read, so a project whose root declares a key its source also declares differently built cleanly; warn for a release (the root's declaration ships) so each can rename the key or make the two equal before the conflict refuses the build"}, Rules: []string{RuleChangesSourceConflict}},
	// Like blocking-index-build, table size is unknown, so the default stays
	// advisory. Projects can opt into a gate via lint.rules. It merged (#2979)
	// after the v1.14.0 tag, while NEXT_VERSION still named v1.14.0, so it
	// first ships in v1.15.0 and is keyed there.
	{IntroducedIn: "v1.15.0", Grace: &rolloutGrace{Until: "v1.16.0", Reason: "Existing migrations can add primary keys by building indexes under a table lock; allow time to split the concurrent build from the attachment"}, Rules: []string{migrationlint.RuleBlockingPrimaryKeyBuild}},
	// forge lint: a Kubernetes inventory declaration that steps into a list
	// it names ships nothing (kubernetes_inventory.go). Validation refuses
	// it only where lists nest; before that it validated, so the render
	// keeps it and warns, and this rule is where it gates. It merged (#3446)
	// after the v1.33.0 tag and first shipped in v1.34.0, but tag v1.34.0
	// still carried the row keyed v1.33.0 (#3636, which re-keyed it, merged
	// after the tagged commit), so v1.34.0 gated it on arrival. Keyed to
	// v1.35.0, it warns through v1.35.x for a project coming from v1.34.0
	// and gates from v1.36.0.
	{IntroducedIn: "v1.35.0", Grace: &rolloutGrace{Until: "v1.36.0", Reason: "Before nested inventory lists, a field or list path into a declared list validated and silently shipped nothing; warn for a release so each project can declare it under the list (or remove it) before the rule gates"}, Rules: []string{ruleInventoryDeadDeclaration}},
	// forge lint --slow-tests: a test that execs a child process without
	// declaring what it reads (testkit.Inputs, testkit.DeclareInputs) or that
	// it must not be cached (testkit.Uncached). The scaffolded unit lane
	// (task test) dropped -count=1 in the same release, so a stale cached pass is newly
	// possible; existing suites meet the rule for the first time.
	{
		IntroducedIn: "v1.35.0",
		Grace:        &rolloutGrace{Until: "v1.36.0", Reason: "Existing suites exec go, forge, scripts and tools without declaring what the child reads; warn for a release so each test can declare testkit.Inputs / DeclareInputs or testkit.Uncached (or its package go in ci.test.uncached) before the rule gates"},
		Rules:        []string{slowtest.RuleCacheUnsound},
	},
	// forge lint: a ci/quarantine/ entry past its expires_at, or naming no
	// owner (lint_quarantine.go). quarantine-unowned is a warning at any
	// pin; the row is what lets lint.rules raise it. It merged (#3639) after
	// the v1.34.0 tag, so it first ships in v1.35.0 and is keyed there.
	{IntroducedIn: "v1.35.0", Grace: &rolloutGrace{Until: "v1.36.0", Reason: "Quarantine entries were never judged by lint, and many projects hold entries already past their 48h expiry; warn for a release so each owner can delete or fix the test and remove its entry before an overdue entry fails forge lint"}, Rules: []string{ruleQuarantineOverdue, ruleQuarantineUnowned}},
	// forge lint --runbooks (docs/proposals/runbooks.md §7): runbook pages
	// judged against the project. The two link rules are info at any pin;
	// the row is what lets lint.rules raise them. It merged (#3438) after the
	// v1.32.0 tag, so it first ships in v1.33.0 and is keyed there.
	{
		IntroducedIn: "v1.33.0",
		Grace:        &rolloutGrace{Until: "v1.34.0", Reason: "Runbook pages, the legacy docs/runbook.md included, were never checked against the project; warn for a release so each team can fix the stale commands, rpcs, alerts and bindings its pages name before the rules gate"},
		Rules:        runbookRuleIDs(),
	},
	// forge lint: an env whose DockerBuild.context is a path `forge env build`
	// refuses (lint_build_context.go). The rule reports it before a build.
	{IntroducedIn: nextRelease, Grace: &rolloutGrace{Reason: "A project can render an env it never builds (a sample, or a context since replaced by a promoted image); warn for a release before a context the build refuses fails forge lint"}, Rules: []string{ruleBuildContextOutsideProject}},
	// forge lint: a frontend that serves fixtures and can still reach a live
	// service (fixtures_origins.go, forge#2725).
	{IntroducedIn: nextRelease, Grace: &rolloutGrace{Reason: "A fixture env that renders today may carry a live origin; warn for a release so each can blank it or allow it with a reason before it fails forge lint"}, Rules: []string{ruleFixturesLiveOrigin}},
	// forge lint --graph judged nothing beside a legacy composition; it now
	// judges the roots such a project adopted, under the rules above.
	{IntroducedIn: nextRelease, Grace: &rolloutGrace{Reason: "A project adopting roots one at a time was never judged by forge lint --graph; warn for a release so each can fix an audience or an unguarded optional component on the roots it already runs"}, Rules: []string{ruleGraphAdoptedRoots}},
}

// rolloutLinkFixture is a grace row linked into a test build of the forge
// binary, "<rule>@<introduced_in>@<grace_until>", so the warn-first path is
// proven through the real binary on a rule whose window the test controls
// (TestE2ENewRuleWarnsUntilPinReachesGatesFrom). Only the linker sets it
// (-ldflags -X); no flag, env var or file reaches it, and it is empty in
// every release build.
var rolloutLinkFixture string

// lintRollouts is the declaration of every rule, by ID.
var lintRollouts = buildRollouts(resolvedRows, linkedFixtureRows(rolloutLinkFixture))

// resolvedRows are the declared rows with each nextRelease answered.
var resolvedRows = resolveRows(releasekey.Resolve, shippedRules, newRules)

// resolveRows replaces nextRelease in groups with the release resolve names,
// and an absent grace deadline with the minor after it. Rules of one group can
// have shipped in different releases, so such a group becomes a row per rule.
func resolveRows(resolve func(kind, id, declared string) (string, bool), groups ...[]rolloutGroup) []rolloutGroup {
	var out []rolloutGroup
	for _, g := range slices.Concat(groups...) {
		if g.IntroducedIn != nextRelease {
			out = append(out, g)
			continue
		}
		for _, r := range g.Rules {
			row := rolloutGroup{Fix: g.Fix, Rules: []string{r}}
			row.IntroducedIn, row.unreleased = resolve(releasekey.LintRule, r, nextRelease)
			if g.Grace != nil {
				row.Grace = &rolloutGrace{Until: releasekey.NextMinor(row.IntroducedIn), Reason: g.Grace.Reason}
			}
			out = append(out, row)
		}
	}
	return out
}

// UnreleasedRules lists the rules no release has shipped yet, for the release
// that ships them to record (internal/tools/releasekeys).
func UnreleasedRules() []string {
	var out []string
	for _, g := range resolvedRows {
		if g.unreleased {
			out = append(out, g.Rules...)
		}
	}
	return out
}

// linkedFixtureRows is the grace row rolloutLinkFixture names, if any.
func linkedFixtureRows(fixture string) []rolloutGroup {
	parts := strings.Split(fixture, "@")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil
	}
	return []rolloutGroup{{
		IntroducedIn: parts[1],
		Grace:        &rolloutGrace{Until: parts[2], Reason: "linked e2e fixture"},
		Rules:        []string{parts[0]},
	}}
}

func buildRollouts(groups ...[]rolloutGroup) map[string]ruleRollout {
	out := map[string]ruleRollout{}
	for _, list := range groups {
		for _, g := range list {
			var gatesFrom string
			if g.Grace != nil {
				gatesFrom = g.Grace.Until
			}
			for _, r := range g.Rules {
				out[r] = ruleRollout{IntroducedIn: g.IntroducedIn, GatesFrom: gatesFrom, Fix: g.Fix}
			}
		}
	}
	return out
}
