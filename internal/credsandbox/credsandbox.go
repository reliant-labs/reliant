// Copyright (c) 2025 Reliant Labs

// Package credsandbox runs a `credentials: none` command somewhere the daemon's
// credentials are not.
//
// Before this package, `credentials: none` removed credential variables from the
// child's environment and nothing else. The child still ran as the daemon's Unix
// user, so it could read ~/.reliant/daemon.json (the PAT every daemon runs on),
// the forge credentials and token cache, and ~/.git-credentials; it could read
// the daemon's environment and memory through /proc and ptrace; and where the
// container engine's socket is open it could ask the engine for root. A run that
// reads text an outsider can write — an on-call agent reading an error message a
// browser sent — could therefore be told to send those files out (the
// 2026-10-25 security review, H2).
//
// On Linux the command now starts in its own user, mount and PID namespaces,
// set up by this binary re-executed as a small init (HelperArg):
//
//   - the credential files and directories (daemonpolicy.ProtectedCredentials)
//     are absent from the child's view of the filesystem, and so is any second
//     mount of the disk they live on. A file is removed by rebuilding its parent
//     directory without it, not by mounting over the file: the daemon rewrites
//     some of these by rename, and a rename detaches a mount placed on the old
//     file and shows the new contents;
//   - the credential files a later release hides
//     (daemonpolicy.DeprecatedReadableCredentials) are still readable, and the
//     command is told which of them exist, on its stderr, before it starts
//     (Plan.DeprecatedReadable);
//   - the container engines' sockets are absent, also one an engine makes or
//     replaces while the command runs: /run is a private copy of the few
//     directories a command needs there, and the directory of a socket
//     elsewhere is rebuilt without it. One in the command's own directory is
//     only covered as it was at the start, and the command is told so
//     (Plan.EngineConflicts);
//   - the files that decide what a LATER run executes or believes (shell startup
//     files, git config, the global memory file, skills, installed releases, the
//     daemon's binary and config, credential helpers, and every shared project
//     checkout but its own) are read-only, and the caches a later build trusts
//     are private to it (plan.go);
//   - /tmp and /var/tmp are its own, and the credentialed scratch
//     (CredScratchDir) is absent, so it cannot reach what a credentialed step
//     running beside it is about to execute (tmp_linux.go);
//   - the child sees only its own processes (a fresh /proc), so the daemon's
//     environment and memory are out of reach;
//   - the child has no capabilities and cannot gain any (no_new_privs, empty
//     bounding set); the init that holds the namespace's privileges is not
//     dumpable, so the child cannot attach to it.
//
// What it does not do: the child still shares the network (a git fetch or a
// package install must work), so services bound to loopback stay reachable —
// the daemon therefore must never serve unauthenticated requests on loopback —
// and it can still write the directories it needs to work in. That is the limit
// of "no credentials": a compromised command can still damage the workspace it
// was given.
//
// It fails closed. Where the kernel does not allow unprivileged user, mount and
// PID namespaces (a hardened host, a container whose default seccomp profile
// blocks them), the command is not run, and says why. Where it allows them but
// no unprivileged overlay, the caches are read-only and the command gets empty
// private ones instead (withoutOverlays). Each says so once in the daemon's log.
//
// Elsewhere (macOS, Windows) there is no equivalent that is both strong and
// unprivileged, so the command keeps only the environment scrub, and the
// daemon's file tools still refuse the Reliant credential files; the daemon's
// log says so once.
//
// Credentialed commands learn which of these holds from SignalEnv: set only
// where the sandbox is in force.
//
//forge:exclude-contract: a process-launch helper over os/exec and the kernel; there is no second implementation to substitute
package credsandbox

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reliant-labs/forge/pkg/credentials"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/logging"
)

// HelperArg is the first argument of the re-executed binary that sets the
// sandbox up and then runs the command. The program's main (and a test binary's
// TestMain) must call Dispatch before anything else, ahead of pid1.Init: the
// helper is the namespace's init and must not be wrapped by another.
const HelperArg = "__cred-sandbox"

// IsInit reports whether cmd, as Apply left it, starts the sandbox's init. The
// init makes itself undumpable, so no one can list its descriptors through
// /proc; but from then on it opens no file, and it never changes directory, so
// what it holds is exactly what cmd hands it (internal/procledger).
func IsInit(cmd *exec.Cmd) bool {
	return cmd != nil && len(cmd.Args) == 2 && cmd.Args[0] == cmd.Path && cmd.Args[1] == HelperArg
}

