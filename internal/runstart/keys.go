// Package runstart makes a run start idempotent: a caller names the start with
// an idempotency key, and a retry of it — after a timeout, a dropped
// connection, a crash on either side — answers with the run the first call
// started instead of starting another.
//
// The contract (RunService.StartRun's idempotency_key): a key is unique per
// caller for TTL from when it bound. The same key with the same request
// replays the run it is bound to; with a different request it is refused
// (ALREADY_EXISTS, reason idempotency_key_reused, carrying the original run's
// id); while the first call is still starting it is refused too (ABORTED,
// reason idempotency_key_in_flight). A key is bound to a result only once a
// run id is recorded, so a start that failed before it started one leaves the
// key free for a retry.
//
// The start itself is delegated (to ChatService.StartChat / SendMessage),
// which can crash after it created the run but before the key recorded it. So
// each binding of a key carries a generation, and the start is delegated with
// a client_message_id derived from (caller, key, generation): a retry of the
// crashed attempt re-takes the key under the same generation, derives the same
// id, and the launcher's own dedupe on it answers with the chat the crashed
// attempt created.
//
// Built by hand (runstart.New(Deps)) by the composition root and the worker.
// It is the engine's: RunService.StartRun uses it now, and a later
// reliant.engine.v1 StartRun uses the same keys.
//
//forge:exclude-contract: a concrete claim service built by hand with a plain Deps; its callers declare the narrow role they need
package runstart

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
)

const (
	// TTL is how long a key stays bound after it (re)bound. After it the key
	// names a new start.
	TTL = 24 * time.Hour
	// Lease is how long a start holds its key before a retry may assume it
	// crashed and re-take it. A start is synchronous and takes seconds; a
	// retry that re-takes a lease the first start still holds derives the
	// same client message id, so the launcher dedupes the two.
	Lease = 2 * time.Minute
)

// keyField is the request field the hash ignores: a request differs from its
// retry only in what it asks for, never in the key that names it.
const keyField = "idempotency_key"

// clientMessageIDNamespace derives the client_message_id a keyed start
// delegates with, from (caller, key, generation).
var clientMessageIDNamespace = uuid.MustParse("5b0f3d6e-8a41-4c2f-9e7d-2a6c1b8f4d93")

// Outcome is what a claim decided.
type Outcome int

const (
	// Proceed: start the run, delegating with Claim.ClientMessageID, then
	// Complete the key with the run's id (or Release it on failure).
	Proceed Outcome = iota + 1
	// Replay: the key is bound to Claim.RunID by the same request; answer
	// with that run.
	Replay
	// Conflict: the key is held by a different request (bound to Claim.RunID
	// when it has one). Answer with ReusedError.
	Conflict
	// InFlight: the same request is still starting. Answer with
	// InFlightError.
	InFlight
)

// Claim is the outcome of Keys.Claim.
type Claim struct {
	Outcome Outcome
	// Generation is the binding to Complete or Release (Proceed only).
	Generation string
	// Recovering retains uncertainty from an earlier attempt; it must not be released.
	Recovering bool
	// ClientMessageID is the client_message_id to delegate the start with
	// (Proceed only): the same for every retry under one generation.
	ClientMessageID string
	// RunID is the run the key is bound to (Replay, and Conflict when bound).
	RunID string
}

// Keys claims, completes and releases idempotency keys.
type Keys struct {
	store         Store
	now           func() time.Time
	newGeneration func() string
}

// New builds Keys from deps. deps.Store is required.
func New(deps Deps) *Keys {
	k := &Keys{store: deps.Store, now: deps.Now, newGeneration: deps.NewGeneration}
	if k.now == nil {
		k.now = time.Now
	}
	if k.newGeneration == nil {
		k.newGeneration = uuid.NewString
	}
	return k
}

