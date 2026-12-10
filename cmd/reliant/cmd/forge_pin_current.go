// Copyright (c) 2026 Reliant Labs
package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/reliant/internal/grpc"
	"github.com/reliant-labs/reliant/internal/workflow/closuredigest"
	"github.com/reliant-labs/reliant/pkg/config"
)

// `reliant forge env secret allow --pin-current` binds the allow to the
// workflow's definition as it is now. forge has no Reliant session of its own
// to ask, so this wrapper does: it removes the flag, asks the Reliant server
// for the closure digest of the workflow the other flags name (a workflow the
// caller can read), and hands forge `--digest <digest>` in its place. The
// pinned forge and the embedded one both see only their own flags.

const pinCurrentFlag = "pin-current"

// forgeValueFlags are the flags of `secret allow` (and forge's globals) that
// take a value in the next argument, so a value spelled "allow" is not read as
// the verb.
var forgeValueFlags = map[string]bool{
	"--env": true, "--workflow": true, "--project": true, "--source": true, "--workflow-id": true,
	"--path": true, "--host": true, "--digest": true, "--server": true, "-C": true, "--dir": true,
}

// pinCurrentRequest names the workflow whose digest is wanted, as `secret
// allow`'s own flags do.
type pinCurrentRequest struct {
	Source, WorkflowID, Path, ProjectID string
}

// digestFetcher asks for the current closure digest of a workflow.
type digestFetcher func(ctx context.Context, req pinCurrentRequest) (string, error)

