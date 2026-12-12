package secretexec

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/stepsecrets"
)

// MaxRefs is the most distinct secrets one exec may inject.
const MaxRefs = 32

// execActivityType is the only activity that may mint a ticket: the one that
// runs the approved tool call, so the values it resolves live only in that
// attempt's memory.
const execActivityType = "ExecuteTools"

var (
	refEnvironment = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,256}$`)
	refName        = regexp.MustCompile(`^[A-Za-z0-9_]{1,128}$`)
)

// RefusedError is a refusal the agent is shown verbatim: one printable line
// naming what to do, never a value, a ticket or a foreign identifier.
type RefusedError struct{ Line string }

func (e *RefusedError) Error() string { return e.Line }

func refused(line string) error { return &RefusedError{Line: line} }

// errAlreadyUsed is the refusal for a second use of one approval: a retried
// activity, or a second call from the same tool call.
var errAlreadyUsed = refused("this approval was already used; approve again")

// ticketRequest is a validated TicketInput: the refs canonical (the control
// plane computes the same digest from the same form) and the key canonical.
type ticketRequest struct {
	in         TicketInput
	refs       []stepsecrets.Ref
	refsSHA256 string
}

func validateTicketInput(in TicketInput) (ticketRequest, error) {
	for _, id := range []string{in.ApprovalID, in.ChatID, in.ThreadID, in.OwnerUserID, in.DaemonID} {
		if id == "" || len(id) > 256 {
			return ticketRequest{}, refused("run_with_secrets is missing its approval, chat or machine; approve again")
		}
	}
	refs := make([]stepsecrets.Ref, 0, len(in.Refs))
	for _, r := range in.Refs {
		refs = append(refs, stepsecrets.Ref{Environment: r.Environment, Name: r.Name})
	}
	canonical := stepsecrets.CanonicalRefs(refs)
	if len(canonical) == 0 || len(canonical) > MaxRefs {
		return ticketRequest{}, refused(fmt.Sprintf("run_with_secrets injects between 1 and %d distinct secrets", MaxRefs))
	}
	for _, r := range canonical {
		if !refEnvironment.MatchString(r.Environment) || !refName.MatchString(r.Name) {
			return ticketRequest{}, refused("a secret reference is malformed: use <project>/<env>/<NAME>")
		}
	}
	if !isDigest(in.ArgvSHA256) || (in.ScriptSHA256 != "" && !isDigest(in.ScriptSHA256)) {
		return ticketRequest{}, refused("the command's digests are malformed; approve again")
	}
	key, err := DecodeKey(in.RecipientPublicKey)
	if err != nil || EncodeKey(key) != in.RecipientPublicKey {
		return ticketRequest{}, refused("the machine's exec key is malformed; approve again")
	}
	return ticketRequest{in: in, refs: canonical, refsSHA256: stepsecrets.RefsDigest(canonical)}, nil
}

// isDigest is a lowercase hex sha256.
func isDigest(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 32 && strings.ToLower(s) == s
}

// newTicketID is 256 random bits: the ticket is bearer authority until it is
// redeemed, so it must not be guessable.
func newTicketID() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// cliApprovalKey marks a context the SecretExecService handler built to
// resolve a `reliant secret exec` approval (WithCLIApproval). The type is
// unexported and no edge decodes it, so no request can carry it.
type cliApprovalKey struct{}

// WithCLIApproval returns ctx marked as SecretExecService's resolve of the
// `reliant secret exec` approval approvalID: the one caller outside the
// ExecuteTools activity that may mint. Only internal/handlers/secret_exec
// calls it, after checking the caller owns the chat, the card is approved
// and the digests and machine are the card's; the database checks the
// approval again as it mints. The values it resolves are sealed to the CLI's
// key and returned to the CLI, never stored.
func WithCLIApproval(ctx context.Context, approvalID string) context.Context {
	return context.WithValue(ctx, cliApprovalKey{}, approvalID)
}

// mayMint reports whether ctx may mint the ticket of approvalID: the
// ExecuteTools activity, or SecretExecService resolving exactly that approval.
func mayMint(ctx context.Context, approvalID string) bool {
	if activity.IsActivity(ctx) && activity.GetInfo(ctx).ActivityType.Name == execActivityType {
		return true
	}
	id, _ := ctx.Value(cliApprovalKey{}).(string)
	return id != "" && id == approvalID
}

// mint persists the one ticket the approval may ever have. Only the
// ExecuteTools activity mints, or SecretExecService for a `reliant secret
// exec` approval (WithCLIApproval); the owner, chat, approval state and
// daemon ownership are checked against the database, not taken on trust.
func mint(ctx context.Context, store Store, req ticketRequest) (string, error) {
	if !mayMint(ctx, req.in.ApprovalID) {

		return "", errors.New("run_with_secrets runs only inside a tool-call activity")
	}
	expires := time.Now().UTC().Add(TicketTTL)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(expires) {
		expires = deadline
	}
	if !expires.After(time.Now()) {
		return "", refused("the tool call ran out of time before the secrets were resolved; approve again")
	}
	id, err := newTicketID()
	if err != nil {
		return "", errors.New("secret exec ticket could not be generated")
	}
	in := req.in
	ok, err := store.CreateSecretExecTicket(ctx, core.SecretExecTicket{
		ID: id, ApprovalID: in.ApprovalID, ChatID: in.ChatID, ThreadID: in.ThreadID,
		OwnerUserID: in.OwnerUserID, DaemonID: in.DaemonID, RefsSHA256: req.refsSHA256,
		ArgvSHA256: in.ArgvSHA256, ScriptSHA256: in.ScriptSHA256, RecipientPublicKey: in.RecipientPublicKey,
		ExpiresAt: expires,
	})
	if err != nil {
		return "", errors.New("secret exec ticket persistence failed; nothing was resolved")
	}
	if ok {
		return id, nil
	}
	issued, err := store.SecretExecTicketIssued(ctx, in.ApprovalID)
	if err == nil && issued {
		return "", errAlreadyUsed
	}
	return "", refused("this approval does not authorize run_with_secrets: it must be approved by the chat's owner, in an active chat, for the owner's own machine; approve again")
}
