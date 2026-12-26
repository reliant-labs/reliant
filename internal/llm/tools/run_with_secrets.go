// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/secretexec"
)

// run_with_secrets runs one command, on the run's own machine, with stored
// secrets in its environment, after the person approves that exact use on a
// card (the agent-secret-use proposal, #4389, "2. Use"). The agent never
// sees a value: the control plane seals each one to a key the machine made
// for this one run, the machine opens it, and masks it out of the output
// before any byte leaves.
//
// The flow:
//
//  1. PrepareAutomation (the card's preview, attended runs only): resolve
//     each reference against the secrets the owner may use (list_secrets'
//     catalog), refuse what cannot work with one line naming the fix, ask
//     the machine for the digests the card binds (exec.prepare, no key), and
//     raise a secret_use card whose hash covers everything it shows.
//  2. Execute (after approval, inside the one ExecuteTools attempt): plan
//     the card again with a fresh key from the machine, refuse unless it is
//     exactly the approved card (a script edited after approval changes its
//     digest), mint the one-use ticket for the approval and resolve the
//     sealed values, then run the command with them.
//
// Nothing secret passes through this file: no value, and no sealed value
// in a tool input, result, log or error.

const ToolRunWithSecrets = "run_with_secrets"

// PreviewKindSecretUse is ActivationPreview.Kind for a run_with_secrets card.
const PreviewKindSecretUse = "secret_use"

// secretUseHashPrefix versions the card hash.
const secretUseHashPrefix = "secret_use:v1:"

// Limits on what one call may ask for, so a card stays readable.
const (
	maxSecretUseArgv         = 64
	maxSecretUseArg          = 4096
	maxSecretUseSecrets      = 10
	maxSecretUseDestinations = 20
	maxSecretUseReason       = 500
)

// secretUseTimeoutMs bounds the command; secretUseSendTimeoutMs is how long
// the worker waits for the machine's answer (a little longer).
const (
	secretUseTimeoutMs     = 540_000
	secretUseSendTimeoutMs = 600_000
	secretUsePrepareMs     = 60_000
)

// secretUseWarning is shown on every card, verbatim.
const secretUseWarning = "The value will be on this machine while the command runs; the command can print or send it. Approve only a command you have read."

// secretUseUnattended is the refusal of a call in an unattended run.
const secretUseUnattended = "unattended: run_with_secrets needs a person to approve each use"

// secretUseUnavailable is the refusal where there is no control plane, or
// the worker cannot reach one.
const secretUseUnavailable = "run_with_secrets is not available here: stored secrets need the hosted control plane"

// Exec eligibility as list_secrets' catalog reports it.
const (
	SecretExecUnknown         = "unknown"
	SecretExecAllowed         = "allowed"
	SecretExecNeedsGrant      = "needs_grant"
	SecretExecUnsupportedKind = "unsupported_kind"
)

// SecretUseQuery names one secret as a reference does: Project and
// Environment names, or Environment alone as an environment id.
type SecretUseQuery struct {
	Project     string
	Environment string
	ByID        bool
	Name        string
}

// Label is the reference as a person writes it.
func (q SecretUseQuery) Label() string {
	if q.ByID {
		return q.Environment + "/" + q.Name
	}
	return q.Project + "/" + q.Environment + "/" + q.Name
}

// SecretUseCandidate is one secret the owner may use that a query reached:
// names and metadata, never a value.
type SecretUseCandidate struct {
	OrgID         string
	OrgName       string
	Project       string
	Environment   string
	EnvironmentID string
	Name          string
	Protected     bool
	Orphaned      bool
	// IsSet and Version describe the current version.
	IsSet   bool
	Version uint32
	// Exec is one of the SecretExec* values.
	Exec string
}

// SecretUseCatalog finds the secrets the run's owner may use. internal/app
// implements it over the control plane's ListUsableSecrets.
type SecretUseCatalog interface {
	// FindSecrets returns every usable secret whose name contains q.Name in
	// q's project (or environment id); the tool matches exactly, and names
	// the rest as candidates.
	FindSecrets(ctx context.Context, userID string, q SecretUseQuery) ([]SecretUseCandidate, error)
}

// ListerCatalog is SecretUseCatalog over list_secrets' SecretLister (the
// control plane's ListUsableSecrets, as the owner), with metadata, so each
// candidate carries its current version.
type ListerCatalog struct{ Lister SecretLister }

// FindSecrets implements SecretUseCatalog.
func (c ListerCatalog) FindSecrets(ctx context.Context, userID string, q SecretUseQuery) ([]SecretUseCandidate, error) {
	f := SecretFilter{NameContains: q.Name, IncludeMetadata: true}
	if q.ByID {
		f.Environment = q.Environment
	} else {
		f.Project = q.Project
	}
	listing, err := c.Lister.ListUsableSecrets(ctx, userID, f)
	if err != nil {
		return nil, err
	}
	out := make([]SecretUseCandidate, 0, len(listing.Secrets))
	for _, s := range listing.Secrets {
		cand := SecretUseCandidate{
			OrgID: s.OrgID, OrgName: s.OrgName, Project: s.Project, Environment: s.Environment,
			EnvironmentID: s.EnvironmentID, Name: s.Name, Protected: s.Protected, Orphaned: s.Orphaned,
			Exec: s.Exec,
		}
		if s.Store == "self-run" && cand.Exec == SecretExecUnknown {
			// Only an environment's hosted store is reachable for exec.
			cand.Exec = SecretExecUnsupportedKind
		}
		if s.Metadata != nil {
			cand.IsSet, cand.Version = s.Metadata.IsSet, s.Metadata.CurrentVersion
		}
		out = append(out, cand)
	}
	return out, nil
}