// Start is cmd.Start for a command that Wrap, WrapSecret,
// WrapSecretOutsideDaemon or WrapTerminal may have rewritten. Every start of
// one goes through it (proctree's Tree.Start does): it is what lets the
// sandbox's init live on when the daemon replaces its own image in a
// self-update, for an owner that hands it over (hotswap.CanHandOver). For any
// other command it is cmd.Start.
func Start(cmd *exec.Cmd) error {
	if IsInit(cmd) {
		return hotswap.StartInit(cmd)
	}
	return cmd.Start()
}

// RefusedExitCode is the exit status of a command the sandbox could not start:
// the shell's "found but could not execute".
const RefusedExitCode = 126

// Plan says what the sandbox takes away from a command and what it freezes.
type Plan struct {
	// Snapshots are sealed approved file descriptors copied into the private
	// mount namespace before execution. They are never reopened by host path.
	Snapshots []Snapshot `json:",omitempty"`
	// Hide are absolute paths made absent: files, sockets and directories.
	Hide []string
	// Empty are the Hide directories the command gets empty and private
	// instead of absent, also when the host has none: one that appears there
	// while the command runs stays out of its view. One that is a link is
	// hidden as any other path is, and what it points at stays readable where
	// it is.
	Empty []string `json:",omitempty"`
	// Runtime is the directory services put their sockets in (/run). The
	// command gets a private copy of it that holds only runtimeKeep, so a
	// socket made or replaced there while it runs is not in its view.
	Runtime string `json:",omitempty"`
	// Sockets are sockets the command must not reach, there or not: the
	// container engines' (engineSockets), and the name resolver's for a
	// command without a network. The directory of each that the command sees
	// is rebuilt without it, so one made or replaced there later is not in the
	// command's view either.
	Sockets []string `json:",omitempty"`
	// EngineConflicts are the engines' sockets whose directory cannot be
	// rebuilt (engineConflict; hideAndSeal adds those another mount shows
	// inside Outputs). One that is there when the command starts is
	// covered by /dev/null (Hide); one made or replaced later is not, and the
	// command is told so on its stderr before it starts, except on a terminal
	// (engineConflictNotice).
	EngineConflicts []string `json:",omitempty"`
	// Outputs are the directories in which what the command creates must
	// persist: its checkouts, those it declared and its own directory. The
	// helper needs them for a socket's directory that another mount shows
	// inside one of them (hideAndSeal).
	Outputs []string `json:",omitempty"`
	// ReadOnly are absolute paths made read-only, under every path the disk
	// they are on is mounted at. One that does not exist is skipped (see Seal).
	ReadOnly []string
	// Seal are absolute paths that must not come to exist for real: when one
	// is absent, the nearest directory above it that exists is rebuilt, so
	// whatever the command creates there is gone when it exits.
	Seal []string `json:",omitempty"`
	// Writable are paths inside a ReadOnly one made writable again: the
	// command's own checkout, and the git directory its linked worktree
	// shares. Applied with ReadOnly, the shallowest first, so a ReadOnly path
	// inside a Writable one (that git directory's config) stays read-only.
	Writable []string `json:",omitempty"`
	// Overlay are shared directories the command reads as they are and writes
	// privately: what it writes is discarded when it exits.
	Overlay []Overlay `json:",omitempty"`
	// Passthrough are directories inside an Overlay one that stay real: the
	// command's own working directory and checkouts, the hand-offs its run
	// node named, the heavy-slot locks. Where the overlay falls back to
	// read-only, they are its carve-outs.
	Passthrough []string `json:",omitempty"`
	// Rejected are declared writable directories the rules do not allow
	// (writableFor): Wrap refuses the command and names them, rather than
	// run it with less than it declared.
	Rejected []string `json:"-"`
	// LinkParents are directories holding a symlink on the way to a trusted
	// path (a credential helper, an included git config, the home's
	// config): rebuilt as Seal's are, so the link cannot be replaced for
	// real while its target is read-only. checkSeals refuses one that cannot
	// be rebuilt while the command could write it.
	LinkParents []string `json:",omitempty"`
	// Conflicts are credential helpers that do not exist yet and would be
	// created inside a directory the command's writable_checkouts named:
	// plantable there, and sealing that directory would lose what the command
	// writes in it. Wrap refuses the command and names them.
	Conflicts []string `json:"-"`
	// Terminal runs the command as an interactive shell on the helper's
	// controlling terminal: its process group is put in the terminal's
	// foreground, so the shell reads the terminal instead of stopping on
	// SIGTTIN (WrapTerminal). The helper must have been started as the
	// session leader with the terminal as its stdin.
	Terminal bool `json:",omitempty"`
	// OwnNetwork gives the command a network of its own, with loopback alone.
	OwnNetwork bool `json:",omitempty"`
	// DeprecatedReadable are credential files the command can still read and
	// will not in a later release. They are not
	// hidden: the helper names the ones that exist on the command's stderr
	// before it starts (DeprecatedReadableNotice), except on a terminal.
	DeprecatedReadable []string `json:",omitempty"`
	// View is what a command with `files: own` sees of the user's files, nil
	// for one that sees them all.
	View *View `json:",omitempty"`
	// Unkept are paths the workflow named that a command with `files: own`
	// does not get (ownView): Wrap refuses the command and names them.
	Unkept []string `json:"-"`
}

