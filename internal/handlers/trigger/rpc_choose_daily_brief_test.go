package trigger_test

import (
	"testing"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"

	trigger "github.com/reliant-labs/reliant/internal/handlers/trigger"
)

// TestChooseDailyBrief_Generated runs the request-shape rows for ChooseDailyBrief.
// Its behaviour against stored choices and triggers is daily_brief_test.go's.
func TestChooseDailyBrief_Generated(t *testing.T) {
	t.Parallel()

	svc := trigger.NewTestTrigger(t)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ChooseDailyBriefRequest, pb.ChooseDailyBriefResponse]{
		{
			Name:    "on_needs_a_project",
			Req:     connect.NewRequest(&pb.ChooseDailyBriefRequest{On: true}),
			Ctx:     trigger.AuthedContext(t),
			WantErr: connect.CodeInvalidArgument,
		},
		{
			// With nowhere to record the choice (no BriefChoices) off is a no-op.
			Name: "off_without_a_store",
			Req:  connect.NewRequest(&pb.ChooseDailyBriefRequest{On: false}),
			Ctx:  trigger.AuthedContext(t),
			Check: func(t *testing.T, resp *connect.Response[pb.ChooseDailyBriefResponse]) {
				if resp.Msg.GetTrigger() != nil || resp.Msg.GetCreated() {
					t.Fatalf("off created a trigger: %v", resp.Msg)
				}
			},
		},
	}, svc.ChooseDailyBrief)
}