// SecretExecMachine is the run's own machine, resolved once.
type SecretExecMachine struct {
	DaemonID string
	Name     string
	// SecretExec: the daemon's registration lists secretexec.Capability.
	SecretExec bool
}

// SecretExecMachines reaches the run's own machine, pinned by id: the
// ticket is bound to one daemon. internal/app implements it over the daemon
// router. The command itself runs through the tool's daemon client
// (rctx.ToolContext.Daemon), the one an org's forced `credentials: none`
// wraps; a machine other than the one that made the exec's key cannot open
// its values, so a run routed elsewhere fails closed.
type SecretExecMachines interface {
	// RunMachine resolves the machine this call runs on, as the run's other
	// tools are routed.
	RunMachine(ctx context.Context, userID string) (SecretExecMachine, error)
	// Prepare sends secretexec.CommandPrepare to daemonID. Its error says why
	// the machine did not answer (RefuseSecretUse) when that is known.
	Prepare(ctx context.Context, userID, daemonID string, req secretexec.PrepareRequest) (secretexec.PrepareResponse, error)
}

// RunWithSecretsParams is a run_with_secrets call.
type RunWithSecretsParams struct {
	Argv         []string          `json:"argv" jsonschema:"required,description=The command as an argv: argv[0] is the program or script and each argument is its own element. No shell: write a script for a pipeline."`
	WorkingDir   string            `json:"working_dir" jsonschema:"required,description=Absolute path of the directory the command runs in (usually the checkout)."`
	Secrets      map[string]string `json:"secrets" jsonschema:"required,description=Environment variable -> stored secret: <project>/<env>/<NAME> as list_secrets labels it (or <project>/<env> when NAME equals the variable\\, or <environment id>/<NAME>)."`
	Destinations []string          `json:"destinations,omitempty" jsonschema:"description=Hosts the command will send the secret to\\, e.g. api.cloudflare.com. Shown on the card as declared\\, not enforced."`
	Credentials  string            `json:"credentials,omitempty" jsonschema:"enum=none,enum=inherit,description=none (default): the command gets none of the person's other GitHub\\, git\\, ssh or cloud credentials. inherit: the machine's own environment as the shell tool has it."`
	Reason       string            `json:"reason" jsonschema:"required,description=Why the command needs these secrets\\, in one or two plain sentences. Shown on the card."`
}

const runWithSecretsDescription = `Run one command on this chat's machine with stored secrets in its environment, after the person approves that exact use. Use it when the person asked you to run something that needs a stored secret — for example a repo script that reads CLOUDFLARE_API_TOKEN from its environment. Where they fit, prefer a workflow's http/request@1 credential slot or a typed integration action: they never put a value in a process at all.

How:
1. Call list_secrets first to find the secret's exact <project>/<env>/<NAME>.
2. Call run_with_secrets with the argv (no shell string: write a script for a pipeline), the working directory, secrets {ENV_VAR: "<project>/<env>/<NAME>"}, the hosts it will contact (destinations) and your reason.
3. The person sees a card naming each secret and its version, the exact command, the machine, every file the command names with its sha256, the checkout's HEAD and any uncommitted diff, and approves Run once or denies. Each use needs its own approval; an unattended run cannot use this tool. If their approvals setting is skip all and they prompted this turn themselves, that setting approves the use and no card is shown.

You never see a value: it is injected into the command's environment only, and masked out of its output. The result is the exit code, the masked output and an "injected: NAME (project/env, vN)" line per secret. If the script changes after approval, the run is refused: approve again. credentials defaults to none, which withholds the person's other credentials from the command.

NEVER look for secret values anywhere else: not in Kubernetes Secrets, GCP Secret Manager or any cloud secret manager, OpenBao directly, .env files, shell history or other machines, and never ask the person to paste a value or mint a second credential. If run_with_secrets refuses, tell the person what it said (for example that an org admin must grant secret:use), and stop.`

type runWithSecretsTool struct {
	Tool
	repo     runCallerStore
	catalog  SecretUseCatalog
	machines SecretExecMachines
	resolver secretexec.Resolver
}

// Preserve the approval hook when a workflow/global setting binds parameters.
func (t *runWithSecretsTool) Bindings() Bindings { return t.Tool.(BindableTool).Bindings() }
func (t *runWithSecretsTool) WithBindings(bindings Bindings) (Tool, error) {
	bound, err := t.Tool.(BindableTool).WithBindings(bindings)
	if err != nil {
		return t, err
	}
	clone := *t
	clone.Tool = bound
	return &clone, nil
}

type runWithSecretsTypedTool struct{ outer *runWithSecretsTool }

func (t *runWithSecretsTypedTool) Name() string        { return ToolRunWithSecrets }
func (t *runWithSecretsTypedTool) Description() string { return runWithSecretsDescription }
func (t *runWithSecretsTypedTool) RequiresPermission(RunWithSecretsParams) (bool, error) {
	return true, nil
}

