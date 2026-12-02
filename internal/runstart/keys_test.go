package runstart_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/store"
)

func hashOf(t *testing.T, m proto.Message) string {
	t.Helper()
	h, err := runstart.RequestHash(m)
	if err != nil {
		t.Fatalf("RequestHash: %v", err)
	}
	return h
}

func TestRequestHash(t *testing.T) {
	t.Parallel()
	inputs := map[string]*structpb.Value{"a": structpb.NewStringValue("1"), "b": structpb.NewNumberValue(2)}
	base := &pb.StartRunRequest{Workflow: "builtin://agent", Inputs: inputs, Presets: map[string]string{"x": "1", "y": "2"}}

	keyed := proto.Clone(base).(*pb.StartRunRequest)
	keyed.IdempotencyKey = proto.String("k1")
	if hashOf(t, base) != hashOf(t, keyed) {
		t.Error("the idempotency key changed the hash")
	}
	if keyed.GetIdempotencyKey() != "k1" {
		t.Error("RequestHash cleared the caller's key")
	}
	for range 10 {
		if hashOf(t, proto.Clone(base)) != hashOf(t, base) {
			t.Fatal("the hash of one request is not stable (map order)")
		}
	}
	other := proto.Clone(base).(*pb.StartRunRequest)
	other.Mode = "plan"
	if hashOf(t, base) == hashOf(t, other) {
		t.Error("a different request hashed the same")
	}
}

func TestClientMessageID(t *testing.T) {
	t.Parallel()
	a := runstart.ClientMessageID("u", "k", "g")
	if a != runstart.ClientMessageID("u", "k", "g") {
		t.Fatal("ClientMessageID is not stable")
	}
	for _, other := range []string{
		runstart.ClientMessageID("u2", "k", "g"),
		runstart.ClientMessageID("u", "k2", "g"),
		runstart.ClientMessageID("u", "k", "g2"),
	} {
		if other == a {
			t.Fatalf("ClientMessageID collided: %s", a)
		}
	}
}

func TestKeysClaim(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	req := &pb.StartRunRequest{Workflow: "builtin://agent", IdempotencyKey: proto.String("k")}
	for _, tc := range []struct {
		name  string
		store store.RunStartKeyClaim
		want  runstart.Claim
	}{
		{"proceed", store.RunStartKeyClaim{Outcome: store.RunStartKeyProceed, Generation: "g-stored"},
			runstart.Claim{Outcome: runstart.Proceed, Generation: "g-stored", ClientMessageID: runstart.ClientMessageID("u", "k", "g-stored")}},
		{"recover", store.RunStartKeyClaim{Outcome: store.RunStartKeyProceed, Generation: "g-stored", Recovering: true},
			runstart.Claim{Outcome: runstart.Proceed, Generation: "g-stored", Recovering: true, ClientMessageID: runstart.ClientMessageID("u", "k", "g-stored")}},
		{"replay", store.RunStartKeyClaim{Outcome: store.RunStartKeyReplay, RunID: "run-1"},
			runstart.Claim{Outcome: runstart.Replay, RunID: "run-1"}},
		{"conflict", store.RunStartKeyClaim{Outcome: store.RunStartKeyConflict, RunID: "run-1"},
			runstart.Claim{Outcome: runstart.Conflict, RunID: "run-1"}},
		{"in flight", store.RunStartKeyClaim{Outcome: store.RunStartKeyInFlight},
			runstart.Claim{Outcome: runstart.InFlight}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var got store.RunStartKeyClaimArgs
			keys := runstart.New(runstart.Deps{
				Store: &runstart.MockStore{ClaimRunStartKeyFunc: func(_ context.Context, a store.RunStartKeyClaimArgs) (store.RunStartKeyClaim, error) {
					got = a
					return tc.store, nil
				}},
				Now:           func() time.Time { return now },
				NewGeneration: func() string { return "g-new" },
			})
			claim, err := keys.Claim(context.Background(), "u", "k", req)
			if err != nil {
				t.Fatalf("Claim: %v", err)
			}
			if claim != tc.want {
				t.Fatalf("Claim = %+v, want %+v", claim, tc.want)
			}
			want := store.RunStartKeyClaimArgs{UserID: "u", Key: "k", RequestHash: hashOf(t, req), NewGeneration: "g-new",
				Now: now, Lease: runstart.Lease, TTL: runstart.TTL}
			if got != want {
				t.Fatalf("store args = %+v, want %+v", got, want)
			}
		})
	}
}

func TestErrors(t *testing.T) {
	t.Parallel()
	reused := svcerr.ToConnect(runstart.ReusedError("run-1"))
	if reused.Code() != connect.CodeAlreadyExists {
		t.Errorf("reused code = %v, want already_exists", reused.Code())
	}
	if got := reused.Meta().Get(svcerr.ReasonHeader); got != errreason.IdempotencyKeyReused {
		t.Errorf("reused reason = %q", got)
	}
	if got := reused.Meta().Get(errreason.OriginalRunIDHeader); got != "run-1" {
		t.Errorf("reused original run id = %q, want run-1", got)
	}
	unbound := svcerr.ToConnect(runstart.ReusedError(""))
	if got := unbound.Meta().Values(errreason.OriginalRunIDHeader); len(got) != 0 {
		t.Errorf("a key with no run carries an original run id: %q", got)
	}

	inFlight := svcerr.ToConnect(runstart.InFlightError())
	if inFlight.Code() != connect.CodeAborted {
		t.Errorf("in-flight code = %v, want aborted", inFlight.Code())
	}
	if got := inFlight.Meta().Get(svcerr.ReasonHeader); got != errreason.IdempotencyKeyInFlight {
		t.Errorf("in-flight reason = %q", got)
	}
	if errors.Is(runstart.InFlightError(), svcerr.ErrAlreadyExists) {
		t.Error("in flight reads as already exists")
	}
}
