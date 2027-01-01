# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [v1.70.0] - 2027-01-01

### Added

- **env:** `forge env access` makes, lists and ends the tokens and share links that pass an env's access gate ([#4262](https://github.com/reliant-labs/forge/pull/4262))
- **env:** stopping a database says which restore points a start will delete ([#4269](https://github.com/reliant-labs/forge/pull/4269))

### Changed

- **web-runtime:** the browser smoke test loads its pages again ([#4270](https://github.com/reliant-labs/forge/pull/4270))

### Fixed

- **doctor:** warn about a helm older than 3.8.0 ([#4268](https://github.com/reliant-labs/forge/pull/4268))

## [v1.69.0] - 2027-01-01

### Added

- **config:** accept observability.forensics_requests ([#4261](https://github.com/reliant-labs/forge/pull/4261))

### Fixed

- **deploy:** a CRD that a chart ships as a template is applied once ([#4267](https://github.com/reliant-labs/forge/pull/4267))

## [v1.68.0] - 2027-01-01

### Added

- **mlremediate:** CommandsFor builds a remediation's commands from the action's fields ([#4250](https://github.com/reliant-labs/forge/pull/4250))
- **deploy:** print what the control plane did about a looser delivery policy ([#4246](https://github.com/reliant-labs/forge/pull/4246))
- **obs:** the digest workflow files nothing in a public repository unless allow_public is set ([#4253](https://github.com/reliant-labs/forge/pull/4253))
- **scaffold:** write a regression test from a production issue with forge scaffold regression-test ([#4252](https://github.com/reliant-labs/forge/pull/4252))

### Changed

- **deploy:** compare the KCL cache with a fresh evaluation over generated nestings ([#4249](https://github.com/reliant-labs/forge/pull/4249))
- **cli:** a unit test that reaches a real bundle registry fails the suite ([#4247](https://github.com/reliant-labs/forge/pull/4247))
- **deploy:** let an env apply the charts of different clusters at the same time ([#4231](https://github.com/reliant-labs/forge/pull/4231))
- quarantine flaky TestTwoRunnersOnPostgresFireOncePerTick (pkg/cronkit) ([#4259](https://github.com/reliant-labs/forge/pull/4259))

### Fixed

- **deploy:** building a site leaves its npm lockfile as it was, and says when it does not match ([#4251](https://github.com/reliant-labs/forge/pull/4251))
- **obs:** removed-rpcs rules out a collector image built from separate modules ([#4260](https://github.com/reliant-labs/forge/pull/4260))

## [v1.67.0] - 2026-12-31

### Added

- **web-runtime:** track() can name the org one product event is about ([#4238](https://github.com/reliant-labs/forge/pull/4238))
- **web-runtime:** crash reports can name the user while analytics is off ([#4242](https://github.com/reliant-labs/forge/pull/4242))
- **release:** the shape records the env's remediation policies ([#4244](https://github.com/reliant-labs/forge/pull/4244))
- **env:** `forge env delete` asks for the code a control plane emails ([#4245](https://github.com/reliant-labs/forge/pull/4245))

### Changed

- **rescaffold:** render the project scaffold once per project, not once per file ([#4227](https://github.com/reliant-labs/forge/pull/4227))
- quarantine flaky TestRun_AdminListenerDrainsInFlightCallOnShutdown (pkg/serverkit) ([#4240](https://github.com/reliant-labs/forge/pull/4240))
- **web-runtime:** the unreachable upstream is an address nothing can start listening on ([#4243](https://github.com/reliant-labs/forge/pull/4243))
- the fake tools that tests run are written once ([#4248](https://github.com/reliant-labs/forge/pull/4248))

### Fixed

- **secrets:** forge env secret set takes Enter to finish a typed value, not Ctrl-D ([#4233](https://github.com/reliant-labs/forge/pull/4233))
- warn when frontend workspaces cannot apply ([#4235](https://github.com/reliant-labs/forge/pull/4235))
- **deploy:** share a KCL evaluation only when every path it reads is known ([#4234](https://github.com/reliant-labs/forge/pull/4234))
- **changes:** an experiment readout can tell goal events with no unit id from no difference ([#4241](https://github.com/reliant-labs/forge/pull/4241))

## [v1.66.0] - 2026-12-31

### Added

- **deploy:** say when a delivery_policy block with only default values is not recorded ([#4214](https://github.com/reliant-labs/forge/pull/4214))
- **fix:** composition-graph converts a project that adopted roots, and keeps what each process runs ([#4196](https://github.com/reliant-labs/forge/pull/4196))
- **testing:** scaffold a test that calls a write declared idempotent twice ([#4217](https://github.com/reliant-labs/forge/pull/4217))
- **frontend:** support imported hooks in adopted Vite workspaces ([#4215](https://github.com/reliant-labs/forge/pull/4215))

### Changed

- **deploy:** read a stream's field ownership in parallel batches ([#4213](https://github.com/reliant-labs/forge/pull/4213))
- isolate recorded bundle digests per test and write secretrolls fake kubectl once ([#4225](https://github.com/reliant-labs/forge/pull/4225))
- **deploy:** a wider key for the KCL evaluation cache, compared before it is trusted ([#4226](https://github.com/reliant-labs/forge/pull/4226))
- **cli:** the coverage collect tests pass with recording turned off ([#4230](https://github.com/reliant-labs/forge/pull/4230))

### Fixed

- **obs:** count raw manifests that run the project's image in removed-rpcs ([#4216](https://github.com/reliant-labs/forge/pull/4216))
- **scaffold:** give the ClickStack collector a minute to reach its OpAMP supervisor ([#4218](https://github.com/reliant-labs/forge/pull/4218))
- **generate:** a package marked optional later gets the nil-returning constructor ([#4223](https://github.com/reliant-labs/forge/pull/4223))
- **deploy:** the ownership check no longer leaves empty parents behind ([#4212](https://github.com/reliant-labs/forge/pull/4212))
- **scaffold:** the ClickStack loop finds the running collector supervisor ([#4228](https://github.com/reliant-labs/forge/pull/4228))
- **ml:** forge pins both component images, and a pin starts no remediation executor ([#4229](https://github.com/reliant-labs/forge/pull/4229))
- **scaffold:** proto-breaking.yml asks only an env that keeps a workload running, as forge generate does ([#4232](https://github.com/reliant-labs/forge/pull/4232))

## [v1.65.0] - 2026-12-31

### Added

- **lint:** forge lint --graph judges the roots a legacy project has adopted ([#4181](https://github.com/reliant-labs/forge/pull/4181))
- **obs:** declare and list planned maintenance with forge obs maintenance ([#4192](https://github.com/reliant-labs/forge/pull/4192))
- **codegen:** routes_gen.go beside a legacy composition holds only what the adopted roots serve ([#4186](https://github.com/reliant-labs/forge/pull/4186))
- **obs:** obs trace shows the redacted arguments of a failed or slow call, and an email in an ID field is no longer recorded ([#4193](https://github.com/reliant-labs/forge/pull/4193))
- **deploy:** a workload can bind to a root adopted beside the legacy composition ([#4184](https://github.com/reliant-labs/forge/pull/4184))
- **obs:** forge obs removed-rpcs fails a change that removes an RPC the env still receives calls for ([#4194](https://github.com/reliant-labs/forge/pull/4194))
- **deploy:** warn when a delivery_policy setting at enforce is only recorded ([#4210](https://github.com/reliant-labs/forge/pull/4210))

### Changed

- **observe:** the personal data check parses each URL once, not once per handle ([#4189](https://github.com/reliant-labs/forge/pull/4189))
- **orm:** Detached does not move RunTx or a store off an explicit transaction ([#4195](https://github.com/reliant-labs/forge/pull/4195))
- **lint:** the changed-package lint runs internal/cli's tagged code in one pass, not two ([#4188](https://github.com/reliant-labs/forge/pull/4188))
- **cli:** budget the anonymous deploys no-SBOM warning apart from the quiet-output cap ([#4204](https://github.com/reliant-labs/forge/pull/4204))
- **deploy:** read an env's migration history in pages, not one call per release ([#4206](https://github.com/reliant-labs/forge/pull/4206))
- **deploy:** plan the platform charts three at a time ([#4207](https://github.com/reliant-labs/forge/pull/4207))
- **lint:** the changed-package lint asks whether tagged passes can be joined while the first pass runs ([#4211](https://github.com/reliant-labs/forge/pull/4211))

### Fixed

- **testreport:** parse a Vitest report without holding its coverage map in memory ([#4191](https://github.com/reliant-labs/forge/pull/4191))
- **ci:** forge ci run names a check that was not determined beside its verdict ([#4179](https://github.com/reliant-labs/forge/pull/4179))
- **codegen:** the test harness imports no mock for an optional dep ([#4197](https://github.com/reliant-labs/forge/pull/4197))
- **deploy:** an anonymous deploy says why its release has no SBOM ([#4190](https://github.com/reliant-labs/forge/pull/4190))
- **fix:** composition-graph no longer deletes a hand-written command that returns its cobra.Command directly (v1.0.0 to v1.64.0 could, without saying so) ([#4198](https://github.com/reliant-labs/forge/pull/4198))
- **deploy:** the refusal of a loosened delivery policy says how to keep it, a block of defaults included ([#4199](https://github.com/reliant-labs/forge/pull/4199))
- **merge-driver:** the driver command no longer asks a standalone forge for a forge subcommand ([#4205](https://github.com/reliant-labs/forge/pull/4205))
- **deploy:** a chart renders although another helm repository in the machine's list has no cached index ([#4208](https://github.com/reliant-labs/forge/pull/4208))
- **frontend:** build workspace images from the project root ([#4209](https://github.com/reliant-labs/forge/pull/4209))

## [v1.64.0] - 2026-12-31

### Added

- **fix:** narrow-deps --dry-run lists what it would narrow and writes nothing ([#4168](https://github.com/reliant-labs/forge/pull/4168))
- **lint:** forge lint warns when a frontend serving fixtures can still reach a live service ([#4169](https://github.com/reliant-labs/forge/pull/4169))
- **alerting:** how long each rule evaluation runs, and how late it starts, are metrics ([#4182](https://github.com/reliant-labs/forge/pull/4182))
- **deploy:** env deploy and env status --wait stop waiting for a stopped app, and exit 2 naming it ([#4180](https://github.com/reliant-labs/forge/pull/4180))
- **deploy:** a deploy that leaves a stopped app behind prints the command that starts it ([#4187](https://github.com/reliant-labs/forge/pull/4187))

### Changed

- quarantine flaky TestHostedSecretBeforeFirstDeploy (internal/cli) ([#4162](https://github.com/reliant-labs/forge/pull/4162))
- **cli:** the schema tests search a package's source once, not once per type ([#4185](https://github.com/reliant-labs/forge/pull/4185))

### Fixed

- **devidp:** a second sign-up or magic-link request for a new address no longer fails or breaks the first link ([#4157](https://github.com/reliant-labs/forge/pull/4157))
- **scaffold:** a new web frontend's mock user comes from the runtime's fixedSession ([#4158](https://github.com/reliant-labs/forge/pull/4158))
- **generate:** an internal package's test harness fills its required dependencies ([#4165](https://github.com/reliant-labs/forge/pull/4165))
- **lint:** the SEO audit judges a static host's redirect file as a redirect, not a page ([#4164](https://github.com/reliant-labs/forge/pull/4164))
- **release:** the image workflows check the whole tree out, so go.mod is there ([#4170](https://github.com/reliant-labs/forge/pull/4170))
- **bundle:** a manifests group can ship a lone ConfigMap into a namespace where forge runs nothing ([#4163](https://github.com/reliant-labs/forge/pull/4163))
- **fix:** cmd-server-config lists a serve.go whose serverkitConfig reads the command's configs ([#4167](https://github.com/reliant-labs/forge/pull/4167))
- **lint:** the optional-deps guard sees checks made by callers and the constructor ([#4175](https://github.com/reliant-labs/forge/pull/4175))
- **composition:** an adopted root's route sets compile beside the legacy mount surface ([#4176](https://github.com/reliant-labs/forge/pull/4176))
- **lint:** the optional-deps guard is not put off by another struct's field of the same name ([#4177](https://github.com/reliant-labs/forge/pull/4177))
- **deploy:** a rollback past vuln_gate no longer prints that the gate blocks it ([#4178](https://github.com/reliant-labs/forge/pull/4178))
- **lint:** component-drift no longer reports root-bound, build-only or derived-schema workloads as orphans ([#4166](https://github.com/reliant-labs/forge/pull/4166))
- **ci:** the full shards hang detector is 90m and the OpenBao smoke has no fixed docker-run budget ([#4183](https://github.com/reliant-labs/forge/pull/4183))

## [v1.63.0] - 2026-12-30

### Added

- **web-runtime:** tell a method no fixture answers from a handler's own Unimplemented with isUnanswered ([#4156](https://github.com/reliant-labs/forge/pull/4156))

### Fixed

- **identity:** a new instance is ready only once Zitadel knows its host ([#4155](https://github.com/reliant-labs/forge/pull/4155))
- **composition:** an adopted root's command compiles: the config package has the reach loaders it calls ([#4159](https://github.com/reliant-labs/forge/pull/4159))

## [v1.62.1] - 2026-12-30

### Fixed

- **release:** install cosign from a ref that exists, so the component images publish ([#4153](https://github.com/reliant-labs/forge/pull/4153))

## [v1.62.0] - 2026-12-30

### Added

- add dedicated mobile workspace credential ([#4131](https://github.com/reliant-labs/forge/pull/4131))
- **deploy:** a job declares how often it is tried again (backoffLimit) ([#4148](https://github.com/reliant-labs/forge/pull/4148))

### Changed

- **deploy:** say which delivery controls are enforced and which are only recorded ([#4132](https://github.com/reliant-labs/forge/pull/4132))
- **cli:** the mobile-only env up e2e binds its api below the ephemeral range and retries a taken port ([#4133](https://github.com/reliant-labs/forge/pull/4133))
- **deploy:** say what a hosted access gate can be relied on for ([#4135](https://github.com/reliant-labs/forge/pull/4135))
- **testreport:** writing a test report no longer builds a replacer for every test id ([#4138](https://github.com/reliant-labs/forge/pull/4138))
- **cli:** install argument tests pass behind a proxy ([#4142](https://github.com/reliant-labs/forge/pull/4142))
- quarantine flaky TestAdviseSlowQueryFromPgStatStatements (pkg/dbanalyze) ([#4141](https://github.com/reliant-labs/forge/pull/4141))
- **debug:** the debug tests do not depend on GOFLAGS being set ([#4144](https://github.com/reliant-labs/forge/pull/4144))
- **windows:** two red Windows runs in a row on main open an issue ([#4145](https://github.com/reliant-labs/forge/pull/4145))
- **ciguard:** bring back the scheduled-red test, without its "Text file busy" race ([#4147](https://github.com/reliant-labs/forge/pull/4147))
- **genai:** turn off the Anthropic client's own span beside genai.StartChat ([#4151](https://github.com/reliant-labs/forge/pull/4151))

### Fixed

- **deploy:** a setting the control plane will not enforce stops a new release; a rollback goes on with a warning ([#4124](https://github.com/reliant-labs/forge/pull/4124))
- **obsdash:** a new pod's first call counts as a request in ServiceSilent ([#4130](https://github.com/reliant-labs/forge/pull/4130))
- **slots:** on Windows forge machine slot pressure works while other commands wait for a slot ([#4136](https://github.com/reliant-labs/forge/pull/4136))
- **cli:** forge app delete --cancel says that it starts nothing ([#4137](https://github.com/reliant-labs/forge/pull/4137))
- **pgtest:** NewFromTemplate recovers when the shared server has gone, as New does ([#4139](https://github.com/reliant-labs/forge/pull/4139))
- **observe:** email addresses with unusual characters are recognised too ([#4143](https://github.com/reliant-labs/forge/pull/4143))

## [v1.61.4] - 2026-12-30

No notable changes.

## [v1.61.3] - 2026-12-29

### Fixed

- **cli:** report-bug sends only a sign-in for the control plane it reports to ([#4127](https://github.com/reliant-labs/forge/pull/4127))

## [v1.61.2] - 2026-12-29

### Fixed

- **bundle:** an env on forge.OnExternal no longer drops the declared-env catalog ([#4126](https://github.com/reliant-labs/forge/pull/4126))

## [v1.61.1] - 2026-12-29

### Fixed

- **slots:** on Windows forge machine slot count no longer fails or gets lost while other commands wait for a slot ([#4120](https://github.com/reliant-labs/forge/pull/4120))
- **cache:** forge cache prog works when GOCACHE is not set, so a pinned forge builds under systemd, cron and sudo ([#4121](https://github.com/reliant-labs/forge/pull/4121))
- **deploy:** the OpenBao converge Job retries a store that cannot judge its credential yet ([#4122](https://github.com/reliant-labs/forge/pull/4122))

## [v1.61.0] - 2026-12-29

### Added

- **release:** declare release_health.quiet and health_gate require = "traffic" ([#4089](https://github.com/reliant-labs/forge/pull/4089))
- **accesstoken:** add mobile read grant ([#4117](https://github.com/reliant-labs/forge/pull/4117))
- **deploy:** forge.SecretRoller takes a release_owner, so an env with a followed store name can compose a snapshot ([#4107](https://github.com/reliant-labs/forge/pull/4107))

### Changed

- quarantine flaky TestSmoke_SealKeyRotationRehearsal (pkg/deploy/openbao) ([#4091](https://github.com/reliant-labs/forge/pull/4091))
- **mobile:** the iOS sign-in flow waits longer for the signed-in screen ([#4093](https://github.com/reliant-labs/forge/pull/4093))
- **ocirepo:** the push tests no longer share a connection pool that another test's end closes ([#4113](https://github.com/reliant-labs/forge/pull/4113))
- **kcl:** render an environment without the YAML copy or a schema instance per plain env var ([#4114](https://github.com/reliant-labs/forge/pull/4114))
- **cli:** env status reads a hosted env's releases only down to the one it runs ([#4096](https://github.com/reliant-labs/forge/pull/4096))
- **lint:** the closed-sets lint loads the declared packages together, not once per set ([#4111](https://github.com/reliant-labs/forge/pull/4111))
- **build:** the reproducible-image test builds from its own project root, not the forge checkout ([#4119](https://github.com/reliant-labs/forge/pull/4119))

### Fixed

- **deploy:** say that a claimed backend gets outbound internet only once billing is set up ([#4087](https://github.com/reliant-labs/forge/pull/4087))
- **generate:** a migration Postgres cannot parse fails generate, with its file and line ([#4098](https://github.com/reliant-labs/forge/pull/4098))
- **slots:** a command in another PID namespace waits for a slot instead of taking a same-numbered holder for its parent ([#4094](https://github.com/reliant-labs/forge/pull/4094))
- **generate:** a table named drives becomes the entity Drive, not Drife ([#4095](https://github.com/reliant-labs/forge/pull/4095))
- **build:** a DockerBuild whose Dockerfile does not exist fails instead of reporting OK, and -C finds it in the project ([#4097](https://github.com/reliant-labs/forge/pull/4097))
- **testreport:** a test that simulates an outage and fails an assertion is rerun, not put down to the host's network ([#4105](https://github.com/reliant-labs/forge/pull/4105))
- **storage:** the Go cache trim keeps the files of a go test or lint that runs past 3 hours ([#4108](https://github.com/reliant-labs/forge/pull/4108))
- **scaffold:** project new refuses a --mod without a slash at once, and names no build for a plain HTML site ([#4101](https://github.com/reliant-labs/forge/pull/4101))
- **env:** env down also stops the host infrastructure env up started with -D options ([#4103](https://github.com/reliant-labs/forge/pull/4103))
- **generate:** a newer rrweb in a pnpm or yarn app is kept, not downgraded to the runtime's peer version ([#4106](https://github.com/reliant-labs/forge/pull/4106))
- **new:** Ruby and Rust apps deployed without a Dockerfile are built with a version that still gets security fixes ([#4104](https://github.com/reliant-labs/forge/pull/4104))
- **release:** a cut that fails on a hosted static site can be retried under the same version ([#4112](https://github.com/reliant-labs/forge/pull/4112))
- **generate:** during a merge, a conflict between two generated versions regenerates, and a hand edit is refused at the start ([#4099](https://github.com/reliant-labs/forge/pull/4099))
- **slots:** on Windows a waiting command keeps the machine's slot count while the count is being replaced ([#4118](https://github.com/reliant-labs/forge/pull/4118))
- **generate:** a failed run puts back the lockfile and other files its package manager wrote ([#4102](https://github.com/reliant-labs/forge/pull/4102))
- **storage:** storage gc trims the Docker build cache when the default builder is unreachable, and names what to change when another is ([#4100](https://github.com/reliant-labs/forge/pull/4100))
- **upgrade:** starter files nobody edited get template changes, and the summary names what is left to do ([#4116](https://github.com/reliant-labs/forge/pull/4116))
- **release:** a snapshot cut records its migrations and rollback-floor declarations, so an env with a declared floor admits it ([#4110](https://github.com/reliant-labs/forge/pull/4110))
- **env:** quick saves no longer leave a stale API holding the port under air ([#4109](https://github.com/reliant-labs/forge/pull/4109))

## [v1.60.0] - 2026-12-27

### Added

- **changes:** mark which flags are public; changes.yaml version 2 is private by default ([#4081](https://github.com/reliant-labs/forge/pull/4081))

### Changed

- **releasehealth:** add the rule that judges a quiet release by its health checks ([#4084](https://github.com/reliant-labs/forge/pull/4084))

### Fixed

- **changes:** no path sends a private flag to a control plane that would publish it ([#4086](https://github.com/reliant-labs/forge/pull/4086))

## [v1.59.0] - 2026-12-26

### Added

- **alerting:** a deployment can be told how each rule evaluation ended ([#4083](https://github.com/reliant-labs/forge/pull/4083))

### Fixed

- **cli:** a project reached through a link is the same project to every command, and a failed generate restores files outside it ([#4080](https://github.com/reliant-labs/forge/pull/4080))

## [v1.58.3] - 2026-12-26

### Fixed

- **build:** docker takes ../ paths from beside a linked project ([#4079](https://github.com/reliant-labs/forge/pull/4079))

## [v1.58.2] - 2026-12-26

### Changed

- the MinIO compose test makes its own password, and a guard keeps it so ([#4074](https://github.com/reliant-labs/forge/pull/4074))
- **db:** db query reads only the live promotion, not the whole release history ([#4073](https://github.com/reliant-labs/forge/pull/4073))

### Fixed

- **release:** a refused snapshot composition says whether the checkout is dirty or has no origin remote ([#4077](https://github.com/reliant-labs/forge/pull/4077))

## [v1.58.1] - 2026-12-26

### Changed

- **deps:** bump github.com/chromedp/cdproto ([#4059](https://github.com/reliant-labs/forge/pull/4059))
- **deps:** bump the go-minor group across 1 directory with 2 updates ([#4061](https://github.com/reliant-labs/forge/pull/4061))
- **agents:** the preflight is required before every push to an open PR ([#4062](https://github.com/reliant-labs/forge/pull/4062))
- **deps:** bump the go-k8s group across 1 directory with 5 updates ([#4060](https://github.com/reliant-labs/forge/pull/4060))
- **lint:** golangci-lint also lints build-tagged code on main and in changed-package lint ([#3722](https://github.com/reliant-labs/forge/pull/3722))
- Revert "chore(deps): bump the go-k8s group across 1 directory with 5 updates (#4060)" ([#4065](https://github.com/reliant-labs/forge/pull/4065))
- chore(deps): bump the go-k8s group across 1 directory with 5 updates (#4060) ([#4066](https://github.com/reliant-labs/forge/pull/4066))
- each run's containers get a password of their own ([#4072](https://github.com/reliant-labs/forge/pull/4072))

### Fixed

- **ci:** verify-generated no longer reports files whose permissions differ only by umask ([#4064](https://github.com/reliant-labs/forge/pull/4064))
- **testreport:** a lost test Postgres or image layer is the host's failure, not a flaky test ([#4067](https://github.com/reliant-labs/forge/pull/4067))
- **deploy:** a release that adds a followed Secret no longer rolls its readers a second time ([#4069](https://github.com/reliant-labs/forge/pull/4069))
- **lint:** main's lint passes with Kubernetes 0.38 ([#4070](https://github.com/reliant-labs/forge/pull/4070))
- **deploy:** the OpenBao converge Job waits while a new kv mount upgrades ([#4071](https://github.com/reliant-labs/forge/pull/4071))

## [v1.58.0] - 2026-12-26

### Added

- **migratekit:** step a stopped migration back only if it is still stopped (Migrator.ForceStopped, force --stopped-at) ([#3916](https://github.com/reliant-labs/forge/pull/3916))
- **deploy:** Bundle.secret_checks = "declared" checks Secrets by their owner and reads none ([#3943](https://github.com/reliant-labs/forge/pull/3943))
- **slots:** FORGE_SLOT_ORDER lets a pipeline's gates and checks go first in the express lane ([#4012](https://github.com/reliant-labs/forge/pull/4012))
- **build:** a build context may reach up to the root of the project's git repository ([#3986](https://github.com/reliant-labs/forge/pull/3986))
- **deploy:** publish, sign and digest-pin the forge-query image ([#3942](https://github.com/reliant-labs/forge/pull/3942))
- **admin-actions:** deliver an env's operator keys as a ConfigMap when keys_object = "config_map" ([#3964](https://github.com/reliant-labs/forge/pull/3964))
- **cli:** forge project import supabase moves a Supabase project into forge (G8; also fixes migration-safety false warnings on pg_dump baselines) ([#3704](https://github.com/reliant-labs/forge/pull/3704))
- **obs:** mobile apps' crashes group by symbolicated frames (dSYMs, R8 mappings, source maps, NDK libraries), debug outputs are filed at the release cut, Android exits count as crash-free exits, and obs check --client reports new crash issues ([#3701](https://github.com/reliant-labs/forge/pull/3701))
- **pin:** a host that embeds forge can take only the published build of forge_version ([#4024](https://github.com/reliant-labs/forge/pull/4024))
- **secretaccess:** typed grant requests whose policies, roles and names are derived, never supplied ([#3970](https://github.com/reliant-labs/forge/pull/3970))
- **slots:** forge machine slot count sets a machine's heavy slots without a restart ([#4019](https://github.com/reliant-labs/forge/pull/4019))
- **release:** forge release list reads release health only with --health, and says when it did not ([#3995](https://github.com/reliant-labs/forge/pull/3995))
- **deploy:** secret_checks = "declared" applies without reading or patching a Secret ([#3951](https://github.com/reliant-labs/forge/pull/3951))
- **deploy:** an OpenBao static seal key can be rotated ([#3936](https://github.com/reliant-labs/forge/pull/3936))
- **deploy:** a database on your own cluster takes an image, resources, storage, locale and placement ([#3979](https://github.com/reliant-labs/forge/pull/3979))
- **db:** forge-dbdrill restores the newest backup, checks it and reports ([#3977](https://github.com/reliant-labs/forge/pull/3977))
- **deploy:** forge.QueryComponent renders the in-cluster component that runs db query ([#3948](https://github.com/reliant-labs/forge/pull/3948))
- **deploy:** backups for a database on your own cluster ([#3980](https://github.com/reliant-labs/forge/pull/3980))
- **grant-writer:** forge-grant-writer writes OpenBao access from typed requests ([#3972](https://github.com/reliant-labs/forge/pull/3972))
- **deploy:** secret_checks = "declared" has the cluster pull an image the deployer's login was refused ([#3952](https://github.com/reliant-labs/forge/pull/3952))
- **deploy:** workloads in other clusters can read a self-run OpenBao (trusted_clusters) ([#3950](https://github.com/reliant-labs/forge/pull/3950))
- **deploy:** the query component creates a CloudNativePG database's read-only password itself ([#3949](https://github.com/reliant-labs/forge/pull/3949))
- **db:** db query runs through the env's query component without Reliant Cloud ([#3953](https://github.com/reliant-labs/forge/pull/3953))
- **deploy:** declare a database's owner and roles, with passwords from your secret store ([#3981](https://github.com/reliant-labs/forge/pull/3981))

### Changed

- ci-tools.sh takes its pinned tools from the shared root only ([#4027](https://github.com/reliant-labs/forge/pull/4027))
- each test's own Postgres and MinIO has a password of its own ([#4029](https://github.com/reliant-labs/forge/pull/4029))
- Fix greenfield bootstrap and backend container defaults ([#3932](https://github.com/reliant-labs/forge/pull/3932))
- **openbao:** the TLS denial cases read the container state and its port in one answer ([#4037](https://github.com/reliant-labs/forge/pull/4037))
- **obsdash:** run the default alerts' SQL on a real ClickHouse in main's gate ([#4030](https://github.com/reliant-labs/forge/pull/4030))
- **deadcodeguard:** the dead-claims scan takes the same time whatever is in the build cache ([#4039](https://github.com/reliant-labs/forge/pull/4039))
- **deploy:** delete the flaky TestForwarderExportsValidateInThePinnedCollector ([#4041](https://github.com/reliant-labs/forge/pull/4041))
- **mobile:** plan for building production mobile apps with forge ([#3773](https://github.com/reliant-labs/forge/pull/3773))
- **deploy:** bring back the collector check of the exports, with one 10-minute limit for every validate ([#4043](https://github.com/reliant-labs/forge/pull/4043))
- **deploy:** per-database cluster settings reach the renderer ([#3978](https://github.com/reliant-labs/forge/pull/3978))
- **dbanalyze:** the pg_stat_statements server retries a port taken while pg_ctl binds it ([#4044](https://github.com/reliant-labs/forge/pull/4044))
- **symbolicate:** tests close the debug files they open, and a read is shown to close its own ([#4047](https://github.com/reliant-labs/forge/pull/4047))
- **dbanalyze:** a killed test Postgres leaves no shared memory segment behind on Linux ([#4055](https://github.com/reliant-labs/forge/pull/4055))
- **skills:** deploy/static-site says how to publish one HTML file ([#3982](https://github.com/reliant-labs/forge/pull/3982))
- **dbdrill:** docker's start of the test server has a time limit of its own ([#4058](https://github.com/reliant-labs/forge/pull/4058))

### Fixed

- **test:** a test whose command was killed at its own time limit is rerun ([#4026](https://github.com/reliant-labs/forge/pull/4026))
- **uptime:** a derived workload check is up at any answer below 500 ([#4018](https://github.com/reliant-labs/forge/pull/4018))
- **cli:** a project reached through a symlink is walked, not skipped ([#4013](https://github.com/reliant-labs/forge/pull/4013))
- **obs:** `obs check --wait` reads the release's health only when the answer can have changed ([#4017](https://github.com/reliant-labs/forge/pull/4017))
- **obs:** obs check --early-pass does not wait for a service with a thin baseline that runs the new version ([#4014](https://github.com/reliant-labs/forge/pull/4014))
- **cli:** parseDeliveryObjects builds a deliveryObject, not its deliverySecret alias ([#4036](https://github.com/reliant-labs/forge/pull/4036))
- **pin:** a pinned forge names itself as the command was typed ([#4035](https://github.com/reliant-labs/forge/pull/4035))
- **selfupdate:** put back the previous binary only as it was saved ([#4031](https://github.com/reliant-labs/forge/pull/4031))
- **new:** a Go app deployed without a Dockerfile is built with a Go version that still gets security fixes ([#4003](https://github.com/reliant-labs/forge/pull/4003))
- **hostslot:** the waiting lines say who the express lane is for, not which variable to set ([#4038](https://github.com/reliant-labs/forge/pull/4038))
- **generate:** a failed run undoes its changes in a project entered through a symlink ([#4032](https://github.com/reliant-labs/forge/pull/4032))
- **cli:** first deploys are no longer refused for disk space or lost docker contexts ([#4040](https://github.com/reliant-labs/forge/pull/4040))
- **alerting:** an org's first autopilot receiver no longer changes its alerts' group keys ([#4046](https://github.com/reliant-labs/forge/pull/4046))
- **import:** forge project import supabase no longer promises mode 0600 on Windows ([#4048](https://github.com/reliant-labs/forge/pull/4048))
- **hostslot:** waiters of one process that file at the same instant each get a ticket ([#4050](https://github.com/reliant-labs/forge/pull/4050))
- **slots:** forge machine slot count works on Windows while other commands wait for a slot ([#4049](https://github.com/reliant-labs/forge/pull/4049))
- **pgtest:** a killed test Postgres leaves no shared memory segment behind on Linux ([#4051](https://github.com/reliant-labs/forge/pull/4051))
- **obs:** the AI models table lists models with equal calls in a fixed order ([#4052](https://github.com/reliant-labs/forge/pull/4052))
- private files are limited to their owner on Windows too ([#4056](https://github.com/reliant-labs/forge/pull/4056))
- **vuln:** a static site forge does not build gets an SBOM of its published files ([#3998](https://github.com/reliant-labs/forge/pull/3998))
- **dbdrill:** the connection test reloads Postgres as its user, and the poll interval is no field only tests set ([#4057](https://github.com/reliant-labs/forge/pull/4057))

## [v1.57.0] - 2026-12-25

### Added

- **lint:** forge lint lints several build tags in one golangci-lint pass, when that changes no package's build ([#4005](https://github.com/reliant-labs/forge/pull/4005))
- **mobile:** wire opt-in telemetry into Expo scaffolds ([#3991](https://github.com/reliant-labs/forge/pull/3991))
- **vuln:** show where advisory matches were found ([#3934](https://github.com/reliant-labs/forge/pull/3934))
- **deploy:** forge-query, an in-cluster component that runs db query with credentials only it holds ([#3941](https://github.com/reliant-labs/forge/pull/3941))
- **openbao:** verify the Postgres server certificate when storage is a host ([#3976](https://github.com/reliant-labs/forge/pull/3976))

### Changed

- **windows:** the smoke test checks the KCL library its own render extracted ([#3999](https://github.com/reliant-labs/forge/pull/3999))
- **obs:** alerts and heartbeats need an env that forge deploys ([#3974](https://github.com/reliant-labs/forge/pull/3974))
- Fix dev render false positives and Air log severity ([#3933](https://github.com/reliant-labs/forge/pull/3933))
- **mobile:** lint the Expo scaffold's own files in seconds ([#4022](https://github.com/reliant-labs/forge/pull/4022))

### Fixed

- **build:** a build plan no longer reads go's download messages as a package name ([#4011](https://github.com/reliant-labs/forge/pull/4011))
- **migratekit:** an interrupted index migration is finished by the next run instead of leaving the schema dirty ([#3992](https://github.com/reliant-labs/forge/pull/3992))
- **auth:** under Reliant, forge uses the Reliant sign-in and nothing else ([#4001](https://github.com/reliant-labs/forge/pull/4001))
- **new:** a Go app deployed without a Dockerfile takes Alpine's published package fixes, so its deploy is not refused over an old zlib ([#3994](https://github.com/reliant-labs/forge/pull/3994))
- **deploy:** register hosted projects before the first checkout plan ([#3931](https://github.com/reliant-labs/forge/pull/3931))
- **frontend:** new Expo apps build on Android again; existing apps run npx expo install for reanimated, worklets and gesture-handler ([#3996](https://github.com/reliant-labs/forge/pull/3996))
- **build:** a build context outside the project is reported by env render and lint, not first at env build ([#3971](https://github.com/reliant-labs/forge/pull/3971))
- **deploy:** a first deploy with a ManagedDatabase is no longer refused for the login Secret CloudNativePG writes ([#3966](https://github.com/reliant-labs/forge/pull/3966))
- **deploy:** an env network_policy no longer cuts a ManagedDatabase off from CloudNativePG ([#3968](https://github.com/reliant-labs/forge/pull/3968))
- **openbao:** access-admin cannot touch the store's own environment secrets (least privilege) ([#3967](https://github.com/reliant-labs/forge/pull/3967))
- **dbtrace:** record a failed statement by its SQLSTATE, never the error's text ([#3917](https://github.com/reliant-labs/forge/pull/3917))
  - Agent: expect issues that come only from a failed database span's exception (no log record reports the failure in that trace) to open once more as new issues on this release: their signature is now the span and the Postgres condition, not the error's text. The old issues stop receiving events, a new-issue alert or `forge obs check` may report the new ones as new for this release, and stored history is not migrated; resolve the old ones. Failures that also have a log record are not affected.
- **build:** an absolute build context is refused on every system ([#4021](https://github.com/reliant-labs/forge/pull/4021))
- **mobile:** a new Expo app passes its own lint again ([#4020](https://github.com/reliant-labs/forge/pull/4020))
- **upgrade:** an existing project's Dockerfile takes Alpine's published package fixes, so its deploy is not refused over an old zlib ([#3961](https://github.com/reliant-labs/forge/pull/3961))
  - Agent: Run `forge project upgrade`: it adds `ARG FORGE_DATE` and `RUN apk --no-cache upgrade` to the Alpine runtime stages of the Dockerfile. If UPGRADE_NOTES.md then lists the Dockerfile under "Left to you", add both lines directly below the production stage's `FROM`. Then build and deploy a new release.
- **scaffold:** a new project's first commit passes its prettier hook again ([#4023](https://github.com/reliant-labs/forge/pull/4023))

## [v1.56.0] - 2026-12-25

### Added

- **pkg:** move CLI-only libraries to internal/ and drop three stutters ([#3775](https://github.com/reliant-labs/forge/pull/3775))
- **deploy:** a control plane's image-signature verifier reads private images — the platform registry with the org's own credential, Artifact Registry as the org's federated principal, any other registry through signing.registry_credentials ([#3703](https://github.com/reliant-labs/forge/pull/3703))
- **benefits:** the Reliant adoption ladder in the benefits registry — docs/hosted/capability-tiers.md, forge why --cloud [--at <rung>] and the cloud/what-you-get skill ([#3700](https://github.com/reliant-labs/forge/pull/3700))
- **deploy:** a projected kubeconfig gives a same-cluster reader its credential with no Secret ([#3945](https://github.com/reliant-labs/forge/pull/3945))
- **status:** read an unclaimed deploy with its stored claimable token, and raise the claimable fallback to 256 MiB ([#3800](https://github.com/reliant-labs/forge/pull/3800))
- **obs:** ClientApp.attestation (off/audit/enforce), refused unless the CP verifies it; app-side guidance in instrument skills ([#3702](https://github.com/reliant-labs/forge/pull/3702))
- **deploy:** a StoreSource can sync a kubernetes.io/dockerconfigjson pull Secret ([#3935](https://github.com/reliant-labs/forge/pull/3935))
- **skills:** review any app's production readiness and get a scored report card ([#3975](https://github.com/reliant-labs/forge/pull/3975))

### Changed

- forge lints itself with rowserrcheck, sqlclosecheck, spancheck, bodyclose, wastedassign, durationcheck and nilnesserr ([#3729](https://github.com/reliant-labs/forge/pull/3729))
- **benefits:** restore drill, signed delivery and tenant isolation say exactly what is checked ([#3973](https://github.com/reliant-labs/forge/pull/3973))

### Fixed

- **deploy:** a wiped OpenBao stays refused after its recovery Secret is deleted ([#3937](https://github.com/reliant-labs/forge/pull/3937))
- **test:** forge test flakes confirm names the failing tests of a run's Windows and macOS jobs ([#3989](https://github.com/reliant-labs/forge/pull/3989))
- **lint:** split stsresize.Build, over the length limit since it moved to internal/ ([#4000](https://github.com/reliant-labs/forge/pull/4000))
- **build:** a registry error during an upload starts the upload again instead of failing the build ([#3997](https://github.com/reliant-labs/forge/pull/3997))
- **deploy:** an env that runs only published images can be deployed ([#3985](https://github.com/reliant-labs/forge/pull/3985))
- **migrate:** a first migration on Postgres 14 no longer fails on a role that cannot log in ([#3969](https://github.com/reliant-labs/forge/pull/3969))
- **obs:** show the web runtime's clicks in session timelines ([#3987](https://github.com/reliant-labs/forge/pull/3987))
- **pgtest:** each embedded test server has a password of its own ([#4006](https://github.com/reliant-labs/forge/pull/4006))
- **kcl:** forge commands that install libkcl at the same moment on Windows no longer fail with Access is denied ([#3988](https://github.com/reliant-labs/forge/pull/3988))
- **new:** project new replaces no installed codegen tool, and reads the connect major from the new project ([#3990](https://github.com/reliant-labs/forge/pull/3990))
- **test:** the pgtest server password test no longer breaks go vet on Windows ([#4007](https://github.com/reliant-labs/forge/pull/4007))
- **lint:** five findings of the linters main now runs ([#4009](https://github.com/reliant-labs/forge/pull/4009))
- **test:** two tests no longer trigger the Go runtime crash on Windows ([#4010](https://github.com/reliant-labs/forge/pull/4010))

## [v1.55.0] - 2026-12-25

### Added

- **new,hosting:** one stack detector (forge project detect), and every detected stack deploys to Reliant Cloud with no config, each claim proven by a test that builds it ([#3699](https://github.com/reliant-labs/forge/pull/3699))
- **deploy:** roll back by deploying an earlier release on every runtime; a release keeps a copy of its file artifacts, store uploads refuse a rollback (OnExternal.irreversible, judged per workload) ([#3698](https://github.com/reliant-labs/forge/pull/3698))
- **db:** db query can go through the control plane for a self-run env's external database (query_via = "control_plane") ([#3940](https://github.com/reliant-labs/forge/pull/3940))

### Changed

- **kcl:** the negative telemetry test expects the refusal's current words ([#3962](https://github.com/reliant-labs/forge/pull/3962))
- **cli:** delete flaky TestE2EDebugEnvUpAttachAndStart ([#3984](https://github.com/reliant-labs/forge/pull/3984))

### Fixed

- **gate:** check-compat judges a migration renamed within db/migrations ([#3955](https://github.com/reliant-labs/forge/pull/3955))
- **gocacheprog:** a reader that cannot restamp a trusted output gets a copy, so a cache trim no longer deletes it under the build ([#3958](https://github.com/reliant-labs/forge/pull/3958))
- **scaffold:** a new project's image takes Alpine's published package fixes, so its deploy is not refused over an old zlib ([#3956](https://github.com/reliant-labs/forge/pull/3956))
- **cluster:** keep Secret values out of kubectl's last-applied annotation ([#3925](https://github.com/reliant-labs/forge/pull/3925))
- **skill:** skill search sends DORA, experiment-result and uptime-result questions to the skills behind forge obs dora, experiments and uptime ([#3725](https://github.com/reliant-labs/forge/pull/3725))
- **gitsource:** concurrent forge runs resolving one pinned source share a single fetch ([#3963](https://github.com/reliant-labs/forge/pull/3963))
- **deploy:** an OpenBao store no longer grants another cluster's names to its own same-named namespace ([#3946](https://github.com/reliant-labs/forge/pull/3946))
- **deploy:** access-admin cannot rewrite its own login mount (least privilege) ([#3944](https://github.com/reliant-labs/forge/pull/3944))

## [v1.54.0] - 2026-12-24

### Added

- **selfupdate:** an app can make the exec itself, and revert at once ([#3939](https://github.com/reliant-labs/forge/pull/3939))

## [v1.53.2] - 2026-12-24

### Fixed

- **obs:** the --explain note no longer says how the control plane stores telemetry ([#3930](https://github.com/reliant-labs/forge/pull/3930))

## [v1.53.1] - 2026-12-24

### Fixed

- **deploy:** an admission policy on a second cluster no longer makes the preflight ask it for the namespace's Secrets ([#3927](https://github.com/reliant-labs/forge/pull/3927))

## [v1.53.0] - 2026-12-23

### Added

- **mobile:** add a native telemetry runtime for sessions and JavaScript errors ([#3922](https://github.com/reliant-labs/forge/pull/3922))

### Fixed

- **pgtest:** keep TMPDIR-isolated pool tests off the gates FORGE_TEST_POSTGRES_DIR root ([#3926](https://github.com/reliant-labs/forge/pull/3926))

## [v1.52.0] - 2026-12-23

### Added

- **web-runtime:** the LCP span says what kind of element was the largest paint ([#3900](https://github.com/reliant-labs/forge/pull/3900))
- **deploy:** scope a workload's default ConfigMap and Secret read to named objects with configRead ([#3912](https://github.com/reliant-labs/forge/pull/3912))
- **identity:** the render refuses a hosted identity secret the control plane cannot read, and names the one to use ([#3894](https://github.com/reliant-labs/forge/pull/3894))
- **pgo:** an env opts in to profile-guided builds, so dev, tests and lint stop compiling dependencies twice ([#3908](https://github.com/reliant-labs/forge/pull/3908))
- **uptime:** one uptime alert per backend, naming the routes that fail ([#3892](https://github.com/reliant-labs/forge/pull/3892))
- **kcl:** a hosted frontend can name an API on the control plane's own cluster (forge.ClusterWorkload) ([#3906](https://github.com/reliant-labs/forge/pull/3906))

### Changed

- make the debug e2e, SBOM concurrency and proof-lock tests hold on a loaded gate host ([#3914](https://github.com/reliant-labs/forge/pull/3914))
- **hostinfra:** remove flaky TestTelemetryAgentLifecycleWithAStandInCollector ([#3920](https://github.com/reliant-labs/forge/pull/3920))

### Fixed

- **observe:** check the attribute exists before parsing it in the GenAI normalisation rules ([#3909](https://github.com/reliant-labs/forge/pull/3909))
- **ci:** give the integration-storage lane 15m, as the shared gate daemon's latency can exceed 5m ([#3911](https://github.com/reliant-labs/forge/pull/3911))
- **obs:** forge obs vitals says how many measurements are bots', --class human leaves them out, and FrontendLCPPoor ignores them ([#3896](https://github.com/reliant-labs/forge/pull/3896))
- **cli:** forge release where finds a control plane's releases: it asks for the env's project ([#3913](https://github.com/reliant-labs/forge/pull/3913))
- **components:** filter_toolbar no longer fails lint in a Vite frontend, and the Ray e2es fit the nightly's 4-CPU runner ([#3910](https://github.com/reliant-labs/forge/pull/3910))
- **skills:** move user administration out of deploy/managed-identity into a sub-skill ([#3919](https://github.com/reliant-labs/forge/pull/3919))
- **test:** a registry's bare "Rate exceeded" is a host failure, never a flaky test ([#3918](https://github.com/reliant-labs/forge/pull/3918))
- **ci:** an Expo release no longer turns main red, and a red scheduled run opens an issue ([#3904](https://github.com/reliant-labs/forge/pull/3904))

## [v1.51.0] - 2026-12-23

### Added

- **obsquery:** read an uptime check's daily availability beyond the 30-day metrics retention ([#3898](https://github.com/reliant-labs/forge/pull/3898))
- **statuspage:** the built-in status page takes status.reliantlabs.io's design, with a designed light theme; each app keeps its own logo and accent ([#3903](https://github.com/reliant-labs/forge/pull/3903))
- **statuspage:** an open status page stops claiming the present after two minutes, and a frozen page renders as Status unavailable ([#3905](https://github.com/reliant-labs/forge/pull/3905))
- **identity:** create accounts with UUIDv4 ids via ManagedIdentity.user_id_format ([#3907](https://github.com/reliant-labs/forge/pull/3907))

### Fixed

- **gocacheprog:** a put that reuses a cached output restamps it, so a cache trim no longer deletes it under the build ([#3891](https://github.com/reliant-labs/forge/pull/3891))
- **release:** a new lint rule or template fix takes its version from the release that ships it ([#3895](https://github.com/reliant-labs/forge/pull/3895))
- **statuspage:** the status page's headline is readable, and the page no longer scrolls sideways on a phone ([#3897](https://github.com/reliant-labs/forge/pull/3897))
- **storage:** the Go cache trim never deletes entries a running build may hold, however full the disk; forge lint and generate count as builds ([#3899](https://github.com/reliant-labs/forge/pull/3899))
- **storage:** a pressure prune leaves image builds' cache mounts alone, up to 40 GB ([#3901](https://github.com/reliant-labs/forge/pull/3901))
- **scaffold:** the Expo app pins expo 58.1.5 and its bundled modules, so expo-doctor passes ([#3902](https://github.com/reliant-labs/forge/pull/3902))
- **obs:** page the release timeline's ListReleases read ([#3890](https://github.com/reliant-labs/forge/pull/3890))

## [v1.50.0] - 2026-12-22

### Added

- **serverkit:** run the admin listener from a hand-composed serverkit.Run root via Server.AdminListener ([#3878](https://github.com/reliant-labs/forge/pull/3878))
- **admin:** declare which process serves admin actions in a project with no //forge:root ([#3874](https://github.com/reliant-labs/forge/pull/3874))
- **uptime:** one alert per backend when its route checks fail together ([#3875](https://github.com/reliant-labs/forge/pull/3875))
- **mobile:** native sign-in through the login broker's PKCE handoff ([#3676](https://github.com/reliant-labs/forge/pull/3676))
- **admin:** offer an admin action's response lists as rows of a subject with (forge.v1.admin_field).row_subject ([#3876](https://github.com/reliant-labs/forge/pull/3876))
- **mobile:** hosted environments accept declared native client apps ([#3687](https://github.com/reliant-labs/forge/pull/3687))
- **mobile:** universal-link sign-in callbacks with per-env association files ([#3691](https://github.com/reliant-labs/forge/pull/3691))

### Changed

- **cli:** fix the ledger change-count, pnpm-less provider suite and e2e api port tests ([#3883](https://github.com/reliant-labs/forge/pull/3883))
- the CI-script, gate-log, smoke and protofmt tests pass on macOS ([#3887](https://github.com/reliant-labs/forge/pull/3887))

### Fixed

- **cli:** the pinned-forge hand-off notice prints once per pin and forge, not on every worktree's first run each day ([#3880](https://github.com/reliant-labs/forge/pull/3880))
- **generate:** name the written handler behind a hooks-file rewrite, and stop listing gitignored files as changes ([#3879](https://github.com/reliant-labs/forge/pull/3879))
- **generate:** noticing a deleted scaffold no longer rewrites its committed ledger entry ([#3881](https://github.com/reliant-labs/forge/pull/3881))
- **skills:** the native sign-in upgrade guide is keyed to v1.50.0, the release that ships it ([#3884](https://github.com/reliant-labs/forge/pull/3884))
- **install:** a download curl wrongly reports as a success no longer stops forge.sh and install.sh ([#3885](https://github.com/reliant-labs/forge/pull/3885))
- **applinks:** opt the pure-renderer package out of requirecontract ([#3886](https://github.com/reliant-labs/forge/pull/3886))
- **lint:** forgeconv-admin-processes is keyed to v1.50.0, the release that ships it ([#3888](https://github.com/reliant-labs/forge/pull/3888))
- **lint:** forgeconv-admin-processes warns in v1.50.0, the release that first carries it, and gates from v1.51.0 ([#3889](https://github.com/reliant-labs/forge/pull/3889))

## [v1.49.0] - 2026-12-22

### Added

- **scaffold:** preview forge scaffold worker with --dry-run ([#3843](https://github.com/reliant-labs/forge/pull/3843))
- **obs:** see which releases browsers still run with forge obs skew, and tune or silence the ReleaseSkewSustained default alert ([#3849](https://github.com/reliant-labs/forge/pull/3849))

### Changed

- **testcollect:** refuse the unreachable workloads dial instead of racing for a freed port ([#3877](https://github.com/reliant-labs/forge/pull/3877))
- feat(mobile): Expo SDK 58 native scaffold and device dev loop (#3659) ([#3871](https://github.com/reliant-labs/forge/pull/3871))

### Fixed

- **build:** sanitize git-derived image tags into valid docker tags ([#3873](https://github.com/reliant-labs/forge/pull/3873))
- **generate:** keep generated output when every compile error is in hand-written code ([#3844](https://github.com/reliant-labs/forge/pull/3844))

## [v1.48.0] - 2026-12-21

### Added

- **mobile:** Expo SDK 58 native scaffold and device dev loop ([#3659](https://github.com/reliant-labs/forge/pull/3659))

### Changed

- feat(mobile): Expo SDK 58 native scaffold and device dev loop (#3659) ([#3870](https://github.com/reliant-labs/forge/pull/3870))

### Fixed

- **storage:** a Go cache trim in its own PID namespace no longer reads the machines builds as none ([#3869](https://github.com/reliant-labs/forge/pull/3869))

## [v1.47.1] - 2026-12-21

### Fixed

- **obs:** forge obs statuspage maintenance says a person publishes the window in the console again ([#3867](https://github.com/reliant-labs/forge/pull/3867))

## [v1.47.0] - 2026-12-21

### Added

- **obs:** forge obs statuspage maintenance schedule, update, cancel and list draft status page maintenance ([#3864](https://github.com/reliant-labs/forge/pull/3864))

## [v1.46.5] - 2026-12-21

No notable changes.

## [v1.46.4] - 2026-12-21

### Fixed

- **gocacheprog:** restamp cache hits every 5 minutes so a pressure trim keeps entries a long lint is still reading ([#3861](https://github.com/reliant-labs/forge/pull/3861))
- **test:** retry an image pull whose layer containerd lost committing it from ingest ([#3862](https://github.com/reliant-labs/forge/pull/3862))

## [v1.46.3] - 2026-12-21

No notable changes.

## [v1.46.2] - 2026-12-20

### Fixed

- **otelcoltest:** pull the pinned collector image with retries before docker run ([#3858](https://github.com/reliant-labs/forge/pull/3858))

## [v1.46.1] - 2026-12-20

### Changed

- task lint:forge runs forge's own forge lint lane with the pinned golangci-lint ([#3855](https://github.com/reliant-labs/forge/pull/3855))

## [v1.46.0] - 2026-12-20

### Added

- **obs:** re-land forge obs slo reads the control plane's SLO status (with the SloStatusReader contract) ([#3850](https://github.com/reliant-labs/forge/pull/3850))

### Changed

- feat(obs): forge obs slo reads the control plane's SLO status when it serves one (#3840) ([#3846](https://github.com/reliant-labs/forge/pull/3846))

## [v1.45.0] - 2026-12-20

### Added

- **dbanalyze:** read a stats snapshot over a connection the caller opened ([#3842](https://github.com/reliant-labs/forge/pull/3842))

## [v1.44.0] - 2026-12-20

### Added

- **obs:** forge obs slo reads the control plane's SLO status when it serves one ([#3840](https://github.com/reliant-labs/forge/pull/3840))

### Changed

- feat(obs): forge obs slo reads the control plane's SLO status when it serves one (#3840) ([#3845](https://github.com/reliant-labs/forge/pull/3845))

## [v1.43.0] - 2026-12-20

### Added

- **deploy:** the delivery-policy refusal lists each loosening from the control plane's structured detail ([#3838](https://github.com/reliant-labs/forge/pull/3838))

## [v1.42.1] - 2026-12-20

### Fixed

- **generate:** a pnpm frontend's tsconfig pins the web-runtime's peers to its own node_modules, so a forge linked through go.work typechecks ([#3793](https://github.com/reliant-labs/forge/pull/3793))
- **generate:** a root keeps its probe listener when the helpers it hands g.Probes to only read them, mutually recursive or through an exported Deps ([#3835](https://github.com/reliant-labs/forge/pull/3835))
- **ci:** affected readers never narrow a root go.mod change, and reach a nested module's files ([#3837](https://github.com/reliant-labs/forge/pull/3837))

## [v1.42.0] - 2026-12-20

### Added

- **uptime:** an uptime check can be recorded without alerting (default_alerts = False) ([#3792](https://github.com/reliant-labs/forge/pull/3792))
- **ci:** an ignored path still selects the tests that read it ([#3833](https://github.com/reliant-labs/forge/pull/3833))
- **ci:** an affected rule can also select importers of its packages ([#3834](https://github.com/reliant-labs/forge/pull/3834))

### Fixed

- **generate:** keep a root's probe listener when a node hands g.Probes to code that only reads them ([#3795](https://github.com/reliant-labs/forge/pull/3795))

## [v1.41.1] - 2026-12-19

No notable changes.

## [v1.41.0] - 2026-12-19

### Added

- **release:** each env's admin actions carry their manifest entry and serving workload ([#3811](https://github.com/reliant-labs/forge/pull/3811))
- **forge-ui:** filter_toolbar, the composed list filter bar with chips, pick-one and pick-any menus and a note under the options ([#3827](https://github.com/reliant-labs/forge/pull/3827))

### Fixed

- **pgtest:** a shared server shutting down is waited out or replaced, not retried once ([#3828](https://github.com/reliant-labs/forge/pull/3828))
- **adminserve:** opt the package out of contract with //forge:exclude-contract ([#3830](https://github.com/reliant-labs/forge/pull/3830))

## [v1.40.0] - 2026-12-19

### Added

- **observe:** relay spans from an untrusted edge through a trusted server to its collector ([#3802](https://github.com/reliant-labs/forge/pull/3802))
- **api:** opt rpcs into admin actions with (forge.v1.method).admin; generate the admin manifest ([#3785](https://github.com/reliant-labs/forge/pull/3785))
- **release:** record and show the versions of the products a release ships (--component-version) ([#3796](https://github.com/reliant-labs/forge/pull/3796))
- **deploy:** self-hosted envs enforce deploy freezes and promotion soak, with ad-hoc freezes on the ledger ([#3753](https://github.com/reliant-labs/forge/pull/3753))
- **events:** events:read token scope and per-env AgentEvents narrowing for automations ([#3728](https://github.com/reliant-labs/forge/pull/3728))
- **kcl:** declare what counts as a failed change per env and a workload's test lanes ([#3743](https://github.com/reliant-labs/forge/pull/3743))
- **obs:** forge obs uptime prints each uptime check's availability, failed probes, p50/p95, last probe, state and incidents ([#3720](https://github.com/reliant-labs/forge/pull/3720))
- **kcl:** declare admin actions per env, off by default ([#3799](https://github.com/reliant-labs/forge/pull/3799))
- **kcl:** declare SLOs per workload with burn-rate alerts and an error-budget delivery control ([#3738](https://github.com/reliant-labs/forge/pull/3738))
- **auth:** admin:read and admin:invoke token scopes for admin actions ([#3798](https://github.com/reliant-labs/forge/pull/3798))
- **observe:** code-set resource attributes that OTEL_RESOURCE_ATTRIBUTES cannot override (Config.ResourceAttributes) ([#3813](https://github.com/reliant-labs/forge/pull/3813))
- **activity:** search the activity store by free text, several verbs or target kinds, and list its facets ([#3781](https://github.com/reliant-labs/forge/pull/3781))
- **obs:** forge obs statuspage incident open, update, resolve and list draft status page incidents ([#3768](https://github.com/reliant-labs/forge/pull/3768))
- **deploy:** forge env deploy --policy-change-reason for loosening an env's delivery policy ([#3763](https://github.com/reliant-labs/forge/pull/3763))
- **skew:** services name their release on every response and refuse browser tabs older than skew.min_client_release ([#3745](https://github.com/reliant-labs/forge/pull/3745))
- **skew:** browser tabs send their release, offer an update when the backend moves on, and reload cleanly when outdated ([#3746](https://github.com/reliant-labs/forge/pull/3746))
- **serve:** an internal admin listener serves admin actions to operator tokens only ([#3805](https://github.com/reliant-labs/forge/pull/3805))
- **obs:** forge obs slo shows SLO attainment, error budget and burn, and suggests targets ([#3754](https://github.com/reliant-labs/forge/pull/3754))
- **cli:** forge events lists and tails the platform events your automations can trigger on ([#3771](https://github.com/reliant-labs/forge/pull/3771))
- **kcl:** declare database branches from another env ([#3737](https://github.com/reliant-labs/forge/pull/3737))
- **deploy:** forge env freeze works on hosted envs, and hosted freeze and soak refusals say when the env opens ([#3820](https://github.com/reliant-labs/forge/pull/3820))
- **cli:** forge admin lists, runs and approves an env's admin actions ([#3810](https://github.com/reliant-labs/forge/pull/3810))
- **skew:** the client-release floor is enforced from the release ledger and Vite apps show the update prompt ([#3748](https://github.com/reliant-labs/forge/pull/3748))

### Changed

- **ci:** a quick changed-package lint for the PR preflight, goimports as a go.mod tool, and scaffold Markdown checked for unreleased forge commands ([#3791](https://github.com/reliant-labs/forge/pull/3791))
- **deadcodeguard:** drop the stale tier1OwnerEntry.prefix quarantine entry ([#3812](https://github.com/reliant-labs/forge/pull/3812))
- **deps:** bump sigstore-go to v1.4.2; minimum Go 1.27.3 ([#3815](https://github.com/reliant-labs/forge/pull/3815))
- **flake:** delete overdue quarantined flaky TestWithMaintenanceYieldsToAWaitingWriter (internal/storage) ([#3826](https://github.com/reliant-labs/forge/pull/3826))
- **deps:** bump k8s.io/apiextensions-apiserver ([#3822](https://github.com/reliant-labs/forge/pull/3822))
- **deps:** bump k8s.io/streaming ([#3823](https://github.com/reliant-labs/forge/pull/3823))
- **deps:** bump github/codeql-action/upload-sarif ([#3824](https://github.com/reliant-labs/forge/pull/3824))

### Fixed

- **adopt:** an adopted Go app's forge.yaml names its go.mod module, and --claimable says why a forge.yaml does not load ([#3770](https://github.com/reliant-labs/forge/pull/3770))
- **kcl:** load libkcl from a per-version, sha256-keyed directory so forges on different KCL releases never share one ([#3808](https://github.com/reliant-labs/forge/pull/3808))
- **codegen:** a name the package declares by hand no longer leaves the scaffolded lifecycle test calling the wrong factory ([#3685](https://github.com/reliant-labs/forge/pull/3685))
- **mcp:** the hosted connector names itself Reliant Cloud ([#3814](https://github.com/reliant-labs/forge/pull/3814))
- **activity:** Filter.ExcludeTargetKinds hides target kinds in the store query, so a reader's pages stay full ([#3777](https://github.com/reliant-labs/forge/pull/3777))
- **telemetry:** run OpenTelemetry collector-contrib 0.167.0 everywhere forge pins it, with exporter batching and the OTLP receiver's idle timeout unchanged ([#3816](https://github.com/reliant-labs/forge/pull/3816))
- **obs:** declare status page methods in a contract; test fixtures pin go 1.27.3 ([#3819](https://github.com/reliant-labs/forge/pull/3819))
- **testdocker:** a k3d test cluster a killed run left is reaped by the suite's next run ([#3817](https://github.com/reliant-labs/forge/pull/3817))
- **codemod:** run the golangci govet findcall template fix on upgrade to the release that carries it ([#3818](https://github.com/reliant-labs/forge/pull/3818))
- **hostinfra:** name a postgres port taken mid-boot; host Zitadel tests retry on a fresh port ([#3825](https://github.com/reliant-labs/forge/pull/3825))
- **codemod,lint:** key the admin GetOperator template fix and admin lint rows to the release that carries them ([#3821](https://github.com/reliant-labs/forge/pull/3821))

## [v1.39.0] - 2026-12-18

### Added

- **auth:** pkg/adminaction mints and verifies single-use operator tokens bound to one rpc call ([#3790](https://github.com/reliant-labs/forge/pull/3790))
- **skill:** skill search finds forge features by the words users type (keywords, stop words, migration notes ranked last) ([#3710](https://github.com/reliant-labs/forge/pull/3710))

### Changed

- **deps:** Go 1.27.5 toolchain and newest Go deps (grpc 1.86, otel 1.48, connect-go 2.2, vanguard 0.6, x/\*), ClickHouse 26.8.68.13 test image ([#3779](https://github.com/reliant-labs/forge/pull/3779))
- **deploy:** env deploy and env build evaluate each identical KCL render once ([#3695](https://github.com/reliant-labs/forge/pull/3695))
- **generator:** ConnectV2 scaffold test expects connect-go v2.2.0 ([#3807](https://github.com/reliant-labs/forge/pull/3807))

### Fixed

- **auth:** report an API key or session that could not be checked as retryable, not Unauthenticated ([#3778](https://github.com/reliant-labs/forge/pull/3778))
- **storage:** the Go cache's hard-pressure trim no longer deletes entries running builds are reading ([#3804](https://github.com/reliant-labs/forge/pull/3804))
- **generate:** fail when the composition graph's packages do not load instead of writing an untyped graph ([#3806](https://github.com/reliant-labs/forge/pull/3806))

## [v1.38.0] - 2026-12-18

### Added

- **dbanalyze:** advise on unused indexes, seq scans, slow queries and bloat ([#3733](https://github.com/reliant-labs/forge/pull/3733))
- **obs:** forge obs experiments prints each A/B test's readout with a decision hint ([#3719](https://github.com/reliant-labs/forge/pull/3719))
- **observe:** capture a heap and goroutine profile when a process nears its memory limit, and take goroutine profiles with the heap snapshot by default ([#3740](https://github.com/reliant-labs/forge/pull/3740))
- **test:** forge test report --cost ranks lanes and tests by CI cost next to what they caught ([#3680](https://github.com/reliant-labs/forge/pull/3680))
- **alerting:** pgstore runs a caller's hook inside Apply's transaction ([#3752](https://github.com/reliant-labs/forge/pull/3752))
- **vuln:** control-plane envs skip the local grype scan; deploy prints the control plane's verdict ([#3707](https://github.com/reliant-labs/forge/pull/3707))
- **kcl:** declare deploy freeze windows, approval roles and promotion soak per env ([#3713](https://github.com/reliant-labs/forge/pull/3713))
- **obs:** forge obs dora prints DORA metrics from the control plane's release ledger, and obs query --panel runs a delivery panel ([#3714](https://github.com/reliant-labs/forge/pull/3714))
- **lint:** --skip-golangci and a flag for every gating lane, so a merge gate can run all project lanes in minutes ([#3731](https://github.com/reliant-labs/forge/pull/3731))
- **kcl:** declare version-skew handling and asset retention per frontend ([#3711](https://github.com/reliant-labs/forge/pull/3711))
- **accesstoken:** status:write and status:publish scopes for status page incidents ([#3766](https://github.com/reliant-labs/forge/pull/3766))
- **obs:** forge obs profile reads one pod's snapshot nearest before a time (--pod, --before) and lists snapshots (--snapshots) ([#3741](https://github.com/reliant-labs/forge/pull/3741))
- **skills:** a throwaway deploy goes to a sandbox org, and --org's refusal says how to reach another org ([#3657](https://github.com/reliant-labs/forge/pull/3657))
- **kcl:** declare access protection for hosted workloads, frontends and previews ([#3716](https://github.com/reliant-labs/forge/pull/3716))
- **db:** mark PII columns in migrations and build masked database copies ([#3735](https://github.com/reliant-labs/forge/pull/3735))
- **kcl:** render with KCL 0.13.4 (toolpins.KCLRuntimeVersion) and stop shelling out to the kcl CLI to render ([#3774](https://github.com/reliant-labs/forge/pull/3774))
- **crud:** crud.KeepUpdatedAt() makes one Update or UpdateMasked leave the managed updated_at as stored ([#3788](https://github.com/reliant-labs/forge/pull/3788))
- **hosted:** an adopted app runs on the hosted runtime: emptyDir scratch, unprivileged ports, one worker on the claimable plan, and a crashed container's last log lines in its status ([#3797](https://github.com/reliant-labs/forge/pull/3797))

### Changed

- **gate:** every lane of the main gate skips the tests ci/quarantine/ names, the guards, e2e and integration lanes included ([#3762](https://github.com/reliant-labs/forge/pull/3762))
- **skill:** llm-migration lists what forge maps from Langfuse today ([#3755](https://github.com/reliant-labs/forge/pull/3755))
- **lint:** skip govet's findcall and run golangci-lint's go subprocesses on the module toolchain ([#3705](https://github.com/reliant-labs/forge/pull/3705))
- **deps:** pin golangci-lint v2.16.0 (cold lint 20% faster, 38% less memory) ([#3708](https://github.com/reliant-labs/forge/pull/3708))
- **gate:** record the e2e and guards lanes' test results and each shard's compile time ([#3764](https://github.com/reliant-labs/forge/pull/3764))
- ci(gate): record the e2e and guards lanes' test results and each shard's compile time (#3764) ([#3786](https://github.com/reliant-labs/forge/pull/3786))
- ci(gate): record the e2e and guards lanes' test results and each shard's compile time (#3764) ([#3787](https://github.com/reliant-labs/forge/pull/3787))
- **apigate:** pkg/ Go API changes no longer need an owner label or codemod ([#3772](https://github.com/reliant-labs/forge/pull/3772))

### Fixed

- **storage:** confine the storage integration tests to their own Docker objects on the shared gate daemon ([#3765](https://github.com/reliant-labs/forge/pull/3765))
- **upgrade:** .gitattributes routes \*\_gen.md only where runbooks are on ([#3758](https://github.com/reliant-labs/forge/pull/3758))
- **secrets:** forge env secret set prompts at a terminal, reads with no echo, and renders the env once ([#3721](https://github.com/reliant-labs/forge/pull/3721))
- **testdocker:** label test containers with their owner process so a host reaper can remove a killed run's leftovers ([#3734](https://github.com/reliant-labs/forge/pull/3734))
- **lint:** forge passes its own forge lint (contract, test-waits) and gate:lint runs it ([#3723](https://github.com/reliant-labs/forge/pull/3723))
- **proto:** recommend the trailing-package forge:unmanaged header form, which no generator copies ([#3756](https://github.com/reliant-labs/forge/pull/3756))
- **pkg:** give every pkg/ package one Go doc comment, and lint for it ([#3769](https://github.com/reliant-labs/forge/pull/3769))
- **vuln:** pass the promote retrys scan timing as an argument, not a field only tests set ([#3776](https://github.com/reliant-labs/forge/pull/3776))
- **obs:** declare Cloud.Dora in a DoraReader contract so forge passes its own contract lint ([#3780](https://github.com/reliant-labs/forge/pull/3780))
- **generate:** the composition graph retries a dependency's export data it could not read, and refuses a graph typed without it ([#3784](https://github.com/reliant-labs/forge/pull/3784))
- **skills:** export the skill-search scorer as pkg/skills.Search for reliants skill tool ([#3783](https://github.com/reliant-labs/forge/pull/3783))
- **skills:** export pkg/skills.Search and SearchEntry on main so reliant builds against it ([#3794](https://github.com/reliant-labs/forge/pull/3794))
- **lint:** a lint.rules key a newer forge defines warns, naming both forges, when the running forge predates the config ([#3789](https://github.com/reliant-labs/forge/pull/3789))

## [v1.37.0] - 2026-12-17

### Added

- **kcl:** render.GitService deploys the release's commit, Render/Fly presets read back what runs, googleplay staged rollouts; agent skills fetch before acting ([#3688](https://github.com/reliant-labs/forge/pull/3688))
- **lint:** --skip <lane> leaves named lanes out of a run, refusing an unknown lane and naming the skip in the verdict ([#3674](https://github.com/reliant-labs/forge/pull/3674))
- **env,vuln:** env validate covers forge.yaml envs:, and an SBOM's Deno coverage note is stored on the release and shown by vuln list ([#3670](https://github.com/reliant-labs/forge/pull/3670))
- **obs:** obs check answers a quiet release at once and verifies the env serves it; a static-only deploy ends when its sites serve ([#3664](https://github.com/reliant-labs/forge/pull/3664))
- **deploy:** image signing on control-plane envs (verified by a control plane that advertises enforces-image-signing) and signed self-hosted Flux bundles with flux_verify=enforce ([#3608](https://github.com/reliant-labs/forge/pull/3608))
- **test:** forge test capture records each lane's CPU time and records lanes without test results (--format none) ([#3675](https://github.com/reliant-labs/forge/pull/3675))
- **obs:** forge obs check judges self-hosted envs from your own Prometheus (Observability.read) ([#3628](https://github.com/reliant-labs/forge/pull/3628))
- **obs:** forge obs vitals prints real-user Core Web Vitals p75 per route or release, graded ([#3667](https://github.com/reliant-labs/forge/pull/3667))
- **testkit:** export a retrying image puller for projects' tests, route every forge test pull through it, and heal a pgtest 57P03 at a scratch database's first ping ([#3718](https://github.com/reliant-labs/forge/pull/3718))
- **dbanalyze:** advise on unindexed foreign keys, duplicate and invalid indexes ([#3706](https://github.com/reliant-labs/forge/pull/3706))

### Changed

- **gate:** main gate drops the scaffold lane and TestE2ENightly\*, which run nightly on Actions ([#3672](https://github.com/reliant-labs/forge/pull/3672))
- **ml:** pin k3s for the e2e clusters that apply JobSet; v0.13.0's CRD is invalid on k3d's default k3s v1.31 ([#3681](https://github.com/reliant-labs/forge/pull/3681))
- **e2e:** 86 e2e tests that caught no real defect in 30 days run nightly; deadcodeguard loads dependencies from export data ([#3686](https://github.com/reliant-labs/forge/pull/3686))
- delete the consumer canary; reliant's forge bump and the API gate cover it ([#3684](https://github.com/reliant-labs/forge/pull/3684))
- **gate:** record the gate's lint, vet and build lanes as forge test lanes ([#3673](https://github.com/reliant-labs/forge/pull/3673))
- **deploy:** push an OCI artifact's blobs concurrently, the manifest still last ([#3696](https://github.com/reliant-labs/forge/pull/3696))
- **e2e:** the ML k3d e2es that start their own cluster run nightly, off main's gate (forge main red, control-plane#5301) ([#3744](https://github.com/reliant-labs/forge/pull/3744))
- **e2e:** TestE2EMLRemediationExecutorActChaos runs nightly too; its cluster cannot start on the loaded gate host (forge main red at 466dac64a, control-plane#5301) ([#3749](https://github.com/reliant-labs/forge/pull/3749))
- **deploy:** delete the flaky TestExportConfigsValidateInThePinnedCollector (otelcol validate killed on the loaded gate host; body in #3750) ([#3751](https://github.com/reliant-labs/forge/pull/3751))
- **pgtest:** prove New heals a shared server that stops at a scratch databases first ping ([#3736](https://github.com/reliant-labs/forge/pull/3736))
- quarantine flaky TestWithMaintenanceYieldsToAWaitingWriter (internal/storage) ([#3727](https://github.com/reliant-labs/forge/pull/3727))
- **reliant.md:** open PRs with control-plane's pr-open.sh, which runs the preflight first ([#3724](https://github.com/reliant-labs/forge/pull/3724))

### Fixed

- **test:** retry the MinIO image pull a concurrent pull of the same digest can lose ([#3694](https://github.com/reliant-labs/forge/pull/3694))
- **obsbuiltin:** count a browser once across its address changes and across an org's apps ([#3666](https://github.com/reliant-labs/forge/pull/3666))
- **release:** a credential-free env build --plan rehearses a composition's hosted sites under its placeholder org, so it reaches the bundle ([#3690](https://github.com/reliant-labs/forge/pull/3690))
- forge main red at db95fdc29a73 (main-red-fix) ([#3709](https://github.com/reliant-labs/forge/pull/3709))
- **lint:** split obs check's two longest functions so forge main passes funlen again ([#3712](https://github.com/reliant-labs/forge/pull/3712))
- **test:** retry an image pull whose blob the daemon's own content store lost, the k3d-proxy red at 4dd6fd9cf09c ([#3717](https://github.com/reliant-labs/forge/pull/3717))
- **test:** retry the escrow smokes image pull on a store race; widen the gates e2e budget to 120m ([#3730](https://github.com/reliant-labs/forge/pull/3730))
- **test:** give the Ray skill e2es k3d cluster create 300s, the 180s budget a loaded gate hosts create overran ([#3742](https://github.com/reliant-labs/forge/pull/3742))
- **test:** make the MinIO, GC temp-sweep and timezone-image integration tests hold on a loaded gate host ([#3760](https://github.com/reliant-labs/forge/pull/3760))
- **githooks:** lint with the forge the project pins in the pre-push hook ([#3757](https://github.com/reliant-labs/forge/pull/3757))
- **storage:** registry GC skips an image removed between the container listing and its inspect ([#3761](https://github.com/reliant-labs/forge/pull/3761))

## [v1.36.0] - 2026-12-16

### Added

- **ci:** share gate verdicts across machines by tree, in git notes ([#3638](https://github.com/reliant-labs/forge/pull/3638))
- **release:** export the analytics ceiling's limits as the contract with the control plane ([#3661](https://github.com/reliant-labs/forge/pull/3661))
- **llmprice:** price claude-sonnet-5-5 at Anthropic's list price, and the AI cost dashboard's headline figures say "estimated, unverified" while an estimate in them is at an unverified list price ([#3626](https://github.com/reliant-labs/forge/pull/3626))
- **skills:** observability/site-speed answers site speed, page speed and Core Web Vitals questions from forge's real-user data, not Lighthouse ([#3663](https://github.com/reliant-labs/forge/pull/3663))
- **sdk:** training runs report a per-rank heartbeat and per-rank exposed communication, so hung and straggling ranks can be found ([#3624](https://github.com/reliant-labs/forge/pull/3624))
- **proto:** forge:unmanaged may name its service from the file header, out of generated docs ([#3662](https://github.com/reliant-labs/forge/pull/3662))

### Changed

- fix(generate): the compile check type-checks the project's changed packages instead of compiling them into the Go build cache (#3631) ([#3635](https://github.com/reliant-labs/forge/pull/3635))

### Fixed

- **runbook:** detect adapters by their scaffold signature, not an adapter.go file name ([#3656](https://github.com/reliant-labs/forge/pull/3656))
- **generate:** an on-demand descriptor read never rewrites a vendored proto ([#3653](https://github.com/reliant-labs/forge/pull/3653))
- **licensegate:** read nested CycloneDX components ([#3660](https://github.com/reliant-labs/forge/pull/3660))
- **ci:** write the shared-verdict host and verdict dir on the real path, and retry a pull that lost a containerd lease ([#3669](https://github.com/reliant-labs/forge/pull/3669))
- **testkit:** TestDeclaredInputsKeyGoTestCache uses per-run nonces so a shared GOCACHE cannot replay it ([#3671](https://github.com/reliant-labs/forge/pull/3671))
- **test:** the greenfield site test's registry cutoff admits forge's own newest web-runtime, so a release no longer reds main for a day ([#3689](https://github.com/reliant-labs/forge/pull/3689))
- **test:** the MinIO compose integration test pre-pulls its image with retries, and a lost layer extraction is a retried store race ([#3693](https://github.com/reliant-labs/forge/pull/3693))

## [v1.35.0] - 2026-12-16

### Added

- **kcl:** forge.platforms presets deploy to Vercel, Render and Google Play through forge.OnExternal ([#3583](https://github.com/reliant-labs/forge/pull/3583))
- **kcl:** FORGE_ALLOW_IMPORT_SKEW lifts the import-skew refusal without skipping the pinned forge ([#3598](https://github.com/reliant-labs/forge/pull/3598))
- **ml:** run Ray on a cluster you run — forge's tested KubeRay chart, forge ml discover adopts or proposes it, and a RayJob template skill ([#3625](https://github.com/reliant-labs/forge/pull/3625))
- **obs:** Observability.analytics.mode holds every product-analytics source to an aggregate or off ceiling the platform enforces at ingest ([#3567](https://github.com/reliant-labs/forge/pull/3567))
- **conversions:** capture ad click ids under an ads consent purpose, and pkg/conversions reports conversions to Google Ads and Meta ([#3596](https://github.com/reliant-labs/forge/pull/3596))
- **obsquery:** a session summary carries its recording's span and whether it is playable; the list can leave out bots ([#3619](https://github.com/reliant-labs/forge/pull/3619))
- **db:** adopt existing apps' migration tools; docs for non-Go apps, hosted cron, gap proposals ([#3606](https://github.com/reliant-labs/forge/pull/3606))
- **test:** quarantined tests run and are recorded but do not fail the lane; entries carry an owner ([#3639](https://github.com/reliant-labs/forge/pull/3639))
- **test:** every gate run uploads its test results; forge test report --slow ranks slow and flaky tests ([#3643](https://github.com/reliant-labs/forge/pull/3643))
- **security:** forge security scan --upload records the tree's SBOM on the control plane as the project's source scan, shown on the vulnerability portfolio and rescanned daily with no release or env ([#3586](https://github.com/reliant-labs/forge/pull/3586))
- **hostslot:** hold bulk heavy waiters while the load average is above a ceiling ([#3623](https://github.com/reliant-labs/forge/pull/3623))
- **test:** cacheable test runs by default; declared inputs key Go's test cache ([#3642](https://github.com/reliant-labs/forge/pull/3642))
- **ml:** serve, observe and track Ray on a cluster you run — RayService skill, Ray metrics and dashboard, discover writes the inventory, reliant-forge[ray] ([#3646](https://github.com/reliant-labs/forge/pull/3646))
- **test:** uploads send the run mark as the control plane's asserted event; forge test report --slow --event filters on it ([#3648](https://github.com/reliant-labs/forge/pull/3648))
- **obs:** forge.ClientApp mobile apps — issues by platform, crash-free health per build, obs check --client, and the skills ([#3617](https://github.com/reliant-labs/forge/pull/3617))
- **runbook:** features.runbooks pins the generated runbook pages off ([#3654](https://github.com/reliant-labs/forge/pull/3654))
- **deploy:** hosted telemetry exports — ca_namespaces publishes the store's CA where no SecretStore binds, a deploy refuses an export credential with no value, and env status shows each export's health ([#3651](https://github.com/reliant-labs/forge/pull/3651))

### Changed

- **removalguard:** Kubernetes RBAC on forge's ML cluster surface needs no per-file allowance ([#3604](https://github.com/reliant-labs/forge/pull/3604))
- **bundle:** a repo runbook note builds into the layer through runbookgen, past the secret scan ([#3620](https://github.com/reliant-labs/forge/pull/3620))
- **bundle:** the secret scan skips only runbook pages, and still refuses a Secret beside them ([#3622](https://github.com/reliant-labs/forge/pull/3622))
- **build:** the scaffolded Dockerfile cross-compiles natively instead of under emulation ([#3614](https://github.com/reliant-labs/forge/pull/3614))
- **cli:** resolve the greenfield site install as the registry stood an hour ago ([#3632](https://github.com/reliant-labs/forge/pull/3632))
- fix(generate): the compile check type-checks the project's changed packages instead of compiling them into the Go build cache (#3631) ([#3634](https://github.com/reliant-labs/forge/pull/3634))
- **cli:** resolve fresh-site npm installs as the registry stood a day ago ([#3637](https://github.com/reliant-labs/forge/pull/3637))
- **cloud:** delete the flaky TestResolveCredentialFor_RefusedExchangeIsNoCredential ([#3641](https://github.com/reliant-labs/forge/pull/3641))
- **lint:** gofmt check moves from a -race unit test to the Lint stage (scripts/ci-gofmt.sh) ([#3647](https://github.com/reliant-labs/forge/pull/3647))
- **ciguard:** TestShardRecordsThroughCapture lets FORGE_TEST_NONCE reach go test ([#3658](https://github.com/reliant-labs/forge/pull/3658))

### Fixed

- **config:** a root's reach follows provider calls made from Graph helper methods ([#3595](https://github.com/reliant-labs/forge/pull/3595))
- **obs:** obs check judges a release its traffic proves live when its deploy gates say no attempt shipped ([#3597](https://github.com/reliant-labs/forge/pull/3597))
- **windows:** heartbeat time zones resolve with no zoneinfo, and Windows-only test assumptions are pinned per OS ([#3613](https://github.com/reliant-labs/forge/pull/3613))
- **ml:** hold the Ray image with a stopped container so k3d image import finds it ([#3630](https://github.com/reliant-labs/forge/pull/3630))
- **generate:** validate type-checks the packages the build cache lacks instead of compiling them into it ([#3631](https://github.com/reliant-labs/forge/pull/3631))
- generate, codegen, obs check, scoped lint and shape fixes from the 2026-12-15 sweep ([#3605](https://github.com/reliant-labs/forge/pull/3605))
- **onboarding:** any-stack onboarding fixes — kind units, imageless build releases, Deno SBOM gaps, render metadata files, vuln patch plan, env validate, benefits, health-file PRs ([#3616](https://github.com/reliant-labs/forge/pull/3616))
- **deploy:** a restored database's credential names the recovered database ([#3644](https://github.com/reliant-labs/forge/pull/3644))
- **web-runtime:** session replay keeps whole snapshots when the tab closes, samples per RUM session and skips crawlers ([#3618](https://github.com/reliant-labs/forge/pull/3618))
- **generator:** regenerate the stale web-runtime vocabulary (#3618 added rate) ([#3645](https://github.com/reliant-labs/forge/pull/3645))
- **lint:** key the kubernetes-inventory-dead-declaration rollout row to v1.34.0, the release that ships it ([#3636](https://github.com/reliant-labs/forge/pull/3636))
- **deploy:** a hosted deploy completes when the release is live, not after the stability window ([#3615](https://github.com/reliant-labs/forge/pull/3615))
- **lint:** kubernetes-inventory-dead-declaration warns before it gates (v1.34.0 gated on arrival) ([#3650](https://github.com/reliant-labs/forge/pull/3650))
- **upgrade:** what an upgrade brings includes the release it upgrades to ([#3652](https://github.com/reliant-labs/forge/pull/3652))
- **lint:** proto-markers accepts a marker followed by its reason colon ([#3655](https://github.com/reliant-labs/forge/pull/3655))

## [v1.34.0] - 2026-12-15

### Added

- **observability:** the Langfuse SDK sends to forge by changing only LANGFUSE_BASE_URL and its keys ([#3476](https://github.com/reliant-labs/forge/pull/3476))
- **obs:** default AI alerts for model and tool call errors, model latency and token spend ([#3481](https://github.com/reliant-labs/forge/pull/3481))
- **release:** a release cut proves the modelcar image holds its ModelPack's files ([#3467](https://github.com/reliant-labs/forge/pull/3467))
- **ml:** render the declared ML remediation policy as a ConfigMap the control plane reads ([#3477](https://github.com/reliant-labs/forge/pull/3477))
- **accesstoken:** obs:content:read, a per-env scope for captured GenAI content ([#3471](https://github.com/reliant-labs/forge/pull/3471))
- **runbook:** hosted runbooks in forge obs issue and alerts ([#3461](https://github.com/reliant-labs/forge/pull/3461))
- **ml:** forge ml remediation plan proposes cordon and replace for a GPU fault, read-only ([#3474](https://github.com/reliant-labs/forge/pull/3474))
- **observe:** Langfuse SDK spans normalise onto the gen_ai.\* keys the AI hub reads ([#3469](https://github.com/reliant-labs/forge/pull/3469))
- **runbook:** promote a hosted runbook page into the repo ([#3465](https://github.com/reliant-labs/forge/pull/3465))
- **db:** forge db backups lists restored copies; --adopt reads the restore ([#3464](https://github.com/reliant-labs/forge/pull/3464))
- **observability:** inventory lists nest, so Kueue ClusterQueue quota and usage reach Reliant ([#3446](https://github.com/reliant-labs/forge/pull/3446))
- **sdk:** training checkpoints fenced by the control plane's training-run ledger, with resume bound to the run's own storage ([#3475](https://github.com/reliant-labs/forge/pull/3475))
- **ml:** an ml:ledger access-token scope and an ml_ledger_token control-plane secret for training-run ledger credentials ([#3466](https://github.com/reliant-labs/forge/pull/3466))
- **releasehealth:** judge AI cost per trace, score drops and feedback drops in release health, warn-only ([#3480](https://github.com/reliant-labs/forge/pull/3480))
- **observe:** declare opt-in GenAI content capture per env, off by default ([#3479](https://github.com/reliant-labs/forge/pull/3479))
- **obs:** forge obs trace --transcript fills transcript content when you hold obs:content:read ([#3484](https://github.com/reliant-labs/forge/pull/3484))
- **deploy:** opt an environment into sleep ([#3491](https://github.com/reliant-labs/forge/pull/3491))
- **accesstoken:** add the secret:use scope for approved exec with a stored secret ([#3496](https://github.com/reliant-labs/forge/pull/3496))
- **ml:** forge ml remediations lists the control plane's proposals, and remediation alerts page the declared receivers ([#3495](https://github.com/reliant-labs/forge/pull/3495))
- **changes:** prompts as Changes — prompt files content-addressed in the release shape, forge.change.\* on GenAI spans, a feedback readout ([#3505](https://github.com/reliant-labs/forge/pull/3505))
- **obs:** forge obs init declares an env document's content capture for monitoring-only envs ([#3499](https://github.com/reliant-labs/forge/pull/3499))
- **storage:** machine storage gc removes host images unused past image_unused ([#3497](https://github.com/reliant-labs/forge/pull/3497))
- **evals:** offline evals for LLM apps — forge evals run/check/record with release and Change-variant subjects, versioned datasets, eval gates on the promotion plan ([#3503](https://github.com/reliant-labs/forge/pull/3503))
- **evals:** declare online LLM-as-judge evaluators in evals.yaml, shipped in the release shape ([#3506](https://github.com/reliant-labs/forge/pull/3506))
- **ml:** declare hot spares on an ML stack, as Kueue placeholder workloads the training run preempts ([#3498](https://github.com/reliant-labs/forge/pull/3498))
- **ml:** an in-cluster ML remediation executor proposes from live signals (recommend), released as a signed image ([#3500](https://github.com/reliant-labs/forge/pull/3500))
- **hostedbundle:** build a hosted static site's release and bundle from Go, for a control plane publishing a site it owns ([#3520](https://github.com/reliant-labs/forge/pull/3520))
- **obsbuiltin:** export the Acquisition attribution CTEs so a product's own reads count as the dashboard does ([#3521](https://github.com/reliant-labs/forge/pull/3521))
- **secrets:** StoreSource names can follow the latest version ([#3519](https://github.com/reliant-labs/forge/pull/3519))
- **secrets:** access_token generated secrets and forge env secret request ([#3518](https://github.com/reliant-labs/forge/pull/3518))
- **ml:** an ML remediation executor can authenticate with a key the control plane delivers, for a cluster whose issuer cannot be registered ([#3510](https://github.com/reliant-labs/forge/pull/3510))
- **ml:** ML remediation act mode cordons a failed GPU node and restarts the run, within a declared budget ([#3504](https://github.com/reliant-labs/forge/pull/3504))
- **skills:** pin scope and provenance in code reviews and research ([#3522](https://github.com/reliant-labs/forge/pull/3522))
- **ml:** ML remediation acts on hung runs and stragglers: restart the workers, request a flight-recorder dump ([#3507](https://github.com/reliant-labs/forge/pull/3507))
- **release:** declared build outputs carry a version, URI and provided SBOM; their SBOM is read from the build's directory ([#3530](https://github.com/reliant-labs/forge/pull/3530))
- **obs:** crashes a client reports with no severity become issues ([#3542](https://github.com/reliant-labs/forge/pull/3542))
- **vuln:** forge vuln patch bumps vulnerable GitHub Actions ([#3524](https://github.com/reliant-labs/forge/pull/3524))
- **obs:** forge obs digest reports an env's health as markdown or JSON, with a Reliant workflow that files it on GitHub ([#3529](https://github.com/reliant-labs/forge/pull/3529))
- **ml:** ML remediation rewinds a run past a loss spike to its last fenced checkpoint ([#3508](https://github.com/reliant-labs/forge/pull/3508))
- **gate:** forge gate run records any command's exit as a gate ([#3523](https://github.com/reliant-labs/forge/pull/3523))
- **ml:** the Python SDK dumps its stacks and NCCL flight recorder when the remediation executor requests a dump ([#3509](https://github.com/reliant-labs/forge/pull/3509))
- **project:** project new --kind observe and --kind any declare any repo record-only, and --beside grows a Go project beside a legacy app ([#3535](https://github.com/reliant-labs/forge/pull/3535))
- **security:** forge security scan reports a tree's vulnerabilities, secrets, licenses and unpinned Actions in one document ([#3528](https://github.com/reliant-labs/forge/pull/3528))
- **release:** forge signs the images it pushes with a customer key or keyless Sigstore, and verifies them at promote ([#3536](https://github.com/reliant-labs/forge/pull/3536))
- **deploy:** forge.OnExternal deploys and verifies a workload with no image by its release artifact's version ([#3532](https://github.com/reliant-labs/forge/pull/3532))
- **deploy:** run a database's own migration tool as a recorded deploy step before any workload moves ([#3543](https://github.com/reliant-labs/forge/pull/3543))
- **deploy:** delivery_policy.license_gate refuses a self-hosted promotion over a license the env does not accept ([#3531](https://github.com/reliant-labs/forge/pull/3531))
- **vuln:** forge vuln patch moves a vulnerable Swift package's pin, in a SwiftPM package or an Xcode project ([#3540](https://github.com/reliant-labs/forge/pull/3540))
- **obs:** obs init --lang writes the instrumentation snippet, obs doctor reports each service's adoption tier ([#3539](https://github.com/reliant-labs/forge/pull/3539))
- **obs:** forge.Heartbeat check-in monitors raise HeartbeatMissed for jobs forge does not run, and forge obs checkin reports them ([#3538](https://github.com/reliant-labs/forge/pull/3538))
- **vuln:** forge vuln patch bumps a Deno project's vulnerable npm import with deno add ([#3541](https://github.com/reliant-labs/forge/pull/3541))
- **kcl:** forge.platforms presets drive Supabase Edge Functions, Fly.io and TestFlight through forge.OnExternal ([#3534](https://github.com/reliant-labs/forge/pull/3534))
- **obs:** Observability.exports fans telemetry out to otlp, Sentry and Datadog from every forge-rendered collector ([#3555](https://github.com/reliant-labs/forge/pull/3555))
  - Agent: To also send an env's telemetry to Honeycomb, Sentry, Datadog or PostHog Logs, add forge.TelemetryExport entries to Observability.exports (forge skill load observability/destination/exports).
- **obsquery:** IssueEventOrCrashFilterSQL, the hosted error view's filter with crashes and without WARN ([#3560](https://github.com/reliant-labs/forge/pull/3560))
- **obs:** forge.Heartbeat takes a cron schedule and timezone as well as every ([#3572](https://github.com/reliant-labs/forge/pull/3572))
- **obs:** forge.ClientApp declares a mobile app, and forge obs client-key mints its publishable ingest key ([#3570](https://github.com/reliant-labs/forge/pull/3570))
- **deploy:** delivery_policy.license_gate on a control-plane env, judged by a control plane that advertises enforces-license-gate ([#3568](https://github.com/reliant-labs/forge/pull/3568))
- **obs:** a failed request's exception recorded only on its span becomes a local issue ([#3565](https://github.com/reliant-labs/forge/pull/3565))
- **obs:** obs init --lang for swift, android, deno (Supabase Edge) and java ([#3571](https://github.com/reliant-labs/forge/pull/3571))
- **release:** a self-hosted promote verifies each signed image's SLSA provenance names this release, not just its signature ([#3569](https://github.com/reliant-labs/forge/pull/3569))
- **skills:** debug pins the commit it reads against the release that runs, and tags findings, like code-review ([#3574](https://github.com/reliant-labs/forge/pull/3574))
- **obs:** hosted envs record Observability.exports in the release, gated on forwards-telemetry-exports ([#3575](https://github.com/reliant-labs/forge/pull/3575))
  - Agent: A hosted env's Observability.exports deploy only to a control plane advertising forwards-telemetry-exports; credential.key names the env's hosted secret (forge skill load observability/destination/exports).
- **skill:** a shipped skill can be renamed with aliases: frontmatter, and migration is now migration/port-go ([#3564](https://github.com/reliant-labs/forge/pull/3564))

### Changed

- fix(gate): go's package patterns skip node_modules, so an npm install no longer races the guards lane (control-plane#4765) (#3472) ([#3482](https://github.com/reliant-labs/forge/pull/3482))
- fix(gate): go's package patterns skip node_modules, so an npm install no longer races the guards lane (control-plane#4765) (#3472) ([#3483](https://github.com/reliant-labs/forge/pull/3483))
- **changes:** Changes is out of beta ([#3456](https://github.com/reliant-labs/forge/pull/3456))
- **proposals:** ML remediation executor, recommend first ([#3457](https://github.com/reliant-labs/forge/pull/3457))
- **deploy:** hosted cron and workload minimum shapes ([#3460](https://github.com/reliant-labs/forge/pull/3460))
- **deploy:** databases sleep when their apps do ([#3462](https://github.com/reliant-labs/forge/pull/3462))
- **proposals:** durable training-run ledger and checkpoint fencing ([#3458](https://github.com/reliant-labs/forge/pull/3458))
- **cli:** delete flaky TestE2EDirectApplyEnvInstallsNoFlux and TestE2EClusterUpInstallsADeclaredFluxChart ([#3486](https://github.com/reliant-labs/forge/pull/3486))
- **skills:** fence training checkpoints through the training-run ledger from the deploy/training template ([#3478](https://github.com/reliant-labs/forge/pull/3478))
- **cli:** delete flaky TestE2EDirectApplySecretsLandAndStayOutOfTheBundle ([#3489](https://github.com/reliant-labs/forge/pull/3489))
- **cli:** delete flaky TestE2EClusterConnect_TokenAgainstARealCluster ([#3493](https://github.com/reliant-labs/forge/pull/3493))
- feat(ml): an in-cluster ML remediation executor proposes from live signals (recommend), released as a signed image (#3500) ([#3516](https://github.com/reliant-labs/forge/pull/3516))
- feat(ml): an in-cluster ML remediation executor proposes from live signals (recommend), released as a signed image (#3500) ([#3517](https://github.com/reliant-labs/forge/pull/3517))
- **cli:** the claimable deploy tests repeat the deploy's error after its output, so a gate's log tail keeps it ([#3533](https://github.com/reliant-labs/forge/pull/3533))
- **ml:** a nightly KWOK lane proves ML remediation's guardrails at 500 GPU nodes ([#3513](https://github.com/reliant-labs/forge/pull/3513))
- **guards:** scripts/ci-test-packages.sh walkers lists the tree-walking guard tests ([#3537](https://github.com/reliant-labs/forge/pull/3537))
- **adopt:** route an existing app in any language into forge's adoption steps from every entry skill ([#3525](https://github.com/reliant-labs/forge/pull/3525))
- **skills:** observability/instrument guides for any runtime ([#3526](https://github.com/reliant-labs/forge/pull/3526))
- **skills:** adopt playbooks for any stack, Supabase, mobile, frameworks, strangler, data/ML jobs ([#3527](https://github.com/reliant-labs/forge/pull/3527))
- **deps:** bump the go-patch group across 1 directory with 13 updates ([#3550](https://github.com/reliant-labs/forge/pull/3550))
- **deps:** bump buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go ([#3553](https://github.com/reliant-labs/forge/pull/3553))
- **deps:** bump alpine from 3.24 to 3.25 in the docker group ([#3548](https://github.com/reliant-labs/forge/pull/3548))
- **deps:** bump connectrpc.com/connect/v2 from 2.0.2 to 2.1.0 ([#3554](https://github.com/reliant-labs/forge/pull/3554))
- **deps:** bump the go-minor group across 1 directory with 4 updates ([#3556](https://github.com/reliant-labs/forge/pull/3556))
- connect-go v2.1.0 bump (#3554) and its scaffold follow-up (#3557) ([#3558](https://github.com/reliant-labs/forge/pull/3558))
- **cli:** a license gate on a control-plane env renders and reaches the shape ([#3591](https://github.com/reliant-labs/forge/pull/3591))
- **deps:** bump the github-actions group with 2 updates ([#3549](https://github.com/reliant-labs/forge/pull/3549))

### Fixed

- **obs:** obs check judges a cron-only env by its runs, not request telemetry ([#3463](https://github.com/reliant-labs/forge/pull/3463))
- **e2eshard:** drop timings for the e2e tests deleted in #3486 ([#3488](https://github.com/reliant-labs/forge/pull/3488))
- **benefits:** carry the paid-env sleep opt-in into benefits.yaml ([#3492](https://github.com/reliant-labs/forge/pull/3492))
- **ml:** the tested Kueue values start the 0.21 controller (waitForPodsReady has no enable field) ([#3501](https://github.com/reliant-labs/forge/pull/3501))
- **scaffold:** a new project's prod fits the free plan ([#3502](https://github.com/reliant-labs/forge/pull/3502))
- forge main red at 2998a33ac899 (main-red-fix) ([#3511](https://github.com/reliant-labs/forge/pull/3511))
- **skills:** move adopts exit list into adopt/leaving so adopt fits its load budget ([#3544](https://github.com/reliant-labs/forge/pull/3544))
- forge main red at 8c33aff1d646 (main-red-fix) ([#3545](https://github.com/reliant-labs/forge/pull/3545))
- **ml:** retry the JobSet completion mark that loses a race; widen e2e budgets on the gate ([#3547](https://github.com/reliant-labs/forge/pull/3547))
- **connect:** follow the connect-go v2.1.0 bump in the scaffold and wire-parity tests ([#3557](https://github.com/reliant-labs/forge/pull/3557))
- **bundle:** the secret scan does not read runbook pages as YAML ([#3559](https://github.com/reliant-labs/forge/pull/3559))
- **deploy:** a required_gates refusal over the env's own migration step gate says why and how to carry the previous env's verdict ([#3566](https://github.com/reliant-labs/forge/pull/3566))
- **start:** forge start and the invalid --kind hint name --kind observe, --kind any and --beside ([#3561](https://github.com/reliant-labs/forge/pull/3561))
- **release:** forge release record files a version-only record from a repo whose only forge file is an env document, signed in or not ([#3563](https://github.com/reliant-labs/forge/pull/3563))
- **ci:** a repo with no Go module gets a passing checks gate: Go rows are N/A and vuln-sbom stays ([#3562](https://github.com/reliant-labs/forge/pull/3562))
- **lint:** no-dotenv skips outside a forge project ([#3578](https://github.com/reliant-labs/forge/pull/3578))
- **deploy:** an env of only image-less OnExternal workloads promotes its files-only release; the Supabase preset deploys with CLI 3 ([#3577](https://github.com/reliant-labs/forge/pull/3577))
- **security:** security scan notes Deno imports no deno.lock covers, and prints every suggested fix ([#3579](https://github.com/reliant-labs/forge/pull/3579))
- **new:** a Go service scaffold in place over another app's Dockerfile is refused instead of building that Dockerfile as the Go image ([#3582](https://github.com/reliant-labs/forge/pull/3582))

## [v1.33.0] - 2026-12-09

### Added

- **runbook:** edit, review and revert hosted runbook pages from forge runbook ([#3437](https://github.com/reliant-labs/forge/pull/3437))
- **ml:** forge ml discover proposes Kueue and Kubeflow Trainer from forge's tested charts ([#3439](https://github.com/reliant-labs/forge/pull/3439))
- **db:** forge db restore --adopt makes a restored database part of the app ([#3443](https://github.com/reliant-labs/forge/pull/3443))
- **sdk:** report a PyTorch Lightning run to forge with one callback (reliant-forge[lightning]) ([#3435](https://github.com/reliant-labs/forge/pull/3435))
- **runbook:** ship runbook pages with each release and link them from alerts and issues ([#3436](https://github.com/reliant-labs/forge/pull/3436))
- **runbook:** a runbooks lint lane that flags stale pages ([#3438](https://github.com/reliant-labs/forge/pull/3438))
- **cli:** forge db backups lists a managed database's backups and restore window ([#3445](https://github.com/reliant-labs/forge/pull/3445))

### Changed

- **profilequery:** make the PGO toolchain probes compile unique per run ([#3455](https://github.com/reliant-labs/forge/pull/3455))

### Fixed

- **observability:** the cluster inventory keeps the accelerator and node-pool labels on Nodes ([#3440](https://github.com/reliant-labs/forge/pull/3440))
- **observability:** the cluster inventory's collector config stays far under the ConfigMap limit with declared objects ([#3444](https://github.com/reliant-labs/forge/pull/3444))
- **cli:** drop the noop noCheckoutRunbooks resolver the dead-claims guard rejects ([#3454](https://github.com/reliant-labs/forge/pull/3454))
- **gate:** size the gate's lanes to its thread budget and run the integration lanes after e2e ([#3459](https://github.com/reliant-labs/forge/pull/3459))
- **gate:** go's package patterns skip node_modules, so an npm install no longer races the guards lane (control-plane#4765) ([#3472](https://github.com/reliant-labs/forge/pull/3472))

## [v1.32.0] - 2026-12-09

### Added

- **accesstoken:** runbooks:read, runbooks:write and runbooks:review scopes ([#3431](https://github.com/reliant-labs/forge/pull/3431))
- **runbook:** runbook pages, a generated default set and forge runbook ([#3433](https://github.com/reliant-labs/forge/pull/3433))

### Changed

- forge main is judged by our main gate (refs/notes/ci-full); Actions keeps only Windows on push ([#3429](https://github.com/reliant-labs/forge/pull/3429))
- quarantine flaky TestResolveCredentialFor_RefusedExchangeIsNoCredential (internal/cloud) ([#3432](https://github.com/reliant-labs/forge/pull/3432))
- **cli:** drop flaky TestE2ESiteAuditJudgesAFreshSiteBuild ([#3451](https://github.com/reliant-labs/forge/pull/3451))

### Fixed

- **controllertest:** envtest starts from setup-envtest's cache; ciguard builds on windows; drop flaky flux e2e ([#3447](https://github.com/reliant-labs/forge/pull/3447))
- **merge:** route generated runbook pages through forges merge driver; drop wall-clock flakes ([#3449](https://github.com/reliant-labs/forge/pull/3449))

## [v1.31.18] - 2026-12-09

### Changed

- **proposals:** record the owner's runbooks decisions ([#3427](https://github.com/reliant-labs/forge/pull/3427))

### Fixed

- **cluster:** retry the CRD Established wait while a new CRD has no status yet ([#3428](https://github.com/reliant-labs/forge/pull/3428))

## [v1.31.17] - 2026-12-08

### Fixed

- **storage:** the Go cache trim keeps an entry a build used while its unlink waited for the pacer ([#3424](https://github.com/reliant-labs/forge/pull/3424))

## [v1.31.16] - 2026-12-07

### Changed

- **proposals:** runbooks, a project wiki that agents keep current ([#3423](https://github.com/reliant-labs/forge/pull/3423))

## [v1.31.15] - 2026-12-05

### Changed

- chore(deps): bump the go-minor group across 1 directory with 4 updates (#3417) ([#3420](https://github.com/reliant-labs/forge/pull/3420))

## [v1.31.14] - 2026-12-05

### Changed

- **deps:** bump the go-minor group across 1 directory with 4 updates ([#3417](https://github.com/reliant-labs/forge/pull/3417))
- chore(deps): bump the go-minor group across 1 directory with 4 updates (#3417) ([#3419](https://github.com/reliant-labs/forge/pull/3419))

## [v1.31.13] - 2026-12-05

### Changed

- **deps:** bump the go-patch group across 1 directory with 5 updates ([#3416](https://github.com/reliant-labs/forge/pull/3416))

### Fixed

- **sdk/python:** pass the logger version by keyword for opentelemetry-sdk 1.46 ([#3415](https://github.com/reliant-labs/forge/pull/3415))

## [v1.31.12] - 2026-12-04

No notable changes.

## [v1.31.11] - 2026-12-04

No notable changes.

## [v1.31.10] - 2026-12-04

### Changed

- **cli:** remove flaky TestE2ENativeSignInPasswordPolicyAndResetAgainstZitadel (skips on host infra start) ([#3410](https://github.com/reliant-labs/forge/pull/3410))

## [v1.31.9] - 2026-12-04

No notable changes.

## [v1.31.8] - 2026-12-04

No notable changes.

## [v1.31.7] - 2026-12-04

No notable changes.

## [v1.31.6] - 2026-12-04

No notable changes.

## [v1.31.5] - 2026-12-04

No notable changes.

## [v1.31.4] - 2026-12-04

No notable changes.

## [v1.31.3] - 2026-12-03

No notable changes.

## [v1.31.2] - 2026-12-03

### Changed

- **e2e:** pull the fake-gpu-operator chart with retries and skip on a ghcr.io outage ([#3401](https://github.com/reliant-labs/forge/pull/3401))

## [v1.31.1] - 2026-12-03

### Fixed

- **deploy:** the claim link is never written to deploy logs or sent with the attempt record ([#3394](https://github.com/reliant-labs/forge/pull/3394))
- **deploy:** deploy.log and deploys.jsonl never keep the claim link ([#3396](https://github.com/reliant-labs/forge/pull/3396))

## [v1.31.0] - 2026-12-03

### Added

- **deploy:** env deploy reports how long each phase took ([#3393](https://github.com/reliant-labs/forge/pull/3393))

## [v1.30.3] - 2026-12-03

### Fixed

- **installers:** the Homebrew formula workflow copy matches the tap's self-publishing one ([#3389](https://github.com/reliant-labs/forge/pull/3389))
- **ledger:** page ListReleases so a large hosted ledger stays readable ([#3390](https://github.com/reliant-labs/forge/pull/3390))

## [v1.30.2] - 2026-12-03

### Fixed

- **deploy:** a static deploy uploads only this build's source maps ([#3388](https://github.com/reliant-labs/forge/pull/3388))

## [v1.30.1] - 2026-12-03

### Fixed

- **cli:** console links point at app.reliantlabs.io ([#3385](https://github.com/reliant-labs/forge/pull/3385))

## [v1.30.0] - 2026-12-03

### Added

- **observability:** KubernetesInventory collects declared extra objects, CRDs included, each with its own field allowlist ([#3375](https://github.com/reliant-labs/forge/pull/3375))
- **ml:** training runs on Kueue and Kubeflow Trainer from forge's tested charts, with a TrainJob template skill ([#3376](https://github.com/reliant-labs/forge/pull/3376))

## [v1.29.1] - 2026-12-02

### Fixed

- **ci:** strip CR from jq test names in the e2e ledger and fix \_run.py trailing newline ([#3382](https://github.com/reliant-labs/forge/pull/3382))

## [v1.29.0] - 2026-12-02

### Added

- **sdk:** reliant_forge.train — run/attempt/rank tagging, step metrics, fenced checkpoints, HF callback ([#3373](https://github.com/reliant-labs/forge/pull/3373))

### Changed

- the Linux gate provisions its own pinned tools, and its lint stage is main's Lint job ([#3379](https://github.com/reliant-labs/forge/pull/3379))
- **proposals:** self-hosted metrics read path for forge obs check ([#3372](https://github.com/reliant-labs/forge/pull/3372))

### Fixed

- **e2e:** pre-pull k3d images with retries and skip on a registry outage instead of failing ([#3380](https://github.com/reliant-labs/forge/pull/3380))

## [v1.28.2] - 2026-12-02

### Changed

- a sampler race and a registry outage no longer redden main ([#3377](https://github.com/reliant-labs/forge/pull/3377))

## [v1.28.1] - 2026-12-02

### Fixed

- **lease:** closing a session no longer races an in-flight query into a nil-connection panic ([#3368](https://github.com/reliant-labs/forge/pull/3368))
- **build:** a serving-only project with only models builds a release ([#3367](https://github.com/reliant-labs/forge/pull/3367))
- **releasehealth:** say why inference_kv_cache was not evaluated when its read fails ([#3371](https://github.com/reliant-labs/forge/pull/3371))
- **release:** a snapshot cut generates the modelcar's SBOM so model-only releases pass enforced gates ([#3369](https://github.com/reliant-labs/forge/pull/3369))

## [v1.28.0] - 2026-12-02

### Added

- **ml:** models as oci release artifacts — forge.Model, forge ml model push, ledger and display ([#3351](https://github.com/reliant-labs/forge/pull/3351))

### Changed

- **ml:** e2e a model release on k3d (KServe Standard, CPU vLLM modelcar, promotion, eval gate) ([#3362](https://github.com/reliant-labs/forge/pull/3362))

### Fixed

- **releasehealth:** read the KV-cache window average with an aggregation older control planes accept ([#3365](https://github.com/reliant-labs/forge/pull/3365))

## [v1.27.0] - 2026-12-02

### Added

- **ml:** eval suites as a required_gates gate — forge.EvalSuite, forge ml eval run/check/record, the eval:<suite> verdict ([#3354](https://github.com/reliant-labs/forge/pull/3354))
- **releasehealth:** judge inference SLIs from vLLM metrics, warn-only by default ([#3349](https://github.com/reliant-labs/forge/pull/3349))

### Changed

- **upgrade:** skip the pre-push executable-bit assertion on Windows ([#3361](https://github.com/reliant-labs/forge/pull/3361))
- **ml:** name KServe v0.21.0's kserve-crd and kserve-resources charts and set Standard mode in ml-mvp §1.2 ([#3363](https://github.com/reliant-labs/forge/pull/3363))

### Fixed

- **codemod:** internal-packages rewrites forge's config proto comments and lists every other mention ([#3340](https://github.com/reliant-labs/forge/pull/3340))
- **cli:** ml eval check resolves the project root on its real path ([#3364](https://github.com/reliant-labs/forge/pull/3364))

## [v1.26.0] - 2026-12-02

### Added

- **changes:** declare where a change's variants render with preview_url ([#3358](https://github.com/reliant-labs/forge/pull/3358))

### Changed

- **skills:** compact the general-agent skill to what the spawn tool does not say ([#3353](https://github.com/reliant-labs/forge/pull/3353))

### Fixed

- **upgrade:** template-fix codemods are keyed to the release they ship in, so upgrades past it still run them ([#3339](https://github.com/reliant-labs/forge/pull/3339))

## [v1.25.0] - 2026-12-02

### Added

- **generate:** (forge.v1.service).codegen_name names every per-service generated artifact, so same-named services in different proto packages coexist ([#3337](https://github.com/reliant-labs/forge/pull/3337))
- **deploy:** forge env new from a local env renders the deployed shape project new gives staging and prod ([#3338](https://github.com/reliant-labs/forge/pull/3338))
- **manifests:** stamp_release release-stamps a forge.Manifests group's objects ([#3347](https://github.com/reliant-labs/forge/pull/3347))

### Changed

- **ml:** adopt k3ss nvidia RuntimeClass into the fake-gpu-operator release ([#3345](https://github.com/reliant-labs/forge/pull/3345))
- **ml:** disable k3s packaged runtimes so fake-gpu-operator owns RuntimeClass nvidia ([#3348](https://github.com/reliant-labs/forge/pull/3348))
- call the managed hosting product Reliant Cloud ([#3346](https://github.com/reliant-labs/forge/pull/3346))
- shorter agent memory; depth moves to docs/ ([#3352](https://github.com/reliant-labs/forge/pull/3352))
- regenerate web-runtime vocabulary and fix the codegen-name skills proto package ([#3357](https://github.com/reliant-labs/forge/pull/3357))

### Fixed

- **ml:** forge ml discover proposes DCGM fields in both exporter naming schemes ([#3344](https://github.com/reliant-labs/forge/pull/3344))
- **codemod:** buf-breaking-idempotency removes a hand-made RPC_SAME_IDEMPOTENCY_LEVEL exception that switches its check off ([#3342](https://github.com/reliant-labs/forge/pull/3342))
- **web-runtime:** count client-side navigations as page views for release health ([#3350](https://github.com/reliant-labs/forge/pull/3350))

## [v1.24.0] - 2026-12-02

### Added

- **ml:** forge ml discover inventories a GPU cluster and proposes its ml.k ([#2893](https://github.com/reliant-labs/forge/pull/2893))

### Changed

- perf(debug): speak dlv's JSON-RPC directly instead of linking delve (#3253) ([#3323](https://github.com/reliant-labs/forge/pull/3323))
- **cli:** record the scaffolds coverage run with task test GOTESTRACE= ([#3333](https://github.com/reliant-labs/forge/pull/3333))
- **skills:** the tests-capture migration says a Go lane records coverage only with the race detector off since v1.23.0 ([#3335](https://github.com/reliant-labs/forge/pull/3335))
- show forge cloud cluster connect in --help, skills, errors and docs ([#3334](https://github.com/reliant-labs/forge/pull/3334))
- **ml:** remove k3ss nvidia RuntimeClass before installing fake-gpu-operator ([#3336](https://github.com/reliant-labs/forge/pull/3336))

### Fixed

- **ml:** drop test-only option fields deadcodeguard flags; match a missing snapshot on Windows ([#3341](https://github.com/reliant-labs/forge/pull/3341))

## [v1.23.0] - 2026-12-01

### Added

- **release:** carry a bundle's snapshot by layer reference ([#3329](https://github.com/reliant-labs/forge/pull/3329))

### Fixed

- **templates:** task test records coverage only when the race detector is off ([#3314](https://github.com/reliant-labs/forge/pull/3314))

## [v1.22.0] - 2026-12-01

### Added

- **releasehealth:** judge an endpoint's latency against its baseline when its before window is thin ([#3325](https://github.com/reliant-labs/forge/pull/3325))
- **deploy:** key-value stores may burst to a full vCPU ([#3328](https://github.com/reliant-labs/forge/pull/3328))
- **deploy:** render a CloudNativePG Pooler and lower pooled database refs ([#3241](https://github.com/reliant-labs/forge/pull/3241))

### Fixed

- **app:** say why an agent's daemon-bound session cannot delete an app, and where to run it instead ([#3326](https://github.com/reliant-labs/forge/pull/3326))
- **scaffold:** buf breaking accepts the NO_SIDE_EFFECTS option forge lint asks reads to declare ([#3315](https://github.com/reliant-labs/forge/pull/3315))
- **upgrade:** project upgrade --to <version> runs under that forge, so a staged upgrade works from a newer forge ([#3316](https://github.com/reliant-labs/forge/pull/3316))

## [v1.21.0] - 2026-12-01

### Added

- **generate:** emit a project's generated config and middleware packages under internal/ ([#3289](https://github.com/reliant-labs/forge/pull/3289))

### Changed

- **debug:** speak dlv's JSON-RPC directly instead of linking delve ([#3253](https://github.com/reliant-labs/forge/pull/3253))
- **e2e:** stub pnpm in TestE2EFrontendOnlyLifecycle so it never runs a real registry install ([#3319](https://github.com/reliant-labs/forge/pull/3319))
- perf(debug): speak dlv's JSON-RPC directly instead of linking delve (#3253) ([#3322](https://github.com/reliant-labs/forge/pull/3322))
- **codemod:** skip TestInternalPackages_ModesAreKept on windows ([#3324](https://github.com/reliant-labs/forge/pull/3324))
- **observability:** document the Kubernetes inventory events watch stall on quiet GKE clusters ([#3317](https://github.com/reliant-labs/forge/pull/3317))

### Fixed

- **lint:** typed-config guardrail skips \_test.go files ([#3312](https://github.com/reliant-labs/forge/pull/3312))
- **lint:** forgeconv-list-filter-optional reads message-level buf.validate rules ([#3267](https://github.com/reliant-labs/forge/pull/3267))
- **cli:** env build --plan runs snapshot composition's binding and seal checks, without a ledger ([#3321](https://github.com/reliant-labs/forge/pull/3321))
- **templates:** the CLI and library Taskfiles are prettier-clean, so tests-capture writes lines the pre-commit hook keeps ([#3313](https://github.com/reliant-labs/forge/pull/3313))

## [v1.20.0] - 2026-12-01

### Added

- **build:** forge env build prints each stage's timing, the release cut's included ([#3285](https://github.com/reliant-labs/forge/pull/3285))

### Changed

- **deploy:** key-value store skill, adopt mapping and benefits ([#3245](https://github.com/reliant-labs/forge/pull/3245))
- **kcl:** download the pinned libkcl on first use instead of embedding it in release builds ([#3256](https://github.com/reliant-labs/forge/pull/3256))
- **templates:** scaffolded Taskfile runs the signed forge release binary instead of compiling forge ([#3258](https://github.com/reliant-labs/forge/pull/3258))
- **kcl:** render and resolve KCL dependencies without kpm (-31 MB) ([#3259](https://github.com/reliant-labs/forge/pull/3259))

### Fixed

- **env:** forge env up e2e creates the local databases the env declares ([#3274](https://github.com/reliant-labs/forge/pull/3274))
- **generate:** journal the directories a root-out buf plugin's module= mappings write, so rollback and the change summary cover them ([#3288](https://github.com/reliant-labs/forge/pull/3288))
- **bundle:** a snapshot's placement graph orders only across placements and keeps non-consumer owners ([#3311](https://github.com/reliant-labs/forge/pull/3311))

## [v1.19.0] - 2026-12-01

### Added

- **email:** a hosted workload can send through its own SMTP server (EmailOnSMTP) ([#3308](https://github.com/reliant-labs/forge/pull/3308))

### Changed

- **release:** e2e a snapshot bootstrap cut of a Go consumer of the project image ([#3307](https://github.com/reliant-labs/forge/pull/3307))

### Fixed

- **hooks:** pre-push lets a ref through when the remote already has its commits; finds reliant forge ([#3248](https://github.com/reliant-labs/forge/pull/3248))

## [v1.18.1] - 2026-12-01

### Changed

- **cli:** remove flaky TestE2ERouteTrafficHealthCheckExpects401 (skips on a failed GitHub CRD download) ([#3305](https://github.com/reliant-labs/forge/pull/3305))

### Fixed

- **hostinfra:** host-run dev Zitadel says it listens on all interfaces and names the loopback-only path ([#3284](https://github.com/reliant-labs/forge/pull/3284))
- **release:** a snapshot composition binds Go consumers to the trimpath-built project image ([#3304](https://github.com/reliant-labs/forge/pull/3304))

## [v1.18.0] - 2026-12-01

### Added

- **controller:** SetupOptions.RawSources registers raw sources such as source.Channel ([#3278](https://github.com/reliant-labs/forge/pull/3278))

## [v1.17.0] - 2026-12-01

### Added

- **deploy:** allow sidecars on Reliant hosting ([#3194](https://github.com/reliant-labs/forge/pull/3194))
- **cli:** forge db query retries while a hosted database wakes ([#3297](https://github.com/reliant-labs/forge/pull/3297))

### Changed

- **cli:** remove flaky TestE2ERouteToOnHostWorkloadResolves (skips on a failed GitHub CRD download) ([#3299](https://github.com/reliant-labs/forge/pull/3299))
- move CI and testing detail out of the agent memory file into docs/ci.md ([#3264](https://github.com/reliant-labs/forge/pull/3264))

## [v1.16.0] - 2026-12-01

### Added

- **scaffold:** forge project new --envs picks the environments a service project is born with ([#3260](https://github.com/reliant-labs/forge/pull/3260))
- **storage:** soft Go cache pressure line at 35% of the volume that never crosses a live build; image_unused 48h for new policies ([#3244](https://github.com/reliant-labs/forge/pull/3244))
- **scaffold:** backend-only projects are born without browser sign-in; --disable sign_in ([#3251](https://github.com/reliant-labs/forge/pull/3251))
- **scaffold:** docker-compose.yml carries only the dev services the project uses ([#3257](https://github.com/reliant-labs/forge/pull/3257))
- **serverkit:** Edge.NoCORS and Server.NoCORS let a listener with no browser clients run in development without a CORS layer ([#3271](https://github.com/reliant-labs/forge/pull/3271))
- **hostslot:** hold bulk heavy waiters while the machine's CPU pressure (PSI) is high ([#3261](https://github.com/reliant-labs/forge/pull/3261))
- **observability:** default telemetry for forge.KeyValueStore ([#3243](https://github.com/reliant-labs/forge/pull/3243))

### Changed

- **skills:** publishing a forge project's Go SDK (gen/ module tag, pin, release) ([#3252](https://github.com/reliant-labs/forge/pull/3252))
- **cli:** pinned-forge hand-off downloads the signed release binary instead of compiling it ([#3262](https://github.com/reliant-labs/forge/pull/3262))
- **templates:** MinIO ACL integration test renders the compose file a bucket-declaring project gets ([#3277](https://github.com/reliant-labs/forge/pull/3277))
- **cli:** sign-in e2e tests grow browser sign-in on their backend-only project ([#3291](https://github.com/reliant-labs/forge/pull/3291))
- **deploytarget:** unreachable push probe fails in-process instead of dialing a closed port ([#3293](https://github.com/reliant-labs/forge/pull/3293))
- **cli:** drop TestHostedDeployRefusals/off-band's flaky refusal-message assertion (#3226) ([#3269](https://github.com/reliant-labs/forge/pull/3269))
- tier-2 testing names the tests for internal/cli, whose full lane outruns 45m on a shared host ([#3275](https://github.com/reliant-labs/forge/pull/3275))
- **forgepin:** moving skill calls to pkg/skills can unlink the forge CLI that forgepin.Resolve needs ([#3280](https://github.com/reliant-labs/forge/pull/3280))
- **skills:** proto-breaking describes the workflow and buf categories as they are ([#3282](https://github.com/reliant-labs/forge/pull/3282))

### Fixed

- **lint:** workload drift accepts a workload that runs a command of the project binary ([#3250](https://github.com/reliant-labs/forge/pull/3250))
- **lint:** key the MCP rollout rows to v1.15.0, the release that ships them ([#3263](https://github.com/reliant-labs/forge/pull/3263))
- **releasehealth:** a service with no AI calls or a thin tool no longer holds every release INCONCLUSIVE as low_traffic ([#3290](https://github.com/reliant-labs/forge/pull/3290))
- **lint:** golangci-lint drops its machine-wide lock inside an inherited heavy slot too ([#3265](https://github.com/reliant-labs/forge/pull/3265))
- **domain:** domain commands fall back to the env's recorded control plane when its KCL does not render ([#3279](https://github.com/reliant-labs/forge/pull/3279))
- **obs:** a refused obs read names the limit that refused it, with reason_code and retry_at in the failure document ([#3281](https://github.com/reliant-labs/forge/pull/3281))
- **generate:** a go.work link to a forge checkout never rewrites the committed forge_version, and its web-runtime bridge goes when the link goes ([#3286](https://github.com/reliant-labs/forge/pull/3286))
- **vuln:** a hosted finding's occurrences are each artifact's own paths ([#3287](https://github.com/reliant-labs/forge/pull/3287))
- **codegen:** import an rpc's message from its compiled go_package, not a path derived from its proto directory ([#3270](https://github.com/reliant-labs/forge/pull/3270))
- **generate:** refuse same-named services in different proto packages by name, before any emitter writes ([#3273](https://github.com/reliant-labs/forge/pull/3273))
- **lint:** migration-safety keeps a fresh table's emptiness proof across sequence DDL ([#3266](https://github.com/reliant-labs/forge/pull/3266))
- **cli:** forge fix narrow-deps writes the mock and leaves middleware_gen.go in place ([#3272](https://github.com/reliant-labs/forge/pull/3272))
- **activity:** Store.Write honours a caller-set Event.ID, so a retried write records the event once ([#3283](https://github.com/reliant-labs/forge/pull/3283))

## [v1.15.0] - 2026-12-01

### Added

- **obs:** AI findings in release health (ai_error_rate, ai_latency, ai_tool_errors), warn-only ([#3105](https://github.com/reliant-labs/forge/pull/3105))
- **env:** forge env restart <env> <workload> restarts one local dev process ([#2949](https://github.com/reliant-labs/forge/pull/2949))
- **vuln:** forge vuln sbom push re-sends a release's SBOMs, and a cut re-sends what an older control plane refused ([#2892](https://github.com/reliant-labs/forge/pull/2892))
- **scaffold:** // forge:unique a,b births a composite unique index ([#2957](https://github.com/reliant-labs/forge/pull/2957))
- **svcerr:** svcerr.Sentinel declares a named domain sentinel whose message reaches the client ([#2960](https://github.com/reliant-labs/forge/pull/2960))
- **upgrade:** bring owned scaffold fixes to existing projects with codemods ([#2982](https://github.com/reliant-labs/forge/pull/2982))
- **deploy:** ManagedKeyValueStore tier type and keyValueStoreRef ([#2987](https://github.com/reliant-labs/forge/pull/2987))
- **generate:** --scope refreshes one package's contract_gen.go, mock_gen.go and middleware_gen.go ([#2948](https://github.com/reliant-labs/forge/pull/2948))
- **deploy:** render a ManagedKeyValueStore as a Valkey StatefulSet ([#3176](https://github.com/reliant-labs/forge/pull/3176))
- **deploy:** run kind=cron on Reliant hosting ([#3173](https://github.com/reliant-labs/forge/pull/3173))
- **mcp:** declare MCP tools on rpcs and project their JSON Schemas ([#3098](https://github.com/reliant-labs/forge/pull/3098))
- **kcl:** forge.KeyValueStore, KeyValueStoreRef and key_value_store_env ([#3178](https://github.com/reliant-labs/forge/pull/3178))
- **identity:** IdentityEmail.sender names the forge.Email an identity's mail is sent as ([#3175](https://github.com/reliant-labs/forge/pull/3175))
- **obs:** GenAI lens reads — forge obs trace --transcript and obsquery.ListAISessions ([#3184](https://github.com/reliant-labs/forge/pull/3184))
- **observe/genai:** the score contract — gen_ai.evaluation.result, forge.ai.score.\*, RecordScore and the ai_feedback product event ([#3181](https://github.com/reliant-labs/forge/pull/3181))
- **auth:** guide OAuth setup from hosted identity status ([#3182](https://github.com/reliant-labs/forge/pull/3182))
- **deploy:** ManagedDatabase backup retention, storage autogrow, pooler and synchronous fields ([#3197](https://github.com/reliant-labs/forge/pull/3197))
- **obs:** cron run-failed and missed-schedule default alerts ([#3180](https://github.com/reliant-labs/forge/pull/3180))
- **vuln:** vuln_gate and provenance_sbom enforce by default, and a release cut fetches the vulnerability database ([#2895](https://github.com/reliant-labs/forge/pull/2895))
- **mcp:** serve opted-in rpcs as MCP tools on the API listener's /mcp ([#3102](https://github.com/reliant-labs/forge/pull/3102))
- **email:** hosted forge.Email lowering (ManagedEmail, emailRef, manages-email gate) ([#3174](https://github.com/reliant-labs/forge/pull/3174))
- **mcp:** warn-first MCP lint rules and forge mcp app ([#3100](https://github.com/reliant-labs/forge/pull/3100))
- **releasehealth:** declare per-service finding skips in release_health.services ([#3214](https://github.com/reliant-labs/forge/pull/3214))
- **observe:** Python and TypeScript GenAI span helpers held to the Go contract by shared golden vectors ([#3187](https://github.com/reliant-labs/forge/pull/3187))
- **generate:** --skip-compile-check skips only the compile check, for a gate that compiles the same tree itself ([#3231](https://github.com/reliant-labs/forge/pull/3231))
- **cli:** forge db backups lists a managed database's backups and restore window ([#3195](https://github.com/reliant-labs/forge/pull/3195))
- **accesstoken:** connections:manage scope for Engine end-user sessions ([#3235](https://github.com/reliant-labs/forge/pull/3235))
- **deploy:** backup.retentionDays sets the ObjectStore retention ([#3236](https://github.com/reliant-labs/forge/pull/3236))
- **deploy:** synchronous replication renders postgresql.synchronous ([#3238](https://github.com/reliant-labs/forge/pull/3238))
- **cli:** deploy managed key-value stores hosted and on clusters ([#3242](https://github.com/reliant-labs/forge/pull/3242))

### Changed

- **generator:** skip fsync under t.TempDir in generator, codegen and scaffold tests ([#3143](https://github.com/reliant-labs/forge/pull/3143))
- **cli:** delete the flaky TestE2EK3dCreateRidesOutAServerCrashDuringBoot (main red) ([#3150](https://github.com/reliant-labs/forge/pull/3150))
- **cli:** gate slow -short tests in internal/cli ([#3151](https://github.com/reliant-labs/forge/pull/3151))
- **buildtarget:** drop TestNewRunnerExecutesShellBuilds's Duration > 0 assertion (main red) ([#3160](https://github.com/reliant-labs/forge/pull/3160))
- split internal/cli's full lane 4 ways and delete two flaky tests (main red) ([#3167](https://github.com/reliant-labs/forge/pull/3167))
- run internal/cli's KCL render tests in the merge tier when the KCL schema changes ([#3155](https://github.com/reliant-labs/forge/pull/3155))
- **hostinfra:** drop the fork/exec-racy child exe assertion in TestReadProcFactsSelfAndChild ([#3169](https://github.com/reliant-labs/forge/pull/3169))
- **testflakes:** a TestMain edit runs its package whole in one flake-gate invocation, not one relink per 8 KiB of names ([#3163](https://github.com/reliant-labs/forge/pull/3163))
- fix(cli): the merge driver never records a scratch, local or +dirty forge build's path in the shared git config (#3153) ([#3170](https://github.com/reliant-labs/forge/pull/3170))
- fix(cli): the merge driver never records a scratch, local or +dirty forge build's path in the shared git config (#3153) ([#3171](https://github.com/reliant-labs/forge/pull/3171))
- perf(build): build hosted static sites beside the image stages, record them at the cut (#3136) ([#3162](https://github.com/reliant-labs/forge/pull/3162))
- **cli:** resolve Windows short paths in merge driver expectation ([#3179](https://github.com/reliant-labs/forge/pull/3179))
- Revert "fix(codegen): scaffold the constant MCP registry anchor once (#3185)" ([#3190](https://github.com/reliant-labs/forge/pull/3190))
- Revert "feat(mcp): declare MCP tools on rpcs and project their JSON Schemas (#3098)" ([#3192](https://github.com/reliant-labs/forge/pull/3192))
- scaffold the constant MCP registry anchor once ([#3196](https://github.com/reliant-labs/forge/pull/3196))
- Revert "revert: scaffold the constant MCP registry anchor once (#3196)" ([#3199](https://github.com/reliant-labs/forge/pull/3199))
- remove empty MCP merge overlay artifact ([#3200](https://github.com/reliant-labs/forge/pull/3200))
- feat(mcp): declare MCP tools on rpcs and project their JSON Schemas (#3098) ([#3193](https://github.com/reliant-labs/forge/pull/3193))
- **observability:** migration guide from Langfuse, Helicone, OpenLLMetry and OpenInference ([#3188](https://github.com/reliant-labs/forge/pull/3188))
- **proposals:** scale-to-zero is in; KEDA for queue workers ([#3202](https://github.com/reliant-labs/forge/pull/3202))
- **ci:** task ci reuses the Go test cache in a fixed-path gate checkout and runs in two waves under 8 CPUs ([#3198](https://github.com/reliant-labs/forge/pull/3198))
- **deploy:** isolate release reuse from evidence enforcement ([#3209](https://github.com/reliant-labs/forge/pull/3209))
- **env:** project an env's shape from one evaluation of its declaration ([#3211](https://github.com/reliant-labs/forge/pull/3211))
- **build:** run independent build stages concurrently (ShellBuilds beside go, DockerBuilds 3 at a time) ([#3203](https://github.com/reliant-labs/forge/pull/3203))
- describe the current PR check, direct merge and release flow ([#3201](https://github.com/reliant-labs/forge/pull/3201))
- Revert "feat(mcp): warn-first MCP lint rules and forge mcp app (#3100)" ([#3215](https://github.com/reliant-labs/forge/pull/3215))
- Revert "feat(mcp): serve opted-in rpcs as MCP tools on the API listener's /mcp (#3102)" ([#3217](https://github.com/reliant-labs/forge/pull/3217))
- Revert "fix(mcp): emit the tool registry for zero-service projects (#3219)" ([#3221](https://github.com/reliant-labs/forge/pull/3221))
- **bundle:** read each image once, concurrently, when sealing an evidence snapshot ([#3204](https://github.com/reliant-labs/forge/pull/3204))
- feat(mcp): warn-first MCP lint rules and forge mcp app (#3100) ([#3216](https://github.com/reliant-labs/forge/pull/3216))
- **vuln:** scan a release's SBOMs concurrently ([#3206](https://github.com/reliant-labs/forge/pull/3206))
- fix(mcp): emit the tool registry for zero-service projects (#3219) ([#3222](https://github.com/reliant-labs/forge/pull/3222))
- feat(mcp): serve opted-in rpcs as MCP tools on the API listener's /mcp (#3102) ([#3218](https://github.com/reliant-labs/forge/pull/3218))
- **tierguard:** render the fixtures at once where memory allows, and drop two redundant generate runs per render ([#3224](https://github.com/reliant-labs/forge/pull/3224))
- **deploy:** isolate recorded bundle digests between hosted fixtures ([#3227](https://github.com/reliant-labs/forge/pull/3227))
- fix(deploy): record an env's declaration from the promoted release, not the release cut (#3225) ([#3228](https://github.com/reliant-labs/forge/pull/3228))
- feat(cli): forge db backups lists a managed database's backups and restore window (#3195) ([#3233](https://github.com/reliant-labs/forge/pull/3233))
- fix(deploy): record an env's declaration from the promoted release, not the release cut (#3225) ([#3229](https://github.com/reliant-labs/forge/pull/3229))
- **generate:** type-check test variants in process and compile with -pgo=off, so validate stops filling the build cache ([#3232](https://github.com/reliant-labs/forge/pull/3232))
- **identity:** hosted IdentityEmail.sender fixtures ([#3237](https://github.com/reliant-labs/forge/pull/3237))
- **auth:** clarify that Compose Zitadel is not managed identity ([#3247](https://github.com/reliant-labs/forge/pull/3247))

### Fixed

- **cli:** pass renderOptions in up_cov_test's persistResolvedEnv calls (main red) ([#3147](https://github.com/reliant-labs/forge/pull/3147))
- **lint:** key the --seo rollout rows to v1.14.0, the release that ships the lane ([#3148](https://github.com/reliant-labs/forge/pull/3148))
- **cli:** a local forge build handed off to the pinned forge says so on every run, naming the forge that ran and a modified working tree ([#3154](https://github.com/reliant-labs/forge/pull/3154))
- **lint:** catch a new lint rule keyed to a release already cut at PR time, without tags ([#3156](https://github.com/reliant-labs/forge/pull/3156))
- **cli:** the merge driver never records a scratch, local or +dirty forge build's path in the shared git config ([#3153](https://github.com/reliant-labs/forge/pull/3153))
- **cli:** db reset, db seed and dev urls resolve this checkout's dev port block ([#3152](https://github.com/reliant-labs/forge/pull/3152))
- **lint:** warn when adding a primary key builds an index under lock ([#2979](https://github.com/reliant-labs/forge/pull/2979))
- **testflakes:** the flake gate no longer skips a //go:build !e2e test file as e2e-tagged ([#3164](https://github.com/reliant-labs/forge/pull/3164))
- **env:** disk reserve check reads the filesystems env up writes, and doesn't fail on an unreadable one ([#3158](https://github.com/reliant-labs/forge/pull/3158))
- **schema:** refresh key-value store default description ([#3177](https://github.com/reliant-labs/forge/pull/3177))
- **generate:** rollback reports distinguish pre-existing compile errors from artifacts ([#2983](https://github.com/reliant-labs/forge/pull/2983))
- **codegen:** scaffold the constant MCP registry anchor once ([#3185](https://github.com/reliant-labs/forge/pull/3185))
- **release:** the cut refuses a lint rollout row whose release does not carry its rule ([#3183](https://github.com/reliant-labs/forge/pull/3183))
- **deploy:** a managed database's placement renders under spec.affinity; Context zone spread and storage class ([#3189](https://github.com/reliant-labs/forge/pull/3189))
- **codegen:** guard the descriptor-builder registry against concurrent use ([#3161](https://github.com/reliant-labs/forge/pull/3161))
- **docs:** format kcl/README.md's KeyValueStore table row with the pinned prettier (main-red cp#4263) ([#3208](https://github.com/reliant-labs/forge/pull/3208))
- **ci:** the scaffolded vulnerability-database cache's restore-keys line passes gitleaks (main-red cp#4263) ([#3212](https://github.com/reliant-labs/forge/pull/3212))
- **deploy:** a hosted readiness wait says what it waits on, and prints the domain block only when it changes ([#3207](https://github.com/reliant-labs/forge/pull/3207))
- **bundle:** seal a git-sourced frontend at the commit its release recorded ([#3210](https://github.com/reliant-labs/forge/pull/3210))
- **obs:** resolve short issue ids in every obs issue subcommand ([#3157](https://github.com/reliant-labs/forge/pull/3157))
- **ci:** quote release cache prefix for secret scanning ([#3213](https://github.com/reliant-labs/forge/pull/3213))
- **mcp:** emit the tool registry for zero-service projects ([#3219](https://github.com/reliant-labs/forge/pull/3219))
- **mcp:** commit the zero-service tool registry scaffold ([#3220](https://github.com/reliant-labs/forge/pull/3220))
- **obs:** obs check --early-pass does not wait for a service the window can never judge ([#3205](https://github.com/reliant-labs/forge/pull/3205))
- **cache:** seed --vet skips a module with no packages instead of failing the seed ([#3223](https://github.com/reliant-labs/forge/pull/3223))
- **deploy:** record an env's declaration from the promoted release, not the release cut ([#3225](https://github.com/reliant-labs/forge/pull/3225))
- **cli:** db reset, db seed and dev urls refuse in a linked worktree whose stack never started ([#3186](https://github.com/reliant-labs/forge/pull/3186))
- **storage:** the Go cache trim keeps up — a running go run no longer holds the cache back, and disk pressure reaches inside the floor ([#3230](https://github.com/reliant-labs/forge/pull/3230))
- **api:** openapi specs and REST wiring checks for protos outside proto/services ([#3239](https://github.com/reliant-labs/forge/pull/3239))
- **lint:** proto-format uses forge's pinned buf, not whatever buf is on PATH ([#3246](https://github.com/reliant-labs/forge/pull/3246))
- **dev:** a failed air rebuild leaves the running server alone instead of restarting the stale binary ([#2967](https://github.com/reliant-labs/forge/pull/2967))
- **airbuild:** clear deadcodeguard phantom fields; skip route e2e on failed Gateway API download ([#3254](https://github.com/reliant-labs/forge/pull/3254))
- **lint:** typed-config guardrail skips examples/, testdata/ and tools/ ([#3249](https://github.com/reliant-labs/forge/pull/3249))

## [v1.14.0] - 2026-11-29

### Added

- **kcl:** release_urls opt-out for hosted static frontends ([#3009](https://github.com/reliant-labs/forge/pull/3009))
- **observability:** opt-in Kubernetes inventory and events on the cluster collector ([#2998](https://github.com/reliant-labs/forge/pull/2998))
- **mcp:** opt-in core toolset (forge mcp --tools core) and shorter tool descriptions ([#3046](https://github.com/reliant-labs/forge/pull/3046))
- **release:** seo_regressed and a11y_regressed release-health findings ([#2992](https://github.com/reliant-labs/forge/pull/2992))
- **site:** SEO and accessibility defaults for new sites ([#3015](https://github.com/reliant-labs/forge/pull/3015))
- **site:** Vite site starter writes robots.txt and sitemap.xml ([#3034](https://github.com/reliant-labs/forge/pull/3034))
- **mcp:** core toolset is the default; --tools all keeps the full list ([#3061](https://github.com/reliant-labs/forge/pull/3061))
- **storage:** one Go build cache policy in pkg/gocache, every declared cache trimmed, 24h age rule ([#3060](https://github.com/reliant-labs/forge/pull/3060))
- **forgepin:** name and resolve a project's pinned forge without linking the forge CLI ([#3020](https://github.com/reliant-labs/forge/pull/3020))
- **dev:** host-process MinIO so dev buckets work without docker ([#3029](https://github.com/reliant-labs/forge/pull/3029))
- **cache:** share one Go build cache per machine with a trusted tier main seeds ([#3076](https://github.com/reliant-labs/forge/pull/3076))
- **selfupdate:** DetectOptions.Container and Config.Container replace the container probe ([#3094](https://github.com/reliant-labs/forge/pull/3094))
- **skills:** gtm skill family (positioning, strategies, campaigns, outreach, events, content, measure, automate) ([#3074](https://github.com/reliant-labs/forge/pull/3074))
- **kcl:** Frontend.markdown_negotiation and the edge-log opt-out (ObservabilitySignals.edge) ([#3099](https://github.com/reliant-labs/forge/pull/3099))
- **skills:** list and render forge's skills without linking the forge CLI ([#3045](https://github.com/reliant-labs/forge/pull/3045))
- **observe:** normalise OpenInference, OpenLLMetry and older gen_ai span names onto the GenAI conventions ([#3097](https://github.com/reliant-labs/forge/pull/3097))
- **dev:** link dev-loop Go builds without DWARF ([#3019](https://github.com/reliant-labs/forge/pull/3019))
- **obs:** a vendored LiteLLM price table and an AI cost dashboard that estimates unreported cost ([#3104](https://github.com/reliant-labs/forge/pull/3104))
- **dbgrants:** forge_ro may read a view whose every column it can already read ([#3095](https://github.com/reliant-labs/forge/pull/3095))
- **lint:** crud-table-unowned reports each table's reasoned opt-out, and its fix names the opt-out and the lint.rules dial ([#3059](https://github.com/reliant-labs/forge/pull/3059))
- **cli:** forge site audit ([#3003](https://github.com/reliant-labs/forge/pull/3003))
- **hostslot:** slot holders run on a bounded CPU share ([#3023](https://github.com/reliant-labs/forge/pull/3023))
- **project:** preview scaffolding for every project kind ([#2971](https://github.com/reliant-labs/forge/pull/2971))
- **lint:** warn-first --seo lane ([#3005](https://github.com/reliant-labs/forge/pull/3005))
- **agentua:** an embedded AI-agent and crawler list with IP-range verification ([#3089](https://github.com/reliant-labs/forge/pull/3089))
- **scaffold:** new frontends lint imports with eslint-plugin-import-x, and forge generate adds its packages ([#3062](https://github.com/reliant-labs/forge/pull/3062))
- **tools:** forge tools install kcl, and task ci installs its pinned golangci-lint ([#3127](https://github.com/reliant-labs/forge/pull/3127))
- **app:** forge app delete emails a one-time code and takes it, so an admin's own login can delete an app ([#3128](https://github.com/reliant-labs/forge/pull/3128))
- **storage:** enforce build_cache_gib by size under a 2h floor; auto-gc --pressure prunes toward half ([#3017](https://github.com/reliant-labs/forge/pull/3017))
- **taskfile:** task test:short reports tests skipped by testkit.Slow ([#2922](https://github.com/reliant-labs/forge/pull/2922))
- **lint:** skip the frontend eslint lane when its inputs are unchanged since its last pass (--no-cache forces it) ([#3049](https://github.com/reliant-labs/forge/pull/3049))
- **obs:** forge obs traffic and the Traffic and Bots & agents dashboard groups ([#3103](https://github.com/reliant-labs/forge/pull/3103))
- **ml:** scrape adopted components through Observability.telemetry; deprecate Adopt/Install scrape fields ([#3030](https://github.com/reliant-labs/forge/pull/3030))

### Changed

- **proposals:** ML MVP — managed KServe, Kueue and KubeRay; model releases; training runs ([#2997](https://github.com/reliant-labs/forge/pull/2997))
- **ledgerfile,hostinfra,obsbackend:** pin the ledger, the supervisor against a stand-in binary, and the obs backends ([#2996](https://github.com/reliant-labs/forge/pull/2996))
- **sqllex,protofmt,schemagen,forgereach,devtelemetry,migrationgit,database:** pin lexer, formatter, schema, reach, git and introspection behaviour ([#2995](https://github.com/reliant-labs/forge/pull/2995))
- **cli:** cover obs tokens/receivers/workloads, secret stores, kubeconfig mint, storage schedule, domain/login, hosted MCP, test upload ([#2986](https://github.com/reliant-labs/forge/pull/2986))
- **proto:** show how to use a product-scoped wire package ([#2965](https://github.com/reliant-labs/forge/pull/2965))
- **cli/subpkgs:** pin debug, scaffold, cmdutil, fix, component and lint command behaviour ([#2940](https://github.com/reliant-labs/forge/pull/2940))
- **skills:** deploy/autoscale and deploy/ml-stack; correct the Changes and status-page skills ([#3041](https://github.com/reliant-labs/forge/pull/3041))
- **proposals:** settle ml-mvp decisions 45-57; piecemeal opt-in; multi-cluster on hold ([#3013](https://github.com/reliant-labs/forge/pull/3013))
- **skills:** deploy/ml-stack documents the scrape fields released in v1.13.0 ([#3042](https://github.com/reliant-labs/forge/pull/3042))
- **proposals:** ml-workloads decision 12 is no GPU spend ([#3000](https://github.com/reliant-labs/forge/pull/3000))
- **scaffold:** slim the agent guide to its rules and teach scoped lint while iterating ([#3048](https://github.com/reliant-labs/forge/pull/3048))
- **templates:** TestServiceTaskfileRunsUnderTask's fake pinned forge answers `test begin` ([#3063](https://github.com/reliant-labs/forge/pull/3063))
- **blobstore:** pin that a PutObject body ending in a wrapped io.EOF is refused ([#3064](https://github.com/reliant-labs/forge/pull/3064))
- **deploy:** account for first-deploy SEO explanation in output budget ([#3065](https://github.com/reliant-labs/forge/pull/3065))
- **pgtest:** drop TestReadProcFactsSelfAndChild's flaky child-exe assertion ([#3073](https://github.com/reliant-labs/forge/pull/3073))
- delete flaky TestCovC_RunK3dClusterLifecycle cancellation case and TestATimeoutIsAFindingAndEndsTheRun (flake:removed) ([#3087](https://github.com/reliant-labs/forge/pull/3087))
- **ci:** skip go test's built-in vet where the same push already runs go vet ([#3018](https://github.com/reliant-labs/forge/pull/3018))
- **proposals:** simplify the ML design — reuse Install, Manifests, Telemetry and OTel names ([#3026](https://github.com/reliant-labs/forge/pull/3026))
- **storage:** the go_caches tests from #3060 run on Windows ([#3079](https://github.com/reliant-labs/forge/pull/3079))
- **hostinfra:** remove flaky TestStartPostgres_IgnoresAnUnusableLocaleEnvironment ([#3081](https://github.com/reliant-labs/forge/pull/3081))
- **cli:** the edited-table ownership e2e opts crud-table-unowned into error ([#3084](https://github.com/reliant-labs/forge/pull/3084))
- **skills:** gtm review fixes — opt-out deadline, UK PECR, consistent digest filenames, tool-agnostic test ([#3106](https://github.com/reliant-labs/forge/pull/3106))
- **generate:** use strict mode for whole-tree validation proofs ([#3116](https://github.com/reliant-labs/forge/pull/3116))
- run the Windows changed-packages job on main, not in the merge queue ([#3117](https://github.com/reliant-labs/forge/pull/3117))
- **cli:** pin env shape/diff/preview/verify, app detection and release verify behaviour ([#3002](https://github.com/reliant-labs/forge/pull/3002))
- **cli:** remove flaky TestProcRegistry_LedgerExistsAsSoonAsAChildStarts ([#3070](https://github.com/reliant-labs/forge/pull/3070))
- **pgtest:** the maintenance pool opens up to 8 connections, doubling clone throughput ([#3120](https://github.com/reliant-labs/forge/pull/3120))
- **deps:** bump the go-otel group across 1 directory with 3 updates ([#3109](https://github.com/reliant-labs/forge/pull/3109))
- **deps:** bump go.temporal.io/sdk ([#3110](https://github.com/reliant-labs/forge/pull/3110))
- **ci:** run task ci's steps on a share of the machine, not all of it ([#3121](https://github.com/reliant-labs/forge/pull/3121))
- **deps:** bump KCL to v0.13.3 (kcl-go, kpm, lib, CLI) in lockstep ([#3122](https://github.com/reliant-labs/forge/pull/3122))
- **dependabot:** stop opening kcl-lang.io bumps that cannot pass alone ([#3123](https://github.com/reliant-labs/forge/pull/3123))
- **deps:** bump the go-patch group across 1 directory with 10 updates ([#3124](https://github.com/reliant-labs/forge/pull/3124))
- **deps:** bump alpine from 3.22 to 3.24 in the docker group ([#3125](https://github.com/reliant-labs/forge/pull/3125))
- ci: run the Windows changed-packages job on main, not in the merge queue (#3117) ([#3118](https://github.com/reliant-labs/forge/pull/3118))
- **cmd,schema,internal:** pin behaviour of the last 13 packages below 80% coverage ([#2999](https://github.com/reliant-labs/forge/pull/2999))
- ci: run the Windows changed-packages job on main, not in the merge queue (#3117) ([#3119](https://github.com/reliant-labs/forge/pull/3119))
- **internal:** lift 28 packages over the coverage bar ([#3004](https://github.com/reliant-labs/forge/pull/3004))
- **e2e:** the auth-none fixture's CountPosts read declares NO_SIDE_EFFECTS ([#3132](https://github.com/reliant-labs/forge/pull/3132))
- **build:** build hosted static sites beside the image stages, record them at the cut ([#3136](https://github.com/reliant-labs/forge/pull/3136))
- **lint:** run golangci-lint's build-tag passes at once on a split CPU share, and name a slow run's slow lanes ([#3134](https://github.com/reliant-labs/forge/pull/3134))
- perf(build): build hosted static sites beside the image stages, record them at the cut (#3136) ([#3138](https://github.com/reliant-labs/forge/pull/3138))
- perf(build): build hosted static sites beside the image stages, record them at the cut (#3136) ([#3139](https://github.com/reliant-labs/forge/pull/3139))

### Fixed

- **testdocker:** a gate without docker skips its container tests instead of failing ([#3038](https://github.com/reliant-labs/forge/pull/3038))
- **testdocker:** a gate skip that cannot be counted fails instead of skipping ([#3039](https://github.com/reliant-labs/forge/pull/3039))
- **e2e:** install Task in the e2e suite job, and expect the upload-skipped warning beside its note ([#3043](https://github.com/reliant-labs/forge/pull/3043))
- **ci:** apply affected path rules to nested module tests ([#3044](https://github.com/reliant-labs/forge/pull/3044))
- **vulnscan:** skip the uncheckable-lock test on Windows, which has no POSIX directory permissions ([#3027](https://github.com/reliant-labs/forge/pull/3027))
- **test:** the flake gate splits a large selection across go test invocations instead of running every test ([#3052](https://github.com/reliant-labs/forge/pull/3052))
- **lint:** a fresh scaffold passes forge lint — forge's unwired rpc stub holds forgeconv-activity-declared at a pending warning ([#3047](https://github.com/reliant-labs/forge/pull/3047))
- **lint:** a fresh scaffold's entities warn "pending: choose an owner" instead of failing crud-table-unowned ([#3051](https://github.com/reliant-labs/forge/pull/3051))
- **scaffold:** the Dockerfile's cover stage runs on alpine:3.24, not end-of-life 3.21 ([#3075](https://github.com/reliant-labs/forge/pull/3075))
- **ci:** task ci installs its pinned kcl and pre-commit ([#3088](https://github.com/reliant-labs/forge/pull/3088))
- **deploy:** an HTTP probe that declares only its own readinessPath is liveness-probed on it, not /healthz ([#3067](https://github.com/reliant-labs/forge/pull/3067))
- **hostslot:** size the slot pool from the machine, not a caller's per-command cgroup cap ([#3096](https://github.com/reliant-labs/forge/pull/3096))
- **obs:** obs issue <short id> resolves a bug report's id, not only an error's ([#3077](https://github.com/reliant-labs/forge/pull/3077))
- **generate:** --keep-on-build-failure no longer rolls back when the root go mod tidy cannot resolve an import ([#3083](https://github.com/reliant-labs/forge/pull/3083))
- **lint:** locate db-grants columns in their own table ([#2977](https://github.com/reliant-labs/forge/pull/2977))
- **obs:** read a long trace whole instead of failing on a cut-off GetTrace answer ([#3091](https://github.com/reliant-labs/forge/pull/3091))
- **lint:** hide successful descriptor refreshes under --quiet ([#2978](https://github.com/reliant-labs/forge/pull/2978))
- **generate:** a dependency forge adds to package.json lands in sorted order, not at the top ([#3078](https://github.com/reliant-labs/forge/pull/3078))
- **deploy:** an anonymous deploy says when the control plane refused its SBOMs ([#3090](https://github.com/reliant-labs/forge/pull/3090))
- **ci:** refresh schema projections and isolate main-lane fixtures ([#3107](https://github.com/reliant-labs/forge/pull/3107))
- **lint:** flatten ownership literal scanner control flow ([#3113](https://github.com/reliant-labs/forge/pull/3113))
- **generate:** another package's pre-existing compile error no longer rolls back the run ([#2928](https://github.com/reliant-labs/forge/pull/2928))
- **merge-driver:** remove forge's stale per-worktree driver from every worktree, not just the current one ([#3082](https://github.com/reliant-labs/forge/pull/3082))
- **migrationlint:** blocking-index-build no longer fires on a scaffolded entity's own index after its foreign key ([#3071](https://github.com/reliant-labs/forge/pull/3071))
- **forgecompat:** FORGE_ALLOW_VERSION_SKEW=0 (or false/no/off) no longer enables version skew ([#3068](https://github.com/reliant-labs/forge/pull/3068))
- **deploytarget:** env down removes the compose project's empty networks, which leaked until docker's address pools ran out ([#3031](https://github.com/reliant-labs/forge/pull/3031))
- **ci:** ci-cpu-share.sh prints a number when nproc, meminfo or the slot status is empty ([#3126](https://github.com/reliant-labs/forge/pull/3126))
- **lint:** forge-tracing-raw-http-client skips programs no traced process runs and a library's default for a caller-supplied client ([#2925](https://github.com/reliant-labs/forge/pull/2925))
- **seedplan:** satisfy excluded-literal CHECKs and literal bounds inside multi-column CHECKs ([#3101](https://github.com/reliant-labs/forge/pull/3101))
- **seedplan:** gofmt json_exhausted_test.go (main red, fmtguard) ([#3129](https://github.com/reliant-labs/forge/pull/3129))
- **seedplan:** format exhausted JSON regression test ([#3130](https://github.com/reliant-labs/forge/pull/3130))
- **observe:** a contract component's decorator logs to its own Deps.Logger, not slog.Default ([#2927](https://github.com/reliant-labs/forge/pull/2927))
- **deploy:** an sbom_missing refusal says the control plane refused the cut's SBOMs instead of asking for a re-cut ([#3131](https://github.com/reliant-labs/forge/pull/3131))
- **generate:** a merged sectioned mock_gen.go no longer trips the stomp guard, which prints the hashes it compared and names a mock's contract seam ([#3133](https://github.com/reliant-labs/forge/pull/3133))
- **ci:** repair Windows capture paths and traffic integration fixture ([#3137](https://github.com/reliant-labs/forge/pull/3137))
- **audit:** unscoped_auth treats forge's own scaffold stub (svcerr.ScaffoldStub) as unimplemented ([#3140](https://github.com/reliant-labs/forge/pull/3140))
- **auth:** bind local identity imports to the worktree issuer ([#3141](https://github.com/reliant-labs/forge/pull/3141))

## [v1.13.0] - 2026-11-27

### Added

- **seed:** let tables opt out of synthesized dev data with forge:no-seed ([#2962](https://github.com/reliant-labs/forge/pull/2962))
- **vuln:** scope a vulnerability exemption to packages, artifacts or paths ([#2916](https://github.com/reliant-labs/forge/pull/2916))
- **testkit:** show server-side RPC causes when handler tests fail ([#2973](https://github.com/reliant-labs/forge/pull/2973))
- **apikey:** let projects choose their API key prefix ([#2981](https://github.com/reliant-labs/forge/pull/2981))
- **lint:** each lane's result prints as the lane finishes, and --quiet names the advisories it hid ([#2943](https://github.com/reliant-labs/forge/pull/2943))
- **ml:** forge.MLStack, Adopt and Install declare a cluster's ML stack ([#2887](https://github.com/reliant-labs/forge/pull/2887))
- **vuln:** forge vuln gate judges local build output offline, against a read-only database ([#3001](https://github.com/reliant-labs/forge/pull/3001))
- **ci:** task gate runs the full Linux suite, and .reliant/pipeline.yaml for the merge queue ([#3012](https://github.com/reliant-labs/forge/pull/3012))
- **accesstoken:** sbom:write scope for CI SBOM uploads ([#2991](https://github.com/reliant-labs/forge/pull/2991))
- **blobstore:** server-side Open and PutObject, inline presigned GET for safe media types ([#3025](https://github.com/reliant-labs/forge/pull/3025))

### Changed

- **skills:** remove rejected contract settings from migration recipes ([#2975](https://github.com/reliant-labs/forge/pull/2975))
- **proposals:** record the owner's 2026-11-26 decisions across open proposals ([#2989](https://github.com/reliant-labs/forge/pull/2989))
- **seedplan,obsquery,migratekit,dbanalyze,querycapture,testreport:** pin behaviour to reach the 90% data-package bar ([#2951](https://github.com/reliant-labs/forge/pull/2951))
- **coverage-floor:** raise the floor to 82.23 (main measured 82.33%) ([#2990](https://github.com/reliant-labs/forge/pull/2990))
- **cli:** pin the cluster, deploy-guard, smoke and env-up decision logic ([#2993](https://github.com/reliant-labs/forge/pull/2993))
- run the merge tier on the cicd self-hosted runners for merge groups only ([#3006](https://github.com/reliant-labs/forge/pull/3006))
- self-hosted runners skip the Go cache restores and use the machine's shared caches ([#3011](https://github.com/reliant-labs/forge/pull/3011))
- **test:** drop -count=1 from cache-sound test lanes; keep it only where child processes read files the cache cannot see (owner 2026-11-26: never re-run cached tests) ([#3010](https://github.com/reliant-labs/forge/pull/3010))
- **apigate:** document Break.String ([#3014](https://github.com/reliant-labs/forge/pull/3014))
- **ml:** a stack of one component renders only that component ([#3016](https://github.com/reliant-labs/forge/pull/3016))
- **pipeline:** opt in to unisolated runc gates until sysbox gate machines exist ([#3028](https://github.com/reliant-labs/forge/pull/3028))
- test-upload uses GitHub OIDC ([#3033](https://github.com/reliant-labs/forge/pull/3033))

### Fixed

- **storage:** a host build is refused only below 10 GiB, and FORGE_STORAGE_RESERVE_GIB overrides the reserve for one run ([#2905](https://github.com/reliant-labs/forge/pull/2905))
- **scaffold:** preserve the birth record when rescaffold cannot restore a file ([#2963](https://github.com/reliant-labs/forge/pull/2963))
- **dev:** air no longer rebuilds the server for directories its binary never imports ([#2945](https://github.com/reliant-labs/forge/pull/2945))
- **ci:** affected mode never selects less than a test that names a file, a module or a plan says ([#2873](https://github.com/reliant-labs/forge/pull/2873))
- **test:** say in the CI run summary when test results were not uploaded, and upload forge's merge-queue runs ([#3007](https://github.com/reliant-labs/forge/pull/3007))
- **lint:** internal/pathshadow declares its contract opt-out, and registerSharedTempDir's integration-build gap is explained, not flagged ([#3024](https://github.com/reliant-labs/forge/pull/3024))
- **scaffold:** let custom subcommands test independently of the server graph ([#2980](https://github.com/reliant-labs/forge/pull/2980))
- **ci:** select affected readers of owned Go source ([#3021](https://github.com/reliant-labs/forge/pull/3021))
- **templates:** make frontend tsconfigs TypeScript 7-ready ([#3022](https://github.com/reliant-labs/forge/pull/3022))
- **blobstore:** bound PutObject's buffer, hold S3 ranges to 206, test pinning and tamper ([#3035](https://github.com/reliant-labs/forge/pull/3035))
- **scaffold:** reconcile command bridges and host execution configuration ([#3036](https://github.com/reliant-labs/forge/pull/3036))
- **blobstore:** refuse a PutObject body that fails with io.ErrUnexpectedEOF ([#3037](https://github.com/reliant-labs/forge/pull/3037))

## [v1.12.0] - 2026-11-26

### Added

- **web-runtime:** TransportScope — a subtree's own transport and query cache ([#2735](https://github.com/reliant-labs/forge/pull/2735))
- **graph:** //forge:optional-component for components some deployments do not have ([#2711](https://github.com/reliant-labs/forge/pull/2711))
- **plugins:** reliant-forge plugin for Claude Code, Codex and Cursor, kept current by the release ([#2679](https://github.com/reliant-labs/forge/pull/2679))
- **upgrade:** forge fix trimpath-default declares -trimpath in an older project's GoBuild flags, .air.toml and Taskfile ([#2685](https://github.com/reliant-labs/forge/pull/2685))
- **observe:** genai span starters take Links, set at start where a sampler sees them ([#2751](https://github.com/reliant-labs/forge/pull/2751))
- **accesstoken:** scope classes and named bundles, expanded at check time ([#2759](https://github.com/reliant-labs/forge/pull/2759))
- **ci:** main-bisect, a dispatch-only workflow that judges one commit by its failing tests ([#2758](https://github.com/reliant-labs/forge/pull/2758))
- **cli:** add forge explain, the CLI twin of the explain_error MCP tool ([#2769](https://github.com/reliant-labs/forge/pull/2769))
- **generate:** name the owned CRUD pages that do not show a field the entity now has ([#2781](https://github.com/reliant-labs/forge/pull/2781))
- **obs:** forge obs profile <env> exports a hosted env's profile ([#2783](https://github.com/reliant-labs/forge/pull/2783))
- **db:** forge db restore <env> --to <time> declares a point-in-time restore ([#2777](https://github.com/reliant-labs/forge/pull/2777))
- **adopt:** --dry-run for --kind site, and adoption names what a Vite or Next.js app still needs ([#2790](https://github.com/reliant-labs/forge/pull/2790))
- **test:** forge test flakes --issues --stale-after closes stale flake issues from CI ([#2795](https://github.com/reliant-labs/forge/pull/2795))
- **examples:** six deployable example apps and a Deploy with Reliant Forge badge ([#2787](https://github.com/reliant-labs/forge/pull/2787))
- **cli:** warn when another forge on PATH has a different version ([#2770](https://github.com/reliant-labs/forge/pull/2770))
- **ci:** affected-mode rules for non-Go paths, frontend related tests and path-gated extra checks ([#2798](https://github.com/reliant-labs/forge/pull/2798))
- **ci:** license-check takes an allowlist and per-module exceptions ([#2796](https://github.com/reliant-labs/forge/pull/2796))
- **generate:** generated hooks resolve their client from the query's scope ([#2737](https://github.com/reliant-labs/forge/pull/2737))
- **ci:** affected mode reports the build set, why each package runs, and a --plan --files what-if ([#2819](https://github.com/reliant-labs/forge/pull/2819))
- **deploy:** the plan warns when a deploy would stop a running change its release no longer declares ([#2833](https://github.com/reliant-labs/forge/pull/2833))
- **deploy:** name the app template and auth mode on claimable deploys, and count local refusals ([#2817](https://github.com/reliant-labs/forge/pull/2817))
- **ci:** affected rules gain on: go-source, packages_importing, full_checks and {dir} templates ([#2818](https://github.com/reliant-labs/forge/pull/2818))
- **observe:** a database span policy that exports only slow or failed statements and can leave out BEGIN/COMMIT ([#2848](https://github.com/reliant-labs/forge/pull/2848))
- **claimable:** send the canary pass from FORGE_CLAIMABLE_CANARY_TOKEN on claimable starts ([#2839](https://github.com/reliant-labs/forge/pull/2839))
- **changes:** apps not on Reliant hosting fetch their environment's snapshot with a changes:read token ([#2834](https://github.com/reliant-labs/forge/pull/2834))
- **ci:** lockfile-<frontend> gate rows and paths_go_closure on extra checks ([#2822](https://github.com/reliant-labs/forge/pull/2822))
- **accesstoken:** federation class on catalog scopes ([#2852](https://github.com/reliant-labs/forge/pull/2852))
- **ci:** ci.gate.affected_reach caps the affected unit lane's import reach ([#2820](https://github.com/reliant-labs/forge/pull/2820))
- **scaffold:** new projects record every test lane and its coverage, and CI uploads them ([#2816](https://github.com/reliant-labs/forge/pull/2816))
- **accesstoken:** tests:write is membership-implied ([#2851](https://github.com/reliant-labs/forge/pull/2851))
- **cloud:** GitHub Actions OIDC credential for federatable uploads ([#2856](https://github.com/reliant-labs/forge/pull/2856))
- **deploy:** claimable deploys report their template and auth mode (reland of #2817) ([#2872](https://github.com/reliant-labs/forge/pull/2872))
- **scaffold:** a --claimable project's prod lets visitors sign up, so the unclaimed app is usable ([#2791](https://github.com/reliant-labs/forge/pull/2791))
- **changes:** carry a pinned GitSource frontend's changes.yaml into the release ([#2855](https://github.com/reliant-labs/forge/pull/2855))
- **obs:** forge obs issue edit-comment and delete-comment reach the control plane's comment edit/delete RPCs ([#2882](https://github.com/reliant-labs/forge/pull/2882))
- **scaffold:** CI uploads test runs with GitHub OIDC, no secret ([#2878](https://github.com/reliant-labs/forge/pull/2878))
- **testkit:** WithAPIKey builds an API-key-authenticated test principal ([#2904](https://github.com/reliant-labs/forge/pull/2904))
- **generate:** the closing summary names each file the run changed ([#2902](https://github.com/reliant-labs/forge/pull/2902))
- **statuspage:** forge.status/v1 document, renderer and forge.StatusPage declaration ([#2843](https://github.com/reliant-labs/forge/pull/2843))
- **observe/metrics:** observable and forgettable gauges in Registry ([#2909](https://github.com/reliant-labs/forge/pull/2909))
- **deploy:** forge.Autoscale renders a HorizontalPodAutoscaler for services and workers ([#2837](https://github.com/reliant-labs/forge/pull/2837))
- **ci:** affected mode maps nested modules a root go.mod replaces (ci.gate.affected_modules: auto) ([#2826](https://github.com/reliant-labs/forge/pull/2826))
- **testkit:** run the whole server in a test — testkit.NewMigratedPostgresURL and a scaffolded cmd.ServerConfig ([#2903](https://github.com/reliant-labs/forge/pull/2903))
- **ci:** ci.gate.affected_readers selects Go tests that name a changed repo file ([#2824](https://github.com/reliant-labs/forge/pull/2824))
- **deploy:** cron concurrencyPolicy, startingDeadlineSeconds and timeZone fields ([#2937](https://github.com/reliant-labs/forge/pull/2937))
- **crud:** crud.MaskTouches answers whether an update writes a column, and the scaffold says mask paths are whole columns ([#2950](https://github.com/reliant-labs/forge/pull/2950))
- **email:** forge.Email declaration with Mailpit and SMTP bindings ([#2938](https://github.com/reliant-labs/forge/pull/2938))
- **siteaudit:** pure SEO and accessibility audit rules ([#2942](https://github.com/reliant-labs/forge/pull/2942))
- **web-runtime:** forgeSiteFiles vite plugin for robots.txt and sitemap.xml ([#2952](https://github.com/reliant-labs/forge/pull/2952))
- **codegen:** contract mocks expose typed per-method call records ([#2910](https://github.com/reliant-labs/forge/pull/2910))
- **testkit:** skip tests that do not need the race detector ([#2966](https://github.com/reliant-labs/forge/pull/2966))
- **seed:** clear matching seed keys without re-seeding ([#2968](https://github.com/reliant-labs/forge/pull/2968))
- **skill:** load a single skill section or grep a rendered skill ([#2976](https://github.com/reliant-labs/forge/pull/2976))
- **config:** register only the config flags a user subcommand needs ([#2961](https://github.com/reliant-labs/forge/pull/2961))

### Changed

- **sbomoci:** remove intermittent second-attach registry test ([#2739](https://github.com/reliant-labs/forge/pull/2739))
- **sbomoci:** give the registry clients a private transport so a parallel test's httptest cleanup cannot break them ([#2742](https://github.com/reliant-labs/forge/pull/2742))
- the merge tier runs the full-mode KCL render tests when a change touches the KCL templates or composition roots ([#2700](https://github.com/reliant-labs/forge/pull/2700))
- **generator:** the scaffolded web-runtime floor must be a version npm serves (recorded list the release writes) ([#2698](https://github.com/reliant-labs/forge/pull/2698))
- the merge tier runs the guards' cheap whole-repo checks in full mode ([#2761](https://github.com/reliant-labs/forge/pull/2761))
- **readme:** lead with deploy-and-verify in one sentence and one command ([#2779](https://github.com/reliant-labs/forge/pull/2779))
- **plugin:** lead listings with the deploy-and-verify sentence ([#2780](https://github.com/reliant-labs/forge/pull/2780))
- **readme:** add the Glama MCP server badge ([#2807](https://github.com/reliant-labs/forge/pull/2807))
- **benefits:** show the real command for deploying an older release ([#2806](https://github.com/reliant-labs/forge/pull/2806))
- **e2e:** the auth-none fixture formats its proto with the lane's own buf (main red) ([#2814](https://github.com/reliant-labs/forge/pull/2814))
- **proposals:** status page built on uptime probes ([#2810](https://github.com/reliant-labs/forge/pull/2810))
- **scaffold:** format auth-none RPC fixture before lint ([#2821](https://github.com/reliant-labs/forge/pull/2821))
- **changes:** Forge Changes is beta; record what is released and what the code chose for each open decision ([#2812](https://github.com/reliant-labs/forge/pull/2812))
- **benefits:** stop listing hosting region, autoscaling and SSR as limits ([#2811](https://github.com/reliant-labs/forge/pull/2811))
- **skills:** document hosted static sites' \_redirects in deploy/static-site/serving ([#2815](https://github.com/reliant-labs/forge/pull/2815))
- **hosting:** state the real free static hosting rule — one org per person, no site limit ([#2830](https://github.com/reliant-labs/forge/pull/2830))
- **changes:** the owner decided 1, 2, 3 and 6 (2026-11-25) ([#2832](https://github.com/reliant-labs/forge/pull/2832))
- **proposals:** carry a pinned source's changes.yaml into the release ([#2835](https://github.com/reliant-labs/forge/pull/2835))
- **proposals:** ML training and inference in your own clusters ([#2836](https://github.com/reliant-labs/forge/pull/2836))
- **readme:** show the deploy-and-verify loop ([#2840](https://github.com/reliant-labs/forge/pull/2840))
- **proposals:** record the owner's decisions on carrying a pinned source's changes.yaml ([#2842](https://github.com/reliant-labs/forge/pull/2842))
- **proposals:** record the owner's ML registry and nav decisions ([#2841](https://github.com/reliant-labs/forge/pull/2841))
- **proposals:** record the owner's status page decisions as settled ([#2823](https://github.com/reliant-labs/forge/pull/2823))
- feat(deploy): name the app template and auth mode on claimable deploys, and count local refusals (#2817) ([#2853](https://github.com/reliant-labs/forge/pull/2853))
- **skills:** describe the claim link precisely so skill audits don't read it as a leaked secret ([#2844](https://github.com/reliant-labs/forge/pull/2844))
- **proposals:** ML access by request, and testing without GPUs ([#2859](https://github.com/reliant-labs/forge/pull/2859))
- **proposals:** autoscaling for hosted workloads and managed Postgres storage ([#2809](https://github.com/reliant-labs/forge/pull/2809))
- **proposals:** serve opted-in RPCs as MCP tools ([#2881](https://github.com/reliant-labs/forge/pull/2881))
- **proposals:** ML observability — scheduling, training, inference and hardware drill-downs ([#2884](https://github.com/reliant-labs/forge/pull/2884))
- **proposals:** record the owner's autoscaling decisions as settled ([#2838](https://github.com/reliant-labs/forge/pull/2838))
- **proposals:** static-site edge request logs and markdown negotiation ([#2883](https://github.com/reliant-labs/forge/pull/2883))
- **pkg:** every exported identifier in pkg/ has a Go-style doc comment ([#2890](https://github.com/reliant-labs/forge/pull/2890))
- **dev:** the env up summary and the dev skill point at forge env exec ([#2913](https://github.com/reliant-labs/forge/pull/2913))
- **proposals:** ML product spec — object model, metrics inventory, views, competitive bar, gap plan ([#2921](https://github.com/reliant-labs/forge/pull/2921))
- **lint:** a forge lint narrowed to named paths waits in the express heavy-slot lane ([#2926](https://github.com/reliant-labs/forge/pull/2926))
- publish main's coverage to Codecov and an OpenSSF Scorecard, with README badges ([#2889](https://github.com/reliant-labs/forge/pull/2889))
- **agents:** the guide names testkit's import path, that Slow tests skip under test:short, and testkit's event waits ([#2933](https://github.com/reliant-labs/forge/pull/2933))
- hold main's total Go coverage to a checked-in floor that only goes up ([#2918](https://github.com/reliant-labs/forge/pull/2918))
- **ml-spec:** log the owner's 2026-11-26 decisions on the ML and LLM observability proposals ([#2941](https://github.com/reliant-labs/forge/pull/2941))
- **proposals:** Reliant for ML — releases, testing, previews, observability and feedback loops for training and inference ([#2888](https://github.com/reliant-labs/forge/pull/2888))
- **lint:** the deploy-tree lanes share one KCL render per env and argument set ([#2944](https://github.com/reliant-labs/forge/pull/2944))
- **pkg:** pin devidp, kcleval, operatorkit, cmdkit, credentials, natsotel and sigstore behaviour ([#2923](https://github.com/reliant-labs/forge/pull/2923))
- **skills:** api/connect-v2 teaches connect-go v2 clients, server streaming and per-service payload caps ([#2953](https://github.com/reliant-labs/forge/pull/2953))
- **proposals:** LLM and agent observability — traces, evals, prompts as Changes, release gates ([#2931](https://github.com/reliant-labs/forge/pull/2931))
- **cli:** pin env floor, ci gate, project map, generate --explain, db analyze and vuln patch behaviour ([#2955](https://github.com/reliant-labs/forge/pull/2955))
- **skills:** every skill spells the package scaffold forge scaffold package ([#2958](https://github.com/reliant-labs/forge/pull/2958))
- **orm,schemadef,crud,validate,chquery,pgstore:** pin data-package behaviour past the 90% bar ([#2935](https://github.com/reliant-labs/forge/pull/2935))
- **skills:** show how to publish a Go SDK that imports the generated module ([#2964](https://github.com/reliant-labs/forge/pull/2964))
- **proposals:** record the owner's LLM and agent observability decisions as settled ([#2939](https://github.com/reliant-labs/forge/pull/2939))

### Fixed

- **lint:** forge main passes its own unscoped lint again ([#2715](https://github.com/reliant-labs/forge/pull/2715))
- **config:** config_gen.k's ROOTS lists one variable per line, each config block in its own section, so unrelated config PRs merge ([#2661](https://github.com/reliant-labs/forge/pull/2661))
- **web-runtime:** export visitorId(), the id a Forge Changes visitor unit evaluates on ([#2745](https://github.com/reliant-labs/forge/pull/2745))
- **migrationlint:** blocking-index-build accepts CREATE INDEX IF NOT EXISTS on a table the file creates IF NOT EXISTS ([#2744](https://github.com/reliant-labs/forge/pull/2744))
- **ci:** an extra check named like one of forge's gate rows takes that row over with a warning, instead of failing the whole gate ([#2743](https://github.com/reliant-labs/forge/pull/2743))
- **contract:** a mock no longer imports a package whose Deps field holds a non-interface value ([#2747](https://github.com/reliant-labs/forge/pull/2747))
- **merge-driver:** repairing an older driver shape keeps the binary it names, so a transient forge never becomes every worktree's driver ([#2748](https://github.com/reliant-labs/forge/pull/2748))
- **auth:** the scaffolded login broker treats a non-session cookie as no session and admits password resets per client ([#2750](https://github.com/reliant-labs/forge/pull/2750))
- **upgrade:** upgrade list shows a crossed playbook an earlier upgrade skipped ([#2753](https://github.com/reliant-labs/forge/pull/2753))
- **obs:** obs trace accepts the env before the trace id, like its sibling verbs ([#2756](https://github.com/reliant-labs/forge/pull/2756))
- **libraries:** project libraries lists and resolves nested packages such as observe/genai ([#2757](https://github.com/reliant-labs/forge/pull/2757))
- **ci:** ci-changed-tests.sh reads the gate's stderr only after tee has written it ([#2754](https://github.com/reliant-labs/forge/pull/2754))
- **upgrade:** project upgrade list hands off to a pin newer than this forge ([#2749](https://github.com/reliant-labs/forge/pull/2749))
- **contract:** a contract declared as an alias of an interface (type Service = pkg.X) passes the contract convention and is mocked ([#2755](https://github.com/reliant-labs/forge/pull/2755))
- **test:** the login broker limiter test's go test keeps -trimpath (main red) ([#2765](https://github.com/reliant-labs/forge/pull/2765))
- **devstack:** prune and release drop the freed blocks' host-ports.json reservations ([#2746](https://github.com/reliant-labs/forge/pull/2746))
- **graph:** a package built only through variant wrappers is reached through them ([#2763](https://github.com/reliant-labs/forge/pull/2763))
- **graph:** an internal/app provider of a package's type supplies the package instead of a second node ([#2764](https://github.com/reliant-labs/forge/pull/2764))
- **graph:** follow an optional variant wrapper's accessor to the consumer fields it fills ([#2762](https://github.com/reliant-labs/forge/pull/2762))
- **pgtest:** concurrent template clones no longer hang the test run: FILE_COPY clones, and a stuck CREATE DATABASE fails with a clear error ([#2760](https://github.com/reliant-labs/forge/pull/2760))
- **build:** the boot config check no longer fails healthy workloads when docker is slow to start their container ([#2766](https://github.com/reliant-labs/forge/pull/2766))
- **generate:** don't print a green check when the generated code does not compile ([#2767](https://github.com/reliant-labs/forge/pull/2767))
- **skills:** auth/scopes format CHECK refuses comma-bearing and NULL elements ([#2772](https://github.com/reliant-labs/forge/pull/2772))
- **graph:** forge lint --graph counts a package as reached when a reached scaffold-variant wrapper constructs it ([#2752](https://github.com/reliant-labs/forge/pull/2752))
- **generate:** a forge.yaml rename names the config proto, cmd and hosted-app coupling instead of failing to compile ([#2785](https://github.com/reliant-labs/forge/pull/2785))
- **web-runtime:** browser telemetry packages are optional peers, so a ./node consumer installs none of them ([#2713](https://github.com/reliant-labs/forge/pull/2713))
- **frontend:** a fresh app works on an unclaimed preview: same-origin RPCs send no credentialed CORS request, telemetry stays off in an opaque origin ([#2774](https://github.com/reliant-labs/forge/pull/2774))
- **deploy:** an anonymous deploy's content-scan refusal exits 4 with its envelope, and prints the claim link when claiming lifts it ([#2771](https://github.com/reliant-labs/forge/pull/2771))
- **scaffold:** entity type imports never collide with framework imports ([#2773](https://github.com/reliant-labs/forge/pull/2773))
- **skills:** pinned installs instead of curl | sh, and quiet jsdom navigation in generated tests ([#2782](https://github.com/reliant-labs/forge/pull/2782))
- **scaffold:** --auth-mode none scaffolds public RPCs and no sign-in code ([#2778](https://github.com/reliant-labs/forge/pull/2778))
- **deploy:** an anonymous deploy applies the working tree's migrations without a commit ([#2768](https://github.com/reliant-labs/forge/pull/2768))
- **taskfile:** db-snapshot-restore honours DUMP= given to task ([#2803](https://github.com/reliant-labs/forge/pull/2803))
- **explain:** explain the claimable content refusals ([#2797](https://github.com/reliant-labs/forge/pull/2797))
- **project:** forge project frontends lists a shared directory once ([#2802](https://github.com/reliant-labs/forge/pull/2802))
- **ci:** license-check sets GOROOT so the pinned go-licenses actually checks dependencies ([#2799](https://github.com/reliant-labs/forge/pull/2799))
- **scaffold:** preserve KCL docstrings and emit hook-clean Taskfile quotes ([#2805](https://github.com/reliant-labs/forge/pull/2805))
- **deploy:** print the API URL, and fresh frontends ship robots.txt and a favicon ([#2786](https://github.com/reliant-labs/forge/pull/2786))
- **frontend:** sign-in requests pick their credentials mode by the API's origin, like the RPC transport ([#2789](https://github.com/reliant-labs/forge/pull/2789))
- **scaffold:** a pnpm workspace nobody signs in to ships no login_form in packages/ui-web ([#2788](https://github.com/reliant-labs/forge/pull/2788))
- **scaffold:** enum type imports never collide with framework imports ([#2793](https://github.com/reliant-labs/forge/pull/2793))
- **deploy:** signed-in env deploy prints the site's API: <site>/\_api line, like env status ([#2792](https://github.com/reliant-labs/forge/pull/2792))
- **changes:** flag_evaluated carries the account an account-unit change assigned, so the readout counts it ([#2813](https://github.com/reliant-labs/forge/pull/2813))
- **scaffold:** password.test.tsx is born prettier-clean (main red) ([#2831](https://github.com/reliant-labs/forge/pull/2831))
- **graph:** a variant built with the generated NewInstrumented reaches its package ([#2825](https://github.com/reliant-labs/forge/pull/2825))
- **ci:** scaffolded workflows and forge doctor install a pinned, checksum-verified k3d ([#2794](https://github.com/reliant-labs/forge/pull/2794))
- **lint:** never walk above the project root for a frontend's node_modules ([#2845](https://github.com/reliant-labs/forge/pull/2845))
- **ci:** a replaces: naming any frontend of a shared directory matches its row ([#2847](https://github.com/reliant-labs/forge/pull/2847))
- **test:** forge test report --upload elevates a session for tests:write ([#2850](https://github.com/reliant-labs/forge/pull/2850))
- **observe:** a recovered handler panic ends the rpc's slow-call watchdog ([#2858](https://github.com/reliant-labs/forge/pull/2858))
- **release:** a first release cut on a never-deployed hosted env ensures the env instead of failing NotFound ([#2863](https://github.com/reliant-labs/forge/pull/2863))
- **benefits:** hosting-pay-as-you-go quotes shapes hosted admission accepts ([#2865](https://github.com/reliant-labs/forge/pull/2865))
- **upgrade:** project upgrade never offers to move the pin backwards ([#2862](https://github.com/reliant-labs/forge/pull/2862))
- **capabilities:** forge start is no longer listed as a deprecated alias ([#2864](https://github.com/reliant-labs/forge/pull/2864))
- **project:** an API scaffolded without a database neither requires nor declares DATABASE_URL ([#2857](https://github.com/reliant-labs/forge/pull/2857))
- **uptime:** derive no check for a wildcard hostname and refuse a declared one ([#2867](https://github.com/reliant-labs/forge/pull/2867))
- **merge-driver:** route \*\_gen.k renders through forge's merge driver ([#2868](https://github.com/reliant-labs/forge/pull/2868))
- **build:** refuse to push an image no workload declares a destination for, never a bare tag to Docker Hub ([#2860](https://github.com/reliant-labs/forge/pull/2860))
- **build:** admit a static-site build under a small disk reserve, not the heavy-build one ([#2866](https://github.com/reliant-labs/forge/pull/2866))
- **obs:** resolve a short issue id to the one hosted issue it prefixes ([#2870](https://github.com/reliant-labs/forge/pull/2870))
- **deploy:** name how to deploy anonymously when --claimable is refused as signed in ([#2871](https://github.com/reliant-labs/forge/pull/2871))
- **cli:** forge env floor refuses a --reason over the 1024-byte cap before sending it ([#2874](https://github.com/reliant-labs/forge/pull/2874))
- **lint:** key the optional-component and auth-no-sign-in rollout rows to v1.12.0, the release that ships them ([#2876](https://github.com/reliant-labs/forge/pull/2876))
- **deploy:** env build and deploy refuse a go.work-bridged forge the image cannot compile ([#2875](https://github.com/reliant-labs/forge/pull/2875))
- **cli:** env deploy --floor refuses a reason over the 1024-byte floor cap before anything is built ([#2880](https://github.com/reliant-labs/forge/pull/2880))
- **env:** let the creator of an unclaimed deploy delete it without a domain scope ([#2861](https://github.com/reliant-labs/forge/pull/2861))
- **build:** a credential-free release plan preflights bare hosted images instead of refusing as having nothing to push ([#2879](https://github.com/reliant-labs/forge/pull/2879))
- **generate:** rpc stubs import the package that declares their messages ([#2849](https://github.com/reliant-labs/forge/pull/2849))
- **scaffold:** emit prettier-clean test capture tasks and command table ([#2885](https://github.com/reliant-labs/forge/pull/2885))
- **vuln:** hosted findings reads elevate a session for vuln:read before the first read ([#2886](https://github.com/reliant-labs/forge/pull/2886))
- **testreport:** Merge keeps an input's generated mark, so a control plane's re-merge stops counting header-marked generated files ([#2891](https://github.com/reliant-labs/forge/pull/2891))
- **deploy:** fail a first hosted deploy whose workload keeps reporting why it cannot start ([#2846](https://github.com/reliant-labs/forge/pull/2846))
- **lint:** a trailing forge:lint-disable-line suppresses its own line instead of being ignored ([#2897](https://github.com/reliant-labs/forge/pull/2897))
- **vuln:** every release artifact gets an SBOM or is marked not applicable, and the cut reports N of N applicable ([#2896](https://github.com/reliant-labs/forge/pull/2896))
- **lint:** --fix rewrites only files inside --scope or the named package paths ([#2898](https://github.com/reliant-labs/forge/pull/2898))
- **cli:** project libraries prints nested packages and rejects unknown names ([#2899](https://github.com/reliant-labs/forge/pull/2899))
- **scaffold:** owned scaffolds name forge markers in prose without spelling the directive line ([#2901](https://github.com/reliant-labs/forge/pull/2901))
- **lint:** a scoped verdict summarizes a long --scope instead of listing every path ([#2906](https://github.com/reliant-labs/forge/pull/2906))
- **scaffold:** renaming a per-rpc scaffold test is supported and never re-scaffolds it ([#2911](https://github.com/reliant-labs/forge/pull/2911))
- **contracts:** the observability decorator no longer wraps lifecycle methods ([#2912](https://github.com/reliant-labs/forge/pull/2912))
- **env:** env config names each host process's listen port, so a job's PORT default no longer reads as the api's ([#2917](https://github.com/reliant-labs/forge/pull/2917))
- **lint:** //forge:exclude-contract accepts a strategy registry that registers factories ([#2924](https://github.com/reliant-labs/forge/pull/2924))
- **lint:** goimports and funlen findings say what the rule is and how to fix it ([#2930](https://github.com/reliant-labs/forge/pull/2930))
- **crud:** a Repo handed an orm.Context mock with BunFunc unset returns ErrNoDatabase instead of panicking ([#2900](https://github.com/reliant-labs/forge/pull/2900))
- **upgrade:** refresh a stale installed node_modules before the lint phase ([#2869](https://github.com/reliant-labs/forge/pull/2869))
- **test:** forge's tests leave no forge-cli-state or test-ledger dirs in /tmp ([#2936](https://github.com/reliant-labs/forge/pull/2936))
- **lint:** requirecontract leaves a public SDK's pkg/internal helpers alone ([#2934](https://github.com/reliant-labs/forge/pull/2934))
- **db:** forge lint --db-grants says a bytea column is withheld for its type, not that its name looks like a credential ([#2915](https://github.com/reliant-labs/forge/pull/2915))
- **generate:** a file another process edits mid-run is no longer reported as generate output ([#2919](https://github.com/reliant-labs/forge/pull/2919))
- **lint:** a scoped lint whose imports outside the scope do not compile reports its Go lanes as not decided, not failed ([#2929](https://github.com/reliant-labs/forge/pull/2929))
- **scaffold:** pkg/app/CONVENTIONS.md describes the composition graph, not OpenInfra/NewComponents ([#2954](https://github.com/reliant-labs/forge/pull/2954))
- **lint:** forge-test-tight-deadline leaves fixed-duration workload loops alone ([#2907](https://github.com/reliant-labs/forge/pull/2907))
- **mountkit:** a JSON Duration in Go syntax ("1h") is refused with the protobuf spelling to send ("3600s") ([#2947](https://github.com/reliant-labs/forge/pull/2947))
- **seed:** env up's first-boot seed writes only the tables behind CRUD entities ([#2956](https://github.com/reliant-labs/forge/pull/2956))
- **lint:** a scoped handler reports its service's proto findings, and the verdict counts errors outside the scope ([#2914](https://github.com/reliant-labs/forge/pull/2914))
- **cli:** the pinned-forge hand-off notice prints once a day and never under --quiet ([#2946](https://github.com/reliant-labs/forge/pull/2946))
- **config:** a sensitive config field no longer declares a CLI flag that never exists ([#2959](https://github.com/reliant-labs/forge/pull/2959))
- **scaffold:** .golangci.yml stops flagging append(buf[:0], …) buffer reuse as appendAssign ([#2920](https://github.com/reliant-labs/forge/pull/2920))
- **cli:** project libraries prints only the selected API when given a package ([#2969](https://github.com/reliant-labs/forge/pull/2969))
- **lint:** show remediation for contract findings in go vet ([#2970](https://github.com/reliant-labs/forge/pull/2970))
- **generator:** scaffold against the published web runtime 0.14.0 ([#2972](https://github.com/reliant-labs/forge/pull/2972))
- **generate:** report contract mismatches in packages blocked by compiler errors ([#2984](https://github.com/reliant-labs/forge/pull/2984))
- **cli:** keep the cause of multiline errors in the RESULT reason ([#2985](https://github.com/reliant-labs/forge/pull/2985))
- **codegen:** reconcile renamed test helpers in all handler tests ([#2974](https://github.com/reliant-labs/forge/pull/2974))

## [v1.11.0] - 2026-11-25

### Lint rollout: v1.10.0 gated a cohort on arrival; v1.11.0 restores warn-first

forge v1.10.0 was cut from a commit made before the rollout-table fix (#2638), so it shipped the old rows. Projects that pin **v1.10.0** therefore saw these lint rules **gate immediately**, with no warn-only release first:
telemetry (`telemetry-scrape-unbounded`, `telemetry-dashboard-metric-uncollected`, `telemetry-rate-on-gauge`, `telemetry-high-cardinality-risk`), Vite static export (`static-export-vite-out-dir`, `static-export-vite-base`), `forge-frontend-no-install`, `static-export-partial-prerender`, db-analyze (`db-analyze-query-no-usable-index`, `db-analyze-query-large-seqscan`), `vuln-gate` and `sbom-required`.

**v1.11.0 restores warn-first for projects that skipped v1.10.0.** A project moving from v1.9.x or earlier straight to v1.11.0 sees these rules warn at v1.11.0 and gate from its next pin. A project already on v1.10.0 keeps them gating at v1.11.0; to soften one meanwhile, set `lint.rules: {<rule>: warn}`. `crud-table-unowned`, which first ships in v1.11.0, warns through v1.11.x and gates from v1.12.0 (#2675). The `sbom-vulnerabilities` and `pgo-default-on` upgrade playbooks also first ship in v1.11.0 (#2674), so `forge project upgrade --to v1.11.0` offers them to v1.10.0 projects.

### Added

- **pgo:** hosted projects refresh each binary's default.pgo weekly from the env's profiles ([#2641](https://github.com/reliant-labs/forge/pull/2641))
- **devidp:** hand a social sign-in's upstream provider tokens to an app hook ([#2445](https://github.com/reliant-labs/forge/pull/2445))
- **test:** forge test flakes, flake gate, confirm and quarantine ([#2611](https://github.com/reliant-labs/forge/pull/2611))
- **vuln:** forge vuln patch bumps vulnerable Python dependencies (pip, pip-compile, poetry, uv) ([#2510](https://github.com/reliant-labs/forge/pull/2510))
- **test:** release test evidence and forge test run ([#2614](https://github.com/reliant-labs/forge/pull/2614))
- **crud:** declarative row ownership — forge:owner= on a table scopes the generated CRUD ops ([#2461](https://github.com/reliant-labs/forge/pull/2461))
- **resmetrics:** darwin and windows readers, Options.Volumes, observe.Resources ([#2652](https://github.com/reliant-labs/forge/pull/2652))
- **test:** forge test report --upload records runs on the control plane ([#2642](https://github.com/reliant-labs/forge/pull/2642))
- **crud:** generated CRUD ops persist through a declared <Entity>Store Deps field ([#2662](https://github.com/reliant-labs/forge/pull/2662))
- **resmetrics:** KCL resource_metrics, process and host dashboard panels, built-in catalog names ([#2660](https://github.com/reliant-labs/forge/pull/2660))
- **vuln:** SBOMs on by default for new projects, and a v1.10.0 upgrade playbook for existing ones ([#2666](https://github.com/reliant-labs/forge/pull/2666))
- **kcl:** named same-origin APIs for frontends (/\_api/@name) ([#2669](https://github.com/reliant-labs/forge/pull/2669))
- **test:** forge test collect pulls coverage from running instrumented servers ([#2617](https://github.com/reliant-labs/forge/pull/2617))
- **devidp:** account settings on the login broker (email, password, links, passkeys, sessions, reauth) ([#2663](https://github.com/reliant-labs/forge/pull/2663))
- **selfupdate:** opt-in autoupdate wiring and serverkit Server.SelfUpdate hook ([#2651](https://github.com/reliant-labs/forge/pull/2651))
- **build:** forge build and the env up dev loop compile with -trimpath, so worktrees share build-cache entries ([#2680](https://github.com/reliant-labs/forge/pull/2680))
- **auth:** RequireExpiry refuses a token with no exp, and the scaffolded SetupAuth sets it ([#2681](https://github.com/reliant-labs/forge/pull/2681))
- **lint:** forge-runtime-caller-path warns on source paths from runtime.Caller, which -trimpath breaks ([#2687](https://github.com/reliant-labs/forge/pull/2687))
- **kcl:** a scaffolded GoBuild declares flags = ["-trimpath"], and its flags reach go-run, air and build variants ([#2690](https://github.com/reliant-labs/forge/pull/2690))
- **test:** test uploads carry the project's flake policy and Go module ([#2689](https://github.com/reliant-labs/forge/pull/2689))
- **deploy:** suggest --claimable when a deploy has no credentials ([#2653](https://github.com/reliant-labs/forge/pull/2653))
- **release:** forge's releases attach a CycloneDX SBOM per published binary ([#2691](https://github.com/reliant-labs/forge/pull/2691))
- **devidp:** cross-host and native sign-in handoff with PKCE one-time codes ([#2664](https://github.com/reliant-labs/forge/pull/2664))
- **orm:** a \_repo_ext.go no entity owns gets an ExtStore, so forge:no-entity tables' queries can be Deps ([#2693](https://github.com/reliant-labs/forge/pull/2693))
- **pgtest:** FORGE_TEST_POSTGRES_DIR moves the embedded server's root (data, pool, logs) under a directory you choose, e.g. tmpfs ([#2702](https://github.com/reliant-labs/forge/pull/2702))
- **selfupdate:** swap a running binary on Windows ([#2646](https://github.com/reliant-labs/forge/pull/2646))
- **scaffold:** package new accepts nested /-separated names (credentials/vault) ([#2704](https://github.com/reliant-labs/forge/pull/2704))
- **accesstoken:** mcp:oauth scope for an MCP client's audience-bound OAuth token ([#2705](https://github.com/reliant-labs/forge/pull/2705))
- **accesstoken:** mcp:forge scope for the hosted Reliant Forge MCP server's OAuth token, with its procedure table ([#2706](https://github.com/reliant-labs/forge/pull/2706))
- **scaffold:** forge scaffold variant — one component, several configurations as types ([#2709](https://github.com/reliant-labs/forge/pull/2709))
- **graph:** resolve orm.Context Deps fields to the project's ORM client ([#2710](https://github.com/reliant-labs/forge/pull/2710))
- **web-runtime:** per-call CallOptions on generated service hooks and per-service transport interceptors ([#2712](https://github.com/reliant-labs/forge/pull/2712))
- **frontend:** generate React Query hooks for an imported proto module (package.json forge.imported_hooks) ([#2707](https://github.com/reliant-labs/forge/pull/2707))
- **vuln:** forge ci vuln-sbom --pull downloads the database first, so a fresh CI runner scans instead of skipping ([#2722](https://github.com/reliant-labs/forge/pull/2722))
- **lint:** forge lint --idempotency keeps NO_SIDE_EFFECTS markers honest ([#2718](https://github.com/reliant-labs/forge/pull/2718))
- **web-runtime:** createFixtureTransport on Connect's router transport, composable fixture packs and checkFixturePack ([#2716](https://github.com/reliant-labs/forge/pull/2716))
- **lint:** forge lint --idempotency keeps reads that return a secret or a per-call value off GET ([#2728](https://github.com/reliant-labs/forge/pull/2728))
- **web-runtime:** fixedSession and a ./session subpath ([#2733](https://github.com/reliant-labs/forge/pull/2733))
- **kcl:** forge.Fixtures serves a fixture pack from runtime config ([#2719](https://github.com/reliant-labs/forge/pull/2719))

### Changed

- **benefits:** cite pkg/experimentstats as evidence for controlled rollouts and A/B tests ([#2643](https://github.com/reliant-labs/forge/pull/2643))
- **skills:** published protos keep a compat contract; hosting billing is pay-as-you-go, not a machine plan; hosted browser telemetry is on by default ([#2575](https://github.com/reliant-labs/forge/pull/2575))
- **npm:** agent-findable npm and registry metadata ([#2645](https://github.com/reliant-labs/forge/pull/2645))
- **readme:** give the docs MCP server install line in Deploy with your agent ([#2678](https://github.com/reliant-labs/forge/pull/2678))
- run forge's own test lanes through forge test capture and its flake gate ([#2626](https://github.com/reliant-labs/forge/pull/2626))
- **templates:** a -short smoke test renders a fresh scaffold's config_gen.k and env through the native KCL runtime ([#2699](https://github.com/reliant-labs/forge/pull/2699))
- **templates:** a -short guard checks every .Render call site's data supplies each field its template references ([#2701](https://github.com/reliant-labs/forge/pull/2701))
- forge dogfoods its test record, quarantine and SBOM scan (race/integration/vitest lanes with coverage, main upload, forge ci vuln-sbom) ([#2717](https://github.com/reliant-labs/forge/pull/2717))
- pull the vulnerability database before forge ci vuln-sbom, and keep the scan from gating main (lint.rules vuln-gate: warn) ([#2720](https://github.com/reliant-labs/forge/pull/2720))
- **proposals:** URL view state in forge-web-runtime ([#2724](https://github.com/reliant-labs/forge/pull/2724))
- **e2e:** align scaffold proofs with build flags and call options ([#2736](https://github.com/reliant-labs/forge/pull/2736))

### Fixed

- **lint:** rules that missed the v1.9.0 tag ship in v1.10.0, so they warn through it ([#2638](https://github.com/reliant-labs/forge/pull/2638))
- **test:** TestE2EFreshScaffoldLintExitsZero expects the static-export note #2411 prints ([#2650](https://github.com/reliant-labs/forge/pull/2650))
- **orm:** a store keyed by a timestamp column imports time ([#2644](https://github.com/reliant-labs/forge/pull/2644))
- **db:** migration new --closed-set names the out-of-step constraints when the name it is given is not one ([#2648](https://github.com/reliant-labs/forge/pull/2648))
- **test:** main is green again — scaffolded middleware tests, auth_sessions banner, prettier-clean templates, phantom flake fields ([#2649](https://github.com/reliant-labs/forge/pull/2649))
- **config:** a subtree config with no required field is optional on the process bundle, so adding one keeps existing envs rendering ([#2659](https://github.com/reliant-labs/forge/pull/2659))
- **lint:** the buf lint and proto-format lanes run the buf go.mod pins, not whichever buf PATH has ([#2658](https://github.com/reliant-labs/forge/pull/2658))
- **scaffold:** the scaffolded middleware test compiles against credentialFrom's channel return ([#2655](https://github.com/reliant-labs/forge/pull/2655))
- **seed:** an authoritative ref narrows every route to its parent, not only the first ([#2657](https://github.com/reliant-labs/forge/pull/2657))
- **test:** tests that build the root command never run in parallel ([#2668](https://github.com/reliant-labs/forge/pull/2668))
- **testflakes:** the flake gate maps changed lines onto the test they fall in ([#2665](https://github.com/reliant-labs/forge/pull/2665))
- **upgrade:** the v1.10.0 pgo-default-on playbook detects, and its ci.workflows opt-out loads ([#2670](https://github.com/reliant-labs/forge/pull/2670))
- **auth:** scaffold the login broker when its config declares no environment ([#2671](https://github.com/reliant-labs/forge/pull/2671))
- **auth:** name the login broker's cookies after the project, never "." ([#2672](https://github.com/reliant-labs/forge/pull/2672))
- **auth:** the scaffolded login broker passes gosec ([#2673](https://github.com/reliant-labs/forge/pull/2673))
- **lint:** rules that missed the v1.10.0 tag ship in v1.11.0, so they warn through it ([#2675](https://github.com/reliant-labs/forge/pull/2675))
- **upgrade:** the sbom-vulnerabilities playbook ships in v1.11.0, so it lives under migrations/v1.11.0 ([#2674](https://github.com/reliant-labs/forge/pull/2674))
- **test:** main is green again — the vite site test follows the v1.10.0 runtime floor, a deterministic changes store poll helper, and the forge.yaml rescaffold flake removed ([#2677](https://github.com/reliant-labs/forge/pull/2677))
- **web-runtime:** browser telemetry packages are optional peers, so a ./node consumer installs none of them ([#2654](https://github.com/reliant-labs/forge/pull/2654))
- **lint:** proto-format runs the project's pinned buf, and refuses a mismatched one instead of reporting false diffs ([#2682](https://github.com/reliant-labs/forge/pull/2682))
- **cli:** every command's help is MDX-safe, so a rendered CLI reference builds ([#2684](https://github.com/reliant-labs/forge/pull/2684))
- **config:** config_gen.workloadEnvMap is generated when a binary binds config to a command, so the dev env renders ([#2683](https://github.com/reliant-labs/forge/pull/2683))
- **ci:** pgo-refresh.yml is born only where a Go binary can use it, and a deleted or otherwise-declared one is never re-created ([#2686](https://github.com/reliant-labs/forge/pull/2686))
- **testflakes:** scrub confirm output, contain quarantine paths, infer removal only from complete runs, key failures by package ([#2692](https://github.com/reliant-labs/forge/pull/2692))
- **identity:** log the import outcome with its context (forge-tracing-log-without-ctx) ([#2688](https://github.com/reliant-labs/forge/pull/2688))
- **testlocal:** relocate Istanbul coverage recorded under another checkout root ([#2694](https://github.com/reliant-labs/forge/pull/2694))
- **templates:** scaffold render tests build their ROOTS stub through codegen.RootsKCL, so the template's .Process field renders ([#2696](https://github.com/reliant-labs/forge/pull/2696))
- **ci:** main is green again — revert the unpublished ^0.14.0 web-runtime floor (#2654), and fix the #2683/#2686/#2626 test reds ([#2697](https://github.com/reliant-labs/forge/pull/2697))
- **codegen:** graph compose panic, marked-constructor node types, stale-method hint, harness-constructed refusal ([#2708](https://github.com/reliant-labs/forge/pull/2708))
- **ci:** check-compat treats an rpc newly declaring NO_SIDE_EFFECTS as additive, matching reliant and control-plane ([#2721](https://github.com/reliant-labs/forge/pull/2721))
- **test:** the case-folding ext-store test probes the file system instead of skipping on its own fixture (main red: vacuousguard) ([#2730](https://github.com/reliant-labs/forge/pull/2730))
- **toolfetch:** TestFetchedToolChecks skips when the host's temp dir ancestry is owned by an unmapped uid ([#2732](https://github.com/reliant-labs/forge/pull/2732))

## [v1.10.0] - 2026-11-21

### Added

- **resmetrics:** process, host and cgroup v2 resource metrics in every forge binary ([#2396](https://github.com/reliant-labs/forge/pull/2396))
- **identity:** declare a per-env password-set code lifetime (ManagedIdentity.code_lifetime) ([#2338](https://github.com/reliant-labs/forge/pull/2338))
- **selfupdate:** pkg/selfupdate core — stage, detect owner, swap in place, confirm or revert ([#2397](https://github.com/reliant-labs/forge/pull/2397))
- **obs:** filters, breakdown cards and uptime availability for the analytics panels ([#2384](https://github.com/reliant-labs/forge/pull/2384))
- **cli:** forge version --pinned prints the project's pinned forge executable ([#2401](https://github.com/reliant-labs/forge/pull/2401))
- **connect:** connect-go v2 runtime support beside v1 in forge/pkg ([#2383](https://github.com/reliant-labs/forge/pull/2383))
- **obs:** obs ops --name asks for named ops only ([#2400](https://github.com/reliant-labs/forge/pull/2400))
- **audit:** add a summary of per-category counts to audit --json ([#2405](https://github.com/reliant-labs/forge/pull/2405))
- **generate:** keep AGENTS.md's forge guide in step with the pinned forge ([#2433](https://github.com/reliant-labs/forge/pull/2433))
- **web-runtime:** export forgeDevLog() Vite plugin from /vite ([#2417](https://github.com/reliant-labs/forge/pull/2417))
- **audit:** inventory every //forge:root and declared workload in project audit and shapes ([#2420](https://github.com/reliant-labs/forge/pull/2420))
- **upgrade:** list the playbooks a range crosses, with why each does not apply ([#2422](https://github.com/reliant-labs/forge/pull/2422))
- **upgrade:** show only template drift the range changed, and time each phase ([#2419](https://github.com/reliant-labs/forge/pull/2419))
- **accesstoken:** changes:write and changes:launch scopes for Changes ([#2465](https://github.com/reliant-labs/forge/pull/2465))
- **benefits:** forge why — the reasons behind the benefits, from one evidence-checked source ([#2457](https://github.com/reliant-labs/forge/pull/2457))
- **retry:** add forge/pkg/retry, backoff with jitter, Retry-After, classification and span events ([#2426](https://github.com/reliant-labs/forge/pull/2426))
- **lint:** advisory forgeconv-one-rpc-per-file ([#2404](https://github.com/reliant-labs/forge/pull/2404))
- **dashspec:** typed KCL mirror of forge.dashboards/v1, generated from pkg/dashspec ([#2444](https://github.com/reliant-labs/forge/pull/2444))
- **telemetry:** forge.Telemetry — declare telemetry for systems forge did not build ([#2450](https://github.com/reliant-labs/forge/pull/2450))
- **connect:** generated code follows the project's connect major; project new --connect v2 ([#2385](https://github.com/reliant-labs/forge/pull/2385))
- **accesstoken:** add the vuln:read scope ([#2476](https://github.com/reliant-labs/forge/pull/2476))
- **orm:** generate <Entity>ExtStore over repo_ext query functions ([#2439](https://github.com/reliant-labs/forge/pull/2439))
- **telemetry:** translate declared telemetry into OpenTelemetry Collector config (pkg/telemetry/collector) ([#2454](https://github.com/reliant-labs/forge/pull/2454))
- **telemetry:** dashboards, default alerts and forge obs telemetry for declared telemetry ([#2458](https://github.com/reliant-labs/forge/pull/2458))
- **audit:** warn when a project mixes npm, pnpm, yarn or bun lockfiles ([#2416](https://github.com/reliant-labs/forge/pull/2416))
- **release:** record each artifact's SBOM digest as evidence, and store SBOMs and findings in the machine ledger ([#2480](https://github.com/reliant-labs/forge/pull/2480))
- **mcp:** db_query and the obs read tools in the local forge mcp ([#2525](https://github.com/reliant-labs/forge/pull/2525))
- **telemetry:** record hosted telemetry targets in the release shape (shape-telemetry) ([#2473](https://github.com/reliant-labs/forge/pull/2473))
- **env-status:** show a hosted database's backup status ([#2531](https://github.com/reliant-labs/forge/pull/2531))
- **cli:** domain verify --require-verified and named envs, scaffold rpc declares activity, shapes says fields are not shapes ([#2534](https://github.com/reliant-labs/forge/pull/2534))
- **tools:** install syft and grype as pinned, sha256-verified release binaries ([#2484](https://github.com/reliant-labs/forge/pull/2484))
- **toolpins:** export the syft and grype release pins as a public package ([#2493](https://github.com/reliant-labs/forge/pull/2493))
- **ci:** prove one exact retry of an unchanged Go test ([#2500](https://github.com/reliant-labs/forge/pull/2500))
- **release:** generate a CycloneDX SBOM for every artifact at the release cut ([#2487](https://github.com/reliant-labs/forge/pull/2487))
- **web-runtime:** export installDevLogging from ./devlog, which needs no optional peer ([#2559](https://github.com/reliant-labs/forge/pull/2559))
- **vuln:** forge vuln scan, list, show, sbom and db, with a shared grype database ([#2486](https://github.com/reliant-labs/forge/pull/2486))
- **release:** attach each OCI artifact's SBOM as an OCI 1.1 referrer, with the tag fallback ([#2485](https://github.com/reliant-labs/forge/pull/2485))
- **fix:** forge fix zod4-forms applies the v1.8.0 zod 4 port ([#2529](https://github.com/reliant-labs/forge/pull/2529))
- **serverkit:** serve a -cover build's coverage at /debug/coverage on the debug listener ([#2579](https://github.com/reliant-labs/forge/pull/2579))
- **vuln:** forge vuln patch bumps vulnerable Go and npm/pnpm/yarn dependencies and verifies the result ([#2506](https://github.com/reliant-labs/forge/pull/2506))
- **accesstoken:** tests:read and tests:write scopes ([#2566](https://github.com/reliant-labs/forge/pull/2566))
- **telemetry:** collect declared telemetry on forge's cluster node agent ([#2459](https://github.com/reliant-labs/forge/pull/2459))
- **changes:** deterministic evaluation core for remote config, rollouts and A/B tests ([#2462](https://github.com/reliant-labs/forge/pull/2462))
- **identity:** prove GitHub and Google sign-in on a managed identity end to end, and check each callback ([#2460](https://github.com/reliant-labs/forge/pull/2460))
- **telemetry:** render a project's own collector config in KCL (kcl_plugin.forge.telemetry_collector) ([#2455](https://github.com/reliant-labs/forge/pull/2455))
- **upgrade:** say what the forge range brings and what the agent must do ([#2423](https://github.com/reliant-labs/forge/pull/2423))
- **changes:** evaluate Forge Changes in apps with a Go store, a web loader and OpenFeature providers ([#2470](https://github.com/reliant-labs/forge/pull/2470))
- **build:** coverage-instrumented cover builds for local, ephemeral and preview envs ([#2590](https://github.com/reliant-labs/forge/pull/2590))
- **vuln:** vuln_gate is a real gate for self-hosted envs, graded warn-first ([#2490](https://github.com/reliant-labs/forge/pull/2490))
- **test:** forge test begin and capture record a lane's results without changing its verdict ([#2584](https://github.com/reliant-labs/forge/pull/2584))
- **db:** forge db analyze queries — index-usability analysis of captured query shapes ([#2212](https://github.com/reliant-labs/forge/pull/2212))
- **release:** record declared build outputs as file artifacts; image optional for build-only workloads ([#2428](https://github.com/reliant-labs/forge/pull/2428))
- **telemetry:** collect declared telemetry for host-run targets under forge env up ([#2477](https://github.com/reliant-labs/forge/pull/2477))
- **changes:** declare changes in changes.yaml, ship them in the release and generate typed accessors ([#2483](https://github.com/reliant-labs/forge/pull/2483))
- **build:** build a cover image from the Dockerfile's cover stage for an instrumented env ([#2602](https://github.com/reliant-labs/forge/pull/2602))
- **telemetry:** forge lint --telemetry judges what declared telemetry collects ([#2475](https://github.com/reliant-labs/forge/pull/2475))
- **release:** forge release record generates or accepts an SBOM per workload ([#2489](https://github.com/reliant-labs/forge/pull/2489))
- **deploy:** stamp forge.dev/kind with the workload's forge role ([#2496](https://github.com/reliant-labs/forge/pull/2496))
- **orm:** RunTx retries on a caller-supplied classifier (WithRetryOn) ([#2435](https://github.com/reliant-labs/forge/pull/2435))
- **frontend:** scaffold an account page that mounts the passkeys panel ([#2523](https://github.com/reliant-labs/forge/pull/2523))
- **deploy:** pgo on ShellBuild ([#2577](https://github.com/reliant-labs/forge/pull/2577))
- **obsquery:** newest-first trace pages can draw their candidates from a window ([#2544](https://github.com/reliant-labs/forge/pull/2544))
- **vuln:** forge vuln patch refreshes base images for OS package findings and raises the Go toolchain for stdlib findings ([#2511](https://github.com/reliant-labs/forge/pull/2511))
- **build:** per-variant env and output_name on forge.BuildVariant ([#2406](https://github.com/reliant-labs/forge/pull/2406))
- **vuln:** upload release SBOMs to the control plane and read its findings ([#2491](https://github.com/reliant-labs/forge/pull/2491))
- **deploy:** print the host's connect hint after an interactive deploy ([#2503](https://github.com/reliant-labs/forge/pull/2503))
- **obsquery:** per-pod workload usage over raw metrics ([#2497](https://github.com/reliant-labs/forge/pull/2497))
- **observe:** every span and log of an authenticated request names its user.id ([#2520](https://github.com/reliant-labs/forge/pull/2520))
- **identity:** declare several managed identities per environment (Bundle.identities) ([#2466](https://github.com/reliant-labs/forge/pull/2466))
- **telemetry:** monitor every ManagedDatabase and its CloudNativePG operator by default ([#2482](https://github.com/reliant-labs/forge/pull/2482))
- **obsquery:** experiment readout query and fixed-horizon verdict for Changes ([#2471](https://github.com/reliant-labs/forge/pull/2471))
- **release:** record a release's cover build as a variant beside its shared image; persistent envs never pin it ([#2616](https://github.com/reliant-labs/forge/pull/2616))
- **testreport:** public test results, coverage merge and flake scoring package ([#2583](https://github.com/reliant-labs/forge/pull/2583))
- **identity:** import users into a managed identity, keeping id, password hash, verified email and social links ([#2463](https://github.com/reliant-labs/forge/pull/2463))
- **selfupdate:** keyless Sigstore verifier and channel-manifest source (F2) ([#2504](https://github.com/reliant-labs/forge/pull/2504))
- **vuln:** send the vuln_gate override reason on hosted promotes and fetch hosted SBOMs from their OCI referrers ([#2639](https://github.com/reliant-labs/forge/pull/2639))
- **auth:** server-side sign-in sessions with refresh, rotation and revocation (forge/pkg/session) ([#2436](https://github.com/reliant-labs/forge/pull/2436))
- **test:** forge test report, coverage, runs and ingest over the local record ([#2604](https://github.com/reliant-labs/forge/pull/2604))
- **deploy:** per-port allowed_source_cidrs source allowlist ([#2498](https://github.com/reliant-labs/forge/pull/2498))
- **pgo:** new hosted projects collect CPU profiles, so forge pgo pull has data to build default.pgo from ([#2558](https://github.com/reliant-labs/forge/pull/2558))
- **ci:** forge ci secret-scan, a gate row over the commits a change adds, and a gitleaks hook for static sites ([#2536](https://github.com/reliant-labs/forge/pull/2536))
- **authn:** expose how the caller authenticated (AuthMethod) ([#2418](https://github.com/reliant-labs/forge/pull/2418))

### Changed

- **proposals:** self-upgrading long-lived binaries and process/host resource telemetry ([#2393](https://github.com/reliant-labs/forge/pull/2393))
- **obsdash:** prove the shipped dashboards exclude forge.probe spans and keep ordinary traffic ([#2399](https://github.com/reliant-labs/forge/pull/2399))
- **skills:** map the generic escape hatches for code forge has no kind for ([#2413](https://github.com/reliant-labs/forge/pull/2413))
- **compat:** the Reliant bot's approval label counts, as the owner decided ([#2424](https://github.com/reliant-labs/forge/pull/2424))
- **ci:** pin Reliant review as head-bound and label-free, merge-group mode included ([#2478](https://github.com/reliant-labs/forge/pull/2478))
- remove deprecated APIs, flags and compat shims ([#2410](https://github.com/reliant-labs/forge/pull/2410))
- **proposals:** SBOMs and vulnerability findings as a forge default ([#2468](https://github.com/reliant-labs/forge/pull/2468))
- **benefits:** true claims for SBOM, resolve --in next and vuln-scan; hosting limits; searchable titles ([#2509](https://github.com/reliant-labs/forge/pull/2509))
- **scaffold:** config.proto names its highest field number, cluster secret comment declares required_secrets, frontend-elsewhere recipe, database-free API flags ([#2530](https://github.com/reliant-labs/forge/pull/2530))
- **proposals:** SBOMs on by default and adopted by our own products (phase 4b) ([#2539](https://github.com/reliant-labs/forge/pull/2539))
- skip host-caused download flakes in alerting and contract tests (flake policy) ([#2540](https://github.com/reliant-labs/forge/pull/2540))
- **benefits:** mark the benefits renders generated, and keep benefits.yaml off union ([#2560](https://github.com/reliant-labs/forge/pull/2560))
- **skills:** the workers skill wires a worker through the composition graph, and names NewComponents as the pre-graph form ([#2596](https://github.com/reliant-labs/forge/pull/2596))
- **obs:** obs sessions says the control plane lists only sessions with a recorded replay ([#2600](https://github.com/reliant-labs/forge/pull/2600))
- **proposals:** tests — record coverage-source and retention decisions ([#2545](https://github.com/reliant-labs/forge/pull/2545))
- **env:** host-launch precedence says a declared name wins over the shell unless FORGE_ENV_OVERRIDE names it ([#2609](https://github.com/reliant-labs/forge/pull/2609))
- **obs:** reduce default alert and dashboard query load ([#2442](https://github.com/reliant-labs/forge/pull/2442))
- **deps:** bump buf.build/go/protovalidate ([#2620](https://github.com/reliant-labs/forge/pull/2620))
- **skills:** cite paths forge emits in the workers and migration-upgrade/range skills ([#2624](https://github.com/reliant-labs/forge/pull/2624))
- **proposals:** tests — fold phase-0 measurements into the design ([#2564](https://github.com/reliant-labs/forge/pull/2564))
- **cli:** split newUpgradeCmd under the function-length limit ([#2633](https://github.com/reliant-labs/forge/pull/2633))
- **skills:** move hosting's adoption steps to deploy/hosting/adopt, restoring its load-budget margin ([#2635](https://github.com/reliant-labs/forge/pull/2635))
- **env:** env status evaluates each environment's declaration once ([#2571](https://github.com/reliant-labs/forge/pull/2571))
- **proposals:** tests — record the nav badge policy ([#2630](https://github.com/reliant-labs/forge/pull/2630))
- **obsquery:** read the sampling threshold without a regex for the sampler's own tracestate ([#2552](https://github.com/reliant-labs/forge/pull/2552))
- **telemetry:** skill for declaring telemetry of systems forge did not build (observability/third-party) ([#2481](https://github.com/reliant-labs/forge/pull/2481))
- **vuln:** document SBOMs, vulnerability scanning and the vuln_gate truthfully, and add the vuln skill ([#2492](https://github.com/reliant-labs/forge/pull/2492))
- **telemetry:** keep pkg/telemetry a dependency leaf; stay quiet about forge's own default targets on old control planes ([#2488](https://github.com/reliant-labs/forge/pull/2488))

### Fixed

- **slot:** heavy-slot commands run as any forge without the version-skew warning ([#2398](https://github.com/reliant-labs/forge/pull/2398))
- **obs:** a pre-existing alert does not fail a release's health check ([#2394](https://github.com/reliant-labs/forge/pull/2394))
- **generate:** print the login_broker.go scaffold line only when it was written ([#2402](https://github.com/reliant-labs/forge/pull/2402))
- **lint:** a fresh scaffold's lint is green again (unproven-signup false positive on config_gen.k) ([#2407](https://github.com/reliant-labs/forge/pull/2407))
- **scaffold:** a Vite or Expo frontend added to a published env declares public_dir dist, not out ([#2414](https://github.com/reliant-labs/forge/pull/2414))
- **seed:** place a composite UNIQUE on its data member before its foreign key ([#2425](https://github.com/reliant-labs/forge/pull/2425))
- **seed:** seed a CHECK-pinned singleton table with one row ([#2427](https://github.com/reliant-labs/forge/pull/2427))
- **generator:** drop phantom ConnectMajor field; align ClickHouse ops test with --name/--kind refusal ([#2409](https://github.com/reliant-labs/forge/pull/2409))
- **cli:** derive a live environment's kind from lifetime, secret posture and hosted slot when the control plane omits kind ([#2408](https://github.com/reliant-labs/forge/pull/2408))
- **generator:** drop the test-only webRuntimeFloor field; the floor is a parameter of the render ([#2440](https://github.com/reliant-labs/forge/pull/2440))
- **hostinfra:** host-infra engine logs land in .forge/logs/<env> so the local collector ingests them ([#2441](https://github.com/reliant-labs/forge/pull/2441))
- **cli:** normalize -D values for bool KCL options, refuse the rest ([#2446](https://github.com/reliant-labs/forge/pull/2446))
- **build:** a build-only workload with build_variants builds only its variants ([#2447](https://github.com/reliant-labs/forge/pull/2447))
- **build:** forge env build skips a frontend the env does not declare ([#2448](https://github.com/reliant-labs/forge/pull/2448))
- **generate:** never run the other connect-go major's protoc-gen-connect-go when go.mod needs a tidy ([#2449](https://github.com/reliant-labs/forge/pull/2449))
- **build:** a build-only ShellBuild with no image records no placeholder image ([#2452](https://github.com/reliant-labs/forge/pull/2452))
- **upgrade:** stop sending the agent to the old forge, and say exit 9 is not an error ([#2421](https://github.com/reliant-labs/forge/pull/2421))
- **skills:** allow the shapes skill's example roots.go path, a user-owned file ([#2469](https://github.com/reliant-labs/forge/pull/2469))
- **seed:** plan rows that satisfy a two-way (biconditional) CHECK ([#2437](https://github.com/reliant-labs/forge/pull/2437))
- **seed:** give a required array column a value its CHECK accepts ([#2429](https://github.com/reliant-labs/forge/pull/2429))
- **benefits:** preview environments are created by your CI, not automatically ([#2472](https://github.com/reliant-labs/forge/pull/2472))
- **merge:** refresh only the certified Forge guide in AGENTS.md ([#2467](https://github.com/reliant-labs/forge/pull/2467))
- **tierguard:** vary the AGENTS.md guide's gate input in fixture D ([#2494](https://github.com/reliant-labs/forge/pull/2494))
- **lint:** allow explicit grace for new v1.9 rules ([#2499](https://github.com/reliant-labs/forge/pull/2499))
- **test:** align codemod, ORM and proto-format fixtures with #2410 ([#2501](https://github.com/reliant-labs/forge/pull/2501))
- **test:** connect-go v2 default — keep -trimpath, witness loops, pin v1 fixtures ([#2502](https://github.com/reliant-labs/forge/pull/2502))
- **lint:** never install frontend dependencies; skip the lane with a hint, --install opts in ([#2412](https://github.com/reliant-labs/forge/pull/2412))
- **ci:** no label turns CI gate green: remove the ci:main-red override ([#2474](https://github.com/reliant-labs/forge/pull/2474))
- **ci:** quote Go package lists as arrays ([#2505](https://github.com/reliant-labs/forge/pull/2505))
- **lint:** forge lint is green on forge main again (contract + tracing lanes) ([#2507](https://github.com/reliant-labs/forge/pull/2507))
- **lint:** align rollout guards and tests with the shipped rules after #2410 ([#2495](https://github.com/reliant-labs/forge/pull/2495))
- **ci:** isolate candidate checks from privileged queue reporting ([#2508](https://github.com/reliant-labs/forge/pull/2508))
- **lint:** unproven-signup reads no value from a forge-generated KCL file ([#2456](https://github.com/reliant-labs/forge/pull/2456))
- **deploy:** env deploy --from with no version plans against the source's release ([#2516](https://github.com/reliant-labs/forge/pull/2516))
- **cli:** help, skills and status say what forge does (ledger paths, offline break-glass, release-health signals, obs init, workers) ([#2514](https://github.com/reliant-labs/forge/pull/2514))
- **secrets:** env secrets verify checks every declared hosted secret is set ([#2515](https://github.com/reliant-labs/forge/pull/2515))
- **secret:** secret get explains write-only secrets, inert keys name workflow access, exit-9 names a machine token; product analytics ships ([#2526](https://github.com/reliant-labs/forge/pull/2526))
- **obs:** obs help marks what changes state and the scope each needs; issue suspects and resolve say what they mean; obs init names a machine credential ([#2522](https://github.com/reliant-labs/forge/pull/2522))
- **security:** report reasonless forge:auth-unscoped-ok markers; keep deliberate claims.UserID owners and never recommend email ([#2532](https://github.com/reliant-labs/forge/pull/2532))
- **scaffold:** lifecycle tests for later entities, a migrated default test DB, and Delete messages forge honors ([#2524](https://github.com/reliant-labs/forge/pull/2524))
- **ci:** vuln-scan builds the pinned govulncheck when none is on PATH; generate --dry-run says it extracts the descriptor ([#2535](https://github.com/reliant-labs/forge/pull/2535))
- **deploy:** wait and check output say what happened (stale build note, identity refusal, scope reasons, no-migration notes) ([#2519](https://github.com/reliant-labs/forge/pull/2519))
- **ci:** apigate reads the PR with the job token and reports a rate limit as infrastructure ([#2537](https://github.com/reliant-labs/forge/pull/2537))
- **ci:** vuln-scan selects lanes by what the project has; static blocking-index lint; clean preview trees ([#2513](https://github.com/reliant-labs/forge/pull/2513))
- **compose:** adopted dev stacks survive compose warnings and one-shot dependencies ([#2517](https://github.com/reliant-labs/forge/pull/2517))
- **skills:** the command rewrite under a mount leaves package and server names alone ([#2528](https://github.com/reliant-labs/forge/pull/2528))
- **lint:** --static-export checks Vite frontends' outDir/base, or says why not applicable ([#2411](https://github.com/reliant-labs/forge/pull/2411))
- **codegen:** a born rpc file name is never build-constrained (ListMaintenanceWindows) ([#2547](https://github.com/reliant-labs/forge/pull/2547))
- **codegen:** a generated root command prints its boot error, not the full usage ([#2548](https://github.com/reliant-labs/forge/pull/2548))
- **merge-driver:** a driver whose forge was evicted resolves forge at merge time; generate --steps is checked before clone setup ([#2549](https://github.com/reliant-labs/forge/pull/2549))
- **obs:** obs changes pages through the activity feed and says when it stopped short ([#2554](https://github.com/reliant-labs/forge/pull/2554))
- **obs:** the cloud release-health decoder keeps baseline alerts and unattributed findings ([#2557](https://github.com/reliant-labs/forge/pull/2557))
- **lint:** // forge:optional-checked: <reason> suppresses the optional-deps guard ([#2555](https://github.com/reliant-labs/forge/pull/2555))
- **config:** a repeated list flag appends (--x a --x b is [a b]) ([#2561](https://github.com/reliant-labs/forge/pull/2561))
- **hostslot:** a heavy forge command's children run inside its slot, so generate no longer deadlocks on a 1-bulk-slot host ([#2542](https://github.com/reliant-labs/forge/pull/2542))
- **deadcodeguard:** tag testretry's test2json event so the guard sees it as a decode target ([#2563](https://github.com/reliant-labs/forge/pull/2563))
- **codegen:** of two forge:constructor funcs, the package's constructor is the one returning its contract ([#2565](https://github.com/reliant-labs/forge/pull/2565))
- **lint:** requirecontract skips the ORM projection's package, whose repo_ext seam exports queries ([#2567](https://github.com/reliant-labs/forge/pull/2567))
- **migrate:** an all-or-nothing migration cancelled by its statement timeout leaves the schema clean ([#2570](https://github.com/reliant-labs/forge/pull/2570))
- **codegen:** generated Create never copies a forge:read-only or forge:computed field from the request ([#2573](https://github.com/reliant-labs/forge/pull/2573))
- **obs:** metrics query --panel-out writes group-by keys as panel fields, so add-panel accepts it ([#2574](https://github.com/reliant-labs/forge/pull/2574))
- **env:** env diff renders under the live bundle's release, so an unchanged checkout is not config-changed ([#2576](https://github.com/reliant-labs/forge/pull/2576))
- **db:** migration rebase rewrites the batch's comments that name a version it renamed ([#2580](https://github.com/reliant-labs/forge/pull/2580))
- **generate:** api.openapi writes openapi/<svc>.yaml — pinned connectrpc.com plugin, no base= opt, failure fails the step ([#2581](https://github.com/reliant-labs/forge/pull/2581))
- **test:** skip, not fail, when a Go module or embedded-postgres download fails in transport ([#2541](https://github.com/reliant-labs/forge/pull/2541))
- **lint:** --static-export reports cacheComponents / experimental.ppr, which make next build refuse the export ([#2556](https://github.com/reliant-labs/forge/pull/2556))
- **generate:** backfill birth records for pre-ledger core components so a deletion holds ([#2586](https://github.com/reliant-labs/forge/pull/2586))
- **build:** a DockerBuild that declares inputs reuses the previous release's image when they are unchanged ([#2453](https://github.com/reliant-labs/forge/pull/2453))
- **lint:** scaffold ownership lint skips directories the go tool ignores, and a file removed mid-walk ([#2587](https://github.com/reliant-labs/forge/pull/2587))
- **kcl:** a workload's own env wins over a projected config string, so forge.bucket_env over a typed bucket config renders ([#2588](https://github.com/reliant-labs/forge/pull/2588))
- **lint:** read-only-field-unwritten treats a forge:version column as written by pkg/crud ([#2592](https://github.com/reliant-labs/forge/pull/2592))
- **scaffold:** the e2e TestMain waits on /readyz, not the boot probes' /healthz ([#2598](https://github.com/reliant-labs/forge/pull/2598))
- **seed:** advance key sequences past seeded rows and seed GENERATED ALWAYS identities ([#2569](https://github.com/reliant-labs/forge/pull/2569))
- **scaffold:** ci.provider reliant workflows end in one newline, not a blank line ([#2599](https://github.com/reliant-labs/forge/pull/2599))
- **codegen:** CRUD ops over an integer primary key compile and round-trip ([#2568](https://github.com/reliant-labs/forge/pull/2568))
- **release:** a coverage refusal names a renamed project's image and the files to edit ([#2603](https://github.com/reliant-labs/forge/pull/2603))
- **generate:** a failed run rewinds a hook output directory the hook swapped in atomically ([#2593](https://github.com/reliant-labs/forge/pull/2593))
- **releasehealth:** an issue first seen or regressed after the after window is not the release's ([#2607](https://github.com/reliant-labs/forge/pull/2607))
- **generate:** warn naming each config block the KCL projection drops for nesting two blocks deep ([#2606](https://github.com/reliant-labs/forge/pull/2606))
- **obs:** obs status names a suspended env and the workloads that need a look ([#2594](https://github.com/reliant-labs/forge/pull/2594))
- **generate:** a failed env KCL render reports KCL's own error, and an env that renders later rejoins the frontend inventory ([#2551](https://github.com/reliant-labs/forge/pull/2551))
- **obs:** metrics query warns when --group-by names an attribute a built-in metric never records ([#2595](https://github.com/reliant-labs/forge/pull/2595))
- **env:** env config masks secret-store values in its table; --show-secrets prints them ([#2550](https://github.com/reliant-labs/forge/pull/2550))
- **deploy:** a static-only deploy logs in to the platform registry without the docker CLI ([#2597](https://github.com/reliant-labs/forge/pull/2597))
- **env:** a declared env resolves under a relative -C project dir ([#2562](https://github.com/reliant-labs/forge/pull/2562))
- **deploy:** preflight's cluster reads retry a transport failure instead of failing the promotion ([#2601](https://github.com/reliant-labs/forge/pull/2601))
- **scaffold:** a fresh project runs and passes its own gate with only reliant installed ([#2512](https://github.com/reliant-labs/forge/pull/2512))
- **memory:** describe the project's real environments, not assumed staging/prod ([#2430](https://github.com/reliant-labs/forge/pull/2430))
- **build:** print the full docker build command, secrets withheld ([#2451](https://github.com/reliant-labs/forge/pull/2451))
- **codegen:** CRUD code qualifies the ORM package by a name that never collides ([#2438](https://github.com/reliant-labs/forge/pull/2438))
- **test:** forge test begin writes the runs .gitignore atomically, so writeguard passes on main ([#2622](https://github.com/reliant-labs/forge/pull/2622))
- **test:** the telemetry includes golden is a .txt stream, not YAML, so check-yaml stops failing every merge group ([#2627](https://github.com/reliant-labs/forge/pull/2627))
- **test:** the telemetry agent golden and secret-mode tests pass on Windows ([#2631](https://github.com/reliant-labs/forge/pull/2631))
- **audit:** unscoped_auth recognizes same-module wrappers of the caller seam and configured caller resolvers ([#2403](https://github.com/reliant-labs/forge/pull/2403))
- **obs:** obs trace --attributes carries every span's attributes, the whole db statement included ([#2615](https://github.com/reliant-labs/forge/pull/2615))
- **scaffold:** the first service in a frontend-only project says how to grow its envs, and an in-place root app is reported ([#2613](https://github.com/reliant-labs/forge/pull/2613))
- **env:** env delete, stop and start use this machine's stored claimable credential when not signed in ([#2608](https://github.com/reliant-labs/forge/pull/2608))
- **test:** one otlpSink for the telemetry tests, so the e2e build type-checks ([#2632](https://github.com/reliant-labs/forge/pull/2632))
- **env-up:** the dev stack starts when local telemetry does not ([#2518](https://github.com/reliant-labs/forge/pull/2518))
- **build:** name a docker credential helper missing from PATH before the first docker build, and find the Cloud SDK's beside gcloud ([#2605](https://github.com/reliant-labs/forge/pull/2605))
- **obsquery:** metric increase and rate stop extrapolating a series over time it did not exist ([#2572](https://github.com/reliant-labs/forge/pull/2572))
- **scaffold:** scaffold service builds against a proto the project already declares the service in, and writes no second stub ([#2610](https://github.com/reliant-labs/forge/pull/2610))
- **lint:** requirecontract skips an unexported type's methods that only satisfy another package's interface ([#2591](https://github.com/reliant-labs/forge/pull/2591))
- **telemetry:** scope a cluster workload's telemetry to its namespace; collect a compose workload on its published ports ([#2629](https://github.com/reliant-labs/forge/pull/2629))
- **seed:** classify the dev env from the evaluated config, not a regex ([#2432](https://github.com/reliant-labs/forge/pull/2432))
- **cli:** treat a hosted project the caller cannot see as not found, whichever answer the control plane gives ([#2625](https://github.com/reliant-labs/forge/pull/2625))
- **lint:** forgeconv-frontend-process-env skips Node-only build files no bundler ships ([#2553](https://github.com/reliant-labs/forge/pull/2553))
- **generate:** api.rest: true on an existing project warns, naming each manual wiring edit ([#2582](https://github.com/reliant-labs/forge/pull/2582))
- **env:** env stop --wait reads a suspend reason as suspended ([#2612](https://github.com/reliant-labs/forge/pull/2612))
- **lint:** --scope never hands a nested module's packages to the parent module, and an out-of-scope compile error no longer fails the contract lane ([#2578](https://github.com/reliant-labs/forge/pull/2578))
- **generate:** remove buf output whose source proto was deleted ([#2585](https://github.com/reliant-labs/forge/pull/2585))
- **lint:** migration-safety accepts the CHECK path db analyze recommends; db-grants locates ALTER TABLE columns; truthful audit, sign-in log and suppression inventory ([#2533](https://github.com/reliant-labs/forge/pull/2533))
- **env:** truthful render/gc/list/delete answers, cluster placeholders on env new, fast air build failures, and a --watch that exits after env down ([#2538](https://github.com/reliant-labs/forge/pull/2538))
- **audit:** unscoped_auth does not report handlers that only answer CodeUnimplemented ([#2431](https://github.com/reliant-labs/forge/pull/2431))
- **ci:** attach the SBOM to the image, and give private repositories' images provenance ([#2527](https://github.com/reliant-labs/forge/pull/2527))
- **obs:** obs check reads a control plane's browser figures, so a hosted frontend-only env is judged on its RUM ([#2354](https://github.com/reliant-labs/forge/pull/2354))
- **generate:** warn when the installed web runtime lacks what generated code uses ([#2415](https://github.com/reliant-labs/forge/pull/2415))
- **generate:** the schema shadow moves to embedded postgres when the probed dev server goes away mid-run ([#2589](https://github.com/reliant-labs/forge/pull/2589))
- **db:** db query on a local env reads as forge_ro, so secret columns stay hidden in dev ([#2521](https://github.com/reliant-labs/forge/pull/2521))
- **cli:** restore the CLI surface #2410 removed, as deprecated aliases (semver v1) ([#2636](https://github.com/reliant-labs/forge/pull/2636))
- **generate:** keep emitting root_gen.go for legacy command trees and reading the old .forge ledgers (semver v1) ([#2637](https://github.com/reliant-labs/forge/pull/2637))
- **test:** main is green again under the full-mode guards ([#2640](https://github.com/reliant-labs/forge/pull/2640))

## [v1.9.0] - 2026-11-20

### Added

- **web-runtime:** per-RPC client spans and redacted failure forensics ([#2348](https://github.com/reliant-labs/forge/pull/2348))
- **deploy,up:** env deploy, env build --release and env up end with a RESULT line; env up shows per-RPC latency; hosted deploys name what the release includes ([#2306](https://github.com/reliant-labs/forge/pull/2306))
- **deploy:** warn when one app is deployed from two repositories ([#2342](https://github.com/reliant-labs/forge/pull/2342))
- **deploy:** build steps print one line each with their timing; the full output goes to .forge/logs/<env>/deploy.log ([#2309](https://github.com/reliant-labs/forge/pull/2309))
- **skills:** entry skills and forge start open with what a project gets, and a compare skill states limits and prices ([#2300](https://github.com/reliant-labs/forge/pull/2300))
- **deploy:** name the static-site limit, not the compute ceiling, when a billed org's capacity pre-flight is refused ([#2365](https://github.com/reliant-labs/forge/pull/2365))
- **serverkit,up:** serve grpc.health.v1.Health/Check through the chain, and env up's first request is that health rpc ([#2313](https://github.com/reliant-labs/forge/pull/2313))
- **composition:** adopt the composition graph one root at a time beside a legacy composition ([#2334](https://github.com/reliant-labs/forge/pull/2334))
- **obs:** new-issue's client_timeout_min_sessions holds a client-side timeout's page until its second session ([#2371](https://github.com/reliant-labs/forge/pull/2371))
- **observe:** code location, slow marking and redacted forensics at component boundaries ([#2349](https://github.com/reliant-labs/forge/pull/2349))
- **build:** reuse the previous release's image when a step's declared inputs are unchanged ([#2377](https://github.com/reliant-labs/forge/pull/2377))
- **obs:** browser regressions fail a release by default; warn_on demotes a finding ([#2370](https://github.com/reliant-labs/forge/pull/2370))
- **orm:** generated Update<Entity>Where, a set-based update over List's filters ([#2335](https://github.com/reliant-labs/forge/pull/2335))
- **hostslot:** an express lane with reserved slots, so a scoped command never waits behind hour-long heavy jobs ([#2375](https://github.com/reliant-labs/forge/pull/2375))
- **obs:** obs ops, obs blast-radius and op-scoped release health ([#2364](https://github.com/reliant-labs/forge/pull/2364))
- **contracts:** //forge:contract on a struct derives the Service interface ([#2350](https://github.com/reliant-labs/forge/pull/2350))
- **pgo:** profile-guided builds from the CPU profiles forge already collects ([#2378](https://github.com/reliant-labs/forge/pull/2378))

### Changed

- **proposals:** runtime context — join telemetry to code, diff and agent ([#2347](https://github.com/reliant-labs/forge/pull/2347))
- **e2e:** a forge child over its budget in TestE2EDebugEnvUpAttachAndStart dumps its goroutines ([#2352](https://github.com/reliant-labs/forge/pull/2352))
- **deps:** refresh Go dependencies (pgx 5.13, nats 1.56, x/net, x/tools, google api, controller-runtime 0.25.3, docker/cli 29.10) ([#2359](https://github.com/reliant-labs/forge/pull/2359))
- **proposals:** per-project context for dashboard panels (#2233) ([#2351](https://github.com/reliant-labs/forge/pull/2351))
- **proposals:** forensics never records times or durations; one value encoding ([#2372](https://github.com/reliant-labs/forge/pull/2372))
- **goexec:** keep -trimpath in the PGO tests go builds, exempt WithPGO ([#2392](https://github.com/reliant-labs/forge/pull/2392))

### Fixed

- **observe:** user- and canceled-class errors don't mark the server span Error ([#2263](https://github.com/reliant-labs/forge/pull/2263))
- **web-runtime:** telemetry starts under Node test runners again ([#2344](https://github.com/reliant-labs/forge/pull/2344))
- **generate:** report an in-tree producer's pin lag as a pending pin bump, not a failed build ([#2336](https://github.com/reliant-labs/forge/pull/2336))
- **e2e:** green main's E2E Suite — scaffold operator no longer fails generate; two e2e checks stop flagging correct output ([#2345](https://github.com/reliant-labs/forge/pull/2345))
- **generate:** forge:no-observe names the owned observe_chain.go seam it leaves unused ([#2356](https://github.com/reliant-labs/forge/pull/2356))
- **lint:** unsafe-add-not-null-column suggests a constant DEFAULT before the backfill path ([#2353](https://github.com/reliant-labs/forge/pull/2353))
- **identity:** the delivered JWKS snapshot carries delivered_at and issuer, so an inline JWT_JWKS_SNAPSHOT is usable ([#2355](https://github.com/reliant-labs/forge/pull/2355))
- **generate:** the stale-hook warning ignores a hand-written \*-hooks.ts with no forge banner ([#2358](https://github.com/reliant-labs/forge/pull/2358))
- **obs:** an issue forge's own interceptor logged names the rpc as its culprit ([#2304](https://github.com/reliant-labs/forge/pull/2304))
- **lint:** a build's copy of the dev runtime config is not ignored generated source ([#2286](https://github.com/reliant-labs/forge/pull/2286))
- **scaffold:** forge-written protos pass buf format, and forge lint --proto-format runs the hook's check ([#2307](https://github.com/reliant-labs/forge/pull/2307))
- **test:** the shutdown sweep's tests model the command's lineage too, so a modelled pid is never a real Windows ancestor ([#2366](https://github.com/reliant-labs/forge/pull/2366))
- **cli:** drop the RESULT line's unset log= key, which the dead-claims guard rejects ([#2367](https://github.com/reliant-labs/forge/pull/2367))
- **lint:** optional-deps-guard accepts a protobuf getter on an optional proto-message dep ([#2357](https://github.com/reliant-labs/forge/pull/2357))
- **testdocker:** label the openbao smoke tests' docker networks and reap only our own stale ones ([#2369](https://github.com/reliant-labs/forge/pull/2369))
- **lint:** make forge's own contract lane pass, and stop flagging commands and const-shaped built values ([#2374](https://github.com/reliant-labs/forge/pull/2374))
- **scaffold:** frontends pin zod 4 (GHSA-mrhx-c7xc-m3w5) and generated forms use the zod 4 API ([#2368](https://github.com/reliant-labs/forge/pull/2368))
- **skills:** allowlist the composition-graph migration's user-project paths ([#2376](https://github.com/reliant-labs/forge/pull/2376))
- **devidp:** never put a credential on an unverified account; drop the proof eviction ([#2179](https://github.com/reliant-labs/forge/pull/2179))
- **cliev:** count delivered telemetry in-process so TestDailyCap no longer depends on the host's loopback latency ([#2379](https://github.com/reliant-labs/forge/pull/2379))
- **forensics:** secret-named plain numbers record only their length ([#2380](https://github.com/reliant-labs/forge/pull/2380))
- **generate:** a failed run's rewind spares files another writer changed after forge wrote them ([#2329](https://github.com/reliant-labs/forge/pull/2329))
- **lint:** keep backend scopes out of unrelated frontend installs ([#2314](https://github.com/reliant-labs/forge/pull/2314))
- **observe:** trace forge's own outbound HTTP and SQL, and exempt hand-encoded OTLP exporters from forge-tracing-raw-http-client ([#2373](https://github.com/reliant-labs/forge/pull/2373))
- **skills:** keep release-healths list off the buf template guards `- local:` pattern ([#2386](https://github.com/reliant-labs/forge/pull/2386))
- **cli:** record a coherent release source and show the two-remotes warning on snapshots ([#2382](https://github.com/reliant-labs/forge/pull/2382))
- **pgtest:** fall back to a Maven Central mirror when Maven Central 404s a published postgres archive ([#2387](https://github.com/reliant-labs/forge/pull/2387))
- **pgtest:** fail closed when no checksum is published ([#2389](https://github.com/reliant-labs/forge/pull/2389))
- **cli:** set the deploy attempts flush backoff on the real path ([#2390](https://github.com/reliant-labs/forge/pull/2390))
- **devidp:** dev Zitadel moves to v4.20.5, in step with the deployed one ([#2391](https://github.com/reliant-labs/forge/pull/2391))

## [v1.8.0] - 2026-11-19

### Added

- **web-runtime:** record frame stalls in every browser; leaner session replay recording ([#2255](https://github.com/reliant-labs/forge/pull/2255))
- **obs:** say when "new users" counting starts mid-range ([#2288](https://github.com/reliant-labs/forge/pull/2288))
- **web-runtime:** an invalidate option on generated mutation hooks replaces or skips the success refresh ([#2297](https://github.com/reliant-labs/forge/pull/2297))
- **new:** register forge's MCP server in a Claude Code project's .mcp.json and say to restart the session to load it ([#2299](https://github.com/reliant-labs/forge/pull/2299))
- **merge-driver:** writing commands leave the clone's git config alone unless forge.yaml opts in to git.merge_driver: auto ([#2308](https://github.com/reliant-labs/forge/pull/2308))
- **testkit:** the test server checks protovalidate rules as production does, warning first ([#2321](https://github.com/reliant-labs/forge/pull/2321))
- **obs:** Product analytics Overview and chart panel kinds ([#2289](https://github.com/reliant-labs/forge/pull/2289))
- **login:** after forge login, the browser goes on to the web app, where a new account is walked through setup ([#2312](https://github.com/reliant-labs/forge/pull/2312))
- **env:** env status verifies a hosted static site against the release marker its live URL serves ([#2302](https://github.com/reliant-labs/forge/pull/2302))
- **deploy:** check registry push access with the realm before a pushing build builds ([#2305](https://github.com/reliant-labs/forge/pull/2305))
- **project:** forge project new --auth-mode none scaffolds an app with no sign-in system ([#2330](https://github.com/reliant-labs/forge/pull/2330))
- **deploy:** record the git source of every release and deploy ([#2328](https://github.com/reliant-labs/forge/pull/2328))
- **ci:** forge ci gate --tier and --json, for CI run as a Reliant check ([#2331](https://github.com/reliant-labs/forge/pull/2331))
- **cli:** stop, tear down or delete an app, and manage kept databases ([#2341](https://github.com/reliant-labs/forge/pull/2341))
- **ci:** ci.provider reliant generates Reliant check workflows instead of GitHub Actions ([#2340](https://github.com/reliant-labs/forge/pull/2340))

### Changed

- **web-runtime:** start telemetry after first paint and yield during init ([#2254](https://github.com/reliant-labs/forge/pull/2254))
- **frontend:** connect.ts is owned, not regenerated; forge auth suggests forge api ([#2275](https://github.com/reliant-labs/forge/pull/2275))
- **memory:** project memory and scaffold headers are short, with pointers to skills for depth ([#2311](https://github.com/reliant-labs/forge/pull/2311))
- **orm:** show the set-based UPDATE that replaces a List + per-row update loop ([#2317](https://github.com/reliant-labs/forge/pull/2317))
- **web-runtime:** own the replay recorder — off-main-thread encoding, lazy chunk; drive HyperDX's ESM parts ([#2310](https://github.com/reliant-labs/forge/pull/2310))
- **env:** UNREACHABLE means forge could not observe what runs, a static site answering with no release marker included ([#2343](https://github.com/reliant-labs/forge/pull/2343))

### Fixed

- **web-runtime:** record one click span per real click again ([#2253](https://github.com/reliant-labs/forge/pull/2253))
- **obs:** issue resolve/ignore/unresolve write without reading the issue first, so triage spends no query quota ([#2257](https://github.com/reliant-labs/forge/pull/2257))
- **generate:** CRD helpers before KCL renders, no observability from a failed env render, --help-dev leaves git config alone ([#2258](https://github.com/reliant-labs/forge/pull/2258))
- **frontend:** scaffolded create/edit pages accept fractional values in double/float fields ([#2261](https://github.com/reliant-labs/forge/pull/2261))
- **serverkit:** PgxConn reaches the \*pgx.Conn under OpenDB's pooler-drain connection ([#2272](https://github.com/reliant-labs/forge/pull/2272))
- **forgecompat:** a clean source build of the commit a project resolves is that forge ([#2270](https://github.com/reliant-labs/forge/pull/2270))
- **lint:** generated-code-ignored skips forge's own atomic-write temp files and KCL probe dirs ([#2271](https://github.com/reliant-labs/forge/pull/2271))
- **generate:** the marker scan skips another project's Go module, so the stale sweep never deletes its files ([#2274](https://github.com/reliant-labs/forge/pull/2274))
- **kcl:** an AlertRule expr may open with SQL comments, as the evaluator accepts ([#2277](https://github.com/reliant-labs/forge/pull/2277))
- **secrets:** an empty store value is missing at pre-flight; access lists follow the env's control plane ([#2260](https://github.com/reliant-labs/forge/pull/2260))
- **orm:** refuse bun-style ? in raw Exec/Query/QueryRow with an error that says to use $1 ([#2292](https://github.com/reliant-labs/forge/pull/2292))
- **lint:** forge-state-ignored's fix follows the rule that excludes the path ([#2273](https://github.com/reliant-labs/forge/pull/2273))
- **generate:** print pinned-tool resolution only under --verbose ([#2293](https://github.com/reliant-labs/forge/pull/2293))
- **graph:** scope disowned composition validation by root reach ([#2262](https://github.com/reliant-labs/forge/pull/2262))
- **deploy:** judge unmerged migrations before a claimable deploy builds or mints, and say so in forge start ([#2295](https://github.com/reliant-labs/forge/pull/2295))
- **generate:** a failed env render cached before config_gen.k exists is rendered again, so a fresh project new completes ([#2291](https://github.com/reliant-labs/forge/pull/2291))
- **db:** migration rebase refreshes the re-versioned file's Created and newest header lines ([#2284](https://github.com/reliant-labs/forge/pull/2284))
- **lint:** a pseudo-version pin grades as the release it leads to, and project upgrade names the rules a pin bump starts gating ([#2301](https://github.com/reliant-labs/forge/pull/2301))
- **obs:** obs check waits out a query-quota refusal instead of reporting not proven ([#2269](https://github.com/reliant-labs/forge/pull/2269))
- **storage:** env up reports only its own registries' cleanup, with the reason; a stopped cluster skips registry GC instead of failing it ([#2303](https://github.com/reliant-labs/forge/pull/2303))
- **deploy:** env status --claimable says nothing is deployed when every attempt failed ([#2294](https://github.com/reliant-labs/forge/pull/2294))
- **deploy:** static-site and source-map pushes present the credential docker push used ([#2298](https://github.com/reliant-labs/forge/pull/2298))
- **lint,obs:** a --scope that reaches no frontend skips the typecheck; add-panel judges a section against the target dashboard ([#2259](https://github.com/reliant-labs/forge/pull/2259))
- **codemod:** composition-graph re-resolves a legacy 'no provider' nil instead of carrying it over a provider ([#2315](https://github.com/reliant-labs/forge/pull/2315))
- **lint:** forge's own tree passes forge lint's format and commit-policy lanes ([#2316](https://github.com/reliant-labs/forge/pull/2316))
- **obs:** release health doesn't fail a release on an alert that was already flapping before it ([#2290](https://github.com/reliant-labs/forge/pull/2290))
- **obs:** obs check judges a retried promotion from the control plane's live_at ([#2319](https://github.com/reliant-labs/forge/pull/2319))
- **identity:** say when a returned invite/reset code lapses and how to reissue it ([#2322](https://github.com/reliant-labs/forge/pull/2322))
- **merge-driver:** a clone forge already wired keeps its driver maintained unless forge.yaml says manual ([#2325](https://github.com/reliant-labs/forge/pull/2325))
- **generate:** warn when an owned login broker sets the plain session cookie the middleware no longer reads ([#2333](https://github.com/reliant-labs/forge/pull/2333))
- **lint:** forgeconv-list-filter-optional judges only the fields the generated filter reads ([#2318](https://github.com/reliant-labs/forge/pull/2318))
- **ci:** the scaffolded jobs that run forge lint check out full history ([#2339](https://github.com/reliant-labs/forge/pull/2339))
- **lint:** a pin that jumps a rule's warn-first window warns for one pin; lint --scope skips db-grants without the descriptor ([#2320](https://github.com/reliant-labs/forge/pull/2320))
- **mocks:** the fixture freshness guard passes a pulled migration that touches no fixture ([#2332](https://github.com/reliant-labs/forge/pull/2332))

## [v1.7.0] - 2026-11-17

### Added

- **env:** forge env render takes -D render options, like env up and env build ([#2190](https://github.com/reliant-labs/forge/pull/2190))
- **analytics:** Events funnels (forge.Step where/within, by org), forge.Count, project-level Observability.analytics ([#2176](https://github.com/reliant-labs/forge/pull/2176))
- **skills:** adopt — every entry point is real ([#2170](https://github.com/reliant-labs/forge/pull/2170))
- **observe,obsquery:** Events that are not activity — observe.TrackState, and a project's own user-count rules ([#2180](https://github.com/reliant-labs/forge/pull/2180))
- **web-runtime:** attribution carries referrer host + entry page; setTelemetryOrg ([#2174](https://github.com/reliant-labs/forge/pull/2174))
- **observe:** events carry org + explicit actor, drop PII props, honour a consent source ([#2169](https://github.com/reliant-labs/forge/pull/2169))
- **orm:** capture query shapes under FORGE_QUERY_CAPTURE_DIR ([#2208](https://github.com/reliant-labs/forge/pull/2208))
- **env:** the env output is a public, schema'd API ([#2210](https://github.com/reliant-labs/forge/pull/2210))
- **env:** declare an env with a YAML/JSON document instead of KCL ([#2216](https://github.com/reliant-labs/forge/pull/2216))
- **obs:** built-in AI hub — LLM and workflow dashboards on OTel GenAI spans ([#2226](https://github.com/reliant-labs/forge/pull/2226))
- **deploy:** a database declares its dialect and migrations; several per project ([#2211](https://github.com/reliant-labs/forge/pull/2211))
- **mcp:** hosted account tools for a remote MCP connector, and the connect skill ([#2213](https://github.com/reliant-labs/forge/pull/2213))
- **env:** an env document can declare a cluster workload forge builds ([#2219](https://github.com/reliant-labs/forge/pull/2219))
- **obs:** obs init declares the env as an env document, not in forge.yaml ([#2217](https://github.com/reliant-labs/forge/pull/2217))
- **db:** forge db analyze — empirical migration lock/rewrite analysis ([#2209](https://github.com/reliant-labs/forge/pull/2209))
- **obs:** one rule set for events that are not activity and users who are not counted ([#2206](https://github.com/reliant-labs/forge/pull/2206))

### Changed

- main's Windows and removal-guard reds from #2191, #2192, #2196 and #2199 ([#2205](https://github.com/reliant-labs/forge/pull/2205))
- **merge-tier:** run internal/removalguard in full mode in the merge queue ([#2222](https://github.com/reliant-labs/forge/pull/2222))
- show public demo telemetry in README ([#2221](https://github.com/reliant-labs/forge/pull/2221))
- **cli:** -command-surface-only records a change's own commands; record the surface main shipped unrecorded ([#2229](https://github.com/reliant-labs/forge/pull/2229))
- run Windows -short tests of changed packages in the merge queue ([#2243](https://github.com/reliant-labs/forge/pull/2243))
- **deps:** bump the go-patch group across 1 directory with 3 updates ([#2245](https://github.com/reliant-labs/forge/pull/2245))
- **deps:** bump the go-otel group across 1 directory with 3 updates ([#2246](https://github.com/reliant-labs/forge/pull/2246))
- **deps:** bump the go-minor group across 1 directory with 10 updates ([#2247](https://github.com/reliant-labs/forge/pull/2247))

### Fixed

- **web-runtime:** strip URL query and fragment from browser telemetry before export ([#2191](https://github.com/reliant-labs/forge/pull/2191))
- **deploy:** a successful anonymous deploy no longer reads as a broken one ([#2199](https://github.com/reliant-labs/forge/pull/2199))
- **deploy:** an env forge applies through OnExternal hooks is self-managed, so the control plane records its promotions ([#2196](https://github.com/reliant-labs/forge/pull/2196))
- **ci:** vuln-scan --go scans every Go module of the project, not just the cwd's ([#2192](https://github.com/reliant-labs/forge/pull/2192))
- **mcp:** repair LLM recovery link and unclaimed gateway advice ([#2198](https://github.com/reliant-labs/forge/pull/2198))
- **obs:** don't count users first seen in the data's first week as new when sign-ups aren't reported ([#2203](https://github.com/reliant-labs/forge/pull/2203))
- **graph:** do not require constructors for unreachable role helpers ([#2185](https://github.com/reliant-labs/forge/pull/2185))
- **web-runtime:** strip URL query and fragment from session-replay records ([#2207](https://github.com/reliant-labs/forge/pull/2207))
- **dbtrace:** the query-capture test closes its recorder before TempDir cleanup (Windows main red) ([#2215](https://github.com/reliant-labs/forge/pull/2215))
- **schemagen:** main's guards after #2210 — drop the never-written Schema.Enum; allow the generated schema's Kubernetes PolicyRule sentence ([#2223](https://github.com/reliant-labs/forge/pull/2223))
- **cliev:** the test sink guards hang and status with its mutex (forge main -race red) ([#2225](https://github.com/reliant-labs/forge/pull/2225))
- **devidp:** dev Zitadel moves to v4.20.3, in step with the deployed one ([#2224](https://github.com/reliant-labs/forge/pull/2224))
- **envdoc:** env-document messages name paths with forward slashes on every OS (forge main Windows red) ([#2227](https://github.com/reliant-labs/forge/pull/2227))
- **cli:** --allow-version-skew before the command is refused with the line that works, never handed off misparsed ([#2237](https://github.com/reliant-labs/forge/pull/2237))
- **env:** env status names a port another forge stack holds instead of showing this stack's service up ([#2238](https://github.com/reliant-labs/forge/pull/2238))
- **obs:** dashboards audit stays inside a query budget and reports progress ([#2239](https://github.com/reliant-labs/forge/pull/2239))
- **release:** a web runtime a later commit already released supersedes the commit being released ([#2240](https://github.com/reliant-labs/forge/pull/2240))
- **obs:** obs check judges release health env-wide, and names the --window a late-live release needs ([#2228](https://github.com/reliant-labs/forge/pull/2228))
- **cli:** a missing OpenAPI spec says "no such file" on every OS; chtrace's dial-timeout precondition is deterministic ([#2241](https://github.com/reliant-labs/forge/pull/2241))
- **skills:** the connect skill's Goose bullets no longer read as a buf local plugin ([#2244](https://github.com/reliant-labs/forge/pull/2244))
- **devidp:** wait for a just-created account before signing it in ([#2248](https://github.com/reliant-labs/forge/pull/2248))
- **test:** build scratch modules offline from forge's own requirement list ([#2249](https://github.com/reliant-labs/forge/pull/2249))
- **web-runtime:** warm each test file's module graph in beforeAll, so a cold import never runs against a test's 5s timeout ([#2250](https://github.com/reliant-labs/forge/pull/2250))
- **releasehealth:** a regression needs regressed_issue_min_events events, and issue alerts are judged as their issue ([#2251](https://github.com/reliant-labs/forge/pull/2251))
- **releasehealth:** judge error rate per endpoint against its own baseline, and require error_rate_min_errors errors ([#2252](https://github.com/reliant-labs/forge/pull/2252))

## [v1.6.0] - 2026-11-13

### Added

- **observe:** observe.RequestPurge — delete one subject's product events through the app's own telemetry pipeline ([#2183](https://github.com/reliant-labs/forge/pull/2183))

### Changed

- **readme:** put the no-account deploy, forge mcp and forge start on the first screen ([#2182](https://github.com/reliant-labs/forge/pull/2182))
- **obs:** say low traffic is obs check exit 2 (final for the promotion), and 8 only the --wait timeout ([#2193](https://github.com/reliant-labs/forge/pull/2193))
- **security:** use published vulnerability reporting contact ([#2200](https://github.com/reliant-labs/forge/pull/2200))
- **scaffold:** the auth context test waits for identifyUser instead of racing its effect ([#2202](https://github.com/reliant-labs/forge/pull/2202))

### Fixed

- **cloud:** point CI-token minting at the web app when the control plane requires a person session ([#2184](https://github.com/reliant-labs/forge/pull/2184))
- **env:** run host processes and frontend dev servers in the -C project dir, not the caller's cwd ([#2187](https://github.com/reliant-labs/forge/pull/2187))
- **build:** docker builds default to the host arch, like the project image and ShellBuilds ([#2189](https://github.com/reliant-labs/forge/pull/2189))
- **lint:** a --scope run drops an out-of-scope golangci-lint issue with the lines beneath it ([#2194](https://github.com/reliant-labs/forge/pull/2194))
- **ci:** the Reliant review check fails a PR labelled hold or needs:human ([#2195](https://github.com/reliant-labs/forge/pull/2195))
- **release:** keep Gemini extension version aligned with npm ([#2197](https://github.com/reliant-labs/forge/pull/2197))
- **generate:** restore frontend dependency mutations on failed runs ([#2186](https://github.com/reliant-labs/forge/pull/2186))

## [v1.5.0] - 2026-11-13

### Added

- **kcl:** flux_chart(resources = ...) sizes the Flux controllers, merged per field over forge's defaults ([#2024](https://github.com/reliant-labs/forge/pull/2024))
- **obs:** obs issue shows the body of each bug report an issue groups ([#2043](https://github.com/reliant-labs/forge/pull/2043))
- **skills:** adopt an existing app in any language, in tiers; obs check names missing telemetry ([#2034](https://github.com/reliant-labs/forge/pull/2034))
- **docs:** a generated, evidence-checked Forge benefits registry ([#2027](https://github.com/reliant-labs/forge/pull/2027))
- **sourcemaps:** frontend sourcemaps push --org files without asking the control plane ([#2060](https://github.com/reliant-labs/forge/pull/2060))
- **observability:** an env's default alerts watch the services of every forge project it deploys workloads from ([#2057](https://github.com/reliant-labs/forge/pull/2057))
- **components:** one 32px field style for Input, Textarea, Select, SearchInput and FilterBar ([#2069](https://github.com/reliant-labs/forge/pull/2069))
- **kcl:** forge.Analytics — mode, goals, activation, channels; Funnel.by visitor/person ([#2073](https://github.com/reliant-labs/forge/pull/2073))
- **observability:** a colourful Product usage dashboard, and dashspec sql heatmaps, sparklines, default comparison, section descriptions and palette colours ([#2010](https://github.com/reliant-labs/forge/pull/2010))
- **cli:** forge env floor, deploy --floor, and rollback floors judged before the plan, on every ledger ([#1982](https://github.com/reliant-labs/forge/pull/1982))
- **obs:** --since takes whole days (7d, 1d12h) as well as Go durations ([#2086](https://github.com/reliant-labs/forge/pull/2086))
- **obs:** obs check judges ingress RED when a service has no spans, and browser RUM for frontends ([#2061](https://github.com/reliant-labs/forge/pull/2061))
- **accesstoken:** sourcemaps:write, a registry-only credential for filing source maps ([#2059](https://github.com/reliant-labs/forge/pull/2059))
- **config:** harness: none writes no agent files, and features.orm pins the ORM off like every other feature ([#2094](https://github.com/reliant-labs/forge/pull/2094))
- **memory:** the agent memory describes the project as it is — adopted apps get the forge pieces they use and their own gate ([#2107](https://github.com/reliant-labs/forge/pull/2107))
- **ci:** ci.workflows switches single forge workflows off, and a repo's own same-named workflow is never adopted silently ([#2101](https://github.com/reliant-labs/forge/pull/2101))
- **deploy:** a shared env base — deploy/kcl/base/env.k, envs that hold only their own values, env new that copies just the deltas ([#2115](https://github.com/reliant-labs/forge/pull/2115))
- **observability:** a Releases dashboard a team opens after shipping, and dashspec release_health, promotions and delivery panels ([#2111](https://github.com/reliant-labs/forge/pull/2111))
- **mcp:** Dockerfile.mcp for source-built MCP catalogs, glama.json, Docker usage in docs/mcp.md ([#2093](https://github.com/reliant-labs/forge/pull/2093))
- **deploy:** Workload preStopSeconds drains a server forge did not build before SIGTERM ([#2058](https://github.com/reliant-labs/forge/pull/2058))
- **deploy:** direct apply rolls workloads out in the declared delivery-unit order ([#2127](https://github.com/reliant-labs/forge/pull/2127))
- **ownership:** scaffold.exclude keeps forge out of whole areas; forge project prune --orphans cleans up after a feature pinned off ([#2102](https://github.com/reliant-labs/forge/pull/2102))
- **lint:** lint.lanes switches whole lint lanes off; the verdict names every lane that is off ([#2105](https://github.com/reliant-labs/forge/pull/2105))
- **polyrepo:** import KCL by git pin and build DockerBuild contexts from other repos ([#2108](https://github.com/reliant-labs/forge/pull/2108))
- **release:** release-probe shape, contract constants and probe finding codes ([#2143](https://github.com/reliant-labs/forge/pull/2143))
- **obs:** a thin before window makes obs check inconclusive (exit 2); require_baseline sets the gate ([#2141](https://github.com/reliant-labs/forge/pull/2141))
- **lint:** flag fixed sleeps and wall-clock waits in tests ([#2099](https://github.com/reliant-labs/forge/pull/2099))
- **deploy:** forge.OnExternal runtime binding with argv hooks, and forge env verify ([#2095](https://github.com/reliant-labs/forge/pull/2095))
- **release:** forge release record — record deploys your own CI does ([#2089](https://github.com/reliant-labs/forge/pull/2089))
- **observe:** standard auth events: TrackAuth, trackAuthEvent and identifyUser ([#2065](https://github.com/reliant-labs/forge/pull/2065))
- **mcp:** forge's front door offers it to any repo — benefits scope/adopt/estimate, forge project benefits, MCP benefits tool ([#2083](https://github.com/reliant-labs/forge/pull/2083))
- **deploy:** delivery_policy.required_gates and approval_hook — enforced promotion checks ([#2104](https://github.com/reliant-labs/forge/pull/2104))
- **env:** preview environments — forge env preview create|delete|name, forge env gc, Bundle.preview with an expiry ([#2113](https://github.com/reliant-labs/forge/pull/2113))
- **skills:** adopt becomes "start anywhere" and skill list leads with what applies to a repo with no forge.yaml ([#2087](https://github.com/reliant-labs/forge/pull/2087))
- **obsdash:** built-in Overview, Users, Product and Acquisition dashboards ([#2075](https://github.com/reliant-labs/forge/pull/2075))
- **observe:** a server's own deadline expiring logs at ERROR with deadline=server, and forge obs issues also groups WARN server failures ([#2140](https://github.com/reliant-labs/forge/pull/2140))
- **web-runtime:** page_engaged — engaged time and scroll depth per page view ([#2128](https://github.com/reliant-labs/forge/pull/2128))
- **db:** keep your migration tool — database.migrations hook (goose, atlas, flyway, dbmate, golang-migrate, custom) ([#2097](https://github.com/reliant-labs/forge/pull/2097))
- **project:** `forge project new --in-place --kind app` adopts an app in any language from its Dockerfile and compose file ([#2085](https://github.com/reliant-labs/forge/pull/2085))
- **obsquery:** probe RED from the release prober's metrics, and real-traffic RED, logs and issues that leave probes out ([#2146](https://github.com/reliant-labs/forge/pull/2146))
- **alerts:** hosted static sites record the default uptime alerts ([#2162](https://github.com/reliant-labs/forge/pull/2162))
- **obs:** monitoring for any app — forge obs init, ingest tokens, alert receivers, and forge.yaml envs/monitoring ([#2096](https://github.com/reliant-labs/forge/pull/2096))
- **codegen:** component test helpers accept a block-typed Deps.Config ([#2164](https://github.com/reliant-labs/forge/pull/2164))
- **cli:** forge start prints a 60-line router; the greenfield brief moves to forge start app ([#2173](https://github.com/reliant-labs/forge/pull/2173))
- **observe:** don't count expected stream closes as errors ([#2165](https://github.com/reliant-labs/forge/pull/2165))

### Changed

- **cli:** the rescaffold-every-file test skips the derived descriptor cache ([#2018](https://github.com/reliant-labs/forge/pull/2018))
- **hostinfra:** the real-upstream Zitadel pin test skips when the release download returns a 5xx ([#2019](https://github.com/reliant-labs/forge/pull/2019))
- **templates:** the free static site is one per person, not per org ([#2029](https://github.com/reliant-labs/forge/pull/2029))
- **cli:** TestMain removes its forge-cli-state temp dir after the suite ([#2041](https://github.com/reliant-labs/forge/pull/2041))
- **e2e:** install golangci-lint through install-release-tool, so a release-download 504 cannot fail every shard ([#2021](https://github.com/reliant-labs/forge/pull/2021))
- **pgtest:** remove the flaky TestNew_SucceedsAfterTheSharedServerDies ([#2048](https://github.com/reliant-labs/forge/pull/2048))
- run pkg/obsquery and pkg/alerting's ClickHouse integration tests on main ([#2046](https://github.com/reliant-labs/forge/pull/2046))
- **concepts:** name Kubernetes RBAC as Kubernetes, so the removal guard reads it as pod identity ([#2052](https://github.com/reliant-labs/forge/pull/2052))
- run forge's other container-backed integration tests on main ([#2056](https://github.com/reliant-labs/forge/pull/2056))
- **storage:** drop the flaky entry-count check from the live-build bound test (Windows, flake:removed #2071) ([#2072](https://github.com/reliant-labs/forge/pull/2072))
- **readme:** add a Use as an MCP server section with Cursor and VS Code install badges; npm keywords ([#2080](https://github.com/reliant-labs/forge/pull/2080))
- **release-npm:** publish the MCP registry listing on every npm release ([#2077](https://github.com/reliant-labs/forge/pull/2077))
- **readme:** Codex and Gemini CLI install for the MCP server; gemini-extension.json ([#2092](https://github.com/reliant-labs/forge/pull/2092))
- **e2e:** build each shared scaffolded project once per shard ([#2109](https://github.com/reliant-labs/forge/pull/2109))
- add skills.sh install line for the forge skill ([#2110](https://github.com/reliant-labs/forge/pull/2110))
- bound the Windows job at 45 minutes so a hang cannot hold main's CI for six hours ([#2117](https://github.com/reliant-labs/forge/pull/2117))
- **debug:** TestParseLineSpec's outside-the-project path is absolute on Windows too ([#2119](https://github.com/reliant-labs/forge/pull/2119))
- **serverkit:** wait on events instead of fixed sleeps ([#2122](https://github.com/reliant-labs/forge/pull/2122))
- **orm:** drop dead SQLite paths; run TestDiffDatabase on Postgres ([#2088](https://github.com/reliant-labs/forge/pull/2088))
- **cli:** wait on events instead of fixed sleeps ([#2123](https://github.com/reliant-labs/forge/pull/2123))
- **alerting,orm,middleware:** wait on events instead of fixed sleeps ([#2124](https://github.com/reliant-labs/forge/pull/2124))
- **storage,cliutil:** wait on events instead of fixed sleeps ([#2126](https://github.com/reliant-labs/forge/pull/2126))
- **lease,auth,devidp:** wait on events instead of fixed sleeps ([#2125](https://github.com/reliant-labs/forge/pull/2125))
- **pgtest:** drive the no-response fetch test through the relay, off the port race ([#2144](https://github.com/reliant-labs/forge/pull/2144))
- point forge users at the forge console (forge.reliantlabs.io), not the Reliant app host ([#2167](https://github.com/reliant-labs/forge/pull/2167))
- **skills:** the queued-deploy action URL example points at the forge console ([#2171](https://github.com/reliant-labs/forge/pull/2171))
- **proposals:** product events proposal is superseded by the Events design; say where each point landed ([#2177](https://github.com/reliant-labs/forge/pull/2177))

### Fixed

- **descriptor:** refresh proto metadata in embedded Forge command trees ([#2017](https://github.com/reliant-labs/forge/pull/2017))
- **deploy:** non-Go apps and third-party images deploy on Reliant hosting ([#2016](https://github.com/reliant-labs/forge/pull/2016))
- **pgtest:** retry an embedded boot whose port collision cleared before pgtest re-bound it ([#2020](https://github.com/reliant-labs/forge/pull/2020))
- **env:** a LOCAL env's bundle stays on this machine, so env up no longer fails at RecordBundle ([#2025](https://github.com/reliant-labs/forge/pull/2025))
- **kcl:** a project reached through a symlink is its own root in isolated KCL evaluation ([#2026](https://github.com/reliant-labs/forge/pull/2026))
- **env:** stop a dev stack whose host processes already exited (macOS zombie process groups) ([#2028](https://github.com/reliant-labs/forge/pull/2028))
- **cli:** a test binary that cannot serve protoc-gen-forge registers no self-exec descriptor extractor ([#2030](https://github.com/reliant-labs/forge/pull/2030))
- **db:** forge db query --format csv says on stderr when a cap cut the result ([#2031](https://github.com/reliant-labs/forge/pull/2031))
- **obs:** obs check --wait names the after window's real end, and INCONCLUSIVE says when an env has no request telemetry ([#2033](https://github.com/reliant-labs/forge/pull/2033))
- **db:** migration new --closed-set widens a CHECK NOT VALID and validates it in the next migration ([#2032](https://github.com/reliant-labs/forge/pull/2032))
- **obs:** query --sql --json returns the rows as selected on hosted envs ([#1970](https://github.com/reliant-labs/forge/pull/1970))
- **observe:** a Connect server span that ends canceled-class is not a server error ([#2037](https://github.com/reliant-labs/forge/pull/2037))
- **forgedelegate:** never run a cached clean build for a +dirty forge_version pin ([#2038](https://github.com/reliant-labs/forge/pull/2038))
- **deploy:** forge.ExternalSecret.clusters scopes a declared Secret's preflight to the clusters that read it ([#2039](https://github.com/reliant-labs/forge/pull/2039))
- **generate:** a failed step's summary and error carry its cause ([#2042](https://github.com/reliant-labs/forge/pull/2042))
- **lint:** --slow-tests ignores testing.Testing()-guarded production files, unstarted commands and already-expired dials ([#2045](https://github.com/reliant-labs/forge/pull/2045))
- **cloud:** retry a control-plane call whose connection never set up (dial, DNS, TLS handshake) ([#2040](https://github.com/reliant-labs/forge/pull/2040))
- **ci:** test-budget judges a test whose subtests are t.Parallel by its wall time ([#2044](https://github.com/reliant-labs/forge/pull/2044))
- **graph:** isolate probe config from serving-root process policy ([#2022](https://github.com/reliant-labs/forge/pull/2022))
- **seed:** a nullable composite foreign key is an optional edge; its entity keeps its test factory ([#2035](https://github.com/reliant-labs/forge/pull/2035))
- **obs:** an alert labelled release_health=exclude never judges a release ([#2036](https://github.com/reliant-labs/forge/pull/2036))
- **skills:** adopt no longer re-includes the retired in-checkout ledger (.forge/releases, .forge/promotions) ([#2051](https://github.com/reliant-labs/forge/pull/2051))
- **obs:** obs check judges a retried promotion from when it went live, and never fails a release on another version's findings ([#2050](https://github.com/reliant-labs/forge/pull/2050))
- **observe:** the headers-file smoke compiles again (an external test, so importing pkg/deploy is no cycle) ([#2053](https://github.com/reliant-labs/forge/pull/2053))
- **sourcemaps:** frontend sourcemaps push --project files under that project ([#2055](https://github.com/reliant-labs/forge/pull/2055))
- **test:** the ClickStack contract judges ClickHouse publication by its port, not Compose's host text ([#2062](https://github.com/reliant-labs/forge/pull/2062))
- **migrationlint:** allow stable timestamp defaults ([#2063](https://github.com/reliant-labs/forge/pull/2063))
- **test:** main green again after #2056 and #2063 — e2e fixtures vendor no forge test files, testdocker.Unavailable reports, migration-location fixtures use a volatile default ([#2064](https://github.com/reliant-labs/forge/pull/2064))
- **cli:** project new reports one line per step and keeps child output in a log ([#2066](https://github.com/reliant-labs/forge/pull/2066))
- **cloud:** elevate to a command's declared scope before its first call ([#1966](https://github.com/reliant-labs/forge/pull/1966))
- **test:** cliutil's step-runner tests close their temp files before t.TempDir removes them (Windows, #2066) ([#2074](https://github.com/reliant-labs/forge/pull/2074))
- **debug:** stop never crashes an attached process; debug sessions run, wait and resolve like the dev loop ([#1990](https://github.com/reliant-labs/forge/pull/1990))
- **deploy:** an anonymous --claimable deploy no longer reads managed identity and prints a 403 ([#2082](https://github.com/reliant-labs/forge/pull/2082))
- **deploy:** apply cluster-scoped prerequisites before platform charts ([#2090](https://github.com/reliant-labs/forge/pull/2090))
- **deps:** toolchain go1.27.4 for GO-2026-6859 (net/http MaxBytesReader header race) ([#2091](https://github.com/reliant-labs/forge/pull/2091))
- **devidp:** a failed address proof can no longer revoke a credential a concurrent successful proof installed ([#2098](https://github.com/reliant-labs/forge/pull/2098))
- **mcp:** answer every request already read when stdin closes ([#2100](https://github.com/reliant-labs/forge/pull/2100))
- **components:** give inputs and outline buttons a 3:1 edge in light and dark ([#2106](https://github.com/reliant-labs/forge/pull/2106))
- **deps:** Go toolchain 1.27.4 for GO-2026-6859 ([#2112](https://github.com/reliant-labs/forge/pull/2112))
- **codegen:** retire orphaned legacy command accessor bindings ([#2114](https://github.com/reliant-labs/forge/pull/2114))
- **debug:** an attach dlv refuses fails at once with dlv's reason; e2e runners allow ptrace attach ([#2116](https://github.com/reliant-labs/forge/pull/2116))
- **benefits:** README's benefits line carries no entry count, so two PRs that add a benefit no longer conflict ([#2118](https://github.com/reliant-labs/forge/pull/2118))
- **lint:** in a repo with no forge.yaml, lanes that need a Go module or forge_ro skip with a reason instead of failing ([#2081](https://github.com/reliant-labs/forge/pull/2081))
- **mcp:** the MCP Docker image is tagged forge:mcp, so removalguard stops matching the retired forge-mcp binary ([#2120](https://github.com/reliant-labs/forge/pull/2120))
- **skills:** delivery-units names the Kubernetes support objects instead of "RBAC" ([#2130](https://github.com/reliant-labs/forge/pull/2130))
- **web-runtime:** a failed RPC writes a [browser:error] line with its procedure, code and trace id to the dev log ([#2131](https://github.com/reliant-labs/forge/pull/2131))
- **frontend:** the Next.js dev API proxy outlives the API's deadline, so the browser gets the server's error instead of a bare HTTP 500 ([#2133](https://github.com/reliant-labs/forge/pull/2133))
- **obs:** write the local alerts evaluator's log as JSON so its INFO lines stop showing up as fatal issues ([#2132](https://github.com/reliant-labs/forge/pull/2132))
- **obs:** obs logs --trace reads the trace's own time range, and the table shows each line's cause ([#2139](https://github.com/reliant-labs/forge/pull/2139))
- **db:** honour database.migrations_dir everywhere ([#2084](https://github.com/reliant-labs/forge/pull/2084))
- **obs:** obs trace says how many spans it read instead of calling the rest uninstrumented ([#2137](https://github.com/reliant-labs/forge/pull/2137))
- **ci:** main green again — the migrations_dir probe's go run keeps -trimpath ([#2150](https://github.com/reliant-labs/forge/pull/2150))
- **ci:** main green again: allowlist the exclude-guard and orphans runtime paths, drop a root forge-deploy spelling from a test fixture ([#2145](https://github.com/reliant-labs/forge/pull/2145))
- **codegen:** test factories never redeclare a name the package declares by hand, and a failing owner-aware factory declares FactoryOption ([#2152](https://github.com/reliant-labs/forge/pull/2152))
- **generator:** scaffolds require @reliantlabs/forge-web-runtime ^0.13.11, the first release with identifyUser ([#2154](https://github.com/reliant-labs/forge/pull/2154))
- **ci:** main green again — record prose avoids removed verb spellings; Windows skips name the missing host capability ([#2153](https://github.com/reliant-labs/forge/pull/2153))
- **frontend:** otel_gen.ts identifies the user only when api-base.ts exports apiBase ([#2155](https://github.com/reliant-labs/forge/pull/2155))
- **templates:** the auth context imports the web runtime before react (import/order) ([#2156](https://github.com/reliant-labs/forge/pull/2156))
- **ci:** main green again — preview options are forge-reserved; adopt prose avoids a removed verb spelling ([#2157](https://github.com/reliant-labs/forge/pull/2157))
- **templates:** the auth context and its test render prettier-clean, so a scaffold's first commit passes its hooks ([#2158](https://github.com/reliant-labs/forge/pull/2158))
- **web-runtime:** no session replay is exported after consent is withdrawn ([#2159](https://github.com/reliant-labs/forge/pull/2159))
- **generator:** scaffolds require @reliantlabs/forge-web-runtime ^0.13.12, the first release that exports no replay after consent is withdrawn ([#2160](https://github.com/reliant-labs/forge/pull/2160))
- **web-runtime:** init does not lower an analytics mode raised before it ([#2161](https://github.com/reliant-labs/forge/pull/2161))
- **deploy:** env deploy --claimable adopts a bare Vite or Next.js app, and the first-run fixes behind it ([#2163](https://github.com/reliant-labs/forge/pull/2163))
- **web-runtime:** treat TimeoutError as a benign abort, like AbortError ([#2168](https://github.com/reliant-labs/forge/pull/2168))
- **auth:** serialize login-broker address proofs across replicas with a Postgres lock ([#2166](https://github.com/reliant-labs/forge/pull/2166))
- **scaffold:** the login broker's proof-lock pool is traced (dbtrace.OpenDB) ([#2181](https://github.com/reliant-labs/forge/pull/2181))

## [v1.4.0] - 2026-11-11

### Added

- **orm:** initialize an existing-pool client with a request context ([#1967](https://github.com/reliant-labs/forge/pull/1967))
- **release:** rollback floors — the Floor rule in pkg/release and declared floors captured at the cut ([#1972](https://github.com/reliant-labs/forge/pull/1972))
- **observability:** automatic CRUD product events and a generated Product usage dashboard ([#1965](https://github.com/reliant-labs/forge/pull/1965))
- **dbquery:** authenticate external database TLS with explicit trust ([#1976](https://github.com/reliant-labs/forge/pull/1976))
- **sidebar:** support independent initial group expansion ([#1984](https://github.com/reliant-labs/forge/pull/1984))
- **components:** Status takes a busy prop for in-progress states ([#1985](https://github.com/reliant-labs/forge/pull/1985))
- **web-runtime:** allow per-call scoped mutation invalidation ([#1989](https://github.com/reliant-labs/forge/pull/1989))
- **observability:** enable masked session recording for new browser projects ([#1988](https://github.com/reliant-labs/forge/pull/1988))
- **cli:** group forge's commands under 14 nouns (old spellings keep working) ([#1998](https://github.com/reliant-labs/forge/pull/1998))
- **graphkit:** add opt-in construction rollback ownership ([#1997](https://github.com/reliant-labs/forge/pull/1997))
- **serverkit:** support outer context interceptors and explicit RPC meters ([#2000](https://github.com/reliant-labs/forge/pull/2000))
- **deploy:** env deploy records a snapshot of the environment when the control plane supports it ([#1999](https://github.com/reliant-labs/forge/pull/1999))
- **components:** sidebar_layout groups take defaultOpen / controlled open state ([#2011](https://github.com/reliant-labs/forge/pull/2011))
- **observability:** per-frontend session replay through runtime config ([#1983](https://github.com/reliant-labs/forge/pull/1983))

### Changed

- golangci-lint on changed packages before merge (parallel job) ([#1959](https://github.com/reliant-labs/forge/pull/1959))
- **obsquery:** filter by a materialized EnvId column when present ([#1973](https://github.com/reliant-labs/forge/pull/1973))
- forge benefits catalog ([#1974](https://github.com/reliant-labs/forge/pull/1974))
- **storage:** the build-space test skips on a host short of its reserve, and measures a temp home ([#1992](https://github.com/reliant-labs/forge/pull/1992))
- **env:** assert the PAT file mode only where POSIX modes exist ([#1995](https://github.com/reliant-labs/forge/pull/1995))
- gate slow tests out of the -short tier ([#1981](https://github.com/reliant-labs/forge/pull/1981))
- **hostlaunch:** the outside-tmp_dir case uses a path that is absolute on Windows too ([#1996](https://github.com/reliant-labs/forge/pull/1996))
- forge main is green after #1988 and #1998 (replay default in the hosted-env test; the dev noun in the removal guard) ([#2001](https://github.com/reliant-labs/forge/pull/2001))
- **cli:** platform chart tests stub the CRD bundle fetch instead of downloading from GitHub ([#2003](https://github.com/reliant-labs/forge/pull/2003))
- **generator:** TestHookRuntimeExportFloor derives its newer-consumer case from the published range ([#2004](https://github.com/reliant-labs/forge/pull/2004))
- **fluxdelivery:** the flux-operator oracle skips when GitHub's release download is down ([#2006](https://github.com/reliant-labs/forge/pull/2006))
- **hostinfra:** engine start tests skip when the release download is down; a 5xx is marked unavailable ([#2007](https://github.com/reliant-labs/forge/pull/2007))

### Fixed

- **obsquery:** insert LatestVersions test spans at full precision ([#1961](https://github.com/reliant-labs/forge/pull/1961))
- **obs:** tag ClickHouse connection failures apart from query deadlines ([#1963](https://github.com/reliant-labs/forge/pull/1963))
- **cli:** keep codegen tool diagnostics off JSON stdout ([#1964](https://github.com/reliant-labs/forge/pull/1964))
- **obsquery:** judge ServiceAnomaly on whole past weeks, with a baseline as wide at every alignment ([#1962](https://github.com/reliant-labs/forge/pull/1962))
- **sidebar:** make mobile navigation an accessible modal drawer ([#1971](https://github.com/reliant-labs/forge/pull/1971))
- **frontend:** exclude browser log URLs from Next access logging ([#1969](https://github.com/reliant-labs/forge/pull/1969))
- **components:** the sidebar drawer closes on a link through a native listener, so a scaffold's lint passes ([#1978](https://github.com/reliant-labs/forge/pull/1978))
- **cli:** every project command runs the forge version the project pins ([#1975](https://github.com/reliant-labs/forge/pull/1975))
- **modal:** preserve external dialog overlay compatibility ([#1980](https://github.com/reliant-labs/forge/pull/1980))
- **modal:** settle nested legacy scroll cleanup after passive effects ([#1986](https://github.com/reliant-labs/forge/pull/1986))
- **components:** the modal reads its dialog ancestors from a ref, so a scaffold's lint has no exhaustive-deps warning ([#1991](https://github.com/reliant-labs/forge/pull/1991))
- **env:** stopping a dev stack also stops the processes its runners detached ([#1979](https://github.com/reliant-labs/forge/pull/1979))
- **components:** useModalDialog lives in its own module, so a scaffold's lint has no fast-refresh warning ([#1993](https://github.com/reliant-labs/forge/pull/1993))
- **env:** bring a fresh checkout's dev stack up (air tmp_dir, shared IdP PAT, compose clone owner) ([#1977](https://github.com/reliant-labs/forge/pull/1977))
- **env:** never signal a process group whose leader can't be re-verified ([#1994](https://github.com/reliant-labs/forge/pull/1994))
- **test:** tripwire reaper keys ownership on a lock, not a PID, so sandboxes sharing /tmp stop deleting each other's dirs ([#2012](https://github.com/reliant-labs/forge/pull/2012))
- **roots:** preserve released underscore command paths ([#2013](https://github.com/reliant-labs/forge/pull/2013))
- **components:** useModalDialog wraps Tab and keeps an empty panel focused ([#2015](https://github.com/reliant-labs/forge/pull/2015))

## [v1.3.0] - 2026-11-09

### Added

- **storage:** storage:read scope, bucket shape and blobstore listing for the storage browser ([#1899](https://github.com/reliant-labs/forge/pull/1899))
- **web-runtime:** interaction() spans for user-perceived operations ([#1926](https://github.com/reliant-labs/forge/pull/1926))
- **release:** deploy:config:read scope and one shared secret rule ([#1901](https://github.com/reliant-labs/forge/pull/1901))
- **env:** ship a dev stack's telemetry to the hosted store (dev_telemetry, per-instance tokens) ([#1931](https://github.com/reliant-labs/forge/pull/1931))
- **env:** record per-phase timings for env up ([#1939](https://github.com/reliant-labs/forge/pull/1939))
- **obs:** query a dev instance on the hosted store (--instance, scope.instance) ([#1930](https://github.com/reliant-labs/forge/pull/1930))
- **build:** skip a ShellBuild whose declared inputs are unchanged ([#1935](https://github.com/reliant-labs/forge/pull/1935))

### Changed

- **pgtest:** replace the killed-holder lease test with one that awaits the release (flake #1936) ([#1937](https://github.com/reliant-labs/forge/pull/1937))
- **e2e:** drop TestE2EFluxDeliverySelfHosted's timing-dependent no-wait status assertion (flake #1944) ([#1945](https://github.com/reliant-labs/forge/pull/1945))
- install Task, buf and KCL from a per-version cache, with retries and an API fallback on a miss ([#1957](https://github.com/reliant-labs/forge/pull/1957))
- **obsquery:** select the trace page before computing its per-trace columns ([#1960](https://github.com/reliant-labs/forge/pull/1960))

### Fixed

- **pgtest:** track shared-server users with file leases, not PIDs (they cross PID namespaces) ([#1918](https://github.com/reliant-labs/forge/pull/1918))
- **pgtest:** the no-lease attach test clears a lease an earlier test left ([#1925](https://github.com/reliant-labs/forge/pull/1925))
- **components:** popover calls its render props from a child component, so every fresh scaffold lints clean again ([#1924](https://github.com/reliant-labs/forge/pull/1924))
- **pgtest:** retry embedded boot on confirmed port collisions ([#1922](https://github.com/reliant-labs/forge/pull/1922))
- **cluster:** diagnose a k3d API answering with another cluster's certificate instead of waiting it out ([#1928](https://github.com/reliant-labs/forge/pull/1928))
- **up:** judge cluster workload readiness by live pods, not replaced terminal ones ([#1927](https://github.com/reliant-labs/forge/pull/1927))
- **storage:** forge generate's own output and env up's config.js no longer hold a worktree from the reaper ([#1929](https://github.com/reliant-labs/forge/pull/1929))
- **pgtest:** the reaper-process snapshot test proves its directory listing is non-empty, so main's vacuous-test guard is green again ([#1933](https://github.com/reliant-labs/forge/pull/1933))
- **pgtest:** confirm a boot-port collision by Winsock's WSAEADDRINUSE too, so Windows retries instead of failing ([#1934](https://github.com/reliant-labs/forge/pull/1934))
- **env:** forge main's Lint job is green again after dev_telemetry (#1931) ([#1938](https://github.com/reliant-labs/forge/pull/1938))
- **env:** the dev_telemetry token-file mode assertions skip Windows, which has no POSIX permission bits ([#1941](https://github.com/reliant-labs/forge/pull/1941))
- **obs:** forge main's Lint job is green again after #1930 (nestif in defaultObsDeps) ([#1946](https://github.com/reliant-labs/forge/pull/1946))
- **env:** devtelemetry's record-mode assertion skips Windows, which has no POSIX permission bits ([#1948](https://github.com/reliant-labs/forge/pull/1948))
- **env:** container-free dev stacks with dev_telemetry and an optional control plane ([#1950](https://github.com/reliant-labs/forge/pull/1950))
- **cli:** writeEnvBundle under funlen again (main red on Lint at 88cb28c2f) ([#1951](https://github.com/reliant-labs/forge/pull/1951))
- **buildtarget:** the directory-symlink walk under nestif again (main red on Lint at 9d7a18b2c) ([#1952](https://github.com/reliant-labs/forge/pull/1952))
- **frontend:** the dev /\_otel token proxy forwards only OTLP ingest POSTs, bounded ([#1953](https://github.com/reliant-labs/forge/pull/1953))
- **buildtarget:** the fingerprint's executable-bit assertion skips Windows, which has none (main red on Windows) ([#1955](https://github.com/reliant-labs/forge/pull/1955))
- **pgtest:** a create that cannot connect to a dead shared server re-attaches instead of failing ([#1954](https://github.com/reliant-labs/forge/pull/1954))
- **npmoverlay:** hide published versions above the checkout's, so the smoke installs the runtime under test (main red on e2e scaffold) ([#1956](https://github.com/reliant-labs/forge/pull/1956))
- **web-runtime:** the dev /\_otel proxy only forwards same-origin callers, with an allowlisted header set ([#1958](https://github.com/reliant-labs/forge/pull/1958))

## [v1.2.0] - 2026-11-08

### Added

- **frontend:** generated mocks for every proto service — deterministic, schema-valid defaults per RPC, typed mockService overrides ([#1874](https://github.com/reliant-labs/forge/pull/1874))
- **data:** add read-only database browsing and external database routes ([#1877](https://github.com/reliant-labs/forge/pull/1877))
- **skills:** llm skill — workflow vs inline model calls, official Go clients, gateway errors ([#1873](https://github.com/reliant-labs/forge/pull/1873))
- **hooks:** <svc>Mutations(queryClient).<rpc>(req) — generated writes for code outside React ([#1885](https://github.com/reliant-labs/forge/pull/1885))
- **dev:** coordinate local startup dependencies and chart prerequisites ([#1886](https://github.com/reliant-labs/forge/pull/1886))
- **generate:** support input hooks and require compatible web runtime ([#1894](https://github.com/reliant-labs/forge/pull/1894))
- **templates:** live password checklist and a polished auth UI on every sign-in screen ([#1872](https://github.com/reliant-labs/forge/pull/1872))
- **console:** identity-subject marker, dashboard row links and saved browse views ([#1900](https://github.com/reliant-labs/forge/pull/1900))
- **scaffold:** header user menu shows who is signed in — name/email/avatar from userinfo, theme inside a WAI-ARIA menu (stacked on #1821) ([#1871](https://github.com/reliant-labs/forge/pull/1871))
- **env:** forge env delete --id and a preview of what goes (id, project, deployments, bound domains); forge env list --orphaned ([#1888](https://github.com/reliant-labs/forge/pull/1888))

### Changed

- **deps:** bump the go-minor group across 1 directory with 3 updates ([#1903](https://github.com/reliant-labs/forge/pull/1903))
- **deps:** bump the go-patch group across 1 directory with 11 updates ([#1902](https://github.com/reliant-labs/forge/pull/1902))
- **generate:** the harness step reads local interfaces' embeds through its one shared resolver ([#1904](https://github.com/reliant-labs/forge/pull/1904))
- **generate:** the composition graph reads its packages' dependencies from export data ([#1905](https://github.com/reliant-labs/forge/pull/1905))
- **pkg/approval:** remove out-of-scope package (#1753) ([#1880](https://github.com/reliant-labs/forge/pull/1880))
- **skill:** read the embedded skill listing once per process ([#1909](https://github.com/reliant-labs/forge/pull/1909))
- **migration:** allocate a version without git lookups when the directory is not in a repository ([#1910](https://github.com/reliant-labs/forge/pull/1910))
- **pkg/approval:** mark every exported identifier deprecated (frozen until v2) ([#1911](https://github.com/reliant-labs/forge/pull/1911))

### Fixed

- three flakes on main — a declared Flux waits for its FluxInstance, an inherited KCL_FILE_SCOPE no longer misses the generate cache, docker picks smoke-test host ports ([#1869](https://github.com/reliant-labs/forge/pull/1869))
- **env build:** refuse an unpushed hosted site before recording the env on the control plane ([#1876](https://github.com/reliant-labs/forge/pull/1876))
- **env up:** mint empty generated-secret slots; generate dev seed-user passwords; seed-user failure no longer kills dev identity ([#1875](https://github.com/reliant-labs/forge/pull/1875))
- **ci:** green forge main after #1874/#1876 — allow protobuf Value's oneof case in the mock generator; split newEnvBuildCmd under funlen ([#1879](https://github.com/reliant-labs/forge/pull/1879))
- **cli:** version hand-off and render warnings never write stdout; env config --json carries the document alone ([#1881](https://github.com/reliant-labs/forge/pull/1881))
- **upgrade:** add only scaffold-once files new across the range; offer the rest ([#1882](https://github.com/reliant-labs/forge/pull/1882))
- **orm:** keep forge libraries' tables off the ORM; refuse an entity-name collision while planning ([#1883](https://github.com/reliant-labs/forge/pull/1883))
- **upgrade:** report each lint finding as one needs_human item with its file:line and fix ([#1889](https://github.com/reliant-labs/forge/pull/1889))
- **ci:** the review check reads the bot's evidence re-review as the head's verdict ([#1890](https://github.com/reliant-labs/forge/pull/1890))
- **frontend:** otel_gen.ts reads per-environment telemetry values from runtime config only ([#1884](https://github.com/reliant-labs/forge/pull/1884))
- **ci:** the forge-deploy action keeps a failed deploy's evidence ([#1891](https://github.com/reliant-labs/forge/pull/1891))
- **orm:** keep a library table's existing store, deprecated, until the next major ([#1892](https://github.com/reliant-labs/forge/pull/1892))
- **ci:** green forge main after #1886 — render-contract goldens carry startup_after; split chart prerequisites out of applyRenderedNoWait; drop a dead assignment; close test files before TempDir cleanup on Windows ([#1893](https://github.com/reliant-labs/forge/pull/1893))
- **ci:** green forge main after #1892 — the library-table check leaves the entity loop as a helper (nestif) ([#1897](https://github.com/reliant-labs/forge/pull/1897))
- **pgtest:** replace a shared server whose data directory was deleted under it; the reaper never removes a live postmaster's dir ([#1906](https://github.com/reliant-labs/forge/pull/1906))
- **web-runtime:** mock defaults keep echoed values and oneof cases within the response's rules; unbuildable patterns throw ([#1878](https://github.com/reliant-labs/forge/pull/1878))
- **lint:** contract lane stops at nested Go modules (missing go.sum entry from tools/<mod>) ([#1908](https://github.com/reliant-labs/forge/pull/1908))
- **apigate:** fail a pull request whose API-BREAK: line has no break behind it ([#1912](https://github.com/reliant-labs/forge/pull/1912))
- **release:** semver-next honours a reviewed API-BREAK-RETRACTED line for one sha (in sync with control-plane #2167) ([#1913](https://github.com/reliant-labs/forge/pull/1913))
- **crud:** reject ordered list overflow instead of hiding additional rows ([#1914](https://github.com/reliant-labs/forge/pull/1914))
- **lint:** recognize local inert settings in dependency collections ([#1916](https://github.com/reliant-labs/forge/pull/1916))
- **scaffold:** include named timezone data in runtime images ([#1915](https://github.com/reliant-labs/forge/pull/1915))
- **generate:** a failed dependency load aborts generate instead of sweeping emitter outputs as stale ([#1917](https://github.com/reliant-labs/forge/pull/1917))

## [v1.1.0] - 2026-11-06

### Added

- **web-runtime/mock-transport:** mocks for production demos — app-chosen scenario, passthrough "first" with fallback, read-only guard ([#1798](https://github.com/reliant-labs/forge/pull/1798))
- **release:** compute the version from PR titles (feat → minor, else patch); refuse a breaking change ([#1800](https://github.com/reliant-labs/forge/pull/1800))
- **ci:** an incompatible pkg/ API or proto change fails unless the owner accepted it ([#1801](https://github.com/reliant-labs/forge/pull/1801))
- **auth:** API-key claims carry an unforgeable Claims.Credential ([#1803](https://github.com/reliant-labs/forge/pull/1803))
- **obsquery:** PanelRefQuery and DecodePanelResult run a shipped dashboard panel by id ([#1806](https://github.com/reliant-labs/forge/pull/1806))
- **crud:** List request fields can declare range and prefix filters ([#1804](https://github.com/reliant-labs/forge/pull/1804))
- **accesstoken:** inbox and approvals scopes ([#1808](https://github.com/reliant-labs/forge/pull/1808))
- **topology:** forge/pkg/topology — one public assembly for the env status topology report ([#1810](https://github.com/reliant-labs/forge/pull/1810))
- **bundle:** seal the declared-env catalog into released hosted bundles; shape placement fields ([#1811](https://github.com/reliant-labs/forge/pull/1811))
- **identity:** sign-in v2 convergence (owners, IdPs, HTTP/none mail, OTP-email, LOGIN_POLICY) and a Mailpit host engine ([#1816](https://github.com/reliant-labs/forge/pull/1816))
- **identity:** v2 sign-in KCL contract — owners, signup modes, passkeys, magic links, Google/GitHub, mail, and the optional login_policy output ([#1817](https://github.com/reliant-labs/forge/pull/1817))
- **devidentity:** identity v2 dev parity — Mailpit mail, owner invites, sign-in policy, social, LOGIN_POLICY ([#1818](https://github.com/reliant-labs/forge/pull/1818))
- **crud:** a List filters a Timestamp by equality ([#1820](https://github.com/reliant-labs/forge/pull/1820))
- **deploy:** a cron Workload declares its Job history limits and finished-Job TTL ([#1830](https://github.com/reliant-labs/forge/pull/1830))
- **frontend:** browser session replay can be switched on per environment with the OTEL_REPLAY runtime config key ([#1852](https://github.com/reliant-labs/forge/pull/1852))
- **env:** forge env delete removes a hosted env no longer declared under deploy/kcl ([#1842](https://github.com/reliant-labs/forge/pull/1842))

### Changed

- **notes:** forge is semver at major 1; deprecate, never break ([#1802](https://github.com/reliant-labs/forge/pull/1802))
- **upgrade:** compatibility policy in the upgrade skill; a major's contract is its playbooks ([#1807](https://github.com/reliant-labs/forge/pull/1807))
- **generate:** skip go mod tidy and the validate build when their inputs are what their last run left; overlap a cached no-op's git reads ([#1812](https://github.com/reliant-labs/forge/pull/1812))
- **naming:** say platform-api, not admin-server, in comments and skill text ([#1825](https://github.com/reliant-labs/forge/pull/1825))
- **lint:** load only the scoped packages under --scope ([#1837](https://github.com/reliant-labs/forge/pull/1837))
- **skills:** .forge/hosted-projects.json is a file forge writes; allowlist the lifecycle skill's reference ([#1866](https://github.com/reliant-labs/forge/pull/1866))

### Fixed

- **auth:** the login broker's password-policy route is quiet on a hosted identity instance ([#1809](https://github.com/reliant-labs/forge/pull/1809))
- **release:** keep set F's v1.0.16 lint row and upgrade playbook keyed to v1.0.16 ([#1805](https://github.com/reliant-labs/forge/pull/1805))
- **release:** sync semver-next.sh and check-compat.sh with reliant's and control-plane's ([#1814](https://github.com/reliant-labs/forge/pull/1814))
- **crud:** appended owner-scoped shims reuse the file's owner resolver ([#1819](https://github.com/reliant-labs/forge/pull/1819))
- **frontend:** the sign-in screen's returnTo can no longer send someone to another site ([#1822](https://github.com/reliant-labs/forge/pull/1822))
- **orm:** address tables outside public schema-qualified in the generated store ([#1823](https://github.com/reliant-labs/forge/pull/1823))
- **codegen:** the composition graph's type load retries a module download that failed in transport ([#1824](https://github.com/reliant-labs/forge/pull/1824))
- **generate:** a file edited while KCL renders is no longer reverted to HEAD ([#1799](https://github.com/reliant-labs/forge/pull/1799))
- **web-runtime:** drop the FCP and LCP of a page loaded in the background ([#1828](https://github.com/reliant-labs/forge/pull/1828))
- **scaffold:** a server or binary that exits on a runtime error prints the error, not its whole flag list ([#1831](https://github.com/reliant-labs/forge/pull/1831))
- **ci:** make main's push CI green again ([#1832](https://github.com/reliant-labs/forge/pull/1832))
- **obsquery:** trace filters next to a service filter, the Workload filter on spans, and a RED summary that fits the gateway budget ([#1829](https://github.com/reliant-labs/forge/pull/1829))
- **profiles:** read the live heap and goroutines as each instance's newest snapshot, not a sum over the range ([#1833](https://github.com/reliant-labs/forge/pull/1833))
- **serverkit:** retry a Parse PgBouncer refused for a reused prepared statement name ([#1836](https://github.com/reliant-labs/forge/pull/1836))
- **domain:** forge domain ls and show report a binding's HSTS includeSubDomains flag ([#1838](https://github.com/reliant-labs/forge/pull/1838))
- **cluster:** a fresh cluster waits for its API and nodes before the host-gateway DNS step ([#1841](https://github.com/reliant-labs/forge/pull/1841))
- **frontend:** scaffolded browser frontends refuse framing by another origin (public/\_headers) ([#1840](https://github.com/reliant-labs/forge/pull/1840))
- **generate:** generate renders the same middleware_gen.go as scaffold (WithMethodIDs kept for relative component dirs) ([#1844](https://github.com/reliant-labs/forge/pull/1844))
- **generate:** a dev build bridged to its web-runtime no longer fails generate on a not-yet-published runtime range ([#1845](https://github.com/reliant-labs/forge/pull/1845))
- **lint:** run forgeconv-allocate-port-spacing, and grade forgeconv-contract-names as its real name ([#1846](https://github.com/reliant-labs/forge/pull/1846))
- **lint:** forge-exclude-contract-outbound-io no longer counts pure pgx calls as database I/O ([#1847](https://github.com/reliant-labs/forge/pull/1847))
- **db:** migration rebase --all-pending re-versions branch migrations below a merged head ([#1849](https://github.com/reliant-labs/forge/pull/1849))
- **scaffold:** the Next.js eslint config registers @typescript-eslint once, so a typescript-eslint bump cannot break lint ([#1850](https://github.com/reliant-labs/forge/pull/1850))
- **orm:** audit_log guidance keeps forge/pkg/audit's table off the ORM; an entity-name collision names both fixes ([#1848](https://github.com/reliant-labs/forge/pull/1848))
- **components:** modal follows the visual viewport, so a sheet's footer stays above the software keyboard ([#1851](https://github.com/reliant-labs/forge/pull/1851))
- **obs:** the release lookup on obs trace and db query reads the stamped env target instead of rendering KCL twice ([#1853](https://github.com/reliant-labs/forge/pull/1853))
- **deploy:** `env deploy --json` stdout carries only the JSON document, on a first run too ([#1857](https://github.com/reliant-labs/forge/pull/1857))
- **deploy:** the Docker preflight waits for a healthy daemon on a loaded machine, and FORGE_DOCKER_PREFLIGHT_TIMEOUT overrides it ([#1858](https://github.com/reliant-labs/forge/pull/1858))
- **upgrade:** a static site is not compared against the app frontend's templates ([#1854](https://github.com/reliant-labs/forge/pull/1854))
- **release:** the release bookkeeping PR goes through pr-review; release-forge.sh never arms auto-merge ([#1855](https://github.com/reliant-labs/forge/pull/1855))
- **version:** "same forge" compares the commit a version names, not the string (release reuse, KCL import skew, pin hand-off) ([#1839](https://github.com/reliant-labs/forge/pull/1839))
- **deploy:** --live-diff names the one object kubectl cannot diff client-side instead of hiding the whole cluster's diff ([#1860](https://github.com/reliant-labs/forge/pull/1860))
- **deploy:** the preflight arch gate reads Docker schema 2 images from the registry, and names an unreadable manifest's media type ([#1859](https://github.com/reliant-labs/forge/pull/1859))
- **db:** forge db query allows EXPLAIN ANALYZE over a WITH, TABLE or VALUES read ([#1843](https://github.com/reliant-labs/forge/pull/1843))
- **cli:** main lint green — check io.WriteString, split runGeneratePipelineFlags ([#1861](https://github.com/reliant-labs/forge/pull/1861))
- **devstack:** a relative project dir on the primary checkout resolves to the default stack ([#1863](https://github.com/reliant-labs/forge/pull/1863))
- **ci:** turn main green — vuln bumps, a race, a dead-skip false positive, lint, Windows goldens, two flakes ([#1835](https://github.com/reliant-labs/forge/pull/1835))
- **lint:** allocate-port-spacing reports slash paths on Windows; split collectConventionFindings ([#1864](https://github.com/reliant-labs/forge/pull/1864))
- **merge:** a service catalog both branches changed keeps this side for `forge generate`, unless a side disowned it ([#1865](https://github.com/reliant-labs/forge/pull/1865))
- **deploy:** a preview (--plan-only, --plan, --dry-run, --explain) can never write to a cluster ([#1856](https://github.com/reliant-labs/forge/pull/1856))
- **cli:** group the internal/cluster import goimports' way in four files (main lint red from #1856) ([#1867](https://github.com/reliant-labs/forge/pull/1867))

## [v1.0.16] - 2026-11-05

### Added

- **release:** every forge release publishes @reliantlabs/forge-web-runtime, with a computed version ([#1723](https://github.com/reliant-labs/forge/pull/1723))
- **deploy:** a mixed env's deploy records the cluster-rollout gate before its hosted stage, and the rollout wait judges StatefulSets and DaemonSets ([#1725](https://github.com/reliant-labs/forge/pull/1725))
- **obsquery:** Workloads.LatestVersions, the version each workload reported last ([#1726](https://github.com/reliant-labs/forge/pull/1726))
- **login:** forge login asks for a human identity (credential_kind=human) ([#1731](https://github.com/reliant-labs/forge/pull/1731))
- **obs:** obs check --early-pass passes a clean, rolled-out release before the window ends ([#1735](https://github.com/reliant-labs/forge/pull/1735))
- **dashspec:** toggle filters, bound to sql panels as a Bool parameter ([#1746](https://github.com/reliant-labs/forge/pull/1746))
- **blobstore:** presigned object storage over the S3 API (pkg/blobstore) ([#1745](https://github.com/reliant-labs/forge/pull/1745))
- **components:** markdown_editor, calendar, upload_dropzone, time_series_chart, cohort_grid ([#1747](https://github.com/reliant-labs/forge/pull/1747))
- **workers:** cron workers fire each tick on one replica by default (pkg/cronkit) ([#1749](https://github.com/reliant-labs/forge/pull/1749))
- **kcl:** forge.Bucket / forge.BucketRef, MinIO as dev object storage, storage/blobstore skill ([#1750](https://github.com/reliant-labs/forge/pull/1750))
- **migratekit:** every run creates forge_ro NOLOGIN, so its grants converge on a database forge does not run ([#1752](https://github.com/reliant-labs/forge/pull/1752))
- **pkg/approval:** pending items that wait for a person, expire, and hand off once ([#1753](https://github.com/reliant-labs/forge/pull/1753))
- **scaffold:** forge:owner works at birth — a proto field marker, read-only owners, self-owned tables ([#1760](https://github.com/reliant-labs/forge/pull/1760))
- **auth:** Claims.Email is filled from the issuer's userinfo when a managed identity's token carries none ([#1762](https://github.com/reliant-labs/forge/pull/1762))
- **hosted:** forge.Bucket on OnHosted publishes a ManagedBucket; hosted workloads read it via bucketRef (stacked on #1750) ([#1751](https://github.com/reliant-labs/forge/pull/1751))
- **release:** resume a cut interrupted between its pushes and its record ([#1740](https://github.com/reliant-labs/forge/pull/1740))
- **scaffold:** entity birth maps google.protobuf.Struct, ListValue and Value to JSONB ([#1755](https://github.com/reliant-labs/forge/pull/1755))
- **codegen:** create-request factories seed FK parents under the caller's owner (FactoryOwner) ([#1766](https://github.com/reliant-labs/forge/pull/1766))
- **auth:** a DB-backed enrich seam is an ordinary component the graph wires into the auth interceptor ([#1765](https://github.com/reliant-labs/forge/pull/1765))
- **accesstoken:** runs and triggers scopes + RequireScope ([#1757](https://github.com/reliant-labs/forge/pull/1757))
- **obsquery:** sessions and traces name their client and builds; filter by browser, OS, device and version ([#1710](https://github.com/reliant-labs/forge/pull/1710))
- **cloud:** name forge's release, platform and agent harness on every control-plane call ([#1771](https://github.com/reliant-labs/forge/pull/1771))
- **scaffold:** "Built with ❤️ using Forge" footer credit in new apps ([#1772](https://github.com/reliant-labs/forge/pull/1772))
- **mcp:** deploy_claimable, deploy_status and explain_error tools; zero-install npx listing ([#1775](https://github.com/reliant-labs/forge/pull/1775))
- **kcl:** forge.LLM + forge.llm_env(), Reliant's LLM gateway for hosted apps; skill deploy/llm ([#1770](https://github.com/reliant-labs/forge/pull/1770))
- **frontend:** generated hooks mark rpcs whose handler is still forge's Unimplemented stub ([#1787](https://github.com/reliant-labs/forge/pull/1787))

### Changed

- **e2e:** two main-red e2e guards judge what forge controls (testing import by module; flux kubeconfig by this test's context) ([#1720](https://github.com/reliant-labs/forge/pull/1720))
- **serverkit:** a deterministic boot-progress log test, driven tick by tick (replaces the flake deleted in #1632) ([#1736](https://github.com/reliant-labs/forge/pull/1736))
- **generate:** a deterministic interrupt-rollback test; the run's interrupt source is a seam (replaces the flake deleted in #1632) ([#1738](https://github.com/reliant-labs/forge/pull/1738))
- **templates:** every forge command a scaffold template runs exists in the release a checkout-built forge pins ([#1748](https://github.com/reliant-labs/forge/pull/1748))
- **generate:** one KCL evaluation per env per input state, and the env walks run concurrently ([#1763](https://github.com/reliant-labs/forge/pull/1763))
- **proposals:** move four open design notes out of the issue tracker ([#1734](https://github.com/reliant-labs/forge/pull/1734))
- **skills:** split deploy into a router plus deploy/model, deploy/build and deploy/release ([#1781](https://github.com/reliant-labs/forge/pull/1781))
- **skills:** split frontend-runtime into a router plus five sub-skills ([#1783](https://github.com/reliant-labs/forge/pull/1783))
- **skills:** split db into a router plus db/birth, db/constraints and db/generated-orm ([#1785](https://github.com/reliant-labs/forge/pull/1785))
- **skills:** warn when a shipped skill passes 85% of its size cap ([#1791](https://github.com/reliant-labs/forge/pull/1791))
- **skills:** split the forge entry skill into a router plus greenfield and authoring ([#1784](https://github.com/reliant-labs/forge/pull/1784))
- **skills:** split frontend into a router plus four sub-skills ([#1789](https://github.com/reliant-labs/forge/pull/1789))
- **skills:** split db/seeding into a router plus db/seeding/vocab and db/seeding/constraints ([#1790](https://github.com/reliant-labs/forge/pull/1790))

### Fixed

- **deploy:** forge's apply converges every object to its declaration — fields a kubectl hand edit or no owner left behind are removed ([#1721](https://github.com/reliant-labs/forge/pull/1721))
- **cluster:** field-ownership fixtures and docs name no removed knob (main red since #1721) ([#1729](https://github.com/reliant-labs/forge/pull/1729))
- **obs:** ServiceSilent counts every call a service serves, not only the project's own rpcs ([#1730](https://github.com/reliant-labs/forge/pull/1730))
- **obs:** a client-cancelled request is not a server error in error_rate or any error count ([#1733](https://github.com/reliant-labs/forge/pull/1733))
- **mocks:** a referenced table's fixtures are all its dataset rows, so two branches adding children of one parent merge with plain git ([#1739](https://github.com/reliant-labs/forge/pull/1739))
- **scaffold:** a hand-started handler directory gets its missing service.go, and nothing in it is overwritten ([#1742](https://github.com/reliant-labs/forge/pull/1742))
- **deploy:** a Secret declared through stringData is converged after one apply, not rewritten on every deploy ([#1743](https://github.com/reliant-labs/forge/pull/1743))
- **obs:** dashboards audit lists by the ledger's project name, not the hosted project id ([#1741](https://github.com/reliant-labs/forge/pull/1741))
- **config-check:** a fresh project's migration job answers the boot config check, so its first push is not refused ([#1737](https://github.com/reliant-labs/forge/pull/1737))
- **obs:** obs check judges p95 per endpoint, so a deploy's own polling cannot read as a latency regression ([#1732](https://github.com/reliant-labs/forge/pull/1732))
- **svcerr:** the scaffolded lifecycle test reads a handler's code with svcerr.Code, so a bare svcerr kind is not Unknown ([#1754](https://github.com/reliant-labs/forge/pull/1754))
- **scaffold:** refuse a CRUD-named rpc with no table before phase 1, in --dry-run too ([#1758](https://github.com/reliant-labs/forge/pull/1758))
- **env:** forge env up tears its stack down on every exit when it holds; --watch is how agents hold it without a TTY ([#1759](https://github.com/reliant-labs/forge/pull/1759))
- **obs:** ServiceSilent pages only for a service that is steady, not one that is often this quiet ([#1722](https://github.com/reliant-labs/forge/pull/1722))
- **ci:** judge every pull request for committed binaries, without file(1) ([#1744](https://github.com/reliant-labs/forge/pull/1744))
- **upgrade:** a site with no go.mod gets no Go project files ([#1695](https://github.com/reliant-labs/forge/pull/1695))
- **auth:** scaffolded login broker serves public sign-up only in development unless auth_self_signup opts in ([#1764](https://github.com/reliant-labs/forge/pull/1764))
- **crud:** a client update_mask can no longer write a forge:immutable or wire-less column ([#1767](https://github.com/reliant-labs/forge/pull/1767))
- **seed:** a composite foreign key beside a single-column one seeds from one parent row ([#1756](https://github.com/reliant-labs/forge/pull/1756))
- **codegen:** a self-owned create factory with no parents declares no unused owner ([#1768](https://github.com/reliant-labs/forge/pull/1768))
- **hooks:** the scaffolded pre-push hook lints only what the push changes ([#1761](https://github.com/reliant-labs/forge/pull/1761))
- **removalguard:** the tenancy entry matches the removed feature's identifiers, not the word "tenant" ([#1769](https://github.com/reliant-labs/forge/pull/1769))
- **graph:** a cron worker is supervised through Start, not its per-tick Run ([#1774](https://github.com/reliant-labs/forge/pull/1774))
- **lint:** green main's golangci-lint — runBuild under funlen, goimports grouping in a scaffold test ([#1776](https://github.com/reliant-labs/forge/pull/1776))
- **cronkit:** replicas that create the claims table at once no longer fail a claim ([#1778](https://github.com/reliant-labs/forge/pull/1778))
- **ci:** green main after #1775 — revive context-first in an MCP test helper; the removal guard no longer matches the live forge mcp command ([#1779](https://github.com/reliant-labs/forge/pull/1779))
- **component:** install finds the project's frontend without --dir ([#1780](https://github.com/reliant-labs/forge/pull/1780))
- **components:** kanban_board embeds in a page and moves cards; funnel_chart draws with theme tokens ([#1782](https://github.com/reliant-labs/forge/pull/1782))
- **skills:** green main's removal guard after the deploy split — name forge env build --push before forge build ([#1786](https://github.com/reliant-labs/forge/pull/1786))
- **components:** every library component passes the scaffold's own eslint and tsc; e2e gate keeps it so ([#1788](https://github.com/reliant-labs/forge/pull/1788))
- **gitignore:** an adopted repo's .forge/ ignore no longer voids the birth ledger; forge lint warns when it is ignored ([#1792](https://github.com/reliant-labs/forge/pull/1792))
- **env up:** the first-boot dev seed applies db/seeds/custom/ too ([#1793](https://github.com/reliant-labs/forge/pull/1793))
- **activity:** a field path may name the request explicitly with request.<field> ([#1794](https://github.com/reliant-labs/forge/pull/1794))
- **project new:** a project named api gets a database the platform admits ([#1795](https://github.com/reliant-labs/forge/pull/1795))
- **secrets:** the missing-secret refusal names the optional exemption ([#1797](https://github.com/reliant-labs/forge/pull/1797))
- **dbgrants:** concurrent migrations on one server no longer fail setting forge_ro's read-only default ([#1796](https://github.com/reliant-labs/forge/pull/1796))

## [v1.0.15] - 2026-11-04

### Breaking changes

- **feat(db):** forge db query records every query and refuses a writable role on a real env ([#1680](https://github.com/reliant-labs/forge/pull/1680))

### Added

- **fluxdelivery:** a stopped forge.dev tier reads settled to Flux, not in progress ([#1692](https://github.com/reliant-labs/forge/pull/1692))
- **build:** env build boots every workload with its rendered config before the push ([#1691](https://github.com/reliant-labs/forge/pull/1691))
- **domain:** forge domain bind --hsts-include-subdomains; document hosted 404.html, \_headers and alias redirects ([#1698](https://github.com/reliant-labs/forge/pull/1698))
- **observe:** join backend traces to the browser session and user that caused them ([#1696](https://github.com/reliant-labs/forge/pull/1696))
- **scaffold:** list pages show foreign-key names, filter by entity picker, sort by column and fit a phone (web-runtime 0.13.0) ([#1702](https://github.com/reliant-labs/forge/pull/1702))
- **web-runtime:** report client hints, viewport/screen and desktop app versions (web-runtime 0.13.1) ([#1707](https://github.com/reliant-labs/forge/pull/1707))

### Changed

- **deploy:** pin the local stage's write order and the hosted stage's Secret gate on control-plane prod's shape ([#1685](https://github.com/reliant-labs/forge/pull/1685))
- **e2e:** enum and validate e2e assert the ui/Select forms and compare zod chains layout-insensitively ([#1706](https://github.com/reliant-labs/forge/pull/1706))
- **ciguard:** write the release check's fake gh once, before the parallel subtests (ETXTBSY) ([#1709](https://github.com/reliant-labs/forge/pull/1709))

### Fixed

- **placement:** every named forge.Manifests group is a declared placement owner, release_inputs or not ([#1679](https://github.com/reliant-labs/forge/pull/1679))
- **dbquery:** deny xpath_table; allow the read-only replication views ([#1609](https://github.com/reliant-labs/forge/pull/1609))
- **ci:** pin actions in the npm publish workflows to commit SHAs ([#1681](https://github.com/reliant-labs/forge/pull/1681))
- **deploy:** a mixed env's hosted tier is judged on the Secrets it consumes, and the refusal comes before the write ([#1683](https://github.com/reliant-labs/forge/pull/1683))
- **deploy:** a release creates its missing Namespaces before anything is written into them, on every cluster ([#1684](https://github.com/reliant-labs/forge/pull/1684))
- **deploy:** every apply records its own verdict, and a partly applied record names what failed ([#1686](https://github.com/reliant-labs/forge/pull/1686))
- **release:** release-forge.sh and release-web-runtime.sh tag as reliant-labs[bot] ([#1687](https://github.com/reliant-labs/forge/pull/1687))
- **ci:** Reliant review reads a head's FIRST review marker, its one verdict ([#1689](https://github.com/reliant-labs/forge/pull/1689))
- **components:** popover treats portalled descendants as inside ([#1688](https://github.com/reliant-labs/forge/pull/1688))
- **web-runtime:** no RUM session before a page is first visible; sessions panel lists only replayed sessions (web-runtime 0.12.1) ([#1690](https://github.com/reliant-labs/forge/pull/1690))
- **forgedelegate:** keep 16 pinned builds, not 4, so a busy machine's pins stop evicting each other ([#1697](https://github.com/reliant-labs/forge/pull/1697))
- **cli:** the e2e test binary builds again — frontend_bundle_e2e_test's lastLines clashed with config_check.go's ([#1700](https://github.com/reliant-labs/forge/pull/1700))
- **scaffold:** Geist actually renders, the mock banner survives static export, expired sessions return to sign-in ([#1701](https://github.com/reliant-labs/forge/pull/1701))
- **scaffold:** forms compose the installed ui components with linked, human error messages; mock fixtures are referentially consistent ([#1703](https://github.com/reliant-labs/forge/pull/1703))
- **forgedelegate:** build a pinned forge once, in a heavy slot, with its scratch inside the staging dir ([#1693](https://github.com/reliant-labs/forge/pull/1693))
- **obsquery:** session reads name the location columns only when the tenant has them ([#1704](https://github.com/reliant-labs/forge/pull/1704))
- **scaffold:** a fresh scaffold lints clean again — @theme opens on a token, the entity picker's button drops aria-invalid ([#1705](https://github.com/reliant-labs/forge/pull/1705))
- **web-runtime:** name fetch/XHR spans by the route they called, not HTTP <METHOD> ([#1694](https://github.com/reliant-labs/forge/pull/1694))
- **ci:** green forge main's unit, guard and Windows lanes ([#1708](https://github.com/reliant-labs/forge/pull/1708))
- **scaffold:** the shell's <main> is written as prettier prints it, so a new project's first commit passes its hooks ([#1711](https://github.com/reliant-labs/forge/pull/1711))

## [v1.0.14] - 2026-11-03

### Breaking changes

- **refactor(dashboards):** dashboard access is granted by ordinary migrations, not annotations ([#1613](https://github.com/reliant-labs/forge/pull/1613))

### Added

- **dashspec:** display styles (area, stacked, bars, pie, donut, gauge, sql funnel) and a text panel kind ([#1615](https://github.com/reliant-labs/forge/pull/1615))
- **hosting:** hosted frontends call their API same-origin at /\_api ([#1649](https://github.com/reliant-labs/forge/pull/1649))
- **deploy:** delivery_policy.health_gate — a release must be proven good in the envs before it ([#1654](https://github.com/reliant-labs/forge/pull/1654))
- **deploy:** add fluxdelivery ResourceSet templates for ledger-driven delivery ([#1656](https://github.com/reliant-labs/forge/pull/1656))
- **openbao,delivery-policy:** transit mounts for platform signing keys; signing and flux_verify default to audit (off without a control plane) ([#1653](https://github.com/reliant-labs/forge/pull/1653))
- **credentials:** a stored login names the account it signed in as ([#1631](https://github.com/reliant-labs/forge/pull/1631))
- **ci:** scaffolded workflows let a newer push to main supersede the pending run ([#1650](https://github.com/reliant-labs/forge/pull/1650))
- **deploy:** install hub Flux through the Flux Operator's FluxInstance ([#1657](https://github.com/reliant-labs/forge/pull/1657))
- **deploy:** applier = "flux" bootstraps a self-hosted env's own Flux with derived apply identities ([#1665](https://github.com/reliant-labs/forge/pull/1665))
- **deploy:** forge env deploy ships releases to an applier = "flux" env through its in-cluster Flux ([#1670](https://github.com/reliant-labs/forge/pull/1670))

### Changed

- **review:** drop the Review marker job; the required Reliant review check judges the marker ([#1575](https://github.com/reliant-labs/forge/pull/1575))
- **deps:** bump the go-patch group across 1 directory with 2 updates ([#1591](https://github.com/reliant-labs/forge/pull/1591))
- **deps:** bump the go-otel group across 1 directory with 3 updates ([#1592](https://github.com/reliant-labs/forge/pull/1592))
- **merge-queue:** one -short test entry per group, not three ([#1638](https://github.com/reliant-labs/forge/pull/1638))
- **merge-queue:** report the five-minute budget on every merge group ([#1639](https://github.com/reliant-labs/forge/pull/1639))
- **delivery-policy:** say nothing signs bundles or writes OCIRepository.spec.verify yet ([#1627](https://github.com/reliant-labs/forge/pull/1627))
- **bundle:** split placementPrerequisites into phase functions ([#1620](https://github.com/reliant-labs/forge/pull/1620))
- **migratekit:** lock-retry tests release their blocker on an observed retry, not a timer ([#1625](https://github.com/reliant-labs/forge/pull/1625))
- **e2e:** TestE2EGeneratedStoreSeam reads the per-entity widget_store_gen.go ([#1644](https://github.com/reliant-labs/forge/pull/1644))
- a newer push to main supersedes the pending run, the run in progress finishes ([#1642](https://github.com/reliant-labs/forge/pull/1642))
- **deps:** bump the github-actions group with 2 updates ([#1590](https://github.com/reliant-labs/forge/pull/1590))
- **skills:** deploy skill names the enableServiceLinks default and opt-in; repo notes: no merge:queue from authors, rc-train releases ([#1651](https://github.com/reliant-labs/forge/pull/1651))
- **deps:** bump the go-minor group (cel-go 0.33.1, clickhouse-go 2.50.0, prometheus/common 0.73.0, x/net 0.62.0, grpc 1.85.0) ([#1672](https://github.com/reliant-labs/forge/pull/1672))

### Fixed

- **codegen:** combine chained appends in service catalog for lint ([#1569](https://github.com/reliant-labs/forge/pull/1569))
- **ci:** the Reliant review check never passes a fork's head (CPI-1) ([#1623](https://github.com/reliant-labs/forge/pull/1623))
- **ci:** the review check is never cancelled, so a reviewed PR enters the merge queue ([#1641](https://github.com/reliant-labs/forge/pull/1641))
- **deploy:** disable service-link env vars on the volume-resize Job and Flux connected shard ([#1622](https://github.com/reliant-labs/forge/pull/1622))
- **obs:** dashboards audit reads a platform dashboard's metric catalog without the env predicate ([#1621](https://github.com/reliant-labs/forge/pull/1621))
- **redact:** redact bare AWS secret keys, cookie headers and claim tokens/links; keep git commit ids ([#1624](https://github.com/reliant-labs/forge/pull/1624))
- **components:** keep data_table's sr-only headers inside its scroller ([#1637](https://github.com/reliant-labs/forge/pull/1637))
- **ci:** one rolling Nightly CI issue, commented only when the red jobs change; sweep stale flake:suspected issues ([#1628](https://github.com/reliant-labs/forge/pull/1628))
- **new:** forge project new honours FORGE_NO_GIT_HOOKS when it activates the hooks ([#1645](https://github.com/reliant-labs/forge/pull/1645))
- **release:** tag a green commit and land bookkeeping by PR; never push to main ([#1643](https://github.com/reliant-labs/forge/pull/1643))
- **dbgrants:** the read-only check also covers default privileges to PUBLIC, large objects and foreign servers ([#1646](https://github.com/reliant-labs/forge/pull/1646))
- **scaffold:** the pre-commit formatters leave forge's .forge/ state alone ([#1647](https://github.com/reliant-labs/forge/pull/1647))
- **alerting:** render alert annotations as Prometheus-style Go templates ([#1648](https://github.com/reliant-labs/forge/pull/1648))
- **generate:** scaffolded buf configs run each plugin once ([#1655](https://github.com/reliant-labs/forge/pull/1655))
- **generate:** forge's own contract mocks regenerate without building forge ([#1652](https://github.com/reliant-labs/forge/pull/1652))
- **scaffold:** scaffold frontend writes no config proto when forge.yaml switches codegen off ([#1658](https://github.com/reliant-labs/forge/pull/1658))
- **ci:** verify-generated's scratch copy carries the derived descriptor, so a verified tree is recorded as a fixed point ([#1659](https://github.com/reliant-labs/forge/pull/1659))
- **ci:** a passed head's stale review runs are re-run one at a time, and stuck PRs heal on their own ([#1660](https://github.com/reliant-labs/forge/pull/1660))
- **cli:** read the declared shape and bundle per environment from the slim Live roster ([#1630](https://github.com/reliant-labs/forge/pull/1630))
- **ci:** the green review run waits for an earlier run still in progress, a cancelled re-run is retried, and the sweep is schedule-only ([#1662](https://github.com/reliant-labs/forge/pull/1662))
- **removalguard:** pkg/fluxdelivery's Kubernetes RBAC is not the removed authorization feature ([#1663](https://github.com/reliant-labs/forge/pull/1663))
- **ci:** the review healer stops cleanly before its timeout and retries a re-run GitHub refuses for now ([#1664](https://github.com/reliant-labs/forge/pull/1664))
- **deploy:** flux_delivery reads the resolved signing and flux_verify modes ([#1668](https://github.com/reliant-labs/forge/pull/1668))
- **skills:** the upgrade playbook for what merged after v1.0.13 is v1.0.14 ([#1669](https://github.com/reliant-labs/forge/pull/1669))
- **ci:** flake-report.sh --sweep strips jq's CRLF so a quiet issue closes on Windows ([#1671](https://github.com/reliant-labs/forge/pull/1671))
- **deploy:** flux wait converges on a real cluster, dates renderer stalls, and honours --fail-fast ([#1673](https://github.com/reliant-labs/forge/pull/1673))
- **fluxdelivery:** template_gen.go carries forge's canonical header and a Source line, so fresh scaffolds lint clean ([#1674](https://github.com/reliant-labs/forge/pull/1674))
- **ci:** main is green again after #1670 (removalguard, gocritic, goimports) ([#1675](https://github.com/reliant-labs/forge/pull/1675))
- **deploy:** main's push-tier lint and removalguard on #1670's flux delivery ([#1676](https://github.com/reliant-labs/forge/pull/1676))
- **install:** sign release assets with Sigstore and verify them in install.sh and the npm shim ([#1677](https://github.com/reliant-labs/forge/pull/1677))
- **storage:** the reaper's removeTree walks by file descriptor and never follows a swapped-in symlink ([#1678](https://github.com/reliant-labs/forge/pull/1678))

## [v1.0.13] - 2026-11-02

### Added

- **secret:** forge secret allow|deny|access and access entries in secret list ([#1617](https://github.com/reliant-labs/forge/pull/1617))
- **release:** publish @reliantlabs/forge to npm by trusted publishing; fix the Homebrew tap workflow ([#1614](https://github.com/reliant-labs/forge/pull/1614))

### Changed

- **test:** flaky = delete immediately; rewrite as a new deterministic test if worth having ([#1629](https://github.com/reliant-labs/forge/pull/1629))
- delete flaky tests (flaky = delete immediately) ([#1632](https://github.com/reliant-labs/forge/pull/1632))

### Fixed

- **checksums:** forge generate migrates a legacy .forge/scaffolded.json on the upgrade run, even when it scaffolds nothing ([#1605](https://github.com/reliant-labs/forge/pull/1605))
- **deploy:** an order the deploy cannot place is refused before the promotion is recorded; env status says bound vs applied ([#1603](https://github.com/reliant-labs/forge/pull/1603))
- **claimable:** an unclaimed backend's text says only cluster names resolve, and that a claim restarts it on the hosted network ([#1619](https://github.com/reliant-labs/forge/pull/1619))
- **obs:** a sql panel over one environment binds {reliant_env_id}, so an alert rule's query runs in forge obs query ([#1618](https://github.com/reliant-labs/forge/pull/1618))
- **web-runtime:** one RUM session per visit on origins that drop cookies (Electron app://) ([#1616](https://github.com/reliant-labs/forge/pull/1616))
- **ci:** a green review verdict re-runs the head's earlier red ones, so a reviewed PR enters the merge queue ([#1612](https://github.com/reliant-labs/forge/pull/1612))
- **dbquery:** the guard refuses set_config, SET and SQL-executing functions, and lexes literals as Postgres does ([#1607](https://github.com/reliant-labs/forge/pull/1607))

## [v1.0.12] - 2026-10-31

### Added

- **dbgrants:** the read-only and dashboard grants are one constant script per role plus one row file per table, so tables born on different branches merge as files ([#1594](https://github.com/reliant-labs/forge/pull/1594))
- **generator:** one store file per entity, and the aggregate Store is a struct whose accessors live in those files, so entities born on different branches merge as files ([#1595](https://github.com/reliant-labs/forge/pull/1595))
- **frontend:** the mock dispatch table is one module per entity, gathered by the bundler, so entities born on different branches merge as files ([#1596](https://github.com/reliant-labs/forge/pull/1596))
- **frontend:** the nav and dashboard read the entities from generated per-entity modules, so they never churn and entities born on different branches merge as files ([#1597](https://github.com/reliant-labs/forge/pull/1597))
- **obs:** filter traces and logs by any attribute, named by its map (span.attr.<k>, log.attr.<k>, resource.attr.<k>) ([#1601](https://github.com/reliant-labs/forge/pull/1601))
- **db:** forge db query reaches a database forge does not run, declared as forge.ExternalDatabase ([#1602](https://github.com/reliant-labs/forge/pull/1602))

### Changed

- **skills:** view design screenshots inline via chrome devtools ([#1577](https://github.com/reliant-labs/forge/pull/1577))
- gofmt test files and stub the host disk check in cli tests ([#1599](https://github.com/reliant-labs/forge/pull/1599))

### Fixed

- **checksums:** a section's header names its part and its hash moves to the next line, so a part born beside a changed neighbour merges with plain git ([#1588](https://github.com/reliant-labs/forge/pull/1588))
- **deploy:** release_dependencies orders the deploy only across placements (same-stage pairs and build-only peers order nothing) ([#1600](https://github.com/reliant-labs/forge/pull/1600))
- **frontend:** the per-entity registries reference Vite's ImportMeta types, so a Next app typechecks them ([#1604](https://github.com/reliant-labs/forge/pull/1604))

## [v1.0.11] - 2026-10-31

### Added

- **generate:** grants, config_gen.k and scenario-rpcs certify each table, config block and service, so independent changes merge with plain git ([#1582](https://github.com/reliant-labs/forge/pull/1582))
- **checksums:** the scaffold ledger is one entry file per path under .forge/scaffolded/, so independent births merge with plain git ([#1584](https://github.com/reliant-labs/forge/pull/1584))
- **generate:** the mock-fixture fingerprint leaves git for a gitignored marker; the freshness guard fails on real staleness and skips what it cannot vouch for ([#1585](https://github.com/reliant-labs/forge/pull/1585))

### Changed

- **generate:** every generate step declares how its output merges; TestE2EMergeProperty proves it at project scale ([#1587](https://github.com/reliant-labs/forge/pull/1587))

### Fixed

- **storage:** judge unlocked worktrees under Reliant's root; the Go cache trim reaches inside 2h only to meet its budget ([#1583](https://github.com/reliant-labs/forge/pull/1583))
- **mergeproperty:** write fixtures with atomicfile.WriteFile and compare with bytes.Equal, so main's writeguard and gocritic are green ([#1586](https://github.com/reliant-labs/forge/pull/1586))

## [v1.0.10] - 2026-10-31

### Added

- **generate:** generated files merge with plain git — per-output JSON certificates under .forge/hashes/, per-interface mock certification ([#1568](https://github.com/reliant-labs/forge/pull/1568))

### Changed

- **review:** `Reliant review`, a GitHub Actions check that passes only when pr-review passed the exact head ([#1565](https://github.com/reliant-labs/forge/pull/1565))

### Fixed

- **descriptor:** gen/forge_descriptor is derived on demand and never committed ([#1572](https://github.com/reliant-labs/forge/pull/1572))
- **lint:** combine the service catalog's diagnostic appends (gocritic appendCombine) ([#1571](https://github.com/reliant-labs/forge/pull/1571))
- **test:** pull-request-only workflows may cancel in progress; they have no main run to starve ([#1573](https://github.com/reliant-labs/forge/pull/1573))
- **release:** key #1568/#1572 to v1.0.10, the release they ship in; .forge/hashes/ is a known path ([#1576](https://github.com/reliant-labs/forge/pull/1576))

## [v1.0.9] - 2026-10-31

### Added

- **obs:** dashboards named for the forge workload, one Jobs dashboard, panels by capability, dashboard group/tags/replaces ([#1518](https://github.com/reliant-labs/forge/pull/1518))
- **obs:** forge obs dashboards audit — replay each panel as the console asks and say why an empty one is empty ([#1522](https://github.com/reliant-labs/forge/pull/1522))
- **db:** opt-in forge_dash role and grants for live dashboard panels ([#1521](https://github.com/reliant-labs/forge/pull/1521))

### Changed

- **merge-queue:** review first — a pull request push runs only pr-checks; the merge tier runs once, in the merge queue ([#1547](https://github.com/reliant-labs/forge/pull/1547))
- remove the flaky on-host route traffic assertion; file flake:suspected from main ([#1555](https://github.com/reliant-labs/forge/pull/1555))
- **memory:** agents never detach long work with nohup, & or setsid; run_in_background keeps it bounded and killable ([#1560](https://github.com/reliant-labs/forge/pull/1560))
- **reliant.md:** implement as the user; review, label and merge as reliant-labs[bot] ([#1559](https://github.com/reliant-labs/forge/pull/1559))

### Fixed

- **release:** a mixed bundle of a real two-cluster env composes (no kind refused for being unknown; controller-less consumers are inventory; placement-prerequisites-v2) ([#1540](https://github.com/reliant-labs/forge/pull/1540))
- **e2e:** the .forge-pkg bridge carries the forge internal packages pkg/ imports (main E2E red: pkg/pgtest -> internal/openfiles) ([#1553](https://github.com/reliant-labs/forge/pull/1553))
- **ci:** main is green, and a release waits ~13 min, not ~22, for full tests (sharded Test and internal/cli, parallel release archives, e2e bridge) ([#1558](https://github.com/reliant-labs/forge/pull/1558))
- **generate:** the service catalog records no Go method sets and no hashes.json certificate, so Go-only and parallel PRs no longer leave it stale or conflicting ([#1551](https://github.com/reliant-labs/forge/pull/1551))
- **frontend:** env up writes the runtime config of a frontend declared only in KCL ([#1561](https://github.com/reliant-labs/forge/pull/1561))

## [v1.0.8] - 2026-10-30

No notable changes.

## [v1.0.7] - 2026-10-30

### Added

- **env:** env status --wait reports forge-applied slots under their own heading ([#1531](https://github.com/reliant-labs/forge/pull/1531))
- **cloud:** every control-plane call names its forge release in Forge-Version; a client_upgrade_required refusal prints as the upgrade instruction ([#1534](https://github.com/reliant-labs/forge/pull/1534))
- **dbquery,dashspec:** postgres dashboard panels and bound query args ([#1513](https://github.com/reliant-labs/forge/pull/1513))

### Changed

- **readme:** lead with what Forge is and what's included, built around the whole-stack pitch ([#1503](https://github.com/reliant-labs/forge/pull/1503))

### Fixed

- **deploy:** remove arbitrary environment entry-count limit ([#1515](https://github.com/reliant-labs/forge/pull/1515))
- **lint:** a secrets finding is never anchored in another env's KCL ([#1533](https://github.com/reliant-labs/forge/pull/1533))
- **deploy:** read a cross-name restore from the SOURCE database's backup prefix ([#1535](https://github.com/reliant-labs/forge/pull/1535))
- **deploy:** refuse a Workload and a ManagedDatabase of one name in one namespace ([#1537](https://github.com/reliant-labs/forge/pull/1537))
- **observe:** a statement that hits its deadline is recorded as context_deadline_exceeded, not \_OTHER ([#1538](https://github.com/reliant-labs/forge/pull/1538))
- **migrate:** migrations run under lock_timeout and statement_timeout, and retry when their lock times out ([#1526](https://github.com/reliant-labs/forge/pull/1526))
- **compose:** a hosted SPA's sealed record serves the build its snapshot binds ([#1519](https://github.com/reliant-labs/forge/pull/1519))
- **pin:** every command in a pinned project runs the pinned forge — an embedded pseudo-version is no dev build, and an unobtainable pin fails ([#1536](https://github.com/reliant-labs/forge/pull/1536))
- **release:** the pre-push publication check asks the proxy's cache, so it no longer plants a 30-minute proxy 404 for the new version ([#1509](https://github.com/reliant-labs/forge/pull/1509))
- **kcl:** positive_large_environment fixture declares its assertions ([#1539](https://github.com/reliant-labs/forge/pull/1539))
- **release:** an unhashed provenance tree is an error, and capture runs its git reads at once ([#1514](https://github.com/reliant-labs/forge/pull/1514))
- **release:** one release of the repo at a time; a fail-closed, heartbeated lock the release workflow coalesces into ([#1475](https://github.com/reliant-labs/forge/pull/1475))
- **ci:** main is green again — a directory ref is never an unborn HEAD, and three guard findings ([#1543](https://github.com/reliant-labs/forge/pull/1543))

## [v1.0.6] - 2026-10-30

### Added

- **dashspec:** dashboard defaultRange and sql panel minStep ([#1516](https://github.com/reliant-labs/forge/pull/1516))
- **dashspec:** dashboard scope enum project|org|platform; platform is telemetry that belongs to no environment ([#1523](https://github.com/reliant-labs/forge/pull/1523))
- **web-runtime:** keep benign browser errors (AbortError, generic Failed to fetch) out of the error pipeline and count them ([#1510](https://github.com/reliant-labs/forge/pull/1510))
- **release:** emit sealed placement prerequisites for mixed bundles ([#1465](https://github.com/reliant-labs/forge/pull/1465))

### Fixed

- **deploy:** a hosted deploy the platform is still applying says so and exits 8, not TIMED OUT ([#1499](https://github.com/reliant-labs/forge/pull/1499))
- **deploy:** sourcemaps = "public" files its maps too, so its errors still symbolicate ([#1512](https://github.com/reliant-labs/forge/pull/1512))
- **generate:** the service catalog records no source lines, so unrelated merges no longer make it stale ([#1517](https://github.com/reliant-labs/forge/pull/1517))
- **bundle:** the bundle's service catalog carries what its readers use, so reliant's is 0.38 MB, not 2.1 MB ([#1520](https://github.com/reliant-labs/forge/pull/1520))
- **deploy:** the hosted deploy sets ApplyBudget, so TestNoDeadClaims is green on main again ([#1528](https://github.com/reliant-labs/forge/pull/1528))
- **storage:** a release waits for storage maintenance instead of failing on its lock ([#1527](https://github.com/reliant-labs/forge/pull/1527))
- **release:** a refused release push deletes its local tag, so a lost race cannot break the next fetch ([#1529](https://github.com/reliant-labs/forge/pull/1529))
- **compose:** a hosted frontend is keyed at its sealed hosted destination ([#1508](https://github.com/reliant-labs/forge/pull/1508))

## [v1.0.5] - 2026-10-29

### Added

- **release:** placement prerequisite wire contract and validation ([#1504](https://github.com/reliant-labs/forge/pull/1504))
- **env:** forge env delete removes the env's data too, and --keep-data retains it ([#1505](https://github.com/reliant-labs/forge/pull/1505))

### Fixed

- **obs:** a scaffolded overview no longer freezes the no-deployed-process sentinel ([#1495](https://github.com/reliant-labs/forge/pull/1495))
- **deploy:** a graph-composed project declares no per-service workload — its binary has no such command ([#1501](https://github.com/reliant-labs/forge/pull/1501))
- **observe:** seconds histograms get seconds bucket boundaries ([#1506](https://github.com/reliant-labs/forge/pull/1506))

## [v1.0.4] - 2026-10-29

### Fixed

- **deploy:** a static build installs with the frontend's own package manager ([#1493](https://github.com/reliant-labs/forge/pull/1493))
- **obs:** a hosted env with no observability block is queried, not refused ([#1494](https://github.com/reliant-labs/forge/pull/1494))
- **site:** site starters declare the web runtime's connect, protobuf and otel peers so the production build resolves ([#1497](https://github.com/reliant-labs/forge/pull/1497))
- **obs:** 'delivery reconciler is off' only for an env that declared an external delivery ([#1500](https://github.com/reliant-labs/forge/pull/1500))
- **cloud:** content-scanned control-plane calls get a 12m timeout, not 30s ([#1502](https://github.com/reliant-labs/forge/pull/1502))

## [v1.0.3] - 2026-10-29

### Fixed

- **bundle:** the service catalog is withheld unless a control plane names it — default deny, on every path ([#1492](https://github.com/reliant-labs/forge/pull/1492))

## [v1.0.2] - 2026-10-29

### Added

- **obs:** forge obs workloads — restarts, crash loops, last exit reason and failed jobs per workload ([#1478](https://github.com/reliant-labs/forge/pull/1478))
- **claimable:** tell an agent that an unclaimed backend has no outbound internet ([#1481](https://github.com/reliant-labs/forge/pull/1481))
- **serverkit:** SpareConns keeps connections dialled ahead of need ([#1474](https://github.com/reliant-labs/forge/pull/1474))
- **obs:** obs trace says why a span ended and where untraced time went; ClickHouse statement spans ([#1472](https://github.com/reliant-labs/forge/pull/1472))

### Fixed

- **release:** check-release-tests.sh judges the three full Test jobs even while the run's CI gate waits for a runner ([#1483](https://github.com/reliant-labs/forge/pull/1483))
- **serverkit:** closing a pool does not wait on a spare dial it cannot cancel ([#1482](https://github.com/reliant-labs/forge/pull/1482))
- **obs:** check is not a PASS while critical alerts fire, and streaming RPCs are not latency ([#1477](https://github.com/reliant-labs/forge/pull/1477))
- **claimable:** the anonymous plan's help and preview state its real limits, derived from the fallback constants ([#1487](https://github.com/reliant-labs/forge/pull/1487))
- **pgtest:** retry a throttled postgres download with Retry-After and jitter; CI caches every archive it fetches ([#1486](https://github.com/reliant-labs/forge/pull/1486))
- **kcl:** the version-skew refusal says to pin the imported project first ([#1489](https://github.com/reliant-labs/forge/pull/1489))
- **tests:** repair release CI fixture and removed-feature guard ([#1490](https://github.com/reliant-labs/forge/pull/1490))
- **bundle:** the service catalog has no 1 MiB cap, and reaches only a control plane that accepts it ([#1488](https://github.com/reliant-labs/forge/pull/1488))

## [v1.0.1] - 2026-10-29

### Added

- **claimable:** one hosted resource policy that knows the anonymous plan; --claimable --plan-only preview; project new --claimable; named unavailability preflight ([#1454](https://github.com/reliant-labs/forge/pull/1454))
- **claimable:** read the anonymous plan's caps from the control plane; project new --claimable writes 125m / 128 MiB, a 1 GiB database and a pool that fits it ([#1470](https://github.com/reliant-labs/forge/pull/1470))

### Changed

- **merge-queue:** a merge group lands only if pr-review passed every PR's current head ([#1467](https://github.com/reliant-labs/forge/pull/1467))
- **obsquery:** prefilter candidate traces so wide-window trace lists finish ([#1479](https://github.com/reliant-labs/forge/pull/1479))

### Fixed

- **scaffold:** a new project's first commit passes its scaffolded hooks, and an unrunnable pinned pnpm is repaired once, never retried ([#1457](https://github.com/reliant-labs/forge/pull/1457))
- **cloud:** a helper credential lacking obs:read asks the helper for it instead of an exchange that cannot widen ([#1466](https://github.com/reliant-labs/forge/pull/1466))
- **frontenddeps:** satisfy quoted diagnostic lint for release ([#1468](https://github.com/reliant-labs/forge/pull/1468))
- **obs:** --page-token resumes the listing it came from, even with a relative --since ([#1471](https://github.com/reliant-labs/forge/pull/1471))
- **kcl:** ESO reaches an in-cluster OpenBao on Cilium (selector egress rule) ([#1473](https://github.com/reliant-labs/forge/pull/1473))
- **obs:** status finds the newest log and span in a 15m probe before the 24h lookback ([#1476](https://github.com/reliant-labs/forge/pull/1476))
- **release:** removalguard skips the release history, and #1470's claimable-limits playbook moves to migrations/v1.0.1 ([#1480](https://github.com/reliant-labs/forge/pull/1480))

## [v1.0.0] - 2026-10-29

### Breaking changes

- **feat(web-runtime):** 0.7.0 — ConnectClientError extends ConnectError (F9-5) ([#1182](https://github.com/reliant-labs/forge/pull/1182))
- **feat(activity):** the activity and audit caller is never guessed — activity.Deps.Principal is required, serverkit.Authenticator names its Caller (AuthFor reads authn's, AuthWithCaller a project's), and NewChain refuses a default Audit/Activity it cannot attribute (P7b §7) ([#1197](https://github.com/reliant-labs/forge/pull/1197))
- **feat(lint):** lint.rules grades every lane through one mechanism — the outcome engine renders every mode, advisory lanes gate when dialled to error, and a key forge cannot honour is a lint error (P7b F1) ([#1200](https://github.com/reliant-labs/forge/pull/1200))
- **feat(hooks):** an rpc marked NO_SIDE_EFFECTS generates a useQuery hook; mutation hooks infer TContext from onMutate ([#1239](https://github.com/reliant-labs/forge/pull/1239))
- **feat(components):** a modern library Button — xs-xl, icon slots, icon-only, width-stable loading, forced-colors focus outline, href ([#1244](https://github.com/reliant-labs/forge/pull/1244))
- **feat(cluster):** connect has one auth — an uploaded scoped ServiceAccount token; gcp workload identity removed ([#1255](https://github.com/reliant-labs/forge/pull/1255))
- **feat(observe):** sparse continuous-profiling defaults — 5s CPU every 5m, heap every 2h (~7.6x fewer stored profile bytes) ([#1398](https://github.com/reliant-labs/forge/pull/1398))
- **refactor(build):** project images build only with docker; remove the in-process Dockerfile interpreter ([#1441](https://github.com/reliant-labs/forge/pull/1441))

### Added

- **An identity line in `forge env status` and `forge env deploy` (FI7).** A
  hosted env that declares `forge.ManagedIdentity` shows `identity: ready /
provisioning / degraded / failed: <reason>`, read from its control plane's
  `IdentityService/GetIdentityStatus` (status and `--json`; it never changes
  `env status`'s exit code). The deploy readiness wait (and `env status --wait`)
  waits on it: a release whose rollout succeeded is `waiting_on_identity` until
  the identity is ready. Still provisioning at the deadline is the timed-out
  exit; failing or degraded at the deadline, or a refused declaration at once,
  is exit 1. An identity forge cannot read is reported and never holds a deploy.
- **`forge cloud identity export <env>`** exports the instance on demand
  (`RequestExport`) and prints a short-lived signed download URL, a credential.
  `users` gains each user's last sign-in and the total count; `status` names
  why there is no instance and the owner/sharer environments by name, and each
  delivery's last write.

- **`forge.ControlPlaneSecret` can be delivered through the store (SF14).**
  `delivery = "store"` (with `store = forge.HostedStore {org, env_id}`) makes the
  control plane write the value into the env's secret store and the External
  Secrets Operator deliver it, as a **floating** ExternalSecret: no version pin,
  because a platform-issued token is renewed in place and its consumers re-read
  the file the kubelet refreshes. One store name, `RELIANT_OTEL_HEADERS`
  (`authorization=Bearer <jwt>`), carries the value; the Secret's `token` key is
  derived from it by an ESO template, so the two keys cannot disagree.
  `refresh` (default `15m`, at least `5m`) sets the re-read interval. The render
  record gains `delivery` and `source`; the shape's
  `control_plane_secrets[].delivery` (bundle feature `shape-store-secrets`) and
  its `store_secrets` binding tell the control plane to write the store and
  derive the exact-path read policy. `release.ControlPlaneSecretStoreName` is the
  Go spelling of the store name, pinned to the render. The default,
  `delivery = "push"`, is unchanged. Not a deploy prerequisite either way.

- **`forge lint --secrets`: the platform-secrets lane (SF12).** For each env that
  uses the model (a store-backed `forge.ExternalSecret`, `forge.OpenBao` or
  `forge.ExternalSecretsOperator`; a project that declares none is not rendered),
  it judges what the schema cannot see across a whole env, with file:line in the KCL
  and the escape in every message. Errors gate: `secrets-cluster-kind` (no
  ClusterSecretStore, ClusterExternalSecret, PushSecret or generator, nor their
  CRDs); `secrets-es-policy` (creationPolicy Orphan or Merge, deletionPolicy Retain,
  a namespaced store, explicit keys, a refresh of at least 5m, a target named for
  itself); `secrets-key-coverage` (every Secret a workload reads is produced by an
  ExternalSecret, ControlPlaneSecret, rendered Secret, Certificate or CloudNativePG
  cluster, and lists the key read: ESO rebuilds an Orphan Secret from the declared
  keys only, so an undeclared key vanishes on the next sync); `secrets-immutable-pin`
  (an immutable store name is read at exactly version 1 by every source);
  `secrets-out-of-band-reason` (the reason must explain, not restate "manual");
  `openbao-wildcard-read` (the rendered access document may not grant a glob read of
  a value without a real reason); `secrets-single-owner` (two declarations producing
  one Secret). `secrets-escrow-in-cluster` warns when OpenBao's seal key and
  recovery output are escrowed in the cluster they protect. `secrets-unreferenced-key`
  (info) lists declared Secrets and keys no workload reads: the orphan finder. The
  render now also records each `required_secrets` entry's `out_of_band_reason`,
  which the lane reads. Waive one finding with `# forge:lint-disable-next-line <rule>: <why>` or
  dial it in `lint.rules`.
- **Alerts fire locally: `forge env up` closes the alerting loop.**

  - Beside the local ClickStack, a scaffolded dev env now runs two new pieces:
    - an `alerts` host workload, `forge observe alerts run`, which evaluates the env's `forge.Alerts` continuously with `for` applied;
    - a compose `alertmanager` (the v0.28.1 digest the control plane runs).
  - The Alertmanager's configuration is rendered by `forge/pkg/alerting/amconfig`, the control plane's own renderer, as org `local` with the env name as its env id. So a route reaches the same receiver locally as in production.
  - The always-present `reliant-inapp` receiver delivers to the evaluator, which writes one line per alert to `.forge/logs/<env>/alerts.log`.
  - New KCL:
    - `forge.Alerts.receivers` (`forge.AlertReceiver`: webhook, slack, pagerduty, autopilot), the receivers of an env forge delivers itself. Their secrets are secret-store keys, written as files.
    - `forge.Observability.alertmanager_port` / `alerts_port`.
  - A host workload's `command` that starts with `forge` runs the forge that launched the env. Migration: `migrations/v0.1.47/local-alerting`.

- **`forge fix tx-isolation`** (run by `forge project upgrade` on crossing
  v0.1.47): rewrites every pkg/orm transaction call to the explicit form that
  keeps its behaviour exactly — `RunTx(ctx, fn)` → `orm.Serializable`,
  `RunTransaction(ctx, fn)` and `BeginTx(ctx, nil)` → `orm.ReadCommitted`,
  each `orm.TxOptions` literal spelled out — and prints every site. It never
  chooses a different level. Type-aware, so a project's own `RunTx` and
  database/sql's `BeginTx` are untouched, and it works after the forge pin
  has moved (when the old calls no longer compile). A scratch module holding
  every old call shape begins each transaction at the same level, with the
  same number of attempts, before and after (`internal/codemod`).
- **`forgeconv-tx-lock-under-serializable`** (`forge lint --conventions`):
  a SERIALIZABLE or REPEATABLE READ transaction whose body takes a lock —
  `SELECT … FOR UPDATE`, bun's `.For("UPDATE")`, `pg_advisory_xact_lock`,
  `LOCK TABLE` — in a literal or a named constant, in the closure, the
  package function passed as it, or the rest of the function that opened a
  `BeginDetached`. The snapshot predates the lock wait, so the waiter wakes
  into stale data and fails 40001; the fix is `orm.ReadCommitted` (keep the
  lock) or dropping the lock. A warning; an error under `--strict`.

- **`ShellBuild.built_images`: one image built FROM another.**
  `built_images = {BASE = "runtime"}` declares that this ShellBuild needs the
  image the `runtime` workload's build pushes. `forge env build` builds
  `runtime` first and runs the dependent with `BASE` set to the exact
  `<repository>@sha256:<digest>` it pushed — the digest its build state and
  the release record — so a parent image is no longer a hand-edited digest
  constant that drifts from what was built. `--target <dependent>` builds its
  parents too; a composition carries an unselected parent from its base
  instead. A parent that fails, is skipped, or pushes nothing whose digest
  forge can resolve fails its dependents rather than handing them a tag.
  Edges to an undeclared, non-ShellBuild or image-less workload are refused at
  render, and cycles before any build runs; `--plan` shows each edge.
  Independent builds still run in parallel.
- **`NewInstrumented`: a contract's constructor, already decorated, so every
  construction site is one rename from traced.** `middleware_gen.go` now
  declares `NewInstrumented` beside the decorator, with `New`'s exact
  parameters and results, returning the decorated value. `forge generate`
  keeps `compose.go` wrapped, but most real projects construct components in
  `providers.go` and `*_wire.go` files too: in the control plane, after every
  contract package gained a decorator, none of its 46 hand-wired constructions
  used it, so its traces were unchanged. `forge-tracing-contract-uninstrumented`
  now autofixes every such call by renaming `New` to `NewInstrumented`, which
  is valid wherever a call can appear (including `x, err := pkg.New(…)` and
  `return pkg.New(…)`) and changes no type, and renames a `NewInstrumented`
  back to `New` when its package opts out. `forge lint --tracing` applies it;
  the full sweep applies it where the rule is at error.

- **Each root's config reach as importable Go: `pkg/config/roots_gen.go`.**
  A graph-mode project's generated `pkg/config` now has `Roots()`,
  `RootNamed(name)` and `ValidateRootEnv(name, env)`. These are the same reach
  `deploy/kcl/config_gen.k`'s `ROOTS` projects, generated from the same data
  in the same step. For each root: its name and command path, every env var it
  reaches (config, path, type, required, sensitive, aliases), the env families
  it reaches, and the configs its process loads with the fields its command
  demands. `forgeconfig.Root.Validate(env)` runs the boot load over a rendered
  env instead of the process's, with no flags, and returns every problem rather
  than the first. It catches a missing required var, a value the process would
  refuse (a bare-number duration, a value outside allowed_values, a misspelt
  env-family entry), and, as `*UnreachedVarError`, every var the root never
  reads. The repo that keeps a deployment's values can then check them against
  the binary's own schema, per root, in a Go test at its pinned version.
- **`Plan<Root>()`: each root's start and stop order as data.** `graph_gen.go`
  emits a static `graphkit.Plan` per root — every node `Build<Root>`
  constructs, in order, with the lifecycle methods its type has, the probe
  listener first for a root that serves no probes. `Plan.Start` / `Plan.Stop`
  are the order `Run<Root>` supervises, so a project pins a root's stop
  order in a unit test without a database or a broker (roots plan F7).
- **Each root's process settings come from the configs its command loads,
  and a root declares whether it migrates.** In a `binary_config` project
  (`(forge.v1.binary_config)` `command`/`subtrees`), `rootSpec.Configs` hands
  `runRoot` the configs a root's command loaded _before_ the policy runs, and
  the scaffolded `serverkitConfig(cfg, root.Configs)` reads the port, drain
  budget, logging, TLS and database settings from whichever of them declares
  each (most specific last), so `server api` and `server worker` listen and
  drain on their own command config's values.
  `//forge:root <name> migrate=apply|wait|none` says what the process does
  about the schema;
  `wait` blocks — `/readyz` naming `schema` — until another process has
  applied the migrations (`migratekit.AwaitSchema`,
  `serverkit.AwaitMigrationsContext`). The default is unchanged: apply when
  the root reaches the database. The scaffolded `serve.go` and `providers.go`
  now read only the root config's own fields off `*config.Config`, so a
  binary whose root config holds only blocks compiles (it read the union of
  every config message's field names). A project whose binary loads one
  config renders as before.
- **Probe paths are configurable, and the deploy follows the process
  (`forge/pkg/serverkit`).** `serverkit.Config.Probes`
  (`ProbePaths{Live, Ready []string}`; empty is `/healthz`, `/readyz`, so
  defaults are unchanged) names the paths the process answers its liveness and
  readiness probes on. Several paths per probe are allowed: the first is
  canonical and the rest are aliases. The boot probes, `serverkit.Run`'s
  listener and a `serverkit.Probes` surface (`Probes.Paths`) all serve them, and
  `ProbePaths.Validate` rejects a path no listener can serve. The scaffold
  declares `liveness_paths` / `readiness_paths` (`LIVENESS_PATHS` /
  `READINESS_PATHS`, reached by every root) and projects them in `serve.go`.
  The KCL lowering's default probe for a forge-built workload reads the same
  env values, and `PORT`, so a pod is probed where its process answers. A
  declared probe is kept. `Probes.Handle(path, h)` adds a probe-surface route,
  such as a `/flow-health` on the probe port. A composition-graph node that
  only calls `g.Probes.Handle` / `AddReadyCheck` no longer counts as serving
  the probes, so its root keeps its probe listener. Existing projects:
  `migrations/v0.1.47` section 3.
- **Roots can be declared one at a time: resolution follows reach.** A
  root's process builds only the closure its fields reach, but
  `forge generate` demanded a provider for every Deps field of every discovered
  component, so a project with 33 handlers could not declare a gateway root
  without first wiring all of them. Now a Deps field forge cannot fill fails
  generate only on a node some root reaches (as before, with the same
  message). A node no root reaches with such a field, and every node that
  takes it, is left out of `graph_gen.go` — no accessor, no injected
  constructor; an owned one is kept — and `forge lint --graph` reports it as
  `forge-graph-unreachable`, always an error. A project whose Deps all resolve,
  every fresh scaffold, generates byte for byte what it did.
- **`forge lint --graph` answers to `lint.rules`.** Its findings went straight
  to the verdict, so `lint.rules: {forge-graph-unreachable: warn}` was accepted
  and ignored. They now pass through the same `off` / `warn` / `error` dial as
  every forge rule, which is what holds the unreached components at warn while
  the roots are declared.
- **A failed request names the trace it landed in, in the browser.** Every
  forge server now answers each Connect call, failed ones included, with the
  W3C `traceresponse` header naming its server span
  (`observe.TraceResponseInterceptor`, inside the trace slot of
  `observe.Chain`), and `middleware.DefaultCORSExposeHeaders` exposes it.
  `@reliantlabs/forge-web-runtime` reads it (next release, 0.6.0): `ConnectClientError.traceId`
  is the server's trace (or, without the header, the trace of the traceparent
  the runtime sent), a dev log line that logs such an error ends in
  `trace_id=<id>`, and `reportException` adds it as `server.trace_id`. So one
  id joins a screenshot of an error, the browser's record, and every server
  span and log line of the request.

- **Every contract package is instrumented by default.** A package whose
  constructor returns its `Service` interface now gets `middleware_gen.go`
  (one span, the call metrics and a failure log per method), and compose.go
  constructs it wrapped, with no `// forge:constructor` marker and no
  `observe_chain.go` seam. The gate on those two had left every package that
  predated the scaffold silently untraced: 26 of the control plane's 46,
  including its hottest business paths, so most of its traces were a single
  span. Without a seam the decorator builds the new
  `observe.DefaultComponentChain(scope, name, level)`, which is what the
  scaffolded seam assembles. Nothing is scaffolded into the package, and the
  seam is now an optional override. `forge generate` also brings an existing
  compose.go construction in line when the decision changes, in both the
  `NewComponents` and the composition-graph (`new<X>` method) shapes: it wraps
  a component that is now instrumented, and unwraps one that gained
  `// forge:no-observe`. `// forge:no-observe` on the package or on one method
  remains the opt-out. Constructions written by hand (`providers.go`,
  `*_wire.go`) are yours to wrap; `forge lint --tracing`'s
  `forge-tracing-contract-uninstrumented` finds them, with the same decision.

- **`orm.Client.DBTX`, `SQLConn(ctx)` and `InTx(ctx)`: sqlc and hand-written
  database/sql code join the ORM's transaction.** A project porting onto the
  ORM keeps sqlc on the same pool for a while, and until now a sqlc call
  inside `RunTx` ran on the pool: outside the transaction, and blocked
  forever on a row the transaction had locked. `client.DBTX()` is a sqlc
  `DBTX` that resolves the transaction `ctx` carries on every call
  (`pgdb.New(client.DBTX())`); `SQLConn(ctx)` is the executor for one
  statement; `InTx(ctx)` asks about this pool, where `orm.InTx` asks about
  the innermost transaction on any. A layer with its own transaction loop
  opens it with `BeginTx` and runs its work under `tx.RunTx`, so both layers
  join it from that side too (`service-layer/transactions`).
- **`forge lint` is report-only under CI, and `--check` says so anywhere.** The
  auto-fix default (#843) is right on a developer's machine and wrong on a CI
  runner, where the checkout is thrown away: a fixer that quietly repairs it
  turns "this commit is unformatted" into a green build. When the `CI`
  environment variable is set (GitHub Actions, GitLab and the rest set it;
  `GITHUB_ACTIONS` also counts), `forge lint` now writes nothing, prints the
  unified diff each fix would have applied (gofmt/goimports and prettier), and
  fails with a `format` lane in the verdict, `--gate-json` evidence and the
  exit code, so CI fails on unformatted code with the exact change to make.
  `--check` is the clear name for the same thing anywhere, and `--no-fix`
  remains as its spelling. `--fix`, a no-op until now, forces fixing even under
  CI. A local run with no flags still auto-fixes. The report and the fixer share
  one walk, so they cannot disagree about which files are pending, and the
  scaffolded release workflow and the `ci` and `deploy` skills now rely on it
  instead of passing a flag. `--json` and the targeted lanes were already
  detect-only.
- **`forge fix composition-graph`: the upgrade path off the legacy
  composition** (composition graph PR 7). It converts what forge scaffolded —
  Infra / OpenInfra, NewComponents, lifecycle.go, ServeSpec and the
  per-service / per-worker / per-operator subcommands — onto providers,
  compose.go constructor methods (every Deps value you set is kept,
  translated: `infra.DB` → `g.DB().DB`, `c.Tasks` → `g.Tasks()`) and the
  default `server` root, which runs what `<bin> server` ran. It is all or
  nothing: an Infra field of your own, a ServeSpec knob, custom supervision, a
  command calling `Serve` or code naming a retired symbol is listed with its
  file:line and the edit that clears it, and nothing is written. It runs only
  on a committed tree (`--allow-dirty`), and a project with no internal/app is
  told how to adopt the graph by hand instead. `migrations/v0.1.47` section 2
  is the manual path, with control-plane's `OperatorListener`,
  `NoKubernetesAPI` and `WorkerLeases` knobs mapped to roots and reach, and the
  three hand edits a graph project moving to `binary_config` needs.

- **`forge lint --tracing`: the places a request's trace is cut.** Four
  rules, all at error in the full sweep, over owned non-test Go:
  `forge-tracing-log-without-ctx` (a `slog.Info`, a `*slog.Logger` level
  method, or a helper named in `lint.tracing.log_wrappers`, called where a
  `context.Context` or `*http.Request` parameter is in scope: the line
  carries no trace_id), `forge-tracing-raw-http-client` (an `*http.Client`
  with no, nil, default or bare transport; `http.DefaultClient`; `http.Get`),
  `forge-tracing-raw-sql-open` (`sql.Open`, sqlx, pgx stdlib, and a pgx pool
  with no tracer, instead of `dbtrace`), and
  `forge-tracing-contract-uninstrumented` (an instrumented contract's `New`
  used outside `compose.go` without its `…WithForgeMiddleware` decorator).
  The log rule autofixes to the `…Context` form, dropping an import the
  rewrite leaves unused. `forge lint --tracing` applies it at any severity
  but off; the full sweep only where the rule is at error, so a repo that
  sets a rule to warn in `lint.rules` while it migrates is not rewritten by a
  forge pin. Worker scaffolds log with their context.
- **A trace per unit of background work: `observe.RunRoot`,
  `lifecyclekit.Every`, and a root span per reconcile in
  `forge/pkg/controller`.** A loop iteration or a reconcile has no Connect
  edge to start its trace, so the decorated methods, queries and calls it made
  were each a one-span trace, or nothing (`dbtrace` opens spans only under a
  parent). `observe.RunRoot(ctx, name, fn)` runs `fn` under a new root span,
  never the caller's trace, and records `fn`'s error or panic (the panic is
  re-raised). `lifecyclekit.Every(name, EveryOptions{Interval}, fn)` is the
  hand-written ticker worker with that built in: one `worker.<name>.run` root
  per run, a failed or panicking run logged and the cadence kept.
  `controller.Reconciler.Run` opens `reconcile <Kind>` around every reconcile,
  with `k8s.namespace.name` / `k8s.object.name` and the error recorded.
- **Trace context through Temporal and NATS: `forge/pkg/observe/temporalotel`
  and `forge/pkg/observe/natsotel`.** `temporalotel.NewInterceptor` is
  Temporal's `contrib/opentelemetry` interceptor with forge's defaults: the
  global W3C propagator (the same context Connect, HTTP and NATS carry), the
  global tracer provider read at span time, and `AllowInvalidParentSpans`, so
  workflows already in flight keep running. Installed once on `client.Dial`,
  it also applies to the client's workers, so the request that starts a
  workflow, the workflow and its activities are one trace; before this,
  Reliant's hand-rolled interceptor made every activity a root. `natsotel` is
  Reliant's NATS propagation, lifted: `NewMsg`/`Inject` on publish,
  `StartConsumerSpan(ctx, subject, header, name)` on consume (core NATS or
  JetStream), `StartProducerSpan` where the publish deserves a span, with
  `messaging.*` attributes.

- **Root reach for binary-config projects.** A composition-graph project whose
  primary binary binds config per command (`(forge.v1.binary_config)`
  `command` / `subtrees`) used to get no per-root reach: no `LoadReach`
  narrowing, and no `ROOTS` in `config_gen.k`, so the scaffolded envs'
  `workloadEnvMap` call did not render. Now each of the binary's configs
  beside the root config is an `app.Graph` input, `g.<Message>`. A Deps field
  typed `*config.<Message>` resolves to it. A root's process loads the root
  config, the subtree configs over its command and its exact command config,
  and its reach is still per field: the leaves its closure reads of each.
  `roots_gen.go` loads each config with the new `config.Load<Msg>Reach`
  (only reached `required` fields are demanded), sets it on the graph, and
  registers its flags (command configs on their command, subtree configs on
  their path's command). `Build<Root>` refuses a nil input its closure reads.
  `ROOTS` carries the union of every loaded config's reached env and projects
  it through `<bin>ProcessEnvMap`, so `workloadEnvMap(appcfg.<bin>_process, w)`
  gives each root exactly its env. Generate refuses a closure that reads a
  config its root's process never loads, and an env var that two loaded
  configs both declare. Single-AppConfig and legacy projects generate
  byte-identical output.

- **Release codemods, and `forge fix operatorkit`.** A codemod
  (`internal/codemod`) is keyed to the release that broke the shape it
  rewrites, exactly as a migration skill is, and decides from the tree, so it
  is a no-op on a project without the old shape. `forge project upgrade` runs
  every rename-class codemod whose release the baseline predates — under
  `--check` it lists what it would rewrite — and each is also
  `forge fix <name> [--dry-run]`. The first is `operatorkit` (v0.1.46): every
  `lifecyclekit.Run` / `Controller` / `Options` reference becomes
  `operatorkit.*`, the operatorkit import is added and an unused lifecyclekit
  import dropped. `forge generate` no longer holds the forge pin back over a
  codemod that has nothing to rewrite in the project. The previous registry
  was keyed by minor hop, which a patch-release breaking change could never
  use, and was empty.

- **A forge that is not the project's pinned forge now hands the command to the
  pinned forge instead of refusing.** The forge on PATH (a Reliant workspace
  bundles one) is routinely older than a project's `forge_version`, and
  `generate`, `scaffold`, `component install` and friends refused with a
  recipe, or a render failed with KCL schema errors (`release_dependencies`,
  `ShellBuild.unit`) that blame the project; agents had to run `task tools` or
  `go run …@<pin>` by hand. Now the command is exec'd under the right forge
  with the same arguments, environment, stdio and exit status, and one line on
  stderr says so. The pinned forge is the project's `.tools/bin/forge` when it
  reports that version, else a one-time `go install` of the pinned module
  version into a cache under `<user cache dir>/forge/pinned/` (a project linked
  to a forge checkout by go.work `use` or a directory `replace` gets a build of
  that checkout instead). The KCL-reading commands (`env render`, `env shape`, `env config`,
  `env diff`, `env up`, `kcl`, `doctor`) are handed over too. Read-only runs stay local;
  `--allow-version-skew` / `FORGE_ALLOW_VERSION_SKEW=1` runs this forge as
  before; if the pinned forge cannot be had (offline, an unpublished version)
  the old refusal returns, now carrying the reason. See `docs/versioning.md`.

- **`observe.TrustRemoteFrom(trusted, opts...)`: continue a caller's trace
  only when the caller is an authenticated internal service.** otelconnect
  answers "adopt the inbound traceparent?" once for every caller:
  `WithTrustRemote` adopts it for everyone, the default for no one. A server
  reachable from the internet must take the default, so its internal callers'
  requests became new traces linked to theirs, never one trace (every
  workspace-proxy → admin-server call in the Reliant control plane). The
  returned interceptor decides per request: when `trusted(ctx, peer, header)`
  verifies the caller (an internal-service token signature, a constant-time
  shared-secret compare, an mTLS identity, never a spoofable header or IP),
  the server span is the caller's child; otherwise it is a new trace linked to
  the caller's, exactly as before. It runs outermost, ahead of auth, so the
  predicate does its own verification. Authorization is unchanged. The threat
  model (trace grafting, forced sampling, baggage injection) is in
  `pkg/observe/trust_remote.go`.

- **`observe.NewHTTPClient`: the traced client for plain outbound HTTP.**
  A call to a third-party REST API goes through a plain `*http.Client`, which
  no Connect interceptor sees; built by hand it had no client span, no
  traceparent and no `X-Request-Id`, so the caller's trace ended at the
  process boundary. `NewHTTPClient(HTTPClientOptions{Timeout, Base})` returns
  a fresh client over one shared traced transport, with spans named
  `<METHOD> <host>` instead of `HTTP POST`. `NewHTTPTransport(base)` wraps a
  transport you do not construct yourself. The scaffolded `DefaultClient()`
  transport, the composition graph's `NewHTTPClient` provider, and the
  adapter and client scaffolds' nil-`HTTPClient` defaults all use it, so a
  minimal wiring is no longer the one untraced outbound path. Connect clients
  keep `NewClientStack`, whose otelconnect interceptor already opens the span.

- **forge's control-plane client names itself in `Forge-Via`.** Every call
  sends `cli`, or `ci` under a CI runner, so a server's activity stream
  (`forge/pkg/activity`) records how a change arrived, as in "sean promoted
  v1.7.44 via CLI". `middleware.DefaultCORSAllowHeaders` admits `Forge-Via`,
  so a browser console can send it cross-origin.
- **Activity scopes are paths, so one feed can span an org and its projects**
  (`forge/pkg/activity`). An event scoped `org_1/billing` belongs to project
  billing of org org_1. `Filter.IncludeAncestors` adds the ancestors' events to
  a scope's feed, so a project's feed shows its org's events.
  `Filter.IncludeDescendants` adds every descendant's events, so an org's feed
  shows every project's. `Filter.Envs` matches any of several environments.
  Wildcards in a scope name match literally. `activity.Skip(ctx)` lets a
  handler whose call changed nothing (an idempotent ensure, a dry run) suppress
  that call's event.
- **Every SQL statement is a span: `forge/pkg/observe/dbtrace`, used by
  `serverkit.OpenDB`, `cmdkit.OpenDB` and `orm.NewClient`.** The pool is
  opened through `otelsql`, so each statement run under a span gets a CLIENT
  child span named `<OP> <table>` (`SELECT chats`), plus `BEGIN`, `COMMIT`,
  `ROLLBACK` and `db.connect`. `db.query.text` is the statement with every
  literal replaced by `?` (`dbtrace.SanitizeSQL`); bind arguments are never
  recorded. Ping, session-reset, prepare and per-row spans are off, and a
  statement with no span in its context opens none, so an un-rooted poller
  does not produce one-span traces. Before this, the only query spans came
  from bun's hook, which hand-written `database/sql` never reaches: prod had
  none in 24 hours. `orm.NewClientWithDB` keeps bunotel's query histogram but
  drops its spans when `dbtrace.IsTraced(db)`, so ORM queries are not spanned
  twice. `serverkit.PgxConn` reaches the `*pgx.Conn` under a `sql.Conn.Raw`
  driver connection through the tracing and pooler-drain wrappers.

- **`observe.NewTraceHandler` records WARN and ERROR lines on the span, and
  `forge/pkg/observe/observetest.AssertLogCorrelation` pins log↔trace joins.**
  A record at WARN or above, logged with a recording span in its context, is
  added to that span as a `log.warn` / `log.error` event (`observe.LogEventWarn`,
  `observe.LogEventError`) with `log.message`, `log.severity` and the error's
  `exception.message`, each capped at 512 bytes. The tail sampler can then keep
  a trace whose logs complained instead of keeping its log lines and dropping
  the trace (in prod only 10% of logged trace ids resolved to a stored trace).
  The handler sits inside `NewErrorClassHandler` in serverkit's logger, so a
  user error lowered to INFO adds no event.
  `AssertLogCorrelation(t, logger, output)` logs through an application's real
  logger under a span and fails unless the lines carry its
  `trace_id`/`span_id` and the WARN became an event: the regression test for
  an app that builds its own logger.

- **One command per root** (composition graph, PR 4). In a graph-mode
  project every root — each `//forge:root` struct in `internal/app`, or the
  generated default `Server` — gets one cobra command in the forge-owned
  `cmd/<bin>/cmd/roots_gen.go`, named after the root or after its new
  `command=` option (`//forge:root api command=server,api` runs as
  `<bin> server api`). Each command runs its root through `runRoot`, the
  owned process policy `serve.go` now holds — config, logger, boot probes,
  migrate, telemetry, the readiness gate and stop budget, for every root at
  once — handing it two facts read off the root's reach at generate time: a
  root that reaches the database migrates first (a worker root that never
  opens it never runs a migration), and a root whose closure serves no
  probes gets a probe-only listener on the server address
  (`serverkit.NewProbeListener`), so every process answers `/healthz` and
  `/readyz`. A config without `pre_stop_delay` / `shutdown_timeout` reads the
  drain budget through `drainbudget.FromEnv`. `graphkit.Builder.Supervise`
  takes nodes to start before the graph and stop after it. A root whose
  command collides with `version`, `db` or `metrics`, or two roots with one
  command, are generate errors. Declaring roots no longer breaks the build:
  the scaffolded `server.go` is gone (its command is generated), and a
  `serve.go` from before this change — no `runRoot` — keeps its own commands
  while generate says what to add.

- **`forge lint --graph`: the composition graph, judged whole** (composition
  graph, PR 5). It assembles the graph exactly as `forge generate` does and
  fails on an error: a service, package, worker, operator or provider no
  root reaches (never constructed, so a service there is served by no
  process — what the boot-time `RequireComplete` gate caught before the
  graph), and a listener serving a service whose `(forge.v1.service).audience`
  differs from its chain's authenticator's — the authenticator's provider
  func declares it with the new `//forge:audience <name>` (the scaffolded
  `NewUserAuth` is `//forge:audience user`). A provider kept for components
  to come carries `//forge:standby` (the scaffolded `NewORM` and
  `NewHTTPClient` do). The lane runs in the full sweep and is whole-project
  under `--scope`; a legacy-composition project skips it.
- **Least-knowledge rules in `forge lint --conventions`** (composition graph
  §2): `forgeconv-deps-surface` (a Deps interface field declaring methods
  the package never calls through it, read with go/types),
  `forgeconv-no-container-deps` (an `internal/app` type, `cmd.Deps`, a
  `map[string]any` locator or `any` in Deps) and
  `forgeconv-deps-no-downcast` (a type assertion from a Deps field to a
  concrete type). They land as warnings; under `--strict`, deps-surface is
  an error for a foreign interface of more than ten methods with unused
  ones, and the other two are errors.
- **`forge fix narrow-deps <pkg>`** declares, in the package (`contract.go`,
  or a new `deps.go`), the interface holding exactly the methods the package
  calls through each wide foreign Deps field, retypes the field, and writes
  its mock; `forge generate` keeps a `deps.go`'s `mock_gen.go` in step.
  `compose.go` needs no change. A field whose value the package passes on,
  type-asserts, or never calls is left alone, with the reason.
- **Each root's config is its reach** (composition graph, PR 6). Generate
  reads, per root, the config fields its closure reads in `compose.go`, plus
  the process fields `runRoot` reads and, for a root reaching the database,
  the database fields. The roots table carries that set and `runRoot` loads
  with the new `config.LoadReach(cmd, reach)` (`pkg/config`'s
  `RequiredWithin(paths...)` load option), so a worker root starts without
  `DATABASE_URL`. `deploy/kcl/config_gen.k` projects the same set as
  `ROOTS`, with `root_of(name)` (binds a workload to a root and its command)
  and `workloadEnvMap(cfg, w)` (exactly the env that root reaches; a
  `config_secrets` entry it does not reach, or an unknown root, fails the
  render). `fw.Workload` gains `root?: str` (needs `build`, excludes
  `command`). New projects deploy `_api` with `root = "server"`. Only a root
  `AppConfig` is projected; per-binary configs (`binary_config`) get no
  `ROOTS`.

- **`fw.Workload.profiling` (`forge.Profiling`): a typed per-workload
  profiling override.** `wl.worker | {profiling = fw.Profiling {alloc = True, heap_interval = "1m"}}`
  turns a type on or the heap cadence up for one workload; the schema defaults
  to the runtime's set, and `heap_interval` is whole minutes or hours from
  `1m` to `24h`. It renders `FORGE_PROFILES` and `FORGE_PROFILES_HEAP_INTERVAL`
  on every runtime that runs a process; a value the workload's own `env` sets
  wins, and it never turns profiling on where the env has it off.
- **Fast/slow test tiers: `testkit.Slow`, `forge lint --slow-tests`,
  `forge ci test-budget`.** A test is fast (it runs in the blocking
  `go test -short` tier) unless it declares otherwise:
  `testkit.Slow(t, "<what makes it slow>", testkit.Inputs("deploy/**"))`
  skips under `-short` and in the integration lane, runs in the full tier,
  and says so in its skip message. It sits on Go's own `-short`, so plain
  `go test`, IDEs and the test cache are unchanged; a plain
  `if testing.Short() { t.Skip(...) }` still counts. `Inputs` names the
  files a slow test depends on, read from source (string literals) by the
  new `internal/linter/slowtest` analyzer, for a later affected-selection
  tool. Two guards enforce the marker by measurement:
  `forge lint --slow-tests` (opt-in for now) flags a test whose own code — its body,
  `_test.go` helpers, helper files that import `testing`, across packages
  via analysis facts — execs `go`/`forge`/`kcl`/`node`/`npm`/`git`/`docker`/…,
  drives containers or dials an external host with no `testing.Short` check
  on the way; `go test -short -json ./... | forge ci test-budget` fails on
  any unmarked top-level test over `--budget` (default 2s), with file:line.
- **`forge lint --slow-tests`: git against a repo in a temp dir is not slow
  work.** An exec of `git` whose `Dir` (or, with none, an argument such as
  `-C <dir>` / `init <dir>`) comes from `t.TempDir()` or `os.MkdirTemp` is
  no longer reported: such a fixture repo reads nothing the test cache cannot
  see and is usually milliseconds; `forge ci test-budget` still reports one
  that is slow. The directory is followed through locals, struct fields set
  in the same function, functions that return a temp dir, and helper
  parameters across packages (the slow fact carries the parameter). git over
  the checkout is still reported. Findings: forge 146 → 48, reliant
  205 → 111, control-plane 3 → 2.
- **The interceptor chain has a `Deadline` slot, ahead of `Auth`
  (`forge/pkg/serverkit`).** `ChainDeps.Deadline` takes a `serverkit.Deadline`
  — the slot's configuration and its interceptor in one value — and runs right
  after metrics and right before auth, so the RPC's deadline bounds
  authentication: a stalled token-store query or introspection call ends as
  `DeadlineExceeded` instead of holding the request. The default (a nil slot)
  bounds every unary RPC by `DefaultUnaryDeadline` (30s), leaves streams
  unbounded, and logs a unary RPC still running after `DefaultSlowAfter` (10s)
  at WARN, then every `DefaultSlowRepeat` (30s), then once more when it
  completes. `Deadline.Procedures` overrides the budget per procedure (zero or
  negative is none; an entry bounds a stream too), `Unary` moves the default,
  `SlowAfter`/`SlowRepeat` the watchdog, and `OnSlow` replaces its log (to
  count slow calls as well). The server's budget is a ceiling: a client's
  shorter deadline still applies, a longer one does not lift it.
  `serverkit.NoDeadline` drops the slot; any other interceptor in it replaces
  forge's and runs in the same pre-auth position. `observe.Deps.Deadline` is
  the same slot in `observe.Chain`, with the same rule — nil is
  `serverkit.Deadline{}` (logging through the chain's `Logger`),
  `serverkit.NoDeadline` opts out — because `NewChain` builds on it; the type
  is `observe.Deadline`, which `serverkit.Deadline` aliases. NewChain rejects a
  `Procedures` key that is not a procedure (`/pkg.v1.Service/Method`).
  Behaviour change: an existing chain — `NewChain` or `observe.Chain` — gets
  the 30s unary default on upgrade with no edit; the `migrations/v0.1.47`
  playbook says how to declare longer budgets.
- **`(forge.v1.method).timeout` is enforced.** It was documented as the rpc's
  server-side timeout and read by nothing. `forge generate` now projects it
  into `pkg/middleware/procedures_gen.go` as `ProcedureDeadlines`, and the
  scaffolded chain passes
  `serverkit.Deadline{Procedures: middleware.ProcedureDeadlines}`. An existing
  project adopts it by adding
  that one `Deadline:` line to its owned `serve.go` / `providers.go` chain.
- **A typed activity stream: an rpc declares the activity event it records,
  and one interceptor writes it** (`forge/pkg/activity`).
  - **Declaring.** An rpc declares its event with
    `(forge.v1.method).activity`, giving
    `verb`, `target {kind, id, label}`, `env`, `scope` and `detail`. Field
    paths resolve against the request, or against the response when they start
    with `response.`.
  - **Opting out.** `activity: { none: "<why>" }` records that a mutating rpc
    changes nothing worth an event.
  - **CRUD needs no option.** A `Create<E>`, `Update<E>` or `Delete<E>` rpc with
    forge's CRUD shape implies `create`, `update` or `delete` on `snake(E)`.
  - **One resolver.** `activity.Resolve` is the only code that interprets a
    declaration. `activity.IsMutating` decides which rpcs must declare one:
    every rpc except those named with a read verb (`Get`, `List`, `Watch`,
    `Search`, `Query`, `Count`, `Describe`, `BatchGet`) and those marked
    `idempotency_level = NO_SIDE_EFFECTS`.
  - **The interceptor.** `activity.Interceptor` fills the new
    `serverkit.ChainDeps.Activity` slot, after auth and next to the handler. It
    reads the declaration from the method descriptor. When the handler
    succeeds, it writes the event best-effort, taking the actor from the
    caller's claims and `via` from the `Forge-Via` header.
  - **Failures and defaults.** A failed write is logged and counted
    (`forge_activity_write_failures_total`) and never fails the rpc. The default
    slot logs events without storing them. `serverkit.NoActivity` drops the
    slot.
  - **Transactional writes.** `writer: ACTIVITY_WRITER_HANDLER` hands the write
    to the handler: it calls `activity.Record` inside its `RunTx`, so the event
    commits or rolls back with the mutation. `activity.Record` is also the
    explicit write for actors that are not rpcs: a converger, an alert
    transition, CI.
  - **Storage.** `activity.NewStore(db)` writes and lists the `activity_events`
    table, whose DDL is `activity.SchemaSQL`. `List` filters by actor, verb,
    target, env, via and time, and pages by keyset. The store writes through
    `*orm.Client`, so a write inside `RunTx` joins the transaction.
  - **Docs.** The new `activity` skill covers all of the above.
  - **The lint.** `forgeconv-activity-declared` (`forge lint --conventions`,
    error) fails a mutating rpc with no declaration and any malformed
    declaration, such as a path that does not resolve. `forge generate` records
    each rpc's verdict from `activity.IsMutating` and `activity.Resolve` in
    `gen/forge_descriptor.json` (`Activity`), and the lint reads it there, so
    the lint and the interceptor apply the same rules. **Upgrading:** every
    custom mutating rpc in an existing project needs an `activity` declaration
    or `activity: { none: "<why>" }`.
- **Dashboard spec: `bar`, `heatmap` and `sql` panels, `Panel.Formula` and
  `Panel.Limit` (`forge/pkg/dashspec`).** `bar` is a top-N chart (one group
  per `groupBy` value, the `limit` largest by the first series, default 10);
  `heatmap` buckets one numeric field's values over time (one `count` series
  naming the field); `sql` carries one read-only SELECT in `sql`, checked by
  the new `CheckSQL`, which is the alert-rule guard (`alerting.ValidateExpr`),
  and may bind the dashboard's scope through the `SQLParam*` ClickHouse
  parameters (`{from:DateTime64(9)}`, `{to:…}`, `{step:UInt32}`,
  `{env_ids|envs|services:Array(String)}`). `formula` makes a line or number
  panel plot `A / B * 100` over its series (by position, A to J), parsed and
  evaluated by `ParseFormula` / `Formula.Eval` so every reader computes the
  same value (`x / 0` is 0, as in `ratio`). `limit` (1 to 200) keeps the top
  rows of a table or bar. The validator locates every misuse, and a `sql`
  panel's `signal` is optional (`Panel.Signal` is now `omitempty`; every other
  kind still requires it, so existing output is unchanged). HyperDX has no
  equivalent for any of them, so `RenderHyperDX` leaves those panels out, as
  it does the console kinds. `CheckField` now also requires an attribute
  field's key to be 1 to 128 characters (`span.attr.` alone was accepted),
  the rule the Reliant control plane's copy enforced.
- **`forge/pkg/serverkit/drainbudget`: the one reader of `PRE_STOP_DELAY`
  and `SHUTDOWN_TIMEOUT`.** `Parse` (a Go duration or bare seconds; empty is
  unset), `Effective` (zero is the default, negative is none), the env names
  and defaults, and `FromEnv(getenv)`, which returns a `Budget` whose fields
  map onto `serverkit.Config` and errors naming a malformed variable. The rule
  lived unexported in `pkg/deploy`, so a hand-written main copied it, and the
  copy drifted (reliant read `-1s` as malformed). serverkit's `Drainer` and
  the rendered `terminationGracePeriodSeconds` both use it now, and a test
  pins that the grace period equals the budget `FromEnv` reads. Standard
  library only: `pkg/deploy` imports it without linking serverkit.
- **`crud.Repo`'s by-PK statements bind their values, so their text is
  stable.** bun formats every value into the SQL text, and under pgx's
  default statement cache (what `serverkit.OpenDB` opens) each distinct text
  is a new prepared statement: a Get of a new id or an update carrying a new
  value paid an extra Parse/Describe round trip and churned the connection's
  512-entry cache. `Get`, `Update`, `UpdateMasked` and `Delete` now build the
  same bun statement with `$N` markers and run it through `orm.Context`'s raw
  passthrough with the values as bind parameters (each rendered by the
  column's bun appender, so arrays, JSON, bytea, times and enums keep bun's
  semantics): one prepared statement per entity and mask.
  `BenchmarkRepoByPK` (pgx, one session): statements prepared per call
  1.0 → 0.003 for `Update`/`UpdateMasked` and 0.21 → 0.003 for `Get` over 64
  ids; 8.2–9.0 KB → 4.6–5.6 KB per call; allocations 66–79 → 68–86. A model
  implementing a bun model hook stays on bun's executor; bun query hooks
  (bunotel) no longer see these statements, and the repo's own
  `orm.<Op><Entity>` span carries `db.statement` (without values). The `db`
  skill documents the pool mode: keep pgx's default statement cache.
- **`orm.InTx(ctx)` and `orm.Context.BeginDetached`: probe for, and hold, a
  transaction outside `RunTx`'s closure.** `InTx` reports whether ctx carries
  an active transaction (replacing the `AfterCommit(ctx, noop) == nil` probe).
  `BeginDetached(ctx, orm.TxOptions)` — on `*Client`, `*Tx` and the injected
  `orm.Context` interface — opens a new, caller-owned transaction at the given
  isolation that outlives the call that opened it, which a transaction-scoped
  advisory lock released later needs. It never joins the ctx's transaction,
  never retries, and is rolled back when its ctx is cancelled. A hand-written
  `orm.Context` fake must add the method. Documented in the
  `service-layer/transactions` skill.
- **`pkg/pgtest` hands out pgx handles, the driver production runs.** Every
  `*sql.DB` from `pgtest.New`, `NewClone`, `NewFromTemplate`, `NewAtURL` and
  the template build callback is now opened with `pgtest.DriverName`
  (`"pgx"`, jackc/pgx's stdlib adapter) instead of lib/pq, so a DB test runs
  the same array/time scanning, statement cache and error types
  (`*pgconn.PgError`, not `*pq.Error`) as `serverkit.OpenDB`. `orm.NewClient`
  opens pgx too. `forge lint --fixture-drift`, which classified a rejected
  fixture only from a `*pq.Error`, reads `*pgconn.PgError` as well. A test that
  asserted `*pq.Error` from a pgtest database should match `*pgconn.PgError`
  or the driver-neutral `SQLState()` method.
- **`forge lint` catches SQL written for the wrong placeholder dialect.** The
  raw passthroughs (`db.Exec` / `Query` / `QueryRow`) take postgres `$N`;
  everything bun formats (`db.Bun().NewRaw`, the builders' `Where` / `Set` /
  `ColumnExpr` / …, `bun.SafeQuery`, `db.Bun().ExecContext`) takes `?` / `?N`
  and treats every unescaped `?` as a placeholder. Two new convention rules,
  both errors, read string literals and named constants passed to those calls:
  `forgeconv-bun-dollar-placeholder` (a `$1` bun never binds) and
  `forgeconv-bun-literal-question-mark` (a `?` in a SQL comment or string
  literal, or the jsonb `?` / `?|` / `?&` operators, that would consume an
  argument and shift the rest). The `db/crud-overrides` skill documents both
  dialects and the `\?` escape.
- **`testkit.NewPostgresDB`, `NewMigratedPostgresDB` and `LoadFixture` take
  `testing.TB`**, so a benchmark gets the same migrated, isolated database a
  test does. Callers passing `*testing.T` are unchanged.
- **`pgtest.NewFromTemplate` reaps stale templates.** A template used to live
  as long as its server, which on an external `FORGE_TEST_POSTGRES_URL` server
  (shared, never torn down) meant one leaked database per migration edit,
  forever. Each process that uses a template now stamps it
  (`COMMENT ON DATABASE`), and a process's first `NewFromTemplate` on a server
  drops every template unused for longer than `pgtest.DefaultTemplateTTL` (24h;
  `FORGE_TEST_TEMPLATE_TTL` overrides, `0` disables) and every `*_build`
  database whose builder is gone, each under its key's advisory lock. An
  unstamped template from an older forge is adopted, then reaped a TTL later;
  a template reaped under a process that had cached it is rebuilt.
- **`crud.NoReadBack()`: an exec-only `Update` / `UpdateMasked`.** Every
  update reads back, via `RETURNING`, each column it did not write plus every
  GENERATED column, so the entity holds the stored row. For a write whose
  caller discards the entity that is most of the cost: stamping one column of
  a 12-column row went 93 → 39 allocations and 9.5 → 6.5 KB with the option
  (`BenchmarkRepoUpdateMasked_OneColumnStamp`). `Repo.UpdateMasked` now takes
  `...UpdateOption` (Preserve is rejected there: a mask already names what is
  written). The default is unchanged.
- **The composition graph: a new project's `internal/app` is typed, generated
  Go in which every part of the process is a node** (composition graph, PR 3).
  A provider is any `func New<X>(<X>Deps) (T, error)` in the owned
  `providers.go` — the scaffold ships the database pool and ORM, the outbound
  HTTP client, the user audience's `UserAuth` / `UserChain` / `APIListener`,
  and pprof — and it is a node exactly like a handler, package, worker or
  operator. Every Deps field resolves **by type** at generate time (a graph
  input, a config block, a framework seam, or the one node whose value is
  assignable; identity is the Go type, never a name). The owned `compose.go`
  is one constructor method per node, `func (g *Graph) newX() (T, error)`,
  whose value expressions are the graph's edges: forge adds a missing method
  and a missing Deps key and never touches a value. The generated
  `graph_gen.go` holds a memoized accessor per node (`g.X()`), and per root a
  `Build<Root>` that constructs exactly the closure the root's fields reach
  and then seals the graph, and a `Run<Root>` that supervises it under
  `lifecyclekit.Supervise` — each node's Run/Drain/Close/Ready bound in a
  `lifecyclekit.Node` literal read off its type by go/types at generate time.
  A root is a `//forge:root <name>` struct in `internal/app`; with none
  declared, forge generates `Server` — every runnable node nothing depends on
  (the API listener, the workers, the operators) — which is what
  `<bin> server` runs. A missing provider, an ambiguous match (until
  `compose.go` names one), a dependency cycle (named edge by edge; a
  `func() T` field is a lazy edge that breaks it) and a root field nothing
  produces are generate errors. The generated `routes_gen.go` replaces
  `mounts_services_gen.go`'s `MountAll`: one `<Audience>Routes` route set per
  audience (`UserRoutes`, `DaemonRoutes`, …), each a node whose Deps are its
  services, with `MountOptions` per-service options set in `compose.go`.
  New runtime packages: `forge/pkg/graphkit` (`Get`, `Memo`, `Builder.Build`,
  `Builder.Nodes`, `Builder.Supervise`, `Catch`) and, in `serverkit`,
  `Probes` (`/healthz`, `/readyz` over a Drainer and checks that may be
  added after the handler is built, `/metrics`), `Edge` (the CORS /
  security-headers / request-id layers, fail-closed), `Pprof` and
  `SetupTelemetry`.
- **A project scaffolded before the graph keeps generating exactly as
  before.** forge treats an `internal/app` that declares `type Infra struct`
  or `func NewComponents` as the legacy composition and runs the legacy
  generators unchanged (proven byte-identical on control-plane). To migrate by
  hand: move each `OpenInfra` field into a provider func, delete
  `compose.go`, `lifecycle.go` and the `Infra` struct, and re-run
  `forge generate`; the scripted migration is composition graph PR 7.
- **A new project has no per-service, per-worker or per-operator
  subcommands** (design §9.5): `cmd/<bin>/main.go` is a bare `cmd.Execute()`,
  `server` runs the graph's server root, and `serve.go` is the process policy
  around it (config, logger, boot probes, migrate, telemetry, the readiness
  gate and stop budget). Splitting a process is a new root, not a new
  subcommand; one cobra command per root is composition graph PR 4.
- **`serverkit.Listener` and `serverkit.Chain`: the listener and the
  interceptor chain are components, and a process can run several of each**
  (composition graph, PR 1). `serverkit.NewChain(ChainDeps{Auth, …})` is the
  chain the scaffolded `serve.go` used to spell inline — trace → recovery →
  request-id → logging → metrics → auth → audit → rate-limit → extras →
  stream-drain → protovalidate, plus the 4 MiB payload caps. Every slot has a
  working default except `Auth`, which is required (nil is a boot error); a
  default is dropped only by its `Omit` constant (`serverkit.NoAudit`,
  `NoTrace`, `NoStreamDrain`, `NoValidate`). `Auth` is a
  `serverkit.Authenticator` — the interceptor plus the audience it admits
  (`serverkit.AuthFor(serverkit.AudienceUser, interceptor)`).
  `serverkit.NewListener(ListenerDeps{Config, Chain, Routes, Edge, Front, REST})`
  is one address with its own `ListenerConfig` (TLS, timeouts, HTTP/2 stream
  cap, `DrainReserve`, `RedialOnDrain`), its own `Streams`, and the lifecycle
  `Run` / `Drain` / `Close` / `Ready`. `serverkit.Run` is now one `Listener`
  plus the process policy around it, with no behaviour change: an existing
  `serve.go` keeps working untouched, and `Server.Chain` is the new optional
  field a new one sets.
- **`option (forge.v1.service) = {audience: "daemon"}` declares which kind of
  caller a service serves** (default `"user"`), and a listener refuses to
  start when it mounts a service whose audience differs from its chain's
  `Auth.Audience()` — `serverkit.Run` checks the same over `Server.Chain`. A
  daemon credential can no longer reach a user RPC, even through a
  hand-written route set. The audience is in `gen/forge_descriptor.json`
  (`Audience`), in `forge project annotations`, and readable at runtime with
  `serverkit.ServiceAudience`.
- **`lifecyclekit.Supervise(ctx, policy, nodes...)` runs a process's
  components in order and stops them in reverse** (composition graph, PR 2).
  A component implements whichever of the four single-method interfaces it
  has — `Runner` (`Run(ctx)`), `Drainer` (`Drain(ctx)`), `Closer`
  (`Close(ctx)`), `Readier` (`Ready(ctx)`); `lifecyclekit.Component(name, c)`
  makes it a `Node`, and `lifecyclekit.WorkerNode(w)` adapts today's
  `serverkit.Worker` (Run is `RunContext` or `Start`, Close is `Stop`). Start
  runs in list order and waits for each node that reports `Ready` before the
  next, then marks the process ready. The stop is the root's `Policy`:
  readiness flips and the pre-stop pause runs (`serverkit.Drainer`), then in
  reverse order each node drains, has its `Run` context ended and awaited, and
  closes, inside one shutdown budget; `Policy.Flush` (the telemetry flush) runs
  last. Each node writes a `drain: node stopped` line and a `phase=node` sample
  of `forge.server.drain.duration`. A hand-written main can run two
  `serverkit.Listener`s — a user API and a daemon gateway — under it today.
  `serverkit.Drainer.Phase` is exported for the same phase lines.
- `forge doctor`'s payload-cap check reads a `serverkit.NewChain` call as
  capped (it applies the caps itself) and fails a negative cap, which is
  `NewChain`'s spelling of "no cap".
- **`pkg/identity` sign-in codes converge instead of churning.** With
  `Options.SignInCodes`, every pass used to mint a fresh password-reset code for
  each credential-less member, which invalidated the code the caller had just
  delivered and made no pass quiet. `Options.HeldSignInCode` now tells the
  library which members still hold a live code, and those keep it.
  `SignInCode.ExpiresAt` (minting time plus `SignInCodeLifetime`, Zitadel's
  default one hour) says when to re-issue, and `Report.Credentialed` names the
  members confirmed to hold a credential, so a caller can drop their codes.
- **`forge project new --link-forge` finds the forge checkout without a build-time
  path, and takes `--forge-root`.** The bridge needed the checkout this binary
  was built from, recovered from an ldflag or the source path the compiler
  bakes in. Both are erased by `-trimpath`, which the Reliant workspace image
  sets as the Go default (`GOFLAGS=-trimpath`), so `--link-forge` refused for
  every forge built there, and `TestRunNewInPlace_ExistingRepo` and tierguard
  failed unless run with `GOFLAGS=-buildvcs=auto`. The checkout is now
  resolved, first match winning, from `--forge-root <path>` (or
  `FORGE_ROOT`), the ldflag, the compiled source path, the
  `replace github.com/reliant-labs/forge => ../forge` that a host binary such
  as `reliant` was built with (resolved against the directories the binary and
  the process live under), the checkout the executable is inside, and the
  checkout forge was started in. A stated path that is not a forge checkout
  (no forge `go.mod` and `pkg/`, or a module-cache copy) is an error, and the
  refusal when nothing is found names `--forge-root`.
- **A StatefulSet's declared volume size can grow, and the deploy converges it.**
  `volumeClaimTemplates` are immutable, so raising a declared size (a
  `clickhouse_disk = "100Gi"` that was `"50Gi"`) used to fail every apply with
  `updates to statefulset spec for fields other than ... are forbidden`, and the
  only way out was a hand-patched PVC with the KCL left at the old value. Direct
  apply now recovers that rejection the production way: it grows each existing
  claim of the grown template (grow-only, after checking the claim's StorageClass
  has `allowVolumeExpansion`; claims already at or above the size are left
  alone, including ones expanded by hand ahead of the declaration), deletes the
  StatefulSet with `--cascade=orphan` so its pods and claims keep running, and
  re-applies, which recreates the object and adopts the pods — no restart when
  the pod template is unchanged. A shrink, a changed storage class, access mode
  or label, an added or removed template, or a change to another immutable field
  (judged by a server-side dry run with the live templates swapped in) is
  refused with the reason and writes nothing. The logic is the new public
  `pkg/stsresize` (`Decide` is pure; `Converge` runs it over a small `Cluster`
  interface), so a reconciler's converger can run the same procedure before it
  hands a revision to Flux: kustomize-controller dry-runs every object of a
  Kustomization before applying any, so one such StatefulSet otherwise stops the
  whole unit converging, and its per-object force would delete the pods.
- **A raised StatefulSet volume now converges under Flux too: forge renders a
  pre-rollout resize Job.** Direct apply could repair the rejection after the
  fact; a reconciler cannot (Flux dry-runs every object of a Kustomization before
  applying any, so one raised `volumeClaimTemplates` size wedged the whole tree,
  and forge was not in the loop). The render now carries the repair: for each
  (cluster, namespace, delivery unit) that holds a StatefulSet with
  `volumeClaimTemplates` it emits a `sts-volume-resize-<unit>-<hash>` Job, with a
  ServiceAccount, Role, RoleBinding and NetworkPolicy, in the unit's `pre` phase.
  The bundle's `pre` tree is what the `rollout` tree waits on and direct apply
  gates workloads on the same Job, so it runs before the StatefulSet is applied
  by either. It grows each claim smaller than the declared size, then deletes the
  StatefulSet with `--cascade=orphan` so the rollout recreates it with the new
  templates and adopts the running pods; it is a no-op when the sizes match or
  the StatefulSet is absent, and idempotent (the Job name hashes the declared
  volumes). A shrink, or any change to a template other than a larger storage
  request, exits 2: the Job's `podFailurePolicy` fails it at once and the deploy
  stops with the reason. The Job's RBAC is namespace-scoped (`get`/`delete` on
  the named StatefulSets, `get`/`list`/`patch` on PVCs, nothing cluster-scoped);
  whether a claim may grow is learned from a server-side dry-run patch before the
  first write. The script is embedded in `pkg/stsresize` (`Script`, `Build`) and
  tested against `Decide` over one table so the two cannot drift. The image is a
  digest-pinned `alpine/k8s`; `Bundle.statefulset_resize = forge.StatefulSetResize
{image = ..., disabled = True}` replaces or removes it. It is not rendered for
  `lifecycle = "local"`/`"ephemeral"` envs. `forge env deploy`'s preflight now also
  compares each rendered StatefulSet's volumes with the live ones and blocks a
  shrink (or any unconvergeable template change) by name before anything is
  applied (`volume_resize_refused` in `--json`). See `deploy/statefulset-volumes`.
  An env with a StatefulSet gains a `pre` tree and its objects on its next bundle.
- `forge cloud identity status|users|invite <env>`: inspect hosted managed identity,
  page/search users, and email an invitation with explicit `--email` and repeatable
  `--role`. Uses the authenticated org and exact project/environment lookup;
  invitations require a human org admin. No passwords or credentials are printed.
- **KCL: `forge.Frontend.telemetry = forge.BrowserTelemetry {funnels = [forge.Funnel {...}]}`
  declares product funnels.** A `forge.Funnel` is
  `{id, title?, steps, window = "1h", by = "session"}`: 2 to 10 distinct event names (the names the app passes to
  `track()`), a `window` of a number and a unit of s/m/h/d, counted per browser
  `session` or `user`. `forge generate` reads every env's frontends and draws each
  declared funnel as a `funnel-<id>` panel on the project's frontend dashboard
  (`deploy/observability/dashboard-spec_gen.json`, and the release bundle's
  dashboards). A funnel id declared by several envs is one funnel if the definitions
  match, and an error if they differ. Not allowed on a `rn` frontend.
- **KCL: browser telemetry knobs (frontend-observability F4a).**
  `forge.Frontend.telemetry = forge.BrowserTelemetry {...}` gains
  `console_capture` (default `True`; `False` renders `CONSOLE_CAPTURE = "false"`
  into the runtime config), `replay_sample_rate` (default `1.0`, 0..1; below 1
  renders `REPLAY_SAMPLE_RATE`), `sourcemaps` (`"publish"` | `"public"` | `"off"`,
  default `"publish"`: the frontend's source map handling, previously
  unreachable from KCL) and `errors = forge.FrontendErrors {ignore = [...]}`
  (exact exception type, message substring, or `re:` RE2 over the message; an
  issue that matches is born ignored). `forge.ObservabilityRetention` gains
  `replay_days` (14, max 30), `errors_days` (30) and `product_events_days` (90).
  The generated `otel_gen.ts` of both web scaffolds sends the frontend's name
  (`forge.frontend`) and reads the two runtime knobs from `config.js`, so one
  build promotes across envs.
- **A `forge.OnHosted` frontend ships browser telemetry by default.** Its
  runtime config gets `OTEL_ENDPOINT = "/_otel"` (the platform answers it on the
  site's own origin) unless the author named an endpoint (`runtime_config`,
  `config.otel_endpoint`, or the build variable) or switched `signals.browser`
  off. Before, a deployed build sent nothing until the endpoint was declared by
  hand. Other runtimes are unchanged.
- **The release shape records the telemetry declaration.**
  `Shape.FrontendTelemetry` (per frontend: source map handling, error filters,
  funnels) and `ShapeObservabilityPolicy.Retention` are written only when they
  differ from the defaults, so no existing shape or config digest moves. A
  control plane strict-decodes the shape, so both are one negotiated bundle
  feature (`shape-frontend-telemetry`, `BundleFeatureFrontendTelemetry`), and
  `release.BundleReader.LimitShape` leaves them out for a control plane that
  does not name it: on the bundle document, and on the environment declaration
  `forge env build|deploy` send, which asks `GetCapabilities` only when there
  is something to withhold.
- **`forge/pkg/dashspec`: the dashboard spec and its validator are public.**
  The `forge.dashboards/v1` types (`Dashboard`, `Panel`, `Series`, the kinds,
  aggregates, operators and units), `ParseDashboard` (every problem located by
  line, column and path), `ProblemsOf`, `CheckField` and `IsConsoleKind` moved
  out of `internal/obsdash`, which aliases them and is otherwise unchanged. A
  module that reads forge's dashboards validates with forge's own rules
  instead of a hand-kept copy: the control plane's copy rejected every
  dashboard forge#880 generated until it was patched by hand.
  `internal/obsdash`'s HyperDX renderer refuses a field through `CheckField`,
  and a test holds the two to the same vocabulary.

- **`forge env exec <env> --workload <name> -- <argv...>` (#758)** runs a
  local command with the selected workload's resolved configuration, inherited
  stdio/cwd, literal argv, signal forwarding and the child's exit status. The
  default is exactly `api` (the scaffold's `_api.name`); no first-service guess.
  Only OnHost/OnCompose are accepted, before accessing secret providers. Config
  readback and exec share the same local resolution and launched-coordinate
  overlay; host config layers also drive `env up`. Compose shares its host-side
  launcher resolver (secrets < env_file < runtime env), not container env:
  declare host-reachable published addresses; no container DNS/DSN rewriting.

- **Release provenance a console can read without a repository (console v3
  D4/D5).** A cut records its commit's subject and author on the provenance,
  and the commits the release adds over the newest earlier release whose commit
  it descends from (`Release.Commits`: newest 100, `truncated`, and a `total`
  that is unknown in a shallow clone). Every bundle carries a value-free summary
  line and per-section digests for each object (`BundleDoc.Objects`).
  `release.CompareCommits`, `CompareArtifacts` and `CompareObjects` diff two
  releases from those records; ranges compose through their bases, and fall back
  to the releases cut in between on the same branch when a shallow cut broke the
  chain. A scoped deploy (`--target`, `--frontends-only`) records the components
  it moved as `Promotion.Targets`; `release.Decide` treats a promotion of the
  bound release as a move when it moves something new. A scoped deploy of a new
  release is refused where the env's control plane converges promotions (a hub
  or hosted tiers), since it would move more than the scope. A control plane
  must accept the new bundle fields (`objects`, `provenance.commit_subject`,
  `provenance.commit_author`) before a forge that writes them records to it.

- **`forge.ManagedIdentity`: an env's users, declared in KCL, with no app code
  change.** `Bundle.identity` names the roles, the applications that sign users
  in (derived from the env's `api` workload) and the consumers (every service
  workload that can reach the instance); forge records the declaration in the
  release shape (`shape.identity`, names only, omitted when absent so no existing
  shape moves, sealed into the bundle config) and fills each consumer's typed
  config (`jwt_issuer`, `jwt_audience`, `oidc_scopes`, `oidc_client_id`,
  `oidc_redirect_uri`, `idp_login_uri`, `idp_base`, `idp_broker_token`,
  `jwt_roles_claim`, `jwt_jwks_snapshot`) through the new `forge.IdentityRef` env
  source: a reserved managed secret on a hosted workload, a key of the delivered
  Secret `forge-identity-<name>` on a cluster workload (the broker token and the
  JWKS snapshot as re-read files), the secret store for a host-run identity. A
  field the identity fills AND a workload sets by hand is refused. Login is
  `native` (default; `hosted` is accepted and recorded, phase 2), instances are
  private unless asked, `share_with` reuses a sibling env's users within one
  project (no chains), SMTP and seed-user passwords are secret names, social
  providers are reserved. The issuer is `https://<slug>.reliantidentity.com`,
  the slug assigned once by the control plane (`release.IdentitySlug`).
  `forge.ControlPlaneSecret` is generalised beyond `telemetry_token`: the derived
  kinds `identity` (required: pods wait for the first delivery, and
  `forge env shape` says so), `identity_machine_key` and `identity_jwks`, plus
  `keys` and `required`. See `deploy/managed-identity`.

- **One `forge generate` applies the migrations to a shadow database once.**
  Every step that reads the applied schema — the entity join behind the
  frontend pages, nav, service stubs, ORM, CRUD wiring and seed step, the test
  factories, the frontend mock dataset — used to replay every migration into a
  fresh shadow database of its own: about eight replays of one unchanged
  directory per run, close to half of a full run on control-plane (168
  migrations). A run now applies each migration set once, to a template
  database (`schemadef.Template`): readers of the model get a deep copy of the
  introspected tables, and readers that execute SQL get a private copy of the
  database (`CREATE DATABASE … TEMPLATE`), so nothing one reader writes reaches
  another. The template is filed under the digest of the exact migration bytes
  it applied plus the shadow server, so a migration written mid-run (a scaffold
  birth) is applied afresh, never served stale; the server is resolved once per
  run, and the templates are dropped when the run ends. `--timings` reports the
  count:
  `shadow schema: migrations applied 1× (…), reused by N more reader(s)`.
  New library surface: `schemadef.ReadMigrationSet`,
  `MigrationSet.ApplyTemplateAt`, `Template.{Tables,Open,Close,Digest}`, and
  `pgtest.NewClone` / `pgtest.NewCloneAtURL` (copy a database the caller built).

- **An env moves onto the Flux path one delivery unit at a time.**
  `Bundle.hub_converges = [<unit>, …]` lists the delivery units the control plane's
  hub converges from the recorded bundle; `forge env deploy` applies every other
  unit directly. This replaces the env-level "the hub converges this env" boolean,
  which could only say yes or no for the whole env. Direct apply leaves a
  hub-converged unit's objects alone and **prunes against the full render**, so a
  skipped Deployment is never read as an orphan; the rollout wait skips it, and a
  deploy whose every unit is the hub's applies nothing to a cluster and asks for
  no kubectl context. The shape records `units: [{name, applier}]`, the env's
  declaration tells the control plane `hubConvergedUnits` (the old `hubConverged`
  flag is true only once every unit has moved, so a control plane that predates
  units can never converge one forge still applies), and each apply gate records
  `units_forge` / `units_hub`. The `flux-safe` refusal now follows the object's
  unit: an error in a unit the hub converges, a warning in one forge applies.
  Unset, forge keeps its old inference. Declaring a non-empty `hub_converges`
  beside `applier = "forge"` or a `lifecycle` is refused at render.
- **Bound vs live, per tree.** `forge env status` and the deploy plan list each
  tree of the bound bundle (cluster × unit × phase) with who applies it, the
  revision the promotion binds it to, the revision the hub's reconciler reports it
  applied, and the verdict (`converged`, `behind`, `failed`, `unobserved`,
  `forge-applied`). Promotion is intent and convergence is observed: the binding
  is never moved late to make them agree. A control plane that reports one reading
  per cluster is shown as such; a tree it reports nothing for reads `unobserved`.
- **A forge app on a shared, operated identity provider (Zitadel) gets its roles,
  survives an issuer outage at restart, and can rotate the login broker's token
  without one.** Three typed config fields set the behaviour; all are inert until
  set, and Clerk, Firebase and generic issuers are unchanged. `jwt_roles_claim`
  (default `auto`) maps Zitadel's `urn:zitadel:iam:org:project:<id>:roles`
  role-to-org map into `Claims.Roles` (and `Role`, when there is exactly one),
  scoped to `jwt_audience`'s project; the flat `roles` array still wins when a token
  has one. `jwt_jwks_snapshot_file` / `jwt_jwks_snapshot` (+ `_max_age`, default
  7d) deliver the issuer's last-known public keys with a `delivered_at`, so a server
  restarted while the issuer is down starts on them, retries the issuer in the
  background, and switches to live keys on the first success. Live always wins for
  a `kid` it holds; the snapshot adds a key only in a rotation overlap (delivered
  after the last live fetch); a stale, absent or malformed snapshot still refuses
  to start. `idp_broker_token_file` is re-read on every use, with
  `idp_broker_token` as the fallback. Library:
  `auth.JWTConfig.{RolesClaim, JWKSSnapshot, JWKSDiscover}`,
  `auth.JWKSKeyfuncWithSnapshot`, `devidp.Client.TokenFile`. New fields are in
  the scaffold's `config.proto`, so an
  existing project adds them by hand (the `auth` skill has the block and the new
  `SetupAuth`; `Validator.Close` now stops the JWKS refresh).
- **The dev Zitadel moves to v4.19.4** (was v4.16.2) in host-infra, the compose
  `idp` service and its per-platform checksums. 4.16.2 carries open critical
  advisories (account takeover, cross-org privilege escalation). No config or steps changes were
  needed, and the host-infra suite now downloads the real archive and checks it
  against the pinned checksum. 4.18.0 is broken upstream and was skipped.
- **serverkit exposes the listener knobs a streaming server needs.** These
  come from reliant's API listener (P3c G5), and each one used to be
  hard-coded:
  - `Config.ReadHeaderTimeout`, `Config.ReadTimeout` and `Config.IdleTimeout`.
    Zero keeps the defaults (10s / 30s / 120s), and a negative value disables
    the timeout. Over HTTP/2, `ReadTimeout` is a deadline on each stream's
    request body, so the 30s default cuts a client-streaming or bidi call at
    30 seconds. A server with long client streams sets it negative.
  - `Config.HTTP2MaxConcurrentStreams` is the number of concurrent streams
    one HTTP/2 connection may open, over TLS or h2c. Zero keeps net/http's
    default of 250. reliant uses 1000.
- **An open stream no longer holds a forge server's shutdown for the whole
  budget.** `http.Server.Shutdown` waits for every active request, and a
  long-lived one (an SSE response, a websocket, a server stream) never
  finishes on its own: every rollout of an app with one open stream waited out
  `SHUTDOWN_TIMEOUT`, logged `server shutdown error: context deadline exceeded`
  at ERROR from every replica, and exited cutting the stream without a status
  (reliant #773). `serverkit.Run`'s listener now owns a drain registry,
  `serverkit.Streams`, and ends its streams inside the budget with cause
  `svcerr.ErrServerDraining`, while unary requests drain as before. Mark a
  plain-HTTP streaming route with `serverkit.LongLived(h)`; it ends as the
  drain begins, after the pre-stop pause, so its client reconnects to a live
  replica. A stream with something to say first asks for
  `serverkit.Draining(ctx)` — a soft signal while its context is still live —
  and runs until it returns or the deadline minus `Config.DrainReserve` (5s by
  default). `svcerr.Draining(detail)` / `svcerr.ErrServerDraining` is the
  drain's identity (wire code Unavailable), distinct from `ErrUnavailable`.
  `/readyz` now answers `{"status":"draining"}` during shutdown.
- **Connect streaming RPCs end cleanly when a server drains.**
  `serverkit.StreamDrainInterceptor()`, now in the scaffolded interceptor
  chain, binds every server-streaming and bidi handler to the listener's drain.
  A drained stream ends **OK** with the trailer `x-forge-drained: true` — a
  browser client treats Unavailable as a dead connection and may abandon every
  read on it — or **Unavailable** for procedures and services listed in
  `serverkit.Config.RedialOnDrain`, for peers that redial on it. Unary and
  client-streaming RPCs are untouched. The scaffolded `serve.go` is yours, so
  an existing project adds the one line itself: `forge project upgrade list`
  offers v0.1.46 §8.
- **A claimed stream can learn exactly when the drain will end it.**
  `serverkit.DrainDeadline(ctx)` returns the moment `Streams.Drain` moves to
  its hard phase, once the drain has begun. A gateway telling its peers when
  to have reconnected used to compute shutdown deadline − `DrainReserve`,
  which is early whenever the budget is under twice the reserve (the reserve
  then shrinks to half the budget). `DrainHTTP` fixes the schedule before
  `Shutdown` begins the soft phase, so every stream it wakes can read it.
- **A shutdown says where its time went.** `serverkit.Run` used to log
  "server stopping" and then nothing until an error, so a rollout that used
  its whole grace period could not be diagnosed from its own log. Each phase
  now writes one `drain: …` INFO line with `phase` and `elapsed` — readiness
  flipped, pre-stop over, listener drained (with `streams_ended`,
  `streams_claimed`, `streams_hard_ended`, `hijacked_conns_closed`,
  `streams_still_running`), workers stopped, operators stopped, teardown done,
  complete — and records the new built-in histogram
  `forge.server.drain.duration` by `phase`. `Streams.Report()` returns the
  listener's counts for a main that drains its own listener.
- **A main that drains without `serverkit.Run` gets the drain's phase lines
  and metric too.** They used to be written only inside `Run`, so a main
  using `Drainer` + `DrainHTTP` had to hand-log `Streams.Report()`. Each piece
  now writes its own phases to the `Logger` and `Meter` fields it is given
  (nil: `slog.Default()` and the global OpenTelemetry meter): `Drainer.Begin`
  readiness and pre_stop, `DrainHTTP` the listener (via `Streams.Logger` /
  `Streams.Meter`, now with `addr`), the new `Drainer.Complete` the total.
  `Run` uses the same path and adds only workers, operators and teardown, so
  nothing is written twice. The readiness and pre_stop lines no longer carry
  `streams_open` (the listener line's counts cover it).
- **A websocket open at shutdown closes with a status and runs its cleanup.**
  `http.Server.Shutdown` neither waits for nor closes a hijacked connection,
  so the process exit dropped every open websocket — the browser saw a dead
  TCP connection, and the handler's deferred cleanup (a terminal's PTY) never
  ran. A connection hijacked under `serverkit.LongLived` is now registered
  with the drain: `serverkit.AfterDrain(ctx, f)` runs f when the drain begins (a
  websocket handler blocked in a read sends 1012 "service restart" and sets a
  read deadline there), the drain waits for the handler, and a handler that
  ignores the drain has its connection closed by the drain at the end of the
  reserve (`Streams.CloseHijacked`), so its cleanup still runs.
- **A rollout's drain no longer logs at ERROR.** `svcerr.ErrServerDraining`
  (and every `svcerr.Draining(…)`) is now `error_class=canceled`, and every
  logging layer — `LoggingInterceptor`, `LogMiddleware`, and so
  `observe.Chain` with no options — treats it as an expected outcome: written
  like a success, with `expected=true`, never at ERROR or to Sentry. A gateway
  that ends each connected client's stream with `Unavailable("draining")` used
  to page once per client per deploy; apps had to know to declare
  `WithExpectedErrors` themselves. The error counter still counts it, under
  `canceled`.
- **The shutdown sequence is usable without `serverkit.Run`.** A main that runs
  its own listener (a worker with a health port, a gateway) uses the same
  pieces: `serverkit.Drainer` (readiness gate, pre-stop pause, shutdown budget,
  `ReadinessHandler`), `serverkit.NewHTTPServer(cfg, handler, streams)` (the
  listener Run builds, with its drain registry installed) and
  `serverkit.DrainHTTP(ctx, srv, streams)` (the listener's drain). See
  `forge skill load services/shutdown`.
- **A direct apply prunes superseded one-shot Jobs, keeping the newest three of
  each.** A standalone Job is named by the hash of its spec, so every release that
  changes one leaves the previous Job behind, and since a reconciler made
  `ttlSecondsAfterFinished` wrong (the Job re-runs every TTL period) nothing
  removed them: control-plane-prod held ~250 completed Jobs and gained about five
  per deploy. After a full, non-dry-run apply, forge deletes the finished Jobs of
  each base name beyond the newest three (the current release's included). It
  deletes a Job only when forge
  made it (`managed-by=forge` and the `forge.dev/job-name` handle), it is in the
  applied namespace and env, the render still defines that base name, and it has
  finished. A running Job, a Job the render being applied names (a rollback's),
  a CronJob's child, a chart's Job and any other namespace or env are never
  touched, and a `--target` apply prunes nothing. A failure is a warning, never a
  failed deploy. The Flux path needs no code: a superseded Job leaves the render
  and Flux's inventory prune deletes it, which `TestBuild_HashNamedJobsStayPrunable`
  pins by requiring that the bundle never stamps a Job prune-exempt. The plan's
  `object_removed` detail for a Job now says the apply prunes it, where it said to
  "delete it by hand".
- **Per-service Connect handler options: `mountkit.WithHandlerOptions`, and
  a generated `app.MountOptions` value with one field per service.** Before
  this, `serverkit.Server.HandlerOpts` was a single chain shared by every
  service, and `mountkit.Option` could only change the HTTP stack. reliant
  adds a machine-wake interceptor to two of its services (P3c G1), and the
  only way to do that on generated mounts was to disown
  `mounts_services_gen.go`.

  - `mountkit.WithHandlerOptions(...connect.HandlerOption)` adds options to
    one mount, after the shared chain. Connect runs interceptors in the order
    they were added, so the shared chain (recovery, logging, auth) wraps the
    per-mount interceptor. Where Connect lets the last option win (read and
    send limits), the per-mount option overrides the shared one. It works
    with `mountkit.RegisterService` and `serverkit.Server.Mount`. Each mount
    gets a fresh slice, so one mount's options never leak into another's.
  - `mountkit.Resolve(shared, defaultStack, opts...)` is the same rule for a
    caller that registers through its own methods.
  - `mounts_services_gen.go` generates `type MountOptions struct` with one
    `[]mountkit.Option` field per service (the zero value is none). Its
    methods are the mounts, and each is a `MountFunc` as a method value, so
    owned serve code passes the options explicitly:
    `Mount: app.MountOptions{Worktree: wake}.MountAll` for the server, or
    `.MountWorktree` for one service's subcommand. Nothing is discovered by
    name. `(*Components).Mount<Svc>` and `MountAll` are the same mounts with
    no options, so the generated `server` and per-service commands compile
    unchanged.

- **`forge/pkg/identity` converges the content of a Zitadel instance to a
  declared spec.** One library for both halves of managed identity:
  `forge env up` will run it against the dev instance with a bootstrap PAT, and the
  control plane against each customer instance with that instance's owner machine
  key. It reconciles the project (with role assertion), roles, OIDC
  applications (web, SPA, native and the native-sign-in broker app with its
  per-app login route), machine users with keys and expiring tokens, the login,
  password-complexity and lockout policies, SMTP, declared role members as a set
  (revoke first, other roles in a grant kept) and, for local and ephemeral
  instances only, seed users. Every step reads first, so a pass against a
  converged instance writes nothing. It is plain JSON over HTTP with no Zitadel
  Go import, so it stays on the permissive side of the AGPL boundary. Generated
  credentials live behind a `KeyStore` seam and the published values (issuer,
  audience, client ids, a JWKS snapshot, the broker token) behind `Outputs`.
  `Rotate` replaces a broker token or machine key with an overlap window. For
  an existing instance, `Options.Adopt` plus `ProjectSpec.AdoptID` and
  `Application.AdoptClientID` converge it in place and keep the ids other
  systems hold. A `-short`-gated smoke test runs all of it against the real,
  unmodified Zitadel v4.19.4 image.
- **`forge ci gate` starts the longest path first.** Host slots used to be
  granted in plan order (forge's static checks, then a project's extras, then
  the test lanes), so a gate's longest checks waited behind every shorter
  heavy check planned before them: on control-plane the unit suite (~15 min)
  and the integration suite (~22 min under load) queued behind ~25
  slot-minutes of lint, build and render rows. The gate now records how long
  each check's command took (`durations.json` beside the verdict cache, shared
  by every worktree of a repository) and orders the checks that read the tree
  by the longest chain still to run: a check's own recorded time plus the
  longest chain of checks that wait on it. The first run has no history and
  keeps plan order; tree-mutating checks still run first and alone. A slot that
  is free when several checks become ready together now waits 20ms for them
  all to ask before it picks one.
- **`forge generate --steps harness` regenerates only the test harness, in
  seconds.** After a `Deps` edit the next thing you need is each
  `helpers_gen_test.go` (`NewTest<Svc>`, `With<Svc>Deps`, the `Stub<Field>`
  doubles), and the only way to get it was a full run, which takes about 2
  minutes on reliant. The new preset runs the harness step and the steps it
  reads from: config, checksums, and the service list read from the descriptor
  the last full run left. It skips the Tier-1 stomp guard, as `--steps mocks`
  does. A proto or migration change still needs the full run. The harness step
  itself is faster too, in every run: it used to type-check each cross-package
  `Deps` interface's package from source, one load per field. On reliant that
  was 72 of the preset's 74 seconds. It now reads export data for every
  service's interfaces in a single load. The preset takes 10 seconds on
  reliant, and its output is byte-identical to the full run's.
- **The test harness stubs `// forge:optional-dep` interface fields too.**
  `helpers_gen_test.go` emitted a `Stub<Field>` for every required interface
  dep and nothing for an optional one. So the one test that exercises an
  optional dep's non-nil path had to hand-roll its double: reliant's
  model-endpoint `Router` and `Credentials`, and eight trigger deps. Now an
  optional field gets its `Stub<Field>`, with the same fail-closed methods, but
  `NewTest<Svc>` still leaves it nil. A test that says nothing about the field
  runs the code's nil path. A test of the other path passes
  `With<Svc>Deps(Deps{Field: &Stub<Field>{…}})`. An optional field forge
  cannot stub gets no TODO, since nothing requires it.

- **`forge cluster connect` grants one binding exactly what its env renders, in a scope
  the owner chooses, as the binding's own identity.** `--env` names the env whose
  binding this is. `--apply-scope namespace:<ns>[,<ns>…]` (the default, over the
  namespaces the render targets) writes a Role and RoleBinding per namespace;
  `--apply-scope cluster` writes a ClusterRole and ClusterRoleBinding and says it
  is cluster-admin equivalent (it holds `bind` and `escalate` on RBAC). The rules
  are derived from the env's render, one per resource it applies, so a release that
  adds a kind is Forbidden by the cluster until connect is re-run. The subject is
  the binding's own identity: a GCP service account the control plane allocates for
  it (gcp), or a ServiceAccount forge mints per binding (token) — never a shared
  one. The grant no longer carries `impersonate` or the namespace, ServiceAccount
  and Role writes the impersonated identity needed; a re-run prunes what the new
  plan no longer names and removes the legacy shared-identity grant. `--dry-run`
  now prints the exact RBAC diff against the cluster (or `--live-from <capture>`)
  and the permissions it would newly grant. `disconnect` deletes every binding's
  grant, token identity and delivery policy for the cluster, found by label. The
  delivery-secret grant is unchanged apart from its per-binding names.

- **A migration can declare that it breaks rollback, and a project can require
  every migration to declare either way.** `-- forge:breaks-rollback <why>` is
  the counterpart of `-- forge:backward-compatible`: the previous release
  deliberately does NOT keep working on the schema the migration leaves. The
  migrator treats it as it treats a migration that declares nothing; what it
  adds is that the break is a reviewed decision. With
  `database.migration_safety.require_compat_declaration: true`, `forge lint
--migration-safety` fails every migration after the baseline (the newest
  `-- forge:adopts` migration, or the first) that declares neither
  (`migration-compat-undeclared`) or gives no reason, or only a `<why>`
  placeholder (`migration-compat-reason`). A migration declaring both is
  refused whether or not the requirement is on (`migration-compat-conflict`),
  and the migrator reads it as not compatible. `forge db migration new
--backward-compatible "<why>"` / `--breaks-rollback "<why>"` writes the line;
  in a project that requires one and got neither, it writes both choices as a
  comment to replace. Either directive may now separate its reason with a
  colon (`-- forge:backward-compatible: additive`), which before read as no
  declaration at all.

- **`forge.DeliveryPolicy`: what an env's releases must prove, declared per env
  (schema and shape only).** `Bundle.delivery_policy` carries nine controls, each
  `off | audit | enforce` with its own parameters: `trusted_builder`, `signing`
  (org KMS key, a key you hold, or keyless Sigstore), `provenance_sbom`,
  `flux_verify`, `admission_verify`, `signed_promotions`, `vuln_gate` (severity
  policy, KEV, fixable-only, time-boxed exemptions), `bundle_kinds` and
  `approvals` (one person by default; a two-person rule needs declared
  approvers). Controls that cannot block a deploy default to `enforce`
  (`signing`, `provenance_sbom`, `flux_verify`); the rest default to `audit`.
  forge refuses combinations no release could pass (an enforced verifier with
  signing off, an enforced gate over an SBOM that is off, a two-person rule with
  no approvers). The resolved policy is recorded in the release shape as
  `delivery_policy`, omitted when every value is the default so existing shapes
  hash as before. **Nothing enforces it yet**: it is recorded for the control
  plane, and `deploy/delivery-policy` says which control is enforced by which task.
- **A Flux-safe bundle.** Flux re-applies a bundle on every interval and prunes
  what it stops carrying, so some objects that are harmless under `kubectl apply`
  are wrong under it. The bundle build now refuses, and `forge lint` (`flux-safe`)
  reports, a Job with `ttlSecondsAfterFinished` (the TTL controller deletes the
  finished Job and the next reconcile re-runs it: control-plane's temporal-schema,
  temporal-namespace and openbao-bootstrap), a Job whose name carries no hash of
  its spec (its immutable spec wedges every reconcile after the first change), and
  the force annotation on a kind that holds data. These are errors for an env a
  reconciler may apply and warnings for one forge applies itself, so an env that
  builds today keeps building.
- **The build states what the cluster would have defaulted.** A Deployment's
  `strategy` (`RollingUpdate`, 25%/25%) and `progressDeadlineSeconds` (600) are
  now rendered explicitly, by forge's renderer and for a Deployment written by
  hand in `forge.Manifests`, and a `StorageClass`, `RuntimeClass`,
  `PriorityClass` or RoleBinding carries the Flux force annotation
  (`kustomize.toolkit.fluxcd.io/force: enabled`), so a reconciler can recreate
  it on an immutable-field change as direct apply already does. Values you wrote are never overridden. These change
  every Deployment's rendered bytes (and so its object hash) once.
- **Each tree records `budget_seconds`**, the whole-rollout allowance the control
  plane enforces in place of Flux's short per-attempt wait: the largest
  `progressDeadlineSeconds` (rollout) or `activeDeadlineSeconds` (Jobs) among the
  objects the tree is judged on, plus 120 s.

- **Bundle layout v2: one tree per cluster × delivery unit × phase.** A bundle
  used to publish one flat tree per cluster, so a Flux Kustomization per cluster
  applied the whole env in a single batch and could not express what direct apply
  guarantees (a pre-rollout Job completes before any workload changes; the daemon
  cluster before the hub). Every cluster that is not the unclustered (`_`) or
  hosted tree is now laid out as
  `manifests/<cluster>/<unit>/<phase>/<NNN>-<kind>-<name>.yaml` (phase `pre`,
  `rollout` or `post`), and the bundle document carries `trees`: each with its
  `depends_on`, a 90 s per-attempt timeout, a 15 s retry interval and the objects
  its health is judged on. Declare units with `Bundle.delivery_units` (a list of
  `forge.DeliveryUnit {name, after}`) and place a workload or a `forge.Manifests`
  group with `delivery_unit`; an env that declares none puts everything in `base`.
  The phase comes from one classifier (`release.ClassifyPhase`) that the
  pre-rollout gate of `forge env deploy` now also uses, so the two cannot drift.
- **`tree_moved` plan finding.** An object whose tree changes between releases is
  deleted by the Kustomization it leaves and created by the one it joins, with
  nothing ordering the two. A move between trees is a **stop** finding that needs
  `--acknowledge-destructive tree_moved`; the one-time move from the flat layout
  is a single warning per cluster.

- **`flux_chart(placement = flux_placement_delivery_v1())`** places the
  controllers on a dedicated tainted node pool, with `runtime_class_name =
FLUX_RUNTIME_CLASS_GVISOR` for a target that has a sandbox. Never defaulted on.
- **`HelmChart.patches`** merge-patches the objects a chart renders, keyed
  `Kind/name` (the `Bundle.overrides` engine), for fields the chart's values do not
  template, such as a pod's `runtimeClassName`. A key that matches nothing fails
  the render.
- **`forge ci gate` runs checks concurrently, caches verdicts by tree, and
  tests only what a branch changed.** The gate ran its checks one after another
  (one project measured a p50 of 35 min, up to 3 h, on a shared machine). Now a
  check starts as soon as its `after` dependencies have finished; a check that
  rewrites the tree (`verify-generated`, an extra with `mutates_tree`) runs alone
  before the checks that read it; heavy checks each hold a host heavy slot and
  light ones run under `--jobs`. Every check still runs after a failure, and the
  table keeps plan order, with the wall time and a `head:` line. Each check
  logs to `tmp/ci/<lane>/<check>.log`. On a committed tree a check that already
  passed on that tree (any worktree, same forge and pins) is not run again:
  `PASS (cached <sha>)` (`CI_NO_CACHE=1` / `--no-cache` to bypass; a dirty tree
  turns it off). On a branch, `unit-tests` runs only the Go packages whose test
  binaries contain a changed package, and falls back to the whole suite when
  anything but Go source changed, on the default branch, or with `CI_FULL=1` /
  `--full`. New: `CI_ONLY` (checks or groups), `CI_REPORT`, `CI_LOG_DIR`, and
  `ci.gate.env` / `path` / `affected_ignore`; extra checks gained `lane`,
  `group`, `after`, `heavy`, `mutates_tree`, `cache`, `probe`, `skip_exit_code`,
  `env` and `replaces`, enough to express a hand-written ~26-step gate script.
  See `ci/gate` and `migrations/v0.1.46`.

- **Host-wide heavy slots: `pkg/hostslot` and `forge slot`.** On a shared
  machine every heavy job slows the others down — on a 16 vCPU / 32 GiB VM
  `go build ./...` went from 36–50 s beside 0–3 other heavy jobs to 101–155 s
  beside 8 or more, from memory-cgroup reclaim — so heavy work now queues for
  one of N host slots instead of piling up. A slot is an OS file lock (a
  crashed holder releases it); N defaults to min(CPUs / 4, memory GiB / 8),
  read from the cgroup v2 limit when there is one, and `FORGE_HEAVY_SLOTS`
  overrides it (`off` disables). `forge slot run --class heavy -- <cmd>` runs a
  command in a slot and `forge slot status` names the holders and the queue.
  `forge generate` and `forge lint` take a slot on their own, and the
  scaffolded Taskfile runs `test` and `test:integration` under a `SLOT` prefix.
  Anything already inside a slot (`FORGE_SLOT_HELD`, or an ancestor holding
  one) never waits again, so nested heavy commands cannot deadlock. See
  `migrations/v0.1.46`.
- **A no-op `forge generate` skips its steps.** A full run that changes
  nothing records the tree as a verified fixed point in
  `.forge/generate-cache.json` (gitignored, per checkout). The next run that
  finds every input byte-identical prints one "nothing to do" line and
  stops: on control-plane, about half a second instead of about three minutes
  at moderate load (2–5 s instead of 8+ minutes on a heavily loaded box). The
  key covers the work tree as git sees it, the gitignored files generate
  reads or writes (go.work, installed
  node_modules, dotenvs, secrets, `.forge/` state, every other ignored file
  outside a wholly ignored directory), the outputs the verifying run wrote,
  local `replace`/`go.work` source outside the project, the forge executable
  by content, every tool it runs (go, buf and the plugins the buf templates
  name, goimports, node, generate hooks), the environment that steers them,
  and which postgres hosts the shadow schema. Any difference runs every step
  and names what changed. A run that WROTE files never records — the run
  after a change is the one that proves the tree converged — and neither does
  a narrowed or weakened run (`--steps`, `--force`, `--skip-validate`, …).
  `--no-cache` (or `FORGE_GENERATE_NO_CACHE=1`) runs every step;
  `forge ci verify-generated --no-cache` passes it through. `--check` and
  verify-generated consult the record (a recorded fixed point cannot drift)
  but never write one. The check runs before `forge generate` queues for a
  heavy slot, so a no-op never waits behind other agents' builds.
- **`forge generate --timings`** (or `FORGE_GENERATE_TIMINGS=1`) prints each
  step's wall time, slowest first, when the run ends — including runs that
  failed, and runs nobody typed (verify-generated's).

- **`//forge:resolves-caller` declares a project's own caller resolver.** The
  `unscoped_auth` audit counted a handler as resolving the caller only when it
  reached forge's scaffolded seam, `middleware.GetUser` / `ClaimsFromContext`.
  A project whose auth package predates forge (reliant's
  `auth.GetUserIDFromContext`) had no way to say so, and every authenticated
  rpc it moved onto forge's handler model was reported as never resolving the
  caller (P3b friction F18). Put the marker in a package-level function's doc
  comment, beside the code it describes. The audit then counts a handler that
  calls it as resolving the caller, whether through the import that binds the
  declaring package in that file (aliased, plain or dot) or through a helper
  in the handler's own package, and its hint names the declared resolvers.
  The match goes by import path, so a same-named function in an undeclared
  package still does not count. A marker on a method is reported as ignored,
  because a call site does not name a method's receiver type. The
  declarations come from `codegen.DeclaredCallerResolvers`, so other tools
  can read the same declaration. `forge project audit --json` lists them under
  `caller_resolvers`, and `forge project annotations --kind go` documents the
  marker.
- **`forge.HelmChart.namespace_labels` / `namespace_annotations`.** Labels and
  annotations on the Namespace forge creates for a chart, so Pod Security
  Admission (`pod-security.kubernetes.io/enforce=restricted`) can be declared on
  `flux-system`. They converge under server-side apply: a changed value is
  updated, a key you stop declaring is removed, and a key another manager set
  is left alone. `forge.dev/*` and `kubernetes.io/metadata.name` are refused.
  Not available on a `delivery = "bundle"` chart, which has no forge-created
  Namespace.
- **`forge.KubeconfigPolicyRule.resource_names`.** Limits a minted rule to named
  objects (`resourceNames`): `bind` on exactly two ClusterRoles, `get` on
  one Secret. It replaces a hand-written ClusterRole beside the mint.

- **Built-in alerts for workloads and the platform (A6).** Five new
  `forge.Alerts.defaults` ids over the node agent's customer metadata:
  `crash-loop` (restarts grew by 3 in 10m, or a BackOff event), `oom-killed`
  (a restart whose last exit was `OOMKilled`, or an `OOMKilling` event),
  `memory-near-limit` (memory limit utilization above 0.9 for 10m),
  `image-pull-failed` and `evicted` (Kubernetes events). Each is tuned or
  disabled by id like the rest. Their SQL scopes by `reliant.env.id`, which the
  node agent stamps and forge cannot know, so it carries the placeholder
  `{reliant_env_id:String}` for the evaluator to bind (the local check binds
  the env name). An env with `signals.metadata = False` records none of the
  five: there is nothing for them to read. Two more ids,
  `deploy-failed` and `observability-quota`, are raised by the control plane
  from its own events; forge records them as marker rules so your tuning and
  `enabled = False` travel with the release. Tested against ClickHouse 26.8
  with the exporter's real tables.
- **Dashboards ship in the release.** A release bundle now carries every
  dashboard the project declares at `observability/dashboards/`, beside the
  metrics schema at `observability/metrics-schema.json`, inside the same
  manifests layer (a Flux `layerSelector` still selects exactly one layer, and
  nothing a Kustomization `spec.path` reaches is touched). Generated dashboards
  come from `dashboard-spec_gen.json` plus the Custom metrics dashboard drawn
  from the built binary's schema; a renderer-neutral file you own in
  `deploy/observability/dashboards/` (a `"panels"` array) ships as is, and one
  named like a generated dashboard (`shop-overview.json` for
  `shop-overview_gen.json`) replaces it. A HyperDX-format file (`"tiles"`)
  stays local. Every file is validated when the release is cut: a bad file fails
  `forge env build <env> --release` with `file:line:col: path: message`
  errors before a release is left behind without its bundle; a deploy that
  builds nothing only warns. `forge observe dashboards check` runs the same
  validation and lists what would ship.
- **Two best-practice dashboards.** _Workloads_ draws the customer metadata the
  node agent delivers (CPU and memory against requests and limits, restarts and
  the last exit reason, CPU and memory by image tag, Kubernetes events and
  container terminations). _Releases_ splits requests, error rate and latency
  by `service.version` and adds a per-version comparison table. Neither has a
  heatmap. They draw nothing on a local `forge env up` (no node agent, no
  releases).
- **`annotations` on a dashboard spec.** `{"source": "releases"}` declares that
  a dashboard's time-series panels carry deploy markers, drawn by the console
  from the release ledger. Every generated dashboard with a line panel declares
  it. HyperDX has no such concept and the HyperDX renderer ignores it. A `"s"`
  (seconds) unit joins the display units.

- **A squashed forge history is adopted, not refused: `-- forge:adopts forge
<versions>`.** After `forge db squash` replaced a forge history with one
  baseline, every database that history built was refused, and misleadingly:
  "schema at 20260101000002, AHEAD of the newest migration this binary embeds
  (20260201000000)" for a baseline numbered above the history, and "MISSING …
  give it a NEWER version" for one below it. A baseline can now declare the
  forge versions it replaces, the shape of goose's adoption (#649), and
  `forge db squash` writes the list (plus `-- forge:backward-compatible`: the
  baseline builds exactly the schema the release before the squash runs on).
  `migratekit` adopts a database whose schema version is one the baseline
  lists when every listed version has a `schema_migrations_applied` row (a
  database older than that record is judged by its `schema_migrations`
  version, which golang-migrate never applies below): the baseline gets its
  applied row and becomes the schema's version, none of its SQL runs, and the
  migrations after it apply on the same run. One behind the squash (a listed
  version not applied) or past it (a schema version the list lacks) is a
  `*migratekit.AdoptionError` with forge's remedies, and nothing changes. The
  history's rows stay, so the release before the squash, rolled back to,
  still finds its migrations recorded and reads the baseline as a compatible
  schema ahead of it. Adoption runs under the run lock and `appliedLockKey`
  on the run's one session (#706), and finishes an adoption a crash
  interrupted. The migrator refuses, at `Open` and at boot, a forge baseline
  listing a version it still carries (its own number, or a squashed file left
  beside it); `forge lint`'s `invalid-adopts-directive` reports the same, and
  `forge db squash` refuses a `--to` inside the history. Without the
  declaration, a database built by a history the binary does not carry is now
  a `*migratekit.ForeignHistoryError` that says so and names the fix, instead
  of AHEAD or MISSING, and `forge db migrate status` previews both cases
  rather than calling them AHEAD. `Adopted.String()` is the adoption line
  every command prints; the scaffolded `db.go` uses it. Skills:
  db/deploy-migrations ("Squashing a forge history"), db/versioning. On
  re-pin, nothing changes for a project that has not squashed a forge
  history; one that has can re-run `forge db squash` (or add the
  `-- forge:adopts forge` lines by hand) and drop any rebuild-every-database
  plan.
- **`forge db squash --from-dsn`: squash a database another tool migrated.**
  `forge db squash` replays only forge's `*.up.sql`, so a goose history could
  not be squashed: reliant pg_dumped a goose-built database by hand, stripped
  pg_dump's prelude by hand, and typed the `-- forge:adopts goose …` list.
  `--from-dsn <postgres URL>` dumps an existing database instead, whatever
  tool built it, through the same `squashBaseline` lexing that drops pg_dump's
  session prelude and psql meta-commands (#678). pg_dump runs in a
  `postgres:<server major>-alpine` container (`--image` overrides), and the
  password reaches it through the environment, never the command line. When
  the database has `goose_db_version`, the baseline's header declares every
  version goose applied there (`-- forge:adopts goose …`, eight per line), read
  as migratekit's adoption reads the table, and the command checks the file
  parses back to that list. Point it at a throwaway database the complete
  history built (`goose up` on an empty database): its rows become INSERTs in
  every fresh database, so the command lists them per table, and it names any
  table that looks like another tool's history (`--exclude-table` leaves one
  out; `goose_db_version`, an older goose's `goose_db_version_id_seq`, and
  forge's bookkeeping always are). The header names only the history (count
  and version range), so a re-cut writes the same bytes. Rehearsed on reliant's 152 goose migrations: the goose-built database
  is ADOPTED (152 versions verified), a fresh database applies the baseline,
  and their `pg_dump --schema-only` are identical. The db/deploy-migrations
  skill's hand recipe is replaced by the command. On re-pin, reliant can
  re-cut its P5a baseline with it and drop the hand-made dump.
- **`migratekit.Apply(ctx, db, fsys, dir) (Result, error)`: the boot path's run,
  returning what it did.** `AutoMigrate` is now `Apply` plus a log line per
  fact. A command that wants the boot path's policy (a binary embedding no
  migrations is `Result.NothingEmbedded`, not an error; a dirty schema is
  refused before anything runs) can report adoption, a schema ahead, and the
  versions applied without switching to a `Migrator`. It runs on one
  connection borrowed from `db`. `AutoMigrate`'s boot log no longer has the
  separate `migration status` line; `no pending migrations` now carries the
  version.
- **`// forge:custom`: declare an rpc custom whatever its name.** An rpc was
  CRUD whenever it was unary, named `Create<E>`/`Get<E>`/`Update<E>`/
  `Delete<E>`/`List<Es>` and `<E>` had a table and a wire message, and the
  framework guide forbids the only way out (renaming it). reliant has 52 such
  rpcs whose semantics are its own. Put `// forge:custom` on its own line
  above the rpc and it is custom on both sides of the wire: a pb-through stub
  and a scaffold test row, no CRUD shim or op, no entity page, a hook that
  invalidates at service scope, no list-filter lint. It makes no entity, so
  marking every CRUD-named rpc of a table is the per-entity opt-out: the table
  stays plain schema, with no ORM struct in `internal/db` (no `Task
redeclared` against a project's own `Task`), page or seed root. A comment
  marker, like `forge:unmanaged`, because who implements a handler is not a
  fact about the API contract and must not cost the `forge.proto` import.
  Generate refuses a near-miss spelling, the marker on a service or message,
  a trailing marker (protobuf hands a comment under one rpc to that rpc even
  when it was written for the next), a marker the source shows but the
  compiled descriptor lost, and a newly custom rpc whose shim or lifecycle
  test still uses its `crud<Rpc>Op` or create-request factory, naming the
  file and line. `forge project audit` marks each in
  `shape.services[].rpcs[].custom`.
- **`forge project audit` reports rpcs with no handler method
  (`unhandled_rpcs`).** A Service embeds `Unimplemented<Svc>Handler`, so an
  rpc of a managed service with no `*Service` method compiles and serves
  `CodeUnimplemented` with no stub saying so, invisible to `orphan_stubs` and
  `shapes`. The category names each one (warn), and lists a service whose
  struct embeds another type, which may promote the method, as unresolved
  rather than accusing it.

- **`forge lint --show-suppressed`: every suppression the project declares, in
  one list.** The `contracts/package-markers` skill told users their
  allowances were "reported by `--show-suppressed`", and `forge lint` answered
  `unknown flag`. It now lists, with file:line, what each covers and its stated
  reason: `forge.yaml` `lint.rules` entries set to off or warn and
  `contracts.exclude` paths, `//forge:exclude-contract` markers,
  `forge:lint-disable-file` / `-next-line` / block and `//nolint:` directives,
  `-- forge:allow-destructive` / `-- forge:allow-unsafe-not-null` migration
  pragmas, and `// forge:optional-checked`. Each source is read by the code
  that honours it (`suppress.Declarations`, `migrationlint.Allowances`,
  `codegen.FindExcludeContractMarker`, the optional-deps guard's own matcher),
  so the list cannot disagree with the linters. Hand-written files only;
  generated files, `testdata`, `node_modules` and `vendor` are skipped.
  Read-only: it runs no linter and exits 0. `--json` and `--scope` combine
  with it; a lane flag, `--quiet`, `--gate-json` or package paths are refused.
- **`alerting.RuleSpec.KeepFiringFor` (`keep_firing_for`)**: holds a firing alert open that long after its series stops returning, like Prometheus's rule field of the same name. The shape's `alerts[]` (#684) declares it, so the evaluator now honours it instead of silently ignoring it. The one-evaluation flap damping every rule already had is the floor.
- **`(forge.v1.config).env_var_aliases`: a config field read from fallback env
  var names.** A field reads `env_var`, then each alias in order, and the first
  one set wins. This replaces hand-written chains such as
  `RELIANT_CONTROL_PLANE_URL`, else `CONTROL_PLANE_API_URL`, else
  `CONTROL_PLANE_BASE_URL`. Each alias is
  `{name: "...", deprecated: bool}`. A permanent alias (`NODE_ENV`) is read
  silently. A deprecated one prints a stderr line at load whenever it is set,
  naming `env_var`, whether it supplied the value or was shadowed. Aliases sit
  in the env layer (below the flag) and follow its rules: `""` is unset, and a
  malformed value in the winning name is an error, never a fall-through.
  forge's own setters keep to `env_var`: the KCL env map and the secret store
  key name it alone. Flag help now lists the env vars that set a flag,
  permanent aliases included (`--environment string   … [env: RELIANT_ENV,
NODE_ENV]`). A required-field error names every alias. `forge generate`
  refuses an alias that repeats any env var or alias another field of the same
  process reads (a command config counts its binary's root config), repeats
  the field's own `env_var`, has no `env_var` beside it, is not a variable
  name, or sits on a frontend config field. New proto message
  `forge.v1.EnvVarAlias`; `ConfigField.EnvVarAliases` joins
  `gen/forge_descriptor.json` (omitted when empty). The typed-config guardrail
  is name-agnostic, so a raw `os.Getenv` of an alias is flagged like any other.
- **`alerting.QueryOptions.Limits` and `chquery.Scan`**: the per-query limits without `readonly`, and the row reader behind `chquery.Run`, for a `Querier` that runs as an impersonated ClickHouse user (`EXECUTE AS`). Such a Querier cannot send `readonly` (a readonly session refuses the `EXECUTE AS` statement itself); the target user's profile contains the query instead. `Settings()` is now `Limits()` plus `readonly = 2`.

- **Alert rules, declared per env: `forge.AlertRule`, `forge.AlertRoute`,
  `forge.AlertDefault`.** On `forge.Observability.alerts = forge.Alerts {rules,
defaults, routes}`. A rule is the Prometheus shape with the condition inside
  `expr`, a single native ClickHouse SELECT over the OpenTelemetry tables whose
  every row is a firing instance (non-`value` columns are labels, `value` the
  sample); `severity` is a label (critical | warning | info, default warning).
  Render refuses: missing fields, a non-duration `for`/`interval`, an interval
  under 1m, an `expr` that is not one SELECT, reserved labels (`alertname`,
  `reliant_*`), duplicate names, a route receiver that is a URL or a token, and
  routes with no default (empty-`match`) route. Routes name receivers; secrets
  live in the control plane.
  `forge generate` writes `deploy/observability/alert-defaults_gen.json` and
  `forge env shape` resolves four **generated defaults** per env from it (error
  rate and p95 latency from the unsampled `rpc.server.*` metrics, service silent
  only for services with steady traffic over the previous 24h, frontend JS error
  spike against the 1h baseline), each tunable or disabled with
  `Alerts.defaults`. They route to in-app + Slack, never a pager. The release
  shape gains optional `alerts` (rules from the user and the enabled defaults,
  `source: user|default`, `pkg/alerting`'s RuleSpec JSON) and `alert_routes`, for
  the control plane to evaluate; a shape that declares none encodes and hashes as
  before. `output.observability.alerts` is a new optional render-contract key.
  See `observability/alerts` and `migrations/v0.1.45` section 9.
- **Observability opt-out: `enabled = False`, or per category.** Hosted
  observability is on by default; `forge.ObservabilitySignals` gains `metadata`
  (customer metadata: pod CPU/memory against limits, restarts and last exit
  reason, events, image and version, collected by the platform's node agent) and
  `browser` (the frontend SDK) beside `traces`, `metrics`, `logs` and `profiles`.
  A disabled signal renders `OTEL_<SIGNAL>_EXPORTER=none`; `enabled = False`
  renders `OTEL_SDK_DISABLED=true`; `browser` (or everything) off renders
  `OTEL_ENDPOINT=off` into every frontend's runtime config and build variable.
  The resolved policy is recorded in the release shape as `observability_policy`
  (`{enabled, disabled[]}`, omitted when nothing is opted out), so the platform
  enforces it at the source. Disabled data is never collected, stored or billed.
  **`signals.replay` is the one opt-IN category** (default `False`): the platform
  drops browser session-replay events unless the env opts in (`opt_in` in the
  policy).

- **`pkg/alerting`: a SQL alert-rule evaluator in the Prometheus shape.** A
  rule's `expr` is one ClickHouse SELECT; every row it returns is a firing
  instance, its non-value columns the labels and its `value` column the sample.
  The package owns the server-side guard (single SELECT, no table functions
  that read outside the owner's database, `readonly=2`, `max_execution_time`,
  `max_result_rows`), label protection (`reliant_*` is stripped from rules and
  columns; the `RuleSource` supplies identity labels, applied last), the
  inactive → pending → firing → resolved state machine with one-evaluation flap
  damping, a jittered scheduler sharded over `pkg/lease`, and an Alertmanager v2
  client. It knows nothing of orgs, billing or any particular database: the
  owner key (whose data a rule queries) is an opaque string, and `Querier`,
  `RuleSource`, `Notifier` and
  `StateStore` are interfaces declared in the package. Ships `RuleSpec` (the
  rule model), `FileRuleSource` (hot-reloaded rules file, keeps the last good
  rules), `chquery` (a ClickHouse `Querier` for one owner), `pgstore` (Postgres
  `StateStore` and its schema) and `MemoryStore`.

- **`Bundle.applier = "forge"`: a declared self-applied platform env.** A real
  environment forge applies on purpose and permanently, for an env whose own
  control plane must not apply it (control-plane's `prod`: a hub applying the
  env that runs the hub is circular). It is exempt from the planned
  F-REFUSE-DIRECT, is **never recorded hub-converged** however fully its
  clusters are bound to connected clusters, and is recorded in the shape
  (`shape.applier`). Setting it beside `lifecycle` is refused: they answer one
  question opposite ways. `output.applier` is a new render-contract key (null
  when undeclared); every `render_contract` golden gains `"applier": null`.
  See `deploy/shape` and `migrations/v0.1.45` section 8.

- **Telemetry credentials rotate with no restart.** `forge/pkg/observe`
  honours `OTEL_EXPORTER_OTLP_HEADERS_FILE` (and
  `OTEL_EXPORTER_OTLP_<SIGNAL>_HEADERS_FILE`): a file in the
  `OTEL_EXPORTER_OTLP_HEADERS` format, attached per request on all four signals
  (traces, metrics, logs, profiles; HTTP via a RoundTripper, gRPC via per-RPC
  credentials) and re-read when its mtime changes (stat at most every 5s, no
  goroutine). Headers in `OTEL_EXPORTER_OTLP_HEADERS` win over the file. A
  missing or unreadable file exports without its headers and logs one WARN per
  minute; it never fails or blocks the app.
  On a cluster, `forge.ObservabilityDestination.token_secret` mounts the
  node agent's bearer token as a file (Secret volume, no `subPath`) read by
  `bearertokenauth{filename}`, which re-reads it on change; it is exclusive with
  `headers_secret`, which is still read once at start. Verified against
  opentelemetry-collector-contrib 0.162 with a kubelet-style symlink swap
  (`RUN_HEADERS_FILE_SMOKE=1 go test -tags integration -run TestHeadersFileSmoke ./pkg/observe/`).
  Rendering the file mount for a workload's own volume waits on
  `forge.ControlPlaneSecret`.

- **`forge cluster connect --delivery-secret <ns>/<name>` grants the control
  plane least-privilege write access to declared Secrets.** Per namespace, a
  Role with name-pinned `get/update/patch/delete` plus `create`, and a
  fail-closed ValidatingAdmissionPolicy that admits only the declared
  namespace/name pairs, only as `Opaque`, for the delivery identities only.
  `--delivery-subject` binds an optional dedicated identity. Off unless named;
  re-running is an idempotent upsert; `--dry-run` prints every object;
  `disconnect` removes the grant.

- **`pkg/lease` and `lifecyclekit.Singleton`: run a background worker on any
  number of replicas and have exactly one do the work.** A Postgres
  advisory-lock lease (`lease.New(db, opts).Run(ctx, name, fn)`): one replica
  leads, the others stand by and take over within `RetryInterval` of the holder
  exiting, or at once when its database session dies, with a heartbeat that
  cancels a leader whose session was swapped or dropped (overlap after a
  partition is bounded by `HeartbeatInterval`). `lifecyclekit.Singleton(l, w)`
  wraps a `serverkit.Worker` in a named lease. It needs no schema, no
  Kubernetes RBAC and no new infrastructure, and behaves the same under
  `forge env up`, compose and a cluster. The `workers` skill says which workers
  need one (and which must not take one). Tested against real Postgres,
  including backend termination.

- **Lean scaffolded CI over a local gate: `task ci`, `task ci:checks`,
  `forge ci gate`.** The scaffolded `ci.yml` was nine jobs (lint, test, build,
  verify-generated, deployability, vuln-scan, license-check, docker-build, e2e),
  each repeating checkout, setup-go, cache restore and the forge install, and
  GitHub rounds every job up to the whole minute: the one project generated from
  it cost about $850/month at its October pace. It is now `changes`, `checks`
  (one setup, then `task ci:checks`), `test` (`task test`) and `integration-test`
  (`task test:integration`, PRs only, only when the repo has `//go:build
  integration` files), plus `docker-build` and `e2e` where the project has them;
  `changes` skips the heavy jobs for a docs-only change, every job (in every
  scaffolded workflow) has `timeout-minutes`, and the workflow is a thin wrapper:
  run `task ci` locally for the same verdict. `forge ci gate [checks|test|
  integration|all]` is the runner, and forge owns the check list and the tool
  pins (golangci-lint, buf, govulncheck, go-licenses, built into forge's tool
  cache; a copy on PATH at another version, or a golangci-lint built with an
  older Go than `go.mod`, is not used). Every check runs even after one fails,
  a summary table is printed and appended to `$GITHUB_STEP_SUMMARY`, and the
exit status is non-zero if anything failed. A check that could not run is
`SKIPPED`, not a pass, and fails the gate unless named in `CI_SKIP`. Add your
own checks under `ci.gate.extra_checks`in forge.yaml.`ci.yml`is scaffold-once,
so existing projects adopt this through the new section in`migrations/v0.1.45` (`forge project upgrade list`).
- **A database that is not up yet no longer crash-loops the server.** The
  startup connect (`serverkit.AutoMigrateContext`, the scaffolded
  `openDatabase` via `serverkit.OpenDB`) retries with capped exponential
  backoff and jitter for `DB_CONNECT_TIMEOUT` (new config field, default 5m)
  instead of failing on the first refused dial, logging one WARN per 15s
  bucket with the error class and INFO with elapsed time on success. The
  scaffolded `Serve` binds the listener first (`serverkit.StartBootProbes`):
  `/healthz` passes and `/readyz` returns 503 naming `database` until `Run`
  takes the address over. Only a database still unreachable at the deadline
  exits non-zero (`*serverkit.ConnectTimeoutError`). The rendered default
  startup probe is now `/readyz` with a 360s window, covering the 5m wait;
  a prod rollout restarted three services over a PgBouncer that was seconds
  late. `serverkit.AutoMigrate` keeps its signature (no boot probes).
  Existing projects own `serve.go`/`providers.go`: see the PR for the edits.
- **A typed observability destination: `forge.Observability` on the Bundle.**
  An environment declares where its telemetry goes (an OTLP endpoint, the
  protocol, and a `headers_secret` reference, never an inline secret), which
  signals ship, trace sampling (errors always kept) and retention hints. Forge
  renders the plumbing per runtime; apps keep exporting OTLP to a local endpoint
  and never learn the backend. Unset means telemetry off with no dangling
  endpoint. Host and compose: the local ClickStack stores by default, and a
  destination swaps it for an `otel-forwarder` service rendered from the
  declaration. Clusters (k3d or any `ClusterTarget`): a node-agent DaemonSet
  (OTLP receiver, filelog of container stdout, kubeletstats, k8sattributes for
  enrichment only, the pinned contrib 0.162 image) with a node-local Service
  (`internalTrafficPolicy: Local`); client-supplied `k8s.*`/`reliant.*` resource
  attributes are deleted before enrichment. `forge.OnHosted`:
  forge renders no agent and emits only the `OTEL_*` contract. A headers secret
  nothing supplies, a workload that also exports OTLP logs, and a host process
  with no local port are refused at render. `forge.OTEL_ENV` no longer points at
  `otel-collector.observability:4317`, which nothing deployed. See
  `observability/destination` and `migrations/v0.1.45`.
- **Changed:** the OTLP endpoint/protocol pair `forge env up` gave host
  processes is now derived by that declaration (`ObservabilityEntity`) instead
  of the removed `clickstackHostOTLPEnv`.
- **`forge.yaml` `generate.hooks`: run your own commands as part of `forge generate`.**
  The escape hatch for a generator forge does not own, such as a query
  generator kept while porting onto the ORM, a project codegen tool, or a docs
  dump. Each hook is an argv (`command: [sqlc, generate]`; no shell, so
  quoting is the same on every platform), an optional project-relative `dir:`,
  and the `writes:` paths it produces. Hooks run in declaration order after
  forge's codegen and before `go mod tidy` and the validation build, so their
  output is tidied and compiled in the same run. A non-zero exit fails the
  generate. Declared `writes:` join the rollback journal, so a failed generate
  restores them like forge's own output. See `architecture`, "The Generate
  Pipeline".
- **migratekit adopts a database goose already migrated.** A project leaving
  goose squashes goose's history into one first-migration baseline and lists
  every goose version in the baseline's header:
  `-- forge:adopts goose <version> …` (the line repeats to wrap).
- **Continuous profiles go to ClickHouse, pushed by the app (owner decision: push by default, no Pyroscope).**
  `pkg/observe` now profiles every process that has an OTLP endpoint: a 10s CPU
  profile plus heap and goroutine snapshots about once a minute (jittered),
  converted to OTLP profiles and POSTed to `OTEL_EXPORTER_OTLP_PROFILES_ENDPOINT`
  (a full URL; unset, the base endpoint gains `/v1development/profiles`). On by
  default whenever an endpoint is set; off with `OTEL_PROFILES_EXPORTER=none` or
  `observe.Config{ProfilesDisabled: true}`. The loop never blocks or crashes the
  app: own goroutine, panics recovered, a TCP probe before each cycle, exponential
  backoff to 15 min, and the CPU profile is skipped when another is running.
  Measured: ~90 ms CPU and 1.5 MB per conversion (~0.15% of a core), ~8.5 MB/day
  of ClickHouse per instance. The redundant `samples` sample type is dropped, a
  profile ID is set, and the `trace_id`/`span_id` pprof labels that
  `TracingInterceptor` (and the new `observe.ProfileLabelsMiddleware`) put on
  request goroutines become OTLP links. **Pre-release pin:** the profiles format
  is `v1development`, so contrib `pkg/translator/pprof` and collector
  `pdata/pprofile` are pinned together at **v0.162.0**, the same version as the
  local `otel-profiles` collector; bump all three in one change.
- **`otel-profiles` in the scaffolded `docker-compose.yml`** fills the seam left
  for it: stock contrib collector 0.162.0 (digest-pinned) with
  `--feature-gates=+service.profilesSupport`, OTLP in, the `clickhouseexporter`
  out to the ClickStack ClickHouse with its existing credentials. Compose
  services get `OTEL_EXPORTER_OTLP_PROFILES_ENDPOINT`; for host processes the
  typed declaration derives it (`forge.Observability.profiles_port`, the port
  `dev/main.k` publishes) unless you chose an OTLP endpoint, protocol or
  profiles endpoint yourself. **Profiles are on by default with the local
  ClickStack and governed by `signals.profiles` elsewhere:** `signals.profiles`
  is now unset by default, meaning on when there is no destination and a
  `profiles_port`, off otherwise (rendered as `OTEL_PROFILES_EXPORTER=none`);
  an explicit value wins. `True` with the local ClickStack but no
  `profiles_port` is refused at render. The compose `otel-forwarder` gained the
  `service.profilesSupport` gate so `signals.profiles = True` with a
  destination starts. See `observability/profiles` and `migrations/v0.1.45`.
  `deploy/observability/profiles-schema.sql` (yours) creates the raw
  `otel_profiles` table (72h TTL) and two materialized views, deduplicated
  stacks and per-minute totals (30d TTL), idempotently, on every up.
- **`forge observe profile`** exports an aggregated profile (a service over a
  time range, or one trace) as pprof (`go tool pprof -http`), speedscope JSON, or
  collapsed stacks; `--sql` prints the query. The query and the writers are in
  the new `pkg/profilequery` for reuse by other tools.

  On the normal `db migrate up` and `AutoMigrate` paths, a database with a
  `goose_db_version` table and nothing yet in `schema_migrations` is checked
  against that list:

  - **Exactly the listed set:** the baseline is recorded as applied without
    running its SQL, and later migrations apply on the same run.
    `Result.Adopted` is set and `AutoMigrate` logs `ADOPTED`.
  - **A listed version missing, or a version applied that the list lacks:**
    the run refuses with `*migratekit.AdoptionError`. It names the versions,
    says how to fix each case, and changes nothing.

  The check is set membership, never "the newest version matches", because
  goose applies out of order. A version counts as applied when its latest row
  says so, which is how goose reads its own table. goose's table is never
  modified, so the last goose release remains a safe rollback target. After
  adoption, goose's table is never read again.

  A malformed declaration, or one on any migration but the first, is refused
  at `Open` and at boot on every database. `forge lint` reports the same at
  review time as the new `invalid-adopts-directive` rule. The scaffolded
  `db migrate up` prints the adoption. `forge project migrate import --from
goose` now warns that renumbering re-runs history on a database goose
  already migrated. See the `db/deploy-migrations` skill, "Adopting a database
  another tool migrated".

- **Adopt forge one service at a time: `// forge:unmanaged`.** A full-line
  comment above `service X {` takes that service out of forge's service model.
  buf still generates its code and it stays in the descriptor, but `forge
generate` scaffolds nothing service-scoped for it: no `internal/handlers/<svc>/`
  or rpc stubs, no mocks, CRUD wiring or entities, no mount, compose entry or
  subcommand, no frontend hooks or pages. `forge scaffold` skips it and refuses
  `scaffold service|rpc|entity --from-proto` on it, `forge lint`'s
  list-filter-optional rule and `forge project shapes` treat its rpcs as not
  forge's, and `forge project audit` lists every one under
  `unmanaged_services`. Its rpcs' `auth_required` still projects into
  `pkg/middleware/procedures_gen.go`, because whether an rpc is public is part
  of the contract whoever serves it. Before this, the first `generate` on an
  existing server stubbed every rpc of every service at once — 307 stubs on
  reliant. Delete the line to adopt the service. A near-miss spelling, or the
  marker on an rpc or message, fails generate. `codegen.ParseServicesFromProtos`
  now returns managed services only; `ParseDeclaredServices` returns all.
  See the `migration` skill, "Adopting in place".
- **`//forge:not-a-component: <why>` takes a contract package out of the server
  composition and keeps its contract.** Every `internal/<pkg>/contract.go`
  package used to be treated as a server component, so a package only the CLI
  or a daemon uses (a browser login flow whose `Deps` are a credentials
  directory, an `OpenURL func(string) error` and an HTTP doer) failed
  `forge generate` with `Cliauth.Deps.Dirs (credentials.Dirs) has no provider`
  until its collaborators were wired onto the server's `Infra`. A marked
  package keeps `contract.go`, the contract lint, `mock_gen.go` and (with
  `// forge:constructor`) its decorator; `compose.go` never constructs it,
  never resolves its `Deps` and gives it no `Infra` field, and it gets no
  `NewTest<Pkg>` factory. A server component that requires it by type fails
  generate naming the marker, and `forge lint` refuses a bare marker
  (`forge-not-a-component-reason`) or one where composition does not read it
  (`forge-not-a-component-scope`: a handler, worker or operator, beside
  `//forge:external-component`, or a package with no `contract.go`). When an
  unmarked package's `Deps` have no provider and no service, worker or
  operator reaches it, the missing-provider error names the marker as a
  second remedy. `forge project audit --json` reports `uncomposed_packages`
  and `forge project graph` a per-package `composition`. See the `contracts`
  skill, "Packages the server does not have".
- **Config scoped to one subcommand of a binary:
  `(forge.v1.binary_config).command`.** A binary whose subcommands run as
  separate processes (`reliant server api`, `reliant server worker`) can now
  give each process its own config instead of one surface every role links:
  `{binary: "reliant", command: ["server", "api"]}`. The binding is keyed on
  `(binary, command)`. The binary's root config (no `command`) stays the
  binary-wide surface every process loads; a command config's leaves register
  as LOCAL flags on that subcommand (`Register<Msg>Flags(cmd)`), and
  `Load<Msg>(cmd)` refuses to load from any other command
  (`config.CheckCommandPath`), which is where a mistyped path surfaces: a
  cobra tree is assembled at runtime, so generate checks the path's shape
  only. Generate refuses two messages for one `(binary, command)`, a
  malformed path, and a root and command config of one binary declaring the
  same env var or flag. In KCL each config keeps its own `<msg>EnvMap`, and a
  binary with command configs also gets a `<Bin>Process` bundle and
  `config_gen.<bin>ProcessEnvMap(cfgs, argv, config_secrets)`, which projects
  one workload's env from its own `command + args` (root config plus the
  longest matching command config) and routes each `config_secrets` name to
  the config that declares it. New projects' `config.k` scaffolds the bundle as
  `<bin>_process`. See the `binaries` skill, "One binary, several processes".
- **Generated HyperDX dashboards.** `forge generate` now derives dashboards
  from the project's services and writes them to
  `deploy/observability/dashboards/*_gen.json`, where the local ClickStack
  already loads them: an overview (request rate, error rate, p50/p95/p99 per
  service, top errors, error logs), one dashboard per service (a
  requests/error-rate/latency row for every rpc, DB calls, Go runtime, logs), a
  frontend dashboard (JS errors, sessions, web vitals, page load, browser API
  calls) and a saved error-log search per service. Everything filters on
  `service.name` and `deployment.environment.name`. A hand-written
  `<name>.json` beside a `<name>_gen.json` takes it over; forge never writes a
  file there that does not end in `_gen.json`. The model is a renderer-neutral
  `Spec` (`internal/obsdash`, also written to
  `deploy/observability/dashboard-spec_gen.json`) that HyperDX JSON is rendered
  from, so another renderer can draw the same dashboards. Tiles name their
  source (`Logs`/`Traces`/`Metrics`); the compose entrypoint binds the names to
  this database's source ids. Alert definitions (error rate, p99, no data) are recorded in the spec's
  `alerts` as `pending`, because HyperDX 2.40 never evaluates an
  alert declared in a provisioned file (hyperdx PR #3233). See skill
  `observability/dashboards`.
- **Frontend builds are told what they were built from.** Every frontend build
  forge runs gets `FORGE_SOURCE_REPO`, `FORGE_SOURCE_REF`, `FORGE_SOURCE_COMMIT`
  (the GitSource pin and the sha it resolved to) and `FORGE_RELEASE` (the
  deploy's bound release), always present and empty when unknown. A GitSource
  is fetched shallow with no tags, so a tag-pinned build could not name its own
  version and the release name never reached a build at all; reliant-web
  shipped "version unknown" to prod. A local source override reports no source.
  See `docs/cross-repo-sources.md`, "What the build is told about itself".
- **`forge storage gc` reclaims dangling images and anonymous Docker volumes.**
  Dangling images (untagged, used by no container, built over an hour ago) are
  removed by every pass, the automatic ones included. Anonymous volumes (the
  daemon's `com.docker.volume.anonymous` label AND a 64-hex name, plain `local`
  driver, mounted by no container, seen unused for `anonymous_volume_unused`,
  default 14 days) are removed only by an explicit `forge storage gc --apply`;
  automatic passes only record when each was first seen unused. Named volumes
  are never removed. Every removal goes through the pass's delete governor and
  the new `max_docker_removals_per_pass` cap (default 100), and a daemon error
  reporting EMFILE/EIO/ENOTCONN backs the pass off. `storage.Runner.ReapWorktrees`
  is renamed `Explicit`. See `docs/runbooks/storage-lifecycle.md`.
- **`pkg/observe` merges the standard `OTEL_RESOURCE_ATTRIBUTES` and
  `OTEL_SERVICE_NAME` into the OpenTelemetry resource** (`resource.WithFromEnv`).
  The deployment environment is the forge env name, delivered by the platform as
  `OTEL_RESOURCE_ATTRIBUTES=deployment.environment.name=<env>`; it is not derived
  from the CORS/HSTS `environment` mode field, which cannot tell staging from prod.

- **BREAKING: `pkg/observe` honours the standard OTLP environment.**
  `OTEL_EXPORTER_OTLP_{ENDPOINT,PROTOCOL,HEADERS}` and the per-signal variants
  now configure the exporters: `http/protobuf` is the default, `grpc` is
  supported, and headers reach the wire (previously gRPC only, no headers).
  The default protocol flips from gRPC to `http/protobuf`: an existing
  `:4317` endpoint with no `OTEL_EXPORTER_OTLP_PROTOCOL` must now set
  `OTEL_EXPORTER_OTLP_PROTOCOL=grpc`.
  `OTEL_SERVICE_NAME` now overrides the compiled-in service name, and
  `OTEL_SDK_DISABLED=true` turns export off. `Config.OTLPEndpoint` still
  overrides the endpoint; with no endpoint nothing is exported.
- **The W3C TraceContext+Baggage propagator is always installed**, not only when
  an OTLP endpoint is set, so `traceparent` is honoured with export off.
- **Server logs carry `trace_id` and `span_id`** when the logging context holds a
  span (`observe.NewLogHandler`, used by `serverkit`).
- **Opt-in OTLP logs exporter** (`OTEL_LOGS_EXPORTER=otlp` / `Config.OTLPLogs`),
  off by default and mutually exclusive with stdout/file collection.
- **Go runtime metrics** are recorded when metrics export is on.

- **`forgeconv-list-filter-optional`: `forge lint --conventions` now rejects a
  List-request filter field without `optional`.** The rule ("List request
  filter fields must be optional") was documented in every project's
  CLAUDE.md and the proto skill and checked by nothing. A scalar or enum field
  on a `List<X>Request` (or the request of a `List<X>` rpc) with no presence
  is an error: unset and the zero value are the same on the wire, so the
  generated List op either can never filter on the zero value or — for a
  bool/enum — always applies it and returns only the `false`/UNSPECIFIED rows.
  Pagination/ordering controls and message-typed fields are exempt, enums
  resolve across the proto tree, and a required parameter can say so with
  `[(buf.validate.field).required = true]` instead.

- **Signed in to Reliant means signed in to the control plane — no `forge
login`.** forge has a credential-helper protocol (`pkg/cloudcred`, the model
  of kubectl exec plugins and git credential helpers): when
  `$FORGE_CREDENTIAL_HELPER` names a command, forge writes
  `{"version":1,"endpoint":…,"scopes":[…]}` to its stdin and reads a token (or a
  structured refusal: `no_session`, `denied`, `unavailable`) from its stdout.
  The value is a JSON argv array, or a single executable path. Reliant sets it
  for `reliant forge …` and for every shell its agents run, and answers with a
  short-lived token minted from the user's Reliant session for exactly the
  endpoint the env declares. Hosted commands (`env deploy`, `secret`,
  `domain`, `cloud`, `release`, `env promote|verify|start|stop`, `registry
login`, …) resolve a credential in this order: `--token`, the env's declared
  token variable (CI), the stored `forge login`, then the helper — and an
  EXPIRED `forge login` falls through to the helper instead of failing. A
  helper's token is reused within one process until a minute before it
  expires; caching across processes is the helper's job. When the helper
  refuses, forge prints the host's own advice (Reliant: "sign in to Reliant
  (`reliant auth login` / the app)") and the CI variable — never `forge login`
  — and a 401/403 on a helper-minted token says to sign in again there. Helper
  stdout never reaches an error message or a log. `forge cloud status <env>`
  shows the source and expiry; `forge login` notes when a helper is already
  set. `forge login` and the token variable are unchanged for standalone forge
  and CI.

- **`forge lint --static-export`, and a `static-export lint` lane in every
  `forge lint`.** It judges each Next.js frontend that must build to a static
  export: forge.yaml declares `output: static` for it, or any env binds it to
  `forge.OnHosted`, `forge.OnBucket` or `forge.OnFirebase` (learned from each
  env's real render, not a text scan). It reports with file:line and a fix:

  - **errors**, which `next build` refuses for an export: a dynamic segment
    (`[x]`, `[...x]`, `[[...x]]`) with no `generateStaticParams`, a GET route
    handler not declared `force-static`, `'use server'`, `next/headers`,
    `dynamic = "force-dynamic"` / `revalidate = 0`, and next/image without
    `images.unoptimized` or a custom loader. Also a frontend whose build is not
    an export at all, and forge.yaml and next.config disagreeing about it.
  - **warnings**, for what the export accepts and then drops: `middleware.ts` /
    `proxy.ts`, non-GET route handlers that are not dev-only, next.config
    `rewrites` / `redirects` / `headers` not gated to development,
    `revalidate = N`, and an export bound to `forge.OnBucket` without
    `trailingSlash: true` (a bucket resolves no `.html`, so every route but
    `/` 404s; the hosted origin tries `<path>.html` itself).

  CI's `NODE_ENV=production npm run build`, `forge build` and
  `forge env deploy` run the real export, which stays authoritative. This lane
  reports the same failures earlier and offline. A `[id]` page born from
  forge's CRUD templates names the `migrations/v0.1.44` route migration. It is
  a text scan with no TypeScript AST, so it stays silent rather than guess: a
  re-exported `generateStaticParams` or a next.config built by a function is
  not followed. Honours `--quiet`, `--scope` (by file) and `--json`, and the
  shared `// forge:lint-disable-next-line <rule>: <reason>` directive.

- **Queued hosted deploys: exit 7, the block, and `--wait`.** A control plane
  that ACCEPTS a deploy but holds it on a person — today, billing for the
  hosted workloads or managed database it runs, or for static sites past the
  free tier — no longer makes `forge env deploy` fail or sit out a
  fifteen-minute wait on a promotion nothing is moving. The release, bundle
  and promotion are recorded as usual; forge reads the hold off the Promote
  response (rollout phase `HELD` as the fallback) and prints ONE block — what
  it waits on, why, what to do, and the action URL — then exits **7
  (queued)**, a code nothing else uses.
  The deploy goes live by itself once billing is set up; nothing is re-run, and
  a newer deploy replaces a queued one. `--json` carries the same facts as
  `.queued` (`waiting_on`, `holds[].action_url`). `forge env deploy --wait`
  blocks through the queue until the release is live (or `--timeout`; still
  queued then is 7), and is mutually exclusive with `--no-wait`.
  `forge env status <env>` on a queued env exits 7 with the block instead of
  reporting drift, and `forge env status <env> --wait` waits through it. The
  capacity pre-flight now continues past a "would be queued" answer
  (`CheckDeployCapacity` holds) instead of refusing before the build; an older
  control plane that sends no holds is refused exactly as before. See the
  `deploy/hosted-capacity` skill.
- **Money and basis-point helpers in `@reliantlabs/forge-web-runtime`.** The
  barrel now exports `formatMinorUnits`, `parseMinorUnits`,
  `minorUnitsToInput`, `currencyMinorDigits`, `formatBasisPoints`,
  `parseBasisPoints` and `basisPointsToInput`. They are the web counterpart of
  `pkg/money`: an amount is an integer count of minor units, as a `bigint` or
  an integer `number`, plus an ISO 4217 code. Currency defaults to USD and
  locale to en-US. Each currency's minor digits come from Intl (JPY 0, KWD 3),
  and formatting stays exact past 2^53 because Intl receives a decimal string,
  never a float. Parsing returns `null` instead of rounding or guessing. That
  covers too many decimals, a negative without `allowNegative`, a misplaced
  group separator (`"12,50"` in en-US), another currency's symbol, and values
  outside int64. The input helpers round-trip through the parsers. Rate parsing
  caps at 100% unless you pass `max`. Plain library functions: codegen does not
  infer money from field names. A forge app (roofers) hand-wrote these, along
  with a per-page `bpsToPercentInput`.
- **`// forge:generated <expr>` births a GENERATED column.** The db skill says a
  value derived from the same row should be `GENERATED ALWAYS AS (…) STORED`,
  but birth could only emit `BIGINT NOT NULL DEFAULT 0`, so the owned
  migration was hand-edited straight after every birth (`line_total_cents`,
  `tax_cents`, `balance_cents` in the roofers run). Write the expression on the
  field instead: `int64 line_total_cents = 9; // forge:generated
round(quantity * unit_price_cents)::BIGINT`. The rest of the comment line is
  copied verbatim into `<col> <type> NOT NULL GENERATED ALWAYS AS (<expr>)
STORED`. NOT NULL follows the presence rule every born column follows:
  dropped for an `optional` field and for a Timestamp, so an expression that
  yields NULL for a plain field fails the write rather than storing a value
  the wire cannot carry. There is no DEFAULT; an enum keeps its CHECK and
  protovalidate rules still project. The marker implies `forge:read-only`: the
  field leaves the born Create request, and the generated Update refuses an
  `update_mask` naming it. Before writing anything, birth applies the rendered
  migration to the shadow database inside a rolled-back transaction. An
  expression postgres rejects refuses the birth, naming the marker's file and
  line with postgres's message, and leaves the proto untouched: an unknown
  column, a non-`IMMUTABLE` function such as `now()`, or one generated column
  reading another (both are named). So does a marker with no expression, two
  markers on one field, or a repeated/map/oneof/JSONB field. Supported fields
  are single-valued scalars, enums and Timestamps. The descriptor carries the
  expression too (`SchemaFieldDef.Generated`), so `forge scaffold entity
--from-proto <svc>.<Message>` births the same column as bare `forge
scaffold`. `forge project annotations` lists the marker and the mapping row.
  `pkg/schemadef` gains `OpenShadowAt` and `(*Shadow).TryApply` for asking
  postgres whether SQL would apply without changing the shadow.
- **Version-skew warning for a bridged forge checkout.** When a project's
  go.work (or a directory `replace`) bridges a local forge checkout,
  `forge generate` and `forge lint` print one line — and `forge doctor`
  reports a `Forge Bridge` warning — whenever the running binary was not built
  from that checkout as it is now: a different commit, uncommitted changes on
  either side, or (forge embedded in a host through a workspace, which records
  no forge commit) a checkout that moved after the binary was written. The
  line names both sides and the fix:
  `⚠️  forge skew: reliant (built 2026-10-01 01:31) records no forge commit, and go.work bridges /src/forge, which changed after it was built (now 750833054b78) — generated code and library differ. Fix: rebuild reliant from that checkout, or unbridge: go work edit -dropuse=/src/forge`.
- **A decision table for column write markers** in `db/write-policy`. It picks
  `forge:read-only`, `forge:computed`, `forge:generated`, `forge:guards` or
  `forge:immutable` by who writes the value. It reflects the Update enforcement
  below: guards adds no protection to a read-only column, only the disabled edit
  row naming the rpc that owns it. `forge`, `proto` and the project memory point
  to it.
- **The rule for CRUD vs custom rpcs, stated once and the same everywhere.** An
  rpc is CRUD only when it is unary and named exactly
  `Create|Get|Update|Delete<E>` or `List<Es>`, where `<E>` has a table and a
  same-name proto message. `UpdateJobStatus`, `CreateInvoiceFromEstimate` and
  `ListJobsByCrew` are custom, so there is no need to rename them defensively
  (an agent did in the roofers run). This is in the project memory and in the
  `forge`, `proto` and `api` skills.
- **A retired-claims registry over all shipped guidance**
  (`internal/templates/retired_claims_test.go`). It covers every project and
  service template (skills, `reliant.md.tmpl` and `reliant-reliant.md.tmpl`,
  which render as reliant.md / CLAUDE.md / AGENTS.md / .cursorrules /
  copilot-instructions.md), plus the README and `docs/`. Each row is a claim
  forge retired, with the truth that replaced it, the skill that carries that
  truth (checked to exist), and a bad and a good sample the pattern must catch
  and spare. Against the previous main it reports 16 stale lines.
- **`db/seeds/vocab.yaml` describes timestamps, booleans and NULL.** A time
  column takes instants relative to the day the seed runs:
  `{from: -90d, to: +30d}` (optional `step: 1d`), or a list of `now` / `-3d` /
  `+2w` offsets and absolute ISO dates. A boolean column takes
  `[true, true, false]`, and `null` is a list value for a nullable column
  (`[null, "x"]`). Repeating an entry weights the draw for every kind. A `null`
  on a NOT NULL column refuses the seed and names the column. Before this,
  YAML dropped a null from the list (`[null]` failed with "has no values"), and
  boolean and time columns were ignored with a warning. `seedplan.Config.Now`
  is the anchor: the seed CLI passes the start of the current UTC day. The zero
  value is a fixed instant, so generated mocks, factories and fixtures stay
  byte-stable.
- **`forge db seed apply|reset --dsn` accepts any loopback database**
  (localhost, 127.0.0.0/8, ::1, a unix socket; any port, any name), so a
  throwaway postgres can be seeded. A non-loopback `--dsn` must still be the
  env's declared database unless `--allow-remote-dsn` is passed. The env must
  be dev either way. An ambient `$DATABASE_URL` gets no relaxation, and
  `forge db reset` (DROP DATABASE) keeps the strict check.
- **Context-carried transactions in `pkg/orm`: `RunTx`, `RunTxReadOnly`,
  `RunTxWithOptions` and `AfterCommit`.**
  `s.deps.DB.RunTx(ctx, func(ctx context.Context) error)` runs fn in a
  transaction carried by the ctx it receives. Every query made with that ctx
  against the same database joins it:
  generated delegates (`db.GetJobByID(ctx, s.deps.DB, id)`), stores,
  `pkg/crud.Repo`, `db.Bun()` builders and raw `Exec`/`Query`/`QueryRow`, with
  no handle threaded through signatures. It is SERIALIZABLE by default and
  retries serialization failures and deadlocks (SQLSTATE 40001/40P01) with
  jittered backoff, up to `orm.DefaultTxMaxAttempts` (7). Still conflicting
  after that, it returns `svcerr.Aborted`. A ctx that already carries a
  transaction on the same database is joined, and the inner call's options are
  ignored. `orm.AfterCommit(ctx, fn)` runs fn once, after the outermost commit;
  rolled-back and retried attempts discard it. fn may run more than once, so it
  must have no side effects outside the database. Read-check-write state
  transitions therefore need no `SELECT … FOR UPDATE` lock helpers. The new
  `service-layer/transactions` skill covers RunTx, AfterCommit, a lock-free
  state-transition recipe and migrating lock helpers, and `service-layer`,
  `db`, `db/crud-overrides` and `interactor` point to it. Executor resolution is
  guarded by identity: a transaction carried for one `*sql.DB` never runs a
  statement sent to another.
- **`crud.Preserve(columns...)`, a per-call write policy for a full-replace
  Update.** The generated `db.Update<Entity>` delegate takes
  `opts ...crud.UpdateOption`; existing calls compile unchanged. `Preserve`
  keeps the named columns out of that one write and reads their stored values
  back. Use it when the caller, not the column, decides what may be written.
  `forge:immutable` (`,skipupdate`) remains the answer when no full replace
  should ever rewrite the column. Naming a column that does not exist is an
  error, not a no-op, so a typo cannot silently disable the protection.
- **`crud.UpdateOp.ReadOnly`**: the columns `HandleUpdate` refuses in a client
  `update_mask`. Generated from the entity's `forge:read-only` /
  `forge:computed` fields.
- **`forge lint --quiet` (`-q`).** Prints only what failed — a one-line summary
  per failing linter, its error findings with fix hints, and the verdict as
  the last line; a clean run is one line. Auto-fix still applies, so the
  verdict matches the default run. Combines with any targeted flag
  (`forge lint --read-only-fields --quiet`), with `--scope` and with
  `--gate-json`. Agents were piping full lint through `head` and losing the
  result.
- **`forge lint --scope <path>`** (repeatable or comma-separated). Reports only
  findings in files under the given project-relative paths, so an agent
  sharing a checkout can lint its slice. golangci-lint, the typed-config
  guardrail and the contract linter run on the scope's Go packages only;
  file-anchored linters run project-wide and report what is under the scope
  (a finding with no file is never hidden); the whole-project linters —
  frontend lint, component-drift and `--config-reach` — cannot be scoped, are
  skipped, and are named in the verdict ("run an unscoped `forge lint` before
  merging"). Auto-fix touches only files under the scope. Works with `--json`
  and `--quiet`; refused with positional package paths and with `--gate-json`
  (a gate records whole-project evidence). Every pipeline lane must declare
  its scope mode, pinned by a test.
- **`seedplan.Config.Minimal`** — plan the smallest row the schema accepts
  instead of the fullest: only keys, NOT NULL columns without a usable
  DEFAULT, NOT NULL references, UNIQUE/ordered NOT NULL columns and columns a
  child references are written; discriminated-union and status-guard CHECKs
  take the branch closest to the column DEFAULTs, the same branch on every
  row. `Plan.Writes(table, column)`, `Plan.NaturalValue(...)` and
  `MinimalUnionPlacement` expose the decision; `UnionCell.Present` reports a
  branch's IS NOT NULL requirement. `forge db seed` is unchanged (full plans).
- **Windows support.** Native windows/amd64 and windows/arm64, no C toolchain:
  - process lifecycle (tree kill, liveness, parent/port/start-time lookup,
    reading another process's argv and environment for stale-stack reclaim);
  - an in-process POSIX shell for ShellBuild and migration detection;
  - a delve JSON-RPC client that builds on windows/arm64;
  - `[build.windows]` sections in the scaffolded air configs, `.exe` host
    binaries from `forge build` and the `binary`/`delve` runners;
  - zitadel's Windows binary for the host IdP;
  - in-use file detection via the Restart Manager, so reclaimers work;
  - a directory-junction fallback when symlinks need privileges;
  - portable scaffolded Taskfiles (guarded by a test), and a `.gitattributes`
    keeping generated files LF;
  - `forge doctor` floors for Windows: air >= 1.65.3, Task >= 3.45.5;
  - `forge storage schedule` registers a daily Task Scheduler task;
  - a `windows-latest` CI job that builds, tests and renders a scaffold.
- **`forge doctor` checks air** (any OS, >= 1.63.2) for projects with an
  `.air.toml`: the scaffolded config names its binary with `entrypoint`, which
  older air does not read, so it would have nothing to run.
- **`cli.RenderSkill` — a skill exactly as `skill load` prints it, for
  harnesses.** `cli.LoadSkill` returns the raw body, so a harness injecting a
  skill into an agent's context handed it `forge generate` while
  `reliant forge skill load` (and the project memory) said
  `reliant forge generate` — a command the agent may not have, or a different
  forge build than the one that generated its project. `RenderSkill` applies
  the same resolution, version-skew advisory, audience filter and command-name
  rewrite as the CLI; `skill load` and `forge start` now call the same
  renderer, so the two cannot drift. `RenderSkillOptions.CLIName` defaults to
  the name this process reports, the same one `cli.RenderProjectMemory`
  renders.

- **Scaffolded CI for hosted environments** (ADR `docs/adr/env-verbs.md`,
  task V6). A project with at least one hosted env (an env whose KCL declares
  `forge.ControlPlane` and something the platform runs) now gets two new
  files. The first is `.github/workflows/release.yml`. On a `v*` tag it runs
  checks once (`forge lint --gate-json`, plus `task test -- -json` fed to
  `forge ci verify-test-run --gate-json`). It then builds, pushes and records
  the release in ONE command (`forge env build <env> --release "$VERSION"`;
  `--release` implies `--push`). Finally it deploys the release through the
  hosted envs in promotion order, one job per env, each under its GitHub
  Environment. Each stage after the first deploys `--from` the stage before
  it, pinned with `--from-promotion`. It asserts `--expect-current`, which the
  previous job captured before this stage's approval wait. A hotfix that lands
  while an approval is pending therefore turns the run red (exit 3) instead of
  being overwritten. The second file is
  `.github/actions/forge-deploy/action.yml`, a composite action vendored into
  the repo so that it versions with the project's forge pin. It is one
  `forge env deploy` — which records, applies and waits for health itself — and
  then records that outcome as rollout evidence on the promotion the deploy
  wrote and summarizes it into the job summary. Because the verb decides who
  applies from what the env DECLARES, the action carries no promote step, no
  "does this env converge its own promotions" probe, no separate wait and no
  `deploy:` input.
  Existing projects get both via
  `forge project rescaffold .github/workflows/release.yml`.
  Neither file uses curl or environment ids, and no token appears in a URL.
  The only secret is `FORGE_CONTROL_PLANE_TOKEN`.
- **`forge cloud token create|list|revoke`** mints and manages the org
  automation token that CI deploys with. An org token has no acting user, so
  it outlives any one person. Scopes are validated before the round trip.
  `--json` carries the one-time secret, so
  `… --json | jq -r .secret | gh secret set FORGE_CONTROL_PLANE_TOKEN` never
  echoes it to a terminal.
- **`forge ci summarize <doc.json>...`** renders forge `--json` documents as
  Markdown for `$GITHUB_STEP_SUMMARY`. It renders the verdict from the
  envelope, a field table and row tables. It decides nothing: it exits 0
  whatever the documents say, and 1 only when an input cannot be read.
- **`forge env deploy` applies a MIXED env's cluster half.** An env that keeps
  its ledger on a control plane AND declares workloads that control plane does
  not run — a cluster Deployment, a compose service, host infra, a shipped
  frontend — now gets both halves of the deploy: the client-side apply for what
  forge owns, then the wait on the rollout the control plane computes. Before,
  the follow-through branched on "is this env hosted" alone, so a mixed env
  recorded its promotion and waited on the hosted rollout while its cluster
  workloads silently stayed on the previous release — a green deploy that
  shipped half a release. The apply runs first and a failure short-circuits the
  wait. Nothing is configured: the shape comes from the env's own render.
- **Status verbs for hosted deploys** (hosted-deploy-primitives §3.5):
  - `forge env rollout <env>`: where the current (or `--promotion`)
    rollout has got to, read once. It is `forge env wait --timeout 0`, with
    the same exit codes (0 succeeded, 1 degraded, 2 undetermined, 5 still
    rolling out, 6 superseded).
  - `forge env history <env> [--limit] [--before] [--release]`: the
    promotion ledger, newest first, with from-env, actor, note, evidence
    counts and the CI run. It pages with a keyset cursor (`next_before`;
    empty means the last page), and both ledger backends page identically.
  - `forge release where <version>`: which environments are currently bound
    to a release. Exit 1 when none are.
  - **`forge env verify` works for hosted envs.** forge cannot read a hosted
    env's cluster, so it reads the control plane's observer through
    GetRollout and reports the same five states with
    `source: control-plane observer`. A stale observation is UNREACHABLE
    (exit 2), never MATCH. Cluster envs are unchanged.
  - `forge env topology --json` gains `promotion_id`, `from_env`,
    `gates_summary` and, for hosted envs, `rollout_phase`.
- **`forge ci run <run-id> [--env <env>] [--json]`**: one CI run's timeline
  from the hosted control plane. It shows the release cut, the recorded
  checks, every promotion and each promotion's rollout, with a verdict.
  Exit codes: 0 every stage passed, 1 a stage failed or errored, 5 still
  running, 2 could not read the control plane. A run id nothing has written
  under exits 5, never 0. `--env` picks which control plane to ask;
  without it, the project's single declared control plane is used. The
  design spec named this `forge run show`; that would have collided with the
  dev-server `forge run`, which takes its own positional arguments.
- **`forge env verify` refuses to judge against a stale file ledger.** A
  self-managed env's promotions live in `.forge/promotions/<env>.jsonl`,
  committed to git, so a checkout that has not pulled the latest release
  record compares the cluster against an OLDER promotion. A fine deploy then
  reads as DRIFT, and a deploy that never happened can read as MATCH. verify
  now compares the env's log with origin's default branch (as of the last
  fetch; it never fetches). When this copy is `behind` or `diverged`, every
  image is still reported, but the command exits **2** (could not determine)
  with the fix. `ahead` (recorded here, not yet merged) is shown, not failed.
  `--json` carries `ledger: {state, ref, local_entries, upstream_entries,
detail}`. A control-plane ledger has no copy to be behind and is unaffected.
- **`forge env promote` always compare-and-sets.** The write asserts that the
  env is still on the promotion the plan read, and is refused if someone else
  moved it since. A hotfix that lands while a pipeline waits for approval now
  turns that pipeline red (exit 3, `promotion_conflict`) instead of being
  overwritten. No flag is needed. `--expect-current <id>` replaces the planned
  value with one captured earlier; `--expect-current unbound` /
  `--expect-unbound` asserts the env was never promoted. Re-promoting the
  release an env already runs is still a no-op whatever the expectation says,
  so a retried success is never a conflict. `--supersede` admits a promote
  while the current rollout is in flight and is recorded on the new entry.
  Exit 4 is `rollout_in_flight` / `environment_pinned`. `--plan --json` now
  shows `current.promotion_id` (the value to capture) and `expected`; a
  refused `--json` document carries `applied: false` and
  `refusal: {reason, expected…, actual_current, actual_phase}`, and its
  `ok`/`exit_code` match the process status. The file ledger applies the same
  check against the history it reads. Hosted CAS needs a control plane with
  the P0 contract — an older one ignores the fields.
- `forge env promote --run-id / --run-url / --no-run`: the promotion records
  the CI run, defaulted from `GITHUB_*` / `CI_PIPELINE_*`. `--wait`,
  `--deploy`, `--timeout`, `--fail-fast`, `--gate`, `--from` and
  `--from-promotion` are declared and refuse with "not supported by this
  forge build" until they are wired.
- `service_account_annotations: {str:str}` on `forge.K8sOverrides`,
  `forge.RenderedWorkload` and `forge.workloads.Workload`: annotations stamped
  on the ServiceAccount forge GENERATES for the workload, and on no other
  object. It is how a workload gets cloud workload identity (GKE
  `iam.gke.io/gcp-service-account`, EKS `eks.amazonaws.com/role-arn`) without
  renaming its identity — the SA keeps the workload's name, so Roles, bindings
  and policy that name it keep working. Keys are validated as Kubernetes
  annotation keys at render time, and combining it with `service_account`
  (where forge generates no SA) is refused rather than silently dropped.
- `forge env render` now includes every declared `forge.HelmChart`'s objects.
  They used to be missing entirely (flux, cert-manager and envoy-gateway each
  rendered 0 objects while `env deploy` applied them), so render was not a
  preview of deploy. Charts are templated through the deploy's own chart
  render (`helm template` with the declared values, the pinned CRD bundle,
  the chart's own CRDs, the post-hook drop), each document is marked
  `# source: helm chart <name>` and attributed to the cluster deploy applies it
  to, and `--target` selects charts the same way deploy does. Templating needs
  `helm` and registry access; `--no-charts` skips it, and the summary names the
  charts it left out.
- `cluster:manage` access-token scope (`accesstoken.ScopeClusterManage`):
  registers, rotates and removes an org's BYO clusters. Its own authority —
  `deploy:write` neither implies it nor is implied by it.

- **activity:** typed activity stream — declared on the rpc, one interceptor writes it (D3, 1/2) ([#911](https://github.com/reliant-labs/forge/pull/911))
- **serverkit:** a Deadline slot ahead of Auth, fed by (forge.v1.method).timeout ([#945](https://github.com/reliant-labs/forge/pull/945))
- **testing:** fast/slow test tiers — testkit.Slow, forge lint --slow-tests, forge ci test-budget ([#925](https://github.com/reliant-labs/forge/pull/925))
- **orm:** project every applied table, whatever its rpcs (F12.1) ([#953](https://github.com/reliant-labs/forge/pull/953))
- **config:** subtree configs — one config several commands load, and no other process ([#957](https://github.com/reliant-labs/forge/pull/957))
- **lint:** forgeconv-activity-declared — every mutating rpc declares its activity event (D3, 2/2) ([#936](https://github.com/reliant-labs/forge/pull/936))
- **observe:** CPU + live heap by default; alloc/goroutine/mutex/block profiles opt-in; typed per-workload profiling override ([#943](https://github.com/reliant-labs/forge/pull/943))
- **composition:** one command per root — roots_gen.go, runRoot process policy, probe listener (composition graph PR 4) ([#959](https://github.com/reliant-labs/forge/pull/959))
- **config:** a build-time defaults layer, stamped with -ldflags ([#961](https://github.com/reliant-labs/forge/pull/961))
- **orm:** entities are named from their table; refuse a CRUD rpc that matches no table (F12.4) ([#962](https://github.com/reliant-labs/forge/pull/962))
- **config:** value-mapped env aliases — a foreign convention that implies a field's value ([#965](https://github.com/reliant-labs/forge/pull/965))
- **lint,fix:** forge lint --graph, least-knowledge Deps rules, forge fix narrow-deps (composition graph PR 5) ([#968](https://github.com/reliant-labs/forge/pull/968))
- **orm:** a composite-primary-key table gets a store (F12.3) ([#969](https://github.com/reliant-labs/forge/pull/969))
- **observe:** WARN/ERROR log lines become span events; observetest.AssertLogCorrelation ([#944](https://github.com/reliant-labs/forge/pull/944))
- **config:** env families — a map loaded from every <PREFIX><KEY><SUFFIX> variable ([#971](https://github.com/reliant-labs/forge/pull/971))
- **observe:** trace every SQL statement at the driver (tracing F1) ([#942](https://github.com/reliant-labs/forge/pull/942))
- **orm:** a view can be a read-only entity (F12.7) ([#975](https://github.com/reliant-labs/forge/pull/975))
- **activity:** hierarchical scopes, Filter.Envs, and Skip ([#964](https://github.com/reliant-labs/forge/pull/964))
- Forge-Via — forge's control-plane client sends it; the default CORS list admits it ([#966](https://github.com/reliant-labs/forge/pull/966))
- **observe:** NewHTTPClient — traced client for plain outbound HTTP (tracing F3) ([#979](https://github.com/reliant-labs/forge/pull/979))
- **orm:** database.orm.package places the generated data layer (F12.2) ([#985](https://github.com/reliant-labs/forge/pull/985))
- **config,deploy:** each root's config is its reach — LoadReach, ROOTS, Workload.root (composition graph PR 6) ([#988](https://github.com/reliant-labs/forge/pull/988))
- **observe:** TrustRemoteFrom — adopt the caller's trace only for authenticated internal services ([#980](https://github.com/reliant-labs/forge/pull/980))
- **orm:** a NOT NULL column's DEFAULT applies when the field is unset (F12.5) ([#990](https://github.com/reliant-labs/forge/pull/990))
- **orm:** idiomatic, lossless entity field types (F12.6) ([#991](https://github.com/reliant-labs/forge/pull/991))
- **cli:** hand a command to the project's pinned forge instead of refusing on version skew ([#908](https://github.com/reliant-labs/forge/pull/908))
- **upgrade:** release codemods keyed by version; forge fix operatorkit (composition graph PR 7a) ([#994](https://github.com/reliant-labs/forge/pull/994))
- **config,deploy:** root reach for binary-config projects — each root loads and reaches the configs its command loads ([#995](https://github.com/reliant-labs/forge/pull/995))
- **lint:** least-knowledge rules at the design's severities; forgeconv-no-getenv, forgeconv-deps-root-config (composition graph PR 7c) ([#996](https://github.com/reliant-labs/forge/pull/996))
- **observe:** temporalotel and natsotel — trace context through Temporal and NATS (tracing F5) ([#986](https://github.com/reliant-labs/forge/pull/986))
- **observe,lifecyclekit,controller:** root span per loop iteration and per reconcile ([#987](https://github.com/reliant-labs/forge/pull/987))
- **lint:** forge lint --tracing — the places a request's trace is cut ([#993](https://github.com/reliant-labs/forge/pull/993))
- **upgrade:** forge fix composition-graph and the v0.1.47 playbook (composition graph PR 7b) ([#998](https://github.com/reliant-labs/forge/pull/998))
- **orm:** Client.DBTX, SQLConn and InTx — sqlc and database/sql join the ORM's transaction ([#1002](https://github.com/reliant-labs/forge/pull/1002))
- **lint:** --slow-tests does not count git against a repo the test built in a temp dir ([#950](https://github.com/reliant-labs/forge/pull/950))
- **codegen:** decorate every contract package by default ([#992](https://github.com/reliant-labs/forge/pull/992))
- **observe,web-runtime:** traceresponse — a failed request names its server trace in the browser ([#1001](https://github.com/reliant-labs/forge/pull/1001))
- **graph:** resolution follows reach — roots one at a time; lint --graph answers to lint.rules (F3+F4) ([#1017](https://github.com/reliant-labs/forge/pull/1017))
- **serverkit:** configurable probe paths — the deploy's probe reads the process's config (F5) ([#1023](https://github.com/reliant-labs/forge/pull/1023))
- **serverkit:** adopt vanguard v0.5 — REST via vanguard.Mount over the mounted Connect handlers ([#1012](https://github.com/reliant-labs/forge/pull/1012))
- **roots:** runRoot reads each role's own config; //forge:root migrate=apply|wait|none (roots plan F1, F2, F6) ([#1025](https://github.com/reliant-labs/forge/pull/1025))
- **graph:** Plan<Root>() — each root's start and stop order as data (roots plan F7) ([#1026](https://github.com/reliant-labs/forge/pull/1026))
- **config:** each root's config reach as importable Go — Roots, ValidateRootEnv (roots plan F9) ([#1028](https://github.com/reliant-labs/forge/pull/1028))
- **contract,lint:** NewInstrumented — every construction of a contract is one rename from traced ([#1031](https://github.com/reliant-labs/forge/pull/1031))
- **scaffold:** decline a scaffold with `forge project disown --absent`; a failed generate never half-records a birth ([#1038](https://github.com/reliant-labs/forge/pull/1038))
- **lint:** forge lint --go-markers — a //forge: comment forge does not read is an error, not a silent no-op ([#1039](https://github.com/reliant-labs/forge/pull/1039))
- **build:** ShellBuild.built_images — build one image FROM another's built digest ([#1035](https://github.com/reliant-labs/forge/pull/1035))
- **schemadef:** forge:no-soft-delete for archive-stamp deleted_at; catalog-comment markers fail loudly; generated updates take crud.UpdateOption ([#1042](https://github.com/reliant-labs/forge/pull/1042))
- **orm:** orm.Arg binds a slice as a postgres array; orm.Detached runs outside the caller's transaction ([#1048](https://github.com/reliant-labs/forge/pull/1048))
- **accesstoken:** identity:read and identity:manage scopes ([#1060](https://github.com/reliant-labs/forge/pull/1060))
- **deploy:** hosted StaticSite publishes assetDir; status records recentDigests ([#1061](https://github.com/reliant-labs/forge/pull/1061))
- **observe:** ERROR records carry call site, exception type/message and panic frame (F3 SDK half) ([#1064](https://github.com/reliant-labs/forge/pull/1064))
- **orm:** transaction isolation is an explicit choice — no default level; forge fix tx-isolation; forgeconv-tx-lock-under-serializable ([#1069](https://github.com/reliant-labs/forge/pull/1069))
- **auth scaffold:** password requirements up front, self-serve password reset, truthful mail docs ([#1073](https://github.com/reliant-labs/forge/pull/1073))
- **site:** adopt an existing static frontend in place — `forge project new --in-place --kind site` ([#1079](https://github.com/reliant-labs/forge/pull/1079))
- **lint:** a project declares its own transaction openers — //forge:tx-opener; orm.ResolveTxPolicy ([#1080](https://github.com/reliant-labs/forge/pull/1080))
- **deploy:** converge a raised StatefulSet volume with a pre-rollout resize Job (works under Flux) ([#1076](https://github.com/reliant-labs/forge/pull/1076))
- **secretaccess,secretgen:** derive OpenBao JWT mounts, roles and exact-path policies; generate secret kinds (SF2) ([#1097](https://github.com/reliant-labs/forge/pull/1097))
- **graph:** //forge:root-only scopes a root-specific variant to its roots ([#1095](https://github.com/reliant-labs/forge/pull/1095))
- **kcl:** schema for platform secrets — forge.OpenBao, forge.ExternalSecretsOperator, store kinds, StoreSource, BootstrapSecret (SF1) ([#1102](https://github.com/reliant-labs/forge/pull/1102))
- **graphkit,serverkit:** boot /readyz names the graph node under construction ([#1100](https://github.com/reliant-labs/forge/pull/1100))
- **release:** the shape records store-backed secrets: store_secrets, generated_secrets, pins, component records (SF3) ([#1104](https://github.com/reliant-labs/forge/pull/1104))
- **serverkit:** AbortReceive — the drain ends a stream parked in Receive ([#1106](https://github.com/reliant-labs/forge/pull/1106))
- **kcl:** a store-backed ExternalSecret renders its ESO SecretStore, token Role and ExternalSecret (SF5) ([#1111](https://github.com/reliant-labs/forge/pull/1111))
- **config:** a config message's buf.validate rules are checked as it loads ([#1103](https://github.com/reliant-labs/forge/pull/1103))
- **svcerr:** WrapOr; tdd reads svcerr.Code; proto mocks use svcerr (P7a F-1) ([#1108](https://github.com/reliant-labs/forge/pull/1108))
- **lint:** forgeconv-handler-connect-error; no-handler-error-mapping not silenced by an svcerr import (P7a F-2) ([#1112](https://github.com/reliant-labs/forge/pull/1112))
- **fix:** forge fix connect-errors — hand-built Connect errors onto svcerr, wire-identically ([#1114](https://github.com/reliant-labs/forge/pull/1114))
- **cli:** forge secret set/list/import, env secrets verify/adopt for store-sourced secrets (SF10) ([#1119](https://github.com/reliant-labs/forge/pull/1119))
- **openbao:** the forge.OpenBao component core — render, converge Job, access document (SF6) ([#1123](https://github.com/reliant-labs/forge/pull/1123))
- **alerting:** pkg/alerting/amconfig — the Alertmanager config renderer, moved from the control plane ([#1117](https://github.com/reliant-labs/forge/pull/1117))
- **kcl:** the hardened External Secrets Operator component (SF4) ([#1126](https://github.com/reliant-labs/forge/pull/1126))
- **accesstoken,dbquery:** obs:read, obs:triage, db:query scopes; pkg/dbquery read-only execution core ([#1121](https://github.com/reliant-labs/forge/pull/1121))
- **obsdash:** issue alerts are NewIssue / IssueRegressed / IssueSpike for every env that can raise an issue ([#1118](https://github.com/reliant-labs/forge/pull/1118))
- **env up:** alerts fire locally — an Alertmanager rendered by the control plane's renderer, and a continuous evaluator ([#1122](https://github.com/reliant-labs/forge/pull/1122))
- **lint:** forge lint --secrets — the platform-secrets lane (SF12) ([#1131](https://github.com/reliant-labs/forge/pull/1131))
- **obsquery:** move the observability query compiler from the control plane to pkg/obsquery (F1) ([#1127](https://github.com/reliant-labs/forge/pull/1127))
- **obsquery:** sfp1 server error fingerprint, ServerFingerprintSQL + Go reference + ClickHouse corpus (F3) ([#1129](https://github.com/reliant-labs/forge/pull/1129))
- **release:** CHANGELOG.md is written at release time from PR titles, never in PRs ([#1133](https://github.com/reliant-labs/forge/pull/1133))
- **cli:** forge db query <env>, read-only SQL against an env's app database, local transport (F5b) ([#1136](https://github.com/reliant-labs/forge/pull/1136))
- **kcl:** forge.ControlPlaneSecret delivered through the store via a floating ExternalSecret (SF14) ([#1147](https://github.com/reliant-labs/forge/pull/1147))
- **cli:** forge secret reaches a self-run OpenBao over a port-forward and verifies its certificate against the published CA (SF10) ([#1149](https://github.com/reliant-labs/forge/pull/1149))
- **accesstoken:** ResourceEnvironment, env-bound obs:read / obs:triage / db:query tokens (F0b) ([#1142](https://github.com/reliant-labs/forge/pull/1142))
- **kcl,release:** forge.ReleaseHealth thresholds recorded in the release shape (F4a) ([#1139](https://github.com/reliant-labs/forge/pull/1139))
- **kcl:** ExternalSecretsOperator.admission lists default from the render (SF4 follow-up) ([#1146](https://github.com/reliant-labs/forge/pull/1146))
- **cli:** deploy and env status print each hosted workload's platform URL ([#1124](https://github.com/reliant-labs/forge/pull/1124))
- **releasetimeline:** the release timeline library behind forge env releases (F9, pure part) ([#1140](https://github.com/reliant-labs/forge/pull/1140))
- **db:** the read-only forge_ro role and its generated column grants (F5c) ([#1143](https://github.com/reliant-labs/forge/pull/1143))
- **cli:** forge db query port-forward transport for scratch cluster envs, as forge_ro (F5e) ([#1145](https://github.com/reliant-labs/forge/pull/1145))
- **deploy:** preflight and supply for store-backed Secrets (SF9) ([#1157](https://github.com/reliant-labs/forge/pull/1157))
- **config:** project-unique config proto package (proto/<project>/config/v1) + forge fix config-proto-package ([#1154](https://github.com/reliant-labs/forge/pull/1154))
- **obs:** forge obs foundation + local backend (F2) ([#1135](https://github.com/reliant-labs/forge/pull/1135))
- **openbao:** the public endpoint — Gateway listener, allowlisted route, re-encrypt, limits, trusted XFF (SF8) ([#1161](https://github.com/reliant-labs/forge/pull/1161))
- **openbao:** bootstrap source delivery and recovery escrow (SF7) ([#1162](https://github.com/reliant-labs/forge/pull/1162))
- **codemod:** forge fix connect-errors takes --scope, names every reader keeping a package wrapped (and how it reaches it), ignores Connect-client reads, and reports on-disk lines ([#1160](https://github.com/reliant-labs/forge/pull/1160))
- **cluster:** apply a store-backed secret ahead of the workloads that read it, and roll a pin bump's consumers only after it syncs (SF11) ([#1165](https://github.com/reliant-labs/forge/pull/1165))
- **cli:** forge env releases list|show|at; delete forge cloud releases (F9, CLI half) ([#1153](https://github.com/reliant-labs/forge/pull/1153))
- **obs:** the cloud backend, forge obs verbs read the control plane (F4 part 1) ([#1156](https://github.com/reliant-labs/forge/pull/1156))
- **obs:** forge obs issues, issue and issue resolve|ignore|unresolve (F4-issues) ([#1166](https://github.com/reliant-labs/forge/pull/1166))
- **obsquery:** TraceQuery.Order — slowest-first ListTraces with a duration keyset cursor ([#1170](https://github.com/reliant-labs/forge/pull/1170))
- **harness:** one test double per interface — NewTest<Svc> installs forge's Mock<Role> where one exists (Stub<Field> only where forge mocks nothing; unset methods answer MockNotSet); forge fix harness-mocks renames your tests' stubs ([#1171](https://github.com/reliant-labs/forge/pull/1171))
- **env:** an identity line in env status/deploy, waiting on identity in the readiness wait (FI7); cloud identity export ([#1174](https://github.com/reliant-labs/forge/pull/1174))
- **obs:** forge obs check and forge obs changes; pkg/releasehealth (F4-check) ([#1169](https://github.com/reliant-labs/forge/pull/1169))
- **cli:** forge db query and forge obs trace stamp the live release (F9b) ([#1158](https://github.com/reliant-labs/forge/pull/1158))
- **lint:** forgeconv-deps-surface counts the interfaces a Deps field is passed on as, instead of exempting it; narrow-deps embeds them (F-P6a) ([#1173](https://github.com/reliant-labs/forge/pull/1173))
- **obs:** forge obs status — services, open issues, alerts, telemetry freshness and the release in force (F4-status) ([#1176](https://github.com/reliant-labs/forge/pull/1176))
- **pgtest:** tests run on the project's Postgres major — database.postgres_version in forge.yaml (or FORGE_TEST_POSTGRES_VERSION) selects the embedded server's version, and is checked against a FORGE_TEST_POSTGRES_URL server ([#1180](https://github.com/reliant-labs/forge/pull/1180))
- **obs:** forge obs issue stamps the release live when the issue was last seen (F9b, obs part) ([#1181](https://github.com/reliant-labs/forge/pull/1181))
- **taskfile:** the scaffolded Taskfile runs the PINNED forge, discovers frontends from forge's inventory, and generates through forge — never bare forge, a frontends/\* glob, or a bare buf generate ([#1184](https://github.com/reliant-labs/forge/pull/1184))
- **toolpin:** one buf pin per project — go.mod's buf tool directive (else forge's pin) is the buf forge generate, forge ci gate, tools install/pins and the scaffolded ci.yml all run ([#1187](https://github.com/reliant-labs/forge/pull/1187))
- **pin:** forge lint and the CI gate's checks run under the project's pinned forge — a skewed forge hands them over instead of judging with its own analyzers ([#1189](https://github.com/reliant-labs/forge/pull/1189))
- **frontend:** runtime_config keys are checked against the frontend's own config schema at render, across repos (F9-10) ([#1186](https://github.com/reliant-labs/forge/pull/1186))
- **frontend:** web-runtime 0.8.0 — a frontend outside the project gets its runtime config from .forge/runtime-config/<fe>/config.js, served by forgeRuntimeConfig() (F9-9) ([#1190](https://github.com/reliant-labs/forge/pull/1190))
- **credentials:** DirsFromEnv — the one lookup of where the shared credentials file lives (FORGE_HOME, XDG_CONFIG_HOME, home), so consumers stop re-reading the environment (P7b F2) ([#1194](https://github.com/reliant-labs/forge/pull/1194))
- **frontend:** forge generate adopts an existing frontend — Tier-1 codegen + missing seams only, one writer per src/gen, no hand-written barrel or case-colliding component clobbered, package.json "forge" block (routes/hooks/components_dir) ([#1192](https://github.com/reliant-labs/forge/pull/1192))
- **hostinfra:** nats + temporal engines on a shared supervised-binary core; postgres major + optional-ref generate fixes ([#1199](https://github.com/reliant-labs/forge/pull/1199))
- **dbtrace:** NewPgxTracer — pgx/pgxpool query spans; forge-tracing-raw-sql-open points at it ([#1206](https://github.com/reliant-labs/forge/pull/1206))
- **pgtest:** NewFromTemplate returns the clone's DSN; scratch databases a crashed run left are reaped ([#1209](https://github.com/reliant-labs/forge/pull/1209))
- **dbquery:** kubedial — kube-API port-forward dialer for CNPG databases (cp C5 network path, option b) ([#1207](https://github.com/reliant-labs/forge/pull/1207))
- **cluster:** connect registers the cluster's service-account issuer and JWKS with the control plane (SF13) ([#1213](https://github.com/reliant-labs/forge/pull/1213))
- **cli:** forge db query reaches a hosted env's database through the control plane's QueryDatabase (F5d) ([#1211](https://github.com/reliant-labs/forge/pull/1211))
- **cluster:** forge-created k3d clusters sign service-account tokens with https://kubernetes.default.svc ([#1219](https://github.com/reliant-labs/forge/pull/1219))
- **components:** alert_banner's root takes a ref and every <div> attribute ([#1217](https://github.com/reliant-labs/forge/pull/1217))
- **observability:** product events — observe.Track, web-runtime 0.9.0 attribution, 400-day retention cap ([#1221](https://github.com/reliant-labs/forge/pull/1221))
- **svcerr,cli:** WithMetadata, scope_missing scopes header, error_reason in --json documents (P9 R3s) ([#1222](https://github.com/reliant-labs/forge/pull/1222))
- **config:** required_when — a frontend config's schema says which keys a document must carry, and the render refuses one without them (P9 R2c) ([#1228](https://github.com/reliant-labs/forge/pull/1228))
- **components:** sidebar_layout becomes an off-canvas drawer on phones ([#1230](https://github.com/reliant-labs/forge/pull/1230))
- **components:** modal is a dialog you cannot get lost in — portal, stacking, counted scroll lock, initial focus off the close button ([#1227](https://github.com/reliant-labs/forge/pull/1227))
- **obsquery:** Workloads.Readiness, a continuous per-workload readiness and restart series ([#1234](https://github.com/reliant-labs/forge/pull/1234))
- **accesstoken:** obs:write scope; org-administration scopes may ride a daemon binding ([#1238](https://github.com/reliant-labs/forge/pull/1238))
- **obsquery:** metric catalog over all five kinds, attribute stats and exemplars compile (MX-F2) ([#1240](https://github.com/reliant-labs/forge/pull/1240))
- **db:** forge db query --addr dials a database you route to yourself ([#1242](https://github.com/reliant-labs/forge/pull/1242))
- **obsquery:** time-weighted metric semantics and one shared evaluator (MX-F1) ([#1246](https://github.com/reliant-labs/forge/pull/1246))
- **obs:** forge obs dashboards add-panel appends a validated panel to a dashboard you own ([#1248](https://github.com/reliant-labs/forge/pull/1248))
- **obsquery:** exponential histograms and summaries in the metric evaluator (MX-F3) ([#1258](https://github.com/reliant-labs/forge/pull/1258))
- **obsquery:** session list, summary, timeline and replay page compilers (RP1) ([#1259](https://github.com/reliant-labs/forge/pull/1259))
- **obs:** metrics explorer CLI and backend parity — one evaluator, panel flags, describe and exemplars (MX-F4) ([#1256](https://github.com/reliant-labs/forge/pull/1256))
- **netguard:** shared destination predicate and dial-time guard for user-chosen addresses ([#1262](https://github.com/reliant-labs/forge/pull/1262))
- **components:** textarea, popover; dropdown_menu a real menu button; toggle_switch named/visible; install writes sibling imports ([#1226](https://github.com/reliant-labs/forge/pull/1226))
- **obs:** issue sources — observe.IssueSource and forge obs issues --source ([#1267](https://github.com/reliant-labs/forge/pull/1267))
- **config:** project env families into config_gen.k — a sensitive family as {str: ConfigSecretRef}, one SecretRef per KEY ([#1266](https://github.com/reliant-labs/forge/pull/1266))
- **kcl:** import another forge project's KCL at the version go.mod pins ([forge_projects], F6) ([#1268](https://github.com/reliant-labs/forge/pull/1268))
- **alerting:** ReleaseRegressed platform default and the shared why-fired payload ([#1270](https://github.com/reliant-labs/forge/pull/1270))
- **lint:** new and tightened rules warn for one release before they gate (introduced_in / gates_from) ([#1272](https://github.com/reliant-labs/forge/pull/1272))
- **templates:** a calmer, crisper neutral scaffold palette — cool low-chroma neutrals, tighter radii, every label and focus pair held to WCAG in the contract ([#1274](https://github.com/reliant-labs/forge/pull/1274))
- **flux:** flux_chart declares per-controller egress and an optional connected-cluster shard ([#1273](https://github.com/reliant-labs/forge/pull/1273))
- **obsquery:** ServiceAnomaly, a seasonal RED baseline over the rpc.server metrics, and its warning-severity platform default (W11) ([#1275](https://github.com/reliant-labs/forge/pull/1275))
- **cluster:** add forge cluster list and show to read back connected clusters ([#1276](https://github.com/reliant-labs/forge/pull/1276))
- **svcerr:** bounded stack for server faults, emitted as exception.stacktrace ([#1279](https://github.com/reliant-labs/forge/pull/1279))
- **uptime:** forge.UptimeCheck, the checks recorded in the release shape, and UptimeCheckFailing / CertificateExpiring defaults (W13) ([#1285](https://github.com/reliant-labs/forge/pull/1285))
- **release:** a release records its migrations; cut and deploy refuse one the env's schema already passed ([#1288](https://github.com/reliant-labs/forge/pull/1288))
- **hooks:** query hooks type data by select; paged reads get use<Rpc>Infinite; mockTransport builds full messages ([#1294](https://github.com/reliant-labs/forge/pull/1294))
- **web-runtime:** a Node / Electron-main telemetry entry, @reliantlabs/forge-web-runtime/node, that ships logs, errors and spans to the keyed ingest ([#1293](https://github.com/reliant-labs/forge/pull/1293))
- **obs:** forge obs sessions and forge obs session — an agent-readable text timeline of a user's session (RP4) ([#1297](https://github.com/reliant-labs/forge/pull/1297))
- **scaffold:** adapters get a base_url config leaf only with --base-url, and package scaffolds take --dry-run ([#1305](https://github.com/reliant-labs/forge/pull/1305))
- **domain:** forge domain ls/show and forge env status report each hostname's serving path (CDN edge or ingress) from the control plane ([#1314](https://github.com/reliant-labs/forge/pull/1314))
- **hooks:** <svc>Queries.<rpc>(req) query options for code outside React; generated hooks are built over them (web-runtime 0.11.0) ([#1318](https://github.com/reliant-labs/forge/pull/1318))
- **components:** tooltip — a WAI-ARIA hint that is always in the DOM, reachable from the keyboard and on disabled controls, hoverable and Escape-dismissable ([#1319](https://github.com/reliant-labs/forge/pull/1319))
- **hooks:** <svc>Keys.<rpc>.all — one prefix for every cached request of a read, plain and infinite, with or without a query-scope (web-runtime 0.12.0) ([#1320](https://github.com/reliant-labs/forge/pull/1320))
- **components:** context_menu — a right-click menu at the pointer (dropdown_menu anchored to a point); popover opens at a point and hands focus back without a trigger ([#1322](https://github.com/reliant-labs/forge/pull/1322))
- **components:** combobox — a searchable select, single or multiple (WAI-ARIA combobox + listbox) ([#1323](https://github.com/reliant-labs/forge/pull/1323))
- **openbao:** an HA store's node spread is required by default; relax it only with a stated reason ([#1326](https://github.com/reliant-labs/forge/pull/1326))
- **deploy:** prune inert objects a release stopped rendering, scoped to forge-owned ones, and list them in the plan ([#1327](https://github.com/reliant-labs/forge/pull/1327))
- **openbao:** warn when a deploy adopts a live store (ship the clients' JWT flips in the same release); add the deploy/openbao skill ([#1328](https://github.com/reliant-labs/forge/pull/1328))
- **observe:** every JSON log line carries the workload's resource (service.version and the rest), and forge's collectors lift it into the record's resource ([#1339](https://github.com/reliant-labs/forge/pull/1339))
- **obs:** forge obs dashboards check --against <env> checks metrics panels against the env's telemetry ([#1343](https://github.com/reliant-labs/forge/pull/1343))
- **accesstoken:** add explicit billing read authority ([#1342](https://github.com/reliant-labs/forge/pull/1342))
- **deploy:** stamp the release as app.kubernetes.io/version on workload pod templates ([#1345](https://github.com/reliant-labs/forge/pull/1345))
- **observability:** generate dashboards per deployed process and role ([#1346](https://github.com/reliant-labs/forge/pull/1346))
- **obs:** issues' affected counts users, else chats/threads/workflows, and names the unit ([#1350](https://github.com/reliant-labs/forge/pull/1350))
- **obs:** sfp2 splits one message by its cause; issues that share a cause mark an incident ([#1352](https://github.com/reliant-labs/forge/pull/1352))
- **storage:** bound the Go module cache and the source cache with forge storage gc ([#1356](https://github.com/reliant-labs/forge/pull/1356))
- **ci:** consumer canary and pkg/ API-break gate (D2) ([#1359](https://github.com/reliant-labs/forge/pull/1359))
- **upgrade:** forge project upgrade applies every mechanical fix for the range, regenerates, and reports what is left ([#1362](https://github.com/reliant-labs/forge/pull/1362))
- **project:** always write AGENTS.md, auto-detect the agent harness, add thin pointer skills, name Reliant Forge on agent surfaces ([#1365](https://github.com/reliant-labs/forge/pull/1365))
- **install:** one-line installers — curl|sh, PowerShell, npx shim, Homebrew formula, prebuilt release binaries ([#1366](https://github.com/reliant-labs/forge/pull/1366))
- **deploy:** placement is per workload — one env mixes hosted and cluster parts, ordered by release_dependencies ([#1367](https://github.com/reliant-labs/forge/pull/1367))
- **deploy:** record every env deploy invocation as a deploy attempt on its control plane ([#1369](https://github.com/reliant-labs/forge/pull/1369))
- **deploy:** --claimable deploys with no account, with a claim block and a throttle block ([#1372](https://github.com/reliant-labs/forge/pull/1372))
- **env:** env up skips optional compose services, with one warning, when no Docker daemon answers ([#1373](https://github.com/reliant-labs/forge/pull/1373))
- **mcp:** forge mcp, a stdio MCP server for any agent harness ([#1371](https://github.com/reliant-labs/forge/pull/1371))
- **report-bug:** forge report-bug files a forge defect with the Reliant team ([#1381](https://github.com/reliant-labs/forge/pull/1381))
- **obs:** issue assignee, incident and timeline in obs issue/issues; obs issue comment and assign ([#1379](https://github.com/reliant-labs/forge/pull/1379))
- **svcerr:** classify runtime wire codes without hand-built Connect errors ([#1400](https://github.com/reliant-labs/forge/pull/1400))
- **build:** build and push the project image without a Docker daemon ([#1380](https://github.com/reliant-labs/forge/pull/1380))
- **openbao:** retired_auth_mounts declares removal of legacy auth mounts ([#1387](https://github.com/reliant-labs/forge/pull/1387))
- **site:** forge project new --kind site starts a frontend-only static site; kind-aware framework memory ([#1233](https://github.com/reliant-labs/forge/pull/1233))
- **tools:** one shared, locked, garbage-collected cache for every tool forge installs ([#1391](https://github.com/reliant-labs/forge/pull/1391))
- **mcp:** report_bug tool files a forge defect via forge report-bug ([#1385](https://github.com/reliant-labs/forge/pull/1385))
- **release:** one forge release at a time, cut by the release train ([#1384](https://github.com/reliant-labs/forge/pull/1384))
- **scaffold:** default new frontends to pnpm with local runtime bridges and an adoption playbook ([#1403](https://github.com/reliant-labs/forge/pull/1403))
- **obs:** support issue assignee me and unassigned filters ([#1412](https://github.com/reliant-labs/forge/pull/1412))
- **catalog:** generate browse-only RPC and typed code inventory ([#1417](https://github.com/reliant-labs/forge/pull/1417))
- **hosting:** use human identity login and server-owned project targets ([#1415](https://github.com/reliant-labs/forge/pull/1415))
- **accesstoken:** a daemon binding admits every scope not reserved for another binding kind ([#1455](https://github.com/reliant-labs/forge/pull/1455))
- **accesstoken:** daemon:manage, a person-only scope for managing one's own machines from the CLI ([#1461](https://github.com/reliant-labs/forge/pull/1461))

### Changed

- **`forge project new` applies the feature graph itself.** The scaffold now
  resolves its feature set with the loader's own rule
  (`FeaturesConfig.FollowingRequirements`, the `followPinnedRequirements` the
  loader runs on every load): a `--disable`d feature takes every unpinned
  feature that requires it with it, so nothing is written that the project
  would derive away. This replaces the hand-copied codegen → orm/migrations
  cascade; `--disable codegen` now also turns off frontend codegen, and
  `--disable build` deploy, exactly as their first load always did. A named
  frontend's app is scaffolded whether or not frontend codegen is on (the
  frontend-only shape), and `HasFrontend` (the dev IdP in docker-compose) and
  rescaffold ask the same question as the upgrade lane: is a frontend declared?
- **`forge project new` exits non-zero when the project's own first generate
  fails.** It printed "initial code generation failed", then "✅ Project created
  successfully!" and exited 0, so a script, a CI step or an agent carried on
  over a project that did not generate (the `--disable codegen` shape stayed
  broken that way). The rest of the scaffold still finishes (git init,
  `go mod tidy`) and the files stay; the error says the project is incomplete,
  what is missing, and the `forge generate` that completes it.
- **`tdd.AssertConnectError` (and `TableRPC`'s `WantErr`) read `svcerr.Code`**,
  the code `svcerr.Interceptor` sends, instead of `connect.CodeOf`. A handler
  test calls the `*Service` method directly, so a handler returning a bare
  `svcerr.NotFound("x")` — the documented shape — read as `unknown`. For a
  `*connect.Error` the two agree; the one difference is an unclassified error,
  which now asserts as `internal` (what the client reads) rather than `unknown`.
- **`testkit.NewConnectClient` serves behind `svcerr.Interceptor`**, innermost,
  as production's chain builders do — so the generated `NewTest<Svc>Server`
  answers a handler's bare `svcerr.InvalidArgument("…")` with
  `invalid_argument`, unary and streaming, where it answered `unknown`; and an
  unrecognised error reads `internal server error` there as it does in
  production, instead of its raw text. A test asserting either old answer was
  asserting what no client in production sees.
- **Generated proto mocks return
  `svcerr.Wrap(svcerr.Unimplemented("handler for X not yet implemented"))`**
  for an unprogrammed rpc, instead of a hand-built `connect.NewError`. The code and message are unchanged, the value
  is still a `*connect.Error`, and `errors.Is(err, svcerr.ErrUnimplemented)` now
  holds. Existing projects: `forge generate`.
- **svcerr's `*connect.Error` policy is documented and pinned**: a hand-built
  `*connect.Error` reaches the client exactly as built, wrapped text included —
  redaction applies to what svcerr classifies. The interceptor cannot tell a
  DSN from text meant for the user (a daemon's git rejection), and rewriting
  it would change every project's wire on a forge bump; the fix for
  `connect.NewError(code, err)` is at the call site (`svcerr.WrapOr`). The
  `api` skill says so.

- **`forge lint` fails when a gating lane could NOT run.** A frontend with no
  `node_modules` (or whose install failed), a typecheck with no compiler, a
  `buf.yaml` with no `buf` on PATH, or no golangci-lint that can analyze the
  module now exits non-zero by default. The last line names the lane, the
  reason and the command that fixes it (`npm ci` in the frontend's install
  root, `forge tools install buf`, ...). Before, such a run printed `⚠️ N gating
linter(s) passed; M could NOT run (...)` and exited 0 unless you passed
  `--strict`. That flag also turned every advisory finding into an error, so a
  gate that only wanted "fail when a lane did not run" had to grep the verdict
  text. The same applies to `--quiet`, `--scope`, `--json` (`"ok": false`) and
  `--gate-json`.
  - **Accept a skip by name, with a reason.** Use
    `forge lint --allow-skip 'frontend-typecheck=typechecked in the web job'`
    (repeatable; `lane,lane=reason` names several) or, in forge.yaml:
    ```yaml
    lint:
      allow_skip:
        - lane: frontend-typecheck
          reason: typechecked in the web job
    ```
    A lane is named as the verdict prints it (`frontend typecheck`) or with
    dashes (`frontend-typecheck`). An accepted lane that could not run is listed
    as `SKIPPED (allowed): <lane> — <reason>` and does not fail the run. An
    unknown lane or an empty reason is refused, and a lane that ran and found
    problems still fails. `--skip-frontends` still drops the whole frontend
    lane for a backend-only run.
  - **`--strict` has one meaning: advisory findings become errors.** It no
    longer has any effect on a gating lane that could not run. The one
    could-not-run case it still escalates is the advisory typed-config
    guardrail's, because that report is itself an advisory finding. The same
    holds for a frontend typecheck dialled to `lint.frontend.typecheck: warn`:
    it is advisory, so when it cannot run it warns instead of failing.
  - A lane that `--scope` does not select (frontend lint, graph, and the other
    whole-project lanes) is still reported as `not scoped, so not run` and does
    not fail. The same goes for a frontend outside the scope that could not be
    checked.
  - New `-unavailable` rule ids in `--json`: `buf-lint-unavailable` (it used to
    be `buf`) and `golangci-lint-unavailable` (it used to be `external`).
  - **Migration:** a CI job that passed only because a lane silently did not
    run now fails. You can fix the cause (install the tool, run `npm ci`). Or,
    if the job is meant not to run that lane, opt it out with `--allow-skip
'<lane>=<why>'` or `lint.allow_skip`. A gate that grepped the verdict for
    `could NOT run` to get this failure can drop the grep and trust the exit
    code.
- **A handler's `svcerr` error reaches the client with its Connect code,
  wrapped or not.** `return nil, svcerr.PermissionDenied("…")` used to arrive as
  `code = unknown`, because the constructors build sentinels and connect-go maps
  anything that is not a `*connect.Error` to unknown; only
  `svcerr.Wrap(svcerr.PermissionDenied(…))` worked. `serverkit.NewChain` now
  ends every chain with `svcerr.Interceptor()` (new, in `pkg/svcerr`), which
  applies `svcerr.Wrap` to whatever the handler returned: a typed error gets its
  code, an error already wrapped or a `*connect.Error` passes through unchanged,
  and an error nothing recognises becomes `internal` with
  `svcerr.InternalMessage`. It sits innermost, so audit, logging and metrics see
  the wire error. Writing `svcerr.Wrap` in a handler stays correct. A project
  that assembles its own interceptor list instead of `serverkit.NewChain` adds
  `svcerr.Interceptor()` itself.
- **`observe.Chain` and `observe.DefaultMiddlewares` install the svcerr
  interceptor too.** A project that built its chain with `observe.Chain` (not
  `serverkit.NewChain`) silently kept the old `code = unknown` for
  `return nil, svcerr.PermissionDenied(…)`; nothing failed, and only this file
  mentioned the fix. Both builders now end the chain with `svcerr.Interceptor()`,
  innermost, and `serverkit.NewChain` gets it through `observe.Chain`. Installing
  it yourself as well is harmless: an `svcerr.Interceptor()` passed in `Extras` is
  moved to the innermost position, never run twice (`svcerr.IsInterceptor`,
  `svcerr.WithInterceptor`). The chain is one longer than before, so code that
  indexes into it by position past the extras should account for the new tail.
- **`forge project new` no longer compiles the scaffold before returning.** The
  bootstrap generate skips its final `go build` and deploy-KCL render unless you
  pass `--verify`. That tail was the one CPU-saturating step (40s of the
  pipeline's 63s on a cold build cache), and it re-proved output that forge's
  own e2e corpus compiles on every change; your first `go build` or `forge
generate` runs the same check. `project new` never took a heavy slot and still
  does not: pinned by `TestRunNew_TakesNoHeavySlot`.
  own e2e corpus compiles on every change; your first `go build` or
  `forge generate` runs the same check. `project new` never took a heavy slot
  and still does not: pinned by `TestRunNew_TakesNoHeavySlot`.
- **Transaction isolation has no default; every writable transaction names
  its level.** pkg/orm had two opposite defaults: `RunTx`,
  `RunTxWithOptions` and `BeginDetached` with an unset level began
  SERIALIZABLE (RunTx retrying 40001/40P01 up to seven times), while
  `Client.BeginTx` and `RunTransaction` with nil options began at the
  database's READ COMMITTED, once. Two reliant ports changed isolation
  silently through that gap — `MergeWorktreeCleanupMetadata` relied on a
  `FOR UPDATE` lock, moved from READ COMMITTED to SERIALIZABLE and dropped
  updates under contention. Now `RunTx(ctx, opts, fn)`,
  `RunTransaction(ctx, opts, fn)` and `BeginDetached(ctx, opts)` take an
  `orm.TxPolicy` naming its isolation, which carries its attempt budget —
  the constants `orm.Serializable` (7 attempts), `orm.ReadCommitted` (1
  attempt) and `orm.RepeatableRead`, refined with `WithMaxAttempts` /
  `WithReadOnly` into an `orm.TxOptions` — and an unset level (or budget) is
  rejected with `orm.ErrInvalidTxOptions` naming the call site. One primitive
  rather than `RunTxSerializable` / `RunTxReadCommitted`: the level is a
  value, so it composes with every opener (RunTx, RunTransaction,
  BeginDetached) and passes through a wrapper unchanged instead of
  multiplying method names, and the retry budget is visible beside the level
  it belongs to. A required argument is as close to a compile error as Go
  allows; the zero value is the runtime error. `RunTxWithOptions`,
  `RunTransactionWithOptions`, `Client.BeginTx` and `orm.IsolationDefault`
  are removed, and `orm.IsolationSerializable` / `IsolationReadCommitted` /
  `IsolationRepeatableRead` are renamed `orm.Serializable` / `ReadCommitted`
  / `RepeatableRead`; `RunTxReadOnly(ctx, fn)` keeps its
  shape (SERIALIZABLE READ ONLY DEFERRABLE — a transaction that cannot write
  has one right level). `RunTransaction` honours the attempt budget like
  `RunTx` and reports an exhausted 40001/40P01 as `svcerr.Aborted`;
  `BeginDetached` cannot retry and requires `MaxAttempts == 1`. A `*Tx`
  someone else began is joined with `tx.Join(ctx, fn)`, which takes no
  level: one spelled at a join would claim an isolation the transaction may
  not have (`Tx.RunTx` remains, for `orm.Context`).
- **Rendered pods set `enableServiceLinks: false`. Behavior change.**
  Kubernetes injects `<SERVICE>_PORT=tcp://ip:port`, `<SERVICE>_SERVICE_HOST`
  and `<SERVICE>_SERVICE_PORT` into every pod for every Service in its
  namespace, and those names collide with typed config: a Service `temporal`
  made `TEMPORAL_PORT` unparseable as an int and CrashLooped a prod gateway
  (`ZITADEL_PORT` was the first outage of the class). Every pod template forge
  renders (Deployment, Job, CronJob, the observability node agent's DaemonSet,
  `forge.TestJWKS`'s Deployment) now opts out. `fw.Workload` gains
  `enableServiceLinks` (default off) to opt one workload back in, Full profile
  only (refused on hosted, the host runtime and on a job with `before`). The
  next deploy rolls every forge-rendered pod once, and a standalone Job gets a
  new spec-hash name. A workload that reads `*_SERVICE_HOST` / `*_SERVICE_PORT`
  must move to DNS or explicit env, or opt in: `migrations/v0.1.47`, section 4.

- **A Go cache budget no trim can reach is reported, not passed over.** The
  trim never deletes an entry used in the last 2h (a running build may need
  it), so a cache that takes in more than its budget in that window cannot be
  held to it — and every pass used to report itself finished while a 20 GiB
  budget held a 152 GiB cache. The pass now prints a `no trim can reach it`
  warning with the size written inside the floor and the fill rate, and
  records it in the GC record's new `over_budget` list (not a failure);
  `forge storage status` shows the same split.
- **Child go commands that set their own GOFLAGS keep `-trimpath`.** Tool
  installs (`forge ci` tools, golangci-lint) and the test suite's builds of
  scaffolded projects replaced GOFLAGS (`GOFLAGS=-mod=mod`, `GOFLAGS=`), which
  dropped the `-trimpath` default and gave every `t.TempDir()` project fresh
  cache keys each run. They now merge through `goexec.WithTrimpath`, and
  `TestGOFLAGSOverridesKeepTrimpath` fails on any new site that does not.

- **Checks build with `-trimpath`, so worktrees and scratch copies share one
  build and test cache.** Without it Go hashes every main-module package's
  absolute directory into its cache key: a fresh worktree of the same commit
  compiled the whole module again (267 packages, 0 of 73 test packages cached,
  in control-plane), and `forge ci verify-generated` — which regenerates in a
  fresh scratch directory every run — recompiled everything in its validate
  step every time (10.8s against 2.6s with the flag). `forge generate`'s
  compile check, `forge lint`'s golangci-lint and every `forge ci gate` check
  now merge `-trimpath` into the effective GOFLAGS (`goexec.CheckEnv` /
  `WithTrimpath`), and the scaffolded Taskfiles do the same for every task in
  a top-level `env:` block. A GOFLAGS that already says `-trimpath` or
  `-trimpath=false` is left alone; debug builds keep absolute paths. Measured
  with control-plane's own gate: four concurrent `task ci` runs in fresh
  worktrees went from 182–258s wall (802s summed slot wait) to 103–139s (304s).
- **Heavy slots default to min(CPUs / 2, memory GiB / 8), not CPUs / 4.**
  Memory is what protects the machine (the reclaim collapse the old constant
  was measured against), and it still decides on a 16 vCPU / 32 GiB VM. CPU
  sharing degrades gracefully instead — four CPU-bound test lanes at once took
  the same total time as running them in turn — and a heavy job is rarely
  CPU-bound throughout: four concurrent merge gates on a 16-CPU / 128 GiB Mac
  left the CPU ~33% idle at 4 slots while 304s of slot wait piled up, and at 8
  slots the worst gate's wall fell 139s → 116s (164s → 122s on a rerun).

- **Least-knowledge lint: the design's severities by default, and the two K3
  checks.** `forgeconv-deps-surface` (a foreign interface of more than ten
  methods with unused ones), `forgeconv-no-container-deps` and
  `forgeconv-deps-no-downcast` are now errors without `--strict`, as
  composition graph §7 planned one release after they landed as warnings; a
  fresh scaffold has none. New: `forgeconv-no-getenv` (a component package
  reading `os.Getenv` / `LookupEnv` / `Environ` — configuration its root's
  config reach cannot see) is a warning, an error under `--strict`; and
  `forgeconv-deps-root-config` (a Deps field holding the root
  `*config.Config`) is reported only under `--strict`, as a warning, because
  the scaffold still hands every component the root config. `--strict` makes
  every other least-knowledge finding an error.

- **The entity struct's types are idiomatic and lossless.** Field names spell
  Go initialisms in capitals (`ID`, `OrgID`, `APIKey`; the `<E>Field*` and
  `<E>Constraint*` constants follow); an integer column is as wide as it is
  declared (`INTEGER` → `int32`, `SMALLINT` → `int16`, `BIGINT` → `int64` —
  it was always `int64`); a `jsonb`/`json` column is `json.RawMessage` (nil
  for NULL), not `string`.
  `COMMENT ON COLUMN t.c IS 'forge:go-type=<type>'` declares the Go type of
  one column — a named enum
  over an integer, `map[string]any` over json, `<path>[;<pkg>].<Type>` —
  with no generated wire conversion (a CRUD rpc carrying it fails generate
  by name). The CRUD conversions follow: the wire's int32 enum number is
  stored at the column's width, json pairs through `[]byte`/`string`.
  **Upgrading:** regenerate; then rename references to the projected fields in
  hand-written code — `.Id` → `.ID`, `.UserId` → `.UserID`,
  `TaskFieldId` → `TaskFieldID` (`gopls rename`, or `gofmt -r` per name) — and
  adjust code that read an `integer` column as `int64` or a json column as
  `string` (`string(row.Payload)`, `json.RawMessage(s)`).
- **A `NOT NULL` column's `DEFAULT` applies when the field is unset — and an
  explicit zero is still stored.** The generated store wrote the Go zero for
  every defaulted column a caller left unset, so the DEFAULT never fired:
  `threads.status INTEGER NOT NULL DEFAULT 2` was stored as 0 by
  `CreateThread`, and `jsonb NOT NULL DEFAULT '{}'` failed the insert with
  `""` (reliant P5b). Bun's `default:` tag was never the answer — it reads
  every zero as unset and would turn an explicit `false` into a
  `DEFAULT true`. The entity type now carries the distinction
  (`codegen.ColumnInsertDefault`): a scalar whose DEFAULT is not its Go zero
  is a **pointer** field (`nil` = unset), and a column whose zero it can never
  hold keeps its type with `,nullzero` (a json document; an array with a
  non-empty DEFAULT; a scalar a CHECK keeps from its zero, which is every born
  enum column). `pkg/crud` gives unset one meaning on every write: `Create`
  omits the column, a full-replace `Update` and `Upsert`'s conflict branch
  keep the stored value; a `,nullzero` slice is no longer normalized to `{}`.
  The CRUD create op stops pasting the DEFAULT's literal into Go
  (`schemaDefaultAssigns` is gone): it leaves the field unset and the
  database applies its own DEFAULT, whatever expression it is. **Upgrading:**
  regenerate; a NOT NULL column whose DEFAULT is a non-zero scalar becomes a
  pointer field, so hand-written code that reads or writes it changes from
  `row.Status` / `row.Status = 2` to `*row.Status` / `row.Status = ptr(2)`;
  born enum (TEXT + CHECK) and json columns keep their types.
- **`database.orm.package` places the generated data layer.** The ORM always
  projected into `internal/db` (`package db`) and refused any name the
  project already declared there — so a project with its own data layer in
  `internal/db` (reliant: 30 of 55 names, `type Chat = core.Chat`, `Repo`,
  `Daemon`) could not have the store at all without renaming thousands of
  references first. `database: {orm: {package: internal/store}}` in
  forge.yaml puts every `<entity>_orm_gen.go`, `store_gen.go` and
  `_repo_ext.go` seam in that directory, declaring its package; the
  collision refusal and `//forge:no-orm` read that package. Every consumer
  follows it: CRUD wiring and test factories import it (as `db`), compose.go
  provides `<pkg>.Store` / `<pkg>.<Entity>Store` Deps fields,
  `forge project shapes --kind store`, and the drift guard and its hints.
  Moving the key reclaims forge's previous projection from the old directory (the
  `_repo_ext.go` seams are yours and stay). Default unchanged: `internal/db`.
  The collision refusal now offers the key. `generator.GeneratePlanORM` takes
  a `config.ORMConfig` in place of its two unused module/service arguments.
- **A view can be a read-only entity.** forge projected BASE TABLEs only, so
  a view's row type was hand-written (reliant: `chats_with_activity`, the one
  definition of a chat's activity). `COMMENT ON VIEW v IS 'forge:entity'`
  (regular or materialized; `key=<column>` names the key, else `id`) projects
  it: the row struct, `List<E>` / `Count<E>`, `Get<E>ByID` when it has a key,
  and the matching read-only store — no write is generated. Non-key columns
  are pointers (the catalog cannot say a view column is NOT NULL). Views
  without the marker are not projected. `schemadef.IntrospectViews` and
  `shadowdb.Views` read them from the same shadow apply as the tables.
- **The merge driver is set up per worktree, and forge says what it changed.**
  Any forge command run in a project (`forge db migration rebase` was the one
  noticed) pointed the repository's `merge.forge-generated.driver` at a forge
  binary and routed forge's generated and state files to it in
  `info/attributes`, silently, in the repository's common git directory that
  every linked worktree reads. The command names one forge binary, and
  worktrees are on different branches with different pins, so the last forge to
  run decided how every other agent's rebase merged. The command now goes in
  the worktree's own `config.worktree` (forge enables `extensions.worktreeConfig`
  once, which git has honoured since 2.20 and go-git accepts; it declines for a
  bare repository or an explicit `core.worktree`, and
  `FORGE_MERGE_DRIVER_SHARED=1` keeps the old shared placement), so a worktree
  merges with the forge its own commands run. The routes are no longer copied
  into the shared `info/attributes` when the project's committed
  `.gitattributes` already declares them, as every scaffolded project's does.
  What is still written is reported: each setting with its scope and old value,
  the git directory, how many worktrees share it, and the undo. A run that
  changes nothing stays silent, and `FORGE_NO_MERGE_DRIVER=1` still opts out.
- **A composite-primary-key table gets a store.** It used to get no entity at
  all, only an info line, so counters and join tables (reliant:
  `message_order_counters`, `project_daemons`, `connection_secrets`, …) were
  hand SQL. The entity struct and store now project, addressed by the WHOLE
  key: `Get<E>ByPK(ctx, db, k1, k2)` and `Delete<E>ByPK` take one parameter
  per key column, `Upsert<E>` resolves a conflict on every key column, and
  Create/List/Count/Update/UpdateMasked address the row by the struct's key
  fields. `pkg/crud.Repo` gains `GetByPK` / `DeleteByPK` (a key entity), and
  its Update, UpdateMasked, Upsert and zero-row classification address a
  composite key by every column (Bun's `WherePK`); PK columns stay out of the
  SET list. CRUD wiring still needs a single-column key, and there is no ULID
  fill or cursor pagination for a composite key.
- **Entities are named from their table, and a CRUD rpc that matches no table
  is refused.** A CRUD rpc's entity found its table only as
  `Pluralize(snake(<E>))`, so a singular-named table (`daemon_attachment`,
  `provider_backoff`) matched nothing and its `Get<E>` silently became a
  pb-through stub. The join now matches a table by its own entity name (its
  singular, camel-cased), then the plural and the singular of `<E>`; a table
  whose name derives to the wrong thing declares what it holds with
  `COMMENT ON TABLE t IS 'forge:entity-name=<Name>'`, which also names its
  store. A unary, unmarked CRUD-named rpc whose entity has a wire message but
  matches no table, and that no handler implements by hand (its only method
  is forge's unwired stub, or none), now fails `forge generate` (under the
  CRUD step's gate), naming the rpc and the tables it looked for. The seed scope and the
  ownership audit look for the singular too. **Upgrading:** a project with
  such an rpc gets the refusal on its next generate: write the migration,
  declare `forge:entity-name`, or mark the rpc `// forge:custom` (what it
  already was in effect).
- **Continuous profiling captures CPU and the live heap by default; allocation,
  goroutine, mutex and block profiles are opt-in (`forge/pkg/observe`).** The
  profiler still takes a 10s CPU profile every minute, but now snapshots the
  heap every 15 minutes and exports only `inuse_space` / `inuse_objects`. Go's
  `alloc_space` / `alloc_objects` are cumulative since process start, so each
  snapshot repeated every allocation site the process ever had and grew with
  uptime: in a production deployment they were 97.7% of stored profile rows (99.2%
  of bytes), and one service's grew from 11k to 39k rows per snapshot over 8
  hours. The new defaults keep about 0.3% of that deployment's rows (PROFILES.md
  has the measurements). Choose the set with `observe.Config.Profiles`
  (`ProfilesConfig{Types, HeapInterval}`), or per deploy with `FORGE_PROFILES`
  (`cpu,heap,alloc,goroutine,mutex,block`, or `none`) and
  `FORGE_PROFILES_HEAP_INTERVAL`, which win over the config; invalid values
  are logged and ignored. Mutex and block profiles set the runtime's sampling
  rates only while selected and restore them on shutdown. Opted-in allocation
  counters stay cumulative, at the heap cadence. A live-heap snapshot also no
  longer carries the locations and functions of allocation-only stacks.
- **The ORM projects every applied table, whatever its rpcs.** The store
  (`<entity>_orm_gen.go`, `<Entity>Store`, delegates, the `_repo_ext.go` seam)
  used to exist only for a table some managed service declared a CRUD rpc
  for, so a project whose CRUD-named rpcs are all `// forge:custom` — or whose
  tables have no rpc at all — got no data layer from `forge generate` (reliant:
  zero of 55 tables). The store now follows the schema: every BASE TABLE with a
  single-column primary key is projected, a table no rpc names under the
  singular of its name (`message_content_blocks` → `MessageContentBlock`).
  CRUD wiring, pages and seed roots still key on CRUD rpcs.
  `COMMENT ON TABLE t IS 'forge:no-entity'` keeps one table off the store (and
  off CRUD wiring);
  `//forge:no-orm` still opts out the whole data layer. The ORM step no longer
  needs a service, only an entrypoint, and a name collision's advice now names
  the table opt-out (`// forge:custom` no longer takes a table off the store).
  **Upgrading:** the next `forge generate` writes a store for each table that
  had none. If one of them redeclares a name your `internal/db` already
  declares, generate refuses and names it: rename yours, or add
  `COMMENT ON TABLE <t> IS 'forge:no-entity'` in a migration.
- **`lifecyclekit` no longer re-exports `operatorkit.Run`, `Controller` and
  `Options`, so importing it never links controller-runtime.** Every binary
  that imported lifecyclekit for `Supervise`, `WrapWorker` or `Singleton`
  linked `sigs.k8s.io/controller-runtime` and its Kubernetes tree (~1.8 MB),
  operators or not. The three names live only in
  `forge/pkg/appkit/operatorkit`; the scaffolded `lifecycle.go` names it
  directly, and a `go list -deps` guard pins that lifecyclekit reaches no
  `k8s.io` package. An owned `lifecycle.go` that names the removed symbols:
  `forge skill load migrations/v0.1.46/operatorkit-bridge`.
- **`PRE_STOP_DELAY` and `SHUTDOWN_TIMEOUT` follow one rule: zero is the
  default, negative is none** — the rule every `serverkit.Config` duration
  already used. `ShutdownTimeout <= 0` always became the 30s default, so "no
  shutdown window" could not be said, while "no pre-stop pause" had to be
  written negative. A negative `ShutdownTimeout` (config, env, or
  `serverkit.Drainer`) is now a window over as it opens; "none" is never
  "unbounded", since the kubelet ends the shutdown at the grace period anyway.
  The rendered `terminationGracePeriodSeconds` reads both the same way: `0s`
  used to add 0 while the server spent its default (a SIGKILL mid-drain), a
  negative adds nothing, and any Go duration (`1m30s`, `500ms`, rounded up)
  is read instead of falling back to the default.
- **`forge generate` refreshes a stale vendored `proto/forge/v1/forge.proto`
  (and `proto/buf/validate/validate.proto`).** It vendored them only when
  missing, so a project kept the forge.proto of the forge it was scaffolded
  on: reliant could not write `(forge.v1.service).audience` until it
  hand-synced the file. A copy that differs from the running forge's (after
  the go_package/CRLF normalization `forge lint --vendored-protos` uses — now
  one shared `assets.NormalizeVendoredProto`) is re-copied and reported as
  `🔄 Refreshed <path>`. A disowned copy (`forge project disown <path>`) is
  kept, and so is forge's own source copy in forge's repository.
- **`forge env up` converges a host-run managed identity with `pkg/identity`
  (FI4).** An env whose `identity` runtime is `forge.IdentityOnHost {infra}` is
  converged against its host Zitadel after the infra is up and before any host
  service starts, with the same library the control plane runs for hosted
  envs, authenticated by the bootstrap PAT (`idp_pat_path`), in the server's
  default instance. Non-secret outputs go to `.forge/identity/<name>.json`;
  the broker token, client secrets and machine keys go to the env's secret
  store under the env var each `forge.IdentityRef` resolves to, so a host-run
  API gets `jwt_issuer`, `jwt_audience`, `oidc_*`, `idp_base` and
  `idp_broker_token` with nothing copied. The launch pre-flight no longer asks
  for those store keys beforehand.
- **Removed: the `auth idp-provision` command, the `idp-provision` workload and
  its env binding, `deploy/kcl/<env>/idp_identity_gen.k`, and the
  `pkg/devidp` provisioning half** (`Reconcile`, `Spec`, `Identity`, the
  publishers, `EnsureProject`/`EnsureSPAApplication`, `ProvisionLoginBroker`,
  `SecretFile`, `RedirectGlob`/`LogoutGlob`). `pkg/devidp` keeps the sign-in
  broker's client (flow, login, password reset, token file). A project that
  has the old job migrates by declaring `identity = forge.ManagedIdentity
{runtime = forge.IdentityOnHost {infra = "idp"}}` on its dev Bundle.

- **`applier = "forge"` is a transitional state, not a permanent one.** Every real
  env, the platform's own included, moves onto build → OCI bundle → ledger → Flux,
  and direct apply narrows to dev and ephemeral envs. The schema, the skills
  (`deploy/shape`, `deploy/flux`, `deploy/flux-safe`, the v0.1.45 migration) and the
  direct-apply notice now say so, and name `hub_converges` as the way to move.
- **Static and Firebase frontends ship after the promotion is recorded**, from the
  machine that deploys, for an env whose every unit is the hub's too (the
  pre-record pass only checks they can ship).
- **The observability outputs are one file per service, so a rebase no longer
  rewrites them.** Three files listed every service:
  `deploy/observability/dashboard-spec_gen.json`, `alert-defaults_gen.json`
  and `dashboards/saved-searches_gen.ndjson`. Two branches that each added a
  service changed all three, at the same sorted position whenever the
  services were neighbours, and in JSON so repetitive that git aligned even
  distant insertions onto each other. The merge driver kept one side, so on
  reliant every lane's rebase was followed by a generate that rewrote about
  1,500 lines, and then an amend. The spec is now written as
  `deploy/observability/spec/project_gen.json` plus one
  `spec/service-<svc>_gen.json` per service. Each service file carries that
  service's dashboard, its saved searches and its alert entry. The saved
  searches are now one `dashboards/<project>-service-<svc>_gen.ndjson` per
  service. `alert-defaults_gen.json` (now `forge.alert-defaults/v2`) no
  longer lists services. Two such branches touch disjoint files, so git
  merges them, with or without forge's driver, into exactly what a generate
  over both writes. The assembled spec the release bundle and the console
  read is unchanged (`forge.dashboards/v1`). `forge generate` removes the old
  files if nobody edited them. The local stack's `docker-compose.yml` is
  yours, so pick up its new saved-search loader, which reads every
  `*_gen.ndjson`, with `forge project upgrade`. Until then the local HyperDX
  loads no generated saved searches.
- **A bundle now seals the env's `observability_policy`, so its digest changes
  for envs that set one.** The release shape recorded on the ledger carried
  `observability_policy` (what the env opted out of), but `forge env build`
  never passed it to `bundle.Build`, so the config blob sealed inside the
  bundle, and the digest over it, left it out; `delivery_policy` was sealed
  correctly. An env that declares `forge.Observability` with anything switched
  off or opted in gets a new bundle digest on its next build, even with no
  other change (envs that declare none, or opt out of nothing, are unchanged).
  `ProjectShape` and `Build` now build the shape through one constructor, and
  `TestBundleSealsEveryShapeField` fails when a shape field is recorded but not
  sealed. See `forge skill load migrations/v0.1.46`.
- **`forge generate` deletes the stale files it generated.** A forge-certified
  file that no emitter writes any more was only listed, with "run with
  --force-cleanup to delete", and `--force-cleanup` was hidden from `--help`
  — so the files stayed and kept compiling. On reliant, marking the
  model-endpoint rpcs `// forge:custom` left
  `internal/handlers/model_endpoint/factories_gen_test.go` behind. Now a
  stale file whose bytes are still exactly what forge rendered is deleted (the
  delete is journaled, so a run that fails later puts it back). A stale file
  that was hand-edited is kept and listed with the two ways to settle it:
  `forge generate --force-cleanup`, now in `--help`, deletes those too, and
  `forge project disown <path>` keeps one as yours. The sweep is skipped, and
  says so, when a step failed as a warning that run, since that step's outputs
  look stale only because it wrote nothing. A path in the scaffold-once ledger
  is never deleted, even when it still carries a marker from the forge
  version in which it was regenerated every run.
- **`forge db migration new` writes a short header; `--context` writes the
  full one.** Every new migration used to open with the reconstructed schema,
  the whole previous migration and every filename in the directory — 4,658
  lines on reliant, most of them the baseline it had just squashed, above a
  few lines of SQL that agents and reviewers then had to find. The header now
  says how many migrations make up the schema, which is newest, and where to
  read it (`forge project shapes --kind table`, `forge db introspect`).
  `--context` (implied by `--dsn`) writes the old block.

- **BEHAVIOR CHANGE: `forge.flux_chart()` is hardened and sized by default (F8).**
  The chart's own RBAC let both controllers read every Secret and ConfigMap
  cluster-wide and impersonate ANY ServiceAccount, and its defaults (4 workers,
  100m/64Mi, no priority) let one slow rollout block every other author's
  deploy. The default now installs: per-namespace controller RBAC
  (`rbac = "namespaced"`: Flux CRs cluster-wide, leader election in `flux-system`,
  impersonation pinned by `resourceNames`, Secret reads only where a RoleBinding
  names `flux-tenant-reconciler` / `flux-tenant-source`, written with
  `forge.flux_namespace_bindings(ns)`); multitenancy on with no cluster-admin
  binding; `--concurrent=16 --concurrent-ssa=8 --requeue-dependency=10s`
  (source-controller `--concurrent=8`); `CancelHealthCheckOnNewRevision` and
  `DisableConfigWatchers`; requests and limits; PriorityClass `forge-delivery`;
  NetworkPolicies reduced to `allow-egress` (ingress to every `flux-system` pod
  only from `flux-system` pods), `allow-scraping` only for the namespaces in
  `scrape_namespaces`, no `allow-webhooks`; Pod Security `restricted` on
  `flux-system`. Every piece is overridable (`rbac = "pinned" | "chart"`,
  `network_policies = "chart"`, `pod_security`, `feature_gates`, `values`, ...).
  A namespace holding Flux objects needs `flux_namespace_bindings` or its source and
  apply fail `Forbidden`. See `migrations/v0.1.46` and
  `docs/runbooks/flux-patch-and-upgrade.md`.
- **`forgeconv-deps-are-interfaces` explains a struct-VALUE dep.** A Deps
  field typed as a struct value (`Policy netguard.Policy`) is still reported
  — deliberately, though its exported func fields look like the func seams the
  rule accepts: such a type's methods fall back to the real thing when a func
  field is nil (the system resolver) or build live handles (a dialing
  `*http.Transport`), and a value cannot be left unset, so the zero value
  `Deps{}` and the generated harness pass reaches the network. The finding now
  leads with the fix that fits: when the value is derived from configuration,
  take the config block and derive it in `New`.

- **Each object's tree (`<unit>/<phase>`) is part of the bundle's config digest**,
  so a release that re-homes an object has a different digest even when its bytes
  are unchanged. Bundles built before this release have a different layout and so
  a different digest; this is the one-time migration above.

- **`forge.HelmChart.namespace_labels` refuses `app.kubernetes.io/name` and
  `app.kubernetes.io/managed-by`.** forge stamps both on the Namespace it
  creates for a chart, but it only DEFAULTS them, so that a chart's own name
  label survives for its selectors. On the Namespace, a declared value therefore
  replaced forge's in silence. Declaring one now fails KCL evaluation, as
  `forge.dev/*` and `kubernetes.io/metadata.name` already did. `RenderHelmChart`
  refuses a spec carrying any of these keys before it runs helm, so a spec that
  reaches it some other way is refused too. Drop the key: forge's values are the
  chart's `name` and `forge`.

- **Chart pruning uses recorded UIDs and a non-expiring apply/prune lock.**
  Label-only enumeration could delete a copied object or a concurrent applier's
  resources. Owned charts now atomically lock before any chart write and record
  successful SSA-response UIDs in `kube-system/forge-chart-inventory-<hash>`.
  Only prior inventory UIDs are prune candidates; UID/resourceVersion-conditional
  DELETE protects replacements and intervening ownership/prune-policy changes.
  The first run deletes nothing; failed applies leave inventory unchanged and
  prune nothing. CRDs, Namespaces, PV/PVC, StatefulSet and Secret remain protected,
  as do Flux prune-disabled annotations and controller-owned objects. Plans use
  the same inventory/UID guards. Inventory and prune errors fail the deploy.
  **Operational change:** the applier needs ConfigMap access in kube-system.
  The lock never expires or admits automatic takeover. Failed/cancelled/crashed
  commands retain it; terminate/fence the old writer and children, resolve
  outstanding writes, then use `forge cluster recover-chart-lock` with explicit
  context, owner/chart, inspected UID/resourceVersion and holder confirmation.
  See `deploy/flux` for the safety procedure. Previously untracked stale objects
  still require one-time manual deletion. `prune = False` disables deletion,
  not serialization or inventory tracking.

- **BEHAVIOR CHANGE: a re-apply of a `forge.HelmChart` now deletes the objects
  the chart stopped rendering.** forge applies a chart with `kubectl apply`,
  which never deletes, so an object a chart version dropped (the Flux chart's
  ClusterRoles and NetworkPolicies are the case that surfaced it) stayed live forever,
  including security objects: an `allow-webhooks` NetworkPolicy and a
  `cluster-reconciler-impersonator` ClusterRole and binding had to be deleted by
  hand. forge now stamps every object a chart renders with
  `forge.dev/chart-owner=<project>.<env>` and, after a chart's apply fully
  succeeds, deletes the objects carrying that stamp (and that chart's
  `forge.dev/workload`) that the new render no longer contains. It never
  deletes a CRD, a Namespace, or a PersistentVolume / PersistentVolumeClaim /
  StatefulSet / Secret (kept, and reported); an object annotated
  `kustomize.toolkit.fluxcd.io/prune: disabled` (the same escape hatch a Flux
  bundle honours); an object with `ownerReferences`; or anything from a chart
  whose render is empty or unreadable. `prune = False` on the `forge.HelmChart`
  turns it off for that chart. Objects a chart dropped BEFORE this version carry
  no stamp and are never deleted: remove those by hand once. A `--target` apply
  of something else renders no chart and prunes nothing. See
  `migrations/v0.1.45/helm-chart-prune`.

- **`pkg/alerting` keys its partitions by `Owner`.** The package's opaque
  partition key now uses the word forge already uses for whose a row is
  (`forge:owner`), instead of a vocabulary forge removed: `RuleKey.Owner`,
  `EventQuery.Owner`, `Limits.MaxRulesPerOwner`, `FileRuleSource.Owner`,
  `RuleSource.Owners`, `StateStore.Owners` and `StateStore.LoadOwner`. In the
  `pgstore` schema, `alert_instances` and `alert_events` are keyed on an
  `owner` column and their indexes are named for it. A consumer that copied
  `pgstore.SchemaSQL` into its own migrations renames that column in both
  tables in a new migration.

- **`forge generate` validates without linking, and loads the tree once.**
  The validate step ran `go build -o /dev/null ./...`, which links every main
  package and throws the binary away, then loaded the whole tree again through
  go/packages to typecheck `_test.go` files, type-checking every dependency
  from source. On reliant (19 main packages, cgo, so each link is an external
  gcc/ld run) that was 217s of a 258s run. It is now one
  `go list -e -export -test -deps ./...`: go list runs the real compiler on
  every package and every test variant (it reports their export data) through
  the shared build cache, and never links. A main package's compile error
  still fails validation; the one linker-only error a generator can cause, a
  main package without `func main`, is checked directly. Errors are read from
  go list's per-package JSON, so a broken library is reported once, not once
  per importer. Ownership rules are unchanged: a non-test compile error or a
  forge-owned `_test.go` fails the run, a user-owned `_test.go` warns. The
  test variants it compiles are the ones `go test` builds next, which then
  finds them cached. The post-rollback "does the restored tree compile?"
  check uses the same no-link compile. If go list itself cannot run, both
  fall back to `go build`. Measured on reliant (load average 60-110 on 16
  cores): a `forge generate` that changes nothing went from 274s to 51s
  (validate 206s to 14s); one that rewrote two files from 236s to 142s
  (validate 218s to 97s, most of it compiling their dependents' test
  variants, which `go test` then reuses); and from an empty build cache the
  validate commands went from 872s (`go build` 814s, typecheck 58s) to 617s.
  On re-pin, the first generate in a checkout compiles every package's test
  variant once (about 200s on reliant when the non-test build is already
  cached); every later run, and the next `go test`, reuses them.
- **`FORGE_NO_GIT_HOOKS` is the name for opting out of forge's git hooks, and
  `forge generate` says which hooks it ran.** `FORGE_NO_HOOKS=1` stops forge
  setting `core.hooksPath=.githooks` and its merge driver in a clone. Agents
  kept setting it expecting `forge generate` to skip forge.yaml's
  `generate.hooks` (reliant's `make sqlc`), and it never did. It is now
  spelled `FORGE_NO_GIT_HOOKS`; `FORGE_NO_HOOKS` is still honoured as the same
  git-only opt-out, so a clone opted out under it stays opted out. Generate
  hooks still always run: a skipped hook leaves output that still compiles but
  is stale, and `make sqlc` measured 3s of reliant's generate, so there is no
  skip flag. The generate output names every hook before they run and confirms
  each one (`✓ generate hook "sqlc" ran (3.2s)`); with either git-hooks
  variable set, the step says that it does not skip these. A run narrowed with
  `--steps` or `--templates-only` that leaves the hooks out now prints
  `⏩ generate hooks NOT run (...)` naming them and the paths they write.
  `forge generate --help` has a Hooks section saying all of this, and so do
  the forge-managed `.githooks/pre-commit` comment and the `architecture`
  skill. On re-pin, `forge generate` rewrites `.githooks/pre-commit` (the
  comment only); rename `FORGE_NO_HOOKS` to `FORGE_NO_GIT_HOOKS` where you set
  it.
- **A config env var set to `""` is unset, for every field type.**
  `pkg/config`'s env layer read an empty variable as a value for strings, bytes
  and lists, and as unset for numbers, bools and durations. So `TEMPORAL_HOST=`
  (what compose's `X: ${X}`, a template rendered from a missing key, or
  `export X=` produce) replaced a `localhost` default or a config file's value
  with `""`, and `ALLOWED_REGISTRIES=` cleared a defaulted list. Every kind now
  reads it as unset and the file or default value stands. An explicitly empty
  value is a flag's to set: `--pprof-addr=` turns pprof off,
  `--allowed-registries=` clears a list. A required field whose variable is set
  but empty fails with an error that says so. The generated KCL config schema
  gains a `check:` refusing `field = ""` for a non-sensitive string field with a
  non-empty default: it would render an env value the process ignores, so the
  render fails and names the flag instead. On re-pin, `PPROF_ADDR=` no longer
  disables pprof (pass `--pprof-addr=`), and `forge generate` rewrites
  `deploy/kcl/config_gen.k` with the checks.

- **`serverkit.RequireComplete` checks exactly the inventory's services.** It
  used to register each inventory service's whole proto FILE and demand every
  service in it, so a file declaring a forge-managed service beside an
  unmanaged one refused to boot a complete server. `serverkit.ProjectServiceFiles`,
  which built that file-scoped registry, is removed; `RequireMounted` with a
  descriptor source you build is unchanged.
- **BREAKING: a binary's root config registers every leaf as a persistent
  flag, and `Register<Msg>SharedFlags` is gone.** The generated
  `Register<Msg>Flags(cmd)` for a `(forge.v1.binary_config)` message with no
  `command` now registers all of its leaves, composed blocks included, as
  PERSISTENT flags on the command it is given (the binary's root), via the new
  `config.RegisterPersistentFlags`; it used to register only the message's own
  leaves, as LOCAL flags, beside a separate `Register<Msg>SharedFlags` for the
  composed blocks. That split modelled binaries as subcommands of one root,
  which `command` now expresses directly, and it left a root config's own
  flags invisible to the binary's subcommands. Replace
  `Register<Msg>SharedFlags(root)` + `Register<Msg>Flags(root)` with one
  `Register<Msg>Flags(root)`. `config.RegisterSharedFlags` /
  `RegisterOwnFlags` remain as library primitives.
- **ClickStack is the local observability stack, and it is ON by default.**
  `forge env up` now runs ONE container, HyperDX's no-auth _local mode_ image
  (ClickHouse, the HyperDX UI and an OTLP collector), in place of the opt-in
  Grafana LGTM stack. Host processes are handed
  `OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:<port>` and
  `OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf`, as a pair and only when the shell,
  `config.k` and the workload's `env` set neither (a user's gRPC endpoint is
  never paired with our protocol), so traces and metrics reach HyperDX with
  nothing to register and no key to copy. Frontend dev servers get this
  project's collector base URL (the port compose actually published, so their
  `/_otel` proxy cannot reach another project's ClickStack) and the env name
  (`NEXT_PUBLIC_ENVIRONMENT` / `VITE_ENVIRONMENT`), which the browser reports as
  `deployment.environment.name`. The frontends' `frontend_<name>.log` console
  mirror is not tailed, because the HyperDX browser SDK already ships the same
  console and the two would store every line twice. The collector tails the per-service
  files `forge env up` already writes under `.forge/logs/<env>/`, parsing the
  JSON lines the runtime emits (`trace_id`/`span_id` become the log's trace
  link), and that is the one local log path. Every port is published on
  `127.0.0.1`; ClickHouse is not published, and its passwordless `default` user
  is replaced by a dev-only credential. State persists in named volumes. The
  HyperDX sources (Logs, Traces, Metrics) are pre-created, and HyperDX dashboard
  JSON dropped into `deploy/observability/dashboards/` is loaded within seconds
  by HyperDX's file provisioner. Turn it all off with `_observability = False` in
  `deploy/kcl/dev/main.k`. `forge env status` now reads traces, metrics (gauge,
  sum and histogram) and logs back from ClickHouse, by service name.

  Gone with it: the `lgtm` and `alloy` compose services,
  `deploy/alloy-config.alloy`, the generated Grafana dashboards under
  `deploy/observability/grafana/`, and the Grafana MCP example. Profiles are not
  collected locally yet. An existing project keeps its own `docker-compose.yml`
  and `deploy/kcl/dev/main.k` (both are yours); load `migrations/v0.1.44` to move
  it over.

- **Frontends ship the HyperDX browser SDK, initialised, with a same-origin
  `/_otel` route.** Next.js and Vite scaffolds now install
  `@hyperdx/browser` (exact-pinned `0.26.0`) and start it from the generated
  `src/lib/otel_gen.ts`. It captures uncaught errors, unhandled rejections,
  `console.*`, fetch/XHR spans, document load, long tasks and web vitals, and
  sends them as OTLP to `<basePath>/_otel/v1/{traces,logs}` on the page's own
  origin, so the bundle holds no collector address and no secret (the SDK's
  required `apiKey` is a public placeholder; a collector that enforces ingestion
  auth has its proxy strip or replace it). `next dev` rewrites and `vite`
  `server.proxy` forward `/_otel` to `OTEL_EXPORTER_OTLP_ENDPOINT` (default
  `http://127.0.0.1:4318`). A static export has no server, so a deployed
  environment routes `/_otel` at its ingress; the production default is
  therefore off until the frontend's `otel_endpoint` is set. `forge lint
--static-export` stays green because the rewrite is gated to development.
  Session replay is shipped but **off**, and when enabled
  (`NEXT_PUBLIC_OTEL_REPLAY` / `VITE_OTEL_REPLAY`) forces all text and inputs
  masked. Network bodies are not captured. `traceparent` on every RPC is
  unchanged and still always on. No Sentry SDK is scaffolded.

  **Breaking, web-runtime 0.4.0.** The `@reliantlabs/forge-web-runtime/otel`
  subpath and its eight `@opentelemetry/*` SDK peers are gone: HyperDX registers
  the page's one global tracer provider, and a second registration silently
  loses. `initClientTelemetry` is gone too; the new `/telemetry` subpath's
  `initBrowserTelemetry` replaces both. `reportException()` (barrel) records an
  error a React/Next boundary caught, and `RuntimeErrorBoundary`, `error.tsx`
  and `global-error.tsx` call it.

  **Browser and API spans share one trace.** The serve scaffold builds
  `otelconnect.NewInterceptor(otelconnect.WithTrustRemote())`. By default
  otelconnect only _links_ to an inbound `traceparent`, so a page and the API
  call it made were two traces even though the header arrived intact. Found by
  running the stack: ClickHouse held them under different trace ids. `serve.go`
  is scaffold-once, so an existing project adds the option by hand.

  **The browser reports `deployment.environment.name`**, the key the backend
  uses, so a browser span and a server span of one trace carry the same
  environment. The forge env name is rendered into the runtime config document
  (`config.js`) as `ENVIRONMENT` for every env forge writes it for, and
  `forge env up` also hands it to the dev server (`NEXT_PUBLIC_ENVIRONMENT` /
  `VITE_ENVIRONMENT`). A declared `config.environment` wins. A hosted frontend's
  `config.js` is written by the control plane from its `runtime_config`, which
  this change leaves as published; declare `ENVIRONMENT` there when you turn
  hosted browser telemetry on.

  **Existing projects** (load `migrations/v0.1.44`): `forge generate` rewrites
  `src/lib/otel_gen.ts`, raises the web-runtime range to `^0.4.0` and adds
  `@hyperdx/browser` at the runtime's pin to each web frontend's
  `package.json`. A scaffold-once `providers.tsx` (Next.js) or `main.tsx`
  (Vite) that still calls `initClientTelemetry()` must drop that call and its
  import, and `next.config.ts` / `vite.config.ts` need the `/_otel` proxy block.
  **Requires `@reliantlabs/forge-web-runtime@0.4.0` on npm** before a released
  forge scaffolds or regenerates a frontend.

- **Forge is open source: Apache License 2.0, replacing the Business Source
  License 1.1.** The license covers the whole module (the CLI, every
  `forge/pkg` library, the KCL modules) and `@reliantlabs/forge-web-runtime`,
  which is published as 0.4.1 under `Apache-2.0`. Every version published
  before this change is also licensed under Apache-2.0, alongside BSL. Code
  forge generates, scaffolds or copies into a project belongs to that project
  and carries no attribution obligation (README, "License"). `NOTICE` is new.
  The npm package ships `LICENSE` and `NOTICE`; `TestWebRuntimeShipsTheRepoLicense`
  keeps its copies identical to the root, and the release workflow refuses a
  tarball without them. Contributions are signed off under the Developer
  Certificate of Origin rather than a CLA (CONTRIBUTING, "License of
  contributions").

- **Every successful call is logged again by default; sampling is a
  per-environment setting in typed config.** `observe.LoggingInterceptor`
  (`rpc completed`) and `observe.LogMiddleware` (component calls) sampled
  successes out of the box — one per procedure per minute. They now write
  every success unless their caller passes `observe.WithSuccessSampling(d)`.
  Failures and successes over 1s are always logged. The scaffolded
  `proto/config/v1/config.proto` declares `log_success_sample_window`
  (default `0s`; env `LOG_SUCCESS_SAMPLE_WINDOW`, flag
  `--log-success-sample-window`), so a deployment sets it per env in
  `deploy/kcl/<env>/config.k`, and the scaffolded `serve.go` passes the
  loaded value to `observe.Chain` as `LogOptions`. `forge/pkg/observe` reads
  no environment: an existing project adds the field to its AppConfig and
  `LogOptions: []observe.LogOption{observe.WithSuccessSampling(cfg.LogSuccessSampleWindow.AsDuration())}`
  to the `observe.Deps` in its owned `serve.go`.
  `observe.DefaultSuccessSampleWindow` is removed (there is no default
  window).
- **One prettier release formats a scaffolded project, everywhere.** Frontends
  now pin `prettier` exactly (`3.5.3`, was the range `^3.5.0`), and the
  scaffolded `.pre-commit-config.yaml` runs that same release as a local hook
  instead of `pre-commit/mirrors-prettier` (archived at `v3.1.0`). The two
  disagreed about the component library forge installs, so a fresh project's
  hook rewrote files its own `npm run format` had just written, and the range
  drifted to whatever `npm install` resolved. Existing projects: replace the
  mirrors-prettier repo in `.pre-commit-config.yaml` with a `repo: local`
  hook (`language: node`, `entry: prettier --write --ignore-unknown`,
  `additional_dependencies: ["prettier@3.5.3"]`), and pin
  `"prettier": "3.5.3"` in each frontend's `package.json`.
- **Skills and project memory now lead with shipping.** The start-here `forge`
  skill gains a "Ship it" section (hosting is the default, `forge env deploy`,
  the free static tier, queued-on-billing exit 7, no `forge login` under
  Reliant); `deploy/hosting` holds the gates table and the provides/refuses
  table; `frontend/serving`, `deploy/static-site`, `db/deploy-migrations` and
  `secrets` state what hosting accepts and gates on. The project memory template
  gets a one-line Shipping note.

- **The dev loop runs the API as ONE process — `_api`, the binary's
  `server`, under air (hot reload) — so the frontend reaches every service.**
  Dev ran each service as its own `go run ./cmd/<p> <service>` host process on
  its own port, and the frontend's dev config (`api_url`, the
  `<project>-dev-api` port key) named the first: a 3-service project's
  frontend could call one service in dev — the defect #527 fixed for hosted
  envs, and it strands the sign-in cookie the same way. `deploy/kcl/dev/main.k`
  now declares the same `_api` the hosted envs do, `_port_of` gives it the
  `-api` key, and it binds `_on_host(_api)` instead of the services and
  workers (`server` mounts every service and supervises every worker). This
  is what the docs already said — "one binary serves every service on one
  mux", "Go services (hot reload)" — and what `.air.toml` (`entrypoint =
["./tmp/<p>", "server"]`) and `task dev` already ran; `forge env up dev`
  did neither. `_on_host` now runs `server` under air (anything else still
  `go run`), so a .go edit rebuilds and restarts the API; air must be
  installed (`go install github.com/air-verse/air@latest`, which `forge
doctor` already required), and `forge env up` refuses to start without it,
  naming the workload and the `runner = "go-run"` way out, instead of failing
  in the host phase on `exec: "air": executable file not found`. It no longer
  prints "the workload's args [server] are not passed" when the air config's
  entrypoint passes exactly those args. `forge scaffold service|worker` adds
  no dev line (`_on_host(_api)` is bound with the first service);
  `forge env up dev --target api` restarts the API. **Existing projects:**
  copy `_api` and the `_on_host` binder from a fresh `forge project new`'s
  `deploy/kcl/dev/main.k`, change `_port_of`'s `-api` owner to `"api"`, and
  replace the service/worker lines with `_on_host(_api)`.
- **New projects deploy to Reliant hosting by default.** `forge project new`
  scaffolds `staging` and `prod` hosted on the forge control plane: the API
  (every service and worker, as one workload — below) and the migrate job
  bound `_hosted` (its image's registry host dropped,
  since the platform pulls only from its own registry), a
  `forge.ManagedDatabase` each workload reads through `forge.DatabaseRef`,
  `forge.HostedSecrets`, the frontend on platform static hosting with
  `API_URL` and `CORS_ORIGINS` wired by reference, and `control_plane =
forge.ControlPlane {}`. A fresh scaffold renders every env with no
  placeholder. Before, staging and prod bound everything to a cluster the
  author had to name (`forge env deploy prod --explain`: `REFUSE (declared
context not in kubeconfig)`) and the frontend to `REPLACE_ME_BUCKET`. The
  scaffolded CI is the hosted pipeline (`release.yml`, no registry login)
  instead of `deploy.yml`. `dev` is unchanged. Hosted workloads and the
  managed database need billing; a static site alone is free.
  - **The hosted API is ONE workload, `_api`: the binary's `server`.** A
    browser reaches the API at one origin — the frontend's Connect transport
    has one base URL (`/<package>.<Service>/<Method>`, so one origin serves
    every service), and sign-in answers with an HttpOnly session cookie the
    browser returns to that origin only. The platform gives each workload its
    own hostname and routes no paths between them, so hosting each service as
    its own workload (as first shipped) left a 3-service project's frontend
    able to call one service: `API_URL` named the first. Per-service URLs in
    the browser cannot fix that — the session cookie would still be stranded
    on one host — so each hosted env declares `_api` (`args = ["server"]`:
    every service on one Connect mux, every worker supervised beside it) and
    binds it instead of its services and workers; the frontend's `API_URL`
    names it. One workload is also one bill, not one per service. It is bound
    once there is something for it to run (a project born with no service
    pays for no idle workload; `forge scaffold service` binds it with the
    first). `forge scaffold service|worker` then adds no hosted line — `server`
    already runs it (dev too, below); a job,
    an operator (which `server` skips without a Kubernetes API) and a tool
    bind as before. `forge env new X --from prod --bind api=cluster` rebinds
    the API; `--bind <service>=…` is refused, naming `_api`. Splitting a
    service or worker out is its own `_hosted(wl.<name>)` line plus taking it
    out of `server` (cmd/<bin>/cmd/server.go). The binary mode
    (`--binary per-service|shared`) never reached the deploy files and does
    not now: both modes ship one binary with a subcommand per component and
    the all-in-one `server`.
  - **Hosting elsewhere stays a one-line rebind.** Each env declares
    `_on_cluster` and `_on_bucket` beside the hosted binders, unused, with
    the `forge.ClusterTarget` / `forge.OnBucket` to fill shown in a comment
    (`_cluster = None`, `_bucket = None`). A binding to either before it is
    declared fails the render, naming the workload and the fix.
  - **Kinds hosting refuses.** `forge scaffold operator` binds the operator
    `_on_cluster` in every deployed env — the one binding that can run it —
    and warns that those envs refuse to render until `_cluster` is declared
    (or the line is dropped); a hand-declared `kind = "cron"` binds the same
    way. forge's cron component (`forge scaffold worker --kind cron`) is a
    worker with its own scheduler and is hosted like any worker. Every other
    new workload binds where the env's `migrate` job runs, so an env
    scaffolded on a cluster keeps binding there.
    `forge scaffold frontend` binds a new frontend through a hosted env's
    `_hosted_frontend`, and still to a bucket in an env without one.
  - **Existing projects are not rewritten** (env files are scaffolded once).
    To adopt hosting, add `control_plane`, `secret_provider =
forge.HostedSecrets {}` and a hosted `forge.ManagedDatabase` to the env's
    Bundle, give `_hosted` the bare image and `DATABASE_URL =
forge.DatabaseRef {...}`, and rebind each line `_hosted(...)` — or try it
    beside prod with `forge env new cloud --from prod --bind <name>=hosted`
    first. The `deploy` skill has the exact edits. A project scaffolded
    between the hosting default and the one-workload API binds each service
    `_hosted(wl.<name>)` and its frontend calls only the first: replace those
    service and worker lines with `_api` (copy the declaration and the
    `_api_config` / `_hosted_frontend` lines from a fresh `forge project new`'s
    `deploy/kcl/prod/main.k`; the `deploy/hosting` skill shows them).
- **Next.js frontends are scaffolded as static exports, and the generated CRUD
  pages are static routes.** Before, the default was `output: standalone`, a
  Node server that hosted static hosting (`forge.OnHosted {}`) cannot run. The
  generated detail and edit pages were dynamic `src/app/<slug>/[id]/` routes,
  so switching to `output: static` failed `npm run build` on the first entity
  with `Page "/<slug>/[id]" is missing "generateStaticParams()"`. Now:
  - `forge project new --frontend` and `forge scaffold frontend` write
    `output: static` into `forge.yaml`. `npm run build` exports into `out/`,
    and the Dockerfile serves `out/` from nginx. `--output standalone` is the
    explicit opt-in for a Node server. `next dev` is unchanged. A `forge.yaml`
    entry with no `output:` still means standalone, because every frontend
    scaffolded before this change has a standalone `next.config.ts`.
  - Detail and edit are `src/app/<slug>/view/page.tsx` and
    `src/app/<slug>/edit/page.tsx`, served at `/<slug>/view?id=…` and
    `/<slug>/edit?id=…`. Each reads the id with `useSearchParams` under a
    Suspense boundary, and renders a "which row?" state when `?id=` is
    missing. List row clicks, create-then-redirect, the Edit action, edit's
    Cancel, breadcrumb and save redirect all build the new URLs through
    `src/lib/entity-routes.ts` (`entityViewHref`, `entityEditHref`,
    `useEntityIdParam`). That file is a new scaffold-once helper with its
    own vitest suite. `forge generate` backfills it into an older frontend
    the first time it writes a page that imports it.
  - The id is in the query string, not the path, because an export can only
    hold pages it enumerates at build time. `trailingSlash` stays off, so
    the export writes `out/<slug>/view.html`. Hosted static hosting and the
    scaffolded nginx image both resolve `/<slug>/view` to that file by
    trying `.html`. No CDN rewrite is involved.
  - The static `next.config.ts` sets `images: { unoptimized: true }`, since
    next/image's optimizer is a server route. The dev-only browser-log
    route (`app/%5F_forge/log`) answers POST only, so the export leaves it
    out.
  - The sign-in guard keeps the query string in `returnTo`, so a visitor
    bounced off `/<slug>/view?id=…` comes back to the same row.
  - **Existing projects are not rewritten.** Their pages are scaffold-once.
    While `src/app/<slug>/[id]/` exists, `forge generate` keeps it as that
    entity's detail/edit route and writes no view/edit pair beside it. If
    the frontend is `output: static`, generate warns that `next build` will
    refuse those routes. `forge project upgrade list` offers the new
    `migrations/v0.1.44` playbook to any project with a `[id]` route. The
    playbook covers rescaffolding untouched pages, moving edited ones, and
    switching `output:` with `forge project upgrade --force next.config.ts
Dockerfile`.
  - `forge lint --guarded-fields` reads the new `<slug>/edit/page.tsx` as
    well as the old `[id]/edit` path. The stale-route report recognizes both
    page shapes.
- **The render refuses a Next.js server build bound to a static runtime.**
  `forge.OnHosted` for a frontend, `forge.OnBucket` and `forge.OnFirebase`
  serve files and run nothing. A frontend whose forge.yaml `output` is
  `standalone` or `server` used to render, deploy and build green, then fail
  at publish on an `out/` nothing wrote. The roofers scaffold bound one this
  way. `forge env render` / `deploy` / `up` and `forge build` now refuse it
  at render. The refusal names the frontend, the env and both fixes: set
  `output: static` and migrate (`forge lint --static-export` lists what), or
  bind it elsewhere, since a Next.js server ships as a workload with a
  `forge.DockerBuild`. forge.yaml stays the one declaration of the build
  shape. forge binds it into every render it drives as the reserved
  `-D frontend_outputs` option, and the KCL never restates it. An env with no
  forge.yaml frontend of that name, or a plain `kcl run`, is not judged.
  **Adoption:** a project whose forge.yaml frontend has no `output:` reads as
  `standalone` (what its scaffold-once next.config says). If such a frontend
  is bound to a static runtime, set `output: static` and follow
  `forge skill load migrations/v0.1.44`.
- **Concurrent `forge generate` / `forge scaffold` runs in one project now
  queue instead of failing.** Every run takes the project's lock
  (`.forge/forge.lock`). A second run prints one line,
  `⏳ forge: waiting for pid N (<command>) …`, and starts when the first
  finishes. Previously the lock was an O_EXCL marker file: every concurrent
  run failed at once with "another forge process is running … remove it with:
  rm .forge/forge.lock". Agents that followed that advice ran two pipelines
  in one tree, and their revert-on-failure rollbacks restored each other's
  writes. The lock is now an OS file lock (flock; LockFileEx on Windows) that
  dies with its process, so a killed run cannot leave a stale lock and there
  is no 10-minute reclaim window. `forge scaffold` and all its nouns hold it
  for the whole command, not only for the generate pass at the end, so another
  run never sees a half-scaffolded tree: protos with the CRUD quintet injected
  and a migration written, but no ORM or handlers. Build's auto-generate,
  `generate --watch`, `--check`, `project rescaffold` and `project new` take
  the same lock. The file stays on disk between runs and is already
  gitignored (`.forge/*`); do not delete it.
- **`orm.Context` gains `RunTx`, `RunTxReadOnly` and `RunTxWithOptions`.**
  They are on the interface so `s.deps.DB.RunTx(…)` compiles against the
  injected `DB orm.Context`. A hand-written `orm.Context` implementation, such
  as a test fake, must add the three methods. `orm.Client.Bun()` now returns a
  thin wrapper around the `*bun.DB`, so `ExecContext`/`QueryContext`/
  `QueryRowContext` can join a ctx transaction. Use `BunDB()` when you need the
  concrete type. `RunTransaction` keeps its semantics: database-default
  isolation, one attempt, handle-passing. It now joins a transaction already
  carried in ctx, and `Tx.Commit` runs after-commit callbacks registered
  through `tx.RunTx`.
- **Scaffolded CRUD lifecycle tests carry no fixtures; their rows come from
  regenerated factories.** `handlers_crud_test.go` (scaffold-once) used to
  embed a literal `INSERT` seed block and literal create-request values,
  frozen against the birth schema. Editing the birth migration afterwards —
  the db skill's own advice: a `GENERATED` column, a one-way status `CHECK` —
  broke it (`cannot insert a non-DEFAULT value into column …`,
  `violates check constraint …`). It now calls
  `<svc>.NewCreate<Entity>Request(t, db, 0|1)`,
  rendered into the forge-owned `factories_gen_test.go` from the applied schema
  on every `forge generate`: it seeds the FK parents and returns a request the
  current constraints accept (enums the column DEFAULT supplies, nullable
  timestamps and GENERATED columns are left unset). A factory forge cannot
  derive a valid request or row for is still emitted, with a body that fails
  the calling test naming postgres's verdict, and `forge generate` prints it
  as a warning — it no longer fails the generate.
- **`New<Entity>` factories insert minimal, lifecycle-consistent rows.** Every
  NOT NULL column without a DEFAULT and every FK parent is filled; every other
  column is left to its DEFAULT or NULL; GENERATED columns are skipped; CHECKs
  are satisfied, including length/range/vocabulary checks, a DEFAULT the
  column's own CHECK rejects, and one-way status implications (the
  union/guard branch closest to the DEFAULTs). A jobs factory that used to
  insert a LEAD job with a crew, a schedule, `completed_at` and `lost_reason`
  now inserts a bare LEAD. Each factory is executed against the shadow schema
  at generate time; if the minimal row is rejected the full row is tried.
- **`forge lint --fixture-drift` executes literal fixtures instead of
  pattern-matching them.** Every fixture statement in a scaffolded
  `handlers_crud_test.go` runs against the shadow schema in a rolled-back
  transaction (grouped per test function, one savepoint per statement), and
  postgres's own error is reported per statement — GENERATED columns, UNIQUE
  collisions, dangling foreign keys and the CHECK violations the old matchers
  missed. A project with no literal fixtures opens no database; an unreachable
  shadow is reported as `forge-fixture-unverified`, never as clean. The rule id
  is now `forge-fixture-rejected` (was `forge-fixture-generated-column` /
  `forge-fixture-duplicate-unique`). `--crud-fixtures` (the dangling-FK
  matcher, rule `forge-crud-fixtures`) is folded in and kept as a hidden,
  deprecated alias.
  **Existing projects:** run `forge generate` (factories gain the
  `New<CreateRequest>` functions), then `forge lint --fixture-drift`. Your
  `handlers_crud_test.go` is yours and is not rewritten; to adopt the new shape,
  delete its seed block and replace each literal `&pb.Create<Entity>Request{…}`
  with `<svc>.NewCreate<Entity>Request(t, db, 0)` / `(t, db, 1)`. Tests that
  relied on `New<Entity>` populating optional columns now get DEFAULT/NULL
  there — set them with an override.
- **`forge doctor`'s `forge: kcl-plugin` check is now a real probe.** It
  evaluates a one-line KCL program through `kcl_plugin.forge` instead of
  reading a build flag, so it fails for what can actually break now: KCL's
  native library failing to extract or load (antivirus, read-only temp dir,
  bad `KCL_LIB_HOME`). Same name and pass/fail/skip meaning as before.
- **A KCL runtime that cannot load is an error, not a crash.** kcl-lang.io/lib
  panics when it cannot extract libkcl; forge used to crash with a stack trace
  (`forge doctor` exited 2). It now reports `load the KCL runtime: …` from
  every render.
- **Scaffolded `.air.toml` sets no env inline.** `ENVIRONMENT=development` is
  set by `forge env up` on the air process (and by `task dev`), so the config
  uses `entrypoint` and works under air's PowerShell on Windows.
- **`task db:restore` shows pg_restore's warnings.** The `grep -v` filter that
  hid them is gone, because `grep` does not exist on Windows.
- **An unwritten `forge:computed` field fails `forge lint`, like an unwritten
  `forge:read-only` one.** It used to only warn while read-only failed —
  backwards, since computed is the stronger promise ("my app derives this").
  `computed-fields lint` now gates; `--computed-fields --json` reports
  `ok: false`.
- **Pending-stub mode for both unwritten-column rules.** Right after
  `forge scaffold`, the rpc that will write a read-only/computed column is
  still forge's own `// forge:gen unwired-stub` placeholder, and failing the
  gate on forge's fresh output taught agents to ignore the rule. While the
  declaring service's handler package still holds those stubs, the finding is
  a warning naming them — `pending: implement ChangeJobStatus, ScheduleJob` —
  and once none remain it is an error again. Deterministic: the service comes
  from the entity's proto directory and the handler package from the same
  resolver `forge generate` uses; forge does not guess which rpc writes which
  column.
- **A failing `forge lint` names the failed linters on its last line**
  (`forge lint: 2 gating linter(s) failed: computed-fields lint, read-only-fields lint`),
  instead of "one or more linters reported errors".
  The verdict is the last line in every mode.
- **`frontend lint` no longer "passes" on a project with no frontend.** With no
  declared frontend and no `frontends/` directory it is a silent no-op, as the
  frontend typecheck lane already was, instead of counting as a gating linter
  that ran.
- **Bridging a project to a local forge checkout is opt-in: `forge project new
--link-forge`.** It used to happen on its own for every dev build of forge —
  including a host binary that embeds forge through a workspace (`reliant
forge project new`), which bridged every project it created to whatever
  checkout that host compiled from. On a shared machine that is the main
  checkout everyone pulls into, so the library under those projects moved with
  each merge while the binary generating their code did not. Now nothing is
  written unless asked for; a service scaffold from an unreleased build is
  refused with the flag named, and `--link-forge` on a binary that cannot
  locate its checkout is refused before anything is written.
  `FORGE_LINK_FORGE=1` is the same opt-in for harnesses (forge's e2e corpus
  sets it). The web-runtime twin (`.forge-link/` + root `package.json`) now
  follows the project's go.work bridge and links that same checkout, instead
  of being laid down by any dev build for its own checkout. **Adopting:**
  existing bridged projects are untouched; a contributor scaffolding with a
  dev forge adds `--link-forge`.
- **The scaffolded `handlers_crud.go` says each thing once.** Every delegating
  method used to carry the same eight-to-ten-line comment (what pkg/crud does,
  where the wiring lives, and the full AUTHENTICATED / PUBLIC / SCOPED
  explanation). Now each method has a summary line and one `Auth:` line that
  still names `middleware.GetUser` (an author editing `DeleteOrder` reads
  `DeleteOrder`'s comment, not the header). The file header explains each tag
  once, and only the tags the file contains. Update methods keep a line on mask
  handling, which now mentions that `op.ReadOnly` columns are refused and kept.
  The file is yours, so existing projects keep their comments; methods appended
  later get the short form.

- **`forge project new` with frontends and no services leads with the
  frontend.** The next-steps block told a frontend-only project to
  `forge scaffold service item`, which is how a static site ends up with a CRUD
  backend nobody asked for. It now points at the frontend and
  `deploy/static-site`, and keeps `scaffold service` as the line for a project
  that does need an API. It does not print a bare `forge env up dev`, because a
  frontend-only scaffold's dev env still fails that way until #401 lands.
- **The README stopped advertising `forge.External`.** It was removed with the
  one workload model (#284), but the README still offered it for Fly.io, Cloud
  Run, ECS, Vercel and Railway, and described deploy as `forge.Service` plus a
  `host` block. Both now describe the per-workload runtimes, and a
  platform-CLI runtime is tracked in #400.

- **`forge env status` is the ONE read view of an environment.** Reading an env
  used to take six verbs — `env status`, `env verify`, `env wait`,
  `env rollout`, `env topology`, `env history` — and they were views of a
  single question, split by which half of the answer each happened to own. A
  reader had to know, before they could ask, that the bound release lived in
  `verify`, the rollout phase in `rollout`, the runtime ports in `status`, and
  the promotion that caused all of it in `history`. Two were literal
  duplicates: `env rollout` WAS `env wait --timeout 0`.

  They are modes of one command now:

  ```bash
  forge env status                  # every environment, and how far behind each is
  forge env status prod             # prod right now: runtime AND release
  forge env status prod --wait      # block until the rollout settles
  forge env status prod --history   # prod's promotion ledger, newest first
  ```

  One env's report carries the bound release, verify (running digests vs the
  binding, in all five states, through the control plane's observer for a
  hosted env), the rollout phase per workload, runtime health, gates, and
  ledger freshness. The two halves are deliberately asymmetric about failure:
  runtime health REPORTS (a down stack is a state this command must be able to
  print), while the release half makes a claim and so owns the exit code.

  **Every exit code is unchanged**, because every mode reaches the same code
  the old verb called: 0/1/2 for the read, plus 5 (timed out, still
  progressing) and 6 (superseded) under `--wait`. `--timeout` serves two modes
  with different budgets — 60s for a cluster read, 15m for a wait — so its
  declared default is an unset sentinel resolved per mode; `--wait --timeout 0`
  still means one read, never blocking.

  `--json` emits one document carrying the standard envelope. Its release
  fields stay FLAT (`bound`, `images`, `release`) because `forge gate record
--from` recognises the document by them.

- **Scaffolded CI: the build-once release pipeline owns hosted envs, and the
  broken pieces are gone.**
  - `deploy.yml` no longer rebuilds per env for a hosted env. If it did,
    staging and prod would run different digests, and `release.yml` builds
    once instead. A mixed env, one with both hosted and cluster parts, also
    moves wholly to `release.yml`. Its ledger is the control plane, so once
    it has been promoted, `forge env deploy` pins both halves to the
    release. A `deploy.yml` rebuild of its cluster half would then deploy
    the old digests and still report success. A mixed stage writes the
    kubeconfig, because `forge env deploy` applies that half from CI itself.
    When every env is hosted, `deploy.yml` is not emitted at all.
  - `build-images.yml`'s opt-in `cut-release` job is deleted. It cut and
    promoted by raw curl, read `DEPLOY_TOKEN` instead of
    `FORGE_CONTROL_PLANE_TOKEN`, and was broken against the server because
    it sent no artifact kind or mode.
  - `reconcile.yml` runs `forge env status <env> --json`. It used to call
    `forge reconcile`, which was never a verb, and its matrix expressions
    were missing their `$`.
  - Every rendered workflow is now checked by `actionlint`, when it is on
    PATH.
- **BREAKING (one require line): `github.com/reliant-labs/forge/pkg` is no
  longer a module.** forge is now a single module,
  `github.com/reliant-labs/forge`, carrying both the CLI and the `pkg/*`
  runtime libraries. **Import paths did not change** — a module at
  `github.com/reliant-labs/forge` with a `pkg/testkit` directory serves
  `github.com/reliant-labs/forge/pkg/testkit`, byte-identical to what the
  submodule served. Consumers change one require line and no source:

  ```sh
  go get github.com/reliant-labs/forge@vX.Y.Z
  go mod edit -droprequire=github.com/reliant-labs/forge/pkg
  go mod tidy
  ```

  Dropping the retired requirement is not optional, and it does not degrade
  gracefully: both modules can serve `forge/pkg/*` import paths, so a graph
  holding both answers every such import with `ambiguous import: found package
... in multiple modules`. `forge generate` now detects this before codegen
  and distinguishes a requirement you own from one a dependency drags in.
  A dependency's must be fixed in that dependency — a `replace` only hides it.

  The two modules were always released in lockstep, at the same commit, with
  the same version. Keeping that true took three hand-maintained syncs, and
  two failed in production: the root module's `require forge/pkg` went stale
  and made `go install .../cmd/forge@main` uninstallable, and a hand-listed
  registry of "forge/pkg symbols the generator emits" went stale when
  `testkit.StubNotConfigured` was added, so `forge generate` rewrote a project
  tree and then failed its own validate. One module makes both
  unrepresentable.

- **A dev build no longer pins a version it is not.** The scaffold's forge
  requirement comes from the binary's own build info: a release tag, or the
  pseudo-version `go install ...@main` records. A local or dirty build — whose
  bytes no module proxy can serve — now pins **nothing** and requires a
  `go.work` source bridge, which `forge generate` names in its refusal. It
  used to fall back to a hand-maintained "last published tag" constant,
  telling projects to require a release that could not satisfy the code being
  generated.

- **`forge generate`'s compatibility gate is a version comparison.** The
  project's forge must be `>=` the generating binary's. This replaces a probe
  that compiled a throwaway program against a hand-listed symbol set; the
  inequality covers every symbol ever added, cannot rot, and costs one
  `go list` instead of a `go build`. A project resolving a NEWER forge still
  passes — that is the ordinary upgrade order.

- **`task release:forge` is one tag, one commit.** The two-tag atomic push, the
  `go.sum` bare-clone resolution dance, and the `defaultPublishedForgePkgVersion`
  bump all existed only because the root module required an unpushed submodule
  version. `scripts/release-pkg.sh` and `task release:pkg` are removed.

- match v0.1.46 and point at the Forge user guide ([#937](https://github.com/reliant-labs/forge/pull/937))
- **config:** sensitive does not imply required at runtime — say so, and pin it ([#947](https://github.com/reliant-labs/forge/pull/947))
- lease failover partitions the leader; verify-generated checkout check names changed paths ([#949](https://github.com/reliant-labs/forge/pull/949))
- **generate:** the config loader runs before every step that type-checks Go ([#954](https://github.com/reliant-labs/forge/pull/954))
- **changelog:** keep the forge:no-entity COMMENT ON TABLE code span on one line ([#956](https://github.com/reliant-labs/forge/pull/956))
- **ci:** name what verify-generated changed; isolateGit disables detached git auto-maintenance (proven on git 2.55) ([#940](https://github.com/reliant-labs/forge/pull/940))
- **cli:** fix stale tag number for DeployRelease.commits in hosted_ledger.go ([#902](https://github.com/reliant-labs/forge/pull/902))
- **cli:** expect the merge-driver notice's attributes path as git reports it ([#983](https://github.com/reliant-labs/forge/pull/983))
- **merge-driver:** a real rebase keeps gen/forge_descriptor.json stamped for the merged protos ([#932](https://github.com/reliant-labs/forge/pull/932))
- **deps:** bump the go-minor-patch group across 1 directory with 23 updates ([#997](https://github.com/reliant-labs/forge/pull/997))
- **lint:** the frontend format-pending test skips on Windows, like its siblings ([#1006](https://github.com/reliant-labs/forge/pull/1006))
- 8 jobs per pull request instead of 13, and caches trimmed to fit the 10 GB budget ([#1008](https://github.com/reliant-labs/forge/pull/1008))
- **e2e:** TestE2ETraceDepth — one request is one deep trace, and its logs carry the trace_id (tracing F9) ([#1005](https://github.com/reliant-labs/forge/pull/1005))
- **web-runtime:** 0.6.0 — traceresponse join; scaffolds move to ^0.6.0
- **e2e-scaffold:** cache the embedded-postgres archive ([#1020](https://github.com/reliant-labs/forge/pull/1020))
- **orm:** bind every statement's values, not just the by-key ones (P5b L1a) ([#1027](https://github.com/reliant-labs/forge/pull/1027))
- trim the Go build cache against the moment it was restored, not the event payload's mtime ([#1030](https://github.com/reliant-labs/forge/pull/1030))
- **slots:** checks build with -trimpath; heavy slots default to CPUs/2 ([#1014](https://github.com/reliant-labs/forge/pull/1014))
- **cli:** the dev API's default probe targets its own PORT (#1023) ([#1037](https://github.com/reliant-labs/forge/pull/1037))
- **cli:** scrub the host's pin-skew override and delegation marker in TestMain ([#1047](https://github.com/reliant-labs/forge/pull/1047))
- CI gate required via a merge queue; main-red override; proto drift hook; dependabot by ecosystem ([#1057](https://github.com/reliant-labs/forge/pull/1057))
- the guards run in full mode on every pull request; the E2E Suite auto-runs (informational) on scaffold/codegen changes ([#1056](https://github.com/reliant-labs/forge/pull/1056))
- **lint:** drop golangci-lint's machine lock inside a heavy slot of our own ([#1066](https://github.com/reliant-labs/forge/pull/1066))
- worktree/fm w22 forge closed set 1792599500 ([#1082](https://github.com/reliant-labs/forge/pull/1082))
- project new skips its compile check; svcerr.Interceptor; cloud identity user verbs; peer pin .d.ts fix ([#1083](https://github.com/reliant-labs/forge/pull/1083))
- a five-job pull-request tier (from nine); test results replay from main's cache ([#1065](https://github.com/reliant-labs/forge/pull/1065))
- **cli:** helper processes reuse the suite's host-tool tripwire; stale ones are reaped, never a live one ([#1090](https://github.com/reliant-labs/forge/pull/1090))
- **cli:** every test that builds the root command restores the recorded mount route ([#1155](https://github.com/reliant-labs/forge/pull/1155))
- **cli:** the hosted CLI fixtures evaluate each distinct KCL render once, not fifteen times ([#1159](https://github.com/reliant-labs/forge/pull/1159))
- **skills:** connect-errors migration example cites providers.go, a file forge scaffolds ([#1177](https://github.com/reliant-labs/forge/pull/1177))
- **skills:** observability/query — the forge obs feedback loop (F6) ([#1185](https://github.com/reliant-labs/forge/pull/1185))
- .forge/state and .forge/.forge-tmp-\* are rebuildable (mirrors reliant's worktreereclaim policy) ([#1196](https://github.com/reliant-labs/forge/pull/1196))
- **e2e:** the equivalent-service-naming lint proof reads the engine's ✓ golangci-lint line ([#1201](https://github.com/reliant-labs/forge/pull/1201))
- merge driver: fall back to a forge-free merge when the named forge binary is gone ([#1203](https://github.com/reliant-labs/forge/pull/1203))
- **narrow-deps:** run the project's golangci-lint over what narrow-deps writes ([#1212](https://github.com/reliant-labs/forge/pull/1212))
- **cli:** SF13's issuer tests stop tripping removalguard (tenant fixture path, 'authorizer' in comments) ([#1220](https://github.com/reliant-labs/forge/pull/1220))
- **skills:** front-load static sites, SPAs and landing pages in forge's LLM-facing copy ([#1229](https://github.com/reliant-labs/forge/pull/1229))
- **cli:** cut internal/cli full-mode time — memoize KCL in rescaffold/hosted-static fixtures, one ledger write per scaffold, no fsync in staging ([#1236](https://github.com/reliant-labs/forge/pull/1236))
- **ci:** keep premerge tests short; require full release proof ([#1235](https://github.com/reliant-labs/forge/pull/1235))
- **eso:** the GeneratorState CRD stays because the controller registers its reconciler unconditionally (SC7 D6) ([#1252](https://github.com/reliant-labs/forge/pull/1252))
- **flux:** move the Flux names to a public forge/pkg/flux ([#1295](https://github.com/reliant-labs/forge/pull/1295))
- **components:** tooltip writes its description to the DOM only when its target moves ([#1324](https://github.com/reliant-labs/forge/pull/1324))
- **generate:** a cached no-op skip does not repeat a full run's notes; pin that disowns and frontend manifests invalidate the cache ([#1329](https://github.com/reliant-labs/forge/pull/1329))
- **frontend:** tsc must type-check the tests; pin it for the web scaffolds and say how an adopted app with Vite's split opts in ([#1334](https://github.com/reliant-labs/forge/pull/1334))
- **cli:** gate internal/cli's -short tests that ran over ~2s under heavy-slot contention ([#1337](https://github.com/reliant-labs/forge/pull/1337))
- **storage:** prettier-format storage-lifecycle runbook (#1356) ([#1358](https://github.com/reliant-labs/forge/pull/1358))
- **frontend/adopt:** an adopted app's tsconfig.test.json holds only the tests and references the app project, so tsc -b checks each file once ([#1360](https://github.com/reliant-labs/forge/pull/1360))
- **design:** per-workload placement — one env holds any mix of hosted and self-applied parts ([#1364](https://github.com/reliant-labs/forge/pull/1364))
- **dev:** agent sandbox first-run audit ([#1363](https://github.com/reliant-labs/forge/pull/1363))
- **readme:** Forge works in any agent harness — it's just a CLI; install and deploy up front ([#1378](https://github.com/reliant-labs/forge/pull/1378))
- **deps:** bump the go-patch group across 1 directory with 4 updates ([#1254](https://github.com/reliant-labs/forge/pull/1254))
- **merge:** agents label merge:queue; the merge steward feeds GitHub's merge queue ([#1388](https://github.com/reliant-labs/forge/pull/1388))
- **deps:** bump kcl-lang.io/kpm from 0.13.1 to 0.13.2 ([#1407](https://github.com/reliant-labs/forge/pull/1407))
- **deps:** bump the go-patch group across 1 directory with 2 updates ([#1404](https://github.com/reliant-labs/forge/pull/1404))
- five-minute pre-merge tier — keep the PR tier's caches warm, e2e label-only on PRs, `task ci` for the steward, four flakes fixed ([#1389](https://github.com/reliant-labs/forge/pull/1389))
- **deps:** bump the go-minor group across 1 directory with 5 updates ([#1409](https://github.com/reliant-labs/forge/pull/1409))
- bound lint, apply, upgrade and cache eviction functions ([#1422](https://github.com/reliant-labs/forge/pull/1422))
- **cli:** bound deployment helpers and retain lint-safe assertions ([#1424](https://github.com/reliant-labs/forge/pull/1424))
- **merge:** respect owned overview while certifying generated outputs ([#1425](https://github.com/reliant-labs/forge/pull/1425))
- **debug:** guide scoped observability and guarded database investigations ([#1427](https://github.com/reliant-labs/forge/pull/1427))
- describe the event-driven PR pipeline (pr-review, native merge queue, release) ([#1432](https://github.com/reliant-labs/forge/pull/1432))
- **release:** delete the machine-wide release lock ([#1435](https://github.com/reliant-labs/forge/pull/1435))
- **storage:** forge stops managing its tool cache and the Go module cache; the Go build-cache trim stays, minus its /proc scans ([#1439](https://github.com/reliant-labs/forge/pull/1439))
- **report-bug:** make the JSON example's actual text say what is wrong ([#1443](https://github.com/reliant-labs/forge/pull/1443))
- **release:** the next forge release is v1.0.0 ([#1446](https://github.com/reliant-labs/forge/pull/1446))
- **deploy,install:** env deploy --help names hosted static hosting, buckets and Firebase instead of only Firebase; install examples pin v1.0.0 ([#1456](https://github.com/reliant-labs/forge/pull/1456))
- **lint:** split service-catalog codegen, generate's failed-step cleanup and kcl eval's flag plumbing so golangci-lint passes on main ([#1460](https://github.com/reliant-labs/forge/pull/1460))
- **release:** every main commit gets a CI verdict, and release-forge.sh --commit tags a green commit while main keeps merging ([#1464](https://github.com/reliant-labs/forge/pull/1464))

### Removed

- **New service projects no longer get `deploy/observability/prometheus-rules.yaml`
  or `docs/slo.md`.** Nothing in forge loaded the rules (alerts are
  `forge.AlertRule` / `forge.AlertDefault` in KCL, evaluated as ClickHouse
  SQL) and nothing measured the SLO doc's targets. An existing project can
  delete both files.

- **Graph-mode projects no longer scaffold `cmd/<bin>/cmd/server.go`**, and
  `cmd/<bin>/main.go` / `root.go` take no command-group constructors
  (`Execute()`, `newRootCmd(deps)`). The per-service, per-worker and
  per-operator subcommands and `Serve` / `ServeSpec` / `MountFunc` /
  `MountNone` stay only in projects on the legacy `Infra` / `NewComponents`
  composition, which generate exactly as before.

- **The `enforce-component-observe` lint and `config.enforce_component_observe`.**
  It failed a package that had made no observability decision. Being
  instrumented is now the default decision, so there is nothing left for it
  to enforce. Delete the key if your forge.yaml sets it.

- **The pending alert definitions in `dashboard-spec_gen.json`** (#644): the
  `alerts` array (`status: pending`) and `obsdash.Alert`. The three definitions
  became the `error-rate`, `p95-latency` and `service-silent` defaults.

- **The dead in-cluster Flux pointer path.** #461 made `reconcilesThroughFlux()`
  unconditionally false and asked for the follow-up that deletes the rest. Gone:
  forge's own Flux install in `forge cluster up`, the OCIRepository/Kustomization
  pointer `forge env deploy` wrote, its convergence wait, the Flux-secret sync,
  the Flux plan-live reader, `forge env status`'s in-cluster convergence, and
  the `internal/flux` pointer/observe code (net about 4,000 lines removed). What
  stays is `forge.flux_chart()` and the declared bootstrap-chart install. The
  direct-apply notice no longer claims the env "will be reconciled from its
  bundle".

- **Project-mutating commands refuse to run under a forge other than the
  project's `forge_version` pin.** `forge generate`, `forge scaffold` (and every
  noun under it), `forge package new`, `forge component install`,
  `forge env new`, `forge project rescaffold|delete|migrate`, and the
  auto-generate that `forge build` / `forge env up` run when generated code is
  stale, now stop with a runbook: running vs pinned version, a `go run
github.com/reliant-labs/forge/cmd/forge@<pin> <same args>` that needs no
  install, and the `GOPRIVATE=... go install ...@<pin>` form. Previously only
  `build` / `env build` / `env deploy` refused; an agent running `forge generate`
  with a stale forge on PATH silently rewrote unrelated generated files (otel,
  frontend, descriptor). Read-only runs are never blocked (`--dry-run`,
  `--check`, `lint`, `audit`, `shapes`, `skill`, `env status`, `--help`).
  Escape hatch: `--allow-version-skew` or `FORGE_ALLOW_VERSION_SKEW=1`; builds
  without a version identity (`(devel)` with no commit), forge's own repo, and a
  project bridged by go.work to the checkout the binary was built from are
  exempt. Under `reliant forge` the comparison uses the embedded forge's
  module version, not reliant's.
- **`forge.ControlPlaneSecret`: a Secret the env's declared control plane
  supplies and renews.** `Bundle.control_plane_secrets` declares one (`name`,
  `cluster`, `namespace`, `kind = "telemetry_token"`). It is recorded in the
  env shape (`shape.control_plane_secrets`: name, namespace, cluster,
  connected cluster, kind, keys; never a value), **never blocks a first deploy**
  (the preflight neither requires it nor reads its absence as a missing
  dependency, and it counts as supply for the undeclared-mount gate), and is
  **refused at render without a connected-cluster binding** or without
  `control_plane`. There is no k3d exemption: delivery is the control plane
  dialing the cluster. A cluster workload in the same cluster and namespace
  gets an optional whole-directory Secret volume `forge-otlp-auth` at
  `/var/run/secrets/forge/otlp` and `OTEL_EXPORTER_OTLP_HEADERS_FILE`, so a
  renewal needs no restart. `ObservabilityDestination.token_from_control_plane
= True` derives the node agent's Secret (`forge-otlp-token`, key `token`) on
  every cluster running the agent. `v1alpha1.SecretVolumeSource` gained
  `optional`. `output.control_plane_secrets` is a new render-contract key
  (every `render_contract` golden gains `"control_plane_secrets": []`). See
  `deploy/control-plane-secret` and `migrations/v0.1.45` section 7.

- **`forge env deploy <env> --offline-ledger --to <release|previous>`: roll back
  with the control plane unreachable.** The realistic outage is a bad release
  that takes the control plane down, where redeploying the current release
  does not help. The offline copy of a hosted env's ledger now keeps its last N
  promotions (default 5, `FORGE_OFFLINE_LEDGER_WINDOW`, max 50) with each
  release's recorded digests, refreshed on every successful ledger read or
  write. `--to previous` (or a cached release version or promotion id) deploys
  one of them by digest behind the usual confirmation gate; a release not in the
  copy is refused with the list of what is. The rollback is queued and replayed
  on the next ledger contact with the existing moved-env refusal; several
  offline deploys in one outage chain and replay in order. `forge env status`
  lists the releases the copy can deploy (`offline_cache` in `--json`), so the
  break-glass options are visible before the outage; each operator machine needs
  one successful `forge env status` to warm its copy.
- **`forge env deploy <env> --offline-ledger`: a break-glass for a hosted ledger
  whose control plane is down.** With the control plane unreachable, a
  `forge.ControlPlane` env could not resolve its current release, and
  `FORGE_LEDGER=machine` hit the unimported-ledger refusal without the live
  release; the only fallback was an unrehearsed fresh cut that rebuilds every
  image. forge now keeps a read-through copy of each hosted env's current
  promotion and release (per project and env, under `$FORGE_LEDGER_HOME`),
  refreshed by every successful ledger read or write. `--offline-ledger`
  deploys that release by its recorded digests with no build and no contact
  with the control plane, prints the copy's age and what it will replay, and
  queues the promotion (with the apply's verdict). The next successful ledger
  read replays the queue idempotently, as a compare-and-set against the
  promotion the copy named: if the env moved meanwhile the record is refused
  and stays queued rather than overwriting it. It redeploys the cached release
  only, refuses envs whose hosted tiers or hub-converged clusters the control
  plane applies, and is the only bypass of the unimported-ledger refusal.

- **BREAKING: forge no longer runs or scaffolds sqlc.** The data-access path is
  the ORM projected from the applied migrations: the generated `<Entity>Store`,
  plus the owned `internal/db/<entity>_repo_ext.go` seam for anything it cannot
  express (bun, CTEs, `FOR UPDATE SKIP LOCKED`, raw SQL), tested against a real
  migrated database. The `sqlc generate` step is gone from `forge generate`, so
  a root `sqlc.yaml` is no longer run implicitly: keep it running while
  you port off it by declaring it as a `generate.hooks` entry (see Added). A root
  `sqlc.yaml` with no hook running it gets a forge.yaml load warning that
  spells out the hook. `forge project new` no longer writes `db/sqlc.yaml` or
  `db/queries/`. That stub was dead on arrival anyway: generate only looked for
  a ROOT `sqlc.yaml`, its paths were root-relative inside a file sqlc resolves
  relative to `db/`, and it targeted the `internal/db` package the ORM generates
  into. `db/README.md` now documents migrations, seeds and the query seam. The
  `db`, `contracts`, `testing/integration` and `migration-service` skills say to
  port sqlc queries onto the store, not to keep writing them.
- **The host-application credential DEPOSIT is gone (`pkg/cloudcred.Save`,
  `Delete`, `HostClientID`, `Location`, `Credential`).** A host used to copy its
  own session token into `credentials.json` under client `host-app`, and forge
  presented it to the control plane's deploy API. That token was a permanent,
  multi-purpose session credential (Reliant's daemon or CLI login) which mostly
  did NOT hold deploy authority, so deploys 403'd and users ran `forge login`
  anyway — and where it did work, the deploy API, the registry login and every
  subprocess saw a credential that could also connect as the user's daemon.
  forge no longer reads `host-app` entries at all; `cloudcred.RemoveLegacyHostDeposits`
  lets a host purge what it wrote. Replaced by the credential helper below.
- **forge no longer requires cgo.** `kcl_plugin.forge` is bridged through a
  purego callback, so `go install` works with any `CGO_ENABLED` setting,
  including Windows without a C toolchain. `env diff`'s `unsupported` status is
  gone, as are the `CGO_ENABLED=1` prefixes and "CGO is required" notes in the
  Taskfile, Makefile, scaffolded CI install step, version-skew install hints
  and skills.

- **BREAKING: `forge env verify|wait|rollout|topology|history` are deleted**,
  with no alias and no hidden name — they are modes of `forge env status` (see
  Changed, above). `forge release where` and `forge release verify` are
  untouched: both answer a question about a RELEASE rather than an
  environment. A removalguard entry pins all five spellings on every surface.

- **BREAKING: `forge env promote` is gone — `forge env deploy <env> [vX | --from
<src-env>]` does the whole job.** No alias and no hidden name; the old
  spelling dies on "unknown command".

  ```bash
  forge env deploy prod v1.4.0          # was: forge env promote v1.4.0 --to prod && forge env deploy prod
  forge env deploy prod --from staging  # exactly what staging runs
  forge env deploy prod                 # unchanged: re-apply prod's current binding
  ```

  **The verb now means record + apply + wait, and the wait is not a flag.**
  Recording a binding ships nothing, so a pipeline step that only promoted
  reported success before any byte had moved and the release's real failure
  surfaced minutes later with nothing connecting the two. Every pipeline
  therefore spelled it `promote --deploy --wait`, and the spellings that
  omitted either half were bugs waiting for an incident. So the health gate is
  ON by default; `--no-wait` opts out and names
  `forge env status <env> --wait` as the way to gate later.

  **Who applies it is read off the environment's ledger, not a flag** — the
  same declarative fact as where the promotion is recorded, so the two cannot
  disagree. An env whose KCL declares `forge.ControlPlane` is converged by
  that control plane and forge waits on the rollout it computes, pinned to the
  promotion just written. Every other env is self-managed: the same command
  renders the new binding and applies it from this machine, and that apply's
  per-resource rollout wait IS the health gate.

  `promote --wait` and `promote --deploy` are removed with the verb rather than
  renamed: both are now what the command does.

  Everything else is unchanged and moved with the code — the compare-and-set
  (`--expect-current` / `--expect-unbound` / `--supersede`), `--gate`,
  `--from` / `--from-promotion`, `--plan`, the run flags, every exit code and
  the JSON envelope. A deploy that names no version keeps today's spec-change
  behaviour, and a release-only flag passed without a version is now refused
  rather than silently ignored.

- **BREAKING: an environment no longer has an image registry — a WORKLOAD has
  one, as part of its image.** `forge.ClusterTarget.registry`,
  `forge.ControlPlane.registry` and `forge.DockerBuild.registry` are all gone.
  The author writes the full reference on the workload and forge contributes
  only what it alone knows:

  ```kcl
  # deploy/kcl/workloads.k
  api = fw.Workload {
      name = "api"
      image = "ghcr.io/acme/api"        # the registry IS the image
      build = forge.GoBuild {cmd = "./cmd/acme", output_name = "acme"}
  }
  ```

  forge appends the resolved tag and, after a push, the digest. It never
  invents, prefixes or rewrites the host. So the reference you read in the KCL
  is the reference the build pushes and the cluster pulls — they cannot
  disagree, which is the whole point: a build aimed at one registry while the
  spec named another was an `ErrImagePull` that surfaced only at rollout.

  Two workloads in one env may now name two different registries, which an
  env-wide field could not express at all.

  **Migration is automatic.** `forge generate` removes `registry = …` from every
  ClusterTarget / ControlPlane and prefixes the removed value onto a workload's
  bare `image`, judging ambiguity ONLY over the envs where that workload is
  bound to a runtime that pulls an image (cluster or hosted). A registry on an
  env where the workload runs `OnHost`, or is not bound at all, is simply
  dropped — it was never that workload's. If the same workload genuinely pulls
  from two different registries, forge REFUSES and prints the exact per-env KCL
  rather than picking one. Your binder expressions are never edited.

  **A bare image is refused at render**, naming the workload: it would render as
  `api:<tag>`, which the kubelet resolves against Docker Hub and fails to pull.
  A third-party image must name its host too (`docker.io/library/nats:2.10`).

  A hosted env is no different, and gets its own runbook: a hosted env may one
  day inherit a default from the control plane's advertised image push base, but
  that base is not pushable yet (control-plane ADR 0003 / #334), so forge does
  not invent one. Hosted FRONTENDS follow the same rule with the same field
  name (`forge.Frontend.image`), and forge appends the platform's own
  `static.v1` layout segment itself, so that segment never appears in your KCL.

  A local env states the image IT runs, because a k3d node can only pull from a
  host-local registry. That is a plain KCL string on the workload — the
  scaffolded dev env declares one `_LOCAL_IMAGE` constant and its `_on_k3d`
  binder sets it. forge ships no helper for composing an image reference and
  prescribes no pattern: a project that wants one source of truth writes its
  own constant, which is what KCL is for.

  **`forge registry login <env>` logs in to every distinct host the env's images
  name** — no host argument and no flag that takes one. The credential is the
  only input: `--username` with `--password-stdin`, or `--password-env` naming
  the variable that holds it (the `forge.ControlPlane.token_env` convention, so
  CI states a NAME in git and never the value). `forge registry ref <env>` now
  prints one `<image>@<digest>` per built image, labelled by the workload that
  declared it.

  **RELEASES MUST BE RE-CUT.** The release ledger now keys an OCI artifact by
  its declared repository, host included, so the key IS the address and
  `release.Artifact.URI` is no longer recorded for images. Ledgers cut before
  this change are keyed by bare name, which no longer resolves to an address:
  `forge release verify` reports such an entry as UNVERIFIABLE rather than
  guessing Docker Hub. Re-cut and re-promote any release you still rely on.
  Keying by bare name could not survive per-workload registries — two envs
  building the same app to two registries collapsed onto one entry, so a prod
  promotion could read a digest that only ever existed in the dev registry.

  Also removed: `BuildState.Registry` and `buildtarget.State.Registry` (Image
  now holds the full repository), `forge env new`'s `REPLACE_ME_REGISTRY` knob
  (an env has no registry to get wrong), and the `registry` field the render
  projected onto each cluster runtime.

- **BREAKING: a `forge.ShellBuild` `cmd` is plain KCL, run verbatim — the
  `${TOKEN}` substitution is gone.** Forge used to rewrite a fixed vocabulary
  into the command before running it — `${IMAGE}`, `${TAG}`, `${CODE_VERSION}`,
  `${SERVICE}`, `${TARGETARCH}`, `${REGISTRY}`, `${PROJECT_DIR}`, `${ENV}` and
  `${BUILD_CWD}`. It no
  longer substitutes anything and exports no variables of its own: the rendered
  string is handed to `sh -c` byte-for-byte, from the declared `cwd`, with the
  declared `env` merged onto the process environment. Every `$VAR` in a command
  is now the shell's, so `$PWD` and `$HOME` work.

  Write the values in KCL, where the command is composed and the value already
  lives: `forge.target_arch()` (new, and the reason `target_arch` is now a
  reserved render input), `forge.image_tag("<env>")`, `forge.env()`,
  `file.workdir()`, the image reference itself, or a literal. To keep a
  `${NAME}` spelling, declare `NAME` in that build's `env` map and the shell
  resolves it.

  `forge lint` (`shellbuild-tokens`) and `forge generate` both REFUSE a leftover
  token. That is a gate rather than a warning because one of them fails
  silently: `GOARCH=${TARGETARCH}` reaching the shell unset becomes `GOARCH=`,
  which Go reads as "unset" and builds for the host — so an amd64 cluster gets
  an arm64 binary whose only symptom is an `exec format error` crash-loop. The
  rest (`docker push /:`) fail loudly.

  Forge now resolves the build's tag BEFORE the render and binds it as the
  existing `image_tag` input, so a rendered `cmd` already names the tag the build
  records and pushes (`--release` > `--tag` > the image's own pin > the env's
  `image_tag` > `git describe`, unchanged). Two casualties of the old pass are
  also gone: `forge project audit`'s `conflict_tokens` / `conflict_count` (with no
  built-in tokens there is nothing for a declared env key to collide with) and
  `forge doctor`'s substituted-command preview, which now prints the exact string
  forge will run instead of one built from `<registry>`/`<tag>` stand-ins.

  Escaping, worth knowing before you write one: braced-dollar is KCL's own
  interpolation, so backslash-escape a shell `${HOME}` or use a raw `r"..."`
  string. A DOUBLED dollar is not an escape — KCL reads it as an undefined name
  and refuses to compile.

- **BREAKING: every rollback surface is gone — recovery is roll forward.**
  `forge env deploy --rollback`, `forge env promote --rollback`, the KCL
  `forge.External.rollback_cmd` field, and every provider's rollback path
  (`kubectl rollout undo`, compose override pinning, the static-site
  re-sync, the hosted `DeployService/Rollback` call) are removed, along with
  the deploy's skip-the-migration-on-a-rollback machinery. A rollback claims to
  undo a release it cannot undo: the release already ran its migrations and
  wrote data. Fix forward instead — cut a release and promote it. Binding an
  env to an OLDER release is still an ordinary `forge env promote`; the plan
  labels it `direction BEHIND` and warns that it undoes nothing. Existing
  ledgers keep working: a `"kind":"rollback"` entry reads as the promote of
  its release. Delete `rollback_cmd` from any `forge.External` block.

- `database.migration_safety.down_files_allowed_until` and the
  `forge project upgrade` step that stamped it. Every down migration is now a
  `no-down-migration` lint error, with no grandfathered history: forge never
  runs one, so deleting it is always safe. A forge.yaml still carrying the key
  loads with a warning naming the fix.
- `go.work` from forge's own repo. It existed to stitch `pkg` to the root
  module, and it was also what hid the stale-require bug: every in-repo build
  resolved `./pkg` locally and stayed green while `@main` was uninstallable.
- `buildinfo.PkgVersion`/`SetPkgVersion`, `PkgModuleVersion` (already dead),
  `Build.PkgPath` and the `forge/pkg` line in `forge version` — a second
  version axis with nothing left to describe.
- `docs/pkg-versioning.md`, replaced by `docs/versioning.md`.

### Fixed

- **A mock role may embed a role another file of its package declares.** The
  mock generator read only the file it generates from (`contract.go`, or a
  marked `deps.go`), so `type Repo interface { Reader; ... }` with `Reader` in
  `roles.go` produced a `MockRepo` without `Reader`'s methods, and generate's
  build validation failed with "does not implement". The embed is now resolved
  from the type-checked package, the way #1109 resolves another package's,
  with the package's own types unqualified and the sibling file's imports
  carried over.
- **`forge fix connect-errors` sees an As-style helper as a `*connect.Error` reader.**
  - It recognised `errors.As` itself, but not testify's `require.ErrorAs(t, err, &ce)` / `assert.ErrorAs`, a suite's `ErrorAs` method, or a project's own helper: each takes the target as `interface{}`. A handler package whose only reader was one of those got bare kinds, and its tests failed (reliant's `internal/handlers/approval`: four tests).
  - Any call handed a `**connect.Error` is now a reader, so that package keeps `svcerr.ToConnect(…)` and the report names the call.
- **`forge observe alerts check` and `forge observe profile` reach the ClickStack `forge env up` started.**
  - env up runs each env's compose services in their own project (`forge-<id>-<env>`). Both commands exec'd into the default project, so they reported a running ClickStack as not running.
- **`docker compose up <service>` interpolates the whole compose file with every workload's declared env.**

  - Bringing up `otel-profiles` (which depends on `clickstack`) with only its own variables recreated `clickstack` on the file's default ports. On a machine running a second stack, the bind failed.

- **`forge/pkg/alerting/amconfig`: the Alertmanager configuration renderer.**
  Moved verbatim from the control plane, which renders every org's routing
  with it, so a local stack can render with the SAME code: one route per org
  matched strictly on `reliant_org_id` with a blackhole default, per-org
  receiver names, secrets as `*_file` references only, autopilot receivers as
  continue:true observers. `TestNoRouteDeliversAcrossOrgs` runs over
  Alertmanager's real routing tree. New: `Settings.AllowHTTPWebhooks` (false
  by default) lets a local stack, whose receivers are the developer's own
  machine, use plain-http webhooks; a renderer serving several orgs never sets it.

- **`forge.OpenBao` renders (SF6).** `Bundle.openbao = forge.OpenBao {}` now
  lowers to a `forge.dev/v1alpha1 OpenBao` record that `pkg/deploy/openbao`
  expands into the secret store and what converges it. Defaults run: Raft x3 on
  PVCs with `retry_join` auto-join, TLS from a namespaced self-signed
  cert-manager CA, a static seal, audit to stdout and a file, a PDB and zone
  spread. `OpenBaoPostgres` renders a Deployment with the cloud-sql-proxy
  sidecar over Workload Identity. Two content-addressed Jobs run one embedded
  `converge.sh`: a pre-rollout **widen** (the union of the applied and new
  access document) and a post-rollout **converge** (initialise, write the
  recovery Secret before converging anything, apply the document from
  `pkg/secretaccess`, narrow what it no longer contains, revoke root).
  `consumers` become exact-grant roles; `delegated` gets the access-admin policy
  and no KV capability. A plaintext listener needs a `transitional_reason`, a
  glob `read` needs a `wildcard_read_reason`, and both are listed in the
  render's `openbao.warnings`. The release shape now records the store-backed
  secrets, generated names, pins and both components (`forge env shape`).
  Left for later: the bootstrap source and recovery escrow (hook seams are in
  the Job), the `public` endpoint, the Raft snapshot CronJob (refused if
  declared), and the OIDC writer.

- **`forge secret` writes and lists store-sourced secrets, and `forge env secrets
verify|adopt` migrate a Secret onto ESO (SF10).** A name a store-backed
  `forge.ExternalSecret` (`forge.StoreSource`) reads or generates now lives in that
  ExternalSecret's store, whatever the env's `secret_provider` is:

  - `forge secret set` / `list` reach a `HostedStore` through the control plane's
    write-only API, a `GCPSecretManagerStore` with Application Default
    Credentials, and a self-run `OpenBaoStore` by signing in as the
    `forge-secret-writer` service account with a ten-minute token minted from
    your own kube context (design N2): no credential is stored, and cluster
    access is all it needs. `--store` picks one when two stores declare a name.
  - `forge secret import` copies existing values in, create-only (check-and-set
    0; for Secret Manager, "no usable version yet"), so a re-run can never
    overwrite a value that was rotated since. `--from <ns>/<secret> --map
key=NAME` reads a cluster Secret with your kube context; a NAME with a value
    on stdin or `--from-file` imports one. `--to-bootstrap [--project]` writes a
    `BootstrapSecret`'s Secret Manager container. `--dry-run` reads and reports.
  - `forge env secrets verify <env> [<secret>]` compares a live Secret with the
    store's copy per key, and prints `match` / `no-match` and which side is
    missing: by default against `<name>-eso-shadow` (a source with `shadow =
True`), or `--against gsm:<project>` for the Secret Manager parity check.
  - `forge env secrets adopt <env> <ns>/<secret>` strips the stale
    `kubectl.kubernetes.io/last-applied-configuration` annotation (a full copy of
    the applied values) and asserts nothing owns the Secret by ownerReference.

  No command prints a secret value or any digest of one, and none takes a value
  as an argument: values come from stdin, `--from-file`, or a store or cluster
  Secret you already hold. Both are pinned by tests that sweep every command's
  output and error for a canary in raw, encoded and hashed form, on success and
  on failure paths where the remote echoes the request.

- **A config message's `buf.validate` rules are checked as it loads.** Field
  rules (a port's range, a positive duration) and message-level CEL
  (`BILLING_PROVIDER=stripe` needs `STRIPE_SECRET_KEY`) on a `proto/config`
  message now fail `config.Load*`, so a root's command refuses a bad value in
  its `RunE`, before `runRoot` binds a port or applies a migration; and
  `config.Root.Validate` reports every violation over a rendered environment.
  Each names the field's path, its variable and flag, and its value unless the
  field is sensitive. `config.Validate` runs them too. A config that declares
  no rules loads exactly as before.

- **A store-backed `forge.ExternalSecret` now renders the External Secrets Operator
  objects that sync it (SF5).** For each (cluster, namespace) holding one:
  a `reliant-secrets` ServiceAccount, a Role + RoleBinding letting ESO mint that
  service account's token and no other (`resourceNames`, matching ESO's
  `rbac.serviceAccountTokenCreate: false`), one namespaced `SecretStore` per store
  (the `vault` provider with JWT auth over a projected token for `HostedStore` and
  `OpenBaoStore`; `gcpsm` over ESO's own Workload Identity for `GCPSecretManagerStore`),
  and the `ExternalSecret`: one `remoteRef` per store name, `source.pin` as the KV-v2
  `version` (rotation is a reviewed pin bump), `source.templates` as an ESO v2
  template, `creationPolicy` Orphan or Merge with `deletionPolicy: Retain` so a store
  outage or a Flux prune never removes a synced Secret. `shadow = True` syncs to
  `<name>-eso-shadow` for the migration compare. The login role is the one
  `pkg/secretaccess` derives, pinned by a test. `StoreSource` gains `cluster` (the
  context it lands on; default the primary cluster); `HostedStore` gains `org` and
  `env_id`, the control plane's ids that address its values. Refused at render, each
  naming its escape: a HostedStore without ids, an OpenBao no other cluster can reach,
  a GSM store with no ESO Google identity, a template calling a function ESO lacks or
  that changes every sync, and one namespace configuring one store kind two ways.
  Nothing renders for a Bundle with no `source`.

- **A drained Connect stream parked in `Receive` actually ends, and handlers can
  stop their own readers: `serverkit.AbortReceive(ctx)`.** A server-side
  `Receive` reads the request body and no context wakes it; Connect closes the
  body only after the handler returns. So the drain, which ended streams by
  cancelling their contexts, never ended a bidi handler blocked in `Receive` (it
  held the shutdown to the end of the budget), and a handler that read on a
  goroutine of its own could not stop it before returning — leaving it in
  `Receive` after the handler returned, which Connect forbids and which races
  otelconnect's span bookkeeping. `Streams.Install` (every `NewHTTPServer` /
  `NewListener`) now serves each request with an abortable body; a stream the
  drain ends has its reads aborted right after its context is cancelled (the
  read fails with `svcerr.ErrServerDraining`, so the client contract is
  unchanged), and `serverkit.AbortReceive(ctx)` / `CanAbortReceive(ctx)` let a
  handler end its own reads (`ErrReceiveAborted`). HTTP/2 closes the body;
  HTTP/1.1 sets a read deadline, because its `Close` waits for a pending read.
  The response is untouched, and unary routes are unaffected. Skill:
  `services/shutdown`.

- **`svcerr.WrapOr(err, fallback)`: keep a verdict if there is one, otherwise
  say what failed.** A classified `err` (`svcerr.IsClassified`: an svcerr kind,
  a context cancellation or deadline, or a `*connect.Error`) is `Wrap(err)`;
  anything else is `Wrap(WithCause(fallback, err))` — the client reads the
  fallback's code, message, reason and class, and `err` is the logged cause.
  It is the one spelling for a collaborator's error, replacing
  `connect.NewError(connect.CodeInternal, err)` (publishes `err.Error()`,
  flattens a NotFound) and `svcerr.Internal("…")` with `err` dropped (a deadline
  becomes a server fault, the cause never logs). `pkg/crud` uses it in place of
  its private copy, with no change to what it returns. A remote Connect
  client's error is a `*connect.Error` and would pass through, so never
  `WrapOr` one: wrap it in your own verdict with `WithCause`.

- **Boot `/readyz` names the graph node boot is waiting on.** A composition
  root's boot probes used to answer `503 {"status":"not_ready"}` with no checks
  for the whole of graph construction, so a constructor that blocked — a
  provider waiting on another role's migrations, a dial that retries — left a
  stuck pod with no signal. `graphkit.Builder` now reports each node's
  construction to a `graphkit.Progress` (`ReportTo`; one method,
  `Constructing(node) (done func(error))`), which `*serverkit.BootProbes`
  satisfies, and the generated graph's `build` reports to the boot probes on
  `Graph.Ctx`. During boot `/readyz` lists every node already built
  (`{"name":"pool","ok":true}`, completion order), then each under
  construction (`{"name":"db_repo","ok":false,"detail":"building"}`, outermost
  first), then the dependencies serverkit waits on (`schema`, the database).
  Check names are graph node names. A node constructing for more than 10s is
  logged (`boot: still constructing a graph node`, naming the innermost node
  and the path that reached it) every 10s, and again when it finishes.
  Post-build readiness is unchanged. Existing projects: `forge generate`.

- **`forgeconv-handler-connect-error`: every `connect.NewError` in a handler
  package is a warning.** A `*connect.Error` is never redacted — svcerr's
  interceptor passes it through as built — so `connect.NewError(code, err)`
  publishes `err.Error()` and overrides any code `err` already carried. Each
  finding says which kind it is: a fixed message (`forge fix connect-errors`
  rewrites it with the same code and message), an error value (use
  `svcerr.WrapOr`), or `nil`. Generated and test files are skipped. It warns
  by default so no project goes red on the bump; set
  `lint.rules: {forgeconv-handler-connect-error: error}` once migrated.
  **Changed with it:** `forgeconv-no-handler-error-mapping` no longer skips a
  file that imports svcerr. One `svcerr.Wrap` in a file — or a codemod adding
  the import — used to silence every mapper beside it without fixing one; a
  project whose mappers were hidden that way sees them as warnings now.

- **The release shape records store-backed secrets (`pkg/release`, SF3).** A shape
  gains four optional fields a control plane reads to serve a store-backed
  `forge.ExternalSecret`: `store_secrets` (per cluster, namespace and store, the
  names the namespace reads, their version pins and `immutable` marks),
  `generated_secrets` (the values to mint when the store has none, carrying
  `pkg/secretgen.Spec`'s parameters; `ShapeGeneratedSecret.Spec()` converts),
  `openbao` and `external_secrets_operators` (which clusters declare the
  components). `Shape.StoreBindings(store)` returns the `secretaccess.Binding`s of
  one store, so `secretaccess.Derive` gets exact-path policies from a shape alone.
  `release.ProjectStoreSecrets` projects the render's records (`required_secrets[]`
  with a `source`, `openbao`, `external_secrets_operators[]`) into them,
  deterministically and refusing ambiguity (a Secret that reaches no cluster, two
  sources that disagree on a pin or a generation); `bundle.ShapeInput.Store` carries
  the result into the one shape projection. A shape never carries a value: a
  generated secret is a recipe and a pin is a version. The fields are a bundle-document
  feature (`shape-store-secrets`, `BundleFeatureStoreSecrets`), withheld from a control
  plane that does not name it, and omitted when empty, so every shape recorded before
  them encodes and hashes exactly as it did.

- **`forge fix connect-errors`: hand-built Connect errors onto svcerr, without
  changing a code or a message.** It rewrites every `connect.NewError` whose
  client-visible code and message an svcerr spelling reproduces exactly —
  `errors.New("chat not found")` under `CodeNotFound` → `svcerr.NotFound("chat")`,
  other NotFound prose → `svcerr.WithMessage(svcerr.ErrNotFound, …)`,
  `fmt.Errorf(f, args…)` without `%w` or an error argument →
  `svcerr.<Kind>(fmt.Sprintf(f, args…))` — and, in the tests of a package that
  now returns bare kinds and of its importers, `connect.CodeOf` →
  `svcerr.Code`. A bare kind is written only in a handler package, where the
  context is `error` and nothing reads a `*connect.Error` in process in the
  package, its tests or an importer's code; everywhere else (interceptors, `*connect.Error`
  results, a package such a reader sees) it is `svcerr.ToConnect(…)`, and a
  re-run drops the wrapper once the reader reads `svcerr.Code`. Every site it
  cannot rewrite exactly — an error value (`svcerr.WrapOr` is the reviewed
  fix), nil, a computed message or code — is listed with its reason. It is
  type-checked (`go/packages`), idempotent, `--dry-run` prints each rewrite as
  `file:line: old → new`, and its proof is a corpus whose real-client wire
  output is identical before and after. Over reliant: 902 sites rewritten (334
  to bare kinds, 568 kept a `*connect.Error`), 71 test assertions, 341 sites
  listed, and its build, vet and handler tests pass unchanged. On request
  only (`forge project upgrade` does not run it); the playbook is
  `forge skill load migrations/v0.1.47/connect-errors`.

- **The schema for platform secrets: `forge.OpenBao`, `forge.ExternalSecretsOperator`
  and store-backed `forge.ExternalSecret`s (declarations only, nothing renders yet).**
  Two opt-in components on the Bundle, like `observability` and `identity`:
  `openbao = forge.OpenBao {}` (Raft x3 by default, TLS listeners, a generated
  static seal key escrowed through `bootstrap_source`, audit on, a service-account
  writer) and `external_secrets_operators = [forge.ExternalSecretsOperator {cluster}]`
  (one hardened, cluster-wide ESO per cluster; a second for one cluster is refused).
  A `forge.ExternalSecret` gains `source = forge.StoreSource {store, data, templates,
generate, pin, immutable, refresh, creation_policy, shadow}` over a `HostedStore`,
  `OpenBaoStore` or `GCPSecretManagerStore`, and `out_of_band_reason` for the ones
  that stay out of band once any is store-backed. `forge.BootstrapSecret` and
  `bootstrap_source = forge.GCPSecretManager {project} | forge.OutOfBand {}` name the
  values the store needs before it can serve a read. `forge.GeneratedSecret` gains
  kinds `password`, `ec_p256_pkcs8`, `rsa_2048` and `ec_p256_selfsigned` (the closed
  set `pkg/secretgen` implements); `FileSecrets.generate` stays `random` only.
  Every refusal names its escape: a plaintext listener needs `transitional_reason`, a
  glob `read` grant needs `wildcard_read_reason`, a pin above 1 on an `immutable`
  name is refused. A Bundle that declares none of this renders byte-for-byte as before.

- **What the owned `runRoot` reads is every root's config reach.** `generate`
  reads `cmd/<bin>/cmd/serve.go` the way it reads compose.go: `cfg` from
  `config.LoadReach`, `root.Configs.<Msg>`, and each config value handed to a
  function of the command tree, by the same selector rules. A setting the
  process policy reads under its own name (an `observability` block's
  `OTEL_*`, `PROMETHEUS_ENABLED`, a `health_port`) is now in `ROOTS`, in
  `pkg/config` `Roots()` (so `Validate` no longer calls it unreached) and in
  what `LoadReach` demands; before, only forge's own serve-field names counted.
  A database field still counts only for a root that opens the database, and
  a tree with no runRoot keeps the scaffolded serve fields.
- **`//forge:group <path>` declares a group command's help.** A comment of its
  own in `internal/app`, read by the root doc's rule (first paragraph the
  Short, the rest the Long), replaces roots_gen.go's generic "The server roots"
  on the group command above `server api` / `server gateway`. A path no root
  runs beneath, or a root's own command, is a generate error.
- **`forge cloud identity invite|reset --return-code`** hands the one-time
  password-set code back (with the env's `/auth/reset` link filled in) for you
  to deliver, the only way to invite or reset where the environment declares no
  `smtp`: the control plane refuses both there rather than send nothing.
  `status` prints `Mail: none|smtp` (`mailDelivery` in `--json`). `reset` now
  says it emailed a link, and `invite` no longer claims an unsent email
  succeeded. The `deploy/managed-identity` skill describes every verb, the
  `identity:read` / `identity:manage` scopes (machine credentials carrying them
  are accepted; a Reliant session is elevated on demand) and the code flow; it
  had said machine credentials were refused and that an invitation's code could
  not be redeemed by `/auth/reset`.
- **`pkg/secretaccess` and `pkg/secretgen`: the pure halves of store-backed
  secrets.** `secretaccess.Derive` maps `{scope, clusters, per-namespace secret
names}` to OpenBao JWT auth mounts (`jwt-<cluster>`), roles (one per cluster
  and namespace, bound to the namespace's `reliant-secrets` service account and
  the cluster's audience, issuing 10 minute batch tokens) and ACL policies that
  grant `read` on exact paths only: no globs, no list, no metadata, unless a
  `WildcardRead` carries a reason. Output is deterministic, so forge's converge
  Job and a hosted control plane derive identical documents; `Widen` and
  `Removed` implement widen-then-narrow around a promotion. `secretgen`
  generates the declared kinds (`random`, `password` with one character of every
  class, `ec_p256_pkcs8`, `rsa_2048`, `ec_p256_selfsigned`) and `Mint` writes
  them create-only, refusing to complete a half-written key pair. A docker smoke
  against OpenBao 2.6.2 (skipped under `-short`) proves JWT roles accept
  `token_type=batch` and that the derived policy reads exactly the declared
  names.

- **`forge cloud identity` administers users, not just reads them.** New verbs,
  each one rpc of `controlplane.v1.IdentityService`: `set-roles <env> --user
<id|email> --role a --role b` (or `--none`), `reset`, `lock`, `unlock`,
  `delete` (asks first; `--yes` skips the question; a closed stdin refuses) and
  `revoke-sessions`. `--user` takes a user id, or an email matched exactly
  (case-insensitively) through `users`; no match, or two, is a refusal. The
  scopes are `identity:read` for reads and `identity:manage` for every verb that
  changes a user. forge presents neither up front: a Reliant session or `forge
login` credential is traded for the scope the control plane's 403 names, for
  an hour, exactly as `deploy:read` and `secret:write` are. An explicit
  each one rpc of `controlplane.v1.IdentityService`:
  `set-roles <env> --user <id|email> --role a --role b` (or `--none`), `reset`,
  `lock`, `unlock`, `delete` (asks first; `--yes` skips the question; a closed
  stdin refuses) and `revoke-sessions`. `--user` takes a user id, or an email
  matched exactly (case-insensitively) through `users`; no match, or two, is a
  refusal. The scopes are `identity:read` for reads and `identity:manage` for
  every verb that changes a user. forge presents neither up front: a Reliant
  session or `forge login` credential is traded for the scope the control
  plane's 403 names, for an hour, exactly as `deploy:read` and `secret:write`
  are. An explicit
  `--token` is used as given. `invite` is unchanged.
- **`forge project new --verify`** keeps the compile check at the end of the
  bootstrap generate (see Changed).
- **A CHECK that mirrors a Go set declares it, and `forge lint` keeps the two
  equal.** In a migration, write
  `COMMENT ON CONSTRAINT access_tokens_scopes ON access_tokens IS 'forge:closed-set accesstoken.AllScopes'`.
  The new closed-sets lane, which runs by default (`--closed-sets` runs it
  alone), finds the CHECK the migrations last defined. It reads
  `col <@ ARRAY[…]`, `col = ANY (ARRAY[…])` or `col IN (…)`, with or without
  casts, and compares the values with the named set. A mismatch fails the
  lane, naming the missing and extra values and printing the forward
  migration. `forge db migration new --closed-set <constraint>` writes that
  migration. The lane reads migration text, so it
  needs no database and runs on the `-short` tier. That is the tier where a
  forge bump adding `identity:read`/`identity:manage` went unnoticed until it
  turned a project's main red.
  - forge exports `accesstoken.AllScopes` and `accesstoken.AllResourceKinds`.
    A project names its own set as `<import path>.<Var>`; forge type-checks
    that package and executes none of it.
  - postgres drops a constraint's comment along with the constraint, so the
    lane also reports a CHECK that was replaced without re-issuing its
    declaration.
  - `forge:closed-set` is part of the catalog-marker vocabulary, so
    `forge generate` and `--column-markers` reject a misspelled marker or one
    on the wrong constraint kind. `schemadef.CheckConstraint` gains `Comment`.
- **A project's own transaction openers are judged by
  `forgeconv-tx-lock-under-serializable`.** A wrapper that takes an
  `orm.TxPolicy` and runs the transaction itself (reliant's `Repo.RunTx`,
  which keeps its own retry ladder) declares itself with
  `//forge:tx-opener level-arg=<n> [body-arg=<n>]` on its func declaration;
  the lint then finds a lock under SERIALIZABLE in its calls exactly as in
  `RunTx`'s, matched by name and arity across the project, detached when it
  takes no body. A marker that does not parse, or sits anywhere but on a func
  declaration, is an error. The marker is in the `--go-markers` registry.
  `orm.ResolveTxPolicy` / `orm.ResolveDetachedTxPolicy` validate such an
  opener's policy as `RunTx` / `BeginDetached` do and return the full
  options (level, access mode, attempt budget), the error naming the line
  that called the opener.
- **The scaffolded sign-up says what a password needs.** Sign-up used to answer
  "That password does not meet the requirements." and never name one. The
  login broker now serves the identity provider's own complexity policy at the
  unauthenticated `GET /auth/password-policy`
  (`{min_length, has_uppercase, has_lowercase, has_number, has_symbol}`, read
  from Zitadel's `GET /v2/settings/password/complexity` with the broker's
  token, cached for a minute), and a rejected password comes back
  `400 {error, code: "password_policy", unmet:[...]}` naming **every** rule it
  breaks (the provider reports only the first). The sign-up and reset forms show the
  checklist up front and tick it as the person types; the server stays the
  authority. New in `pkg/devidp`: `Client.PasswordPolicy`,
  `PasswordPolicy.Unmet/Describe`, and `PasswordPolicyError.Rule`; `Register` now returns a
  `*PasswordPolicyError` for a weak password. Existing projects keep their
  owned `internal/app/login_broker.go` and screens; copy the new handlers from
  a fresh scaffold.
- **Self-serve password reset in the scaffold.** The broker mounts
  `POST /auth/forgot` and `POST /auth/reset`, and the Next.js and Vite frontends get
  static-export-safe `/auth/forgot` and `/auth/reset?userID=&code=&orgID=`
  pages, so the reset links the control plane produces have somewhere to land.
  `/auth/forgot` never reveals whether an address has an account and is limited
  per address and per client IP. The forgot screen says plainly that the email
  is sent only if the app's identity declares `smtp`. `pkg/devidp` gains
  `SendPasswordResetLink`, `MintPasswordResetCode` and `FindUserByID`. There is
  deliberately no scaffolded invite flow.
- **ERROR log records carry the inputs an issue is grouped by.** Every record at
  ERROR or above that goes through `observe.NewLogHandler` (the stdout line and
  the OTLP logs bridge alike) now has `code.function.name`, `code.file.path` and
  `code.line.number` from the record's PC, and, when it carries an error,
  `exception.type` (`%T`) and `exception.message` (1 KiB bound) of the
  _innermost_ error: svcerr's withheld cause first, then `Unwrap` to the end,
  the first branch of a multi-error. Below ERROR nothing is added and nothing is
  allocated. The PC is the logger's, so a call into `Handler().Handle` with a
  caller-built record (Temporal's slog adapter, Sentry ELECTRON-CM) names that
  caller instead of a frame inside the handler chain.
- **`observe.LogPanic`** logs a recovered panic with `exception.stacktrace`,
  `exception.type`/`message` and the PANICKING frame as its call site, not the
  recover site. `RecoveryInterceptor` (unary and stream), `RecoverMiddleware`
  and `middleware.HTTPStack`'s recovery use it; the old `stack` attribute is
  now `exception.stacktrace`.
- **`observe.ErrorGroup(ctx, name)`** returns the opt-in `error.group`
  attribute, the escape hatch for pinning a record to a named issue.

- **A bridged project no longer rebuilds forge for a file no build reads.**
  forge's bridge-skew check counted every dirty path in the linked forge
  checkout as "uncommitted changes the binary was not built from" and handed
  each command to a forge rebuilt from the checkout, keyed on the newest
  edit's mtime. A file that cannot reach a build — the e2e shard's test2json
  log, growing in the checkout's root for the whole run — so rebuilt forge on
  every command, and a re-run of `forge generate` ran a different binary and
  never recorded its fixed point (`TestE2EFixtureCorpusCRUDLifecycle`,
  `CPForgeShaped`, `ZeroService` red on main). Now only a source edit counts:
  a Go build file, or any file beneath a directory holding a non-test Go
  package (where `//go:embed` reaches: templates, KCL, skills). A cached
  bridge build is also keyed on its Go settings (`GOFLAGS`, `CGO_ENABLED`,
  `GOOS`/`GOARCH`, …) and is never replaced once published, so a process can
  no longer have the binary it runs swapped for a differently-built one. The
  e2e shard writes its files under `$RUNNER_TEMP`, outside the checkout.
- **A project without codegen works straight after `project new`.**
  `forge project new --disable codegen` (the frontend-only shape) printed "initial
  code generation failed", and `forge generate`, `go build` and `forge lint` all
  failed on it. Its go.mod required and replaced a `<mod>/gen` module that only
  codegen writes; it got no go.work, so `--link-forge` had nothing to bridge;
  and `cmd/<bin>/cmd/root.go` called `rootCommands`, which only the codegen
  lane defines. Now gen's require, replace, `gen/go.mod` and go.work's
  `use gen` follow one predicate, every kind that imports forge gets a go.work,
  and the scaffold (then `forge generate`) writes a `roots_gen.go` whose
  `rootCommands` returns no roots, plus the `metrics schema` command every
  other service has, so root.go is the same file in every shape. The other
  `--disable` values were already green; `TestE2EProjectNewDisableShapes` now
  scaffolds, generates, builds and lints every one. `--service` with
  `--disable codegen`, and `--frontend` with `--disable frontend`, are refused
  up front: they used to drop the component without a word (the latter left an
  empty `frontends/<name>/`).
- **Every `forge scaffold <noun>` leaves the project lint-green, with no
  `forge generate` after it.** `scaffold frontend` wrote
  `proto/config/v1/<fe>_config.proto` and stopped, so `gen/forge_descriptor.json`
  was stale and `forge lint`'s convention and graph lanes refused it until the
  user ran `forge generate`; `scaffold adapter` did the same to `config.proto`
  (and `config.<Name>Config` did not exist yet), and `scaffold package` left
  `observe_chain.go` unreferenced until generate wrote `middleware_gen.go`.
  All three, and `forge package new`, now end with a full generate run, as
  `scaffold service` and `scaffold rpc` already did; `--no-generate` skips it
  for a round that stages several scaffolds. A failed run keeps what the
  scaffold wrote and exits non-zero. Three templates were red on their own:
  the operator's `doc.go` and the binary's `Run` doc carried space-indented
  doc-comment code blocks gofmt rewrites, and every CRD declared
  `addKnownTypes_<Type>` (revive `var-naming`, now `addKnown<Type>Types`),
  left a doubled blank line in its config and composite types (gofmt), and
  tested the deprecated `ctrl.Result.Requeue` (staticcheck SA1019). New
  guards: `TestE2EScaffoldNounsLeaveLintGreen` scaffolds each noun into a fresh
  project and runs `forge lint` straight after it, and the `-short`
  `TestComponentScaffolds_GoIsFormattedAndNamedForLint` checks what the
  operator, crd, binary, worker and webhook scaffolds write.
- **A fresh vite-spa frontend has zero eslint warnings.** It opened with nine
  `react-refresh/only-export-components` warnings: files that exported a hook,
  a context or a helper beside their component, which defeats Fast Refresh.
  The non-components moved to modules of their own — `useAuth` to
  `src/lib/auth/use-auth.ts`, `useEvent`/`useEventBus` to `src/lib/use-event.ts`,
  `usePasswordPolicy` to `src/lib/auth/use-password-policy.ts`,
  `brandThemeToCssVars` to `src/lib/theme/brand-theme.ts`, `FormFieldContext`
  to the new `form_field_context` library component, and the provider stack
  out of `main.tsx` into `src/providers.tsx`; `isExternalHref` and
  `monoLength` are no longer exported. The rule is unchanged. The frontend
  lint e2e tests now fail on any eslint warning, not only on errors.
- **A fresh `forge project new` passes its own `forge lint` again.** The login
  broker (`internal/app/login_broker.go`) took `ctx` second in
  `writePasswordRejection`, which revive's `context-as-argument` rejects; the
  sign-in page and reset form imported out of `import/order`; the password
  test missed an import-group blank line and, on vite-spa, declared two unused
  parameters; vite-spa's eslint linted the generated `public/config.js`
  (`no-undef` on `window`); and the cli kind's `cmd/<name>/version.go` carried
  a doc-comment code block gofmt rewrites. A new `-short` tripwire
  (`TestFreshScaffold_GoIsFormattedAndTakesContextFirst`) checks every Go file
  the service, cli and library kinds write for both Go rules, and
  `TestE2EFreshScaffoldLintExitsZeroForEveryKind` runs the real `forge lint`
  on fresh cli and library projects.
- **The E2E Suite runs on main again.** Since #1056 its shards skipped on every
  push and nightly call: a job with no `if:` inherits the skip of the
  pull-request-only `changes` job two hops up, though `prepare` succeeded. The
  shards now say when they run, and `internal/ciguard`'s
  `TestNoJobInheritsAnUpstreamSkip` rejects that shape in every workflow.
- **`forge tools install` replaces a GOBIN binary on Windows while something
  has it open.** The atomic install (#1062) renamed the staged binary over the
  old one with a bare `os.Rename`, which Windows refuses while any handle, such
  as a virus scanner or a parallel forge, has the target open. It now retries
  for a moment, as every `atomicfile` write already does (new
  `atomicfile.Replace`).
- **The main-red override judges main's latest run that has a verdict.**
  `scripts/ci-main-red.sh` compared against main's newest completed run, which
  is often one a later push cancelled, and refused #1071 because that run
  (25283f30) had no failed job. It now skips cancelled and unfinished runs. It
  also drops the CRs a native `jq.exe` writes, which made `TestMainRedOverride`
  fail on Windows since #1057.
- **A scaffolded Next.js frontend builds again against `@opentelemetry/api`
  1.10.** That release ships only `.d.mts`/`.d.cts` declarations, the tsconfig
  peer pin was aimed at `dist/index.d.mts`, and Next's webpack read it as
  JavaScript (`Module parse failed: Unexpected token`). Only a `.d.ts` is pinned
  now; a package with none is pinned by its directory.
- **Docs no longer promise mail that is never sent.** The `deploy/managed-
identity` skill and the `IdentitySMTP` schema said that omitting `smtp` routes
- **Docs no longer promise mail that is never sent.** The
  `deploy/managed-identity` skill and the `IdentitySMTP` schema said that omitting `smtp` routes
  mail through a platform relay and that an invitation emails a link. Neither is
  true: with no `smtp`, an instance sends no mail at all. The skill now says so,
  sketches building invites by hand (`InviteUser` + `MintPasswordResetCode` +
  `/auth/reset`), and explains that public `/auth/register` is on by default and
  how to turn it off for an invite-only app.
- **`forge tools install` replaces a GOBIN binary atomically.** It ran
  `go install` straight into GOBIN. When cmd/go cannot rename its build into
  place (a setgid GOBIN, or a `$WORK` on another filesystem), it removes
  the file and rewrites it in place. A parallel generate starting `buf` or
  `protoc-gen-go` at that moment could find nothing, or run a half-written
  binary. The install now builds into a temp directory inside GOBIN and
  renames the result into place.
- **Tracing remediation says `--fix`.** Lint became report-only by default,
  but every tracing finding's remediation, the auto-fix hint, the generated
  `NewInstrumented` comment and the observability skills still said
  `forge lint --tracing` rewrites the code. Run as told, it reported the same
  findings and rewrote nothing (control-plane's 46 contract constructions).
  They now say `forge lint --tracing --fix`.
- **A primary key is server-allocated only when the schema says so.** The ORM
  tagged every integer key `,autoincrement`, so reliant's
  `legacy_credential_copy` (`id integer PRIMARY KEY`, no default, no sequence)
  had its caller-set id left out of the generated `Create` and the insert
  failed NOT NULL; each integer member of a composite key got the same guess.
  The tag now follows the applied schema — `serial`/`bigserial`, an identity
  column (schemadef reads `is_identity`; the catalog reports no default for
  one), or any `DEFAULT` — so a `uuid DEFAULT gen_random_uuid()` key is the
  database's too, where `Create` used to ULID-fill it and fail 22P02. `Create`
  now leaves only a ZERO server-allocated key to the database; a key the
  caller set is inserted as set.
- **No lint rewrite path touches `testdata`.** The Go format pass and its
  report-only diff skip any path with a `testdata` segment (not only a pruned
  directory), the frontend prettier walk now skips it too, and the structured
  driver (`--quiet`, `--scope`) no longer hands golangci-lint `--fix` under
  `forge lint --fix` — the rewrite #1041 removed from the text driver only.
  The reported rewrite of `internal/linter/slowtest/testdata/src/a/a_test.go`
  came from the forge embedded in reliant, pinned before #1018.
- **pgtest's shared server survives a slow moment and a long run.** An
  attaching process probed the cross-process shared embedded server with a
  2s connect and 3s ping and, on a miss, `pg_ctl stop -m fast`ed it — under
  every other process using it, which failed mid-test with 57P01
  "terminating connection due to administrator command" and 57P03 "the
  database system is shutting down". A loaded or just-woken machine misses
  that probe routinely (control-plane's integration lane failed that way in
  four runs in a row). A live postmaster is now retried for 30s on the
  monotonic clock; if it still does not answer and other processes use it,
  the newcomer runs on a standalone server of its own and the shared one is
  left alone. `reapStaleInstances` no longer SIGKILLs (and deletes the data
  directory of) the pool's server while it has a live user, or a standalone
  server while its owner lives, however old its pid file looks: a fan-out
  outlives the 30-minute stale age, and a sleep ages every file by the wall
  clock.
- **`forge lint` skips `node_modules` Go packages in a project reached
  through a symlink.** `go list` reports package directories under the
  caller's `$PWD` spelling (macOS's `/var`, a symlinked home or worktree),
  and the filter compared them with the resolved project path. So nothing
  matched, and golangci-lint and the contract linter linted third-party Go
  under `node_modules` again. A project directory that was itself a symlink
  also skipped the search for `node_modules`. Both sides are now resolved.

- **Parallel generates no longer fail pinning a codegen tool.** When the
  protoc plugin on PATH does not match go.mod, forge installs the pinned one
  into its cache. Two forge processes doing so at once (every fresh project's
  first generate pins) could read a binary the other was still writing, and
  failed with "installed binary reports unknown". The install now writes into
  a private directory and renames the finished binary into place.
- **`forge generate` composes correctly when go.mod is behind the tree.** The
  composition graph types every node with one package load, and that load
  fails outright on a go.mod that needs updating: a fresh clone, a
  just-added `replace`, a dependency bump. The graph then fell back to names
  alone. The server root held no nodes, `graph_gen.go` lost every node's
  lifecycle, and `config_gen.k` refused the scaffold's own
  `config_secrets = ["DATABASE_URL"]`. The tidy that ran after composition
  repaired go.mod, so only the next run was right. A
  `go mod tidy (pre-composition)` step now runs first on any project generate
  has composed before.
- **`forge lint --tracing` says what each rewrite did.** Its fix report
  called every rewrite a log call, so a run that only renamed contract
  constructions to `NewInstrumented` printed "34 log call(s) rewritten to pass
  the request context" across 23 files. Each file now reports in the words of
  the rule that rewrote it (`describeTracingFix`), the summary counts
  rewrites, and the "can be rewritten automatically" hint counts
  contract-uninstrumented warnings as well as log ones.
- **A fresh project's first `forge lint` under CI passes.** `forge lint`'s
  format lane skips a scaffold file nobody has touched, judged by the birth
  hash in `.forge/scaffolded.json`. Of a frontend's scaffold, only `nav.tsx`
  and `dashboard.tsx` were recorded. Every other file read as edited from
  birth, so under CI, where lint is report-only, a new project failed on 31
  template files prettier would re-wrap. Every scaffold-once file a frontend
  scaffold writes, the core UI components and the seeded mock scenario
  included, is now born with its hash.
- **A generated store reports a missing row one way.** `Get<E>ByID`,
  `Get<E>ByPK` and a view's `Get<E>ByID` returned `svcerr.NotFound`, while
  `Update<E>`, `Update<E>Masked`, `Delete<E>` and `Delete<E>ByPK` returned
  `orm.ErrNoRows`, so a caller touching both checked both. `crud.Repo` now
  answers every by-key miss (and `crud.ScopedGet`'s) with
  `svcerr.NotFound("<entity>")` carrying `orm.ErrNoRows` as its cause:
  `svcerr.IsNotFound(err)` and `errors.Is(err, orm.ErrNoRows)` (=
  `sql.ErrNoRows`) are both true. `svcerr.NotFound` is the answer because it
  is the domain category `svcerr.Wrap` maps to CodeNotFound and a service can
  return as-is; the sentinel stays reachable so a Persist closure that
  swallows it (absent-is-success) and every existing check keep working. The
  generated delegates now only forward, and no longer import `errors` or
  `pkg/svcerr`. **Migration note:** nothing that checked either error breaks;
  `ignoreNotFound`-style helpers that test both can test one. Two checks
  that never fired now do: `errors.Is(err, sql.ErrNoRows)` after a `Get…`,
  and `svcerr.IsNotFound(err)` after an Update or Delete. A caller that
  compared the error with `==` (never correct: it was wrapped) or matched its
  text sees `"<entity> not found"` in place of `"sql: no rows in result set"`.
- **`Create<E>` and `Upsert<E>` keep a caller-set `updated_at`.** Managed
  timestamps follow explicit-beats-default, the rule a `NOT NULL DEFAULT`
  column follows: `created_at` and `updated_at` get now only when unset (zero
  time, `nil`, `""`), and a value the caller set is kept — Create overwrote
  `updated_at` unconditionally, so rows that carry their own times (reliant's
  drafts and scenarios) had to bypass it. `Upsert` writes the same
  `updated_at` on either branch. `Update`/`UpdateMasked` still always
  re-stamp `updated_at`. **Migration note:** a Create of a struct that still
  holds a stale non-zero `updated_at` (copied from another row) now stores
  that value; zero it, or set it to now, to stamp.
- **`List<E>` with no limit returns every row instead of the first 10,000.**
  A limit-less `crud.Repo.List` was capped at 10,000 rows with no error and
  no flag, so a table that outgrew it silently returned a wrong answer. The
  cap is gone: no `orm.WithLimit` means all matching rows, as `ListAll`
  already did. Bound a read with `orm.WithLimit`, or walk a growing table a
  page at a time (`WhereGt` on the key + `WithOrderBy` + `WithLimit`). The
  paged List rpcs are unchanged: they clamp `page_size` to `MaxPageSize` and
  always pass their own limit. **Migration note:** a direct caller that
  relied on the cap to bound memory must now pass `orm.WithLimit`.

- **Every ORM statement is sent with its values as bind parameters, not just
  the by-key ones.** bun formats values into the SQL text, so under pgx's
  default statement cache each new id, timestamp or body was a new statement
  to Parse, Describe and plan, and churned the connection's 512-entry cache;
  F12.8 bound only `Get`/`Update`/`UpdateMasked`/`Delete`. Measured in
  reliant: a message save through `NewRaw` was 35–80% slower than the same
  statement with `$N`, and an append through the builder cost 16x the bytes
  and 3x the allocations. Now the connection an `orm.Client` hands bun (pool,
  `RunTx` ctx, or `Tx.Bun()`) re-renders each statement with a binding
  dialect and sends one text per statement shape: generated
  `Create`/`Upsert`/`List`/`ListAll`/`Count`, every bun builder query and
  `NewRaw`. Bound: every model column value (numbers included), every
  string, time, `[]byte` and JSON `?` argument, the values of
  `orm.WhereEq`/`WhereIn`/… , and anything wrapped in the new `orm.Arg(v)` /
  `orm.ArgList(slice)` — the way to bind an integer `?` argument, which bun
  formats without consulting the dialect. A value stays a literal where a
  parameter would change its meaning (positional `ORDER BY`, typed literals,
  bare arguments of `"any"` functions such as `jsonb_build_object`,
  `? IS NULL`, `ON CONFLICT … DO` targets), and a statement forge cannot prove
  equal to bun's text, or that is not DML, runs as bun rendered it.
  `orm.Literal(v)` keeps one value in the text (a constant a partial index's
  predicate is proved from); `orm.InlineValues(ctx)` turns binding off for a
  ctx. `BenchmarkBoundStatements` (pkg/crud): statements prepared per call
  1.0 → 0.0005 for Create, List, Count and `NewRaw`.

  **Migration note.** A `?` value the planner needs at plan time — the
  constant of a partial-index predicate — must now be written into the SQL
  or passed as `orm.Literal(v)`: a generic plan cannot prove a predicate from
  a parameter. Text written into the SQL itself is never bound. `Tx.Bun()`
  now returns a wrapper over `bun.Tx`, not the `bun.Tx` itself, and the
  Client's bun handle runs on a pgdialect wrapper (`db.Dialect()` is no
  longer a `*pgdialect.Dialect`).

- **`api.rest` runs on vanguard v0.5, and no longer hides the mux's other
  routes.** vanguard v0.5 serves REST from a connect-go v2 `*connect.Server`
  (`vanguard.Mount`) and removed `Service` / `NewService` / `NewTranscoder`.
  `serverkit.RESTHandler` keeps its signature: each mounted service is
  registered as `vanguard.ForwardService` over a Connect client whose
  transport serves the call with the mux in process, so a REST request is
  answered by the same handler and interceptor chain as its Connect URL, and
  that handler sees the REST caller's address, TLS state and Host. A request
  the mux has a route for now always goes to the mux: under v0.4's transcoder
  every non-Connect route on it (the login broker's `/auth/*`) answered 404
  once REST was on. Two v0.5 behaviors to know about. A streaming rpc maps to
  REST only when its streamed side is a `google.api.HttpBody` (v0.4 sent
  JSON lines). Annotating any other streaming rpc fails the REST routes at
  startup, and the server then serves Connect only.
- **The tracing rules flag only code a trace can reach.** Three constructions
  were reported that cut no trace, and are no longer: in a project whose
  observability is off (derived off with no server: a CLI or a library), the
  top-level `internal/` and `cmd/` trees and every `package main`, which run
  only in its own untraced binaries — its importable packages are still
  linted, since they run inside the traced servers that import them; a pool
  opened only to look its driver up (every use `.Driver()` or `.Close()`,
  how `dbtrace.Open` builds a traced pool from a driver name); and an
  `*http.Client` in a file that exports telemetry over OTLP, which is
  untraced on purpose (a traced exporter traces its own exports). forge's
  own `forge lint` is green again: its library code now logs with the
  request context, and opens its HTTP clients and pools traced
  (`pkg/oauth2`, `pkg/identity`, `pkg/orm`, `pkg/migratekit`, `pkg/pgtest`,
  `pkg/testkit`, …). `pkg/pgtest` handles are pgx under dbtrace, as
  production's pool is.
- **`forge lint`'s format pre-pass never rewrites a `testdata` fixture.** The
  go tool and the gate never read one, and an analyzer fixture's want lines
  depend on its exact layout.
- **A freshly scaffolded operator passes `forge lint --contract`.** An
  `internal/operators/<name>` package declaring `SetupWithManager` is exempt
  from `requirecontract` structurally, as a worker is.
- **`serverkit.Run` serves pprof through the `Pprof` component** instead of
  its own copy.
- **A legacy-composition `internal/app/lifecycle.go` with no worker compiles.**
  The template imported `forge/pkg/lifecyclekit` unconditionally, but since
  its operator re-exports moved to `operatorkit` (#918) only a `Worker<X>()`
  accessor names it, so a project without workers failed its first generate
  with `"…/pkg/lifecyclekit" imported and not used` (every
  `forge project new` from #918 until the composition graph, #923, made new
  projects skip lifecycle.go). The import is rendered with the first worker,
  and the reconciler adds it when it injects one into an existing file.
- **`gen/forge_descriptor.json` stamps one entry per proto, and a merge keeps
  it current.** The `source_hash` digest of every `.proto` is replaced by
  `sources` (path → sha256 per file). A single digest of the tree matched no
  merge: two branches editing different protos each stamped a different
  value, so every merge that brought in a proto change staled every open
  branch's descriptor, and main went stale when two landed without a
  regenerate. Per-file entries change only where their proto changes, and the
  `forge-generated` merge driver merges them key by key, so the merged stamp
  is the stamp of the merged tree. forge's vendored annotation protos
  (`forge/v1/forge.proto`, `buf/validate/validate.proto`) are not stamped:
  they are grammar, not descriptor input, and only `forge generate` changes
  them. A stale descriptor is now refused with the protos that drifted
  (`proto/x.proto (edited)`). The next `forge generate` rewrites the field.
- **A new service project's `docs/runbook.md` points at what forge ships.** It
  said "Check for traffic spike (Grafana dashboard)" and "Grafana: TODO
  (link)", and asked for Loki, Jaeger and PagerDuty links. It now names the
  Observability tab under Apps in Reliant, the local HyperDX UI, the generated
  dashboards in `deploy/observability/dashboards/`, the generated alert
  defaults (`alert-defaults_gen.json`) and how `forge.Alerts.defaults` tunes
  them, and explains each built-in alert.
- **`forge generate --help` describes the pipeline it runs.** It described
  entity protos in `proto/db/` and a `pkg/app/bootstrap.go`, both retired. The
  no-`forge.yaml` path no longer looks for `proto/api/` and `proto/db/`, and
  the seed step is gated on services rather than on a `proto/db/` directory.

- **forge rides out a k3s server that crashes while a k3d cluster boots.**
  k3d waits for a server's "k3s is up and running" log line and gives up the
  moment the container restarts (`stopped returning log lines: … status=restarting`),
  although Docker's restart policy brings k3s back. forge now keeps a new
  cluster's nodes on failure (`--no-rollback`, only for a name that did not
  exist), and when a server restarted it deletes the half-made cluster and
  creates it once more, printing the server's exit and last log lines. Any
  other failure is rolled back and returned as before; a second crash fails
  with both reasons.
- **`forge lint ./internal/x/...` no longer reformats packages you did not name.**
  The auto-fix pre-pass (`gofmt`/`goimports`, then `golangci-lint --fix` and the
  frontend formatter) honoured `--scope`, but ignored the positional package
  paths of `forge lint [paths...]`: naming one package still rewrote every Go
  file in the project, including ones another agent was editing in the same
  checkout. The Go format pre-pass now touches only files under the named
  paths (a whole-module pattern such as `./...` is still the whole tree), and
  the frontend formatter, which cannot be confined to Go paths, does not run
  when paths are named. A bare `forge lint` still auto-fixes the whole project,
  `--scope` still confines it to the scope, and `--no-fix` and `--json` still
  write nothing.
- The `wireRelease.Commits` comment in `internal/cli/hosted_ledger.go` named
  `DeployRelease.commits` as tag 13; the control plane's proto declares it as tag 14.
- **`lint.rules` in `forge.yaml` now re-grades every `forge lint --conventions`
  finding, not only `forgeconv-frontend-process-env`.** The dial was applied to
  that one rule's findings and ignored for every other, so
  `lint.rules: {forgeconv-activity-declared: warn}` was accepted by the config
  loader and then did nothing: the rule stayed an error, and there was no way
  to adopt it incrementally. `off`, `warn`, `error` and the `*` wildcard now
  behave the same for every proto and Go-tree convention rule, after
  `forge:lint-disable` suppression.

- **Parallel `forge cluster up`s no longer lose each other's kubectl
  context.** `k3d cluster create`, `k3d kubeconfig merge`,
  `k3d cluster delete` and `kubectl config use-context` each rewrite the whole default
  kubeconfig with no lock, so two forge processes creating clusters at once
  dropped one context, and the loser failed on `context "k3d-<name>" does not
exist` for a running cluster. forge now creates with
  `--kubeconfig-update-default=false --kubeconfig-switch-context=false` and
  makes every kubeconfig write under one cross-process flock beside the file
  (`<kubeconfig>.forge.lock`). The declarative cluster path also stops
  silently switching your current context to the cluster it created.
- **A graph-composed project's scaffolded e2e harness starts `<bin> server`.**
  It ran `<bin> <svc>`, a per-service command that only legacy Components
  projects have, so every new project's e2e suite failed with `unknown
command`.
- **`forge generate` drops a removed Deps key from a compose.go construction
  of a package that is no longer a graph node** (marked
  `//forge:external-component` or `//forge:not-a-component`). The graph
  reconcile only measured node constructions, so the dead key failed every
  generate's validate build (#747, again in graph mode); the construction is
  kept and reported with the graph's remedy.
- **`forge ci verify-generated` and `forge generate --check` never write the
  checkout.** Both regenerated the caller's own tree and then read
  `git status`, so a concurrent gate held every reader of the tree back for
  30-50s, and a run that found drift, crashed or was killed left the
  regenerated files behind. They now regenerate a scratch copy made beside
  the repository (`.<repo>.forge-verify-<pid>-*`: its own git repository
  borrowing the checkout's objects, holding the checkout's index and working
  tree byte for byte, plus the gitignored files generate reads) and diff the
  copy against itself; output and exit codes are unchanged. They judge the
  working tree as `git add -A` would commit it — HEAD on a clean checkout — so
  a dirty tree now gets a verdict instead of a refusal, and every change
  reported is generate's. The generate cache is shared both ways: the
  checkout's record is copied in, and a fixed point the scratch run verifies
  is copied back to `.forge/generate-cache.json`. The cache key also stops
  including `FORGE_SLOT_HELD`, a fresh token per slot holder, which made every
  run inside the gate a miss. `forge ci gate` no longer runs verify-generated
  alone, skips it on a dirty tree, or resets the tree after it fails.
- **`forge slot run` and read-only commands no longer edit `.git/config`.**
  Every forge command pointed the generated-file merge driver at itself
  (`.git/config`, `info/attributes`) and activated forge's hooks
  (`core.hooksPath`) as a side effect, so `forge slot run`, `env status`,
  `env render` and `env deploy --dry-run` rewrote the config every linked
  worktree shares. Only commands that write generated or state files do it
  now (`generate` without `--check`/`--plan`, `scaffold`, `project disown`,
  `project delete service`, `package new`). And two copies of the pinned forge
  at different paths (each worktree's tool-cache install, a `go install`ed one)
  no longer take the driver from each other on every run: the copy already
  registered keeps it while it exists.
- **`forge env deploy <env> <version> --frontends-only` no longer renders or
  compares the env's bundle.** It applies no bundle object, yet it rendered
  the whole env and refused when a newer checkout's workloads differed from
  the release's bundle of record — so a release's frontend could not ship
  after its backend had (control-plane prod, 2026-10-19). It now records no
  bundle and computes no k8s plan; its promotion is still confirmed and
  scoped, and the frontend still builds from the release's recorded sources.
  A `--target` naming only frontends shipped to Firebase or a bucket is
  treated the same; any target that renders cluster objects keeps the check.
- **A release's bundle reproduces from its own commit and forge.** A
  hand-composed `forge.image_ref_for(<repo>, image_tag)` rendered
  `<repo>:<release>@<digest>` at the cut, whose build state held a digest
  under `<repo>:<release>`, and `<repo>@<digest>` on any later redeploy,
  whose build state did not — so the versioned deploy refused its own
  release's bundle. A named release now pins its images under the release
  tag from the release alone (`releaseVersionTag`, the one rule the build's
  push tag, the render's `image_tag` and the pins share).
- **A Firebase or bucket frontend that fails before its upload reports
  nothing shipped.** A failed `npm run build` (or assemble, source-map
  filing, asset retention, config write) was reported as
  `PARTLY … failed part-way; some of it may be live`, although the host was
  never written. Those failures now carry `cluster.ErrNothingApplied`, which
  the deploy's ship log reads, unless an earlier frontend of the same group
  already shipped.
- **`lifecyclekit.Supervise` no longer reports a node as stuck because an
  earlier node spent the shutdown budget.** Nothing waited for a node's `Run`
  after its cancel once the budget was gone, so every node behind a slow one
  logged `node did not stop within the shutdown budget` at ERROR (and
  `run_still_running`) even when it returned instantly. Each `Run` now gets
  250ms to return after its cancel; only one that really ignores its context
  is reported. The walk overruns the budget by at most 250ms per truly stuck
  node.
- **`forge storage` worktree reaping no longer holds a worktree for forge's
  own scratch, a project's pinned tools or its `tmp/`.** The rebuildable
  allow-list gains `.forge/tmp`, `.forge/generate-cache.json`, `/.tools` and
  `/tmp`; a leading `/` anchors an entry to the worktree root (`web/tmp` is
  still unrecognized data), and the never-list still wins (`tmp/data`,
  `tmp/.env`, `*.db`). A git-ignored repository that is a direct child of
  `<worktree>/.tools/pre-commit/` (pre-commit's hook clones, which
  control-plane's gate creates) no longer makes the worktree a
  `nested-repository`; every other nested repository, including one inside
  `tmp/`, still holds. Mirrors reliant's `worktreereclaim` list.

- **`serverkit.Listener` loads its TLS certificate in `Listen`, not `Run`.**
  `ServeTLS` read the pair only once `Run` started serving, so a missing,
  malformed or mismatched certificate failed after `Listen` had bound and
  `Ready` had reported the listener up — `lifecyclekit.Supervise` had already
  started the next node. `Listen` now loads and validates the pair before it
  binds and returns an error naming both paths; `Run` serves the loaded
  certificate. `serverkit.Run` gets the same boot-time failure.
- **`pkg/lease`: a slow reply no longer drops every lease on a healthy session.**
  Every query on the lease session (the heartbeat, each standby poll, the
  connect) ran under a deadline of `HeartbeatInterval`, and a query that misses
  its deadline makes pgx close the connection, so the server drops the session
  and every advisory lock on it. A round trip longer than one heartbeat interval
  (a CPU-starved process, a throttled pod, a busy database) therefore dropped
  every lease the Locker held and forced a failover. It flaked
  `TestManyLeasesOnOneLockerSurviveConcurrentPollingAndHeartbeats` on loaded CI
  runners (`leader holds 0 of 20 leases`), and with control-plane-workers' 5s/5s
  timing a 5s stall did the same to its ~15 leases. The new
  `lease.Options.QueryTimeout` (default `DefaultQueryTimeout`, 10s) bounds each
  query separately from how often the heartbeat runs. Overlap after a partition
  is now bounded by `HeartbeatInterval + QueryTimeout`.
- **A hosted bundle carries only the document fields its control plane
  decodes.** forge#850 added `provenance.commit_subject`/`commit_author` and the
  per-object `objects` summaries to the bundle document, and a control plane
  strict-decodes that document: every control plane built before #850 refused
  every bundle
  (`RecordBundle: bundle document: json: unknown field "commit_subject"`), so no release could be recorded — including the one that
  would ship the control plane that understands them. An optional document
  field is now a FEATURE (`release.BundleDocFeatures`): `forge env deploy` /
  `env build` ask `DeployService/GetCapabilities` (`bundleDocumentFeatures`)
  before building a hosted bundle and leave out every part the server did not
  name; a server without the RPC or the field gets the document its decoder
  knew. A control plane advertises `release.BundleDocFeatures()` from the same
  forge it decodes with. `TestEveryBundleDocAdditionIsAFeature` fails on a new
  document field until it is mapped to a feature.
- **`forge env config` reports missing secrets instead of failing.** forge#859
  routed it through `env exec`'s resolver, and with it the fail-closed secret
  check: reading back an env whose secret store lacked one declared key printed
  nothing and exited 1. It now prints everything that resolves, leaves the
  missing variables out, lists them on stderr and under `missing_secrets` in
  `--json`, and exits 0. `forge env exec` and `env up` still refuse, since
  running without a declared secret is the real error; `env config --strict`
  restores the refusal for a caller that wants it.

- **A dependency outage no longer floods the logs at probe frequency.**
  `Drainer.ReadinessHandler` (and so `serverkit.Run`'s `/readyz`) logged every
  failing check at ERROR on every probe — every few seconds, on every replica,
  for the length of the outage, into the log pipeline and the error tracker.
  A check is now logged once at WARN when it starts failing and once at INFO
  when it recovers (with `failed_for`); probes in between log at DEBUG. Never
  ERROR: readiness failing is the probe doing its job.
- **The dev Zitadel moves to v4.19.5** (was v4.19.4) in host-infra, the compose
  `idp` service and its per-platform checksums (taken from the release's
  `checksums.txt` and re-computed from the downloaded archives). 4.0.0–4.19.4
  carry three high advisories: GHSA-mchc-246r-6m76, GHSA-84fg-x5h4-w8xv and
  GHSA-qj3q-235g-qr6w (Login V2 link-host poisoning, a forgeable Login V2
  verification proof, and device-code approval without consent). The dev IdP
  serves no Login V2 and registers no device-code app, but a dev pin that lags
  the deployed one is drift. No config or steps changes are needed. Upgrade
  notes worth knowing: list endpoints now enforce `DefaultQueryLimit` (100,
  v2) and `MaxQueryLimit` (1000, v1 and v2), and a malformed
  `x-zitadel-public-host` is now rejected instead of ignored.

- **Adapter scaffolds use typed configuration from birth (#748).**
  `forge scaffold adapter <name>` (and `scaffold package --type adapter`)
  appends a `<Name>Config` message with a `<NAME>_BASE_URL` leaf to the config
  proto and composes it on `AppConfig` using a free field number. The adapter
  takes the generated config block; compose.go fills it from the loaded config
  by type instead of emitting `BaseURL: ""` with a TODO. Its httptest fixture
  sets the block's base URL to the stub. Re-running is a no-op; reserved tags
  and existing fields are preserved. Missing `AppConfig` is an actionable
  refusal before any adapter files are written, not a scalar fallback that
  violates `forge-config-deps`.

- **Go initialisms are replaced only as whole PascalCase words (#795).**
  `ToPascalCase` matched initialisms by prefix, so `forge scaffold service
identity` produced `IDentityService` and an `id-entity` file that `generate`
  then rejected; `Slack`, `Uint`, `Ramp`, `Idle` and `Ion` were mangled the
  same way. An initialism now applies only when followed by an upper-case
  letter, a digit or the end of the name (`identity` -> `Identity`, `user_id` ->
  `UserID`, `http_url` -> `HTTPURL`). Plurals are not initialisms: `ids` ->
  `Ids`, as in staticcheck ST1003 and protoc-gen-go. A proto service that
  spells an initialism as a word (`ApiKeyService`) now matches its directory
  (`api_key`): the check compares logical names, the Connect selectors in an
  existing `service.go` follow the proto spelling, and the fix hint never names
  the current state. Generated identifiers that contained a mangled prefix or
  an `...IDs`/`...URLs` plural change on the next regenerate.

- **Frontend-only scaffolds need no database or cluster (#401).** Disabled
  migrations no longer declare a migration job. Database-free frontend projects
  get host dev servers and hosted static staging/prod, with no database, IdP or
  unused cluster. `project new --frontend` accepts `--output` and `--routes`;
  frontends added later use the same named declaration and rebindable line.
  `env new --bind` validates the entire copy before writing, including under
  `--force`. Offline static admission uses explicit preflight addresses without
  relaxing live deployment's requirement for a pullable release artifact.

- **`project upgrade` synchronizes Forge requirements in every project module
  (#762).** Root, `gen/` and other discovered Go modules upgrade before template
  changes; `--check` reports pin drift without running Go. Failed `go get` or
  `tidy` commands return an error, restore module files and print exact recovery
  commands instead of advancing `forge.yaml`. Workspace files and replacements
  are preserved.

- **A fresh project with a Next.js frontend passes its own npm vulnerability
  gate (#754).** Scaffolds require Vitest `^5.0.4`; Vitest 3 brought critical
  tinypool advisories and Vitest 4 crashes npm 10's installer. Next.js, Vite SPA,
  the dev web-runtime workspace root and web-runtime's own install now override
  only HyperDX recorder's exact `fflate` 0.7.4 pin to patched `^0.7.5`; npm does
  not apply overrides from a published dependency, so no web-runtime release is
  needed for scaffolds. `ci.vuln_scan.exemptions` now accepts npm GHSA ids with
  the same required reason and expiry, scope, stale and expired-entry rules as
  Go ids. The npm gate still fails on high/critical findings, reads npm's JSON
  report rather than its exit code, and fails closed on malformed output. A new
  Next.js frontend records a visible 90-day reviewed acceptance for the dev-only
  braces advisory, which has no fixed release.

- **Shipped skills fit Reliant's rendered delivery budget (#808).** The guard
  measures the production renderer with the longest shipped `reliant forge`
  prefix and reserves space for collapsed navigation and the completion footer
  inside the unchanged 24,000-byte limit. Start-here, deploy, DB, proto, CI and
  two migration guides now link to discoverable subskills for detailed teaching,
  leaving real room for growth without dropping their rules.

- **Cross-repo build sources no longer require sibling checkouts (#107).**
  `ShellBuild.source` and named Docker `build_contexts` accept `GitSource`
  pins through the frontend source cache and explicit local overrides. Shell
  source/cwd ambiguity and malformed pins fail rather than running in the
  project root; `forge doctor --verbose` distinguishes pins from filesystem
  references. The release-source check includes shell pins, and cache metadata
  no longer makes fetched checkouts appear dirty.

- **forge refuses to run npm in a frontend on a Node below its
  `engines.node`, and says which Node it needs.** The scaffolded frontends
  require Node `>=22.12` (vite 8, vitest 5). On Node 20, `npm install` there
  does not fail cleanly. npm 10.8 crashes resolving the tree with
  `npm error Cannot read properties of null (reading 'edgesOut')`, a message
  that names neither Node nor the floor. That is how
  `forge project new --frontend` broke in forge's own scaffold smoke test,
  which still ran Node 20. `forge project new`, `forge scaffold frontend` and
  the TypeScript step of `forge generate` now check the node on PATH against
  the frontend's `engines.node` first. They name both versions and the fix,
  and run no npm. They refuse only a range they can read (`>=`, `^`, a bare
  version, joined by `||`), and only when `node` is on PATH.
- **A web frontend's test toolchain resolves one vite: vitest 5, vite 8,
  `@vitejs/plugin-react` 6.** The Next.js scaffold left `vite` to vitest's
  dependency, so `vitest.config.ts` took `defineConfig` from vitest's vite and
  `react()` from whatever vite `@vitejs/plugin-react` found. In a dev build's
  bridged workspace those differed: web-runtime's vitest ^4.1 put vite 8 at
  the root, the plugin (4.x) resolved it there, and vitest 3 kept a vite 7 of
  its own, so `tsc --noEmit` and `next build` failed with TS2769 "Property
  'rolldownVersion' is missing" (red on main in
  `TestE2EFixtureCorpusFrontendBasePath`). The Next.js and Vite SPA scaffolds
  now declare `vite ^8.0.0`, `vitest ^5.0.0` and `@vitejs/plugin-react ^6.0.0`
  — the same three in both kinds, so a project with both hoists one vite — and
  `engines.node >=22.12`, the floor vite 8 and vitest 5 declare. vitest 4.1 is
  skipped on purpose: npm 10.x, which ships with Node 22, crashes installing
  it ("Cannot read properties of null (reading 'edgesOut')"). vitest 5 also
  drops the `tinypool` that a fresh project's `npm audit` reported as
  critical (#754): the scaffold's audit goes from 2 critical to none.
  **Migration:** `package.json` is yours once scaffolded, so a project
  adopts this by hand: in each Next.js or Vite SPA frontend set `vite`,
  `vitest` and `@vitejs/plugin-react` to the ranges above (add `vite` to a
  Next.js frontend's `devDependencies`), raise `engines.node` to `>=22.12`,
  run `npm install` and check that `npm ls vite` lists one version. See
  `migrations/v0.1.46` section 6.

- **A pooler rollout no longer fails statements or the pool's close.**
  On SIGTERM PgBouncer refuses every client that needs a server connection
  with `FATAL: server shutting down` (08P01) — before forwarding the
  statement — so every pooled client failed its next statement on each idle
  connection to the draining pod, although the other replica was serving.
  `serverkit.OpenDB`'s `pgx` pool now reports that refusal as
  `driver.ErrBadConn`, and database/sql runs the statement again on another
  connection; the error keeps PgBouncer's message if every replica refuses.
  Closing a connection the pooler already dropped
  (`tls: failed to send closeNotify alert (but connection was closed anyway): … broken pipe`)
  is no longer reported, so `OnShutdown`'s `DB.Close` stops logging an ERROR
  on every deploy. Other drivers open unchanged.
- **The migrator's directive scan no longer dominates integration tests.**
  `migratekit` scans every embedded migration for `forge:backward-compatible`,
  `forge:breaks-rollback` and `forge:adopts` on every start, and ran three
  regexes over every line of SQL to do it. On control-plane's 170 migrations
  (12k lines) that was 240ms a scan and 5.3s under `-race`, paid by every
  integration test that migrates a fresh database: whole packages
  (`deploystore`, `reconcilestore`) went past their 30-minute budget under
  load. Only `--` comment lines that mention `forge:` reach the regexes now:
  24ms a scan, 72ms under `-race`. What is read, and every line number, is
  unchanged.
- **A multi-word component's workload is named as a DNS label, so its env
  renders.** `forge scaffold worker engine_shadow` declared
  `name = "engine_shadow"` in `deploy/kcl/workloads.k`, and `fw.Workload`
  rejects that name: it becomes every object's name, so it must be an RFC-1123
  label. After that, no env rendered. `forge generate` reported this only as a
  failed k3d-ports step, and still exited 0. The same happened to a
  multi-word service or operator. Scaffold now declares
  `engine_shadow = fw.Workload { name = "engine-shadow" … }`: the KCL binding
  keeps the component's identifier, and `args` still selects the
  `engine_shadow` subcommand. Everything that matches a declared workload to a
  component now matches it in either spelling (`codegen.SameWorkload`). That
  covers scaffold's already-declared check, `forge scaffold crd --operator`,
  the component-drift lint, the dev env's API port key and `FindWorkload`
  (`forge doctor parity`). To fix a project scaffolded before this, rename
  the `name` field to its dashed form.
- **`forge lint --optional-deps-guard` no longer flags reading a map-typed
  optional dep.** Once deps-are-interfaces accepted a table of collaborators,
  reliant's trigger handler declared `// forge:optional-dep` fields
  `Access map[string]IntegrationAccess` and
  `Senders map[string]SenderDirectory`, and the guard flagged every
  `s.deps.Access[k]` as a nil dereference. Reading a nil map is safe in Go,
  so the guard now resolves each optional field's declared type: a map
  literal type, or a named map type declared in the package. Index reads,
  comma-ok reads, `len`, `range`, `delete` and methods on a named map type
  are not flagged. Two shapes still are, because they panic while the dep is
  nil. A write (`s.deps.M[k] = v`, `+=`, `++`) panics on a nil map. A deref of
  a looked-up element (`s.deps.M[k].Do()`, or `a := s.deps.M[k]; a.Do()`)
  panics on every key, because a nil map yields the zero element; this
  applies only when the element's zero value is nil. Such a deref is guarded
  by a nil check on the map, a nil check on the element, or a comma-ok read.
  A key missing from a wired map is not an optional-dep concern, and the fix
  hint points to the comma-ok read for it. Slices and arrays keep the plain
  rule: indexing one is a deref. Findings now carry a `Use`
  (`deref` / `map-write` / `map-element`), and each kind has its own message
  and fix hint.
- **`forge lint`'s format pre-pass formats to the project's own gate, so it
  never rewrites a file that gate accepts.** In reliant,
  `forge lint --quiet --scope internal/handlers/trigger --scope internal/grpc`
  regrouped the imports of six files under `internal/grpc` that the author
  never touched. reliant's `.golangci.yml` enables goimports with no
  `local-prefixes`, and its pre-commit `go fmt` accepted those files. The
  pre-pass applied goimports with the go.mod module as the local prefix
  regardless, which is the scaffolded config's setting and not reliant's. So
  the hook and lint disagreed on every later edit. The pre-pass now reads the
  golangci-lint config (v1 or v2, YAML, JSON or TOML) a run loads:

  - gofmt is always applied. It is Go's own formatting, and no gate rejects
    it.
  - Import grouping is applied only when the config enables goimports, and it
    uses exactly the `local-prefixes` the config declares (none declared,
    none applied).
  - When gci is enabled, gci owns grouping (golangci-lint `--fix` applies
    it), and the pre-pass leaves grouping alone.
  - With no goimports, no config, or a config that does not parse, imports
    are not regrouped.

  A scaffolded project is unchanged: its gate is goimports with the module
  as the prefix. Scoped auto-fix already touched only files under `--scope`.
  The files in the report were under `--scope internal/grpc`, so they were in
  scope; the pre-pass's standard was the bug. A test now pins the scope
  boundary too.

- **`forge lint --help` says that lint rewrites files.** The synopsis now
  reads "auto-fixes formatting in place first; --no-fix to only check". The
  long help says files are rewritten in place, only inside `--scope`, and
  never when the project's own formatter gate accepts them. `--quiet` and
  `--scope` each say that auto-fix still applies under them and that
  `--no-fix` stops it.
- **A pin run as `go run .../cmd/forge@<pin>` under `FORGE_NO_HOOKS=1`
  repairs the merge driver.** reliant's `scripts/pin-forge.sh` runs exactly
  that. After a pin, the clone's `merge.forge-generated.driver` still named
  the previous pin's binary until someone ran the new forge from a real path.
  Two things stopped the repair (#785). First, `FORGE_NO_GIT_HOOKS` /
  `FORGE_NO_HOOKS` skipped the driver as well as `core.hooksPath`. Second, a
  `go run` build is ephemeral, so it was never written as the driver.
  - The hooks opt-out is now about hooks only. The driver is local git
    config, not a hook, and `FORGE_NO_MERGE_DRIVER=1` is its one opt-out.
    **Breaking:** a test that runs forge against a developer's checkout and
    set only `FORGE_NO_GIT_HOOKS` to keep forge out of its git config must
    also set `FORGE_NO_MERGE_DRIVER=1`.
  - A `go run` build of the pinned forge installs a durable copy of itself at
    `<user cache>/forge/merge-driver/<identity>/<name>` and names that. It is
    a hard link where the filesystem allows one, otherwise a copy. It is
    written once per identity and reused after that. The copies of the three
    most recently used identities are kept. A driver that named an evicted
    copy is unusable, so the next forge command repairs it. A forge that is
    not the pin never copies itself. Test binaries and builds under the temp
    directory are still never written.
  - `go run` builds are recognized by their shape: `<tmp>/go-build*/…`, or
    the build cache's `<2 hex>/<64 hex>-d/<name>` executable store. The
    location of `GOCACHE` is not used, because `go env -w` can move it
    without the environment showing it.
- **`forge generate` reports a mock only when its bytes changed.** Every run
  printed `✅ Updated internal/handlers/mocks/<svc>_mock_gen.go` for every
  service, and `✅ Generated mock + middleware for internal/<pkg>/` for every
  contract package. A re-run that changed nothing still printed them, and on
  forge itself one changed `mock_gen.go` came with eight such lines. The
  closing summary was already right. Now each line appears only when the file
  changed. An unchanged file is a `--verbose` line (`… unchanged`). The
  contract-package count reads `(N changed)`. The write chokepoint gained
  `checksums.WriteGeneratedFileOutcome`, which reports whether a write changed
  the file's bytes. `codegen.GenerateMock` returns a `MockResult` (wrote,
  changed, or why it was skipped) instead of a bool.
- **serverkit drains h2c requests on shutdown.** serverkit served h2c through
  x/net's `h2c.NewHandler`, and that handler hijacks each connection.
  `http.Server.Shutdown` does not track a hijacked connection, so Run's
  graceful drain returned in about 20ms while every h2c request was still
  running. A rolling deploy behind an h2c load balancer therefore cut every
  in-flight Connect and gRPC call. HTTP/1.1 drained correctly. The listener
  now uses net/http's own h2c (`http.Server.Protocols` with
  `UnencryptedHTTP2`; x/net deprecated `h2c.NewHandler` for this reason).
  Shutdown now sends GOAWAY to an h2c connection and waits for its streams,
  as it does over TLS. Native h2c accepts prior knowledge, which is what
  Connect, gRPC and load balancers send. An HTTP/1.1 `Upgrade: h2c` request
  is now served as HTTP/1.1.

- **Flag synopses name a value, not a quoted example.** pflag treats the first
  back-quoted span of a flag's usage as the name of its value. So
  `forge db migration new --help` printed
  `--backward-compatible -- forge:backward-compatible — <why>`. Twelve other
  flags had the same problem, among them `--option`, `--release`, `--tag`,
  `--timeout`, `--harness`, `--routes`, `--token` and `--from`. Boolean flags
  showed a value they do not take: `--push`, `--no-wait`, `--no-build`,
  `--background`, `--no-generate`, `--no-install`, `--no-seed` and
  `--guarded-fields`. Those usages now quote with `'…'`. The two migration
  flags name their value `why`. A test walks every command and fails on any
  value name with a space, and on any value name for a flag that takes no
  value.
- **`forge lint --migration-safety` closes with advice for the findings it
  printed.** After a `migration-compat-undeclared`, `-reason` or `-conflict`
  finding, the closing line said to rewrite "the destructive migration" or add
  `-- forge:allow-destructive`, and that settles none of them. Each
  compatibility rule now has its own fix. A batch that spans rules names the
  hatch of each rule present, and of no rule that is absent.
- **`WithPlaceholderDeps` says when its stand-in is not inert.** It was
  documented as a "never-initialised stand-in", but for a generated config
  message `new(T)` is a valid, empty config that the service runs on. In
  reliant's model endpoints, that means self-hosted, with the permissive
  network policy. No value of a config message can be told apart from real
  configuration. So the harness doc, `testkit.Placeholder` and the api skill
  now say this, and tell you to supply the config a row means through
  `With<Svc>Deps`.
- **A failed `forge generate` step makes the run exit non-zero.** A step that
  fails without stopping the run (the ORM refusing a name `internal/db`
  already declares, a frontend page or hooks step, goimports) let the
  remaining steps run and then exited 0 under "1 step(s) FAILED". Agents,
  scripts and CI read exit 0 as success, so `forge ci verify-generated`,
  `generate --check` and every scripted `forge generate` certified a tree
  that was missing the failed step's output. The run still goes on past the
  failure, keeps what the other steps wrote, says which dependents it skipped
  and names the failed steps under the completion line, and now exits 1.
  `--strict` still stops at the first failed step. `--watch` keeps watching
  after such a run. `forge env up` and `forge build` refuse to build on it, as
  they do when generate aborts (`--no-generate` skips the refresh).
  `forge scaffold service` keeps the services it wrote instead of rolling them
  back, because the run's writes were generated from them, and then fails.
  `forge project rescaffold` re-creates every path before it fails.
- **`forgeconv-deps-are-interfaces` accepts a map or slice of interfaces, and
  says where the seam goes when a dep is only handed on.** Reliant's trigger
  handler has two Deps fields, `map[string]IntegrationAccess` and
  `map[string]SenderDirectory`, which key one interface per integration. Both
  were flagged, so the lane had to invent a one-method lookup interface and an
  adapter type per map. A slice, array or map whose elements are interfaces or
  funcs is a table of collaborators. Each element is already a seam, and the
  zero value is inert: a lookup in a nil map answers `ok=false`. Such a field
  now passes, while a table of concrete values (`map[string]*store.Repo`)
  still fails. When the rule fires on a concrete dep and the package never
  calls a method on it, the finding now names the seam with `file:line`. That
  covers two cases. The package only hands the dep to another call: reliant's
  catalog passed `*tools.ToolsFactory` to `toolDef.Factory(…)` and, through a
  local variable, to `def.Factory(…)`. Or it only calls a func-typed field of
  the dep. In both cases the generic "name the methods you call" remedy had
  nothing to name.
- **`forge generate` reports what it wrote, and a failed step's dependents
  say they were skipped.** On reliant main a run printed "⚠️ Warning: ORM
  generation failed", then "✅ Generated internal/db/ (2 entity ORM files)",
  "✅ Generated handlers/message CRUD wiring" and "✅ Generated
  …/handlers_crud_test.go" — none of which existed. The ORM line printed after
  the swallowed failure; the CRUD lines printed after calls that returned early
  having written nothing (every CRUD rpc hand-written, or the scaffold-once test
  already born). Now: a failed ORM step prints no success line; the CRUD step
  after it reports itself skipped, with the reason, and writes nothing; each
  CRUD line reports what its call did
  (`⏭️ handlers/<svc>: no CRUD wiring written — every CRUD rpc (GetMessage) is implemented by hand`);
  and the completion line is followed by the steps that failed as warnings. (The ORM
  failure itself is correct there: reliant's `internal/db` declares `Message`
  and `ModelEndpoint`, which forge's ORM would redeclare.)
- **`forge project shapes` diffs declared rpcs against handlers.** A handler
  line carried only the method name (`SendMessage`), so `--grep ChatService`
  dropped every handler and `--grep Chat` pulled in unrelated methods; and
  `--kind handler` listed every method on a handler package's `*Service` —
  helpers, `Name`, `Register` — as a handler (39 for reliant's settings
  service, which has 33 rpcs). A handler line is now named like the rpc it
  serves (`SettingsService.GetSettings`), resolved the way `generate` resolves
  the package's service, and only methods that ARE an rpc of that service are
  listed; a package no declared service resolves to keeps its exported methods,
  marked `no declared service`. New: `--service <Name>` keeps one service's
  rpcs and handlers, and `--unimplemented` lists each declared rpc of a
  forge-managed service with no handler method or only forge's unwired stub.
  Streaming rpcs (`returns (stream X)`) were missing from the rpc list
  altogether, and are listed.
- **The generated-file merge driver merges only as the forge the project
  pins.** The driver command in `.git/config` named whichever forge binary
  first installed it, and a forge that found a usable command left it alone,
  so a clone kept merging with a forge several pins old: reliant's named
  `~/.cache/fm-forge-bin/v0.1.45-…6f9811cb/forge`, and a cherry-pick warned
  that it was not the pinned forge, then merged with it anyway. Now, at merge
  time, a driver that is not the forge `forge.yaml` pins hands the merge to the
  pinned forge when one has run in this clone (every forge command run by the
  pinned forge records its driver command under
  `forge-merge-driver.<identity>.command`), and otherwise merges as git does
  with no driver — a plain three-way merge, a normal conflict where the sides
  overlap — and says why. Any command run by the pinned forge
  (`forge generate` after a pin bump) points the driver at itself; a forge that
  is not the pin never replaces a working driver.
- **The ORM name-collision refusal names the rpcs you declared.** Advising how
  to keep a table off forge's ORM, it listed the CRUD quintet the entity's
  name implies —
  `CreateMessage, GetMessage, UpdateMessage, DeleteMessage, ListMessages` on
  reliant — whatever the project declared. It now lists the declared, unmarked
  rpcs that make the table an entity, each with its `file:line`
  (`MessageService.GetMessage (proto/reliant/v1/message.proto:14)`,
  `ChatService.ListMessages (proto/reliant/v1/chat.proto:221)`), by the same
  rule that decides what is an entity. The refusal is now a typed
  `*generator.ORMCollisionError`.

- **`forgeconv-no-handler-error-mapping` fires only on sentinels mapped to
  connect errors.** The body-shape signal counted every `errors.Is` /
  `errors.As` in a function and fired when the function also built a
  `connect.NewError` anywhere, so a handler that switches on sentinels to
  choose a RESPONSE status — reliant's `PollCopilotDeviceAuth` maps Copilot
  device-flow errors to PENDING / EXPIRED / DENIED and builds connect errors
  only for a missing argument and a failed save — was reported as a
  hand-rolled mapper. A sentinel now counts only when the `case` (or `if`)
  arm it selects produces a connect error: it returns a `connect.NewError` as
  its error, returns a `connect.Code…`, or assigns one in a function that
  builds the error from it. Those last two spellings (a code mapper; a switch
  that picks the code for one `NewError` after it) are now caught as well.
- **Replicas waiting for the migration run lock no longer deadlock a
  `CREATE INDEX CONCURRENTLY`.** migratekit's waiters blocked inside `SELECT
pg_advisory_lock(…)`, a statement that holds a snapshot until the lock is
  free. A concurrent index build waits for every older snapshot to end, so the
  build waited on the waiters while they waited on the run lock its session
  held, and postgres killed one side: a waiter (`take the migration run lock:
… deadlock detected (40P01)`, failing every replica's boot but one), or the
  build, leaving the schema dirty and the index INVALID. Reliant measured it
  with four replicas booting together, every trial. Every session-level lock
  migratekit takes (the run lock, and the record locks held across a
  golang-migrate write) now polls `pg_try_advisory_lock`, 10ms backing off to
  1s, holding nothing between attempts, through every entry point (`Apply`,
  `AutoMigrate`, `Open`, `Up`, `Force`) and on the run's one session, so a
  session-mode PgBouncer sees the same thing. The wait ends with the caller's
  context (`Apply`; `Open`/`Up`/`Force` take none and wait for the running
  migration as before). A `CREATE INDEX CONCURRENTLY` still has to be its
  migration file's only statement.

- **An interface that embeds another package's interface keeps its embedded
  methods in every generated double.** The handler test harness, the contract
  mock (`mock_gen.go`) and the observe decorator (`middleware_gen.go`) read
  interfaces from syntax and skipped every `pkg.Iface` embed, so a stub or
  mock had none of its methods and did not compile. reliant's
  `inbox.Repository` embeds `worktreesweep.StorageStore` (which embeds
  `worktreesweep.Store`), and `forge generate` failed its validate with
  `*StubRepo does not implement Repository (missing method
AdoptWorktreeDaemon)`; a contract `Service` embedding `io.Closer` produced a
  mock failing its own `var _ Service` check. A cross-package embed is now
  read from the type-checked package, so its embeds at any depth come with it;
  the predeclared `error` contributes `Error() string`, and a method reached
  through two embeds is declared once. The harness imports the packages the
  embedded signatures name under the embedding file's own aliases. When an
  embed cannot be read (its package does not type-check, or it has an
  unexported method), the harness no longer emits a stub that cannot compile:
  the Deps field is left to the test, with a TODO naming the embed.
- **A package directive means the same thing whichever file declares it.**
  `forge lint` read a package's `//forge:exclude-contract` (and
  `//forge:not-a-component`) from the first reasoned marker by file name and
  honoured only the `forge:lint-disable` allowances above that one marker, so
  the package's answer depended on file order: when reliant moved
  `approval.go`, which held the outbound-io allowance, out of
  `internal/grpc/services`, `connection.go`'s marker became the declaration
  and the package was refused although nothing about it had changed. A
  directive now applies to the whole package from any file, and a package
  that repeats one must repeat it identically (reason and allowances). Two
  declarations that disagree — different reasons, a bare marker beside a
  reasoned one, an allowance on one and not the other — are refused by the
  new `forge-exclude-contract-conflict` / `forge-not-a-component-conflict`,
  naming both `file:line`s. **Upgrading:** a package whose markers disagree
  now fails `forge lint`; keep one declaration, in the package's `doc.go`,
  which the docs and remediation text now recommend.

- **A web frontend's dev loop works from any origin, not just localhost.**
  `forge env up` handed the dev server the API's URL,
  `http://localhost:<api port>`, and the browser called it directly. Opened
  through a Reliant workspace preview URL
  (`https://<port>-<id>.workspaces.reliantapi.com`), a tunnel or a LAN IP,
  that is the viewer's own machine, so sign-in and every RPC failed (and
  Private Network Access blocks it regardless). Under the dev server the
  browser now calls `<origin><basePath>/_api/*`, and `next.config.ts`
  rewrites it to the API (`vite.config.ts` proxies it), the same pattern as
  `/_otel`. The upstream is the `NEXT_PUBLIC_API_URL` / `VITE_API_URL`
  `forge env up` already injects, so an explicit value from your shell or
  KCL still wins. The session cookie becomes first-party to the page's host,
  and CORS is not involved in dev. A new scaffold-once `src/lib/api-base.ts`
  makes the choice for both `src/lib/connect.ts` and
  `src/lib/auth/native-login.ts`: the dev proxy under the dev server, the
  runtime `config.js` `API_URL` in every build, exactly as before. Opt out
  with `FORGE_DEV_API_PROXY=off` on the dev server. `next dev` also refused
  its HMR socket and dev resources to any non-localhost page, which then
  rendered but never hydrated; `next.config.ts` now sets `allowedDevOrigins`
  to the Reliant preview host (`RELIANT_PREVIEW_URL_TEMPLATE` + `PORT`), the
  machine's own IPv4 addresses and `FORGE_DEV_ALLOWED_ORIGINS`
  (`vite.config.ts`: `server.allowedHosts`). `forge lint`'s
  `forgeconv-frontend-process-env` treats `FORGE_DEV_API_PROXY` like
  `NODE_ENV`. Expo is unchanged. **Migration:** the four files are
  scaffold-once, so existing projects merge by hand:
  `forge project rescaffold` the new `src/lib/api-base.ts` (and its test),
  then add the rewrite and `allowedDevOrigins` to `next.config.ts` and route
  `connect.ts` and `native-login.ts` through `apiBase()`. No generated file
  changes. See `migrations/v0.1.46/dev-api-proxy`.
- **`forge generate` no longer fails after a composed package is marked
  `//forge:external-component` (#747).** compose.go's reconciler drops a
  `<pkg>.Deps{…}` key whose field the Deps struct no longer declares, but it
  only checked packages still in the discovered component set. Marking a
  composed package external (or `//forge:not-a-component`, or excluding it)
  took it out of that set while compose.go, which is yours and only ever
  added to, kept constructing it, so removing one of its Deps fields left a
  key naming nothing:
  `unknown field BaseURL in struct literal of type alpaca.Deps`, then a rollback, on every generate. The drop now covers every
  project package compose.go constructs, with the same guards (keys only, a
  proven Deps struct, the alias resolved through the file's own import, a
  gofmt check). Generate also warns when compose.go still constructs a
  package whose marker now takes it out of the server's composition, and says
  what to delete; it never deletes that code itself.
- **Generated test helpers build the config production loads (#749).**
  `defaultTestConfig` in every `helpers_gen_test.go` returned
  `&config.Config{}`, so a nested config block was nil and every proto
  `default_value` behind it read as zero: handler tests ran against a config
  no process ever has (a project's hard-rule limits all read 0). pkg/config
  now generates `config.Defaults()`, the config `Load` yields when no file,
  environment variable or flag is set: proto defaults applied, nested blocks
  allocated, sensitive fields empty. It reads nothing from the process, and
  the harness defaults to it. The library side is the new
  `forgeconfig.DefaultsInto` / `DefaultsTyped`, the same defaults layer
  `LoadInto` starts from rather than a second copy of it. A component whose
  config package declares no `Defaults()` (a hand-written one, a CLI's stub)
  keeps the zero value.

- **A release commit's E2E Scaffold waits out the proxy's negative cache.**
  `release-forge.sh` checks that the version was never published by asking
  proxy.golang.org for it moments before tagging, and the proxy caches that
  404 for up to 30 minutes. `wait-for-go-proxy.sh` gave up after 10, so both
  the release's own wait and E2E Scaffold on the release commit timed out
  (v0.1.45: gate 02:06Z, push 02:07:45Z, served 02:37Z). The default window
  is now 35 minutes. Non-release commits are unaffected: the pinned version
  is already served and the probe returns at once.

- **API keys work in a scaffolded project (#746).** The README called them a
  first-class credential, but a scaffold had no working path for one. The
  generated `credentialFrom` read only `Authorization: Bearer` and the session
  cookie. The `auth/api-keys` skill said to pass `Provider: "both"` to a
  `SetupAuth` that returned a bare `func(token string)`. And `serve.go` ran
  `SetupAuth` before `app.OpenInfra`, so a key validator had no database
  handle (the project that found this opened a second pool). Now:

  - `forge/pkg/auth.Authenticator` (`NewAuthenticator`, `UseKeyValidator`,
    `Authenticate`) routes a credential by its shape. `fk_…`
    (`apikey.KeyPrefix`) goes to a key validator installed after
    construction, with the request context, and anything else goes to the JWT
    validator. It fails closed: keys disabled, a malformed key (rejected
    before the store is read), a rejected key (`ErrInvalidAPIKey`; the
    validator's own error stays server-side as `svcerr.Cause`), or no claims.
    `auth.KeyValidatorFunc` adapts a closure.
  - `forge/pkg/authn.Policy.ValidateContext` hands the validator the request
    context. Set exactly one of `Validate` and `ValidateContext`.
  - **Behavior change:** `pkg/authn` now rejects a validator that returns
    neither claims nor an error. Such a request used to reach the handler with
    no claims, so an `auth_required` rpc whose handler never calls `GetUser`
    (every CRUD shim) served it.
  - The scaffold. `pkg/middleware/middleware.go` declares
    `APIKeyHeader = "X-API-Key"`, and `credentialFrom` reads a Bearer header,
    else `X-API-Key`, else the cookie: one credential per request, with no
    fallback. `AuthDeps.Validate` takes the request context.
    `internal/app/auth.go`'s `SetupAuth` returns `*auth.Authenticator`, and a
    new `APIKeyValidator(*Infra)` seam returns the key validator (`nil`
    leaves keys disabled). `serve.go` installs it right after
    `app.OpenInfra`, on the pool the handlers use.

  Existing projects own `serve.go` and `internal/app/auth.go`.
  `forge project upgrade` refreshes `pkg/middleware/middleware.go` only while
  it is unedited, and the refreshed file does not compile against an old
  `serve.go`. See `migrations/v0.1.46`.

- **A rotated `OTEL_EXPORTER_OTLP_HEADERS_FILE` is noticed by its content.**
  The headers file was re-read only when its identity, size or mtime moved. On
  Windows `os.SameFile` resolves a stat'ed path when it is called, so it
  compared the current file with itself, and on any OS a same-size rewrite
  inside one filesystem clock tick kept its mtime: a renewed token of the same
  length could be missed until the next change. Each recheck now reads the
  file (a few hundred bytes, once per 5s per process) and re-parses it when
  the bytes differ. `TestHeadersFileIsReReadOnlyWhenItChanges` failed on the
  Windows runner for this reason.

- **Debug builds keep absolute source paths when `-trimpath` is the toolchain
  default.** The Reliant workspace image sets `GOFLAGS=-trimpath` in
  `$GOROOT/go.env` so worktrees share the build cache. A trimmed binary
  records module-relative source paths, and delve sets breakpoints by absolute
  path, so `forge debug break` reported "could not find file" and IDE
  breakpoints never bound. `forge debug start`, `forge build --debug` (the
  `delve` host runner's binary), the scaffolded `.air-debug.toml` and the
  scaffolded VS Code launch configs now pass `-trimpath=false`, which a command
  line flag wins over GOFLAGS. Existing projects' `.air-debug.toml` and
  `.vscode/launch.json` are theirs: add `-trimpath=false` to the debug build
  there by hand.
- **forge's own tests pass under `-trimpath`.** Ten test files found the
  repository root or testdata from `runtime.Caller`, which under `-trimpath`
  names a module-relative path that is not on disk; they now resolve against
  the package directory `go test` runs in. `internal/trimpathguard` fails on
  any new `runtime.Caller` whose file result is kept.

- **`forge db migration new` quotes the previous migration's SQL, not its
  header.** The PREVIOUS MIGRATION section commented out the whole previous
  file, including the context header forge had generated into it, which
  quoted the migration before that, and so on: every header nested one level
  deeper than the last. The section now quotes only what follows the previous
  file's `-- Write your migration SQL below:` line (#745). A migration with no
  such line (hand-written or imported) is still quoted in full, and one with
  nothing below the line reads `(no SQL)`.

- **A fresh checkout no longer regenerates a committed, current `gen/` before
  every build.** The build's staleness check compared modification times.
  git writes `gen/` before `proto/` (index order), so on every clone the
  protos were the newer files, and every CI job and new worktree ran the
  whole generate pipeline first. That pipeline needs the codegen toolchain,
  refuses an unpinned forge, and downloads embedded postgres; control-plane's
  k3d smoke test died on a Maven Central 429 during it. When
  `gen/forge_descriptor.json` carries a `source_hash`, staleness is now
  decided by content: the same digest `loadDescriptor` already uses to refuse
  a stale descriptor. Only an unstamped tree still falls back to mtimes.

- **`forgeconv-deps-are-interfaces` judges a generic dep by its
  declaration.** A Deps field typed with an instantiated generic interface
  (`streaming.UpdateHub[db.UserUpdate]`) was refused as "concrete type
  `*ast.IndexExpr`" — wrong about the type, and naming a Go AST node instead
  of it. An instantiation (`pkg.T[A]`, `pkg.T[A, B]`, same-package `T[A]`)
  is now classified as the generic type it instantiates, so a generic
  interface is silent and a generic struct still fires; a pointer to an
  instantiation still fires as any pointer does. Findings render the type as
  source (`*hub.Broker[Event]`), never as an AST node name.

- **Schema-qualified and quoted table names read as the table, everywhere
  forge reads migration DDL as text.** pg_dump writes every table qualified
  (`CREATE TABLE public.tasks`), and `forge project shapes --kind table`
  named each one `public`. The same short pattern was spelled separately in
  `forge map`, the migration-context reader behind entity births, the
  read-only-fields and column-markers lints, and the unscoped_auth audit
  (its `forge:owner` reader and its handler-SQL table scan); some read the
  schema as the table, others missed `"public"."tasks"` and `public."Tasks"`
  outright, so a `forge:owner` or `forge:fill` declared on a quoted name went
  unseen. They now share one identifier grammar (`internal/sqlident`): one to
  three dot-separated parts, each unquoted (folded to lower case, as postgres
  folds it) or double-quoted (kept verbatim, `""` for a quote). `shapes`
  reports the schema as `schema=<name>` detail.
- **`forge generate`'s "N changed" counts every write.** Agents read the
  completion line as the fixed-point check, and it counted only writes made
  through forge's journaled writers. It printed "0 changed" while the run
  rewrote `.forge/scaffolded.json` (P3b friction F17), it never counted
  `.forge/hashes.json` or `.forge/disowned.json` because they were saved after
  the line printed, and a retired generated file counted as nothing. The line
  is now checked against the pre-run fingerprint of the tree that generate
  already takes (now also under `--no-revert`), and that fingerprint keeps
  the committed `.forge/` state files instead of skipping `.forge/` whole.
  Any file whose bytes changed is counted, whatever wrote it. The state files
  are saved before the line prints, and removals show as `N removed`. A
  changed file outside `.forge/` that no forge writer recorded is named on
  its own line, because it was written by a step directly or by another
  process.
- **A structural change no longer switches features on silently, and
  forge.yaml can switch them off.** Features derive from the tree. The first
  `internal/handlers/` a CLI-shaped project grows (reliant adopting forge's
  handler model one service at a time) derives the project to service-kind
  and turns `observability` and `hot_reload` on. That happened with no line in
  the output, and the next generate wrote `deploy/observability/**`. The
  `features:` block was refused, so nothing could turn them back off (P3b
  friction F15).

  - `features:` in forge.yaml now pins any feature on or off, whatever the
    tree derives, for example `features: {observability: false}`. A pin is
    never normalized away on write, so no later change to the tree overrides
    it.
  - A derived feature whose requirement is pinned off follows it off (ingress
    with deploy, orm with codegen). A pinned feature whose requirement is off
    fails the load, naming both.
  - `orm` has no key: `//forge:no-orm` in internal/db stays its one switch,
    and `features.orm` is refused with that pointer.
  - The observability dashboards gate on the feature alone, no longer also on
    the kind, so a pin reaches them.
  - The first time a derived observability writes `deploy/observability/`,
    generate says what turned it on and how to pin it off.
  - The prerequisites audit is n/a for a project with no deploy tree, rather
    than a warning about dev KCL it never had.
  - `forge project features` says when a feature is pinned.
  - `forge project new --disable <feature>` pins the feature off in the
    forge.yaml it writes, so the switch outlives the scaffold.
  - The deploy skill documents pinning. Its pod-priority section moved to a
    new `deploy/pod-priority` sub-skill so the skill stays under the
    24,000-byte load cap.

  Kind itself stays derived from the tree. A declared `kind:` would be a mode
  whose consequences pins already reach one by one, and it would contradict
  the tree. A `kind: cli` project with handlers would have handler codegen
  running while `forge scaffold` refused it.

- **Two branches that each add a service merge or rebase without a person
  resolving forge's files.** Every such branch changes the same files: the
  birth ledger, `.forge/hashes.json`, the descriptor, the aggregated
  dashboard spec, alert defaults and saved searches, and the generated
  service mounts. In the P3b pilot's 33 parallel lanes each one conflicted on
  every rebase (F16). The `forge-generated` merge driver now settles them:

  - `.forge/scaffolded.json`, `hashes.json` and `disowned.json` merge key by
    key (`checksums.MergeStateFile`) and are rendered exactly as forge writes
    them.
  - A generated file whose line merge still conflicts, when both sides are
    forge's verifiable renders, keeps this side's render. The next
    `forge generate` renders both sides' inputs over it. A comment-incapable
    output (JSON) keeps this side's render whenever both sides changed it,
    because its certifying hash is this side's. A hand-edited side keeps the
    conflict.
  - Every forge command now wires the driver into the clone: the driver
    command goes in `.git/config` and the attributes routing forge's files
    in `info/attributes`, scoped to the project's directory. A project
    adopted in place, which never got forge's `.gitattributes` (reliant), is
    covered without editing a file it owns. The command names the binary by
    absolute path, because a bare `forge` resolved on PATH at merge time to
    nothing or to another version. It never names an ephemeral binary
    (`go run`, a test build, anything under the temp directory), and it
    leaves an existing `%P` command alone while its binary exists, so
    worktrees on different forge builds do not keep rewriting the shared
    config. `FORGE_NO_MERGE_DRIVER=1` skips the driver alone.
    `FORGE_NO_GIT_HOOKS=1` (or `FORGE_NO_HOOKS`) still keeps forge out of the
    clone's git configuration altogether, driver included.
  - The scaffolded `.gitattributes` names the new routes too.

  One file can still conflict: a forge project's own `internal/app/compose.go`,
  where `forge generate` injects each component. Take either side and run
  `forge generate`, which re-injects the other side's component.

- **A service adopted into a project without typed config compiles, and a
  failed generate names what is missing.** Before, the handler scaffold
  imported `<module>/pkg/config` and required `Deps.Config` in every project,
  even one with no config protos and no `pkg/config` (reliant, adopting
  services in place). `go mod tidy` then failed, generate rolled back, and
  the error said "fix go.mod or go.sum" (P3b friction F13).

  - `service.go` imports and wires `Config` only when the project has typed
    config: config protos under `proto/config`, or a `pkg/config` that
    declares `Config`. The harness already followed `Deps.Config` (#702). A
    project without typed config gets no `pkg/config` placeholder, because
    an empty `Config` would be a value every caller had to construct and pass
    while it configured nothing.
  - The config loader runs only when `proto/config` holds a `.proto`. A CLI
    scaffold leaves an empty `proto/config/v1`, and the loader used to
    replace the CLI's `pkg/config` stub with one importing `gen/config/v1`,
    which nothing generates. That broke the first generate after a CLI
    project gained a service.
  - A failed `go mod tidy` reads go's own report and names each unresolved
    import. An import inside the project's module is named as a package
    that does not exist, which no go.mod or go.sum change can fix, with a
    hint for `pkg/config` and `gen/`. An external one is named as a
    dependency that cannot be resolved. The go.mod advice stays only for a
    failure that names no import, and the error no longer repeats its own
    prefix.
  - When the generated test harness fails to compile because the project's
    own `pkg/middleware` has no `ContextWithClaims` (P3b F14), the error
    names that seam and the one function to add. It no longer calls the
    failure a forge codegen bug.

- **The test harness's auto-stubs refuse an unprogrammed call instead of
  answering `(nil, nil)`, and a test can program them.** The harness stubs
  every required interface-typed Deps field so `NewTest<Svc>(t)` constructs.
  Each stubbed method returning `(*T, error)` returned `(nil, nil)`, which a
  handler reads as "found" and dereferences, so a test could not reach a
  not-found or failure branch through the stub; reliant's P3b lanes hand-wrote
  fakes instead. A stub now has the shape of a contract mock: it is exported as
  `Stub<Field>` (`StubRepo` for `Deps.Repo`; it was `stub<Pkg><Field>`), has a
  `<Method>Func` field per method and embeds `contractkit.Recorder`. Every
  unprogrammed method whose last result is `error` returns
  `testkit.StubNotConfigured`, which applied only to error-only methods before;
  its message now leads with `<Stub>.<Method>Func not set`, the same
  fingerprint as `contractkit.MockNotSet`. A method with no error result still
  returns its zero values. Program one with
  `WithXDeps(Deps{Repo: &StubRepo{GetChatFunc: ...}})`. A test that called
  through an unprogrammed stub and relied on the zero answer now gets the
  error, which names the method to program.
- **A handler whose Deps require something the test harness cannot build
  gets scaffolded tests that pass as written.** The harness fills Logger,
  Config, an `orm.Context` DB, Clock and IDGen, and stubs interfaces; a
  required `*sql.DB` (reliant's account handler), any other pointer, map,
  slice or channel, or a func with no framework default stayed nil, so
  `NewTest<Svc>(t)` died in `validateDeps` with "Deps.SQL is required". That
  included every test forge scaffolded beside the handler, which could not
  pass without an edit. Now:
  - the harness has a `WithPlaceholderDeps()` option that fills each such
    field the test left nil with a never-initialised stand-in
    (`testkit.Placeholder`): `new(T)` for a pointer, an empty map or slice,
    an unbuffered channel, a func that panics naming the field. It is for
    rows that never reach the dependency;
  - the scaffolded per-RPC tests and CRUD lifecycle test of such a service
    pass it, with a comment naming the fields, so they pass as written;
  - a construction failure appends which of those fields are still nil, and
    both remedies: `With<Svc>Deps(Deps{...})`, or `WithPlaceholderDeps()`
    (`testkit.UnfilledDepsHint`). Optional deps are never touched.
- **Forge's own outputs under a stale record no longer block the next
  `forge generate`.** A generate killed during "Validating generated code"
  had already rewritten three observability dashboards, but saves
  `.forge/hashes.json` only at the end of a run, so the next generate
  refused all three as hand-edited Tier-1 files. A merge that takes one
  side's generated file and the other side's ledger (or merges a stamped
  file's body under one side's marker) did the same. The stomp guard now
  quarantines the drift it finds instead of failing: each drifted file's
  write goes to a side render, the emitters run, and a new step, "Tier-1
  file-stomp guard: compare drift with fresh renders", runs after them and
  before validation. A file whose bytes are this run's render (modulo the
  marker, and canonical formatting for Go) is re-recorded silently — a
  stamped file restamped, a JSON output's `hashes.json` entry rewritten.
  Anything else is a hand-edit, reported as before (mid-merge wording
  included), and the run's writes roll back. A run with a genuine hand-edit
  now renders before it reports. A path an emitter targeted this run is no
  longer listed by the stale-artifact sweep. Every `--steps` preset that
  keeps the guard keeps the new step, and the driver appends it to a plan
  that does not.
- **Scaffolded names and streaming tests.** Three things every reliant P3b
  lane hit:
  - An auto-stub no longer carries the package name at all: it is
    `Stub<Field>` (`StubRepo`), so a handler package `tool_call` no longer
    produces `stubTool_callRepo`.
  - A server- or client-streaming rpc's scaffolded test is a real test. It
    drives the stub through `NewTest<Svc>Server`'s typed client (a stream
    cannot be called in process) and asserts `tdd.AssertScaffoldStub`, so it
    passes as written and goes red when the rpc is implemented. It used to be
    a TODO under the unary test's `tdd.RunRPCCases` header. A bidi rpc's file
    has its own header saying why forge writes no case: the harness serves
    HTTP/1.1, and connect-go carries a bidi stream only over HTTP/2.
  - `forge generate`'s progress line names
    `internal/handlers/mocks/<svc>_mock_gen.go`, the file it writes, not
    `<svc>_mock.go`. Both now read `codegen.MockRelPath`.
- **Scaffolded packages, workers and webhook tests name a config only when
  there is one.** `service.go` takes `Config` only in a project with typed
  config (config protos, or a `pkg/config` declaring `Config`); the package
  (default, client, eventbus), worker (poll and cron) and webhook-test
  templates still imported `<module>/pkg/config` unconditionally, so in a
  project adopted in place, reliant's, each failed `go mod tidy` and rolled
  generate back. Packages and workers now follow the same rule
  (`codegen.ProjectHasTypedConfig`). A webhook test builds an existing
  service's Deps, so it follows that Deps instead: it passes a `Config` only
  when the service takes one, imported from the package the service names.
- **A failed `forge generate` that changed no Go file no longer builds the
  project to report on its rollback.** After reverting a failed run, generate
  ran `go build ./...` over the restored tree to say whether it compiles. It
  did that on every rollback, so a run that failed a pre-flight check after
  rewriting only `forge.yaml` spent about 9 minutes on reliant building Go
  sources that were byte-for-byte the ones the user started with. The check
  now runs only when the run changed a Go build input: a `.go` file, cgo or
  assembly source, `go.mod`/`go.sum`/`go.work`, or anything under `vendor/`.
  A rewrite with identical bytes is not a change; a Go file changed outside
  the rollback journal still counts, and so does any run whose pre-run
  fingerprint could not be taken. When it skips, the report says the run
  changed no Go file, so there was nothing to recompile, instead of claiming
  the tree compiles.
- **`forge project migrate import --from goose` splits a NO TRANSACTION file
  into one migration per statement.** It used to write the file whole under an
  `-- x-no-tx-wrap: true` header, which nothing reads: golang-migrate has no
  no-transaction mode and sends a file as one multi-statement query, which
  postgres runs as one implicit transaction. So reliant's goose files holding
  several `CREATE INDEX CONCURRENTLY` statements failed `migrate up` with
  SQLSTATE 25001 and left the schema dirty, as would an `ALTER TYPE … ADD
VALUE` followed by a row using the value (55P04). Each statement now becomes
  its own migration (`<name>_part1`, `_part2`, …), cut where goose cuts them —
  a line ending in `;`, or a `StatementBegin`/`StatementEnd` block — so each
  runs exactly as goose ran it, and a failure part-way leaves only that
  statement to repair. A one-statement NO TRANSACTION file stays one file. The
  header is gone. A re-import meets a file an older forge imported whole under
  its old name: refused without `--force`, replaced with it. On re-pin,
  re-import such files with `--force` on a database you can rebuild (or split
  them by hand, one statement per file).
- **`forge lint --migration-safety` refuses a migration that cannot run as one
  transaction.** forge's migrator sends a migration file to postgres as one
  query, and several statements in one query run as one implicit transaction.
  A file with two `CREATE INDEX CONCURRENTLY` statements, or one beside any
  other statement, passed the lint and then failed `migrate up` with SQLSTATE
  25001, leaving the schema dirty (reliant's goose cutover hit seven). The new
  `non-transactional-statement` rule reports each such statement at its
  file:line, with the fix: a migration file of its own, holding that one
  statement (`forge db migration new <name>`). It covers every statement
  postgres refuses inside a transaction block that a migration could hold:
  `CREATE`/`DROP INDEX CONCURRENTLY`, `REINDEX … CONCURRENTLY` and `REINDEX
SCHEMA|DATABASE|SYSTEM`, `DETACH PARTITION … CONCURRENTLY`, `VACUUM`, a
  table-less `CLUSTER`, `CREATE`/`DROP DATABASE`/`TABLESPACE`, `ALTER DATABASE
… SET TABLESPACE`, `ALTER SYSTEM`, `DISCARD ALL`, and the subscription
  statements that touch a replication slot. `ALTER TYPE … ADD VALUE` is not
  among them: postgres has allowed it in a transaction since 12, and nothing
  forge provisions or tests is older than 16. Using the added value in the
  same file does fail (SQLSTATE 55P04), so `enum-value-used-before-commit`
  reports that use, unless the same file created the type. Both rules are
  errors. They read statements the way postgres does (strings, quoted
  identifiers, dollar quotes, nested comments, BEGIN ATOMIC bodies), so a `;`
  or a `CONCURRENTLY` in a string or a comment is not mistaken for a
  statement, and the tests check every verdict against a real postgres. They
  cannot see the database, so a file postgres does run as one transaction (a
  subscription with no replication slot, a string that only shares an added
  enum value's spelling) says so with `-- forge:allow-in-transaction: <why>`,
  which `forge lint --show-suppressed` lists. On re-pin, a migration the rules
  refuse either never applied anywhere (split it) or is one they misread (mark
  it).
- **`forge db squash` no longer tells you to force a baseline onto a database,
  and writes the same bytes for the same history.** Its last "next step" was
  `forge db migrate force <id>` on every existing database: force records a
  version as applied without checking anything, so it would have marked the
  baseline applied on a database whose schema it never verified, skipping the
  check adoption exists to make. The steps now say what is true (since the
  squashed forge history is declared and adopted — see "A squashed forge
  history is adopted" under Added — that is: a database the squashed
  migrations built adopts the baseline), preview each database with `forge db
migrate status` and a `migrate up` against a copy, and never force. The
  tests check each of those claims against the migrator. The header also dropped the wall-clock
  time and the absolute `--from-dir`: it names the squashed migrations' count
  and version range, so a re-squash with the same `--image` is byte-for-byte
  identical (reliant stripped the old header with `tail -n +6`; drop that on
  re-pin).
- **A proto enum over an INTEGER column projects instead of refusing the
  generate.** forge births enum columns as TEXT holding value names, and the
  CRUD projection mapped only that, so a column the author declared integer,
  storing the wire number (reliant's `tasks.status INTEGER NOT NULL DEFAULT
1`), failed generate with `no conversion between wire kind enum and column
type INT4`. SQL is the schema: an integer column of any width (or
  `INTEGER[]` for a repeated enum) now stores the number. The write path
  routes an unset enum exactly as the TEXT path does (the column's literal
  DEFAULT, NULL for a nullable column), the read path casts the stored number
  back (proto3 enums are open, so an undeclared number passes through as it
  would on the wire; one outside int32 is refused), and a list filter binds
  `int32(req.Status)` rather than the name Postgres would compare as `integer
= text`. Birth still writes TEXT + CHECK.

- **The `observability` skill loads whole again.** It had grown to 24,390
  bytes, over the 24,000-byte load cap, so a loader truncated its tail (the
  sub-skill pointers and the rules). The DB-persisted audit-trail recipe on
  `forge/pkg/audit` (the table, the DB-backed interceptor, the scoped
  `ListAuditEvents` read RPC) moved to its own sub-skill,
  `observability/audit-log`. The parent keeps a one-paragraph pointer that
  says when to load it, and is now 21,946 bytes.
- **The ORM refuses a name your `internal/db` already declares, before it
  writes anything.** forge projects each entity into the one `internal/db`
  package (`Task`, `CreateTask`, `TaskStore`, the aggregate `Store` /
  `NewStore`), and a project adopting forge usually has a data layer there
  already. reliant's `type Task = core.Task` met task_orm_gen.go in the
  validate build as `Task redeclared in this block`, and generate reverted
  everything with neither the declaration nor a way out named. The
  projection now renders first and refuses a collision with the project's
  declaration (`file:line`), the entity and table behind it, and the three
  resolutions: keep that table off forge's ORM by marking its CRUD-named rpcs
  `// forge:custom` (the per-entity path off a hand-written or sqlc data
  layer), hand the name to forge (rename yours; sqlc: `rename:`), or
  `//forge:no-orm`. The ORM's package and names stay fixed rather than
  configurable: every generated consumer and owned file relies on them, and
  a project's coexistence need is per entity, not per package.
- **The ORM no longer deletes a hand-written `internal/db/types.go`.** The
  projection removed `internal/db/types.go` unconditionally (it was once
  forge's own proto-era alias file), so a project whose data layer had a
  `types.go`, the most ordinary name there is, lost it on the first generate
  that projected an entity. Only a forge-written one is retired now.

- **A `migratekit.Migrator` is one Postgres session, so concurrent
  `db migrate up` runs work behind a session-mode PgBouncer.** A Migrator held
  its run-lock connection and a second session that golang-migrate's pgx driver
  opened from the DSN, and a run waiting for the run lock sat on both. Behind a
  session pooler with two server connections (reliant's prod pool per
  PgBouncer replica), two concurrent runs deadlocked until `query_wait_timeout`
  killed one: `open migrator: failed to open database: driver: bad
connection`. `Open` now checks one connection out of its own pool (capped at
  one) and binds golang-migrate to it, as `AutoMigrate` does since the
  one-connection fix; `Up`, `Force` and `State` all run on it, and a waiter
  holds that session and nothing else. `forge db migrate *` and every
  scaffolded `db migrate` command go through `Open`. golang-migrate's own
  `x-` DSN options (`x-migrations-table`, `x-statement-timeout`,
  `x-multi-statement`, …) are still honoured, and a failed migration still
  reports `migration failed: <message> (column N) in line L`, where the
  driver now underneath used to print `in line 0`. `Migrator.Up` returns what
  a failed run did (`Before`, a committed adoption) alongside the error.
  Tested behind a real session-mode PgBouncer (`-tags integration`) and a
  per-role connection cap.
- **Under `//forge:no-orm`, a CRUD-named rpc gets a stub instead of
  vanishing.** The stub step skipped every rpc that matched an entity, and the
  CRUD step, which is off with the ORM, never implemented it: the rpc had
  neither a stub nor a shim and served Unimplemented with nothing in the tree,
  `shapes` or the audit saying so. The stub step now skips exactly what the
  CRUD step will implement, under the CRUD step's own gate, so with no ORM
  every rpc is stubbed. The skip set is also per service: one service's CRUD
  `CreateTask` no longer suppresses another service's custom `CreateTask`
  stub.

- **The test harness imports a config only for a component that takes one.**
  `helpers_gen_test.go` imported `<module>/pkg/config` for every service and
  every wired contract package, and declared `WithConfig` and a
  `&config.Config{}` default around it. A project without typed config (no
  `proto/config`, so no `pkg/config`; reliant, when it adopted contracts) got
  a harness that did not compile beside each of them. The harness now reads
  the component's `Deps.Config` field: when it is `*<pkg>.Config` the harness
  imports that package (the one the component's own Deps names, aliased
  `config` when its path does not end in `config`) and keeps `WithConfig`, the
  default and the Deps fill. A component without the field gets none of them.
  A service whose Deps has no `Config` no longer gets `deps.Config = cfg.cfg`,
  which did not compile either.
- **An interface your Deps consumes no longer binds the package's own type
  that satisfies it.** The contract analyzer let a type implementing any
  `contract.go` interface export only that interface's methods. An interface
  `contract.go` names as a `Deps` field's type is a requirement, the narrow
  seam `forgeconv-deps-are-interfaces` asks for, and the rule treated it as
  the contract. So a package could not take its own registry through a narrow
  seam: reliant's connauth wanted `Deps.Broker` to be a `Get`-only interface
  over its `*Brokers`, which also exports `Register` for the composition root,
  and turned the lookup into a func field instead. A type that satisfies only
  Deps seams (a field's type, or a pointer, slice, array, map or channel of
  one) is no longer bound. `Service` and a `//forge:service` /
  `//forge:contract` interface still bind every implementer, even when a Deps
  field also names them (a decorator's `Next Service`). Any other `contract.go`
  interface still binds. A bound type may still export the methods of every
  contract interface it satisfies, seams included.

- **`forge env deploy` renders the env once; a cluster group's namespace is
  where it applies and waits, never an input to what the env declares.**
  Deploy re-rendered the whole env once per cluster group with that group's
  namespace bound to KCL's `namespace` option. For control-plane prod's new
  `observability` group that made `observability` the env namespace, so its
  prune override `Namespace/${_namespace}@<hub>` became
  `Namespace/observability@<hub>` and matched two objects (the env's own plus
  the hub's declared `Namespace/observability`): the apply failed with
  `override … matches 2 objects` while `forge env render prod` — which renders
  with the env namespace only — passed. The env is now rendered once, with the
  env namespace `forge env render` uses (`cluster.ApplyOpts.Render`), and each
  group applies its cluster's partition of that one stream
  (`ScopeManifestsToGroup`). `RenderManifests` and `forge env render` share one
  render function. Regression tests drive the deploy's own dispatch against a
  fixture whose second cluster group's namespace equals a namespace the env
  declares on the first.

- **A release that does not render is refused before its promotion is
  recorded, with or without `--skip-preflight`.** The pre-record run of
  `forge env deploy <env> <version>` now also renders every cluster group
  through the apply's own path as a dry run (render, scope to the cluster,
  partition into passes, template charts) and writes nothing. Before, the first
  render of each group happened in the apply, after the compare-and-set write,
  so a group the render or router refused left the ledger claiming a release
  that was never live (control-plane prod, `20261013.044832-36da25fefcf9`).
  `--skip-preflight` still waives the live-target checks (Secrets, images,
  served kinds); it no longer waives the question "does this release render".

- **A freshly scaffolded service lints clean again.** The `metrics` command
  scaffolded into every service binary (`cmd/<bin>/cmd/metrics.go`, #681)
  blank-imported `internal/metrics` with no comment, and the revive
  `blank-imports` rule every scaffolded project runs refuses that outside a
  main package, so `forge lint` failed on a project nobody had touched — and
  on every existing project the next `forge generate` wrote the file into.
  The import now carries the comment saying why it is linked. A template-level
  guard (`TestGoTemplatesJustifyBlankImports`) checks every Go template for
  the same, under `-short`. An existing project's `metrics.go` is yours once
  written: add the comment above the import by hand.
- **`license-check` checks your dependencies, not your own packages.**
  `forge ci gate` ran `go-licenses check ./...` without excluding the project,
  so a project with no LICENSE file logged `Failed to find license` for every
  one of its own packages and then passed, and a project under a restricted
  license would have failed its own gate. The check now passes
  `--ignore <module>` for the module in `go.mod` and for every module a root
  `go.work` uses from inside the project tree (a `--link-forge` checkout
  outside it stays checked). go-licenses matches `--ignore` as a plain string
  prefix, so when a dependency's path extends the module's (`example.com/app`
  and `example.com/app-client`) the ignore is narrowed to the module's subtree,
  `example.com/app/`, and the dependency is still checked (#755).
- **A contract parameter may be named anything; the generated mock,
  decorator and test stubs still compile.** An interface method has no body,
  so `Run(ctx context.Context, m Manifest)` is legal Go. The mock that
  implements it does have one, and its receiver is `m`: the parameter
  redeclared it and `mock_gen.go` did not build (reliant renamed httpaction's
  parameters to get past it). The same shape broke `middleware_gen.go` for a
  parameter named `o` (its receiver), `context`, `r0`/`r1` or `err` (its
  capture locals), or after the package a sibling parameter's type comes from
  (`user user.User`); a parameter `e error` compiled and forwarded nil instead
  of the caller's error. The test harness's auto-stubs broke on `new`, a local
  type's name, or a result type's package. Mocks and decorators now rename
  such a parameter to the positional `pN` an unnamed one already gets, and
  drop result names, which no generated body assigns; auto-stubs, whose
  bodies never read a parameter, declare types only. Parameter names are not
  part of a method's type, so callers see no change.

- **The deploy preflight checks a referenced Secret or ConfigMap where its pod
  reads it.** The manifest-driven check recorded references by name only and
  looked every one up in the env's deploy namespace on the primary cluster, so
  a workload rendered into another namespace, or onto another cluster, was
  refused for a Secret that existed exactly where it is used. control-plane's
  prod release was blocked on `control-plane-prod/obs-credentials` and
  `control-plane-prod/otel-agent-token`, which live in `observability-data` and
  `observability` (on both clusters). A reference is now located by the
  referencing object's `metadata.namespace` (the deploy namespace when unset)
  and, in a multi-cluster env, by the deploy's own router — the same
  attribution `forge env render` prints in its `# cluster:` headers. The same
  location drives the rest of the gate: a rendered Secret satisfies only
  references in its own namespace, a Secret the deploy provisions is exempt
  only in the namespace it is provisioned into, a declared
  `forge.ExternalSecret` folds in only the keys referenced from its namespace
  on the cluster being checked, and `imagePullSecrets` are resolved from the
  pod's namespace and cluster. On a run that spans clusters every finding,
  declared prerequisites included, is reported as `<context>:<namespace>/<name>`
  (previously `<context>/<namespace>/<name>` for declared prerequisites only).
  An absent ConfigMap is reported as `(the ConfigMap does not exist)` rather
  than `(the Secret does not exist)`.

- **`migratekit.AutoMigrate` works on a pool capped at one connection.** It
  held one pool connection (the run lock and golang-migrate's driver) and then
  asked the same pool for another for every record it keeps — applied,
  compatibility, goose adoption — so at `MaxOpenConns=1`, which a desktop or
  monolith build on embedded postgres may set, boot waited forever for the
  connection it was holding. A run now does all of its own work on the one
  connection that holds the run lock, through `AutoMigrate` and `Migrator.Up`
  / `Force` alike; the record helpers take a `*sql.Conn`, so a pool cannot be
  handed to them. Adoption and `Force` hold `appliedLockKey` at session level
  and commit the record before golang-migrate writes the version, since at
  boot golang-migrate shares the session and its transaction would otherwise
  commit migratekit's early. That also makes `Force` safe to re-run after a
  crash between the two writes; the old order left the forced version with no
  record, refused as missing.
- **The typed-config guardrail checks env reads, or says it cannot.** The
  advisory lane runs forbidigo with whatever the project's golangci-lint config
  gives it. A `.golangci.yml` with no forbidigo `forbid` list (a hand-owned
  one, as in reliant) left forbidigo on its built-in `fmt.Print*` patterns, so
  the lane filed every `fmt.Println` as a typed-config finding and never looked
  at an `os.Getenv`. The lane now reads the config golangci-lint loads
  (`.golangci.{yml,yaml,json}` in the project or its nearest ancestor, v1 or v2
  layout). Unless a forbid pattern covers `os.Getenv`, it reports itself as
  could-not-run (`typed-config-guardrail-unavailable`, an error under
  `--strict`) with the patterns to add, and does not invoke golangci-lint. A
  clean run also stops reporting `typed-config guardrail — 1 warning` whose only
  detail was `0 issues.`: golangci-lint's summary and source snippets are not
  findings, only file-anchored issues are (`--quiet`, `--scope`, `--json`).
- **A dirty schema's refusal names a force command the reader has.**
  `migratekit.AutoMigrate` and the scaffolded `<binary> db migrate up` told the
  operator to run `migrate force N`, golang-migrate's CLI, which forge no
  longer uses and a production image does not carry. The scaffolded binary
  now has its own `db migrate force <version>` (migratekit's `Force`, so the
  applied record stays in step), and `up` names it by the binary's real
  command path: the image is the one thing every environment that reads the
  refusal has, and a hosted database is reachable from nowhere else.
  `AutoMigrate`, which cannot know its binary's commands, names
  `forge db migrate force N` from a checkout of the release (new
  `migratekit.ForceCommand`, tested to resolve) and the binary's own `db
migrate force N` where it has one. The `db` and `db/deploy-migrations`
  skills, `docs/concepts.md` and the `forge db squash` doc stop naming the
  golang-migrate CLI or crediting its lock. `db.go` is scaffolded once, so an
  existing project gains `force` by copying it from a fresh scaffold.

- **`forge project new` without a git identity says what happened, in one
  line.** With no `user.name` / `user.email` (and none git could guess), the
  initial commit failed and forge printed git's whole "Please tell me who you
  are" fatal error as `failed to initialize git repository`, then reported
  success. The repository was in fact initialized, hooks activated and every
  file staged; only the commit was missing. It now prints one warning saying
  so, with the command to finish it:
  `git commit --no-verify -m "Initial commit from forge"` (`--no-verify`
  because the scaffolded commit-msg hook runs commitlint). git's own output
  is shown under the new `project new --verbose` (`-v`). Other git failures
  still show git's output (#750).

- **`forge generate` no longer composes a package it cannot construct, and no
  longer calls `compose.go` hand-written.** The pre-codegen contract check
  stays silent on a `contract.go` with no interface and on an interface
  catalogue with no `Deps` and no constructor, but composition composed both
  anyway: it wrote `pkg.New(pkg.Deps{})` calls that could not compile, and the
  validate build then told the author that `internal/app/compose.go`, which
  forge had just written, was "hand-written, not generated". Composition now
  refuses before writing `compose.go`, naming each package and exactly what is
  wrong (no `type Deps struct`, no constructor, `` `New` is `func(x int) *Impl` ``
  …) and the markers that make the tree truthful (`//forge:external-component`,
  `//forge:not-a-component`, `//forge:exclude-contract`). It is not silently
  left out: membership stays declared, never inferred. A compile error in a
  reconciled file (`compose.go`, `lifecycle.go`) now says forge may have
  injected the failing line instead of blaming the author.
- **`forge project new --in-place` no longer ignores files the repository
  tracks.** The scaffold's `.gitignore` ignores a root `/package.json`,
  `/package-lock.json` and `go.work.sum`, which a forge project never commits
  but an existing repository may (reliant commits all three), and the in-place
  merge appended them anyway. Every forge pattern is now checked with git's own
  matcher (`git ls-files --cached --ignored --exclude=<pattern>`, anchored to
  the target directory when it is a subdirectory of the repository); one that
  matches a tracked file is left out, with a comment in its place when forge
  writes a fresh `.gitignore`, and the run lists each skipped pattern and the
  tracked files it would have hidden.
- **`forge project new --in-place` starts an adopted project's typed-config
  guardrail advisory.** It wrote `config: {enforce_typed_access: error}` into
  every new `forge.yaml`, so a project adopting forge failed its first
  `forge lint` on every `os.Getenv` it already had. An in-place target that
  already holds a project now gets an explicit `warn` (the strictness an absent
  key already resolves to), in `forge.yaml` and in the scaffolded
  `.golangci.yml` alike, and the run says so. Greenfield projects, including an
  in-place scaffold into an empty directory, keep `error`. The `migration`
  skill and `docs/concepts.md` now document both defaults and when to flip.
- **`forge lint` runs every lane flag it is given.** `forge lint --conventions
--contract` ran whichever lane came first in the dispatch chain, skipped the
  other without a word, and printed ✅ — a green verdict over a lane that never
  executed (text mode, `--quiet`/`--scope`, `--json` and `--gate-json` alike).
  Every named lane now runs, each exactly as it runs alone, and one verdict
  covers all of them: `N gating linter(s) failed: <lanes>`, or a success line
  counting every lane. One table (`lintLaneFlags`) now drives lane selection
  for all four drivers, and a lane a driver has no runner for is an error, not
  a silent fall-through to the full sweep. `--exported-vars` beside
  `--contract` runs the shared check once.
- **`forge generate` vendors `forge/v1/forge.proto` on demand, and refuses a Go
  buf template that would generate it.** Only `forge project new` wrote
  `proto/forge/v1/forge.proto`, so a project that adopted forge in place (or
  whose only forge-annotated protos are config protos) failed `forge generate`
  on the import until the file was copied in by hand. Generate now vendors it
  the way it vendors `buf/validate/validate.proto`: the first run whose protos
  import it and that finds no copy writes forge's own (with the `forgepb`
  `go_package`); an existing copy is never rewritten, so `forge lint
--vendored-protos` stays the drift guard. Because a project's own Go template
  may target all of `proto/`, generate now refuses one whose `protoc-gen-go`
  would compile a vendored proto — a second Go registration of a descriptor
  `forgepb` (or protovalidate) already registers panics every binary at init —
  naming the file and the `inputs: exclude_paths` lines to add (a module that
  owns the file's `go_package`, i.e. forge itself, is exempt). The
  `--buf-plugins=remote` rewrite of `buf.gen.yaml` dropped that exclusion and
  did exactly this; it now keeps it, and the three Go templates forge writes
  share one `inputs:` block.
- **`forge db squash` writes a migration, not a psql script.** It kept
  pg_dump's session prelude, so the baseline ran
  `SELECT pg_catalog.set_config('search_path', '', false)` on the migrator's
  session: the next migration in the same run failed with `relation "x" does
not exist`, and `AutoMigrate` handed the connection back to the app's pool
  with an empty `search_path`. Its line filter for psql meta-commands also
  deleted any line beginning with `\` inside a function body or an inserted
  value. squash now reads the dump the way postgres lexes it (quotes, `E''`
  strings, quoted identifiers, dollar-quoted bodies, nested comments) and drops
  only top-level `SET` / `set_config` statements and every psql meta-command
  (`\restrict`, `\unrestrict`, …); every other statement is kept byte for byte.
  A baseline that defines functions or procedures opens with
  `set_config('check_function_bodies', 'false', true)`: pg_dump writes
  functions before the tables a `LANGUAGE sql` body names, and the setting is
  transaction-local, so it ends with the baseline. The `db/deploy-migrations`
  skill's hand-cut (goose) recipe gains the same line.
- **BREAKING: a config file's path variable is the binary's own, not
  `FORGE_CONFIG`.** Every forge-built binary read `FORGE_CONFIG`, so a shell that
  set it for one forge app made every other forge binary started from that
  shell load that app's file and die at startup (`FORGE_CONFIG=/x.yaml reliant
server worker` → `config file "/x.yaml" does not exist`), including a daemon
  a desktop app launches with the login environment. The variable is now
  `<BINARY>_CONFIG`, derived from `(forge.v1.binary_config).binary`
  (`RELIANT_CONFIG`, `IDP_PROVISION_ONESHOT_CONFIG`) and shared by a binary's
  root and command configs; the project-global `AppConfig`, bound to no binary,
  reads `<PROJECT>_CONFIG` from forge.yaml's `name` (the generated
  `config.ConfigPathEnv`). Set to `""`, it is unset, like every variable the
  loader reads. `FORGE_CONFIG` is read by nothing, and
  `config.ConfigPathEnv` is removed from `forge/pkg/config`. The variable is
  recorded on the `--config` flag, so `--help` names it, and a missing file now
  says where its path came from (`(from env RELIANT_CONFIG) ... point
RELIANT_CONFIG at a readable file, or unset it`). New in `pkg/config`:
  `ConfigPathEnvFor(binary)`, and `RegisterConfigFlag(cmd, env)`, which
  registers `--config` with a chosen variable — called on a binary's root
  before the generated `Register*Flags`, it is the override. `forge generate`
  refuses a config field whose `env_var` or alias is its process's path
  variable. A
  project that set `FORGE_CONFIG` sets the binary's variable instead, and
  regenerates `pkg/config/config_gen.go`.
- **A root config and a command config share one `--config` file.** A process
  that loads both (`reliant server api` reads `ReliantConfig` and
  `ApiServerConfig`) decoded the file into each, each rejected the other's keys
  as unknown, and so no non-empty file could load: every one failed one of the
  two. The file is now flat across the configs the command loads, like its
  flags and env vars, and each takes its own top-level keys. Those configs are
  the ones registered on the command path through the cobra-level
  `Register*` functions (recorded on the command), so a key none of them
  declares is still a loud error, now naming them all (`unknown key
"jwks_ulr": no config this command loads has such a field (ApiServerConfig,
ReliantConfig)`), and nested keys stay strict. One file serves one process:
  `server worker` refuses a key only `server api` reads. A key two loaded
  configs both declare is refused at load, and `forge generate` refuses a root
  and a command config of one binary that share a top-level field name, as it
  already refused a shared env var or flag.
- **A config file's list replaces the default; it no longer appends to it.**
  The file layer `proto.Merge`d the file onto the defaults, and Merge appends a
  repeated field and unions a map, so `allowed_registries: [quay.io]` over the
  default `docker.io,ghcr.io` loaded all three — against the rule that every
  layer replaces a whole list, and silently widening a list a deployment meant
  to narrow. Merge also copied only populated fields and recursed into every
  message, so a value equal to proto3's zero was dropped (`port: 0`,
  `enabled: false`, `[]` kept the default) and `timeout: 0.5s` over a 30s
  default loaded 30.5s. The file now sets exactly the fields it names: a list
  or map replaces the default (`[]` clears it, as `--allowed-registries=` does;
  an empty env var is unset and clears nothing), a named
  zero value overrides, a Duration is replaced whole, a nested config block
  takes only the leaves it names, and `null` sets nothing. Fields the file does
  not name keep their defaults, as before.

- **`forge env deploy <env> --dry-run` now predicts the real run's release
  decision, and a nested git checkout is no longer "dirt".** A bare
  `forge env deploy prod` cut and built a whole new release because an
  untracked nested worktree made the checkout dirty, and the preceding
  `--dry-run` said nothing about releases. `--dry-run` now prints the line the
  real run prints (`would reuse release <v>` / `would cut new release <v>
because …`, with the dirty paths named) from the same function, and `--json`
  carries it as `release_decision`. An untracked directory with its own `.git`
  is excluded from the dirty verdict and from the provenance tree hash
  (`release.InspectCheckout`); the decision line lists the ones it ignored.
  A dirty cut on a shared env (hosted, or a non-local cluster) now asks before
  it builds, and refuses with exit 5 and no build when there is no terminal;
  `--yes` accepts it.
- **Traces, logs and profiles now line up.** Found in a live end-to-end run:
  - The scaffolded `serve.go` put the `otelconnect` interceptor in
    `observe.Deps.Extras`, which `observe.Chain` appends AFTER auth, so a call
    auth rejected had no span, its `rpc failed` line and audit event carried no
    `trace_id`, and profile samples had no span to link to. `observe.Deps` has a
    new `Trace` field that `Chain` places outermost, followed by the pprof
    labels naming its span; the scaffold uses it. `serve.go` is scaffold-once:
    see `migrations/v0.1.45` section 5 for the one-line edit.
  - `@reliantlabs/forge-web-runtime`: the first RPCs a page makes, which fire
    before the lazy HyperDX SDK has patched `fetch`, carried a synthesized
    `traceparent` no browser span matched, so the API span's parent id joined to
    nothing. The trace interceptor now waits (at most 2s) for telemetry startup.
  - `forge env up` on a project with no commits yet no longer fails with `git
tag resolution: exit status 128`; it tags images `uncommitted`.
  - `forge env up` no longer needs `air` on PATH: it installs its pinned air
    (v1.67.4) into forge's tool cache, and runs the API under `go-run` with a
    one-line notice if it cannot.
- **`forge db migrate` runs forge's migrator, not the `migrate` CLI.** `up`,
  `status`, `version` and `force` shelled out to golang-migrate's CLI, which
  skipped everything `pkg/migratekit` adds: the run lock shared with
  `AutoMigrate`, the applied record and its mismatch/missing refusals,
  `-- forge:adopts` goose adoption (the CLI ran the baseline's SQL over goose's
  schema and left the database dirty), and the schema-ahead verdict. A version
  the CLI applied also got no record row, so a server's next `AutoMigrate`
  refused it as missing. All four now open `migratekit` over the project's
  migrations directory (same `--dsn` / `DATABASE_URL` / `--dir`), and so do
  `forge db reset` and `forge db squash`; nothing needs `migrate` on PATH any
  more. `up` prints what the scaffolded `<binary> db migrate up` prints
  (`ADOPTED …`, `no pending migrations`, `migrations applied: A -> B`) and an
  empty directory is "nothing to apply"; `status` reports version, latest and
  pending. `migratekit` keeps its record in step with the dirty-schema
  recovery: a run that fails records the versions it applied before the
  failure, `Migrator.Force` records the versions it asserts (and drops rows
  above them), and `Up` on a dirty schema returns golang-migrate's dirty error
  instead of reporting the half-applied version missing. Before, repair →
  `force` → `up` was refused with every version of the failed run "missing".
  A database the old CLI migrated after `AutoMigrate` created the record still
  refuses those versions; the error prints the `INSERT` that records them.
- **`forge lint --contract` no longer judges test files as a package's API.**
  Every driver hands `_test.go` files to the contract analyzers (`go vet` and
  multichecker analyze test variants; the in-process lane loads with
  `Tests: true`), and the analyzers read them as API. In reliant,
  `internal/mcpserver/http_test.go`'s `memStore` fake satisfied the package's
  `BindingStore` contract, and the single-seam rule flagged every other
  exported method on it: 14 findings, none of them about the API. Methods and
  vars declared in test files are now skipped by the single-seam,
  require-contract and exported-vars rules, so a package whose only exported
  methods are a test fake needs no `contract.go`, and a fake `Name`/`Start` in
  a test no longer buys an ordinary `internal/workers/` package the worker
  exemption. The skip is per file: the package's own source stays strict. No
  rule read tests on purpose; the exclusion gate already skipped them.

- **`db migrate up` and `AutoMigrate` no longer race each other.** Both rely
  on golang-migrate's advisory lock, but golang-migrate names the database
  differently for each: the URL path (`/app`) for the DSN that `Open` uses,
  and `current_database()` (`app`) for the pool connection `AutoMigrate`
  wraps. That gives one database two lock keys, so a deploy initContainer or
  the dev loop's migrate job never excluded a server booting with
  `AUTO_MIGRATE`. Six replicas racing one database, half through each entry
  point, failed every time:

  - two replicas ran the same migration, and the second failed on the
    table the first had just created;
  - replicas met `Dirty database version` while a peer was mid-apply;
  - a replica refused a migration a peer had just recorded;
  - a replica lost the race to create `schema_migrations`
    (`duplicate key … pg_type_typname_nsp_index`).

  migratekit now takes its own advisory lock, under one key both entry points
  share. It is held from before golang-migrate's driver is built (building it
  creates `schema_migrations`) through the last bookkeeping write. `Open`
  holds it only while building the driver. `Up` and `AutoMigrate` hold it for
  the whole run. `AutoMigrate` takes it on the connection it already borrows,
  so a boot needs no extra pool slot. If the unlock fails, that connection is
  discarded rather than returned to the pool still holding the lock. Covered
  by `TestReplicasRacingThroughBothEntryPointsTakeTurns`.

- **`forge project new --in-place` adopts the forge pin the module's go.mod
  already has.** Scaffolding reliant in place (its go.mod requires forge
  `v0.1.44-0.20261007193810-e75c74afb46e`) wrote the RUNNING binary's
  `v0.1.44-0.20261010080729-…` into `forge.yaml` `forge_version`, so the two
  version facts disagreed from birth. The scaffold now records exactly what
  generate's reconcile step follows (go.mod's forge require), and a `--force`
  that replaces go.mod requires the same version again. It never moves the
  pin: when this forge cannot generate into the forge the module resolves
  (the same verdicts as generate's compatibility check: an unreleased build
  without `--link-forge`, a pin older than a released binary, or a binary
  older than the pin), `project new` refuses before writing anything and
  names the pinned forge to run (`go run …/cmd/forge@<pin> …`). The
  unreleased-build guard no longer refuses an in-place module that already
  resolves forge to the very build running. `generate`'s reconcile step also
  stopped following the require of a REPLACED forge: `goModForgeRequire`
  parsed go.mod in lax mode, which drops `replace`, so that branch never fired.
- **`forge generate` resolves every `local:` buf plugin before buf runs.**
  reliant's kept `buf.gen.yaml` runs
  `local: [node, tools/protoc-gen-es/node_modules/protoc-gen-es-v2.15.0/bin/protoc-gen-es]`;
  with `npm ci` never run there, generate died with a Node `MODULE_NOT_FOUND`
  stack trace from inside buf. Right before each `buf generate` (the root
  `buf.gen.yaml`, each frontend template, the workspace template), with the
  PATH buf will get, forge now checks each v2 `local:` plugin (string or argv
  list): argv[0] on PATH or as a project-relative executable, `go tool <name>`
  against go.mod's (or the go.work's) tool directives, and `node <script>`'s
  script. A miss fails with the template, the plugin, what is missing and the
  fix (``run `npm ci` in tools/protoc-gen-es``, `go get -tool …`,
  `forge tools install`, `chmod +x …`). Forms decided only at run time
  (`go run pkg@v`, npx, interpreter flags) have just their argv[0] checked.
- **`forge generate` refuses a `(forge.v1.binary_config)` binding to a binary
  that does not exist.** `binary` accepted any string: `{binary: "x server
api"}` (a subcommand line where a binary name belongs) and
  `{binary: "nonexistent"}` both generated a loader, a KCL schema and an env
  projection that no process ever loaded, contradicting forge.proto's own
  contract. A binding must now name a `cmd/<name>` directory; the refusal names
  every offender as `proto/<file>:<line>`, lists the project's binaries, and
  suggests the `cmd/` spelling when the name differs only by `-`/`_`. Two
  messages bound to the same binary (and `command`) are refused too: the KCL
  projection looked the binary up rather than the message, so both got the
  first message's fields.
- **`forge lint` no longer reports a golangci-lint that cannot read the
  toolchain's export data as a typecheck failure.** On control-plane the
  gating lane failed with one `typecheck` error, `could not import time (…
export data version 5 is greater than maximum supported version 4)`, in a
  file nobody had touched. The golangci-lint on PATH (v2.13.1, built with
  go1.27.0) passed the language check, but the module builds with go1.27.2,
  whose compiler writes export data version 5. golangci-lint decodes export
  data with the golang.org/x/tools it was built against, not with the Go it
  was built with: v2.13.1 (x/tools v0.49.0) reads up to 4 even when built with
  go1.27.2, and v2.14.0 (x/tools v0.50.0) reads 5 even when built with
  go1.27.0. Comparing build Go versions therefore cannot decide it, so forge
  reads golangci-lint's own report. Every lane that runs golangci-lint now
  captures the output. When the output says the binary cannot decode the
  export data, forge discards that run, prints one line naming the binary,
  its build, the toolchain and both format versions, and runs again with its
  pinned golangci-lint built with the module's toolchain. That build is the
  same cached one per (pin, toolchain) as the language-version fallback, and
  the rest of the lint run uses it directly. If forge cannot build it, or the
  pin cannot read the export data either, the lane fails with one runbook
  finding naming both binaries and the toolchain, plus the install command.
  It never reports the bogus typecheck error. Plain `forge lint` now prints
  golangci-lint's output when the run finishes, not as it streams.

- **Boot-time migration gives its database connection back.**
  `migratekit.AutoMigrate` built golang-migrate's driver with `WithInstance`.
  That driver checks out a dedicated `*sql.Conn` and releases it only in
  `Close`, and its `Close` also closes the caller's pool, so the migrator was
  never closed. Every server that booted with auto-migrate kept one
  `MaxOpenConns` slot checked out and one idle server session open for its
  whole life. The migrated database could not be used as a
  `CREATE DATABASE ... TEMPLATE` even after the pool closed, which is how
  control-plane's integration harness found it. The migrator now runs on a
  connection `AutoMigrate` owns (`WithConnection`) and closes it on return.

- **`forge generate` no longer refuses over a nested git checkout.** The
  Tier-1 stomp guard walked into any worktree or repository parked inside the
  project directory (control-plane's `control-plane-hosted-identity/`) and
  reported that checkout's files as hand-edited Tier-1 files of this project,
  with remedies (`--force`, `disown`) that would have rewritten or frozen the
  other checkout. The marker scan now skips every subdirectory carrying a
  `.git` file or directory.

- **Generated frontend mocks no longer read the clock.** control-plane's
  "Verify Generated Code" check went red every day at 00:00Z with no source
  change. `forge generate` built the `src/mocks/*_gen.ts` fixtures from the
  runtime seed config, which `forge db seed` anchors at the current UTC day so
  a seeded dev database reads as current. Every seeded timestamp in the
  committed fixtures therefore moved with the calendar. The fixtures now anchor
  at seedplan's fixed reference instant (the four weeks before 2024-01-29), the
  same anchor entity factories and CRUD test fixtures already used, so they are
  a pure function of the migrations, `vocab.yaml`, salt and row counts. Ids,
  strings, enums and foreign keys still agree with the seeded database; only
  timestamps differ. The guarantee is enforced twice. In the CLI,
  `seedConfigFromProject` is clock-free and only `liveSeedConfig` (used by
  `forge db seed apply|status|reset`, `forge db reset` and `forge env up`'s
  auto-seed) reads the day. In codegen, the mock seed projection ignores
  `Config.Now` whatever its caller passes. A project's next `forge generate`
  rewrites the fixtures' timestamps once, to 2024-01 dates, and then leaves
  them alone. An audit of every other `time.Now()` reachable from generate
  turned up nothing else that lands in committed output: the remaining calls
  are generated code calling `time.Now()` at runtime, or one-time event records
  (disown, scaffold and migration-applied times) written when the event
  happens.

- **A contract mock imports every package its foreign interfaces use.**
  `forge generate` rewrote control-plane's `internal/svcdaemon/mock_gen.go`
  without `github.com/nats-io/nats.go`, so the package stopped building on every
  run. The mock generator named an unaliased import by guessing its path's last
  element (`nats.go`), so the `*nats.Msg` a foreign Deps interface returned never
  matched it. It also read foreign interfaces from syntax alone, which skipped
  embedded interfaces, and matched an alias by substring (`v1` inside
  `controlplanev1.Plan`), which left an unused import. A new
  `contract.Resolver` asks the toolchain instead: unaliased imports get their
  declared package name, and each foreign interface is rendered from `go/types`,
  embedded methods included, with every package its signatures reference
  imported under its real path. Declared methods keep their source order, so
  existing mocks are not reshuffled. One resolver serves the whole run (two
  `go/packages` loads, not two per contract). A package the toolchain cannot
  load falls back to the syntax path, so mock generation never blocks codegen.

- **`FORGE_LEDGER=machine` keeps a run off a declared control plane.**
  control-plane's hermetic `scripts/test-kata-prepull.sh` set
  `FORGE_LEDGER_HOME` to a temp dir and ran `forge ledger import --apply`.
  prod declares `forge.ControlPlane`, so the import planned against, and tried
  to write to, the production ledger. Only a plan conflict stopped it.
  `FORGE_LEDGER_HOME` is a location, not a selector, and it stays one: users
  set it to move the ledger off a network filesystem, and making it select
  would send their hosted envs to an empty machine ledger. The new
  `FORGE_LEDGER=machine` sends every env to this machine's ledger. No
  endpoint, credential or client for the declared control plane is resolved.
  Every forge process that inherits the variable is covered, so a script's
  render, import and status calls are all covered. An unrecognised value is
  refused, never read as the default. The override prints one stderr line per
  env, and `forge ledger where <env> --json` reports
  `"override": "FORGE_LEDGER=machine"` so a script can assert it.
  `forge ledger import` now labels each target HOSTED or machine. Before a
  hosted write it prints `Writing to the HOSTED ledger at <url> …`.

- **A failed `forge generate` restores external-tool output too, and claims a
  clean tree only after checking it.** A refused generate in control-plane
  printed "your tree is back to its pre-run state" over 32 files buf had left
  modified: the rollback journal recorded only forge's own writers, on the
  theory that tool output is deterministic from the inputs. It is not. A local
  plugin rendered a different version header, and buf regenerated stubs from
  another agent's uncommitted proto. `GenStep.Writes` now declares what each
  external tool may write (buf's `out:` dirs, the descriptor, `openapi/`,
  frontend TS stubs, sqlc's outputs, `gen/go.mod`, every `go mod tidy`, the KCL
  image-registry migration). Those paths join the journal before the tool runs.
  Directories are captured recursively, and a file or directory the tool
  creates is removed on restore. Before the first step the pipeline also
  fingerprints the work tree (`git ls-files`, or a walk outside git; size,
  mtime, mode and sha256). After the revert the report makes one of three
  claims: back to its pre-run state (checked), NOT fully back (followed by
  every file that still differs), or could not be checked (run
  `git status`). Unjournaled changes are reported, never reverted: in a shared
  checkout they may be another agent's. The check found forge writers that
  wrote raw and are journaled now: the scaffold-once `contract_test.go` (a
  refused run left it behind and kept its birth record, so it was never
  scaffolded again), the `observe_chain.go` seam, and the frontend import
  repoint, tsconfig/vite edits, nav and hooks writes.

- **`forge env render` no longer asks the control plane for an organization
  that nothing uses.** The off-base check for hosted images composed the push
  base first, which costs an organization lookup with the stored credential,
  and only then looked for hosted images. An env that declares a control plane but
  hosts nothing (control-plane's prod) called its control plane on every
  render. The base is now resolved only when there is a hosted image to judge.

- **`forge lint`'s contract lane honours `GOWORK`.** It decided workspace mode
  by looking for a `go.work` up the tree, so a workspace named by
  `GOWORK=/tmp/x/go.work` (how a pinned project is bridged to an unreleased
  forge checkout without writing into it) looked like none. The lane then
  added `GOFLAGS=-mod=mod` and every package load failed with "-mod may only
  be set to readonly or vendor when in workspace mode". `GOWORK` is consulted
  first, as cmd/go does: a file means workspace mode, `off` means none, unset
  falls back to the search.

- **`forge lint` runs a golangci-lint that can analyze the module.**
  golangci-lint refuses a module whose `go` directive is newer than the Go it
  was built with ("the Go language version (go1.26) used to build
  golangci-lint is lower than the targeted Go version (1.27)", exit 3). The
  workspace image shipped a go1.26-built release binary, so the gating lane
  could not run on control-plane, reliant or forge itself, all `go 1.27`. The
  binary is now chosen per module. The one on PATH is used when its build Go
  (read with `debug/buildinfo`, no subprocess) is at least the module's `go`
  directive. Otherwise forge builds its pinned golangci-lint with the toolchain
  `go` selects for the module, once per (pin, toolchain), into
  `<UserCacheDir>/forge/tools/golangci-lint/` (`FORGE_TOOLS_CACHE` overrides
  it), and prints a one-line notice first. If that build fails, the lane fails
  with a message naming the binary, both Go versions and the exact
  `GOTOOLCHAIN=… go install …` that fixes it. The gating lane and the advisory
  typed-config guardrail share one resolution per run. No golangci-lint on
  PATH is still a skip.

- **A no-version `forge env deploy` reuses the release already cut for the
  checkout, and builds nothing.** On 2026-10-09
  `forge env build prod --release 20261009.205925-d29da50b` cut prod's release
  from a clean checkout. A
  `forge env deploy prod` in the same unchanged checkout then rebuilt every
  image (the reliant image came out with a different digest) and named a new
  release. The control plane had stored the cut's tree hash, but the hosted
  ledger dropped `provenance` when it read releases back, so no release ever
  matched. Reads now decode it. A release is reused when it records this
  checkout's clean tree and this forge version, covers every artifact the env
  declares (each source-pinned frontend at today's resolved commit included),
  and every image it pins still resolves in its registry. Its name does not
  matter. A reused release is deployed as `forge env deploy <env> <version>`
  would deploy it, with no build. The deploy first prints
  `reusing release <v> (cut at …)` or `cutting new release <v> because …`. A
  dirty checkout, another forge version, a `-D` option, a missing artifact, or
  an expired image each cut a new release. The cut and the deploy capture
  provenance through one function.

- **Status writes survive the informer cache trailing them.** New
  `controller.UpdateStatus` retries a `Status().Update` conflict with the
  object's current resourceVersion, re-sending the status the reconciler
  computed. A reconciler requeued shortly after its own status write is handed
  the object from before that write, and a plain update was refused with "the
  object has been modified". control-plane's ManagedDatabase controller lost
  the Failed status it was recording that way, and logged the refusal at
  ERROR. A status subresource has one author, so taking the newer
  resourceVersion carries nothing stale. Any error other than a conflict is
  returned at once, and a conflict that outlasts the retries is returned for
  `IsTransient` to requeue. The CRD scaffold's state-machine shape uses it.

- **Storage maintenance unlinks are capped, paced, and back off on filesystem
  distress.** On 2026-10-09 one `forge storage gc --apply` unlinked 175,324 Go
  build cache entries in ~30s on a virtiofs-backed workspace volume while
  builds ran; the host's virtiofsd ran out of descriptors, the guest saw
  EMFILE, and the volume was detached seconds later. The trim skipped each
  failed unlink and tried the next. Every unlink a pass makes (Go build cache,
  golangci-lint, goimports, orphaned private caches, temp sweep, source cache,
  rotated logs) now goes through one governor: at most `max_deletes_per_pass`
  (default 50,000) per pass, paced to `delete_rate_per_sec` (default 1,000),
  and the first EMFILE/ENFILE/ENOTCONN/EIO stops the pass, retaining the rest.
  A backed-off pass prints `BACKED OFF`, records `backed_off_layers`, and exits
  0 so nothing retries it at once. A source clone is renamed out of its cache
  key before deletion, so a stopped eviction never leaves a half-deleted pin.

- **`forge build` stamps the scaffold's version package.** The server
  scaffold keeps `version`/`commit`/`date` in `<module>/cmd/<name>/cmd`, but
  `forge build` stamped only `main.*`, so every such binary reported version
  `dev`, and its error reports were filed under `<app>@dev` (control-plane's
  prod Sentry events arrived as `control-plane@dev`). Both packages are stamped
  now. The linker ignores a `-X` for a package the binary does not link, so a
  project that keeps its vars in `main` is unaffected, and a KCL
  `GoBuild.ldflags` entry still wins on the same key.

- **No automatic storage pass removes a worktree.** The background auto-gc
  (`forge env up`, the hourly job) ran the worktree layer, so a policy with
  `worktree_reap` let it remove any worktree that looked idle, clean and
  pushed, which is what a worktree an agent is between commands in looks like.
  Only an explicit `forge storage gc --apply` removes worktrees now; the daily
  job runs `gc --apply --scheduled` and previews. Explicit removal also refuses
  the main checkout, anything containing it or the home directory, a path whose
  `.git` is not a gitdir file of the repository, worktrees under Reliant's
  `~/.reliant/worktrees` (unless `worktree_reap_reliant_managed`), and any tree
  with an entry modified in the last 24h; it prints each canonical target
  before removing it, and `git worktree prune` only expires registrations idle
  for the same 24h.

- **A Firebase deploy no longer breaks every tab opened before it.** Sentry
  ELECTRON-CC: a tab on the previous build of app.reliantlabs.io lazy-loaded
  a code-split chunk the deploy had removed; Firebase answered the missing
  `/assets/<name>-<hash>.js` with index.html and HTTP 200 (the site's
  `** -> /index.html` rewrite), and the dynamic import died on a MIME/parse
  error. Three changes on `forge.OnFirebase`:

  - `spa_fallback = "/index.html"` replaces the catch-all rewrite, which is
    now refused. forge renders it as an RE2 `regex` rewrite matching only
    route-shaped paths — inside the document's directory, last segment not
    ending in a static-file extension — so a missing chunk is a real 404.
  - Each deploy carries forward the hashed assets of the previous releases
    (`keep_asset_releases`, default 10, floor 2) and records what the site
    serves in `<base_path>/forge-assets.json`; downloads are verified
    against the recorded sha256. Firebase stores content by hash, so carried
    files cost no upload. A site whose live release predates this is read
    as "no manifest", and an unreachable site degrades to carrying nothing;
    neither blocks the deploy.
  - forge renders `headers`: the build's asset dir (new `Frontend.asset_dir`,
    default `assets` for vite and `_next/static` for nextjs) is
    `public, max-age=31536000, immutable`, everything else `no-cache` (it
    was Firebase's default `max-age=3600` for index.html too). A frontend's
    `cache_control` rules, previously refused on Firebase, now replace that
    default.

- **`internal/pkgguard` catches every reference to a forbidden environment
  read, not only calls.** It inspected call expressions alone, so
  `getenv: os.Getenv` — a function value stored for a later call — passed it
  while forbidigo failed `Lint (forge/pkg)` on the same line. It now resolves
  each file's imports and reports any `os.Getenv` / `os.LookupEnv` /
  `os.Environ` reference, including through an aliased or dot import.

- **New lint rule `forgeconv-config-service-name`.** It flags a config-proto
  field bound to `OTEL_SERVICE_NAME`. A config field projects one value into
  every workload's env, overriding the per-workload name `forge.render`
  derives, and the scaffold shipped exactly such a field (`service_name`,
  default `"unknown"`) until 0d94e103, so every project scaffolded before then
  still carries it. Delete the field and reserve its tag and name. A workload
  that wants another name sets `OTEL_SERVICE_NAME` in its own env. ERROR,
  suppressible with `forge:lint-disable-next-line`.

- **Every workload gets its own `OTEL_SERVICE_NAME`.** A project-wide value
  filed every workload's spans, metrics and errors under one service:
  control-plane's config proto still carried the scaffold's old
  `service_name` field (default `"unknown"`), and the config projection
  stamped it onto reliant-api-server, its worker, daemon-gateway and every Job
  alike. `forge.render` now sets `OTEL_SERVICE_NAME` to the workload's name on
  every runtime that runs a process (host, cluster, hosted; not a tool),
  unless the workload's env sets one. An empty literal counts as unset.
  Derived keys follow the declared ones, so `$(VAR)` expansion order is
  unchanged. The scaffolded `dev` and `cloud` envs drop the per-env lambda
  that did this.

- **Every workload gets `OTEL_RESOURCE_ATTRIBUTES`: its environment, project
  and release.** `pkg/observe` takes the deployment environment from
  `OTEL_RESOURCE_ATTRIBUTES`, but nothing rendered it, so every service lost
  its environment attribute. `forge.render` now sets
  `deployment.environment.name=<env>,service.namespace=<project>,service.version=<release>`
  on the same runtimes as `OTEL_SERVICE_NAME`, omitting a key whose source is
  empty and percent-encoding each value. An author's own value is kept whole
  (an empty literal counts as unset). The release comes from the new
  `Bundle.release`, which defaults to the reserved `-D release_version=` option
  that `forge env deploy` and `forge env build` bind to the release they name.

- **`forge.OTEL_ENV` pairs its `:4317` endpoint with
  `OTEL_EXPORTER_OTLP_PROTOCOL=grpc`.** The runtime's default protocol is
  `http/protobuf`, so a gRPC-port endpoint with no protocol exported nothing.

- **Go workloads get `GOMEMLIMIT` from their container memory limit.** The Go
  runtime does not read its cgroup limit, so a heap growing toward GOGC's
  target was OOM-killed before the collector felt any pressure. On a cluster
  or hosted runtime, `forge.render` now sets `GOMEMLIMIT` to
  `go_memory_limit_percent` (a new `Workload` field) of the memory limit (the
  declared limit, else the request), in whole MiB. The default is 90 for a
  `forge.GoBuild` workload and unset for any other: forge cannot see that a
  sibling repo's or a third-party image is Go, so declare it there. `0` opts
  out, and values above 95 are refused. It is never set when the workload's
  env sets `GOMEMLIMIT` or `GOGC`, or on host and compose, which have no
  container limit.

- **A release refuses a sibling checkout that is not at the commit the
  project pins.** A `ShellBuild` with `cwd = "../reliant"` built whatever that
  checkout had on disk, so a release could record a days-old sibling image
  while `go.mod` pinned a newer commit (prod release 20261007.165315). Every
  `ShellBuild` now records the checkout it ran in — HEAD, dirty flag, origin,
  module — in its build state, and a release carries it per artifact as
  `built_from`. `forge env build <env> --release` (also `--plan`, `--no-build`
  and a deploy that re-uses a release) refuses when an external checkout is
  dirty or not at the commit its `go.mod` require or `forge.GitSource` ref
  pins, before anything is built, and prints the fix:
  `git -C <dir> checkout --detach <commit>`.

- **Request factories seed parents in non-`public` schemas, and say why when they
  cannot.** `forge generate` warned `relation "users" does not exist` for every
  create-request factory in a project whose tables live in a named schema
  (`controlplane.users`): the baked parent `INSERT`s named only the bare table,
  so the shadow connection never found it, and the factory became a `t.Fatalf`.
  `schemadef.Table` now carries its `Schema`, and the seed planner renders
  `"controlplane"."users"` for any table outside `public`. A one-member
  vocabulary (`CHECK (provider = 'byo')`, which postgres stores as a plain
  equality rather than an `= ANY` list) is also read as a pool, so such a column
  no longer gets a value its CHECK rejects. When a parent row still cannot be
  built, the warning now names the parent table's multi-column constraints forge
  could not place and the two remedies that work (restate the constraint, or
  `forge project disown` the factory) instead of echoing a bare SQLSTATE.

- **A narrow stored credential elevates on demand instead of dead-ending.**
  `forge cluster connect` and `forge domain ls` answered a signed-in org owner
  with 403 `does not carry the cluster:manage / domain:read scope`, and the
  hint ("re-run `forge login`") minted the same narrow token again. When a
  call made with a `forge login` credential or a credential-helper token is
  refused for a missing scope, forge now calls the control plane's
  `AccessTokenService/ExchangeToken` for exactly that scope and retries once.
  The control plane re-reads the user's role at that moment, so the stored
  credential never has to carry `cluster:manage`. The elevated token lives in
  memory for the process and is never written to the credentials file; `--token`
  and the token env var are never elevated. A refusal is shown with the
  original error plus why elevation did not help (an older control plane, or a
  role without the permission).

- **Dependabot no longer bumps code generators it cannot regenerate for.**
  protoc-gen-es writes its version into every `*_pb.ts`, and protoc-gen-go
  (installed by `forge tools install` at go.mod's `google.golang.org/protobuf`)
  into every `*.pb.go`. Dependabot edits the lockfile or go.mod but never runs
  `forge generate`, so each such bump failed Verify Generated Code by
  construction; control-plane #645 was one, merged red. The scaffolded
  `.github/dependabot.yml` now ignores `@bufbuild/protoc-gen-es` and its exact
  peer `@bufbuild/protobuf` in the npm entry, and `google.golang.org/protobuf`
  in the gomod entry when the project runs protoc-gen-go. The file is yours
  once scaffolded, so existing projects get it from the v0.1.44 migration
  (`forge project upgrade list`). A migration detection script that ended in a
  quoted argument (`"$f"`) also had its closing quote stripped by the
  frontmatter parser and silently matched nothing; only a matched pair of
  quotes is stripped now.

- **`forge generate` no longer rewrites go.sum under a caller's
  `GOFLAGS=-mod=mod`.** Its `go` subprocesses inherited the caller's GOFLAGS,
  and the goimports pass over generated code runs `go list -m -e -json ...`,
  which under `-mod=mod` records a checksum for every module in the graph: 356
  go.sum lines on control-plane that a CI regenerate never produces. Every `go`
  subprocess forge runs on its own behalf — and goimports — now gets its
  environment from `goexec.Env`, which drops `-mod=mod` from the inherited
  GOFLAGS and keeps everything else (`-tags`, `-trimpath`, `-mod=vendor`, …).
  Env that forge or a project's declared build config sets explicitly is still
  honoured. A test pins that no new call site inherits the environment
  unscrubbed.

- **An unknown key in the per-machine `storage.json` no longer fails unrelated
  commands.** `storage.Load` decoded with `DisallowUnknownFields`, so a file
  written by another forge version (e.g. `go_cache_unused`, a live key added in
  #537 and unknown to older binaries) made `forge build` and friends abort with
  `storage policy: json: unknown field`. Unknown keys are now ignored with a
  one-line warning naming them; strictness stays with forge.yaml.

- **A fresh scaffold signs in.** The README's first sixty seconds ended at a
  sign-in page nobody could pass, for two reasons.

  - `auth idp-provision` printed the login broker's token to the terminal
    ("shown ONCE") instead of storing it, minted a new one on every
    `forge env up`, and the dev `_api` named only `DATABASE_URL` in
    `config_secrets` — so even a token stored by hand never reached the server,
    and `/auth/login` was a 404. The job now keeps the token in the env's secret
    store (`secrets/dev.yaml`, as `IDP_BROKER_TOKEN`; the dev env hands it the
    path as `IDP_BROKER_TOKEN_STORE`), reuses it while the issuer still accepts
    it (`devidp.ProvisionLoginBroker`, `devidp.SecretFile`), and never prints
    it. The dev `_api` names it, and `forge env up` re-reads the store after its
    jobs, so the first run's API already has it.
  - After sign-in every RPC answered 401 "missing Authorization header". The
    session is an HttpOnly cookie, but the Next.js transport did not send
    credentials cross-origin, and the scaffolded auth interceptor read only the
    `Authorization` header. The transport is built on `fetchWithSession`, as the
    Vite one already was, and `pkg/middleware/middleware.go`'s `credentialFrom`
    reads a Bearer header, else the session cookie. `SessionCookieName` is
    declared there and `internal/app/login_broker.go` sets the cookie under it.

  Existing projects own every file involved, so apply it by hand: add
  `"IDP_BROKER_TOKEN"` to `_api`'s `config_secrets` and
  `IDP_BROKER_TOKEN_STORE = "secrets/dev.yaml"` to the idp-provision env in
  `deploy/kcl/dev/main.k`; re-scaffold `cmd/<bin>/cmd/auth.go` and
  `pkg/middleware/middleware.go` (delete, then `forge project rescaffold <path>`)
  or port the changes; and give each real transport in
  `frontends/<name>/src/lib/connect.ts` a fetch that sets
  `credentials: "include"`.

- **The observability opt-in delivers data.** Following the comment in
  `deploy/kcl/dev/main.k` ran Grafana with nothing reaching it: the host-run API
  had no OTLP endpoint and compose published no OTLP port. The forge dashboards
  never loaded either (`grafana/otel-lgtm` reads providers from
  `/otel-lgtm/grafana/conf/provisioning`, not `/etc/grafana/provisioning`), and
  their panels queried `rpc_server_duration_milliseconds`, which otelconnect
  v0.10 no longer emits. Now one switch, `_observability = True`, runs `lgtm`,
  publishes OTLP on a loopback port the env declares, and points every host
  process at it. The overview dashboard queries
  `rpc_server_call_duration_seconds` (by `rpc_method` and
  `rpc_response_status_code`) and the database pool, and its test derives the
  series names from otelconnect itself. `forge env up` and `forge env status`
  list what compose services publish, Grafana included.
- **`forge env status` no longer passes on what it cannot see.** Prometheus
  reported "✓ 1 targets up" when the only target was the lgtm image scraping
  itself; it now passes only on series carrying the app's `job`. pprof read
  whichever process held the machine-wide 127.0.0.1:6060 and reported its
  profiles as the app's; each dev host process now gets its own `PPROF_ADDR`,
  and the check warns when `/debug/pprof/cmdline` names another process.
- **`forge env up` output.** initdb's and pg_ctl's transcript (absolute paths,
  a `pg_ctl … start` hint) goes to `.forge/hostinfra/postgres/postgres.log`.
  Host jobs write the `.forge/logs/<env>/<job>.log` the summary lists. A compose
  service is converged once per run, not three times. Entity birth no longer
  announces a "(+down)" migration it does not write, and prints the migration
  project-relative. The compose check's hint is `forge env up <env>`, not
  `docker compose up -d`.
- **One unusable currency no longer takes a generated page down.** The list and
  detail pages format money in each row's own `currency`, and
  `Intl.NumberFormat` throws a `RangeError` for anything that is not an ISO 4217
  code — an empty string, a typo, or the dev seed's `sample_currency_<n>` — so
  the whole Orders page fell to "Something went wrong" on the first
  `forge env up`. `formatMoneyCents`, `formatMoneyWhole` and
  `formatMoneyInterval` now render such a value as the plain amount beside the
  raw code. Existing projects: copy `formatMinorUnits` and the three helpers
  from a fresh scaffold's `src/lib/format-utils.ts`.
- **Migration-safety findings point at the statement.** Each statement's line
  was counted from the previous semicolon, so the first statement under the
  header `forge db migration new` writes was reported at `:1`, and every later
  one at the line before it. The verdict also put the finding count beside the
  number of files scanned ("2 findings across 2 migration files" for two
  findings in one file); it now says "2 findings in 1 migration file (2
  migration files checked)".

- **`schemadef.OpenShadowAt` returns no shadow when it fails.** It used to
  return the live scratch database beside a migration-replay error, so the
  only correct call shape was `defer shadow.Close()` BEFORE checking `err` —
  and a caller writing the ordinary err-check-first form leaked the database.
  It now drops what it opened and returns `nil, err`: check `err`, then defer
  `Close`. (`Close` stays nil-safe, so existing callers keep working.)
- **A pre-rollout Job wait no longer leaves a `kubectl wait` running after it
  returns.** The wait races a `condition=complete` watcher against a
  `condition=failed` one and answers with the first; the loser was only
  signalled, so it could outlive the deploy step that started it. It is now
  killed and reaped before the verdict is returned.
- **A service, entity, field or RPC whose name has a digit in it now builds —
  forge spells every identifier it shares with buf's generators by THEIR
  casing rules.** protoc-gen-go camel-cases a proto name word by word and
  treats a digit as a word, so the letter after it is capitalised; forge
  title-cased only after `_`. A service named `alphav1connect` made forge emit
  `UnimplementedAlphav1connectServiceHandler` where connect-go declares
  `UnimplementedAlphav1ConnectServiceHandler`; an entity `Base64Item`
  (field `base64item`) made the Update op read `req.Base64item` where the
  field is `Base64Item`; and an entity scaffolded as `Oauth2token` broke every
  pb type, RPC method and response field (`pb.CreateOauth2tokenRequest` vs
  `CreateOauth2TokenRequest`). `internal/naming` now carries ports of the
  generators' own rules — `GoCamelCase` (protoc-gen-go's `strs.GoCamelCase`),
  `GoFieldNames` (its per-message rename of a field that collides with a
  generated method or getter: `descriptor` → `Descriptor_`), the connect-go
  names (whose `<Service>Name` constant, alone, is spelled from the RAW proto
  name), and protobuf-es's `protoCamelCase`, method `localName` and `$`
  escapes — and every emitter that names a generated symbol goes through them:
  the CRUD ops, shims and born tests, handler stubs and the stub/shim
  dedupe scans, the mocks, `service.go`, the test clients, the public
  procedure list, `forge scaffold rpc`, the read-only/computed-field lints,
  the `unscoped_auth` audit (which looked a handler up by the proto rpc name,
  so a digit-named authenticated RPC was never inspected), and on the TS side the hooks' `client.<method>` (an RPC `LLMChat` is
  `client.lLMChat`, not `llmChat`) and the pages' and mock transport's entity
  fields (`data?.base64item`, not `base64Item`). The pb message and forge's
  `db.<Entity>` row name a column differently (`sha256sum`: pb `Sha256Sum`,
  db `Sha256sum`; `address_line_2`: pb `AddressLine_2`, db `AddressLine2`), so
  the conversions now spell each side with its own rule; the ORM's rule is
  unchanged (`naming.ColumnGoName`, formerly `ToProtoPascalCase`, which claimed
  to be protoc-gen-go's and was not), so no existing struct field is renamed.
  The same derivation fixes entities with a leading acronym, whose response
  field forge spelled from the entity name (`LLMKey` → field `llm_key` →
  `LlmKey`, not `LLMKey`). `TestGeneratedNames_MatchRealPlugins` builds
  protoc-gen-go and protoc-gen-connect-go at the go.mod versions, runs them on
  a fixture of such names and checks every derived identifier is declared;
  `TestE2EDigitNamedServicesAndEntitiesBuild` scaffolds them end to end
  (build, vet, idempotent regenerate, the born CRUD tests on postgres, `tsc`).
  Not covered: a message named after a TS-reserved identifier (`Object`,
  `Partial`), which protoc-gen-es exports as `Object$`.

- **Two services may declare the same message name without breaking the
  frontend's `tsc`.** Proto keeps message names per package, so alpha and beta
  each declaring `PingRequest` is ordinary — but the generated TS files that
  import from several proto modules into one scope imported each name bare, and
  a name from two modules is TS2300 `Duplicate identifier 'PingRequest'`. The
  project-wide scenario handler map (`src/mocks/scenario-rpcs_gen.ts`) hit this
  as soon as two services shared an RPC shape; `mock-transport_gen.ts` did for
  two entities whose services name a response alike (`GetResponse`); and a
  service's hooks file did when an RPC took a request type from another proto
  file that shared a name with one of its own. A name imported from more than
  one module is now imported `as <module>_<Name>`
  (`services_alpha_v1_alpha_pb_PingRequest`) from each, and the file refers to
  that; a name only one module supplies keeps its own, so files without a
  clash are byte-identical. `mock-transport_gen.ts` also imported an entity's
  fixture module once per service that lists the entity (`import * as
thingsMocks` three times for a `ListThings` in three services); it is now
  imported once and every service's dispatch row is seeded from it.

- **A component named like an identifier `compose.go` itself uses no longer
  breaks the first build.** A service, worker or operator was imported into
  `internal/app` under its package name, beside the names the generated files
  already use — `NewComponents`' locals (`c`, `infra`, `err`), its imports
  (`fmt`, `slog`, `time`, `db`, `ctrl`, …) and package `app`'s own
  declarations — so `forge project new x --service c` failed its first
  generate with `c.New undefined (type *Components has no field or method
New)`, and `fmt`, `slog`, `err`, `infra` failed the same way (`fmt
redeclared in this block`). Such a component is now imported as
  `<role><Name>` (`svcC`, `wkrFmt`), the form two components that share a
  package name already get; every other keeps its package name, so no
  `compose.go` that compiled before changes. The set of names in use is not a
  list forge maintains: it is read off the `compose.go`/`lifecycle.go`
  templates themselves and the project's own `internal/app` files, so a local
  added to a template later is covered the day it is written. A
  `TestGenerateCompose_EveryTemplateIdentifierAsAComponentName` sweep builds a
  project with one service — and one worker — per such name. `main` is
  refused up front by `forge project new --service`, `forge scaffold
service|worker|operator|library`: Go cannot import package main, so the
  project could never build.

- **`forge project rescaffold` re-creates the hosted CI pipeline again.**
  Since new projects are born hosted, the scaffold writes `release.yml` and
  `.github/actions/forge-deploy/action.yml` for the staging and prod it just
  wrote — but rescaffold decides which CI files a project has from a render of
  every env, and those envs import config modules (`config_gen.k`, each env's
  `config.k`) only `forge generate` writes. On a project generate had not
  completed on (a fresh scaffold whose bootstrap generate failed), the envs
  did not render, rescaffold took them for envs that are not hosted, and
  refused both files ("this project declares none"). It also memoized that
  answer and handed it to the generate pipeline it ran next, so the
  pipeline's CI step — after writing the very modules that made the envs
  render — still wrote a `deploy.yml` beside `release.yml` and a
  `build-images.yml` for cluster envs. Rescaffold now writes the env config
  modules first when an env does not render (the new `forge generate --steps
env-config` preset), never hands its answer to the pipeline, and names an
  env that still fails to render (`forge env render <env>`) instead of
  calling it unhosted. `TestRescaffold_EveryScaffoldedFileIsReemittable` had
  been failing on main since #518.

- **`forge project new` no longer warns `frontend config: could not read
deploy/kcl/dev/config.k` — and no longer writes the dev `config.js` from
  proto defaults.** It scaffolds into `<--path>/<name>`, a relative path, and
  generates from there; the frontend-config probe at
  `shop/deploy/kcl/dev/zz_forge_frontend_config_probe_<pid>.k` was handed to
  kpm, which resolves a relative source against the work dir (`shop`) and
  looked for `shop/shop/deploy/...`. The fallback's `API_URL` was the proto
  default, `http://localhost:8080` — the dev IdP's port. `kclrender` now
  resolves the work dir and the source against the process cwd before kpm
  sees either, so every render means one thing by a relative path — the
  backend config probe, `env new --check` and `RunInWorkDir` (which entered a
  relative work dir and resolved it again from inside) had the same defect;
  #520 anchored the frontend probe alone. The two doctor renders that passed
  a work-dir-relative source pass an absolute one.
- **A freshly scaffolded operator renders.** `forge scaffold operator`
  declares the workload before its first CRD (`crds = []`; `forge scaffold
crd` is the next step), and the workload schema required at least one CRD
  of every operator — so every env, dev included, failed to render with a
  schema error naming neither the operator nor the fix. An operator may now
  list none: one that owns no CRD yet, or reconciles built-in kinds only
  (granted by `clusterRBAC`); `crds` is what its derived ClusterRole covers,
  and an empty list derives nothing. Dev renders it on k3d; a hosted env,
  where it is bound `_on_cluster`, refuses only for the undeclared `_cluster`,
  naming the operator. `forge scaffold crd <Kind>` now adds the kind to the
  operator's `crds` in `deploy/kcl/workloads.k` (the derived RBAC reads only
  that list; before, the user had to know to), and prints the edit when the
  list cannot be found unambiguously. Relaxed in `pkg/deploy/v1alpha1`'s
  `WorkloadSpec.Validate` too, so the control plane's admission agrees.
- **A born list page no longer links its rows to a detail page that does not
  exist.** Every list row called `router.push('/<slug>/<id>')`, but the detail
  page is only generated when the service has a Get RPC — so a List-only
  entity's rows were all 404s. Rows link only when the detail page is
  generated (`PageTemplateData.EmitsDetailPage`, which also gates the detail
  route itself and the create page's landing); otherwise they are inert and
  the list keeps the id/created/updated columns it would have left to the
  detail page.

- **`next dev` no longer rewrites the scaffolded `tsconfig.json`.** Next 16
  checks the file on every `next dev` and `next build`. When it finds a value
  missing it rewrites the whole committed file, reformatted. The Next.js
  scaffold shipped `"jsx": "preserve"`, which Next 16 forces to `react-jsx`, and
  lacked the route-type globs Next appends to `include`. So every dev run left
  a diff. The template now ships `"jsx": "react-jsx"` and includes
  `.next/types/**/*.ts`, `.next/dev/types/**/*.ts` and their `.next-prod`
  twins, which `next build` asks for under forge's production `distDir`. A
  dev or build run now leaves the file byte-identical. `tsc` reads the same
  files as before, because `exclude` still drops `.next` and `.next-prod`. The
  Vite SPA template already used `react-jsx`, and Vite never writes its
  tsconfig. Expo only adds `extends`, which the React Native template already
  has. Existing projects can commit the tsconfig Next already rewrote; after
  their next `npm run build`, they also commit the two `.next-prod` globs.
- **`<Resource>` and `DefaultErrorFallback` show `userMessage(error)`.** Both
  printed the raw `error.message` in monospace. A `ConnectError` reached the
  user with its transport framing intact (`[not_found] no such job`). This
  broke the runtime's own rule that errors are displayed through
  `userMessage`. Both now render the framing-free message as body text.
  `<Resource>` falls back to generic copy when the error has no message.
- **Mock mode signs the UI in.** With `MOCK_API` set to `"true"` or
  `"hybrid"`, the scaffolded web auth context (`src/lib/auth/context.tsx`)
  now takes its identity from the fixture session in `session-provider.ts`
  (new export `isMockMode()`) and never sends `GET /auth/session`, so the
  route guard lets every page through. Previously the context asked the
  server in every mode: in pure mock the request failed, the app read
  signed-out, and every page bounced to `/auth/sign-in`. In mock mode, logout
  ends the fixture session locally, and a reload restores it. Hybrid renders
  the same fixture user, but the fixture is presentation only. Its token is
  still handed out in pure mock alone, so a forwarded hybrid RPC carries only
  the real session cookie the browser already holds, and `/auth/sign-in`
  still posts to the real server. With mock mode off, nothing changes. New
  frontends ship `src/lib/auth/context.test.tsx` (Vitest), which pins all
  three modes. `context.tsx` is scaffold-once, so existing projects see the
  change through `forge project upgrade`'s advisory lane.
- **Fixture Lists answer like the backend's generated List.**
  `@reliantlabs/forge-web-runtime/mock-transport` now:

  - filters by equality on every `optional` List request field that is set
    and names an entity field (enums compare by value; implicit-presence
    fields never filter, matching the generated `Filters` closure);
  - applies `search` as a case-insensitive substring match over string fields
    and enum value names;
  - sorts by `order_by` / `descending`, rejecting an unknown column with
    `InvalidArgument`;
  - applies `page_size` (default 50, max 100) with an offset `page_token`;
  - returns `total_count` as the filtered count before paging.

  Previously every List returned every fixture row with `total_count` 0, so
  filtered lists showed everything and dashboard counts read 0. Like the
  backend, an ordered list mints no `next_page_token`. The request schema
  comes from the Connect method descriptor, so `mock-transport_gen.ts` is
  unchanged. Custom (non-CRUD) RPCs are still answered only by scenario
  handlers.

- **Born List requests filter by `optional` fields too.** Quintet completion
  gave a List facet to every bool, enum and `<stem>_id` reference except an
  `optional` one, so the nullable reference was the one FK a born list could
  not filter by (`optional string crew_id` on the roofers `Job`, unassigned
  until dispatch, while `customer_id` and `property_id` got facets). The
  `forge:read-only` marker on it played no part. The facet gate predated FK and
  enum facets and skipped every field with presence, though a facet is
  `optional` on the request either way. An optional reference, enum or bool now
  gets its facet, and a nullable text column counts toward `search`. The
  generated filter is unchanged: `col = $1`, which rows holding NULL never
  match. Matching the NULL rows ("jobs with no crew") is not a facet; add a
  request field and filter in the op. Born once: an existing List request
  gains nothing, so add the field by hand.
- **Generated create/edit forms and list filters follow the field's declared
  rules.** Four defects from the roofers run, in both the Next.js and Vite
  page templates:

  - A field is required only when a rule says so: protovalidate
    `required = true`, `string.min_len >= 1`, or a non-optional foreign key
    (born `NOT NULL REFERENCES` with no DEFAULT). Every other `NOT NULL`
    column used to be born `.min(1, "Required")`, so a `string notes` column
    (`NOT NULL DEFAULT ''`) was mandatory. `max_len`, `email`, `pattern` and
    numeric bounds are still projected as before.
  - An empty input for a proto3 `optional` field submits as unset on both
    forms. Its zod schema maps `""` to `undefined` before validating, so
    `optional int32 year` stores NULL instead of 0, and an empty optional
    email is not rejected by `.email()`. The edit prefill no longer seeds
    the zero, and the update mask still names the field, so clearing a
    stored value writes NULL.
  - The enum zero value (`*_UNSPECIFIED`, found by wire number 0) is never
    offered in a form select or a list filter. The born CHECK rejects it.
    Both forms refuse it in zod. A `NOT NULL` enum's create select starts on
    the first real member, which is the column DEFAULT and what Create stores
    when the field is omitted. An `optional` enum gets a None option.
  - Create navigates to the new record's detail page (`/<entity>/<id>`),
    read from the Create response's entity field. It falls back to the list
    when the response does not carry the entity.

  Scaffolded pages are yours, so existing projects keep their pages. Delete
  a page and run `forge project rescaffold <path>` to pick up the new form.

- **A CRUD op no longer disappears when its shim moves out of
  `handlers_crud.go`.** Generate decided which `crud<Rpc>Op`s to emit by
  file: a method declared anywhere except `handlers_crud.go` counted as
  "implemented by hand" and lost its op. Moving a shim verbatim into a
  sibling file (roofers: `CreatePayment` into `invoice_ops.go`) therefore
  made the next generate drop `crudCreatePaymentOp`, fail its own build
  validation and revert 70 files. Emission now follows what the package's
  code calls, in any file: an op is emitted when no method declares the rpc
  (forge appends a shim) or when anything in the package calls
  `s.crud<Rpc>Op`; a method that calls no op is hand-written wherever it
  lives, so it gets no op and the op's own checks do not apply. Shims are
  appended only for rpcs no file of the package declares, so a moved shim is
  never declared twice. `<entity>ToProto` / `<entity>FromProto` stay emitted
  while any code in the package calls them, even when every CRUD rpc of the
  entity is hand-written. Behavior change: a real implementation written
  inside `handlers_crud.go` (one that no longer calls its op) is now treated
  like one in any other file — no op, no op validation.
- **A failed validate build names the error on its ROOT CAUSE line.** The
  line read `go build failed: exit status 1. Fix: ensure all referenced types
are imported` whatever the error was. It now quotes the first compiler
  error (`file:line:col: message`, plus a count of the rest) and says whether
  that file is hand-written (fix it) or generated (fix its inputs, or report
  a forge bug). A failing generated `_test.go` typecheck quotes its first
  error the same way. The revert is unchanged.
- **`forge env down` never stops the process running it.** forge's ownership
  markers are environment variables, inherited by everything a forge-started
  process runs — an agent server's shells included — so `forge env down <env>`
  or `--all` typed inside one selected the very server hosting it and ended
  the session along with every sibling session. Every stop path (`env down`,
  `env down --all`, the `env up` pre-flight, host-infra shutdown, `debug stop`)
  now walks the command's own parent chain (darwin, linux, the BSDs, Windows)
  and never signals an ancestor or the tree under it, reporting
  `skipped pid 1234 (reliant serve …): it is an ancestor of this command —
stopping it would end the session running you`. Everything else is stopped;
  the per-env form leaves that env's host infrastructure up, records stay so
  `forge env ps` still lists the stack, and `forge env up` refuses (stopping
  nothing) when the stack it would replace hosts it. The tree-kill primitive
  refuses an ancestor too, and skips a group-wide signal to a process group
  the command belongs to.
- **A custom rpc whose name starts with a CRUD verb is custom on the frontend
  too.** The server has always required a CRUD rpc's entity to have a table and
  a wire message. The hook and page generators split the name on the verb alone.
  So `useUpdateJobStatus` invalidated a `jobStatus` query scope that no query is
  keyed under, and the Job list and detail it had just changed stayed cached
  until a hard refresh. `CreateInvoiceFromEstimate` left the invoice list stale
  in the same way, and `ListJobsByCrew` produced a `jobs-by-crews` CRUD page,
  nav entry and mock fixture. Both generators now apply the server's message
  check (`crudEntity`). A custom mutation invalidates every query on its service,
  and a custom List births no page. A descriptor written before the deep message
  inventory existed keeps the old name-only answer. Regenerate to pick it up.
- **`forge:guards` on a `forge:read-only` column renders its disabled row.** The
  edit page dropped read-only fields before the guard pass looked, so with both
  markers the column vanished from the page and nothing named the rpc that owns
  it. Now read-only alone still hides the field, and read-only plus guards
  renders the disabled "changed through `<Rpc>`" row. That combination is right
  for a lifecycle column: the API refuses the write, and the page says who can
  make it.
- **The project memory no longer contradicts the code.** `reliant.md.tmpl` is
  loaded into every session, and it described thin handlers in front of an
  `internal/<svc>/contract.go` business layer, with an `errors.go`
  `connect.Code` switch, that `forge scaffold service` has never written and
  `forgeconv-no-handler-error-mapping` flags. It also said `auth_required`
  "gates nothing at runtime", although the interceptor enforces it fail-closed.
  It now shows what scaffold writes: logic on the `*Service` rpc methods in
  `internal/handlers/<svc>/`, with `forge scaffold package` for logic that
  needs isolation, `svcerr.Wrap` and `RunTx`. The same corrections apply to the
  `api`, `db`, `services`, `proto-split`, `migration`, `migration-service`,
  `service-layer`, `architecture` and `api/role-interface` skills (stale
  `contract.go`-beside-handlers and `<svc>_mock.go` paths), to
  `docs/getting-started.md`, and to the scaffolded `service.go` comment, which
  said Deps were resolved by name (they are resolved by type).
  `internal/app/compose.go` ownership was already consistent on main (yours,
  reconciled). A harness with an older embedded forge can still show "forge-owned
  and regenerated", and the retired-claims registry keeps that phrasing out.
- **`forge db` commands read the `-C` project, not the CWD.** `--dir` defaulted
  to a relative `db/migrations` computed before `-C` was parsed, so
  `forge db migrate up -C <proj>` from `/tmp` failed with
  `open /tmp/db/migrations/.`. `forge db seed apply -C <proj>` read migrations,
  `vocab.yaml` and `db/seeds/custom/` from the CWD, then printed
  `Seeded 0 row(s) across 0 table(s)` and exited 0. Every db subcommand
  (migrate, migration new/rebase, seed, reset, squash) now resolves the
  migrations directory, a relative `--dir` and the seed overlays against the
  project root. A missing migrations directory is an error naming the path.
- **Seeding nothing is an error when there was something to seed.** `seed
apply`/`seed reset`/`db reset` fail when the database has tables the
  migrations read do not define (the wrong `-C`/`--dir`), when
  `database.seed.tables` names no real table, or when the plan inserted nothing
  into tables that are still empty. `database.seed.tables: []`, an
  already-seeded database and a schema with no tables still succeed.
- **Undescribed seeded timestamps sit in the four weeks before today**, not
  January 2024.
- **The mock-fixture freshness test names both causes.** Editing only
  `db/seeds/vocab.yaml` fails `fixture-freshness_gen.test.ts`, which is
  correct, but the message said the schema had changed. It now lists the schema
  (`db/migrations`) and the seed vocabulary (`db/seeds/vocab.yaml`), and says to
  run `forge generate` (`reliant forge generate` inside reliant) from the
  project root.
- **ORM writes return the values the database computed.** `pkg/crud.Repo`'s
  Create, Upsert, Update and UpdateMasked now `RETURNING` every
  `GENERATED ALWAYS AS (…) STORED` column into the entity. Create and Upsert
  also return each column the insert left to its DB `DEFAULT` (a nil pointer,
  or a zero `,nullzero` / `,default:` field), along with a server-allocated
  PK. The generated delegates and stores inherit this. Previously a generated
  column came back as the Go zero after Create and stale after an update, and
  on a serial-PK table the explicit `RETURNING id` also suppressed Bun's own
  read-back of defaulted columns. So every caller re-read the row
  (`line_total_cents`, `total_cents`, `balance_cents` in the roofers run).
  The RETURNING list names only the struct's own columns, never `*`, so
  inserts keep working while a migration that adds a column has been applied
  ahead of the code. A write that matches no row is still `orm.ErrNoRows`.
- **A client Update no longer writes `forge:read-only` / `forge:computed`
  columns.** Both markers promise "readable, not client-writable", and the born
  Create request keeps that promise. The AIP-134 `Update<Entity>Request` wraps
  the whole entity, though, and the generated CRUD Update wrote it all back. Any
  authenticated caller could set a server-owned column directly (an invoice
  straight to PAID, past the RPC that owns the state machine), and a maskless
  Update from a client that simply didn't echo the field reset it: an unset enum
  became the column DEFAULT, a lifecycle timestamp became NULL, a computed total
  became 0. Nothing errored and nothing was logged. An `update_mask` naming the
  column was accepted as well. The generated Update op now carries the entity's
  read-only columns as `op.ReadOnly`. `crud.HandleUpdate` refuses a mask path
  naming one with `InvalidArgument`, reason `unknown_field`, and the full
  replace passes `crud.Preserve(...)`, so the stored value survives whatever the
  request carried. Your own code is unaffected: `db.Update<Entity>Masked`
  naming the column (what a custom RPC calls), `Create`, and a plain
  `db.Update<Entity>` all still write it. The policy is read from the proto on
  every `forge generate`, the same reading that already shapes the Create
  request and the edit form, so existing projects are fixed by regenerating, with
  no migration. Hand-written overrides that reloaded the stored row and copied
  the editable fields onto it, or filtered lifecycle paths out of the mask, can
  go. AIP-203 asks servers to ignore output-only mask paths; forge refuses them
  instead, because a 200 that changed nothing is a silent non-write (an override
  wanting AIP behaviour sets `op.ReadOnly = nil`). A value derived in an Update
  `op.Entity` hook is no longer persisted by the generated Update. Derive it
  where its inputs change, with `db.Update<Entity>Masked` naming it, or as a
  GENERATED column.
- **Update responses report the stored row, not the request.** Beyond the
  generated columns above, `Repo.Update` and `Repo.UpdateMasked` now read back
  (`RETURNING`) every column the write did not set, in the same round trip. The
  entity a caller holds afterwards, and so the CRUD response, carries the stored
  value of a held-back (`forge:immutable`, read-only, secret) column and of every
  column a mask did not name, rather than whatever the request carried. Before,
  a full replace that correctly left `status` alone still answered with the
  reset `status` the client sent.
- **A freshly scaffolded project no longer warns `gen-missing-source` on
  forge's own files.** Three emitters hand-wrote a header that stopped at the
  forge-owned banner: the ORM projection (`internal/db/<entity>_orm_gen.go`),
  the service mocks (`internal/handlers/mocks/<svc>_mock_gen.go`) and
  `db/embed_gen.go`. Each now stamps a `// Source:` line naming what it is
  derived from. Nothing held emitters to the rule `forge lint` holds every
  `_gen` file to, so `internal/tierguard` now runs that exact rule
  (`scaffolds.LintGeneratedHeader`) over every Tier-1 file in its rendered
  fixtures. Existing projects pick the lines up on the next `forge generate`;
  the finding on a forge-generated file now says that, instead of telling the
  user to edit a file marked DO NOT EDIT.
- **`forge lint --read-only-fields --json` and `--guarded-fields --json` run
  their one lane.** Both were missing from the targeted JSON table and fell
  through to the whole suite.
- **`forge lint --conventions` reports proto paths from the project root**
  (`proto/services/x/v1/x.proto`, not `services/x/v1/x.proto`), so they are
  openable and `--scope` can match them.
- **forge only kills processes it can prove are its own.** On every OS, a pid
  read from a pidfile (embedded postgres, the host zitadel, a recorded dlv)
  is killed only if its executable matches and it started no later than the
  pidfile was written — a recycled pid is left alone. On Windows, where pids
  recycle fast and a parent pid is never updated, process-tree ownership and
  teardown also require the parent to be alive and older than the child, and
  a graceful stop (CTRL_BREAK) is sent only to a verified process-group
  leader, never broadcast to the whole console.
- **Background `forge env up` stacks on Windows survive closing the
  terminal** (DETACHED_PROCESS), as they do on Unix.
- **`deploy/static-site` skill: forge is for static sites too.** Agents
  reaching for forge only when there is a backend routed every landing page,
  marketing site and docs site around it, even though forge already ships one
  end to end: a static export bound to `forge.OnHosted {}` is published to the
  control plane's static hosting (bucket, CDN and hostname owned by the
  platform), with envs, build-once releases and promotion. The skill covers when
  forge is the right call for a site, the static frontend scaffold, a complete
  frontends-only hosted `prod`, `runtime_config`, and the release flow, all
  verified against a real project. The root `forge` skill, `deploy`,
  `frontend` and the README now route to it. The scaffold gaps it works around
  are tracked in #401.

- **The host disk reserve no longer refuses builds on a CI runner.** v0.1.43's
  admission check refused every build lane below a fixed 20 GiB of free disk,
  and a stock GitHub runner starts with ~14 GiB — so `forge env build` failed
  on a runner before compiling anything, with a remedy (`forge storage gc`)
  that reclaims caches a fresh runner does not have:

  ```
  host disk /tmp/... has 2.3 GiB free, below the 20 GiB reserve; run
  'forge storage status' and 'forge storage gc --apply' before building
  ```

  On a CI runner (`CI` / `GITHUB_ACTIONS`) a measured shortfall is now a
  warning and the build proceeds; an unreadable disk or unloadable policy
  still refuses. `FORGE_STORAGE_ENFORCE_RESERVE=1` keeps the refusal for a
  persistent self-hosted runner. Developer machines are unchanged.

- **A store-backed Secret now reaches EVERY cluster that consumes it.** A
  `FileSecrets` (or pulled local hosted) provider projects the Secrets its
  cluster workloads declare by `secret_ref` — but forge applied that
  projection once, into the env's primary kubectl context. A multi-cluster
  dev env whose second cluster also reads the Secret got nothing there, so the
  pod stalled on CreateContainerConfigError. control-plane worked around it by
  declaring the Secret a `forge.ExternalSecret` (which then blocked every
  fresh worktree's deploy preflight) and creating + mirroring it with a shell
  script, whose randomly generated HMACs then disagreed with the store values
  forge projected into the first cluster. The projection is now placed per
  consuming (cluster, namespace), with exactly the keys that cluster's
  workloads declare — the same trust boundary `RenderedSecrets` already keeps.
  A single-cluster env renders and applies exactly what it did before.

- **The dev databases exist before the first cluster workload is applied.**
  `ensureDevDatabase` already creates every declared dev DSN — including one
  an in-cluster workload reaches through `host.k3d.internal` — but it ran in
  `forge env up`'s host phase, which starts only after the cluster rollout
  converges. A cluster workload dialing a per-worktree database therefore
  crash-looped on `database "…" does not exist`, the rollout never converged,
  and the step that would have created the database never ran. The deploy
  dispatch now ensures the dev databases at the infra→cluster boundary — after
  compose / host-infra have brought the server up, before any cluster group is
  applied — so `forge env up dev` and an applying `forge env deploy dev` both
  start a fresh stack with no manual `CREATE DATABASE`. Dry runs create
  nothing; non-dev envs are untouched (the same fail-closed dev classifier).

- **`forge env up` from a linked git worktree no longer takes over and
  recreates compose infrastructure another checkout is running.** Compose names
  a project after its directory's basename and resolves relative bind mounts
  against that directory. Two worktrees laid out as `<container>/<repo>` share
  one basename, so they selected the SAME project with DIFFERENT mount sources:
  compose saw a changed config and recreated every shared container, which
  dropped every other stack's connections and left the containers mounting
  files inside that worktree.

  - New `forge.OnCompose {shared = True}`: the stack is machine infrastructure
    every worktree uses, so forge drives it from the repo's PRIMARY checkout
    (`--project-directory`, with `file` and `env_file` resolved there) from
    whichever worktree runs. An `up` from any checkout is then a no-op once the
    stack is running. A stack a worktree had already taken over is converged
    back to the primary on the next run, with one recreate.
  - New `fp.write_file(path, content, shared=True)`: writes into the primary
    checkout, so every stack's render updates the ONE copy of a file the
    shared stack mounts, instead of N diverging per-checkout copies.
  - Every compose deploy now checks container ownership first. A non-shared
    deploy whose containers carry another LIVE checkout's
    `com.docker.compose.project.working_dir` is refused before pull/up, with
    both fixes named. Containers from a checkout that no longer exists are
    adopted.

- **A cert-manager `Certificate` in the bundle now SUPPLIES the Secret it
  materialises, so the deploy preflight stops false-failing on it.** The
  render-time secret back-propagation gate recognised only `kind: Secret`
  documents as in-stream supply, so a workload mounting a Secret that a
  `Certificate` in the SAME bundle creates was reported as an undeclared
  mount. `forge env deploy e2e` refused to run on the vendored
  cloudnative-pg barman-cloud plugin, whose Certificates and the Deployment
  mounting `barman-cloud-{client,server}-tls` render in one stream, and the
  only way past it was `--skip-preflight` — which disables the image, CRD and
  live-Secret checks too.

  cert-manager writes the Secret when it reconciles the Certificate, in the
  same apply pass that creates the pods mounting it, exactly as
  `kubectl apply` orders a rendered `kind: Secret` ahead of its consumers.
  Demanding it exist beforehand made a first deploy of any cert-manager-backed workload
  unsatisfiable by construction: the thing that provisions the Secret was the
  very deploy being blocked. The advice the gate printed — declare a
  `KubeconfigSecret` or an `ExternalSecret` — was actively wrong for a
  cert-manager Secret, whose bytes cert-manager owns and would overwrite.

  Matching is on the `cert-manager.io` API group (any version), so a bundle
  on `v1alpha2` or a future `v2` is recognised without a forge change, and an
  unrelated CRD that happens to be named `Certificate` is not. A Certificate
  supplies only the one name in its `spec.secretName`; every other undeclared
  mount in the same bundle still fails.

- **The frontend bundle and image tests run in the e2e lane, on a minimal
  fixture.** The `next build` peer-pin test scaffolded a whole frontend
  (OpenTelemetry web instrumentation included) inside the unit lane's
  `go test -race ./...`, where the 7GB runner OOM-killed it (`signal: killed`
  after up to 1029s) and failed the Test job on unrelated PRs. It and the
  static-image `docker build` test now live in `internal/cli` under
  `-tags e2e`, on the e2e shards' own runners, where a missing tool is a
  failure rather than a skip. The pin test installs only what its claim
  needs (33 packages; ~35s locally for both of its builds) and still proves
  both halves: directory pins fail with `No QueryClient set`, and forge's
  post-install reconcile makes the build prerender. Each node process is
  capped at `--max-old-space-size=2048`. The e2e shard now verifies a docker
  daemon answers before the suite runs.
- **`forge tools install` never mutates a frontend's `package.json` or
  lockfile.** It used to run `npm install --save-dev @bufbuild/protoc-gen-es`
  in every frontend under `--force` — which the scaffolded verify-generated
  job passes — and in any frontend without `node_modules` yet. On a Linux
  runner npm re-saved a macOS-written `package-lock.json` without its `libc`
  entries, and `forge ci verify-generated` reported that user-owned file as
  generated-code drift; committing either OS's lockfile moved the failure to
  the other OS. The plugin is now installed only by the frontend's own
  `npm ci`, from its declared devDependency. `forge tools install` checks
  that every frontend whose buf.gen.yaml runs the local plugin declares it,
  and fails with the edit to make when one does not. `--force` reinstalls the
  Go tools only.
- **`forge ci verify-generated` no longer blames `forge generate` for a file
  an earlier step changed.** It refuses to regenerate over an
  already-modified tree and lists those paths as changed before
  `forge generate` ran, instead of reporting them as out-of-date generated
  code.
- **A Next.js frontend's tsconfig peer pins no longer split packages in the
  bundle.** The pins named package DIRECTORIES, and Next's webpack resolver
  applies tsconfig `paths` to app code: wherever a pin resolved (an ordinary
  `npm ci` in the frontend, or a Docker build at `/app`), app code bundled
  `@tanstack/react-query`'s `build/legacy` while
  `@reliantlabs/forge-web-runtime` bundled `build/modern`. Two module instances
  are two React contexts, and prerender failed with `No QueryClient set, use
QueryClientProvider to set one`. Every pin now names the package's
  declaration file (e.g. `…/@tanstack/react-query/build/modern/index.d.ts`,
  `react` → `@types/react/index.d.ts`), derived from the INSTALLED manifest,
  never hardcoded, because the entry moves inside the declared ranges
  (`@opentelemetry/sdk-trace-base` 2.0 → 2.11). Next's resolver skips a `.d.ts`
  target and Vite ignores `paths`, so bundles resolve through `exports`, while
  tsc still binds one copy of the types — which the pins remain necessary for.
  `forge project new` and `forge scaffold frontend` write them after their
  install; `forge generate` heals an existing project's directory pins
  wherever they resolve, once, and never rewrites a declaration pin.
- **The Next.js frontend Dockerfile follows `frontends[].output`.** It always
  copied `.next-prod/standalone`, which only `output: standalone` produces, so
  a `static` frontend's image (and a `server` one's) failed with
  `COPY .next-prod/standalone: not found` — and CI builds an image for every
  frontend. `static` now serves `out/` from `nginxinc/nginx-unprivileged`
  (uid 101, port 8080, mounted under `base_path`), `server` runs `next start`,
  and `standalone` keeps the node server. The build runs at the frontend's
  repository path (`/src/frontends/<name>`) instead of `/app`, installs with
  `npm ci`, and the node runners drop the bundled npm/corepack trees, which
  carried every HIGH CVE in `node:22-alpine`. The scaffold ships a
  frontend-level `.dockerignore`, since the build context is the frontend
  directory. The Dockerfile is scaffold-once: `forge project upgrade --check`
  reports the new one to existing projects.

- **ci:** verify-generated never writes the checkout; read-only commands leave .git/config alone ([#930](https://github.com/reliant-labs/forge/pull/930))
- **config:** loading validates — Load<Msg> enforces allowed_values and the role invariants ([#946](https://github.com/reliant-labs/forge/pull/946))
- **e2e:** judge forge against forge/pkg from the same commit; un-skip 17 e2e tests and fix what they hid ([#934](https://github.com/reliant-labs/forge/pull/934))
- **drainbudget:** drain knobs are Go durations, as the config loader reads them ([#951](https://github.com/reliant-labs/forge/pull/951))
- **generate:** name a legacy service the same way in compose.go, its mount and its subcommand ([#963](https://github.com/reliant-labs/forge/pull/963))
- **ci:** verify-generated's scratch copies a file listed twice once ([#955](https://github.com/reliant-labs/forge/pull/955))
- **lint:** lint.rules re-grades every convention finding, not only frontend-process-env ([#967](https://github.com/reliant-labs/forge/pull/967))
- **cli:** keep the merge driver command per worktree and report what forge wrote to shared git settings ([#931](https://github.com/reliant-labs/forge/pull/931))
- **cli:** pin-skew warning gives the refusal's remedy (embedded forge) ([#958](https://github.com/reliant-labs/forge/pull/958))
- **e2e:** stamp DevForgeRoot on the forge binary the e2e corpus tests ([#978](https://github.com/reliant-labs/forge/pull/978))
- **codegen:** lifecycle.go imports lifecyclekit only with a worker to wrap ([#977](https://github.com/reliant-labs/forge/pull/977))
- **cli:** find the forge checkout for --link-forge without a build-time path; add --forge-root ([#933](https://github.com/reliant-labs/forge/pull/933))
- **descriptor:** stamp gen/forge_descriptor.json per proto, so a merge keeps it current ([#984](https://github.com/reliant-labs/forge/pull/984))
- **serverkit:** retry the boot-probe takeover on Winsock's address-in-use code ([#976](https://github.com/reliant-labs/forge/pull/976))
- **lint:** an internal package nothing consumes yet is a pending graph warning ([#989](https://github.com/reliant-labs/forge/pull/989))
- **scaffold,generate:** drop the Prometheus/SLO/Grafana leftovers; generate --help describes today's pipeline ([#981](https://github.com/reliant-labs/forge/pull/981))
- **cluster:** repair k3d node-IP drift that a stale Ready status or unreadable docker logs hid ([#999](https://github.com/reliant-labs/forge/pull/999))
- **lint:** the format pre-pass honours the positional package paths instead of rewriting the whole project ([#935](https://github.com/reliant-labs/forge/pull/935))
- main builds again — vanguard back to v0.4.0, go1.27.3 (GO-2026-6809), e2e vet skips testdata ([#1000](https://github.com/reliant-labs/forge/pull/1000))
- **orm:** store_gen.go carries Go's generated-code banner ([#1007](https://github.com/reliant-labs/forge/pull/1007))
- k3d boot-crash recreate, hostslot ticket race; deterministic guard for the verify flake ([#960](https://github.com/reliant-labs/forge/pull/960))
- **skills:** the v0.1.47 playbook names no file forge does not scaffold ([#1003](https://github.com/reliant-labs/forge/pull/1003))
- **config:** re-deriving a loaded config no longer wipes its sections ([#1009](https://github.com/reliant-labs/forge/pull/1009))
- **observe:** trust_remote's threat model no longer names the removed tenancy feature ([#1004](https://github.com/reliant-labs/forge/pull/1004))
- **forgedelegate:** the pinned-forge cache moves by env, and the hand-off tests stand in the OS's exe ([#1010](https://github.com/reliant-labs/forge/pull/1010))
- **lint:** forge's own forge lint is green — tracing fixes in pkg/, rule precision for code no trace reaches ([#1018](https://github.com/reliant-labs/forge/pull/1018))
- **observe:** observe.Chain defaults the Deadline slot like serverkit.NewChain — nil is forge's 30s budget, NoDeadline opts out ([#1019](https://github.com/reliant-labs/forge/pull/1019))
- **scaffold:** hosted envs allow credentialed CORS so native sign-in works ([#1022](https://github.com/reliant-labs/forge/pull/1022))
- **skills:** the architecture skill fits its load budget — graph checks move to architecture/graph-checks ([#1021](https://github.com/reliant-labs/forge/pull/1021))
- **codegen:** before the first compose a graph's reach is unknown, so config_gen.k projects the default root ([#1016](https://github.com/reliant-labs/forge/pull/1016))
- **orm:** one not-found answer, caller-set timestamps kept, no silent List cap ([#1029](https://github.com/reliant-labs/forge/pull/1029))
- **config:** roots_gen.go is emitted with or without deploy/kcl envs (F9 follow-up) ([#1032](https://github.com/reliant-labs/forge/pull/1032))
- **lint:** forge lint is report-only by default; --fix never applies golangci-lint fixes, and a Go fix that breaks its package is taken back ([#1041](https://github.com/reliant-labs/forge/pull/1041))
- **frontenddeps:** pick npm ci vs install from the root npm installs at ([#1034](https://github.com/reliant-labs/forge/pull/1034))
- **contractcheck:** a forge:not-a-component package needs no Service/Deps/New shape ([#1040](https://github.com/reliant-labs/forge/pull/1040))
- **scaffold:** every frontend scaffold file is born with its hash, so forge lint skips it until edited ([#1036](https://github.com/reliant-labs/forge/pull/1036))
- **lint:** forge lint --tracing reports each rewrite in its rule's words ([#1044](https://github.com/reliant-labs/forge/pull/1044))
- **storage:** report a Go cache budget no trim can reach; child GOFLAGS keep -trimpath ([#1043](https://github.com/reliant-labs/forge/pull/1043))
- **lint:** --go-markers usage names no backticked value (TestFlagValueNamesAreOneWord, red on main) ([#1045](https://github.com/reliant-labs/forge/pull/1045))
- **pgtest:** never stop a shared server that is alive and in use; reaper spares servers still in use ([#1046](https://github.com/reliant-labs/forge/pull/1046))
- e2e suite reds — tidy before the composition type-load; e2e expectations follow #936/#962/#988/#990/#991 ([#1033](https://github.com/reliant-labs/forge/pull/1033))
- **lint:** tracing remediation and docs say --fix — lint no longer rewrites by default ([#1049](https://github.com/reliant-labs/forge/pull/1049))
- **orm:** a primary key is server-allocated only when the applied schema says so ([#1050](https://github.com/reliant-labs/forge/pull/1050))
- **lint:** no lint rewrite path touches testdata; the structured driver never hands golangci-lint --fix ([#1051](https://github.com/reliant-labs/forge/pull/1051))
- **lint:** exclude node_modules packages from golangci-lint and contract linter ([#1052](https://github.com/reliant-labs/forge/pull/1052))
- **deploy:** the release pin check skips build-only images nothing pulls ([#1054](https://github.com/reliant-labs/forge/pull/1054))
- **deploy:** render enableServiceLinks: false on every pod; enableServiceLinks opt-in (#1053) ([#1058](https://github.com/reliant-labs/forge/pull/1058))
- **tools:** forge tools install replaces a GOBIN binary atomically ([#1062](https://github.com/reliant-labs/forge/pull/1062))
- three main reds — codemod test keeps -trimpath; orm callSite stops keeping runtime.Caller's file; CHANGELOG passes prettier ([#1070](https://github.com/reliant-labs/forge/pull/1070))
- **pin:** read forge_version before validating forge.yaml, so an older forge still delegates ([#1081](https://github.com/reliant-labs/forge/pull/1081))
- main reds after #1070 — main-red override skips cancelled main runs + CRLF jq; codemod test stops offline tidy; GOBIN replace retries on Windows ([#1084](https://github.com/reliant-labs/forge/pull/1084))
- **goexec:** ExcludeNodeModules compares resolved paths on both sides ([#1072](https://github.com/reliant-labs/forge/pull/1072))
- **roots:** root help from the root's doc, root-config flags homed once, optional placeholders re-resolve, nil-guarded probes ([#1067](https://github.com/reliant-labs/forge/pull/1067))
- **storage:** worktree reaper: generated files and copies of the main checkout are not data (port of reliant#1208) ([#1071](https://github.com/reliant-labs/forge/pull/1071))
- **ci:** the main-red override matches a subtest however go test indents it ([#1089](https://github.com/reliant-labs/forge/pull/1089))
- **lint:** a gating lane that could NOT run fails forge lint; --allow-skip / lint.allow_skip accept one by name ([#1092](https://github.com/reliant-labs/forge/pull/1092))
- **observe:** observe.Chain and DefaultMiddlewares install svcerr.Interceptor innermost, idempotently ([#1091](https://github.com/reliant-labs/forge/pull/1091))
- **scaffold:** a fresh project passes its own forge lint again; the E2E Suite runs on main again ([#1094](https://github.com/reliant-labs/forge/pull/1094))
- **cloud identity:** --return-code for invite/reset, Mail: in status; managed-identity skill tells the scope truth ([#1087](https://github.com/reliant-labs/forge/pull/1087))
- **roots:** what runRoot reads is every root's reach; //forge:group declares a group command's help ([#1096](https://github.com/reliant-labs/forge/pull/1096))
- **cloud:** act on why the control plane refused the credential ([#1098](https://github.com/reliant-labs/forge/pull/1098))
- **scaffold:** every scaffold noun leaves the project lint-green; vite-spa has zero eslint warnings ([#1099](https://github.com/reliant-labs/forge/pull/1099))
- **generate:** resolve foreign embeds in deps.go roles, not only contract.go ([#1109](https://github.com/reliant-labs/forge/pull/1109))
- **scaffold:** a service in a project that composes its processes gets no workload of its own ([#1088](https://github.com/reliant-labs/forge/pull/1088))
- main's reds — bridge skew counts only source edits; e2e shard writes outside the checkout; kalshi fixture; pre-commit; Windows postgres cache ([#1113](https://github.com/reliant-labs/forge/pull/1113))
- **lint:** optional-deps-guard follows guards through same-package helpers ([#1086](https://github.com/reliant-labs/forge/pull/1086))
- **scaffold:** every --disable shape generates, builds and lints after project new ([#1105](https://github.com/reliant-labs/forge/pull/1105))
- **removalguard:** allow SF10's store-source tests the tenants/ KV path; reword an RBAC comment ([#1125](https://github.com/reliant-labs/forge/pull/1125))
- **cluster:** the ESO envtest test is !windows, like controllertest; deadcodeguard's windows load is sound again ([#1128](https://github.com/reliant-labs/forge/pull/1128))
- **removalguard:** allow SF4's vendored ESO CRD, chart rbac values and skill; reword a comment ([#1132](https://github.com/reliant-labs/forge/pull/1132))
- **codemod:** connect-errors sees an As-style helper as a \*connect.Error reader ([#1137](https://github.com/reliant-labs/forge/pull/1137))
- **ci:** prettier-format CHANGELOG.md so Quick checks is green on main ([#1134](https://github.com/reliant-labs/forge/pull/1134))
- **project new:** exit non-zero when the project's own first generate fails ([#1130](https://github.com/reliant-labs/forge/pull/1130))
- **mocks:** resolve a role embedded from another file of the same package ([#1144](https://github.com/reliant-labs/forge/pull/1144))
- **project new:** the scaffold applies the feature graph, the loader's own rule ([#1138](https://github.com/reliant-labs/forge/pull/1138))
- **changelog:** drop a doubled blank line so pre-commit prettier passes on main
- **ci:** CHANGELOG.md is formatted only by the release, its only writer ([#1152](https://github.com/reliant-labs/forge/pull/1152))
- **graph:** node names split on words — GitHubAccessLoop is github_access_loop ([#1141](https://github.com/reliant-labs/forge/pull/1141))
- **env down:** remove every owned compose container when one recorded container is already gone ([#1150](https://github.com/reliant-labs/forge/pull/1150))
- **templates:** the scaffolded dev stack pulls nothing from Docker Hub ([#1148](https://github.com/reliant-labs/forge/pull/1148))
- **removalguard:** allow the public OpenBao edge's tenants/ path layout (SF8) ([#1163](https://github.com/reliant-labs/forge/pull/1163))
- **contract:** mock_gen.go's header names the file it was read from (deps.go, not always contract.go) ([#1164](https://github.com/reliant-labs/forge/pull/1164))
- **tierguard:** the render child runs this forge, not a delegated twin, and owns its git identity ([#1167](https://github.com/reliant-labs/forge/pull/1167))
- **lint:** funlen in HostedProvider.wait and runConfigProtoPackage, nestif in the latter ([#1168](https://github.com/reliant-labs/forge/pull/1168))
- **codemod:** config-proto-package rewrites the old proto package as a Go string literal ([#1179](https://github.com/reliant-labs/forge/pull/1179))
- **secrets:** import --dry-run checks GSM for existing values; verify --against gsm: --map needs no declared ExternalSecret ([#1183](https://github.com/reliant-labs/forge/pull/1183))
- **db:** forge_ro is safe by construction — SQL forge:secret / forge:readable, fail-closed credential columns, lint --db-grants ([#1172](https://github.com/reliant-labs/forge/pull/1172))
- **frontend:** declare warning-hover in both themes; every library token must be declared by each theme (F9-7) ([#1178](https://github.com/reliant-labs/forge/pull/1178))
- **rescaffold:** re-creating CI workflows runs the CI step alone, not a full forge generate that needed every codegen toolchain ([#1188](https://github.com/reliant-labs/forge/pull/1188))
- **storage:** record a Go-cache trim its deadline stopped; forge storage gocache runs the Go caches alone ([#1175](https://github.com/reliant-labs/forge/pull/1175))
- **storage:** hold the Go build cache budget on a busy machine; skip containers removed mid-gc ([#1191](https://github.com/reliant-labs/forge/pull/1191))
- **generate:** generate hooks run with the go.mod-pinned codegen tools on PATH, like forge's own buf step ([#1193](https://github.com/reliant-labs/forge/pull/1193))
- **narrow-deps:** goimports-clean output and interfacebloat warning ([#1198](https://github.com/reliant-labs/forge/pull/1198))
- **codemod:** narrow-deps names a Service-collision after the field; config-proto-package moves the proto/config tree path ([#1195](https://github.com/reliant-labs/forge/pull/1195))
- **env:** write the config probes in a private subdirectory, never into the env's KCL package ([#1204](https://github.com/reliant-labs/forge/pull/1204))
- **disown:** a hand-written hooks barrel is disownable — the advice generate prints for it no longer dead-ends ([#1202](https://github.com/reliant-labs/forge/pull/1202))
- **pin:** version-skew messages name the project's pinned .tools/bin/forge, with the exact args, before the go run form ([#1208](https://github.com/reliant-labs/forge/pull/1208))
- **lint:** forge lint's golangci-lint lane also lints files behind project build tags ([#1205](https://github.com/reliant-labs/forge/pull/1205))
- **generate:** a source-derived file (mock_gen.go, decorator, test harness) is refreshed even when the heal guard would leave it, so a stale one never blocks its own regeneration ([#1210](https://github.com/reliant-labs/forge/pull/1210))
- **lint:** split generateFrontendNav per frontend kind, check submatch length, register .forge/runtime-config in the skills validator ([#1218](https://github.com/reliant-labs/forge/pull/1218))
- main green — internal/cli golangci findings; skills validator knows .forge/runtime-config ([#1214](https://github.com/reliant-labs/forge/pull/1214))
- **obs:** the process exit code is the document's exit_code on every path; skill list <group> expands sub-skills ([#1223](https://github.com/reliant-labs/forge/pull/1223))
- **lint:** the build-tag passes skip the tools tag and tool-pin files ([#1224](https://github.com/reliant-labs/forge/pull/1224))
- **config:** a frontend config bool reads "false" as false, not true ([#1216](https://github.com/reliant-labs/forge/pull/1216))
- **web-runtime:** 0.9.1 — attribution waits for its own consent; first-touch option ([#1225](https://github.com/reliant-labs/forge/pull/1225))
- **storage:** the Go build cache trim never deletes an entry inside the 2h floor, even over budget ([#1231](https://github.com/reliant-labs/forge/pull/1231))
- **observe:** OTLP/HTTP exporters retire idle connections before the collector does ([#1232](https://github.com/reliant-labs/forge/pull/1232))
- **obsdash:** frontend dashboards and alerts filter on the service.name the runtime reports ([#1241](https://github.com/reliant-labs/forge/pull/1241))
- **storage:** hold the Go build cache cutoff back to the start of the oldest running Go build ([#1243](https://github.com/reliant-labs/forge/pull/1243))
- **storage:** the Go cache trim re-checks an entry's mtime before unlinking it, and removes least recently used first ([#1245](https://github.com/reliant-labs/forge/pull/1245))
- **cluster:** hold the secret stages until the API server admits the SecretStores (SC7 D1) ([#1249](https://github.com/reliant-labs/forge/pull/1249))
- **openbao:** the pre-rollout widen Job skips a store that still answers in plaintext (SC7 D2) ([#1250](https://github.com/reliant-labs/forge/pull/1250))
- **cli:** refuse a release that can only come out empty before building anything (SC7 D3) ([#1251](https://github.com/reliant-labs/forge/pull/1251))
- **cli:** forge env deploy refuses -D instead of silently ignoring it (SC7 D4) ([#1253](https://github.com/reliant-labs/forge/pull/1253))
- **openbao:** the widen test builds the child's environment instead of reading the ambient one ([#1257](https://github.com/reliant-labs/forge/pull/1257))
- **obsquery:** removalguard is green again — the hosted observability database is not 'tenant' in forge's own names ([#1263](https://github.com/reliant-labs/forge/pull/1263))
- **frontenddeps:** the declared dev_runner's own lockfile wins beside another manager's ([#1215](https://github.com/reliant-labs/forge/pull/1215))
- **deploy:** OnBucket uploads entrypoints no-cache and assets immutable by default ([#1260](https://github.com/reliant-labs/forge/pull/1260))
- **frontend:** the mock fixture freshness guard is emitted only beside mock fixtures ([#1265](https://github.com/reliant-labs/forge/pull/1265))
- **release:** start remote composition deadline after local rendering
- **deadcodeguard:** test-support packages and promoted fields judged soundly; obs metrics exemplars --group; fresh scaffolds lint-clean again ([#1271](https://github.com/reliant-labs/forge/pull/1271))
- **disown:** a disowned hooks barrel is not retired as obsolete ([#1277](https://github.com/reliant-labs/forge/pull/1277))
- **kcl:** forge kcl eval keeps KCL's declared key order and number text ([#1278](https://github.com/reliant-labs/forge/pull/1278))
- **cluster:** run the fake kubectl un-instrumented under -race ([#1280](https://github.com/reliant-labs/forge/pull/1280))
- **release:** bind native image outputs to their compiled consumers
- **lint:** a --scope holding only build-tagged Go files is linted under its tag instead of failing golangci-lint's default pass ([#1282](https://github.com/reliant-labs/forge/pull/1282))
- **cli:** --allow-version-skew is accepted by every command the pin hand-off takes ([#1283](https://github.com/reliant-labs/forge/pull/1283))
- **migratekit:** a migration the schema already passed names the fix for a MERGED file, not only a rename ([#1284](https://github.com/reliant-labs/forge/pull/1284))
- **db:** every migration allocator clears the default branch's tip, not just the directory ([#1286](https://github.com/reliant-labs/forge/pull/1286))
- **lint:** a --scope with no compiled Go skips the Go lanes instead of failing golangci-lint ([#1287](https://github.com/reliant-labs/forge/pull/1287))
- **release:** bind auxiliary inputs to verified producer outputs
- **release:** canonicalize OCI references carrying tag and digest
- **release:** backfill-migrations --dry-run counts the manifests it would record ([#1291](https://github.com/reliant-labs/forge/pull/1291))
- **obsdash:** ServiceAnomaly's summary quotes no signal label; the alert is one per service and release ([#1292](https://github.com/reliant-labs/forge/pull/1292))
- **release:** declare generated resize ownership and native init slots
- **deploy:** ask the control plane's features before declaring any optional shape part, not only frontend telemetry ([#1298](https://github.com/reliant-labs/forge/pull/1298))
- **web-runtime:** a /node-only consumer no longer installs react, Connect or protobuf — they are optional peers (0.10.2) ([#1299](https://github.com/reliant-labs/forge/pull/1299))
- **lint:** main green — argument-limit in the release migration guards, kcleval needs no contract, removalguard-clean flux envtest and OTLP stringValue ([#1300](https://github.com/reliant-labs/forge/pull/1300))
- **lint:** e2e-tagged test files lint clean — ctx first, ID initialism, dead helpers removed ([#1301](https://github.com/reliant-labs/forge/pull/1301))
- **lint:** forgeconv-deps-are-interfaces passes a slice or map of data structs, as it passes the bare struct ([#1302](https://github.com/reliant-labs/forge/pull/1302))
- **identity:** a member the pass just created gets its sign-in code without reading its credentials ([#1303](https://github.com/reliant-labs/forge/pull/1303))
- **frontend:** keep package-lock in step when generate edits dependency ranges ([#1237](https://github.com/reliant-labs/forge/pull/1237))
- **deploy:** an optional Secret reference is pinned and key-checked once its Secret is present ([#1304](https://github.com/reliant-labs/forge/pull/1304))
- **scaffold:** a worker or operator subcommand compiles on a project that owns its composition ([#1306](https://github.com/reliant-labs/forge/pull/1306))
- **frontend-config:** a cross-repo runtime_config must state its mode selector ([#1307](https://github.com/reliant-labs/forge/pull/1307))
- **storage:** preserve retention settings owned by other Forge versions ([#1308](https://github.com/reliant-labs/forge/pull/1308))
- **deploy:** the live preflight counts a Secret a cert-manager Certificate or ExternalSecret in the same release issues; env render binds the env's release ([#1310](https://github.com/reliant-labs/forge/pull/1310))
- **release:** a release-bound build refuses a version already cut from another source, before building — not only one already promoted ([#1311](https://github.com/reliant-labs/forge/pull/1311))
- **lint:** --frontend-stores reads every frontend's src/store/ and flags clients, not enums ([#1312](https://github.com/reliant-labs/forge/pull/1312))
- **removalguard:** main green — a secret-pin fixture and a comment no longer name removed tenancy and AUTH_MODE ([#1315](https://github.com/reliant-labs/forge/pull/1315))
- **hooks:** a hook-kind flip names its stale starter test rows (generate + lint --conventions); forge:query-scope keys a custom read under its entity ([#1316](https://github.com/reliant-labs/forge/pull/1316))
- **generate:** an adopted frontend's package.json is raised to the web-runtime floor with its lockfile, unless the project disowned it ([#1321](https://github.com/reliant-labs/forge/pull/1321))
- **openbao:** converge retries connection-level failures and quotes the real response ([#1325](https://github.com/reliant-labs/forge/pull/1325))
- **skills:** deploy/plan SKILL.md ends in one newline (main's pre-commit end-of-file hook is red) ([#1332](https://github.com/reliant-labs/forge/pull/1332))
- **cloud:** name a credential by its display prefix everywhere, never by value ([#1335](https://github.com/reliant-labs/forge/pull/1335))
- **build:** docker builds are reproducible — SOURCE_DATE_EPOCH from the inputs' last commit, no provenance ([#1336](https://github.com/reliant-labs/forge/pull/1336))
- **tooling:** task fmt:web runs the pre-commit hook's pinned prettier over the files the hook formats ([#1330](https://github.com/reliant-labs/forge/pull/1330))
- **e2e:** e2e and the scaffold smoke install this checkout's web-runtime through a local npm overlay registry ([#1333](https://github.com/reliant-labs/forge/pull/1333))
- **hooks:** the generated hooks header no longer claims every app has a MutationCache in src/lib/query-client.ts ([#1331](https://github.com/reliant-labs/forge/pull/1331))
- **e2e:** main's E2E Suite green — entity seams accept the generic query hooks; graph tests gate the warn-first rules they pin ([#1309](https://github.com/reliant-labs/forge/pull/1309))
- **cluster:** k3d clusters boot on hosts without /dev/kmsg ([#1338](https://github.com/reliant-labs/forge/pull/1338))
- **obsquery:** a metric with no data in scope is an empty series with a metric_absent warning, not an error ([#1340](https://github.com/reliant-labs/forge/pull/1340))
- **obs:** forge obs sessions leads with the app and start time, not the session id ([#1341](https://github.com/reliant-labs/forge/pull/1341))
- **obs:** a cluster-only env is never answered from the local ClickStack; a stale forge login names forge logout; a timed-out shutdown flush is WARN ([#1344](https://github.com/reliant-labs/forge/pull/1344))
- **generate:** a cached no-op's skip line never mentions disowned files ([#1347](https://github.com/reliant-labs/forge/pull/1347))
- **obs:** cloud obs commands read the env's control plane from a stamped target, not a KCL render before the first RPC ([#1349](https://github.com/reliant-labs/forge/pull/1349))
- **obs:** strip terminal escapes from forge obs output; escape Slack mrkdwn in alert templates ([#1351](https://github.com/reliant-labs/forge/pull/1351))
- **frontenddeps:** a lockfile refresh no longer leaves node_modules claiming a version it never installed ([#1348](https://github.com/reliant-labs/forge/pull/1348))
- **cluster:** forge cluster connect stops sending the auth key the control plane reserved ([#1353](https://github.com/reliant-labs/forge/pull/1353))
- **release:** compile native OpenBao provider snapshot ownership
- **observability:** assemble dashboards from rendered workloads ([#1355](https://github.com/reliant-labs/forge/pull/1355))
- **render:** chart objects in forge env render carry the namespace they deploy into ([#1357](https://github.com/reliant-labs/forge/pull/1357))
- **generate:** install a missing frontend's buf TS plugins instead of refusing ([#1361](https://github.com/reliant-labs/forge/pull/1361))
- **pgtest:** own the embedded-postgres temp log instead of deleting whatever appeared during Start ([#1368](https://github.com/reliant-labs/forge/pull/1368))
- **secrets:** a template-only ExternalSecret renders deletionPolicy Merge, so ESO creates its Secret ([#1370](https://github.com/reliant-labs/forge/pull/1370))
- **project:** a fresh scaffold's task test works, project new prints the runnable --link-forge command, and long first-run steps report progress ([#1374](https://github.com/reliant-labs/forge/pull/1374))
- **release:** prepare archived ledger before remote lookup deadline ([#1375](https://github.com/reliant-labs/forge/pull/1375))
- **lint:** forge-config-deps skips forge:not-a-component packages ([#1376](https://github.com/reliant-labs/forge/pull/1376))
- **alerting:** cap rules per env and make an over-cap env loud ([#1377](https://github.com/reliant-labs/forge/pull/1377))
- **cli:** forge no longer re-opens its own go-run executable by path from the Go build cache ([#1393](https://github.com/reliant-labs/forge/pull/1393))
- **upgrade:** format every codemod's output to the project's linters in one shared step; make --skip codemods work and name what it leaves ([#1397](https://github.com/reliant-labs/forge/pull/1397))
- **kcl:** pin kcl-lang.io/lib back to v0.13.1 so KCL pins agree ([#1396](https://github.com/reliant-labs/forge/pull/1396))
- **deploy:** --claimable skips the hosted shape band and checks the claimable caps instead ([#1382](https://github.com/reliant-labs/forge/pull/1382))
- **frontenddeps:** drive pnpm frontends correctly — gate rows, audit, installs, and pnpm 12 lockfiles ([#1395](https://github.com/reliant-labs/forge/pull/1395))
- **k3d:** the boot-crash test kills only the cluster it means to; a boot crash shows k3d's entrypoint log ([#1063](https://github.com/reliant-labs/forge/pull/1063))
- **storage:** size Go cache entries by the disk they occupy, and give the golangci-lint cache its own budget ([#1386](https://github.com/reliant-labs/forge/pull/1386))
- **upgrade:** never re-create a scaffold-once file the ledger records as deleted, declined or disowned ([#1392](https://github.com/reliant-labs/forge/pull/1392))
- **storage:** Go cache trims spare the executables of live processes; storage is never handed to a pinned forge ([#1394](https://github.com/reliant-labs/forge/pull/1394))
- **alerting:** schedule rules at a fixed rate, not interval-after-finish ([#1399](https://github.com/reliant-labs/forge/pull/1399))
- **release:** a snapshot binding keeps the tag its consumer declared, so sealing a pinned image rolls nothing ([#1390](https://github.com/reliant-labs/forge/pull/1390))
- **obsdash:** keep service inventory out of shared project fragments ([#1402](https://github.com/reliant-labs/forge/pull/1402))
- **merge-driver:** a merge forge did not do fails loudly, and a vanished driver reinstalls itself ([#1383](https://github.com/reliant-labs/forge/pull/1383))
- **gate:** align KCL 0.13.2 pins and classify svcerr.New ([#1410](https://github.com/reliant-labs/forge/pull/1410))
- **generate:** the mid-run guard judges the forge that ran, not whatever sits at its path afterwards ([#1055](https://github.com/reliant-labs/forge/pull/1055))
- **secrets:** judge shadow targets and disjoint Merge owners correctly ([#1413](https://github.com/reliant-labs/forge/pull/1413))
- **guards:** distinguish supported external protocols from removed features ([#1418](https://github.com/reliant-labs/forge/pull/1418))
- **openbao:** share smoke API state across runner UIDs ([#1419](https://github.com/reliant-labs/forge/pull/1419))
- **ci:** provision Task for full CLI fixtures and model executable merge drivers ([#1420](https://github.com/reliant-labs/forge/pull/1420))
- **lint:** correct scoped cleanup, Unicode and cache fixture diagnostics ([#1423](https://github.com/reliant-labs/forge/pull/1423))
- **obsdash:** make the constant local overview a user-owned scaffold ([#1421](https://github.com/reliant-labs/forge/pull/1421))
- **storage:** compile cache safety tests on Windows and Darwin ([#1416](https://github.com/reliant-labs/forge/pull/1416))
- **hosting:** secure first deployment and concurrent human logout ([#1426](https://github.com/reliant-labs/forge/pull/1426))
- **obs:** resolve query location from the selected environment ([#1429](https://github.com/reliant-labs/forge/pull/1429))
- **telemetry:** keep mouse events in replay and preserve action-to-RPC context ([#1428](https://github.com/reliant-labs/forge/pull/1428))
- **kcl:** isolate project-root renders through kcl eval ([#1430](https://github.com/reliant-labs/forge/pull/1430))
- **contract:** recognize wrapped worker lifecycle consistently ([#1431](https://github.com/reliant-labs/forge/pull/1431))
- **bundle:** gate Flux rollout trees on awaited ExternalSecret health ([#1414](https://github.com/reliant-labs/forge/pull/1414))
- **redact:** redact env-style secret names, --flag values, AWS secrets and PEM private keys ([#1433](https://github.com/reliant-labs/forge/pull/1433))
- **deploy:** preflight counts a CRD the bundle installs as served ([#1434](https://github.com/reliant-labs/forge/pull/1434))
- **guards:** allow the live forge mcp server in the debug skill and OTLP stringValue in the telemetry smoke ([#1438](https://github.com/reliant-labs/forge/pull/1438))
- **release:** raise the shape bound to 512 KiB ([#1436](https://github.com/reliant-labs/forge/pull/1436))
- **obs,generate:** RPC metrics always recorded, hardened browser trace adoption, deployed-scoped overview, generate hooks on the final tree ([#1440](https://github.com/reliant-labs/forge/pull/1440))
- **hosting:** delegated capabilities skip hosted project binding ([#1442](https://github.com/reliant-labs/forge/pull/1442))
- **generate:** buf never times out compiling its plugins ([#1444](https://github.com/reliant-labs/forge/pull/1444))
- **hostinfra:** host postgres initdb names its locale (C, UTF8) instead of reading LANG/LC\_\* ([#1445](https://github.com/reliant-labs/forge/pull/1445))
- **login:** an org-bound control plane's browser login takes the delegated path instead of failing ([#1447](https://github.com/reliant-labs/forge/pull/1447))
- **generate:** forge project new works on a machine with no buf installed ([#1448](https://github.com/reliant-labs/forge/pull/1448))
- **generate:** the dev bridge builds the linked forge-web-runtime when its dist/ is missing or older than src/ ([#1449](https://github.com/reliant-labs/forge/pull/1449))
- **cli:** --dry-run writes nothing, forge never configures a repository it is merely inside, and env shape waits out a concurrent generate ([#1450](https://github.com/reliant-labs/forge/pull/1450))
- **lint:** the buf lint lane runs the pinned buf from forge's tool cache when PATH has none ([#1451](https://github.com/reliant-labs/forge/pull/1451))
- **env up:** --target starts only the optional infra a target names or requires, and the plan lists the shared infra it starts ([#1452](https://github.com/reliant-labs/forge/pull/1452))
- **project:** project new links an unreleased forge to its checkout itself; a linked project's forge_version follows the checkout ([#1453](https://github.com/reliant-labs/forge/pull/1453))
- **skills:** TestSkillsPathReferencesExist accepts .forge/generate-hooks logs; project memory names `forge project upgrade list` ([#1458](https://github.com/reliant-labs/forge/pull/1458))
- **guards:** main's tierguard and removalguard pass again ([#1459](https://github.com/reliant-labs/forge/pull/1459))
- **windows:** slash-form lint paths, case-folding component collisions and PATHEXT-aware test fakes so the Windows -short tier passes ([#1462](https://github.com/reliant-labs/forge/pull/1462))
- **merge-driver:** find forge.exe and treat any regular file as runnable on Windows, so the driver delegates to the pinned forge there ([#1463](https://github.com/reliant-labs/forge/pull/1463))

## [0.1.11] - 2026-09-01

Patch release. The root CLI (`v0.1.11`) and the runtime library
(`pkg/v0.1.11`) are tagged as always — on adjacent commits, `pkg` on the
release commit and the root tag one commit later on the require bump.

This release bounds the parallel-dev-stack port allocator, teaches the
block registry what kind of key it is holding, and repairs two k3d
failures that presented as something other than what they were.

### Added

- **`dev_stack:` in `forge.yaml`** — `max_stacks` (default 8: the primary
  checkout plus seven worktrees) and `block_size` (default 100, the
  historical hardcoded quantum). The parallel-stack ceiling was
  previously stated twice and tied together nowhere: the allocator was
  unbounded while a project pre-maps host ports at cluster-CREATE time,
  so a worktree past the last mapped block allocated cleanly and then
  failed later as "gateway unreachable". `AllocateBlock` now refuses a
  NEW block past the ceiling with the remedy in the error. An EXISTING
  entry always resolves regardless — an issued block is baked into k3d
  mappings and the dev IdP's `iss` claim and redirect URIs, so lowering
  the ceiling must never move a port already handed out.
- **`forge env devstack prune`** reclaims blocks whose git worktree no
  longer exists, which is what keeps the now-finite block range from
  filling with leaked entries. Dry-run by default. It never touches a
  plain port-block key or the default key, and if enumerating live
  worktrees fails for any reason it reclaims nothing.
- **`fp.dev_stacks()` KCL builtin** — the roster of registered dev-stack
  keys, so a module generating one config block per running stack never
  parses `.forge/blocks.json` itself. It returns EMPTY on a read-only
  render, which keeps `forge generate` a pure function of committed
  inputs; otherwise a generated tracked file would capture whichever
  worktrees happened to exist on that machine.
- **`forgeconv-allocate-port-spacing`** — two `allocate_port` base
  literals congruent modulo `block_size` collide at the block equal to
  their separation. The rule fires only when that block is reachable at
  the project's configured `max_stacks`, which keeps it actionable
  rather than flagging every latent pair.

### Fixed

- **Rendering or deploying a cloud env no longer claims a local port
  block.** `forge env render` / `forge env deploy` armed the persistent
  `fp.allocate_port` block registry for every env, so rendering prod from a
  linked worktree registered a new `prod-<worktree>` block in the primary
  checkout's `.forge/blocks.json`. That leaked one permanent block per
  throwaway worktree, went unseen by `--fail-on-write` because the registry
  sits outside the worktree, and failed the render outright once the registry
  reached `dev_stack.max_stacks`. These commands now claim a block only when
  the env's declaration runs on this machine: a k3d cluster, a host, compose
  or host-infra service, or a workload on a local context. Otherwise
  `allocate_port` returns its base port and nothing is written. `forge env up`
  is unchanged, including `forge env up prod --target <frontend>`.
- **A stale k3d serverlb upstream no longer reads as a flaky cluster.**
  k3d's serverlb is nginx configured with the server node's NAME and no
  `resolver` directive, so it resolves each upstream once at startup and
  caches it for the process lifetime. When the node later gets a
  different Docker IP, nginx keeps proxying to the cached address; with
  `max_fails=1 fail_timeout=10s` the symptom is not a clean outage but
  ~10-second "connection refused" windows that recover on their own.
  Forge now compares container start times and refreshes the load
  balancer before the API probe and after `k3d cluster start`.
- **A declared `api_port` is no longer dropped** for clusters that also
  name a k3d config file. `k3d cluster create --config` accepts no
  per-flag settings, so the value parsed, validated, and then did
  nothing while k3d picked a random host port. Where the config file
  already sets `kubeAPI.hostPort`, the file wins if they agree and forge
  refuses if they disagree.
- **The cluster health probe reports why it failed.** It previously
  collapsed every distinguishable failure into a bare false, after which
  forge printed "the API is still starting" — a diagnosis it had never
  established.
- **A node sampled moments after restart is no longer misreported as
  dead.** k3d's entrypoint runs its own setup before it execs k3s, so
  "no k3s process" must now persist for a grace period before counting
  as exited.
- **The block registry distinguishes a dev-stack key from a plain
  port-block key.** A bare `{key: block}` map could not, so a generator
  reading it raw emitted a dev NATS account for a prod web port into a
  tracked config file. The legacy bare-int form is still accepted.
- **A frontend `npm install` is retried once during
  `forge project new`.** A single transient registry failure previously
  degraded into a scaffold with no `node_modules`, discovered much later
  as some other tool reporting a package it could not find.

## [0.1.10] - 2026-08-28

Patch release. The root CLI (`v0.1.10`) and the runtime library
(`pkg/v0.1.10`) are tagged as always — on adjacent commits, `pkg` on the
release commit and the root tag one commit later on the require bump.

v0.1.9 made a deploy fail when a workload never became ready. This
release fixes the two ways that new strictness, and `forge generate`,
could report a failure that had not happened.

### Fixed

- **A successful deploy is no longer failed by waiting on one-shot Jobs
  that were never applied.** forge names a one-shot Job by its spec hash,
  but the rollout wait unioned the manifest-derived (hashed) names with a
  caller-supplied list that derived the UNHASHED entity names. Those names
  matched no object in the namespace, `kubectl wait` errored on each, and
  v0.1.9's policy — correctly, for a Job that genuinely did not run —
  turned that into a failed deploy. A real prod deploy applied 201
  objects, rolled all 13 Deployments, completed both one-shot Jobs, and
  was still reported as failed. The wait set is now every `kind: Job` in
  the stream the apply just sent and nothing else: authoritative by
  construction, already filtered by `--target` and scoped to the right
  cluster. A Job that was applied and then FAILED still fails the deploy,
  and a Job that failed to APPLY is still caught by the kind-agnostic
  apply-completeness check.

- **`forge generate` no longer leaks machine-local state into tracked
  files, and `forge lint` no longer fights the generator over `gen/`.**
  Evaluating a KCL module fires every `file.write` in it, bypassing
  forge's write chokepoint, so a generate on a clean checkout could emit
  bytes derived from a gitignored registry — two developers on the same
  commit produced different output. Generate-path renders now revert any
  tracked file that went clean → dirty across them.

## [0.1.9] - 2026-08-28

Patch release. The root CLI (`v0.1.9`) and the runtime library
(`pkg/v0.1.9`) are tagged as always — on adjacent commits, `pkg` on the
release commit and the root tag one commit later on the require bump.

The theme is deploys that report the truth. `forge env deploy` could
previously exit 0 over an environment that never came up, in two
independent ways: a workload that never became ready was a warning, and
a kubectl apply that confirmed fewer objects than were rendered went
unnoticed entirely.

### Added

- **`RolloutPolicy`: a deploy now fails when a workload never becomes
  ready.** `forge env deploy` printed a warning and exited 0 when a
  Deployment or a one-shot Job failed to roll out, so a prod deploy
  reported success over a broken environment — the failure surfaced
  later, somewhere else, looking like a different bug. Readiness is now
  part of what "deployed" means.

  Four flags govern it: `--rollout wait|warn|skip` (the previous
  exit-0-on-failure behavior is still reachable as `warn`, and `skip`
  opts out), `--rollout-timeout` (default raised from 60s to 5m, since
  60s failed honest-but-slow rollouts), `--rollout-fail-fast`, and
  `--rollout-order`.

  A failed Job now fails the deploy rather than being ignored, and it
  fails as soon as Kubernetes says so: both the `complete` and the
  `failed` conditions are watched, so a Job that has already failed no
  longer burns the full timeout before reporting it.

- **`forge env up` resolves GitSource frontends.** Only build and deploy
  did, so a frontend declared with a cross-repo `source:` dev-served by
  running npm in the project root — against the wrong tree, or against
  no frontend at all. `up` now resolves the source like its siblings.

### Fixed

- **A deploy fails when kubectl confirms fewer objects than were
  rendered.** The apply step trusted a zero exit code and never compared
  what came back against what went in. In the v1.5.6 incident a prod
  deploy applied 103 of 105 rendered objects and reported success; the
  two missing objects were found by hand, much later. The count is now
  checked, and a short apply is a failed deploy.

### Changed

- The toolchain moves to go 1.27, and the govulncheck pin rises to
  v1.7.0. These are one change, not two: v1.1.4 vendors an `x/tools`
  that panics under 1.27, so the old pin cannot scan the new toolchain.
- CI caches each Go module separately, rather than treating the
  multi-module repo as one cache key.
- Scaffold guidance now tells the reader to FIX forge when forge is what
  stands in the way, instead of working around it. A workaround plus a
  TODO is the outcome that rule exists to prevent — it buries the signal
  that tells us what to fix.

## [0.1.8] - 2026-08-27

Patch release. The root CLI (`v0.1.8`) and the runtime library
(`pkg/v0.1.8`) are tagged together, as always.

Everything under [Unreleased] below ships in this release: `forge env
render`, the cluster-health and object-collision doctor checks, the
`forge.dev/env` ownership stamp on every rendered object, seedplan tuple
and union support, and the testreport package.

## [Unreleased]

### Added

- **`forge env render <env>` — read what an environment renders, without
  deploying it.** There was no supported way to ask "what objects does this
  environment own". `kcl run` fails on a real project (it needs forge's
  `kcl_plugin.forge` harness), `forge doctor` renders every environment and
  reports a count, and `forge env deploy --dry-run` is the deploy command:
  it resolves a kubectl context, runs the declared-cluster guard, and refuses
  outright when the recorded build is behind HEAD. So the answer got
  reconstructed by hand. One audit read 1,886 lines of KCL and inferred each
  workload's target lexically — HOST from the presence of a `host =` block,
  cluster from a `k8s = K8sOverrides{cluster = ...}` override a thousand
  lines further down. One misread there deletes the wrong object out of the
  wrong cluster.

  The command prints the manifests a deploy would apply as a `---`-separated
  YAML stream, each document preceded by a `# cluster:` comment naming where
  it lands — a comment, so the stream still pipes into `kubectl diff -f -`.
  Attribution matters because an environment renders ONE stream and may
  deploy it to several clusters (control-plane's dev: most workloads on
  k3d-control-plane, workspace-proxy on k3d-cp-daemon), and it is not
  modelled a second time here: each document is handed to
  `internal/cluster.ScopeManifestsToGroup`, the function that performs the
  routing at deploy time, once per cluster. A document replicated to every
  cluster (an unattributed Namespace) is printed once with both named, so
  the object count equals the render's own — `forge doctor`'s 341 across
  control-plane's five environments is 30 + 71 + 58 + 76 + 106. `--cluster`
  narrows to exactly one cluster's stream; `--list` gives the inventory view;
  `--kind` / `--name` / `--target` narrow further; a non-zero exit carries
  the KCL error, so it works as a CI gate.

  **It does not claim to be pure, because it cannot be.** KCL evaluates
  `file.write` during rendering, so a project whose deploy KCL generates a
  file writes it every time anything renders — control-plane's dev main.k
  calls `nats.write_conf`, and `forge doctor` has been rewriting
  `deploy/nats/nats.conf` on every run all along. forge has no hook to
  suppress a project's own writes: the write happens inside the embedded KCL
  runtime, which has no read-only mode, and imposing one from outside
  (rendering from a copy of the tree, sandboxing the process) is neither
  portable nor cheap. So the command reports instead of promising: it stats
  the project tree before and after and names every file that changed, and
  `--fail-on-write` turns that into a non-zero exit for callers that need
  the guarantee. What forge CAN suppress it does — its own resolve_port
  store write is reverted, content and mtime, so it never shows up in the
  report as forge blaming the render for forge.

- **`forge ci verify-test-run` — a green suite that ran almost nothing is now
  visible.** A Go suite that skips its way through exits 0 and reads as green.
  Measured on one real package, one environment variable apart: 9 pass / 124
  skip without `DATABASE_URL`, 103 pass / 1 skip with it — same exit code, 7%
  of the tests, and nothing in the pipeline had a word to say about it.

  The new command reads the run's own `go test -json` output — from a pipe or
  `--from a-file` — and reports the packages whose pass therefore proves
  nothing. It runs no tests: `forge test` was removed precisely because a
  second spelling of the project's suite reports on a different suite than the
  one the project runs, so this reads the record of the run that already
  happened. On a 176-package, 482 MB stream it takes 2.5 seconds.

  Two rules, because skips are legitimate and a gate that fires on every skip
  gets switched off: `zero-evidence` (every test in the package skipped — no
  sample-size floor, "none of them ran" is unambiguous at any size) and
  `mass-skip` (more than `--max-skip-ratio`, default 0.5, of at least
  `--min-tests`, default 5). Healthy packages are never listed. Across the 112
  tested packages of the reference project in its broken environment the pair
  reports five, and the ratios above the line are 1.00 / 0.95 / 0.80 / 0.60 /
  0.56 against a next-highest of 0.20 — the threshold sits in an empty band,
  not through the middle of a crowd.

  Genuinely-expected heavy skipping is declared once in forge.yaml under
  `ci.test_skips.allow`, with a REQUIRED `reason` — the same contract as
  `forge project disown <path> --reason`. A declaration that stops suppressing
  anything is reported as no longer needed rather than left to rot; one that
  matches no package in the run is silent, so a scoped `go test ./internal/x/`
  does not drown in irrelevant notices.

  Three states, not two: input carrying no `go test -json` events, or a stream
  that ends mid-run, is UNDETERMINED and exits non-zero — the command never
  reports a clean run it could not read, and `--warn-only` does not downgrade
  that. Failures in the stream also fail it, because
  `go test -json ./... | forge ci verify-test-run` in a shell without
  `set -o pipefail` reports only the last command's status.

### Changed

- **Scaffolded services run pprof by default.** `pprof_addr` shipped with
  no default, so a scaffolded binary declared `PPROF_ADDR` on the deploy
  side and started no listener — the env var was projected onto every
  workload and read by nobody, and `forge env status` reported
  `? pprof — could not resolve a pprof address` about it. A gateway then
  sat at ~1 GB of anonymous memory being OOMKilled with no way to ask the
  process WHAT it was holding: a cgroup's `memory.stat` says how much and
  never what, and the answer only exists while the process is still alive.

  The default is now `127.0.0.1:6060`, and loopback is what makes always-on
  safe: the listener exists in every environment and is routable from none
  of them. It stays on its own serverkit listener (never the public port,
  whose endpoints sit behind a k8s Service), and the scaffolded manifests
  give it no Service, route, or container port — reach it with
  `kubectl port-forward <pod> 6060:6060` and then
  `go tool pprof http://localhost:6060/debug/pprof/heap`. The scaffolded
  `docker-compose.yml` overrides it to `0.0.0.0:6060`, the one place a
  profile has to cross a container boundary (Alloy scrapes it for
  Pyroscope). `PPROF_ADDR` / `--pprof-addr` moves it; `""` switches it off.

- **A pprof bind failure can no longer take a service down.** `serverkit.Run`
  routed it through `FailurePolicy`, so with the default `FailProcess` a busy
  debug port terminated the process. That was defensible while pprof was
  opt-in; with it on by default the ordinary cause is banal — a second copy
  of the binary on the same dev box — and a debug surface that can kill the
  service is worse than no debug surface. Run now logs it and serves on,
  under either policy. `FailurePolicy` continues to govern supervised
  components (workers, operators) unchanged.

## [0.1.0] - 2026-08-17

First minor release. The root CLI (`v0.1.0`) and the runtime library
(`pkg/v0.1.0`) are tagged together, as always.

### Added

- **The generated scaffold test row is falsifiable.** Every scaffolded
  handler ships a self-destructing test row that asserts the RPC is not
  implemented yet, so it goes red the moment you write the handler.
  Keyed on a bare `connect.CodeUnimplemented`, that row could never
  fail: a FINISHED handler can answer the same code for its own reasons
  — a forwarder, a feature-flagged path, or most commonly a nil-guard on
  an optional dep the test harness leaves unset — so the row passed
  forever against implemented RPCs. Observed in one project: 78 of 78
  integration rows green, none of them asserting anything.

  `svcerr.ErrScaffoldStub` / `svcerr.ScaffoldStub(rpc)` is a sentinel
  only forge's own untouched stub can produce, and `tdd.Case` gains
  `WantScaffoldStub` (backed by the exported `tdd.AssertScaffoldStub`)
  to match it. Replace the stub and the row fails, whatever the
  replacement returns. It is deliberately NOT matched by
  `svcerr.Unimplemented`, which remains the right answer for an RPC that
  is unimplemented on purpose.

  Identification is dual because the tiers differ: in process the error
  chain is intact and `errors.Is` matches, while through a real Connect
  client the error is marshalled and rebuilt, so only the
  `svcerr.ReasonScaffoldStub` metadata survives. Both are accepted, or
  unit rows and integration rows would mean different things under one
  field name.

  **Existing projects need no migration.** Stub excision still
  recognises the older `Unimplemented` and `CodeUnimplemented`
  spellings, so stubs already on disk stay excisable. Generated stubs no
  longer import `fmt` (the message is composed from the RPC name), and
  the AST import-fixer no longer adds it.

- **npm license gate for the published web-runtime.**
  `scripts/check-npm-licenses.sh` is the npm twin of `check-licenses.sh`
  — same allowlist-not-blocklist bar, same "an unrecognized license
  fails rather than passing quietly", same per-package exceptions that
  must state a reason. `web-runtime` is published to npm, so a
  non-permissive dependency would propagate into every project that
  installs it. The strong-copyleft family, LGPL included, is not
  exemptable through the allowlist. web-runtime passes with zero
  production dependencies.
- **Entity protos are dead: SQL is the schema language.** `forge scaffold
entity bookmark url:string title:string tags:[]string done:bool`
  emits the create-table migration (`db/migrations/NNNNN_create_*.sql`
  — `TEXT PRIMARY KEY CHECK (id <> '')`, NOT NULL + defaults, native
  arrays, `created_at`/`updated_at TIMESTAMPTZ DEFAULT (now())`;
  `--soft-delete`, `--no-timestamps`, `--no-rpcs`) and scaffolds the
  CRUD wire contract into the service proto once. `forge generate`
  shadow-applies `db/migrations` to a real ephemeral Postgres, introspects, and
  projects entity structs + ORM (`internal/db/<entity>_orm.go`, plain
  Go types: `time.Time`, pointers for nullable, native slices), CRUD
  wiring with generated `<entity>ToProto`/`<entity>FromProto`
  conversions, and frontend pages/nav/mocks — all from the APPLIED
  schema. Behavior is read off real columns: `deleted_at` ⇒ soft
  delete, `created_at`+`updated_at` ⇒ managed timestamps, text columns
  ⇒ search filter span.

### Removed

- **`deploy/kcl/components_gen.json`. KCL is the sole source of truth for
  deploy.** The generated component inventory is gone — the file, the
  `codegen.GenerateComponentsJSON` / `ComponentsToJSON` /
  `ComponentsJSONRelPath` Go API that wrote it, and the
  `fc.load_components` / `fc.load_migrate` / `fc.COMPONENTS_GEN` KCL
  loaders that read it. No alias, no shim, no fallback.

  What replaces it is `deploy/kcl/components.k`: one typed literal per
  component (`fc.Server {name = "billing", build = {...}}`), **scaffolded
  once and owned by the project from then on.** `forge scaffold
service|worker|binary|operator` APPENDS an entry; nothing forge does
  ever rewrites what is already there.

  Why: a file forge regenerated every run could not hold the per-env
  customization KCL exists for — bringing in components forge never
  generated (NATS, a cache, a sidecar), running a containerized database
  in dev against a hosted one in prod, changing a port per environment.
  It was also gitignored, so a FRESH CLONE rendered **zero manifests,
  silently**, until someone ran `forge generate`. Now every deploy file
  is tracked and hand-editable, and `kcl run deploy/kcl/dev` works on a
  clean checkout with nothing generated first.

  Two axes, each owned by one place: `components.k` says WHAT the system
  is made of (env-neutral — no ports, no replicas); `deploy/kcl/<env>/main.k`
  says HOW it runs in that environment (ports, replicas, resources,
  registry, secrets, env-only components).

  The deploy-time migration step moved with it: `migrate` is now stated
  literally per env (`migrate = ["/app/<project>", "db", "migrate", "up"]`)
  instead of being derived, so an environment that migrates out of band
  sets `migrate = []` and one that migrates differently says so.

  Forge still NOTICES drift — a component in the code with no entry in
  `components.k` — but it REPORTS it (`forge lint`, with the exact stanza
  to paste) rather than rewriting the file. Both directions have
  legitimate deliberate cases, so neither fails a build.

  **Migration:** add a `deploy/kcl/components.k` declaring your
  components, replace `for c in fc.load_components(fc.COMPONENTS_GEN)`
  with `for c in comps.COMPONENTS` (plus `import ..components as comps`)
  in each env's `main.k`, replace `fc.load_migrate(fc.COMPONENTS_GEN)`
  with the literal argv, and delete the gitignore entry. `forge generate`
  scaffolds `components.k` for you if it is absent.

- **The per-component port.** `config.ComponentConfig.Ports`,
  `config.PortSpec`, `config.HTTPPortName`, `ComponentConfig.PrimaryPort()`
  and the `ports` key in `deploy/kcl/components_gen.json` are gone — no
  alias, no shim. A component never had a port to carry: every service in
  a binary mounts onto the SAME Connect mux and the process listens once,
  on `AppConfig.port` (env `PORT`, default 8080 — now
  `config.DefaultServePort`). Any other port is a DEPLOY fact, declared
  per environment on `forge.components.Component.ports` in
  `deploy/kcl/<env>/main.k`, which is unchanged and still the place to
  state one. The rendered manifests and the `forge build` / `forge env`
  JSON contract are byte-identical across the change: nothing ever
  populated the field, so `components_gen.json` shipped `"ports": []` for
  every component and every reader hit its fallback.
- The `Port` column in the generated `docs/generated/architecture.md`
  component table. It printed `0` for every component in every project.
- The `(forge.v1.entity)` / `(forge.v1.field)` annotation handling,
  `protoc-gen-forge mode=orm` (`*.pb.orm.go`), `proto/db` scaffolding,
  proto-derived migrations (`--from-proto`, the boilerplate entity
  migration), `forge db proto`/`forge db codegen`, the
  `proto_migration_alignment` audit category, the
  `proto-orm-out-of-sync` lint, and the `internal/db/types.go` proto
  alias file. The annotation definitions remain in
  `forge/v1/forge.proto` as deprecated tombstones (ignored, with a
  generate-time notice) so existing projects keep compiling; their
  migrations were already the de-facto schema truth — see the
  `proto-entities-to-schema-truth` migration skill.
- Initial project scaffold generated by `forge project new`.
- `forge/pkg/serverkit`: extracted the uniform `cmd/server.go` lifecycle
  (HTTP listener, observability chain, healthz/readyz, worker supervisor,
  operator manager, graceful shutdown) into a reusable library. The
  generated `cmd/server.go` is now a ~50-line shim that projects the
  project's typed `*config.Config` onto `serverkit.Config` and wires
  per-project `Hooks` (Bootstrap, PostBootstrap, AutoMigrate, SetupOTel,
  ProjectInterceptors, CORS/SecurityHeaders/RequestID middleware factories).
  Cuts ~470 lines from every project's generated output.

### Changed

- **One custom RPC, one handler file.** The generate pipeline now
  scaffolds each unimplemented custom RPC into its own
  `internal/handlers/<svc>/rpc_<snake_name>.go` — package clause,
  imports, one `*Service` method, its `// forge:gen unwired-stub
symbol=<pkg>.<Method>` marker — instead of piling every RPC into one
  shared `handlers.go`. This is the same filename `forge scaffold rpc`
  has always written for an RPC that is not in the proto yet, so the two
  paths agree; previously the layout depended on whether you scaffolded
  the RPC before or after declaring it in the proto. A handler package's
  file layout is invisible to Go and to every forge reader (all of them
  walk the directory), so it is chosen for the one thing it does decide:
  who has to merge with whom. Two authors implementing two RPCs of the
  same service now have nothing to split. This matches the scaffold
  TESTS, which have been one file per RPC
  (`handlers_scaffold_<rpc>_test.go`) since the same reasoning was
  applied to them. When CRUD gen excises an RPC's stub because the RPC
  became entity-backed, the emptied `rpc_<name>.go` is removed with it
  rather than left as a bare `package x` husk. **Existing projects need
  no migration:** forge only ever writes a stub for an RPC it finds
  unimplemented, so a `handlers.go` already holding your handlers is
  never read, rewritten, or re-stubbed — it keeps working exactly as it
  is, and only NEW RPCs land in per-RPC files. The `forgeconv-handler-
file-size` lint now names `rpc_<name>.go` in its remediation instead of
  a third spelling.
- **Scaffolding is one verb: `forge scaffold`.** Arity picks the
  granularity — bare `forge scaffold` births every `// forge:entity`-marked
  message the protos imply and then projects them; `forge scaffold <noun>
…` scaffolds exactly one thing (`entity`, `service`, `worker`,
  `operator`, `crd`, `binary`, `frontend`, `scenario`, `webhook`,
  `package`, `adapter`, `library`, `handler-file`, `rpc`). This replaces
  `forge project add <noun>` and `forge project scaffold`, which were the
  same operation spelled as unrelated commands. There is no alias and no
  deprecation shim: the old spellings exit non-zero with `unknown
command`. `forge project` keeps the commands that act on the project as
  a whole — `new`, `delete`, `disown`, `migrate`, `upgrade`, `map`,
  `graph`, `introspect`, `features`, `annotations`, `audit`.
- `pkg/app/app_gen.go`: `RESTHandler` is now a method (`func (a *App)
RESTHandler() http.Handler`) backed by an unexported `restHandler`
  field. Required by the `serverkit.Application` interface contract;
  the renamed accessor preserves the public read path
  (`app.RESTHandler()` instead of `app.RESTHandler`).
- `pkg/app/bootstrap.go`: `WorkerList()` returns `[]serverkit.Worker`
  (was `[]*WorkerInstance`); `OperatorList()` returns
  `[]serverkit.Operator` (was `[]*OperatorInstance`). The wrapper types
  unchanged — they satisfy the interfaces directly.
- `pkg/app/bootstrap.go`: `RunOperators` signature gains
  `healthProbeAddr string` so projects that bind a controller-runtime
  probe listener can forward `serverkit.Config.OperatorHealthProbeAddr`.

### Migration

- See the new `v0.x-to-serverkit` migration skill for the upgrade path,
  including the manual edits required for projects whose
  `pkg/app/bootstrap.go` is forge-forked (e.g. cp-forge).

### Deprecated

### Removed

### Fixed

- `forge env up --target <name>` did cluster work for targets that have
  no cluster deployment edge. Target selection filtered the manifest
  stream, which is too late: cluster creation and cross-cluster
  kubeconfig minting run before render/apply, so targeting a host
  service still created a k3d cluster and the deploy pipeline reached
  its empty-manifest fallback. Phase requirements are now derived from
  the rendered placement graph — host, build-only and dev-served
  frontend targets skip both phases; compose and external targets deploy
  without a cluster; cluster services, operators, platform charts and
  cluster frontends require both. Infra pre-warm remains independent, so
  host processes can still depend on compose services when nothing
  selected runs in Kubernetes. The build-plan summary now reflects the
  filtered set rather than announcing work that will not happen.
- `forge scaffold frontend` baked `DEV_API_URL = "http://localhost:0"` into
  the new frontend's `src/lib/apiurl_gen.ts` whenever the project already
  had a server component — it read the always-zero per-component port and
  overwrote its own 8080 default with it. Non-mock dev then pointed
  `connect.ts` at port 0 until the next `forge generate` happened to
  rewrite the file.
- `forge project audit`'s ingress category could never emit its
  "declared but no route" finding: it gated on a port that was always 0,
  so it reported `0 service(s) without route` for every project. It now
  reports every SERVER with no route (workers/crons/operators/binaries get
  no k8s Service, so nothing can route to them).

### Security

[Unreleased]: https://github.com/reliant-labs/forge/compare/v1.70.0...HEAD
[v1.70.0]: https://github.com/reliant-labs/forge/compare/v1.69.0...v1.70.0
[v1.69.0]: https://github.com/reliant-labs/forge/compare/v1.68.0...v1.69.0
[v1.68.0]: https://github.com/reliant-labs/forge/compare/v1.67.0...v1.68.0
[v1.67.0]: https://github.com/reliant-labs/forge/compare/v1.66.0...v1.67.0
[v1.66.0]: https://github.com/reliant-labs/forge/compare/v1.65.0...v1.66.0
[v1.65.0]: https://github.com/reliant-labs/forge/compare/v1.64.0...v1.65.0
[v1.64.0]: https://github.com/reliant-labs/forge/compare/v1.63.0...v1.64.0
[v1.63.0]: https://github.com/reliant-labs/forge/compare/v1.62.1...v1.63.0
[v1.62.1]: https://github.com/reliant-labs/forge/compare/v1.62.0...v1.62.1
[v1.62.0]: https://github.com/reliant-labs/forge/compare/v1.61.4...v1.62.0
[v1.61.4]: https://github.com/reliant-labs/forge/compare/v1.61.3...v1.61.4
[v1.61.3]: https://github.com/reliant-labs/forge/compare/v1.61.2...v1.61.3
[v1.61.2]: https://github.com/reliant-labs/forge/compare/v1.61.1...v1.61.2
[v1.61.1]: https://github.com/reliant-labs/forge/compare/v1.61.0...v1.61.1
[v1.61.0]: https://github.com/reliant-labs/forge/compare/v1.60.0...v1.61.0
[v1.60.0]: https://github.com/reliant-labs/forge/compare/v1.59.0...v1.60.0
[v1.59.0]: https://github.com/reliant-labs/forge/compare/v1.58.3...v1.59.0
[v1.58.3]: https://github.com/reliant-labs/forge/compare/v1.58.2...v1.58.3
[v1.58.2]: https://github.com/reliant-labs/forge/compare/v1.58.1...v1.58.2
[v1.58.1]: https://github.com/reliant-labs/forge/compare/v1.58.0...v1.58.1
[v1.58.0]: https://github.com/reliant-labs/forge/compare/v1.57.0...v1.58.0
[v1.57.0]: https://github.com/reliant-labs/forge/compare/v1.56.0...v1.57.0
[v1.56.0]: https://github.com/reliant-labs/forge/compare/v1.55.0...v1.56.0
[v1.55.0]: https://github.com/reliant-labs/forge/compare/v1.54.0...v1.55.0
[v1.54.0]: https://github.com/reliant-labs/forge/compare/v1.53.2...v1.54.0
[v1.53.2]: https://github.com/reliant-labs/forge/compare/v1.53.1...v1.53.2
[v1.53.1]: https://github.com/reliant-labs/forge/compare/v1.53.0...v1.53.1
[v1.53.0]: https://github.com/reliant-labs/forge/compare/v1.52.0...v1.53.0
[v1.52.0]: https://github.com/reliant-labs/forge/compare/v1.51.0...v1.52.0
[v1.51.0]: https://github.com/reliant-labs/forge/compare/v1.50.0...v1.51.0
[v1.50.0]: https://github.com/reliant-labs/forge/compare/v1.49.0...v1.50.0
[v1.49.0]: https://github.com/reliant-labs/forge/compare/v1.48.0...v1.49.0
[v1.48.0]: https://github.com/reliant-labs/forge/compare/v1.47.1...v1.48.0
[v1.47.1]: https://github.com/reliant-labs/forge/compare/v1.47.0...v1.47.1
[v1.47.0]: https://github.com/reliant-labs/forge/compare/v1.46.5...v1.47.0
[v1.46.5]: https://github.com/reliant-labs/forge/compare/v1.46.4...v1.46.5
[v1.46.4]: https://github.com/reliant-labs/forge/compare/v1.46.3...v1.46.4
[v1.46.3]: https://github.com/reliant-labs/forge/compare/v1.46.2...v1.46.3
[v1.46.2]: https://github.com/reliant-labs/forge/compare/v1.46.1...v1.46.2
[v1.46.1]: https://github.com/reliant-labs/forge/compare/v1.46.0...v1.46.1
[v1.46.0]: https://github.com/reliant-labs/forge/compare/v1.45.0...v1.46.0
[v1.45.0]: https://github.com/reliant-labs/forge/compare/v1.44.0...v1.45.0
[v1.44.0]: https://github.com/reliant-labs/forge/compare/v1.43.0...v1.44.0
[v1.43.0]: https://github.com/reliant-labs/forge/compare/v1.42.1...v1.43.0
[v1.42.1]: https://github.com/reliant-labs/forge/compare/v1.42.0...v1.42.1
[v1.42.0]: https://github.com/reliant-labs/forge/compare/v1.41.1...v1.42.0
[v1.41.1]: https://github.com/reliant-labs/forge/compare/v1.41.0...v1.41.1
[v1.41.0]: https://github.com/reliant-labs/forge/compare/v1.40.0...v1.41.0
[v1.40.0]: https://github.com/reliant-labs/forge/compare/v1.39.0...v1.40.0
[v1.39.0]: https://github.com/reliant-labs/forge/compare/v1.38.0...v1.39.0
[v1.38.0]: https://github.com/reliant-labs/forge/compare/v1.37.0...v1.38.0
[v1.37.0]: https://github.com/reliant-labs/forge/compare/v1.36.0...v1.37.0
[v1.36.0]: https://github.com/reliant-labs/forge/compare/v1.35.0...v1.36.0
[v1.35.0]: https://github.com/reliant-labs/forge/compare/v1.34.0...v1.35.0
[v1.34.0]: https://github.com/reliant-labs/forge/compare/v1.33.0...v1.34.0
[v1.33.0]: https://github.com/reliant-labs/forge/compare/v1.32.0...v1.33.0
[v1.32.0]: https://github.com/reliant-labs/forge/compare/v1.31.18...v1.32.0
[v1.31.18]: https://github.com/reliant-labs/forge/compare/v1.31.17...v1.31.18
[v1.31.17]: https://github.com/reliant-labs/forge/compare/v1.31.16...v1.31.17
[v1.31.16]: https://github.com/reliant-labs/forge/compare/v1.31.15...v1.31.16
[v1.31.15]: https://github.com/reliant-labs/forge/compare/v1.31.14...v1.31.15
[v1.31.14]: https://github.com/reliant-labs/forge/compare/v1.31.13...v1.31.14
[v1.31.13]: https://github.com/reliant-labs/forge/compare/v1.31.12...v1.31.13
[v1.31.12]: https://github.com/reliant-labs/forge/compare/v1.31.11...v1.31.12
[v1.31.11]: https://github.com/reliant-labs/forge/compare/v1.31.10...v1.31.11
[v1.31.10]: https://github.com/reliant-labs/forge/compare/v1.31.9...v1.31.10
[v1.31.9]: https://github.com/reliant-labs/forge/compare/v1.31.8...v1.31.9
[v1.31.8]: https://github.com/reliant-labs/forge/compare/v1.31.7...v1.31.8
[v1.31.7]: https://github.com/reliant-labs/forge/compare/v1.31.6...v1.31.7
[v1.31.6]: https://github.com/reliant-labs/forge/compare/v1.31.5...v1.31.6
[v1.31.5]: https://github.com/reliant-labs/forge/compare/v1.31.4...v1.31.5
[v1.31.4]: https://github.com/reliant-labs/forge/compare/v1.31.3...v1.31.4
[v1.31.3]: https://github.com/reliant-labs/forge/compare/v1.31.2...v1.31.3
[v1.31.2]: https://github.com/reliant-labs/forge/compare/v1.31.1...v1.31.2
[v1.31.1]: https://github.com/reliant-labs/forge/compare/v1.31.0...v1.31.1
[v1.31.0]: https://github.com/reliant-labs/forge/compare/v1.30.3...v1.31.0
[v1.30.3]: https://github.com/reliant-labs/forge/compare/v1.30.2...v1.30.3
[v1.30.2]: https://github.com/reliant-labs/forge/compare/v1.30.1...v1.30.2
[v1.30.1]: https://github.com/reliant-labs/forge/compare/v1.30.0...v1.30.1
[v1.30.0]: https://github.com/reliant-labs/forge/compare/v1.29.1...v1.30.0
[v1.29.1]: https://github.com/reliant-labs/forge/compare/v1.29.0...v1.29.1
[v1.29.0]: https://github.com/reliant-labs/forge/compare/v1.28.2...v1.29.0
[v1.28.2]: https://github.com/reliant-labs/forge/compare/v1.28.1...v1.28.2
[v1.28.1]: https://github.com/reliant-labs/forge/compare/v1.28.0...v1.28.1
[v1.28.0]: https://github.com/reliant-labs/forge/compare/v1.27.0...v1.28.0
[v1.27.0]: https://github.com/reliant-labs/forge/compare/v1.26.0...v1.27.0
[v1.26.0]: https://github.com/reliant-labs/forge/compare/v1.25.0...v1.26.0
[v1.25.0]: https://github.com/reliant-labs/forge/compare/v1.24.0...v1.25.0
[v1.24.0]: https://github.com/reliant-labs/forge/compare/v1.23.0...v1.24.0
[v1.23.0]: https://github.com/reliant-labs/forge/compare/v1.22.0...v1.23.0
[v1.22.0]: https://github.com/reliant-labs/forge/compare/v1.21.0...v1.22.0
[v1.21.0]: https://github.com/reliant-labs/forge/compare/v1.20.0...v1.21.0
[v1.20.0]: https://github.com/reliant-labs/forge/compare/v1.19.0...v1.20.0
[v1.19.0]: https://github.com/reliant-labs/forge/compare/v1.18.1...v1.19.0
[v1.18.1]: https://github.com/reliant-labs/forge/compare/v1.18.0...v1.18.1
[v1.18.0]: https://github.com/reliant-labs/forge/compare/v1.17.0...v1.18.0
[v1.17.0]: https://github.com/reliant-labs/forge/compare/v1.16.0...v1.17.0
[v1.16.0]: https://github.com/reliant-labs/forge/compare/v1.15.0...v1.16.0
[v1.15.0]: https://github.com/reliant-labs/forge/compare/v1.14.0...v1.15.0
[v1.14.0]: https://github.com/reliant-labs/forge/compare/v1.13.0...v1.14.0
[v1.13.0]: https://github.com/reliant-labs/forge/compare/v1.12.0...v1.13.0
[v1.12.0]: https://github.com/reliant-labs/forge/compare/v1.11.0...v1.12.0
[v1.11.0]: https://github.com/reliant-labs/forge/compare/v1.10.0...v1.11.0
[v1.10.0]: https://github.com/reliant-labs/forge/compare/v1.9.0...v1.10.0
[v1.9.0]: https://github.com/reliant-labs/forge/compare/v1.8.0...v1.9.0
[v1.8.0]: https://github.com/reliant-labs/forge/compare/v1.7.0...v1.8.0
[v1.7.0]: https://github.com/reliant-labs/forge/compare/v1.6.0...v1.7.0
[v1.6.0]: https://github.com/reliant-labs/forge/compare/v1.5.0...v1.6.0
[v1.5.0]: https://github.com/reliant-labs/forge/compare/v1.4.0...v1.5.0
[v1.4.0]: https://github.com/reliant-labs/forge/compare/v1.3.0...v1.4.0
[v1.3.0]: https://github.com/reliant-labs/forge/compare/v1.2.0...v1.3.0
[v1.2.0]: https://github.com/reliant-labs/forge/compare/v1.1.0...v1.2.0
[v1.1.0]: https://github.com/reliant-labs/forge/compare/v1.0.16...v1.1.0
[v1.0.16]: https://github.com/reliant-labs/forge/compare/v1.0.15...v1.0.16
[v1.0.15]: https://github.com/reliant-labs/forge/compare/v1.0.14...v1.0.15
[v1.0.14]: https://github.com/reliant-labs/forge/compare/v1.0.13...v1.0.14
[v1.0.13]: https://github.com/reliant-labs/forge/compare/v1.0.12...v1.0.13
[v1.0.12]: https://github.com/reliant-labs/forge/compare/v1.0.11...v1.0.12
[v1.0.11]: https://github.com/reliant-labs/forge/compare/v1.0.10...v1.0.11
[v1.0.10]: https://github.com/reliant-labs/forge/compare/v1.0.9...v1.0.10
[v1.0.9]: https://github.com/reliant-labs/forge/compare/v1.0.8...v1.0.9
[v1.0.8]: https://github.com/reliant-labs/forge/compare/v1.0.7...v1.0.8
[v1.0.7]: https://github.com/reliant-labs/forge/compare/v1.0.6...v1.0.7
[v1.0.6]: https://github.com/reliant-labs/forge/compare/v1.0.5...v1.0.6
[v1.0.5]: https://github.com/reliant-labs/forge/compare/v1.0.4...v1.0.5
[v1.0.4]: https://github.com/reliant-labs/forge/compare/v1.0.3...v1.0.4
[v1.0.3]: https://github.com/reliant-labs/forge/compare/v1.0.2...v1.0.3
[v1.0.2]: https://github.com/reliant-labs/forge/compare/v1.0.1...v1.0.2
[v1.0.1]: https://github.com/reliant-labs/forge/compare/v1.0.0...v1.0.1
[v1.0.0]: https://github.com/reliant-labs/forge/compare/v0.1.46...v1.0.0
[0.1.0]: https://github.com/reliant-labs/forge/compare/v0.0.8...v0.1.0
