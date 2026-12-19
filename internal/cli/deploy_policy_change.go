package cli

// `--policy-change-reason "<why>"`: the person's reason for a declaration that
// LOOSENS an env's delivery policy, and how forge renders the control plane's
// refusal of one without it.
//
// A control plane that enforces the delivery-policy ratchet admits a
// loosening only from a PERSON who is an org owner or admin and gives a
// reason, recorded with the diff as the env's weaken_delivery_policy event
// (deploytarget/hosted_policy_change.go). forge's half: every command that
// declares an env's shape takes the flag and sends it on the declaration;
// a pipeline or agent is refused the flag before anything is built, as it
// would be by the control plane; and the refusal names each loosening and
// who must act, exiting 9 (exitNeedsHuman): nothing happens until a person
// acts, and re-running unchanged changes nothing.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

// policyChangeReasonFlag is the flag's name on every declaring command.
const policyChangeReasonFlag = "policy-change-reason"

// policyChangeGetenv is the environment the automation signs are read from:
// os.Getenv, and a test's seam (a test suite runs under CI).
var policyChangeGetenv = os.Getenv

// registerPolicyChangeReasonFlag adds --policy-change-reason to a command
// that declares an env's shape to its control plane.
func registerPolicyChangeReasonFlag(flags *pflag.FlagSet, into *string) {
	flags.StringVar(into, policyChangeReasonFlag, "",
		"Why this declaration LOOSENS the env's delivery_policy (a control's mode lowered, an env dropped from health_gate.after, "+
			"a required gate removed, approvals lowered, …). A control plane that enforces the ratchet refuses a loosening "+
			"without it, and from anyone but an org owner or admin signed in as themselves; the reason and the diff are "+
			"recorded on the env. A person's act: refused under CI, --actor or a machine token. Strengthening needs nothing")
}

// policyChangeContext is withPolicyChangeReason for cmd: its context, whether
// the flag was given, and the environment the automation signs are read from.
func policyChangeContext(cmd *cobra.Command, command, reason, actor string) (context.Context, error) {
	return withPolicyChangeReason(cmd.Context(), command, reason, cmd.Flags().Changed(policyChangeReasonFlag), actor, policyChangeGetenv)
}

// withPolicyChangeReason validates --policy-change-reason and returns ctx
// carrying it for every declaration under it. Refused before anything is
// built or recorded: given but blank, over the wire limit, not UTF-8 (exit
// 1), or given by automation (exit 9, policyChangeReasonAutomationRefusal).
func withPolicyChangeReason(ctx context.Context, command, reason string, given bool, actor string, getenv func(string) string) (context.Context, error) {
	if !given {
		return ctx, nil
	}
	flag := "--" + policyChangeReasonFlag
	reason = strings.TrimSpace(reason)
	switch {
	case reason == "":
		return ctx, exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s: %s needs the reason: it is recorded with the change and who made it", command, flag)}
	case !utf8.ValidString(reason):
		return ctx, exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s: %s is not valid UTF-8", command, flag)}
	case utf8.RuneCountInString(reason) > deploytarget.MaxPolicyChangeReasonRunes:
		return ctx, exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s: %s is %d characters, over the %d the control plane records; shorten it",
			command, flag, utf8.RuneCountInString(reason), deploytarget.MaxPolicyChangeReasonRunes)}
	}
	if err := policyChangeReasonAutomationRefusal(command, actor, getenv); err != nil {
		return ctx, err
	}
	return deploytarget.WithPolicyChangeReason(ctx, reason), nil
}

// policyChangeReasonAutomationRefusal refuses --policy-change-reason when this
// invocation is automation, by the signs forge reads elsewhere: --actor
// naming an automation, a CI job (CI, or a GitHub, GitLab or Buildkite run
// identity), or a machine token in the environment. The control plane
// refuses such a caller whatever it sends (person_login_required); refusing
// here says so before a build is paid for. Exit 9: a person must act.
func policyChangeReasonAutomationRefusal(command, actor string, getenv func(string) string) error {
	if getenv == nil {
		getenv = policyChangeGetenv
	}
	var why string
	switch {
	case strings.TrimSpace(actor) != "":
		why = fmt.Sprintf("--actor %q names an automation", actor)
	case getenv("CI") != "" || getenv("GITHUB_ACTIONS") != "" || runFromEnvironment(getenv) != (release.Run{}):
		why = "this runs in a CI job"
	case getenv(cloud.DefaultTokenEnv) != "":
		why = "a machine token is set (" + cloud.DefaultTokenEnv + ")"
	default:
		return nil
	}
	return exitCodeError{code: exitNeedsHuman, msg: fmt.Sprintf(
		"%s: --%s is a person's act, recorded with their reason, and %s: a pipeline or agent never loosens an env's delivery policy. "+
			"An org owner or admin runs it from their own shell, signed in as themselves; or the env's KCL keeps the control",
		command, policyChangeReasonFlag, why)}
}

// policyChangeRefusal is a declaration the control plane refused because it
// loosens the env's delivery policy without what that needs (a person, an
// admin, a reason, an owner standing in for a quorum). Nothing was recorded.
type policyChangeRefusal struct {
	// Env is the env whose policy it loosens, as the refusal names it.
	Env string
	// Reason is the control plane's refusal reason.
	Reason string
	// Changes are each loosening as the control plane names it
	// ("health_gate.after: removed staging", "approvals.required: 2 → 1").
	Changes []string
	// Message is the control plane's own message, verbatim.
	Message string
	cause   error
}