// DeprecatedReadableNotice is the one line a credentials-none command is shown
// before it starts when any of the deprecated-readable files exists, or ""
// when none does. The signal is the path's existence, not a read of it: the
// sandbox cannot see which files a command opens without watching every
// process on the machine.
func DeprecatedReadableNotice(existing []string) string {
	if len(existing) == 0 {
		return ""
	}
	return "reliant: a later release hides " + strings.Join(existing, ", ") + " from credentials: none steps; what to do for public and private chart repositories: " +
		"https://docs.reliantlabs.io/guides/machines/sandbox-agent-commands-credentials-none#helm-chart-repositories\n"
}

// Snapshot is a sealed file inherited by the namespace init, and the private
// path at which its approved bytes will be executed or read.
type Snapshot struct {
	FD   int
	Path string
}

// WrapSecret contains even credential-inheriting commands in a PID namespace.
// Unlike ordinary execution, secret execution may never degrade to no sandbox.
// It is the daemon's: a command with credentials gets the SignalEnv that Wrap
// gives one, but not Wrap's pnpm settings.
func WrapSecret(cmd *exec.Cmd, credentials string, writable Writable, snapshots []Snapshot) string {
	return wrapSecret(cmd, credentials, writable, snapshots, credentialedSignal)
}

// WrapSecretOutsideDaemon is WrapSecret for a program that is not the daemon.
// CredScratchDir is the daemon's: such a program neither makes it nor trusts
// one it finds, so its command always gets the lower version.
func WrapSecretOutsideDaemon(cmd *exec.Cmd, credentials string, snapshots []Snapshot) string {
	return wrapSecret(cmd, credentials, Writable{}, snapshots, func(string, error) int { return signalNoScratch })
}

func wrapSecret(cmd *exec.Cmd, credentials string, writable Writable, snapshots []Snapshot, signal func(self string, selfErr error) int) string {
	self, err := os.Executable()
	if err != nil || !Enabled() {
		return Refusal(errors.New("secret exec requires namespace containment"))
	}
	if err := Available(self); err != nil {
		return Refusal(err)
	}
	plan := Plan{Snapshots: snapshots}
	if credentials != daemonpolicy.CredentialsNone {
		cmd.Env = withSignal(cmd.Env, signal(self, nil))
	} else {
		cmd.Env = withSignal(cmd.Env, 0)
		if writable.Files != nil {
			return Refusal(errors.New("a command with secrets cannot run with files: own"))
		}
		plan = PlanFor(cmd.Dir, cmd.Env, writable)
		plan.Snapshots = snapshots
		if len(plan.Rejected) > 0 || len(plan.Conflicts) > 0 {
			return Refusal(errors.New("secret exec has conflicting writable paths"))
		}
	}
	if refusal := Apply(cmd, self, plan); refusal != "" {
		return refusal
	}
	if !IsInit(cmd) {
		return Refusal(errors.New("secret exec was not contained"))
	}
	return ""
}

