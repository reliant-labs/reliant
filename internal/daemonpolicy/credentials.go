// Copyright (c) 2025 Reliant Labs

package daemonpolicy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// CredentialsNone is the shell's `credentials: none` mode: the child process
// is handed no GitHub, git, ssh or cloud credentials.
//
// It has two halves. This package strips the environment: tokens, the Reliant
// git credential helper, the ssh agent socket, gh's config directory. That alone
// is not containment: a child run as the same Unix user can read that user's
// files (~/.config/gh/hosts.yml, ~/.git-credentials, ~/.ssh, the daemon's own
// credentials file). The other half is internal/credsandbox, which runs the
// child in user, mount and PID namespaces where ProtectedCredentials are absent
// (on Linux; elsewhere only the environment half applies).
const (
	CredentialsInherit = ""
	CredentialsNone    = "none"
)

// ParseCredentials validates a `credentials` setting. "" and "inherit" are the
// default; "none" strips credentials.
func ParseCredentials(s string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "inherit":
		return CredentialsInherit, nil
	case CredentialsNone:
		return CredentialsNone, nil
	}
	return "", fmt.Errorf("credentials must be \"none\" or \"inherit\", got %q", s)
}

// NetworkNone is the shell's `network: none` mode: the command has a network of
// its own with loopback alone. It goes with `credentials: none`, and is refused
// where it cannot be provided.
const NetworkNone = "none"

// ParseNetwork validates a `network` setting. "" and "inherit" are the default
// (""); "none" is NetworkNone.
func ParseNetwork(s string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "inherit":
		return "", nil
	case NetworkNone:
		return NetworkNone, nil
	}
	return "", fmt.Errorf("network must be \"none\" or \"inherit\", got %q", s)
}

// FilesOwn is the shell's `files: own` mode: the command sees its own files,
// what its workflow declared readable and the shared tools, and nothing else of
// the user's (credsandbox.OwnFiles). It goes with `credentials: none`, and is
// refused where it cannot be provided.
const FilesOwn = "own"

// ParseFiles validates a `files` setting. "" and "inherit" are the default
// (""); "own" is FilesOwn.
func ParseFiles(s string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "inherit":
		return "", nil
	case FilesOwn:
		return FilesOwn, nil
	}
	return "", fmt.Errorf("files must be \"own\" or \"inherit\", got %q", s)
}

// credentialEnvNames are variables that carry a credential or say where one
// lives, removed whatever their value.
var credentialEnvNames = map[string]bool{
	"GIT_TOKEN":               true,
	"GITLAB_TOKEN":            true,
	"BITBUCKET_TOKEN":         true,
	"GIT_ASKPASS":             true,
	"SSH_ASKPASS":             true,
	"GIT_SSH":                 true,
	"GIT_SSH_COMMAND":         true,
	"SSH_AUTH_SOCK":           true,
	"SSH_AGENT_PID":           true,
	"KUBECONFIG":              true,
	"DOCKER_CONFIG":           true,
	"NPM_TOKEN":               true,
	"FORGE_TOKEN":             true,
	"FORGE_CREDENTIAL_HELPER": true,
	"RELIANT_FORGE_ORG":       true,
	"RELIANT_TOKEN":           true,
}

// credentialEnvPrefixes remove whole families: gh's (GH_TOKEN, GH_HOST,
// GH_ENTERPRISE_TOKEN, GH_CONFIG_DIR), GitHub's, git's config injection
// (rebuilt below) and the major clouds'.
var credentialEnvPrefixes = []string{
	"GH_", "GITHUB_",
	"GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_",
	"AWS_", "AZURE_", "GOOGLE_", "GCLOUD_", "GCP_", "CLOUDSDK_",
}

func isCredentialEnv(name string) bool {
	upper := strings.ToUpper(name)
	if credentialEnvNames[upper] {
		return true
	}
	for _, p := range credentialEnvPrefixes {
		if strings.HasPrefix(upper, p) {
			return true
		}
	}
	return false
}