// rewritePinCurrent returns args with --pin-current replaced by the --digest it
// stands for. Arguments that are not `secret allow` with --pin-current come
// back unchanged. fargs are forge's own arguments (everything after `forge`).
func rewritePinCurrent(fargs []string, fetch digestFetcher, stderr io.Writer) ([]string, error) {
	var (
		words    []string
		req      pinCurrentRequest
		pinAt    = -1
		pinOff   bool
		hasPin   bool
		hasDigst bool
	)
	for i := 0; i < len(fargs); i++ {
		a := fargs[i]
		if a == "--" {
			break
		}
		if !strings.HasPrefix(a, "-") {
			words = append(words, a)
			continue
		}
		name, value, joined := strings.Cut(a, "=")
		if name == "--"+pinCurrentFlag {
			hasPin = true
			pinAt = i
			on := true
			if joined {
				b, err := strconv.ParseBool(value)
				if err != nil {
					return nil, fmt.Errorf("--%s: %q is not true or false", pinCurrentFlag, value)
				}
				on = b
			}
			pinOff = !on
			continue
		}
		if !forgeValueFlags[name] {
			continue
		}
		if !joined {
			next, ok := argAfter(fargs, i)
			if !ok {
				break
			}
			value = next
			i++
		}
		switch name {
		case "--source":
			req.Source = value
		case "--workflow-id":
			req.WorkflowID = value
		case "--path":
			req.Path = value
		case "--project":
			req.ProjectID = value
		case "--digest":
			hasDigst = true
		}
	}
	if !hasPin || !isSecretAllow(words) {
		return fargs, nil
	}
	out := make([]string, 0, len(fargs)+1)
	out = append(out, fargs[:pinAt]...)
	rest := fargs[pinAt+1:]
	if pinOff {
		return append(out, rest...), nil
	}
	if hasDigst {
		return nil, fmt.Errorf("--%s and --digest are exclusive: --digest names a version, --%s reads the current one", pinCurrentFlag, pinCurrentFlag)
	}
	switch req.Source {
	case "account":
		if req.WorkflowID == "" {
			return nil, fmt.Errorf("--%s needs --workflow-id <draft id> with --source account", pinCurrentFlag)
		}
	case "project":
		if req.Path == "" {
			return nil, fmt.Errorf("--%s needs --path <repo path> with --source project", pinCurrentFlag)
		}
	default:
		return nil, fmt.Errorf("--%s needs --source account (with --workflow-id) or --source project (with --path)", pinCurrentFlag)
	}
	if req.ProjectID == "" {
		return nil, fmt.Errorf("--%s needs --project <id>: the workflow's children resolve in that project", pinCurrentFlag)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	digest, err := fetch(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("--%s: %w", pinCurrentFlag, err)
	}
	fmt.Fprintf(stderr, "Pinning the allow to the workflow as it is now (%s); an edit to it, or to a workflow it runs, will need a new allow.\n", digest)
	out = append(out, "--digest", digest)
	return append(out, rest...), nil
}

// argAfter is the argument after args[i], when there is one.
func argAfter(args []string, i int) (string, bool) {
	if i < 0 || i+1 >= len(args) {
		return "", false
	}
	return args[i+1], true
}

// isSecretAllow reports whether the command words are `secret allow` or `env
// secret allow`, forge's two spellings.
func isSecretAllow(words []string) bool {
	switch {
	case len(words) >= 2 && words[0] == "secret" && words[1] == "allow":
		return true
	case len(words) >= 3 && words[0] == "env" && words[1] == "secret" && words[2] == "allow":
		return true
	}
	return false
}

// pinCurrentArgs rewrites a `reliant forge …` command line (args is reliant's,
// without the program name) so forge never sees --pin-current. Anything else
// is returned unchanged.
func pinCurrentArgs(root *cobra.Command, args []string, stderr io.Writer) ([]string, error) {
	fargs, ok := forgeArgs(root, args)
	if !ok {
		return args, nil
	}
	rewritten, err := rewritePinCurrent(fargs, fetchClosureDigest, stderr)
	if err != nil {
		return nil, err
	}
	return append(append([]string(nil), args[:len(args)-len(fargs)]...), rewritten...), nil
}

// fetchClosureDigest asks the signed-in server (RELIANT_SERVER_URL, else this
// build's) for the digest.
func fetchClosureDigest(ctx context.Context, req pinCurrentRequest) (string, error) {
	// forge's commands sit outside the subtrees CLIConfig is bound to, so the
	// connection is resolved the way any command of this binary would be, from
	// a command carrying that config's flags.
	c := &cobra.Command{Use: "pin-current"}
	config.RegisterCLIConfigFlags(c)
	if err := c.ParseFlags(nil); err != nil {
		return "", err
	}
	conn, err := resolveConnection(c)
	if err != nil {
		return "", err
	}
	return conn.closureDigest(ctx, req)
}

// closureDigest is the server's answer for req, or why there is none.
func (c *connection) closureDigest(ctx context.Context, req pinCurrentRequest) (string, error) {
	body, err := json.Marshal(struct {
		Source     string `json:"source"`
		WorkflowID string `json:"workflow_id,omitempty"`
		ProjectID  string `json:"project_id,omitempty"`
		Path       string `json:"path,omitempty"`
	}{req.Source, req.WorkflowID, req.ProjectID, req.Path})
	if err != nil {
		return "", err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.ServerURL, "/")+grpc.WorkflowClosureDigestPath, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient().Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("asking %s for the workflow's digest: %w", c.describeServer(), err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		return "", err
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return "", fmt.Errorf("not signed in to %s: run 'reliant auth login'", c.describeServer())
	case http.StatusNotFound:
		return "", errors.New("no such workflow or project, or you cannot read it")
	case http.StatusBadRequest:
		// The server says what is wrong with the ask (a missing flag's field,
		// a path it will not take): that, not a guess about its version.
		return "", fmt.Errorf("the server refused the request: %s", serverMessage(raw))
	case http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return "", errors.New("this server does not support pinning to the current version: update the server, or pass --digest")
	default:
		return "", fmt.Errorf("the server could not compute the digest (%s): try again", resp.Status)
	}
	var out struct {
		Digest string `json:"definition_digest"`
		Reason string `json:"digest_unavailable_reason"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", errors.New("the server's answer was not understood")
	}
	if out.Digest == "" {
		return "", fmt.Errorf("this workflow has no digest to pin: %s", digestReasonText(out.Reason))
	}
	if !closureDigestForm.MatchString(out.Digest) {
		return "", errors.New("the server's digest is not one this CLI knows")
	}
	return out.Digest, nil
}

// closureDigestForm is the whole of a digest: forge and the control plane refuse
// anything else, so a prefix alone is not enough to hand on.
var closureDigestForm = regexp.MustCompile(`^` + regexp.QuoteMeta(closuredigest.Prefix) + `[0-9a-f]{64}$`)

// serverMessage is the one printable line of an error body, bounded, or a
// generic one when there is none worth showing.
func serverMessage(raw []byte) string {
	text := strings.TrimSpace(string(raw))
	if len(text) > 200 {
		cut := 200
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut]
	}
	for _, r := range text {
		if r < 0x20 || r == 0x7f {
			return "no reason was given"
		}
	}
	if text == "" {
		return "no reason was given"
	}
	return text
}

// digestReasonText says what a closuredigest reason means to the person who
// asked to pin.
func digestReasonText(reason string) string {
	switch reason {
	case closuredigest.ReasonDynamicRef:
		return "it runs a sub-workflow chosen at run time, which no digest can cover"
	case closuredigest.ReasonUnresolvable:
		return "a workflow it runs, or the workflow itself, cannot be found in this project"
	case closuredigest.ReasonUnfrozen, closuredigest.ReasonPresetsUnreadable:
		return "its project's catalog could not be frozen; sync the project and try again"
	case closuredigest.ReasonBuiltinRefsUserWorkflow:
		return "a builtin workflow it runs runs one of yours"
	case closuredigest.ReasonTooLarge:
		return "it runs too many workflows"
	case "shadowed":
		return "a workflow of the same name from another source takes its place when it runs"
	case "":
		return "no reason was given"
	}
	return reason
}