// Overlay is one directory the command sees through a private overlay.
type Overlay struct {
	// Path is the directory, absolute.
	Path string
	// Env is the variable that names the directory to the tools that use it
	// (GOCACHE), when there is one. Where the kernel has no unprivileged
	// overlay, the directory is read-only instead and Env points at a private
	// empty one.
	Env string `json:",omitempty"`
	// Records is a directory of forge's own records (forgeRecordOverlays):
	// the command is told, as it exits, which ones it wrote were discarded.
	Records bool `json:",omitempty"`
	// Cache is a cache the daemon creates when it is missing, so that a
	// command cannot be the one to create it.
	Cache bool `json:",omitempty"`
	// Optional is a Cache that is sealed when the daemon cannot create it,
	// rather than the command refused: a directory only later commands use.
	Optional bool `json:",omitempty"`
	// Sealed is sealed when it is missing (a PATH directory under home that
	// does not exist yet).
	Sealed bool `json:",omitempty"`
	// Notice tells the command, as it exits, that what it wrote there was
	// discarded: a cache root, where a step may have meant to leave
	// something for the next one (cacheRootOverlays).
	Notice bool `json:",omitempty"`
	// Tool is a directory later commands run or build from. The command is
	// told what it wrote there was discarded.
	Tool bool `json:",omitempty"`
}

// sandboxFiles are the descriptors Apply added to a command's ExtraFiles for
// the helper (the run directory, its parent and the spec pipe), keyed by the
// *exec.Cmd. os/exec does not own a caller's ExtraFiles, so the parent's
// copies stay open until something closes them: Release.
var sandboxFiles sync.Map // *exec.Cmd -> []*os.File

// sandboxHolds are the directories, besides its working directory, that a
// wrapped command's sandbox makes its own (Plan.Writable and
// Plan.Passthrough: its checkouts, the writable_checkouts it declared, its
// hand-offs), keyed by the *exec.Cmd until Release.
var sandboxHolds sync.Map // *exec.Cmd -> []string

// Holds is every directory cmd's sandbox makes writable or keeps real for it
// besides its working directory: the checkouts and hand-offs it may use. The
// init is undumpable, so a worktree retirement cannot read this from /proc;
// the daemon records it beside the init's own footprint
// (internal/procledger) so a sandboxed command holds exactly the workspaces
// it may write, and no other. Nil for a command Wrap did not sandbox, and
// after Release: read it between Wrap and Release.
func Holds(cmd *exec.Cmd) []string {
	v, ok := sandboxHolds.Load(cmd)
	if !ok {
		return nil
	}
	return append([]string(nil), v.([]string)...)
}

// Release closes the parent's copies of the descriptors Apply handed cmd's
// helper. Call it once cmd.Start has returned, whether it succeeded (the
// child holds its own copies by then) or failed; it is idempotent, and a
// no-op for a command Apply did not rewrite. It never closes the caller's
// own ExtraFiles.
func Release(cmd *exec.Cmd) {
	sandboxHolds.Delete(cmd)
	v, ok := sandboxFiles.LoadAndDelete(cmd)
	if !ok {
		return
	}
	for _, f := range v.([]*os.File) {
		_ = f.Close()
	}
}

// readOnlyHomeRel are paths under the user's home that later runs trust: what a
// shell sources, what git is configured with, the memory and skills every chat
// loads, and the releases the daemon is upgraded to. A command that may not
// hold credentials must not be able to plant code or instructions for one that
// may.
var readOnlyHomeRel = []string{
	".bashrc", ".bash_profile", ".bash_login", ".profile", ".bash_logout",
	".zshrc", ".zshenv", ".zprofile",
	".gitconfig", ".config/git",
	".reliant/reliant.md", ".reliant/skills", ".reliant/releases",
}

// DefaultPlan is the plan for this process's user and daemon.
func DefaultPlan() Plan {
	var hide []string
	for _, c := range daemonpolicy.ProtectedCredentials() {
		hide = append(hide, c.Path)
	}
	hide = append(hide, credentialEnvPaths()...)

	var ro, seal, empty []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		// Not absent: hiding it would make the rest of ~/.forge read-only
		// (applyOverlays), and forge could not take the lock it reads its
		// ledger under.
		empty = append(empty, filepath.Join(home, ".forge", "idp"))
		for _, rel := range readOnlyHomeRel {
			ro = append(ro, filepath.Join(home, rel))
		}
		// Hidden, and sealed for the moment it is missing (Wrap creates it
		// first): a credentials-none command must not be the one to make it.
		scratch := filepath.Join(home, CredScratchRel)
		hide = append(hide, scratch)
		seal = append(seal, scratch)
		ro = append(ro, filepath.Join(home, ".config", "forge"))
		seal = append(seal, filepath.Join(home, ".config", "forge"))
	}
	// forge's config directory, wherever FORGE_HOME or XDG_CONFIG_HOME put
	// it: its credentials file is hidden (daemonpolicy), and the rest is what
	// a later forge believes (storage.json, the storage policy that decides
	// what it deletes; the maintenance cursor; bug-report state), so it is
	// read-only.
	if p, err := credentials.PathFromEnv(); err == nil && p != "" {
		ro = append(ro, filepath.Dir(p))
		seal = append(seal, filepath.Dir(p))
	}
	var deprecated []string
	for _, c := range daemonpolicy.DeprecatedReadableCredentials() {
		deprecated = append(deprecated, c.Path)
	}
	return Plan{Hide: cleanAbs(hide), Empty: cleanAbs(empty), ReadOnly: cleanAbs(ro), Seal: cleanAbs(seal), DeprecatedReadable: cleanAbs(deprecated)}
}