// NewRunWithSecretsTool builds run_with_secrets. Any nil dependency makes it
// refuse (a self-hosted deployment has no stored secrets).
func NewRunWithSecretsTool(repo runCallerStore, catalog SecretUseCatalog, machines SecretExecMachines, resolver secretexec.Resolver) Tool {
	t := &runWithSecretsTool{repo: repo, catalog: catalog, machines: machines, resolver: resolver}
	t.Tool = NewToolWrapper[RunWithSecretsParams, ToolResponse](&runWithSecretsTypedTool{outer: t})
	return t
}

func (t *runWithSecretsTool) available() bool {
	return t.catalog != nil && t.machines != nil && t.resolver != nil
}

// secretUseSlot is one environment variable and the secret it asks for.
type secretUseSlot struct {
	envVar string
	query  SecretUseQuery
}

// secretUseRequest is a validated call.
type secretUseRequest struct {
	argv         []string
	workingDir   string
	slots        []secretUseSlot
	destinations []string
	credentials  string
	reason       string
}

// validate checks p the same way at preview and at execution. Its errors are
// one printable line each.
func (p RunWithSecretsParams) validate() (secretUseRequest, error) {
	var r secretUseRequest
	if len(p.Argv) == 0 || strings.TrimSpace(p.Argv[0]) == "" {
		return r, errors.New("argv is required: the program or script, then each argument as its own element")
	}
	if len(p.Argv) > maxSecretUseArgv {
		return r, fmt.Errorf("argv has %d elements; at most %d (write a script)", len(p.Argv), maxSecretUseArgv)
	}
	for i, a := range p.Argv {
		if len(a) > maxSecretUseArg || strings.ContainsRune(a, 0) {
			return r, fmt.Errorf("argv[%d] is too long or contains a NUL byte", i)
		}
	}
	if len(p.Argv) >= 3 && isShellName(p.Argv[0]) && p.Argv[1] == "-c" {
		return r, errors.New("argv must not be a shell string (" + filepath.Base(p.Argv[0]) + " -c): run the program directly, or write a script and run that")
	}
	if !isAbsAnyOS(p.WorkingDir) {
		return r, errors.New("working_dir must be an absolute path (the checkout the command runs in)")
	}
	if len(p.Secrets) == 0 {
		return r, errors.New("secrets is required: {ENV_VAR: \"<project>/<env>/<NAME>\"} (list_secrets shows each secret's)")
	}
	if len(p.Secrets) > maxSecretUseSecrets {
		return r, fmt.Errorf("at most %d secrets per command", maxSecretUseSecrets)
	}
	vars := make([]string, 0, len(p.Secrets))
	for v := range p.Secrets {
		vars = append(vars, v)
	}
	sort.Strings(vars)
	for _, v := range vars {
		if err := secretexec.CheckEnvVar(v); err != nil {
			return r, errors.New(strings.TrimPrefix(err.Error(), "secretexec: "))
		}
		q, err := parseSecretUseRef(v, p.Secrets[v])
		if err != nil {
			return r, err
		}
		r.slots = append(r.slots, secretUseSlot{envVar: v, query: q})
	}
	switch c := strings.ToLower(strings.TrimSpace(p.Credentials)); c {
	case "", "none":
		r.credentials = "none"
	case "inherit":
		r.credentials = "inherit"
	default:
		return r, fmt.Errorf("credentials %q is not one of none, inherit", p.Credentials)
	}
	if len(p.Destinations) > maxSecretUseDestinations {
		return r, fmt.Errorf("at most %d destinations", maxSecretUseDestinations)
	}
	for _, d := range p.Destinations {
		d = flattenLine(d)
		if d == "" {
			continue
		}
		if len(d) > 253 {
			return r, errors.New("a destination is a host name, at most 253 characters")
		}
		r.destinations = append(r.destinations, d)
	}
	r.reason = flattenLine(p.Reason)
	if r.reason == "" {
		return r, errors.New("reason is required: say why the command needs these secrets")
	}
	if utf8.RuneCountInString(r.reason) > maxSecretUseReason {
		r.reason = string([]rune(r.reason)[:maxSecretUseReason])
	}
	r.argv = append([]string(nil), p.Argv...)
	r.workingDir = p.WorkingDir
	return r, nil
}

// isAbsAnyOS reports whether dir is absolute on the daemon's OS, which may
// not be the worker's: a POSIX path, a UNC path, or a drive path (C:\…).
func isAbsAnyOS(dir string) bool {
	if filepath.IsAbs(dir) || strings.HasPrefix(dir, "/") || strings.HasPrefix(dir, `\\`) {
		return true
	}
	return len(dir) > 2 && dir[1] == ':' && (dir[2] == '\\' || dir[2] == '/')
}

// isShellName reports whether argv0 names a shell, whose -c would turn an
// argv back into a shell string.
func isShellName(argv0 string) bool {
	switch strings.TrimSuffix(strings.ToLower(filepath.Base(argv0)), ".exe") {
	case "sh", "bash", "zsh", "dash", "ksh", "fish", "csh", "tcsh", "pwsh", "powershell", "cmd":
		return true
	}
	return false
}

