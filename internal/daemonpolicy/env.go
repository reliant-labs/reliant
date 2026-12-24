// Copyright (c) 2025 Reliant Labs

// Leaf utility package: the exported surface is concrete helpers over the
// stdlib or the OS, with no collaborator to fake and no second implementation.
// An interface here would have exactly one implementor and one caller shape,
// which is indirection without a seam.
//
//forge:exclude-contract: pure policy vocabulary: what a connector caller may do on a daemon, encoded/decoded to the wire
package daemonpolicy

import (
	"context"
	"os"
	"strings"
)

// inheritableEnvPrefixes and inheritableEnvVars name the environment a confined
// caller's process, or any `credentials: none` process, may inherit from the
// daemon. A variable on the list whose value looks like a secret (looksSecret)
// is still dropped: GOPROXY or HTTPS_PROXY with a password in the URL.
//
// The daemon's own environment is not a safe default to hand a connector. It
// holds the user's git credential (GIT_TOKEN, which the daemon uses to
// configure credential-store at startup), the gateway and server URLs, proxy
// settings, and whatever else the deployment injected. A connector that can
// run any allowlisted program can read all of it — `env`, `printenv`, a test
// that dumps its environment on failure, or simply a build script — and the
// output comes straight back through the tool result to a third-party model.
//
// So the child gets a constructed environment rather than a filtered copy of
// the daemon's. This is an allowlist for the same reason the request-supplied
// env check is: enumerating every secret a deployment might inject, forever,
// is not something anyone can do correctly, whereas enumerating what a build
// actually needs is a short and stable list.
//
// Unconfined (first-party) callers are unaffected and still inherit the full
// environment — that is the existing behavior, and the user's own agent is
// entitled to the user's own credentials.
var inheritableEnvVars = map[string]bool{
	// Process basics. Without PATH nothing resolves; without HOME many tools
	// write to / or fail outright.
	"PATH":    true,
	"HOME":    true,
	"USER":    true,
	"LOGNAME": true,
	"SHELL":   true,
	"TMPDIR":  true,
	"TMP":     true,
	"TEMP":    true,
	"PWD":     true,

	// Locale and terminal. Purely presentational, and their absence produces
	// mojibake and odd sorting in tool output.
	"LANG":      true,
	"LANGUAGE":  true,
	"TERM":      true,
	"COLORTERM": true,
	"NO_COLOR":  true,
	"TZ":        true,

	// Toolchain locations a workspace image sets up. These point at
	// installations, not at credentials.
	"GOPATH":        true,
	"GOROOT":        true,
	"GOMODCACHE":    true,
	"GOCACHE":       true,
	"GOBIN":         true,
	"GOFLAGS":       true,
	"GOTOOLCHAIN":   true,
	"GOPROXY":       true,
	"GOPRIVATE":     true,
	"GONOPROXY":     true,
	"GONOSUMDB":     true,
	"GOSUMDB":       true,
	"GOMAXPROCS":    true,
	"GOMEMLIMIT":    true,
	"GOGC":          true,
	"CGO_ENABLED":   true,
	"CARGO_HOME":    true,
	"RUSTUP_HOME":   true,
	"JAVA_HOME":     true,
	"NVM_DIR":       true,
	"PYENV_ROOT":    true,
	"NODE_OPTIONS":  true,
	"NODE_PATH":     true,
	"PNPM_HOME":     true,
	"COREPACK_HOME": true,

	// Per-user directories every XDG tool resolves its config and cache
	// from. Paths, not contents.
	"XDG_CONFIG_HOME": true,
	"XDG_CACHE_HOME":  true,
	"XDG_DATA_HOME":   true,
	"XDG_STATE_HOME":  true,
	"XDG_RUNTIME_DIR": true,

	// Network settings: the shell shares the network, and behind a proxy
	// nothing downloads without them. A proxy URL with a password in it is
	// dropped by the value check.
	"HTTP_PROXY":          true,
	"HTTPS_PROXY":         true,
	"NO_PROXY":            true,
	"ALL_PROXY":           true,
	"SSL_CERT_FILE":       true,
	"SSL_CERT_DIR":        true,
	"NODE_EXTRA_CA_CERTS": true,

	// forge's heavy-slot pool, so a `task test` inside the shell queues on
	// the machine's slots like every other one (forge/pkg/hostslot).
	"FORGE_SLOTS_DIR":   true,
	"FORGE_SLOT_HELD":   true,
	"FORGE_HEAVY_SLOTS": true,

	// Marks the process as machine-driven, which makes many tools drop
	// interactive prompts and color codes.
	"CI":              true,
	"DEBIAN_FRONTEND": true,

	// Reliant's own marker, so scripts can detect the context. Carries no
	// secret.
	"RELIANT_SPAWNED": true,
}

