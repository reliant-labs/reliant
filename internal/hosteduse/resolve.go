package hosteduse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/connections/hostlist"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/stepsecrets"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
)

const (
	resolvePath         = "/internal/secrets/resolve"
	maxResolveRefs      = 32
	maxResolveResponse  = 4 << 20
	maxResolveTries     = 3
	resolveRetryBackoff = 300 * time.Millisecond
)

// resolveActivityTypes are the activities that may resolve declared secrets:
// only the action step, which puts a value into a request's credential slot. The
// ticket is still bound to the run, the node and the refs, so this only names
// who may ask.
var resolveActivityTypes = map[string]bool{"Action": true}

var (
	refEnvironment = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,256}$`)
	refName        = regexp.MustCompile(`^[A-Za-z0-9_]{1,128}$`)
)

// ResolveSecrets asks the controller for the values of the declared secrets a
// step needs. The values exist only in the returned map, for the life of the
// activity attempt; nothing here logs, persists or returns them anywhere else.
//
// The controller redeems a one-use ticket to learn the trusted run identity
// (owner, project, workflow name, run, node) and checks every ref against the
// secret's access list before reading any value. The ticket is bound to the
// digest of the refs, so it cannot be spent on a different set.
//
// Resolving only reads, so unlike the HTTP send path it may be repeated: each
// try gets a FRESH ticket (a failure after redeem burns the old one), keyed by
// the attempt and the try so the tickets table's one-per-activity tombstone
// does not stop it. A refusal is never retried.
//
// host is the one host the step will send the values to, as the step names it.
// It is sent, in hostlist's canonical form, only when that form exists (an IP
// literal or localhost has none and is left out, never a failure), and the
// ticket's digest then covers it. Each value comes back with the hosts its
// access entry lets it reach, when the entry pins any; the caller holds the
// request to them, and says so with enforcesHosts.
func (c *Client) ResolveSecrets(ctx context.Context, runID, nodeID string, refs []stepsecrets.Ref, host string, enforcesHosts bool) (map[stepsecrets.Ref]stepsecrets.Secret, error) {
	if err := ctx.Err(); err != nil {
		return nil, errors.New("secret resolution was cancelled")
	}
	if !activity.IsActivity(ctx) {
		return nil, errors.New("secret resolution requires a step activity")
	}
	info := activity.GetInfo(ctx)
	if !resolveActivityTypes[info.ActivityType.Name] || info.WorkflowExecution.ID != runID || runID == "" ||
		info.WorkflowExecution.RunID == "" || info.ActivityID == "" || nodeID == "" || len(nodeID) > 512 || len(runID) > 512 {
		return nil, errors.New("secret resolution provenance denied")
	}
	canonical := stepsecrets.CanonicalRefs(refs)
	if len(canonical) == 0 || len(canonical) > maxResolveRefs {
		return nil, fmt.Errorf("a step may use between 1 and %d distinct secrets", maxResolveRefs)
	}
	for _, r := range canonical {
		if !refEnvironment.MatchString(r.Environment) || !refName.MatchString(r.Name) {
			return nil, errors.New("secret reference is malformed")
		}
	}
	host = canonicalTargetHost(host)
	digest := stepsecrets.RefsDigestForHost(canonical, host)

	var lastErr error
	for try := 0; try < maxResolveTries; try++ {
		if try > 0 {
			select {
			case <-ctx.Done():
				return nil, errors.New("secret resolution was cancelled")
			case <-time.After(time.Duration(try) * resolveRetryBackoff):
			}
		}
		values, retryable, err := c.resolveOnce(ctx, info, runID, nodeID, canonical, host, enforcesHosts, digest, try)
		if err == nil {
			return values, nil
		}
		lastErr = err
		if !retryable {
			break
		}
	}
	return nil, lastErr
}

func (c *Client) resolveOnce(ctx context.Context, info activity.Info, runID, nodeID string, refs []stepsecrets.Ref, host string, enforcesHosts bool, digest string, try int) (map[stepsecrets.Ref]stepsecrets.Secret, bool, error) {
	// Before a ticket exists, so a refused definition never reaches the controller.
	if err := c.checkDefinition(ctx, runID); err != nil {
		var denied *stepsecrets.DeniedError
		return nil, !errors.As(err, &denied), err
	}
	// Sign before claiming, so a local configuration failure cannot burn a ticket.
	token, err := c.sign()
	if err != nil || token == "" {
		return nil, false, errors.New("secret resolution authentication is unavailable")
	}
	expires := time.Now().UTC().Add(ticketTTL)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(expires) {
		expires = deadline
	}
	if !expires.After(time.Now()) {
		return nil, false, errors.New("secret resolution activity has expired")
	}
	id := uuid.NewString()
	// The activity key carries the attempt and try: a retry is a new ticket, and
	// none of them collides with the HTTP send path's own tombstone.
	key := info.ActivityID + "#resolve-" + strconv.Itoa(int(info.Attempt)) + "-" + strconv.Itoa(try)
	ok, err := c.store.CreateHostedHTTPActionTicket(ctx, core.HostedHTTPActionTicket{
		ID: id, WorkflowID: runID, TemporalRunID: info.WorkflowExecution.RunID, ActivityID: key,
		NodeID: nodeID, GrantID: "", RequestSHA256: digest, ExpiresAt: expires,
	})
	if err != nil {
		return nil, true, errors.New("secret resolution ticket persistence failed")
	}
	if !ok {
		return nil, false, errors.New("secret resolution denied: the run is not active")
	}

	// host and enforces_hosts are sent only to a controller that has them: its
	// request decoder refuses an unknown field, which is why the controller
	// is deployed before this. enforces_hosts says the caller holds each value
	// to the hosts it comes back with.
	payload, err := json.Marshal(struct {
		TicketID      string            `json:"ticket_id"`
		Refs          []stepsecrets.Ref `json:"refs"`
		Host          string            `json:"host,omitempty"`
		EnforcesHosts bool              `json:"enforces_hosts,omitempty"`
	}{id, refs, host, enforcesHosts})
	if err != nil {
		return nil, false, errors.New("secret reference is malformed")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.resolveURL, bytes.NewReader(payload))
	if err != nil {
		return nil, false, errors.New("secret resolution request could not be created")
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	request.GetBody = nil
	response, err := c.http.Do(request)
	if err != nil {
		return nil, true, errors.New("secret resolution is unavailable")
	}
	defer response.Body.Close()

	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusForbidden:
		// One printable line naming the fix, written for the workflow's author.
		if reason, ok := readRefusal(response.Body); ok {
			return nil, false, &stepsecrets.DeniedError{Reason: reason}
		}
		return nil, false, errors.New("secret resolution was refused")
	case http.StatusServiceUnavailable, http.StatusBadGateway, http.StatusGatewayTimeout:
		return nil, true, errors.New("secret resolution is unavailable")
	default:
		return nil, false, errors.New("secret resolution failed")
	}

	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResolveResponse+1))
	if err != nil || len(raw) > maxResolveResponse {
		return nil, true, errors.New("secret resolution response is invalid")
	}
	var out struct {
		Values []struct {
			Environment  string    `json:"environment"`
			Name         string    `json:"name"`
			Value        string    `json:"value"`
			Version      int64     `json:"version"`
			AllowedHosts *[]string `json:"allowed_hosts"`
		} `json:"values"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil || dec.Decode(new(any)) != io.EOF {
		return nil, false, errors.New("secret resolution response is invalid")
	}
	values := make(map[stepsecrets.Ref]stepsecrets.Secret, len(out.Values))
	for _, v := range out.Values {
		var hosts []string
		if v.AllowedHosts != nil {
			// Present means pinned. An empty list would read as "no pin" below
			// and let the value go anywhere, and a list that changes when it
			// is normalized is one the worker could not hold a request to the
			// way the controller meant: both are refused, not guessed at.
			if hosts = *v.AllowedHosts; !canonicalHostList(hosts) {
				return nil, false, errors.New("secret resolution response is invalid")
			}
		}
		ref := stepsecrets.Ref{Environment: v.Environment, Name: v.Name}
		if _, dup := values[ref]; dup {
			// One answer per ref: a later entry must never replace an earlier
			// one, least of all a pinned value with an unpinned one.
			return nil, false, errors.New("secret resolution response is invalid")
		}
		values[ref] = stepsecrets.Secret{Value: v.Value, AllowedHosts: hosts}
	}
	for _, want := range refs {
		if _, ok := values[want]; !ok {
			return nil, false, errors.New("secret resolution response is incomplete")
		}
	}
	return values, false, nil
}