// credentialEnvPaths are the files and sockets the daemon's own credential
// variables point at. The variables are stripped from the child, but what they
// name stays on disk.
func credentialEnvPaths() []string {
	var out []string
	for _, name := range []string{
		"GOOGLE_APPLICATION_CREDENTIALS", "AWS_SHARED_CREDENTIALS_FILE", "AWS_CONFIG_FILE",
		"AWS_WEB_IDENTITY_TOKEN_FILE", "DOCKER_CONFIG", "CLOUDSDK_CONFIG", "GH_CONFIG_DIR",
		"SSH_AUTH_SOCK", "NPM_CONFIG_USERCONFIG",
	} {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" { //nolint:forbidigo // names the files the daemon's credential variables point at; not Reliant configuration
			out = append(out, v)
		}
	}
	out = append(out, filepath.SplitList(os.Getenv("KUBECONFIG"))...) //nolint:forbidigo // names the kubeconfig files; not Reliant configuration
	return out
}

func cleanAbs(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range in {
		p = strings.TrimSpace(p)
		if p == "" || !filepath.IsAbs(p) {
			continue
		}
		p = filepath.Clean(p)
		if p == "/" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

var (
	disabled   atomic.Bool
	dispatched atomic.Bool
)

// Disable turns the sandbox off for the rest of the process: Apply then leaves
// every command as it was. It is for test binaries whose subject is not the
// sandbox and which run on a host that does not allow it; nothing in the daemon
// calls it.
func Disable() { disabled.Store(true) }

// Enabled reports whether Apply will sandbox a credentials-none command. It is
// true only in a program that called Dispatch: the helper is the program
// itself, re-executed, so a program that does not handle HelperArg must not
// start one (a test binary would run its whole suite again, recursively). The
// reliant binary calls Dispatch first thing in main.
func Enabled() bool { return !disabled.Load() && dispatched.Load() }

// DispatchForTest is Dispatch for a test binary's TestMain whose tests run
// credentials-none commands but are not about the sandbox: on a host that does
// not allow the sandbox it turns it off, so those tests check what they were
// written to check. The sandbox's own tests do not use it.
func DispatchForTest() {
	Dispatch()
	self, err := os.Executable()
	if err != nil || Available(self) != nil {
		Disable()
	}
}

// SignalEnv is the variable a credentialed command finds a version in when
// every credentials-none command on this daemon runs in the sandbox: usually
// SignalVersion, and signalNoScratch when there is no credentialed scratch it
// may rely on. A credentialed step that keeps state where a credentials-none
// step could once tamper with it (/tmp, a scratch directory) reads it and fails
// closed below the version it needs; the PR pipeline's credentialed steps
// require 2.
//
// Absent means the sandbox is not in force here: another platform, a kernel
// that refuses it, a program that never called Dispatch. It never means that
// this is not known yet: until the probe has answered, no credentials-none
// command runs, so the variable is set.
const SignalEnv = "RELIANT_CREDSANDBOX_VERSION"

// SignalVersion is the sandbox's version as SignalEnv reports it. Raise it only
// when a credentials-none command loses a capability a credentialed step relies
// on it lacking; never lower it.
//
//   - 1: credential files hidden, trusted startup files read-only.
//   - 2: also the daemon binary, git and daemon config, credential helpers and
//     shared checkouts read-only; private Go and tool caches; a private /tmp and
//     /var/tmp; CredScratchDir hidden, and there for the credentialed command.
const SignalVersion = 2

// signalNoScratch is what SignalEnv reports where the sandbox is in force but
// CredScratchDir could not be prepared, is another daemon's, or the program is
// no daemon (WrapSecretOutsideDaemon): whatever is at that path must not be
// trusted, so it is not version 2.
const signalNoScratch = 1

// signalWait is how long a credentialed command waits for the probe's answer
// before it starts with SignalEnv set (inForce). A variable for the tests.
var signalWait = 5 * time.Second

// executable is os.Executable, a variable for the tests.
var executable = os.Executable

// RequiredEnv, set to 1, makes this package's tests (and the daemon's that
// build the sandbox) fail rather than skip on a host whose processes cannot
// build the sandbox: a gate that must prove it is never green with every
// sandbox test skipped. Read by tests only.
const RequiredEnv = "RELIANT_REQUIRE_CREDSANDBOX"

// SandboxHostRequirement is what a host lacks when the sandbox is unavailable
// to a process, and how to give it.
const SandboxHostRequirement = "this process cannot build the credentials sandbox (unprivileged user, mount and PID namespaces). " +
	"On Ubuntu with kernel.apparmor_restrict_unprivileged_userns=1 run it under an AppArmor profile that grants userns " +
	"(the reliant daemon's, reliant-daemon: a child of /opt/reliant/bin/reliant), or set " +
	"`sysctl -w kernel.apparmor_restrict_unprivileged_userns=0`; elsewhere check user.max_user_namespaces > 0 and " +
	"kernel.unprivileged_userns_clone=1"

// errScratchNotMade reports a credentialed scratch directory that a process
// with no daemon data directory did not make: it is left alone and not
// trusted (see scratch_linux.go).
var errScratchNotMade = errors.New("a credentialed scratch directory this process did not make is there; " +
	"with no daemon data directory it is not this process's to replace")

// CredScratchRel is CredScratchDir under the user's home.
const CredScratchRel = ".reliant/cred-scratch" //nolint:gosec // a directory name, not a credential

// CredScratchDir is the root a credentialed command keeps its scratch in: the
// daemon creates it, mode 0700, before any command runs, and a credentials-none
// command cannot see it, so it can neither read nor plant anything there.
// Empty when there is no home directory.
func CredScratchDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, CredScratchRel)
}