// parseSecretUseRef reads one reference: <project>/<env>/<NAME>,
// <project>/<env> (NAME is the variable), or <environment id>/<NAME>.
func parseSecretUseRef(envVar, ref string) (SecretUseQuery, error) {
	ref = strings.TrimSpace(ref)
	parts := strings.Split(ref, "/")
	for _, s := range parts {
		if strings.TrimSpace(s) == "" || s != strings.TrimSpace(s) {
			return SecretUseQuery{}, fmt.Errorf("secret %q for %s is not <project>/<env>/<NAME> (list_secrets shows each secret's)", ref, envVar)
		}
	}
	switch len(parts) {
	case 3:
		return SecretUseQuery{Project: parts[0], Environment: parts[1], Name: parts[2]}, nil
	case 2:
		if _, err := uuid.Parse(parts[0]); err == nil {
			return SecretUseQuery{Environment: parts[0], ByID: true, Name: parts[1]}, nil
		}
		return SecretUseQuery{Project: parts[0], Environment: parts[1], Name: envVar}, nil
	}
	return SecretUseQuery{}, fmt.Errorf("secret %q for %s is not <project>/<env>/<NAME> (list_secrets shows each secret's)", ref, envVar)
}

// decode reads a call's input as Run will, bindings applied.
func (t *runWithSecretsTool) decode(call ToolCall) (RunWithSecretsParams, error) {
	input := normalizeModelInput(call.Input, t.ParamSchema())
	if bindings := t.Bindings(); len(bindings) > 0 {
		var err error
		if input, err = ApplyBindings(ToolRunWithSecrets, input, bindings); err != nil {
			return RunWithSecretsParams{}, RefuseActivation("tool bindings could not be applied", err)
		}
	}
	var p RunWithSecretsParams
	decoder := json.NewDecoder(strings.NewReader(input))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		return RunWithSecretsParams{}, RefuseActivation("tool input is not a valid run_with_secrets call", err)
	}
	return p, nil
}

// secretUsePlan is a card and what its execution needs beyond it.
type secretUsePlan struct {
	card    core.SecretUse
	refs    []secretexec.SecretRef
	orgs    []string // each secret's org id, in order
	machine SecretExecMachine
	prep    secretexec.PrepareResponse
}

// refusal is a planning failure: Line is shown to the agent (and the person),
// Err is logged only.
type secretUseRefusal struct {
	Line string
	Err  error
}

func (e *secretUseRefusal) Error() string {
	if e.Err == nil {
		return e.Line
	}
	return e.Line + ": " + e.Err.Error()
}
func (e *secretUseRefusal) Unwrap() error { return e.Err }

func refuseSecretUse(line string, err error) error { return &secretUseRefusal{Line: line, Err: err} }

// RefuseSecretUse is an error whose line the agent and the person read as is
// (no trailing period); err is logged only. A SecretExecMachines returns it
// when it knows why the machine did not answer.
func RefuseSecretUse(line string, err error) error { return refuseSecretUse(line, err) }

// secretUseLine is err's printable line.
func secretUseLine(err error) string {
	var r *secretUseRefusal
	if errors.As(err, &r) {
		return r.Line
	}
	return "run_with_secrets could not prepare the command (logged server-side); nothing ran"
}

// plan resolves r into its card. keygen asks the machine for an exec key
// (execution only). Every refusal happens before any secret is resolved.
func (t *runWithSecretsTool) plan(ctx context.Context, userID string, r secretUseRequest, keygen bool) (secretUsePlan, error) {
	var out secretUsePlan
	machine, err := t.machines.RunMachine(ctx, userID)
	if err != nil {
		return out, refuseSecretUse("run_with_secrets needs this chat's machine, and it could not be reached; nothing ran", err)
	}
	if !machine.SecretExec {
		return out, refuseSecretUse(fmt.Sprintf("update this machine's daemon to use run_with_secrets: daemon %s predates %s or has not reconnected since an upgrade; nothing ran", machine.DaemonID, secretexec.Capability), errors.New("daemon lacks capability"))
	}
	out.machine = machine
	if out.card.Secrets, out.refs, out.orgs, err = resolveSecretUseSlots(ctx, t.catalog, userID, r.slots); err != nil {
		return out, err
	}
	prep, err := t.machines.Prepare(ctx, userID, machine.DaemonID, secretexec.PrepareRequest{Argv: r.argv, WorkingDir: r.workingDir, Keygen: keygen})
	if err != nil {
		var refusal *secretUseRefusal
		if errors.As(err, &refusal) {
			return out, err
		}
		return out, refuseSecretUse("the machine could not inspect the command (the cause is logged server-side); nothing ran", err)
	}
	if prep.ArgvSHA256 != secretexec.ArgvDigest(r.argv) {
		return out, refuseSecretUse("the machine digested a different command than was asked for; nothing ran", errors.New("argv digest mismatch"))
	}
	if keygen && (prep.ExecID == "" || prep.RecipientPublicKey == "") {
		return out, refuseSecretUse("the machine did not make a key for this run; update its daemon and approve again", errors.New("no exec key"))
	}
	out.prep = prep
	fillSecretUseCard(&out.card, r, machine, prep)
	return out, nil
}

// resolveSecretUseSlots resolves every slot against catalog, as userID: the
// card's secrets and, in the same order, the refs the ticket binds and the
// secrets' org ids.
func resolveSecretUseSlots(ctx context.Context, catalog SecretUseCatalog, userID string, slots []secretUseSlot) ([]core.SecretUseRef, []secretexec.SecretRef, []string, error) {
	var secrets []core.SecretUseRef
	var orgs []string
	var refs []secretexec.SecretRef
	for _, slot := range slots {
		ref, org, err := resolveSecretUseRef(ctx, catalog, userID, slot)
		if err != nil {
			return nil, nil, nil, err
		}
		orgs = append(orgs, org)
		secrets = append(secrets, ref)
		refs = append(refs, secretexec.SecretRef{Environment: ref.EnvironmentID, Name: ref.Name})
	}
	return secrets, refs, orgs, nil
}