// checkDefinition refuses to resolve secrets for a run that is running a project
// file that stands in for an account workflow of the same name, in its root or
// in any workflow it loaded after it (a ref child, a loop body, a router
// target). A secret's access list names a project and a workflow name, not a
// definition, so such a file would otherwise be handed the secret allowed to
// the account workflow: every definition the run loads executes under the
// root's run id, and so under the root's name.
//
// It fails closed when the question cannot be answered: a run that recorded no
// source, and one whose source was recorded before shadowing was (a legacy
// record may predate a child load that nothing marked).
func (c *Client) checkDefinition(ctx context.Context, runID string) error {
	p, err := c.store.GetRunDefinitionProvenance(ctx, runID)
	if err != nil {
		return errors.New("secret resolution is unavailable")
	}
	switch {
	case p != nil && p.ShadowedChildren:
		return &stepsecrets.DeniedError{Reason: "secret resolution refused: this run loaded a project workflow that has the same name as one of your account workflows. A secret is allowed to a workflow by name, so it could reach a different definition than the one it was allowed to. Rename one of the two, or run the one you allowed"}
	case p == nil || !p.Recorded:
		return &stepsecrets.DeniedError{Reason: "secret resolution refused: this run did not record which workflow definition it started from, so its secrets cannot be matched to the workflow they were allowed to; start the run again"}
	case !p.ShadowKnown:
		return &stepsecrets.DeniedError{Reason: fmt.Sprintf("secret resolution refused: this run started before Reliant checked whether the workflows it uses share a name with one of your account workflows (workflow %q), so its secrets cannot be matched to the workflow they were allowed to; start the run again", p.Ref)}
	case p.Source == string(workflowref.SourceProject) && p.Shadowed != "":
		return &stepsecrets.DeniedError{Reason: fmt.Sprintf(
			"secret resolution refused: this run uses the project's workflow %q, and %s has the same name. A secret is allowed to a workflow by name, so it could reach a different definition than the one it was allowed to. Rename one of the two, or run the one you allowed", p.Ref, p.Shadowed)}
	}
	return nil
}