// gitNeutralConfig resets every credential helper and askpass program git
// would otherwise consult: the URL-scoped helper Reliant installs for
// github.com, any unscoped helper (store, osxkeychain, manager) and
// core.askPass. An empty value resets a list, which is how git is told to
// forget what a lower-precedence config file set. It goes in through
// GIT_CONFIG_COUNT so the user's identity and aliases stay in place.
var gitNeutralConfig = [][2]string{
	{"credential.https://github.com.helper", ""},
	{"credential.helper", ""},
	{"core.askPass", ""},
}

// neutralGHConfigDir is a path gh cannot read a login from, used when no empty
// directory could be made.
const neutralGHConfigDir = "/nonexistent/reliant-no-gh"

// emptyGHConfigBase is the per-user cache directory the empty gh config
// directory lives in, resolved once per process.
var emptyGHConfigBase = sync.OnceValue(func() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "reliant")
})

// emptyGHConfig is the read-only empty directory for GH_CONFIG_DIR:
// <user cache>/reliant/no-gh, one per user, shared by every process. Read-only
// so a `gh auth login` in a credentials-none shell has nowhere to leave a login
// behind for the next one.
//
// It was a fresh os.MkdirTemp per process, which nothing removed: every
// daemon, CLI and test process left an empty /tmp/reliant-no-gh-* behind.
func emptyGHConfig() string {
	base := emptyGHConfigBase()
	if base == "" {
		return neutralGHConfigDir
	}
	return emptyGHConfigIn(base)
}

// emptyGHConfigIn makes, or checks and reuses, base/no-gh. It is checked on
// every call, not once: a directory shared across processes outlives any one
// of them, so one that is no longer an empty directory of this user's (a
// child chmod-ed it and wrote a login in, or someone else made it) is never
// handed out; the neutral path is.
func emptyGHConfigIn(base string) string {
	dir := filepath.Join(base, "no-gh")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return neutralGHConfigDir
	}
	// A read-only leaf is not enough: another user with write access to a
	// parent could rename it and plant a login after our checks.
	if !trustedGHConfigParent(base) {
		return neutralGHConfigDir
	}
	if err := os.Mkdir(dir, 0o500); err != nil && !errors.Is(err, fs.ErrExist) {
		return neutralGHConfigDir
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || !ownedByCurrentUser(info) {
		return neutralGHConfigDir
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		return neutralGHConfigDir
	}
	if info.Mode().Perm() != 0o500 {
		if err := os.Chmod(dir, 0o500); err != nil {
			return neutralGHConfigDir
		}
	}
	return dir
}

// secretEnvName matches a variable name that says it holds a secret or says
// where one is: OPENAI_API_KEY, STRIPE_SECRET, RELIANT_GITHUB_WEBHOOK_SECRET,
// DATABASE_URL (a DSN carries its password), SESSION_COOKIE.
var secretEnvName = regexp.MustCompile(`(?i)(token|secret|passw(or)?d|credential|key|dsn|cookie|session|authorization|_ur[li]$)`)

// secretEnvValues are forge/pkg/redact's exact credential shapes: URL userinfo
// (a proxy or GOPROXY with a password), a PEM private key, a JWT, and the
// provider key prefixes. Its two heuristic rules (a 40-character mixed-case
// run, any run of 40+ word characters) are left out on purpose: a value here
// is a path more often than not, and a long directory name in HOME or PATH
// would match them and leave the command with no HOME and no PATH.
var secretEnvValues = []*regexp.Regexp{
	regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.\-]*://[^\s/@:]+:[^\s/@]+@`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{5,}\.[A-Za-z0-9_\-]{5,}\.[A-Za-z0-9_\-]*`),
	regexp.MustCompile(`\b(sk-ant-[A-Za-z0-9_\-]{8,}|sk-[A-Za-z0-9_\-]{16,}|sk_(?:live|test)_[A-Za-z0-9]{8,}|(?:rlat|dpat|rcl|gho|ghp|ghu|ghs|ghr|github_pat|glpat|xox[abprs])[_\-][A-Za-z0-9_\-]{10,}|AIza[0-9A-Za-z_\-]{20,}|ya29\.[0-9A-Za-z_\-]+|AKIA[0-9A-Z]{16})`),
}