func (e *policyChangeRefusal) Unwrap() error { return e.cause }

// ExitCode is exitNeedsHuman: re-running the same command changes nothing
// until a person (an owner or admin, with a reason) does.
func (e *policyChangeRefusal) ExitCode() int { return exitNeedsHuman }

func (e *policyChangeRefusal) Error() string {
	var b strings.Builder
	env := "the env"
	if e.Env != "" {
		env = "env " + e.Env
	}
	fmt.Fprintf(&b, "the control plane refused %s's declaration: it loosens the env's delivery policy (%s)", env, e.Reason)
	for _, c := range e.Changes {
		fmt.Fprintf(&b, "\n  - %s", c)
	}
	b.WriteString("\n" + e.remedy())
	if e.Message != "" {
		b.WriteString("\ncontrol plane: " + e.Message)
	}
	return b.String()
}

// remedy is who must act, and how, by the refusal's reason; its last line is
// the RESULT line's next step (fixOf).
func (e *policyChangeRefusal) remedy() string {
	rerun := fmt.Sprintf("re-run this command with --%s \"<why>\"", policyChangeReasonFlag)
	keep := "or keep the control in the env's KCL, which needs nothing"
	switch e.Reason {
	case deploytarget.ReasonDeliveryPolicyChangeReasonRequired:
		return "A loosening is recorded with a reason. An org owner or admin, signed in as themselves:\n" +
			"fix: " + rerun + " (" + keep + ")"
	case deploytarget.ReasonDeliveryPolicyChangeQuorumRequired:
		return "The env's policy enforces approvals by more than one person, and their sign-off on loosening it is not collected yet: until it is, only an org owner may make this change, and the override is recorded.\n" +
			"fix: an org owner " + rerun + " (" + keep + ")"
	case deploytarget.ReasonPersonLoginRequired:
		return "Only a person loosens a delivery policy, never an automation token: a pipeline is what the policy binds.\n" +
			"fix: an org owner or admin, signed in as themselves rather than through an automation token, " + rerun + " from their own shell (" + keep + ")"
	default:
		return "Only an org owner or admin may loosen an env's delivery policy.\n" +
			"fix: an org owner or admin " + rerun + " (" + keep + ")"
	}
}

// asPolicyChangeRefusal is err as a policyChangeRefusal when it is the control
// plane refusing a declaration that loosens an env's delivery policy, and err
// unchanged otherwise. Applied where a declaration's error leaves forge's
// ensure paths, so the exit code and the text are the refusal's.
func asPolicyChangeRefusal(err error) error {
	if err == nil {
		return nil
	}
	var already *policyChangeRefusal
	if errors.As(err, &already) {
		return err
	}
	if r := policyChangeRefusalOf(err); r != nil {
		return r
	}
	return err
}

// policyChangeRefusalOf classifies err by its control-plane reason on the
// EnsureEnvironment RPC (never by message text): the two ratchet reasons, and
// the person-admin reasons, which EnsureEnvironment gives only for a
// loosening. The env and the changes are read from the message for display.
func policyChangeRefusalOf(err error) *policyChangeRefusal {
	var already *policyChangeRefusal
	if errors.As(err, &already) {
		return already
	}
	var ce *cloud.Error
	if !errors.As(err, &ce) || ce.Procedure != deploytarget.ProcEnsureEnvironment {
		return nil
	}
	switch ce.Reason {
	case deploytarget.ReasonDeliveryPolicyChangeReasonRequired, deploytarget.ReasonDeliveryPolicyChangeQuorumRequired,
		deploytarget.ReasonPersonLoginRequired, deploytarget.ReasonAdminRequired:
	default:
		return nil
	}
	env, changes := parsePolicyChangeMessage(ce.Message)
	return &policyChangeRefusal{Env: env, Reason: ce.Reason, Changes: changes, Message: ce.Message, cause: err}
}

// policyChangeLead is how the control plane's refusal names the act:
// `loosening the delivery policy of environment "prod" (<change>; <change>)`.
const policyChangeLead = "loosening the delivery policy of environment "

// parsePolicyChangeMessage reads the env and the loosenings out of a refusal's
// message. For display and the --json policy_change only: a message in another
// form yields what it can (nothing), and the refusal still renders, with the
// message verbatim.
func parsePolicyChangeMessage(msg string) (env string, changes []string) {
	_, rest, ok := strings.Cut(msg, policyChangeLead)
	if !ok {
		return "", nil
	}
	quoted, err := strconv.QuotedPrefix(rest)
	if err != nil {
		return "", nil
	}
	env, _ = strconv.Unquote(quoted)
	rest, ok = strings.CutPrefix(rest[len(quoted):], " (")
	if !ok {
		return env, nil
	}
	list, _, ok := strings.Cut(rest, ") needs ")
	if !ok {
		return env, nil
	}
	for part := range strings.SplitSeq(list, "; ") {
		if part = strings.TrimSpace(part); part != "" {
			changes = append(changes, part)
		}
	}
	return env, changes
}

// policyChangeJSON is a --json document's policy_change: the loosening the
// control plane refused. Its error_reason says who must act.
type policyChangeJSON struct {
	Env     string   `json:"env,omitempty"`
	Changes []string `json:"changes"`
}

// policyChangeFactsOf is err's policy_change, or nil.
func policyChangeFactsOf(err error) *policyChangeJSON {
	r := policyChangeRefusalOf(err)
	if r == nil {
		return nil
	}
	changes := r.Changes
	if changes == nil {
		changes = []string{}
	}
	return &policyChangeJSON{Env: r.Env, Changes: changes}
}