// inheritableEnvPrefixes covers families that are safe as a group.
var inheritableEnvPrefixes = []string{
	// LC_* is the locale family (LC_ALL, LC_CTYPE, LC_NUMERIC, …).
	"LC_",
}

// AgentShellEnv marks a process an agent's shell tool started. The `reliant`
// CLI reads it to refuse commands that enable automations: an agent's shell
// runs as the user, with the user's CLI login, so without the marker
// `reliant trigger create` would be a way around the rule that only the user
// enables a workflow's triggers (in the app). It is a guardrail against an
// agent doing it by habit, not a security boundary: a process can unset its
// own environment.
const AgentShellEnv = "RELIANT_AGENT_SHELL"

// PreviewURLTemplateEnv is the machine's preview URL with a literal "{port}"
// placeholder, which `reliant preview-url` prints from (PreviewURLConfig). A
// cloud machine's pod carries it; a self-hosted machine's daemon sets it in an
// agent's shell while its preview tunnel is open.
const PreviewURLTemplateEnv = "RELIANT_PREVIEW_URL_TEMPLATE"

// ChildEnv returns the environment for a process spawned on behalf of the
// caller in ctx.
//
// For an unconfined caller it returns the daemon's environment minus the
// daemon's own connection settings and identity (see daemonConnectionEnvVars
// and daemonIdentityEnvVars).
// For a confined one it returns only the allowlisted subset, so a connector
// cannot read the user's git token or the deployment's internal URLs out of a
// command's own environment.
//
// extra is applied on top; callers are expected to have validated it (see
// Policy.checkExec), and it is not filtered again here.
//
// credentials is the request's `credentials` setting (ParseCredentials).
// CredentialsNone gives every caller, first-party included, the allowlisted
// subset and strips every credential variable from extra: see
// WithoutCredentials for what that does and does not cover.
func ChildEnv(ctx context.Context, extra map[string]string, credentials string) []string {
	if credentials == CredentialsNone {
		return WithoutCredentials(os.Environ(), withAgentShellMarker(extra)) //nolint:forbidigo // filtered to the allowlist for a credentials-none child; not configuration
	}
	return childEnv(ctx, extra)
}

func childEnv(ctx context.Context, extra map[string]string) []string {
	base := os.Environ() //nolint:forbidigo // filters this process environment for a child (the agent-shell allowlist); not configuration
	extra = withAgentShellMarker(extra)

	if FromContext(ctx) == nil {
		// First-party: the daemon's environment, minus the daemon's own
		// connection settings.
		return appendExtra(withoutDaemonConnectionEnv(base), extra)
	}

	filtered := make([]string, 0, len(base))
	for _, kv := range base {
		name, value, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if envInheritable(name) && !looksSecret(name, value) {
			filtered = append(filtered, kv)
		}
	}
	return appendExtra(filtered, extra)
}

// withAgentShellMarker returns extra with AgentShellEnv set, overriding any
// value the request supplied.
func withAgentShellMarker(extra map[string]string) map[string]string {
	out := make(map[string]string, len(extra)+1)
	for k, v := range extra {
		out[k] = v
	}
	out[AgentShellEnv] = "1"
	return out
}

// daemonConnectionEnvVars are the daemon's OWN connection settings: which
// Reliant server and gateway it dials and which OAuth provider its login uses.
// Electron sets them on the daemon process — in cloud-dev to the admin
// server's origin, which is not the API. They describe how the daemon reaches
// Reliant, not how the user's tools should, so a `reliant` CLI run by an agent
// must not inherit them: it would silently target the daemon's internal origin
// instead of resolving its own default (prod). A user who wants another server
// passes --server or sets the variable in the command itself.
var daemonConnectionEnvVars = map[string]bool{
	"RELIANT_SERVER_URL":  true,
	"RELIANT_GATEWAY_URL": true,
	"RELIANT_AUTH_URL":    true,
	"RELIANT_AUTH_KEY":    true,
}