// fillSecretUseCard fills everything on card but its secrets: the command,
// the machine it runs on and what prep says about it, and the request's
// credentials, destinations and reason.
func fillSecretUseCard(card *core.SecretUse, r secretUseRequest, machine SecretExecMachine, prep secretexec.PrepareResponse) {
	name := machine.Name
	if name == "" {
		name = prep.Machine
	}
	card.Argv = r.argv
	card.WorkingDir = r.workingDir
	card.MachineName = name
	card.DaemonID = machine.DaemonID
	card.ArgvSHA256 = prep.ArgvSHA256
	card.ScriptSHA256 = prep.ScriptSHA256
	for _, f := range prep.Files {
		card.Files = append(card.Files, core.SecretUseFile{ArgvIndex: f.ArgvIndex, Path: f.Path, SHA256: f.SHA256})
	}
	card.Head = prep.Head
	card.Dirty = prep.Dirty
	card.Diff = prep.Diff
	card.DiffTruncated = prep.DiffTruncated
	card.Credentials = r.credentials
	card.Destinations = r.destinations
	card.Reason = r.reason
}

// SecretUseCard is a secret_use card raised for a command its caller
// prepared on its own machine (`reliant secret exec`, through
// SecretExecService): the card, the refs its ticket binds (one per
// distinct secret), and its title, body and hash exactly as run_with_secrets
// raises them.
type SecretUseCard struct {
	Card  core.SecretUse
	Refs  []secretexec.SecretRef
	Title string
	Body  string
	Hash  string
}

// PlanSecretUseCard is run_with_secrets' card for p, run on machine, where
// prep is what that machine reported about the command
// (secretprepare.Describe). The secrets are resolved against catalog as userID,
// with run_with_secrets' refusals; an error's printable line is
// SecretUseRefusalLine(err).
func PlanSecretUseCard(ctx context.Context, catalog SecretUseCatalog, userID string, p RunWithSecretsParams, machine SecretExecMachine, prep secretexec.PrepareResponse) (SecretUseCard, error) {
	r, err := p.validate()
	if err != nil {
		return SecretUseCard{}, refuseSecretUse(err.Error()+"; nothing ran", err)
	}
	if prep.ArgvSHA256 != secretexec.ArgvDigest(r.argv) {
		return SecretUseCard{}, refuseSecretUse("the machine digested a different command than was asked for; nothing ran", errors.New("argv digest mismatch"))
	}
	if prep.ScriptSHA256 != secretexec.FilesDigest(prep.Files) {
		return SecretUseCard{}, refuseSecretUse("the files digest does not match the files listed; nothing ran", errors.New("files digest mismatch"))
	}
	var card core.SecretUse
	var refs []secretexec.SecretRef
	if card.Secrets, refs, _, err = resolveSecretUseSlots(ctx, catalog, userID, r.slots); err != nil {
		return SecretUseCard{}, err
	}
	fillSecretUseCard(&card, r, machine, prep)
	return SecretUseCard{Card: card, Refs: distinctRefs(refs), Title: secretUseTitle(card), Body: SecretUseMarkdown(card), Hash: secretUseHash(card)}, nil
}

// SecretUseHash is the hash that binds an approval to exactly card.
func SecretUseHash(card core.SecretUse) string { return secretUseHash(card) }

// SecretUseRefusalLine is err's printable line: the refusal's own words for
// a refusal planning a card made, else a generic line.
func SecretUseRefusalLine(err error) string { return secretUseLine(err) }

// resolveSecretUseRef finds the one secret slot asks for, and refuses what
// cannot be used, naming the fix. It also returns the secret's org id.
func resolveSecretUseRef(ctx context.Context, catalog SecretUseCatalog, userID string, slot secretUseSlot) (core.SecretUseRef, string, error) {
	q := slot.query
	found, err := catalog.FindSecrets(ctx, userID, q)

	if err != nil {
		line := "the stored secrets could not be listed right now; try again later"
		if svcerr.IsUserError(err) {
			if ce := svcerr.ToConnect(err); ce != nil && ce.Message() != "" {
				line = "the stored secrets could not be listed: " + strings.TrimSuffix(flattenLine(ce.Message()), ".")
			}
		}
		return core.SecretUseRef{}, "", refuseSecretUse(line, err)
	}
	var exact []SecretUseCandidate
	var others []string
	for _, c := range found {
		match := c.Name == q.Name
		if q.ByID {
			match = match && c.EnvironmentID == q.Environment
		} else {
			match = match && c.Project == q.Project && c.Environment == q.Environment
		}
		if match {
			exact = append(exact, c)
			continue
		}
		others = append(others, candidateLabel(c))
	}
	switch {
	case len(exact) == 0:
		line := fmt.Sprintf("no stored secret %s that you can use", q.Label())
		if len(others) > 0 {
			sort.Strings(others)
			if len(others) > 5 {
				others = others[:5]
			}
			line += " (did you mean " + strings.Join(others, ", ") + "?)"
		}
		return core.SecretUseRef{}, "", refuseSecretUse(line+"; list_secrets shows the ones you can; nothing ran", errors.New("unknown secret"))
	case len(exact) > 1:
		orgs := make([]string, 0, len(exact))
		for _, c := range exact {
			orgs = append(orgs, orgLabel(c))
		}
		sort.Strings(orgs)
		return core.SecretUseRef{}, "", refuseSecretUse(fmt.Sprintf("%s is ambiguous: it exists in orgs %s; name it by environment id (<environment id>/%s, from list_secrets); nothing ran", q.Label(), strings.Join(orgs, ", "), q.Name), errors.New("ambiguous secret"))
	}
	c := exact[0]
	label := candidateLabel(c)
	switch {
	case c.Orphaned:
		return core.SecretUseRef{}, "", refuseSecretUse(label+" is in a deleted environment and cannot be used; nothing ran", errors.New("orphaned"))
	case c.Exec == SecretExecNeedsGrant:
		return core.SecretUseRef{}, "", refuseSecretUse(fmt.Sprintf("an org admin can grant secret:use on %s/%s: ask one to, then try again; nothing ran", c.Project, c.Environment), errors.New("needs grant"))
	case c.Exec == SecretExecUnsupportedKind:
		return core.SecretUseRef{}, "", refuseSecretUse(label+" is not in a hosted environment's store, so run_with_secrets cannot use it; nothing ran", errors.New("unsupported kind"))
	case !c.IsSet:
		return core.SecretUseRef{}, "", refuseSecretUse(label+" has no current value (it was deleted or never set); nothing ran", errors.New("not set"))
	}
	return core.SecretUseRef{
		EnvVar:        slot.envVar,
		OrgName:       c.OrgName,
		Project:       c.Project,
		Environment:   c.Environment,
		EnvironmentID: c.EnvironmentID,
		Name:          c.Name,
		Version:       c.Version,
		Protected:     c.Protected,
	}, c.OrgID, nil
}

