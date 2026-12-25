// Copyright (c) 2026 Reliant Labs
package wait

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// These RPCs must fail closed until chat-access checks are implemented.
func TestWaitServiceRefusesAllRPCs(t *testing.T) {
	for _, caller := range []struct {
		name string
		opts []TestOption
	}{
		{name: "anonymous", opts: []TestOption{WithoutPrincipal()}},
		{name: "authenticated"},
	} {
		t.Run(caller.name, func(t *testing.T) {
			_, client := NewTestWaitServer(t, caller.opts...)
			ctx := context.Background()
			for _, rpc := range []struct {
				name string
				call func(*testing.T)
			}{
				{"ListWaits", func(t *testing.T) {
					resp, err := client.ListWaits(ctx, connect.NewRequest(&pb.ListWaitsRequest{}))
					assertWaitRefusal(t, resp, err)
				}},
				{"GetWait", func(t *testing.T) {
					resp, err := client.GetWait(ctx, connect.NewRequest(&pb.GetWaitRequest{WaitId: "w_1"}))
					assertWaitRefusal(t, resp, err)
				}},
				{"CancelWait", func(t *testing.T) {
					resp, err := client.CancelWait(ctx, connect.NewRequest(&pb.CancelWaitRequest{WaitId: "w_1"}))
					assertWaitRefusal(t, resp, err)
				}},
			} {
				t.Run(rpc.name, rpc.call)
			}
		})
	}
}

func assertWaitRefusal[T any](t *testing.T, resp *connect.Response[T], err error) {
	t.Helper()
	if resp != nil {
		t.Errorf("response = %v, want nil", resp)
	}
	if connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Errorf("error = %v, want Unimplemented", err)
	}
}