// daemonIdentityEnvVars are the `daemon start` settings (DaemonConfig,
// proto/reliant/config/v1/daemon_config.proto) that say WHICH daemon this
// process is and how it attaches: its data directory and instance, its
// gateway and listener, and what the platform declared about the host it
// serves. The workspace operator sets them on a cloud machine's daemon and
// Electron on a laptop's.
//
// A command must not inherit them, or anything it runs that reads them acts as
// the hosting daemon. That happened (#2823): a test daemon an agent started for
// a local dev stack, `HOME=/tmp/x reliant daemon start`, picked up the cloud
// machine's DAEMON_DATA_DIR, logged into the host daemon's log, resolved the
// host's daemon id and overwrote its runtime record while the real daemon was
// still connected. A daemon a command starts derives its own instance, or is
// told one with --data-dir.
//
// RELIANT_DAEMON_TYPE is deliberately NOT here. The `reliant` CLI reads it to
// recognise a cloud machine (cmd/reliant/cmd: isManagedMachine,
// loopbackUnreachable): `auth login` and `auth logout` must leave alone the
// daemon sign-in the platform mounts there, and `auth login` must pick the
// device flow. It describes the machine every process on it runs on, and
// `auth login --help` documents it, so scripts may read it too.
// TestDaemonIdentityEnvCoversDaemonConfig holds every DaemonConfig variable
// to a decision: stripped here, or passed through for a stated reason.
var daemonIdentityEnvVars = map[string]bool{
	// Which instance: its directory, and the key it is derived from.
	"DAEMON_DATA_DIR":            true,
	"RELIANT_INSTANCE_ACCOUNT":   true,
	"RELIANT_INSTANCE_WORKSPACE": true,
	// How it attaches to the gateway, and how it signs in.
	"DAEMON_GRPC_URL":                true,
	"TOOLS_DAEMON_PORT":              true,
	"DAEMON_TLS_MODE":                true,
	"DAEMON_SERVER_MODE":             true,
	"DAEMON_LISTEN_PORT":             true,
	"RELIANT_DAEMON_NON_INTERACTIVE": true,
	// What the platform declared to its daemon about the host. A second
	// daemon given DAEMON_FRONTEND_PORT would also claim the host's preview
	// port.
	"DAEMON_WORKING_DIR":   true,
	"DAEMON_RUNTIME_TYPE":  true,
	"DAEMON_FRONTEND_PORT": true,
	// The durable labels this daemon declares for its machine: a test daemon
	// an agent starts would otherwise declare them for its own machine row
	// and join the host's pools.
	"RELIANT_DAEMON_LABELS": true,
	// The owner's opt-in to this daemon replacing its own binary (D7): a
	// daemon an agent starts must not replace the binary on the owner's
	// say-so given to another daemon.
	"RELIANT_DAEMON_AUTO_UPDATE": true,
	// How long it spreads a release's installs over: the same owner say-so.
	"RELIANT_DAEMON_AUTO_UPDATE_SOAK": true,
	// How long it waits for a quiet moment before installing while busy.
	"RELIANT_DAEMON_AUTO_UPDATE_WITHIN": true,
	// The merge queue's gate configuration for this machine: a daemon an
	// agent starts (a gate's own suite, say) is not a gate machine, and must
	// not run gates with the host's image and database.
	"RELIANT_DAEMON_GATE_IMAGE":            true,
	"RELIANT_DAEMON_GATE_VULN_DB_DIR":      true,
	"RELIANT_DAEMON_GATE_TRUSTED_GO_CACHE": true,
}

// withoutDaemonConnectionEnv drops the daemon's own connection settings
// (daemonConnectionEnvVars) and its identity (daemonIdentityEnvVars).
func withoutDaemonConnectionEnv(env []string) []string {
	filtered := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		upper := strings.ToUpper(name)
		if daemonConnectionEnvVars[upper] || daemonIdentityEnvVars[upper] {
			continue
		}
		filtered = append(filtered, kv)
	}
	return filtered
}

// envInheritable reports whether a variable may cross into a confined child.
func envInheritable(name string) bool {
	upper := strings.ToUpper(name)
	if inheritableEnvVars[upper] {
		return true
	}
	for _, prefix := range inheritableEnvPrefixes {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

func appendExtra(env []string, extra map[string]string) []string {
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return env
}