func candidateLabel(c SecretUseCandidate) string {
	if c.Project != "" && c.Environment != "" {
		return c.Project + "/" + c.Environment + "/" + c.Name
	}
	return c.EnvironmentID + "/" + c.Name
}

func orgLabel(c SecretUseCandidate) string {
	if c.OrgName != "" {
		return c.OrgName
	}
	return c.OrgID
}

// secretUseHash binds an approval to exactly the card it showed.
func secretUseHash(c core.SecretUse) string {
	b, _ := json.Marshal(c)
	sum := sha256.Sum256(b)
	return secretUseHashPrefix + hex.EncodeToString(sum[:])
}

// PrepareAutomation implements AutomationApprovalTool: every valid call
// needs its card, and an unattended run never raises one.
func (t *runWithSecretsTool) PrepareAutomation(ctx *rctx.ToolContext, call ToolCall, unattended bool) (ActivationPreview, bool, error) {
	if unattended {
		return ActivationPreview{}, false, RefuseActivation(secretUseUnattended+"; nothing ran.", errors.New("unattended"))
	}
	caller, failure := resolveRunCaller(ctx, t.repo)
	if failure != nil {
		return ActivationPreview{}, false, RefuseActivation("the calling chat could not be resolved", fmt.Errorf("%s", failure.Content))
	}
	if !t.available() {
		return ActivationPreview{}, false, RefuseActivation(secretUseUnavailable+"; nothing ran.", errors.New("no control plane"))
	}
	p, err := t.decode(call)
	if err != nil {
		return ActivationPreview{}, false, err
	}
	r, err := p.validate()
	if err != nil {
		return ActivationPreview{}, false, RefuseActivation(err.Error()+"; nothing ran.", err)
	}
	plan, err := t.plan(ctx.Context, caller.userID, r, false)
	if err != nil {
		return ActivationPreview{}, false, RefuseActivation(secretUseLine(err)+".", err)
	}
	card := plan.card
	return ActivationPreview{
		Title:        secretUseTitle(card),
		Hash:         secretUseHash(card),
		CardRequired: true,
		Kind:         PreviewKindSecretUse,
		SecretUse:    &card,
		Body:         SecretUseMarkdown(card),
		Orgs:         plan.orgs,
	}, true, nil
}

