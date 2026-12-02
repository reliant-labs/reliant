// Copyright (c) 2025 Reliant Labs
package forge

import (
	"context"
	"testing"

	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/descriptorpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
)

// readOnlyForgeCommands are the daemon commands that run forge without
// writing: each one's argv is pinned to forge's read-only flag by the
// daemonruntime tests (`--plan` for the promote preview, `--dry-run` for the
// deploy preview), which is what makes dispatching one a read.
// forge.deploy_status runs no forge at all: the daemon answers it from its
// in-memory registry of started deploys (handleForgeDeployStatus).
var readOnlyForgeCommands = map[string]string{
	"forge.topology":      "env status --json [--verify]: --verify reads each environment's live cluster",
	"forge.promote_plan":  "env deploy <env> <release> --plan",
	"forge.deploy_plan":   "env deploy <env> --dry-run",
	"forge.deploy_status": "no forge command: a snapshot of the daemon's deploy registry",
}

// TestForgeService_NoSideEffectsRPCsOnlyRead holds every ForgeService rpc
// marked `idempotency_level = NO_SIDE_EFFECTS` to the claim. The marker is not
// documentation: the web generates a cached, refetch-on-focus query for such an
// rpc, and Connect serves it over GET. So each one may read the project row and
// dispatch only a read-only forge command — never write the row, never reach a
// command that builds, pushes or applies.
//
// A newly marked rpc fails here until it has a row in calls, which is where its
// reads are proven.
func TestForgeService_NoSideEffectsRPCsOnlyRead(t *testing.T) {
	calls := map[string]func(*Service) error{
		"GetTopology": func(s *Service) error {
			_, err := s.GetTopology(authedCtx(), connect.NewRequest(&reliantv1.GetForgeTopologyRequest{
				ProjectId: "p", Verify: true,
			}))
			return err
		},
		"PlanPromote": func(s *Service) error {
			_, err := s.PlanPromote(authedCtx(), connect.NewRequest(&reliantv1.PlanForgePromoteRequest{
				ProjectId: "p", Env: "staging", Release: "v1.5.15",
			}))
			return err
		},
		"PlanDeploy": func(s *Service) error {
			_, err := s.PlanDeploy(authedCtx(), connect.NewRequest(&reliantv1.PlanForgeDeployRequest{
				ProjectId: "p", Env: "prod",
			}))
			return err
		},
		"GetDeployStatus": func(s *Service) error {
			_, err := s.GetDeployStatus(authedCtx(), connect.NewRequest(&reliantv1.GetForgeDeployStatusRequest{
				ProjectId: "p", Handle: "deploy-1",
			}))
			return err
		},
	}

	methods := reliantv1.File_reliant_v1_forge_proto.Services().ByName("ForgeService").Methods()
	marked := 0
	for i := range methods.Len() {
		method := methods.Get(i)
		options, _ := method.Options().(*descriptorpb.MethodOptions)
		if options.GetIdempotencyLevel() != descriptorpb.MethodOptions_NO_SIDE_EFFECTS {
			continue
		}
		marked++
		name := string(method.Name())
		t.Run(name, func(t *testing.T) {
			call, ok := calls[name]
			if !ok {
				t.Fatalf("%s is marked NO_SIDE_EFFECTS but has no row in calls: add one that proves it only reads", name)
			}

			// Every forge command is pinned to the checkout's machine, so the
			// pinned send is the one that answers; SendDaemonCommand is left
			// unset and so fails any row that reaches default resolution.
			router := &MockRouter{
				SendDaemonCommandToDaemonFunc: func(context.Context, string, string, string, []byte, int32) ([]byte, error) {
					return forgeDaemonReply(t, true, true, 0, `{"dry_run": true}`), nil
				},
				PlacementDaemonIDFunc: func(_ context.Context, _, daemonID string) (string, error) {
					return daemonID, nil
				},
			}
			// Repository declares no write method (deps.go), so the
			// compiler already keeps these rpcs off the row; what is left
			// to prove is which daemon commands they reach.
			installs := forgeTestProjects("/daemon/workspace/control-plane")
			repo := projectaccesstest.Bound(&MockRepository{
				ListProjectDaemonsForProjectFunc: installs.ListProjectDaemonsForProjectFunc,
				GetDaemonFunc:                    installs.GetDaemonFunc,
			}, func(_ context.Context, id, _ string) (*db.Project, error) {
				return &db.Project{ID: id, Path: "/daemon/workspace/control-plane"}, nil
			})

			if err := call(newForgeService(router, repo)); err != nil {
				t.Fatalf("%s: %v", name, err)
			}

			dispatched := router.Calls("SendDaemonCommandToDaemon")
			if len(dispatched) == 0 {
				t.Fatalf("%s dispatched no daemon command; the row no longer exercises its read", name)
			}
			for _, c := range dispatched {
				commandType, _ := c.Args[3].(string)
				if _, ok := readOnlyForgeCommands[commandType]; !ok {
					t.Errorf("%s dispatched %q, which is not a read-only forge command", name, commandType)
				}
			}
		})
	}

	if marked != len(calls) {
		t.Errorf("calls has %d rows but %d ForgeService rpcs are NO_SIDE_EFFECTS: a row outlived its marker", len(calls), marked)
	}
}