// Wrap prepares cmd, which has not been started, for its credentials. A
// credentials-none command (daemonpolicy.CredentialsNone) gets the sandbox, with
// the plan for its directory (PlanFor) and this binary as the helper; writable
// is what it declared it writes (Writable). Any other command gets SignalEnv
// unless the sandbox is not in force for its credentials-none peers. A non-empty
// refusal means the command must not run.
func Wrap(cmd *exec.Cmd, credentials string, writable Writable) (refusal string) {
	return wrap(cmd, credentials, writable, wrapOptions{})
}

// WrapNoNetwork is Wrap for a command that also has no network
// (daemonpolicy.NetworkNone). It goes with `credentials: none`, and unlike Wrap
// it refuses where the sandbox is not in force rather than run the command
// with a network.
func WrapNoNetwork(cmd *exec.Cmd, credentials string, writable Writable) (refusal string) {
	if credentials != daemonpolicy.CredentialsNone {
		return Refusal(errors.New("network: none needs credentials: none"))
	}
	self, err := os.Executable()
	if err == nil && !Enabled() {
		err = errors.New("the sandbox is not in force in this process")
	}
	if err == nil {
		err = Available(self)
	}
	if err != nil {
		return Refusal(fmt.Errorf("network: none cannot be provided on this machine: %w", err))
	}
	return wrap(cmd, credentials, writable, wrapOptions{noNetwork: true})
}

type wrapOptions struct {
	terminal  bool
	noNetwork bool
}

// resolverSocket is the name resolver's socket: it looks names up on the
// network for its callers.
const resolverSocket = "systemd/resolve/io.systemd.Resolve"

// WrapTerminal is Wrap for an interactive shell on a terminal, run with
// `credentials: none`: an org that forces it on its machines (the run's org
// stamp, control-plane docs/design/org-policies.md §5.4) gets it on the
// terminals opened for its work too. cmd must be set up to become the session
// leader with the terminal as its controlling terminal (Setsid, Setctty, the
// terminal as stdin); the shell then runs in the terminal's foreground
// (Plan.Terminal). It declares no writable checkout beyond its own working
// directory.
func WrapTerminal(cmd *exec.Cmd) (refusal string) {
	return wrap(cmd, daemonpolicy.CredentialsNone, Writable{}, wrapOptions{terminal: true})
}