func (t *runWithSecretsTypedTool) Execute(ctx *rctx.ToolContext, p RunWithSecretsParams) (ToolResponse, error) {
	o := t.outer
	refuse := func(line string) (ToolResponse, error) {
		return NewTextErrorResponse(strings.TrimSuffix(line, ".") + "."), nil
	}
	exec := automationpolicy.From(ctx.Context)
	if exec.Unattended {
		return refuse(secretUseUnattended + "; nothing ran")
	}
	caller, failure := resolveRunCaller(ctx, o.repo)
	if failure != nil {
		return *failure, nil
	}
	if !o.available() {
		return refuse(secretUseUnavailable + "; nothing ran")
	}
	if ctx.Daemon == nil {
		return refuse("run_with_secrets needs this chat's machine, and this run has none; nothing ran")
	}
	r, err := p.validate()
	if err != nil {
		return refuse(err.Error() + "; nothing ran")
	}
	callID := currentToolCallID(ctx)
	approved := exec.Approvals[callID]
	if callID == "" || approved == "" {
		return refuse("run_with_secrets needs the person's approval card in an interactive chat; nothing ran")
	}
	// Plan again, with this run's key: the capability is checked again and
	// every digest recomputed, before anything is resolved.
	plan, err := o.plan(ctx.Context, caller.userID, r, true)
	if err != nil {
		return refuse(secretUseLine(err))
	}
	if secretUseHash(plan.card) != approved {
		return refuse("the command, a file it names (the script changed after approval?), the machine or a secret's version is not what the person approved; nothing ran: approve again")
	}
	approvalID := exec.ApprovalIDs[callID]
	if approvalID == "" {
		return refuse("the approval of this card could not be found; nothing ran: approve again")
	}
	res, err := o.resolver.Resolve(ctx.Context, secretexec.TicketInput{
		ApprovalID:         approvalID,
		ChatID:             ctx.ChatID,
		ThreadID:           ctx.Thread,
		OwnerUserID:        caller.userID,
		DaemonID:           plan.machine.DaemonID,
		Refs:               distinctRefs(plan.refs),
		ArgvSHA256:         plan.prep.ArgvSHA256,
		ScriptSHA256:       plan.prep.ScriptSHA256,
		RecipientPublicKey: plan.prep.RecipientPublicKey,
	})
	if err != nil {
		// Every error's text is agent-safe (secretexec.Resolver); a
		// refusal is one the person can act on, anything else an outage.
		var refusal *secretexec.RefusedError
		if errors.As(err, &refusal) && refusal.Line != "" {
			return refuse(flattenLine(refusal.Line) + "; nothing ran")
		}
		return refuse("secret resolution unavailable; nothing ran: approve again")
	}
	env, err := sealedEnvFor(plan, res)
	if err != nil {
		return refuse(err.Error() + "; nothing ran: approve again")
	}
	credentials := ""
	if plan.card.Credentials == "none" {
		credentials = "none"
	}
	result, err := ctx.Daemon.RunCommand(ctx.Context, &daemon.RunCommandRequest{
		Argv:        r.argv,
		WorkingDir:  r.workingDir,
		TimeoutMs:   secretUseTimeoutMs,
		Credentials: credentials,
		ChatID:      ctx.ChatID,
		ThreadID:    ctx.Thread,
		CPUWeight:   ctx.CPUWeight,
		CPUTier:     ctx.CPUTier,
		SecretEnv:   env,
	})
	if err != nil {
		// The machine's error text names no value: it never had one in
		// the clear outside the child, and masks what it returns.
		return refuse("the machine could not run the command (" + flattenLine(err.Error()) + "); whether it started is unknown")
	}
	return NewTextResponse(secretUseResultText(plan.card, result)), nil
}

// distinctRefs is refs without repeats (two variables may name one
// secret), in order: what the ticket binds.
func distinctRefs(refs []secretexec.SecretRef) []secretexec.SecretRef {
	seen := map[secretexec.SecretRef]bool{}
	out := make([]secretexec.SecretRef, 0, len(refs))
	for _, r := range refs {
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out
}

// sealedEnvFor matches the resolution to the card: every secret resolved,
// at the version the card showed, and nothing else. The values are sealed to
// the machine's key for this run, whose id is the machine's (prep.ExecID);
// res.ExecID is the control plane's audit id.
func sealedEnvFor(plan secretUsePlan, res secretexec.Resolution) (*secretexec.SealedSecretEnv, error) {
	byRef := map[secretexec.SecretRef]secretexec.ResolvedVar{}
	for _, v := range res.Values {
		byRef[v.Ref] = v
	}
	if len(byRef) != len(distinctRefs(plan.refs)) || len(res.Values) != len(byRef) {
		return nil, errors.New("the control plane resolved a different set of secrets than was approved")
	}
	env := &secretexec.SealedSecretEnv{ExecID: plan.prep.ExecID, ArgvSHA256: plan.prep.ArgvSHA256, ScriptSHA256: plan.prep.ScriptSHA256}
	for i, ref := range plan.refs {
		v, ok := byRef[ref]
		card := plan.card.Secrets[i]
		if !ok || v.Sealed == "" {
			return nil, fmt.Errorf("%s was not resolved", card.Label())
		}
		if v.Version != int64(card.Version) {
			return nil, fmt.Errorf("%s changed since the card (v%d approved, v%d now)", card.Label(), card.Version, v.Version)
		}
		env.Vars = append(env.Vars, secretexec.SealedVar{EnvVar: card.EnvVar, Ref: ref, Version: v.Version, Sealed: v.Sealed})
	}
	return env, nil
}

// secretUseResultText is the model's result: the exit code, one injected
// line per secret (name, environment, version; never the value, its length
// or a hash of it), and the machine's masked output.
func secretUseResultText(card core.SecretUse, res *daemon.CommandResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "exit code: %d\n", res.ExitCode)
	if res.TimedOut {
		fmt.Fprintf(&b, "timed out after %ds\n", secretUseTimeoutMs/1000)
	}
	for _, s := range card.Secrets {
		fmt.Fprintf(&b, "injected: %s (%s, v%d)\n", s.EnvVar, s.Where(), s.Version)
	}
	out := res.Combined
	if out == "" {
		out = res.Stdout + res.Stderr
	}
	if strings.TrimSpace(out) == "" {
		b.WriteString("\n(no output)")
	} else {
		b.WriteString("\n")
		b.WriteString(out)
	}
	return strings.TrimRight(b.String(), "\n")
}