// looksSecret reports whether a variable is a secret by its name, or by its
// value in one of the exact shapes forge/pkg/redact recognises.
func looksSecret(name, value string) bool {
	if secretEnvName.MatchString(name) {
		return true
	}
	for _, re := range secretEnvValues {
		if re.MatchString(value) {
			return true
		}
	}
	return false
}

// StripCredentials returns the environment for a process that must hold no
// credential: inherited (normally the daemon's own environment) reduced to the
// variables a build needs and none that looks like a secret, then extra (what
// the request set explicitly) without its credential variables, then the
// neutral non-git settings: no prompts, no ssh, an empty gh config directory.
//
// inherited is an allowlist (envInheritable), not a deny list. A deny list of
// credential names was the earlier design and it leaked whatever it did not
// name: OPENAI_API_KEY, DATABASE_URL, a *_WEBHOOK_SECRET all reached a
// credentials-none shell, which shares the network, so a prompt injection
// could send them out (the 2026-11-01 review, RF-4). What a build needs is a
// short, stable list; every secret a host might hold is not.
//
// It leaves git's own configuration to the caller, which is what a caller that
// supplies its own credential helper needs: GIT_CONFIG_COUNT entries are read
// AFTER `git -c`, so the resets in WithoutCredentials would wipe it.
func StripCredentials(inherited []string, extra map[string]string) []string {
	out := make([]string, 0, len(inherited)+len(extra)+12)
	for _, kv := range inherited {
		name, value, ok := strings.Cut(kv, "=")
		if !ok || !envInheritable(name) || isCredentialEnv(name) || looksSecret(name, value) {
			continue
		}
		out = append(out, kv)
	}
	names := make([]string, 0, len(extra))
	for name := range extra {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if isCredentialEnv(name) || looksSecret(name, extra[name]) {
			continue
		}
		out = append(out, name+"="+extra[name])
	}
	out = append(out,
		"GIT_TERMINAL_PROMPT=0",
		"GCM_INTERACTIVE=never",
		"GH_PROMPT_DISABLED=1",
		"GH_CONFIG_DIR="+emptyGHConfig(),
	)
	if runtime.GOOS != "windows" {
		out = append(out, "GIT_SSH_COMMAND=/bin/false")
	}
	return out
}

// WithoutCredentials is StripCredentials plus git's credential helpers and
// askpass program reset, so a `git push` fails to authenticate and returns at
// once. It removes whatever the caller's own env added too, so the result carries
// no credential variable at all.
func WithoutCredentials(inherited []string, extra map[string]string) []string {
	out := StripCredentials(inherited, extra)
	out = append(out, "GIT_CONFIG_COUNT="+strconv.Itoa(len(gitNeutralConfig)))
	for i, kv := range gitNeutralConfig {
		out = append(out,
			"GIT_CONFIG_KEY_"+strconv.Itoa(i)+"="+kv[0],
			"GIT_CONFIG_VALUE_"+strconv.Itoa(i)+"="+kv[1])
	}
	return out
}

// NeutralizeEnv is own without a credential, with NeutralEnv laid over it.
// A variable of own that carries or locates a credential (by name: a token,
// a key, a cloud or Reliant credential; or by value: a provider key, a JWT,
// URL userinfo) is dropped, exactly as StripCredentials drops it from a
// request's env, and every neutral assignment wins over a value own gives the
// same name. So a caller's (or a model's) env cannot hand a command a
// credential even on a daemon that predates `credentials: none` and applies
// env alone; own's other variables pass through.
func NeutralizeEnv(own map[string]string) map[string]string {
	env := NeutralEnv()
	for k, v := range own {
		if _, neutral := env[k]; neutral || isCredentialEnv(k) || looksSecret(k, v) {
			continue
		}
		env[k] = v
	}
	return env
}