// credentialedSignal is the version a command with credentials finds in
// SignalEnv, 0 for none. Version 2 includes a scratch only credentialed
// commands can reach: it is made (and checked) only where the sandbox is in
// force, and without it the command gets a version below 2, so a step that
// needs the scratch fails closed.
func credentialedSignal(self string, selfErr error) int {
	if !Enabled() || !inForce(self, selfErr) {
		return 0
	}
	err := ensureCredScratch()
	if errors.Is(err, errScratchNotMade) {
		// Expected in a process that is not a daemon (a test binary): the
		// scratch there is the daemon's, and stays its.
		logging.Debug("credsandbox: the credentialed scratch directory is not this process's, so this credentialed command gets a lower "+SignalEnv,
			"path", CredScratchDir(), "version", signalNoScratch)
		return signalNoScratch
	}
	if err != nil {
		logging.Warn("credsandbox: the credentialed scratch directory could not be prepared, so this credentialed command gets a lower "+SignalEnv,
			"path", CredScratchDir(), "version", signalNoScratch, "error", err)
		return signalNoScratch
	}
	return SignalVersion
}

func wrap(cmd *exec.Cmd, credentials string, writable Writable, opts wrapOptions) (refusal string) {
	self, err := executable()
	if writable.Files != nil {
		if refusal := ownFilesRefusal(self, err, credentials); refusal != "" {
			return refusal
		}
	}
	if credentials != daemonpolicy.CredentialsNone {
		signal := credentialedSignal(self, err)
		cmd.Env = withSignal(cmd.Env, signal)
		if signal == SignalVersion {
			// pnpm's stores live in that scratch: a credentialed install
			// never links from a store a credentials-none command could
			// change through the link (pnpm_credentialed_linux.go).
			cmd.Env = credentialedPnpmEnv(cmd.Env, cmd.Dir)
		}
		return ""
	}
	if err != nil {
		return Refusal(fmt.Errorf("locating the sandbox helper binary: %w", err))
	}
	if !Enabled() {
		return ""
	}
	cmd.Env = withSignal(cmd.Env, 0)
	plan := PlanFor(cmd.Dir, cmd.Env, writable)
	plan.Terminal = opts.terminal
	if opts.noNetwork {
		plan.OwnNetwork = true
		// In Hide too, for a helper of a release that does not know Sockets
		// (during a daemon upgrade).
		plan.Hide = append(plan.Hide, filepath.Join(runtimeRoot, resolverSocket))
		plan.Sockets = append(plan.Sockets, filepath.Join(runtimeRoot, resolverSocket))
	}
	if refusal := plan.ownFilesRefusal(); refusal != "" {
		return refusal
	}
	if len(plan.Rejected)+len(plan.Conflicts) > 0 {
		// Here, or each question below would wait for a probe of its own.
		if err := Available(self); noAnswer(err) {
			return Refusal(err)
		}
	}
	// Only where the sandbox is in force: elsewhere nothing is read-only, so
	// there is nothing a declared directory could be refused.
	if len(plan.Rejected) > 0 && Available(self) == nil {
		return rejectedRefusal(plan.Rejected, writable.HandOffsOnly)
	}
	if len(plan.Conflicts) > 0 && Available(self) == nil {
		return conflictRefusal(plan.Conflicts)
	}
	if refusal = Apply(cmd, self, plan); refusal == "" && IsInit(cmd) {
		sandboxHolds.Store(cmd, cleanAbs(append(append([]string(nil), plan.Writable...), plan.Passthrough...)))
	}
	return refusal
}

// ownFilesRefusal refuses a command with `files: own` where the sandbox cannot
// give it that: it would run and see everything.
func ownFilesRefusal(self string, selfErr error, credentials string) string {
	if credentials != daemonpolicy.CredentialsNone {
		return Refusal(errors.New("files: own needs credentials: none"))
	}
	err := selfErr
	if err == nil && !Enabled() {
		err = errors.New("the sandbox is not in force in this process")
	}
	if err == nil {
		err = Available(self)
	}
	if err != nil {
		return Refusal(fmt.Errorf("files: own cannot be provided on this machine: %w", err))
	}
	return ""
}

// ownFilesRefusal is why a command with `files: own` does not run: a path its
// workflow named cannot be given to it, or its own directory cannot be told
// from another repository's. "" when it can run.
func (p Plan) ownFilesRefusal() string {
	switch {
	case len(p.Unkept) > 0:
		return fmt.Sprintf("reliant: `files: own` command not run: %s cannot be one of its files. A link leads there, or it holds the user's whole home, "+
			"cache or projects directory. Name the directory itself in the workflow's readable, writable_checkouts or work_dir.", strings.Join(p.Unkept, ", "))
	case p.View != nil && p.View.unsearched != nil:
		return fmt.Sprintf("reliant: `files: own` command not run: %s was not searched to the end for checkouts of other repositories, which the command must not see: %v. "+
			"Remove what it does not need, or start in a smaller checkout.", p.View.Dir, p.View.unsearched)
	}
	return ""
}