// Claim claims key for userID's start of req. req is the whole start request;
// its idempotency_key field, if it has one, is left out of the comparison.
func (k *Keys) Claim(ctx context.Context, userID, key string, req proto.Message) (Claim, error) {
	if userID == "" || key == "" {
		return Claim{}, errors.New("runstart: user and key are required")
	}
	hash, err := RequestHash(req)
	if err != nil {
		return Claim{}, err
	}
	got, err := k.store.ClaimRunStartKey(ctx, store.RunStartKeyClaimArgs{
		UserID: userID, Key: key, RequestHash: hash, NewGeneration: k.newGeneration(),
		Now: k.now(), Lease: Lease, TTL: TTL,
	})
	if err != nil {
		return Claim{}, err
	}
	switch got.Outcome {
	case store.RunStartKeyProceed:
		return Claim{Outcome: Proceed, Generation: got.Generation, Recovering: got.Recovering, ClientMessageID: ClientMessageID(userID, key, got.Generation)}, nil
	case store.RunStartKeyReplay:
		return Claim{Outcome: Replay, RunID: got.RunID}, nil
	case store.RunStartKeyConflict:
		return Claim{Outcome: Conflict, RunID: got.RunID}, nil
	case store.RunStartKeyInFlight:
		return Claim{Outcome: InFlight}, nil
	}
	return Claim{}, fmt.Errorf("runstart: unknown claim outcome %q", got.Outcome)
}

// Complete binds the key to the run its start produced. Call it as soon as
// the run's id is known, before anything else that can fail: from then on a
// retry replays the run. A key no longer under generation (another start took
// it after this one's lease ran out) is left alone and logged.
func (k *Keys) Complete(ctx context.Context, userID, key, generation, runID string) error {
	bound, err := k.store.CompleteRunStartKey(ctx, userID, key, generation, runID)
	if err != nil {
		return err
	}
	if !bound {
		logging.WarnContext(ctx, "run start key was not bound to its run: another start took the key after this one's lease ran out",
			"run_id", runID, "generation", generation)
	}
	return nil
}

// Release frees the key of a start that failed before it recorded a run, so a
// retry proceeds at once.
func (k *Keys) Release(ctx context.Context, userID, key, generation string) error {
	return k.store.ReleaseRunStartKey(ctx, userID, key, generation)
}

// RequestHash is the hex SHA-256 of req's deterministic wire encoding with its
// idempotency_key field cleared. A field the request leaves unset adds nothing
// to the encoding, so a field added to the request later does not change the
// hash of a retry that does not set it.
func RequestHash(req proto.Message) (string, error) {
	if req == nil {
		return "", errors.New("runstart: request is required")
	}
	clone := proto.Clone(req)
	m := clone.ProtoReflect()
	if fd := m.Descriptor().Fields().ByName(keyField); fd != nil {
		m.Clear(fd)
	}
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(clone)
	if err != nil {
		return "", fmt.Errorf("runstart: encode request: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// ClientMessageID is the client_message_id a start under (userID, key,
// generation) delegates with.
func ClientMessageID(userID, key, generation string) string {
	return uuid.NewSHA1(clientMessageIDNamespace, []byte(userID+":"+key+":"+generation)).String()
}

// ReusedError is the refusal of a key held by a different request. runID is
// the run the key is bound to, carried in errreason.OriginalRunIDHeader; empty
// while that request is still starting it.
func ReusedError(runID string) error {
	msg := "idempotency_key was already used with a different request"
	if runID != "" {
		msg += fmt.Sprintf(" (run %s)", runID)
	}
	err := svcerr.WithReason(svcerr.AlreadyExists(msg), errreason.IdempotencyKeyReused)
	return svcerr.WithMetadata(err, errreason.OriginalRunIDHeader, runID)
}

// InFlightError is the refusal of a key whose same request is still starting.
func InFlightError() error {
	return svcerr.WithReason(
		svcerr.Aborted("a start with this idempotency_key is still in progress; retry"),
		errreason.IdempotencyKeyInFlight)
}
