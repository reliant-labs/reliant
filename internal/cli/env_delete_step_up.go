package cli

// The code a control plane asks for before it deletes a PROTECTED env: it
// refuses the delete with reasonEnvDeletionStepUpRequired, emails an org owner
// or admin a one-time code (BeginEnvironmentDeletionStepUp), and admits one
// delete once that code is confirmed (CompleteEnvironmentDeletionStepUp).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/reliant-labs/forge/internal/cloud"
)

const (
	procBeginEnvDeletionStepUp    = "controlplane.v1.DeployService/BeginEnvironmentDeletionStepUp"
	procCompleteEnvDeletionStepUp = "controlplane.v1.DeployService/CompleteEnvironmentDeletionStepUp"

	// reasonEnvDeletionStepUpRequired is the control plane's stable reason.
	// Not reasonStepUpRequired: that one is a secret change's code.
	reasonEnvDeletionStepUpRequired = "environment_deletion_step_up_required"
)

// shownEnv is an env as the preview showed it before the person confirmed.
type shownEnv struct {
	id, name    string
	deployments []lifecycleDeployment
}

// deleteEnvWithStepUp runs del, and when the control plane asks for a code,
// gets one from the person and runs it again, once. The environment and the
// data choice are del's, so the second call is the first one again. A person can
// take minutes over the email, so an env that has gained or lost a deployment by
// then is not deleted.
func deleteEnvWithStepUp(ctx context.Context, c cloudCaller, env shownEnv, opts envDeleteOptions, in io.Reader, out io.Writer, del func() error) error {
	err := del()
	if !hostedErrorHasReason(err, reasonEnvDeletionStepUpRequired) {
		return err
	}
	code := strings.TrimSpace(opts.Code)
	if code == "" {
		if code, err = askEnvDeletionCode(ctx, c, env.id, env.name, opts, in, out); err != nil {
			return err
		}
	}
	now, err := listLifecycleDeployments(ctx, c, env.id)
	if err != nil {
		return fmt.Errorf("could not check that env %q still has the deployments shown; nothing was deleted: %w", env.name, err)
	}
	if !sameDeployments(env.deployments, now) {
		return fmt.Errorf("env %q changed since this run showed what it deletes; nothing was deleted, and the code was not used\n"+
			"fix: re-run `%s` and read what it shows", env.name, envDeleteRetry(opts, env.name))
	}
	if err := c.Call(ctx, procCompleteEnvDeletionStepUp, map[string]any{"environmentId": env.id, "code": code}, &struct{}{}); err != nil {
		return envDeletionCodeRefused(err, code, envDeleteRetry(opts, env.name))
	}
	fmt.Fprintln(out, "Code confirmed.")
	return del()
}

// envDeletionCodeRefused is a code the control plane did not confirm. It
// answers a wrong, expired, used and exhausted code with one PermissionDenied;
// anything else is an outage, which says nothing about the code. Neither
// echoes the code into diagnostics.
func envDeletionCodeRefused(err error, code, retry string) error {
	said := strings.ReplaceAll(appCallMessage(err), code, "[redacted]")
	if !hostedErrorHasCode(err, cloud.CodePermissionDenied) {
		return fmt.Errorf("the code could not be confirmed: %s\nNothing was deleted\nfix: re-run `%s`", said, retry)
	}
	return exitCodeError{code: exitNeedsHuman, msg: fmt.Sprintf(
		"the control plane did not accept the code (wrong, expired or already used): %s\nNothing was deleted\n"+
			"fix: re-run `%s`: it emails a new code", said, retry)}
}

// sameDeployments reports whether both lists name the same deployments.
func sameDeployments(a, b []lifecycleDeployment) bool {
	ids := func(ds []lifecycleDeployment) []string {
		out := make([]string, 0, len(ds))
		for _, d := range ds {
			out = append(out, d.ID)
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(ids(a), ids(b))
}

// readStepUpCode reads one line as an emailed code, without its spaces: the
// email shows it in two groups, and a person pastes it as they see it. It
// reads no further than the line.
func readStepUpCode(in io.Reader) (string, error) {
	var line []byte
	b := make([]byte, 1)
	for len(line) < 256 {
		n, err := in.Read(b)
		if n == 1 {
			if b[0] == '\n' {
				break
			}
			line = append(line, b[0])
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return strings.Join(strings.Fields(string(line)), ""), nil
}

// askEnvDeletionCode has the control plane email a code and asks for it, or,
// with no terminal, says where it went (envDeletionCodePending).
func askEnvDeletionCode(ctx context.Context, c cloudCaller, envID, env string, opts envDeleteOptions, in io.Reader, out io.Writer) (string, error) {
	var ch appStepUpChallengeWire
	err := c.Call(ctx, procBeginEnvDeletionStepUp, map[string]any{"environmentId": envID}, &ch)
	sent := "a one-time code was emailed to you less than a minute ago; use that one"
	switch {
	case err == nil:
		sent = fmt.Sprintf("a one-time code was emailed to %s, valid until %s", ch.SentTo, wireTime(ch.ExpiresAt))
	case !hostedErrorHasCode(err, cloud.CodeResourceExhausted):
		return "", fmt.Errorf("env %q is protected, and the control plane could not email the code that confirms deleting it: %w\nNothing was deleted", env, err)
	}
	if !opts.Interactive {
		return "", &envDeletionCodePending{env: env, sent: sent, retry: envDeleteRetry(opts, env)}
	}
	fmt.Fprintf(out, "\nEnv %q is protected: %s.\nEnter the code to delete it: ", env, sent)
	code, err := readStepUpCode(in)
	if err != nil {
		return "", fmt.Errorf("read the code: %w; nothing was deleted", err)
	}
	if code == "" {
		return "", errors.New("no code was entered; nothing was deleted\nfix: re-run `" + envDeleteRetry(opts, env) + "` and enter the code")
	}
	return code, nil
}

// envDeleteRetry is the command that asks for the same delete again.
func envDeleteRetry(opts envDeleteOptions, env string) string {
	cmd := Name() + " env delete " + env
	if opts.Retry != "" {
		cmd = Name() + " " + opts.Retry
	}
	if opts.KeepData {
		cmd += " --keep-data"
	}
	return cmd
}

// envDeletionCodePending is a delete that waits for the person who reads the
// email. Exit 9: re-running it changes nothing without the code.
type envDeletionCodePending struct{ env, sent, retry string }

func (e *envDeletionCodePending) ExitCode() int { return exitNeedsHuman }

func (e *envDeletionCodePending) Error() string {
	return fmt.Sprintf("env %q is protected: %s, and this run cannot ask for it (no interactive terminal, or CI is set); nothing was deleted\n"+
		"fix: an org owner or admin re-runs `%s` in their own terminal and enters the code, or passes it on stdin: `%s --yes --code-stdin`",
		e.env, e.sent, e.retry, e.retry)
}