// conflictRefusal is what a command reports when a credential helper the git
// config names would live in a directory it declared it writes.
func conflictRefusal(helpers []string) string {
	return fmt.Sprintf("reliant: `credentials: none` command not run: %s, a git credential helper (or a link on the way to "+
		"one, or to a config git trusts) that does not exist yet or is a link, is in a directory the command's "+
		"writable_checkouts names, where the command could plant or replace it for a later credentialed git. Move it "+
		"out of that directory, or create the helper itself there in place of the link.", strings.Join(helpers, ", "))
}

// engineConflictNotice is the one line a command is shown before it starts when
// a container engine's socket is where the sandbox cannot keep it hidden, or ""
// when none is.
func engineConflictNotice(sockets []string) string {
	if len(sockets) == 0 {
		return ""
	}
	return "reliant: the container engine socket " + strings.Join(sockets, ", ") + " cannot be kept hidden if the engine creates it " +
		"again while this command runs: its directory is the command's own, a checkout or a system directory, also where another mount " +
		"shows it there; point the daemon's DOCKER_HOST, CONTAINER_HOST or XDG_RUNTIME_DIR at another directory, or run the command in " +
		"another directory\n"
}

// rejectedRefusal is what a command whose declared writable directories the
// rules refused reports.
func rejectedRefusal(rejected []string, handOffsOnly bool) string {
	allowed := "a shared project checkout, a directory inside one, or a directory inside the cache directory (XDG_CACHE_HOME or ~/.cache) apart from the tools' caches"
	if handOffsOnly {
		allowed = "a directory inside the cache directory (XDG_CACHE_HOME or ~/.cache) apart from the tools' caches: an agent's shell may be given a scratch clone there, never a shared checkout"
	}
	return fmt.Sprintf("reliant: `credentials: none` command not run: writable_checkouts names %s, which it may not write. "+
		"Each entry must be %s. Fix the workflow's writable_checkouts.", strings.Join(rejected, ", "), allowed)
}

// withSignal is env (nil: this process's) with SignalEnv set to version, and
// without it for 0: a value this process inherited (a daemon started by a
// credentialed step) says nothing about this daemon's sandbox.
func withSignal(env []string, version int) []string {
	if env == nil {
		env = os.Environ() //nolint:forbidigo // a command with no environment of its own inherits this process's
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, SignalEnv+"=") {
			out = append(out, kv)
		}
	}
	if version > 0 {
		out = append(out, SignalEnv+"="+strconv.Itoa(version))
	}
	return out
}

// ErrUnavailable wraps the reason this host refused the sandbox.
var ErrUnavailable = errors.New("credentials: none needs a filesystem sandbox that this machine did not allow")

// errProbeUnfinished and errProbeNotRun are what Available returns while it is
// not known whether this machine allows the sandbox: the probe ran out of time,
// or the machine was short of something it needs.
var (
	errProbeUnfinished = errors.New("the check whether this machine allows the sandbox has not finished")
	errProbeNotRun     = errors.New("the check whether this machine allows the sandbox could not run")
)

// noAnswer reports whether err says nothing about the machine. It is not
// remembered: a later command asks again.
func noAnswer(err error) bool {
	return errors.Is(err, errProbeUnfinished) || errors.Is(err, errProbeNotRun)
}

// Refusal is what a command that could not start in the sandbox reports.
func Refusal(cause error) string {
	if errors.Is(cause, errProbeUnfinished) {
		return fmt.Sprintf("reliant: `credentials: none` command not run: %v. It never runs without the sandbox it needs, so it was refused. "+
			"Run it again: a new check starts once this one has ended. The daemon's log says what it waits for.", cause)
	}
	if errors.Is(cause, errProbeNotRun) {
		return fmt.Sprintf("reliant: `credentials: none` command not run: %v. It never runs without the sandbox it needs, so it was refused. "+
			"Run it again in a few seconds: the check is then made anew.", cause)
	}
	return fmt.Sprintf("reliant: `credentials: none` command not run: %v. "+
		"Without the sandbox it could read the daemon's credential files, so it was refused. "+
		"Run the daemon where unprivileged user, mount and PID namespaces are permitted "+
		"(inside a container, its default seccomp profile blocks them).", cause)
}