// neutralizedCredentialVars are credential variables a daemon's own
// environment may hold, emptied by NeutralEnv for a daemon that predates
// `credentials: none` and so inherits its environment into the command
// before applying the request's env: tokens and keys of the forges, clouds,
// registries, model providers and databases a machine commonly holds.
var neutralizedCredentialVars = []string{
	"GIT_TOKEN", "GITLAB_TOKEN", "BITBUCKET_TOKEN",
	"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_SECURITY_TOKEN",
	"AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_ROLE_ARN", "AWS_WEB_IDENTITY_TOKEN_FILE",
	"AWS_CONTAINER_CREDENTIALS_FULL_URI", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "AWS_CONTAINER_AUTHORIZATION_TOKEN",
	"GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_OAUTH_ACCESS_TOKEN", "GOOGLE_API_KEY",
	"CLOUDSDK_AUTH_ACCESS_TOKEN", "CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE",
	"AZURE_CLIENT_ID", "AZURE_CLIENT_SECRET", "AZURE_TENANT_ID", "AZURE_CLIENT_CERTIFICATE_PATH",
	"AZURE_FEDERATED_TOKEN_FILE", "ARM_CLIENT_SECRET", "ARM_ACCESS_KEY",
	"NPM_TOKEN", "NODE_AUTH_TOKEN", "DOCKER_AUTH_CONFIG",
	"FORGE_TOKEN", "FORGE_CREDENTIAL_HELPER", "RELIANT_TOKEN", "RELIANT_FORGE_ORG",
	"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY", "OPENROUTER_API_KEY", "HF_TOKEN",
	"DATABASE_URL", "PGPASSWORD", "VAULT_TOKEN", "CLOUDFLARE_API_TOKEN", "DIGITALOCEAN_TOKEN", "HEROKU_API_KEY",
}

// NeutralEnv is WithoutCredentials as assignments a caller can send in a
// request's env. A daemon that predates the request's `credentials` field
// ignores the field but applies env over the environment it inherits, so the
// vectors it can name are neutralized there too instead of failing open: the
// forge, cloud, registry, model-provider and database credentials a machine
// commonly holds (neutralizedCredentialVars) are emptied, the cloud and
// registry config locations are pointed at nothing, and the git helper, ssh
// and the gh config are reset. A variable it cannot name, and the credential
// files the daemon's user can read, stay within such a daemon's reach: the
// environment half, as control-plane docs/design/org-policies.md §4.6 states.
// A current daemon builds the environment itself from an allowlist and strips
// everything.
func NeutralEnv() map[string]string {
	m := map[string]string{
		"GH_TOKEN":            "",
		"GITHUB_TOKEN":        "",
		"GH_ENTERPRISE_TOKEN": "",
		"GIT_TERMINAL_PROMPT": "0",
		"GCM_INTERACTIVE":     "never",
		"GH_PROMPT_DISABLED":  "1",
		"GH_CONFIG_DIR":       neutralGHConfigDir,
		"SSH_AUTH_SOCK":       "",
		"GIT_ASKPASS":         "",
		"SSH_ASKPASS":         "",
		"KUBECONFIG":          "/dev/null",
		"GIT_CONFIG_COUNT":    strconv.Itoa(len(gitNeutralConfig)),
	}
	for i, kv := range gitNeutralConfig {
		m["GIT_CONFIG_KEY_"+strconv.Itoa(i)] = kv[0]
		m["GIT_CONFIG_VALUE_"+strconv.Itoa(i)] = kv[1]
	}
	for _, name := range neutralizedCredentialVars {
		m[name] = ""
	}
	if runtime.GOOS != "windows" {
		m["GIT_SSH_COMMAND"] = "/bin/false"
		// Config locations: pointed at nothing, so the tools find no stored
		// login there either.
		m["AWS_SHARED_CREDENTIALS_FILE"] = "/dev/null"
		m["AWS_CONFIG_FILE"] = "/dev/null"
		m["CLOUDSDK_CONFIG"] = neutralConfigDir
		m["AZURE_CONFIG_DIR"] = neutralConfigDir
		m["DOCKER_CONFIG"] = neutralConfigDir
	}
	return m
}

// neutralConfigDir is a directory no tool can read a stored login from.
const neutralConfigDir = "/nonexistent/reliant-no-credentials"