// secretUseTitle is the card's title: a lead, Label: value rows, and its
// technical details, as frontends/web/src/lib/approvalCard.ts reads them.
func secretUseTitle(c core.SecretUse) string {
	machine := c.MachineName
	if machine == "" {
		machine = c.DaemonID
	}
	lines := []string{
		fmt.Sprintf("Run a command on %s with %s?", machine, plural(len(c.Secrets), "stored secret", "stored secrets")),
		"Command: " + ShellJoin(c.Argv),
	}
	for _, s := range c.Secrets {
		lines = append(lines, "Secret: "+secretUseRefLine(s))
	}
	lines = append(lines,
		"Machine: "+machine,
		"Credentials: "+credentialsLine(c.Credentials),
	)
	if len(c.Destinations) > 0 {
		lines = append(lines, "Destinations: "+strings.Join(c.Destinations, ", ")+" (declared, not enforced)")
	}
	lines = append(lines,
		"Reason: "+c.Reason,
		"Warning: "+secretUseWarning,
		"",
		cardDetailsHeading,
		"Operation: "+ToolRunWithSecrets,
		"Working directory: "+c.WorkingDir,
		"Daemon: "+c.DaemonID,
		"Argv sha256: "+c.ArgvSHA256,
	)
	for _, f := range c.Files {
		lines = append(lines, fmt.Sprintf("File: argv[%d] %s sha256 %s", f.ArgvIndex, f.Path, f.SHA256))
	}
	if c.Head != "" {
		lines = append(lines, "Checkout HEAD: "+c.Head+dirtyNote(c))
	}
	return strings.Join(lines, "\n")
}

func secretUseRefLine(s core.SecretUseRef) string {
	note := fmt.Sprintf("v%d", s.Version)
	if s.Protected {
		note += ", protected environment: needs your step-up"
	}
	if s.OrgName != "" {
		note += ", org " + s.OrgName
	}
	return fmt.Sprintf("%s = %s (%s)", s.EnvVar, s.Label(), note)
}

func credentialsLine(c string) string {
	if c == "inherit" {
		return "inherit (the command gets the machine's own credentials, unless your organization requires none)"
	}
	return "none (your other credentials are withheld from the command)"
}

func dirtyNote(c core.SecretUse) string {
	if c.Dirty {
		return " (uncommitted changes)"
	}
	return " (clean)"
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// SecretUseMarkdown is the card's body: every field of the card, so a client
// that does not know the typed payload shows all of it.
func SecretUseMarkdown(c core.SecretUse) string {
	var b strings.Builder
	machine := c.MachineName
	if machine == "" {
		machine = c.DaemonID
	}
	fmt.Fprintf(&b, "**Run this command on %s with stored secrets?**\n\n", mdText(machine))
	b.WriteString(fence(ShellJoin(c.Argv), "sh"))
	b.WriteString("\n**Secrets** (values are never shown to the agent):\n\n")
	for _, s := range c.Secrets {
		fmt.Fprintf(&b, "- `%s` = `%s` — version %d", s.EnvVar, s.Label(), s.Version)
		if s.Protected {
			b.WriteString(", **protected** environment (needs your step-up)")
		}
		if s.OrgName != "" {
			fmt.Fprintf(&b, ", org %s", mdText(s.OrgName))
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "\n- **Machine:** %s (`%s`)\n", mdText(machine), c.DaemonID)
	fmt.Fprintf(&b, "- **Working directory:** `%s`\n", c.WorkingDir)
	fmt.Fprintf(&b, "- **Credentials:** %s\n", credentialsLine(c.Credentials))
	if len(c.Destinations) > 0 {
		fmt.Fprintf(&b, "- **Destinations:** %s (declared, not enforced)\n", mdText(strings.Join(c.Destinations, ", ")))
	} else {
		b.WriteString("- **Destinations:** none declared\n")
	}
	fmt.Fprintf(&b, "- **Reason:** %s\n", mdText(c.Reason))
	fmt.Fprintf(&b, "- **Argv sha256:** `%s`\n", c.ArgvSHA256)
	if len(c.Files) == 0 {
		b.WriteString("- **Files:** none of the arguments names a file\n")
	}
	for _, f := range c.Files {
		fmt.Fprintf(&b, "- **File** argv[%d] `%s` sha256 `%s`\n", f.ArgvIndex, f.Path, f.SHA256)
	}
	if c.ScriptSHA256 != "" {
		fmt.Fprintf(&b, "- **Files digest:** `%s`\n", c.ScriptSHA256)
	}
	if c.Head != "" {
		fmt.Fprintf(&b, "- **Checkout HEAD:** `%s`%s\n", c.Head, dirtyNote(c))
	}
	if c.Diff != "" {
		b.WriteString("\n**Uncommitted diff**")
		if c.DiffTruncated {
			b.WriteString(" (truncated)")
		}
		b.WriteString(":\n\n")
		b.WriteString(fence(c.Diff, "diff"))
	}
	b.WriteString("\n> " + secretUseWarning + "\n")
	return b.String()
}

// fence wraps s in a code fence longer than any backtick run inside it.
func fence(s, lang string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	f := strings.Repeat("`", max(3, longest+1))
	return f + lang + "\n" + strings.TrimRight(s, "\n") + "\n" + f + "\n"
}

// mdText escapes the markdown that would change how text renders.
func mdText(s string) string {
	r := strings.NewReplacer(`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "[", `\[`, "]", `\]`, "<", "&lt;", ">", "&gt;", "|", `\|`)
	return r.Replace(s)
}

// ShellJoin renders argv as a POSIX shell would need it typed, for display
// only (nothing runs it through a shell).
func ShellJoin(argv []string) string {
	out := make([]string, len(argv))
	for i, a := range argv {
		out[i] = shellQuote(a)
	}
	return strings.Join(out, " ")
}

func shellSafe(r rune) bool {
	switch {
	case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		return true
	}
	return strings.ContainsRune("-_./=:,+@%", r)
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		if !shellSafe(r) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