// canonicalTargetHost is host in hostlist's canonical form, or "" when it has
// none: an IP literal, localhost and the other names a host list refuses are
// not hosts a secret can be pinned to, and the ticket then covers the refs
// alone.
func canonicalTargetHost(host string) string {
	host = strings.TrimSpace(host)
	if host == "" {
		return ""
	}
	list, err := hostlist.Normalize([]string{host})
	if err != nil || len(list) != 1 {
		return ""
	}
	return list[0]
}

// canonicalHostList reports whether hosts is a non-empty list that is exactly
// what hostlist.Normalize makes of it: sorted, de-duplicated, lower-case ASCII.
func canonicalHostList(hosts []string) bool {
	if len(hosts) == 0 {
		return false
	}
	norm, err := hostlist.Normalize(hosts)
	return err == nil && slices.Equal(norm, hosts)
}

// maxRefusalBytes bounds a controller refusal that is shown to the author.
const maxRefusalBytes = 1024

// genericDenial is the controller's catch-all; it says nothing worth showing.
const genericDenial = "hosted HTTP use denied or unavailable"

// readRefusal reads a bounded single-line refusal. The generic denial text is
// reported as absent so the caller says the generic thing itself.
func readRefusal(body io.Reader) (string, bool) {
	raw, err := io.ReadAll(io.LimitReader(body, maxRefusalBytes+1))
	if err != nil || len(raw) > maxRefusalBytes {
		return "", false
	}
	text := strings.TrimSpace(string(raw))
	if text == "" || text == genericDenial {
		return "", false
	}
	for _, r := range text {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	return text, true
}
