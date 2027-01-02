// Copyright (c) 2027 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chatviews"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/drivers/local"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/secretexec"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

type unavailablePreviewProject struct{ WorkspaceRows }

func (unavailablePreviewProject) GetProject(context.Context, string) (*db.Project, error) {
	return nil, errors.New("project read unavailable")
}

type previewMachineSpy struct{ resolves, prepares int }

func (s *previewMachineSpy) RunMachine(context.Context, string) (tools.SecretExecMachine, error) {
	s.resolves++
	return tools.SecretExecMachine{}, errors.New("unexpected machine resolution")
}
func (s *previewMachineSpy) Prepare(context.Context, string, string, secretexec.PrepareRequest) (secretexec.PrepareResponse, error) {
	s.prepares++
	return secretexec.PrepareResponse{}, errors.New("unexpected prepare")
}

func TestSecretPreviewContextFailureRefusesMachine(t *testing.T) {
	t.Parallel()
	f := newMultiProjectChat(t)
	repo := catalogpintest.Repo(t, f.h.Repo())
	_, err := repo.GetChat(t.Context(), f.chat)
	require.NoError(t, err, "chat lookup succeeds; only the project read fails")
	machine := &previewMachineSpy{}
	a := NewAutomationApprovalActivity(tools.NewToolsFactory(&tools.ToolsOptions{Repo: f.h.Repo().ORM(), SecretExecMachines: machine})).
		WithExecutionStore(repo, nil, unavailablePreviewProject{workspaceRowsOf(f.h.Repo())})
	out, err := a.Execute(t.Context(), types.AutomationApprovalInput{ChatID: f.chat, Thread: f.chat, ToolCallID: "secret-preview", ToolName: tools.ToolRunWithSecrets,
		ToolInput: `{"argv":["pwd"],"working_dir":"/work","secrets":{"TOKEN":"app/dev/TOKEN"},"reason":"check setup"}`})
	require.NoError(t, err)
	require.Equal(t, machineCheckFailedText+".", out.Refusal)
	require.Empty(t, out.Hash)
	require.Zero(t, machine.resolves)
	require.Zero(t, machine.prepares)
}

type modelTurnStore struct{ CallLLMStore }

func (s modelTurnStore) ListDaemonLocalModels(context.Context, string) (map[string]string, error) {
	raw, err := protojson.Marshal(ollamaInventory(testQwen))
	return map[string]string{"gpu": string(raw)}, err
}
func (s modelTurnStore) ListDaemonsByUserID(context.Context, string) ([]*db.Daemon, error) {
	return []*db.Daemon{{ID: "gpu"}}, nil
}
func (s modelTurnStore) ListFreshDaemonAttachmentsForUser(context.Context, string, time.Duration) ([]*db.DaemonAttachment, error) {
	return []*db.DaemonAttachment{{DaemonID: "gpu"}}, nil
}
func (s modelTurnStore) ListModelEndpoints(context.Context, string) ([]*core.ModelEndpoint, error) {
	probe := local.EncodeProbe(&reliantv1.LocalModelEndpoint{Models: []*reliantv1.LocalModelInfo{testQwen}})
	daemon := "gpu"
	return []*core.ModelEndpoint{
		{ID: "via", Name: "Via", BaseURL: "https://example.com/v1", Route: "via_daemon", DaemonID: &daemon, ModelsJSON: "[]", ProbeJSON: probe},
		{ID: "direct", Name: "Direct", BaseURL: "https://example.com/v1", Route: "direct", ModelsJSON: "[]", ProbeJSON: probe},
	}, nil
}

type refusedTurnRelay struct{ calls int }

func (s *refusedTurnRelay) OpenLocalModelHTTP(context.Context, string, string, *reliantv1.LocalModelHTTPRequest) (*toolexec.LocalModelHTTPStream, error) {
	s.calls++
	return nil, errors.New("relay reached")
}

func TestMultiProjectTurnLocalModelAuthorization(t *testing.T) {
	t.Parallel()
	for _, owned := range []bool{false, true} {
		for _, provider := range []string{"local:gpu", "endpoint:via", "endpoint:direct"} {
			t.Run(provider+map[bool]string{true: "/owned", false: "/refused"}[owned], func(t *testing.T) {
				f := newMultiProjectChat(t)
				if !owned {
					setProjectOwner(t, rowreads.WithRepo(f.h.Repo()), f.project, otherPerson)
				}
				repo := modelTurnStore{catalogpintest.Repo(t, f.h.Repo())}
				chat, err := chatviews.Of(f.h.Repo()).GetChat(t.Context(), f.chat)
				require.NoError(t, err)
				require.False(t, chat.NoMachine)
				relay := &refusedTurnRelay{}
				a := NewCallLLMActivity(CallLLMDeps{Store: repo, ConfigProvider: &recordingProjectResolver{}})
				a.localRelay = relay
				a.modelEndpoints = repo
				// Run assembly in an activity context; the chat also has an owned attached project.
				var built bool
				err = f.h.ExecuteActivity(func(ctx context.Context, _ string) (bool, error) {
					req, err := a.buildRequest(ctx, requestSource{chat: chat, thread: chat.ID, rtx: RuntimeContext{ChatID: chat.ID, Thread: chat.ID}, args: &reliantv1.CallLLMArgs{
						Model: &reliantv1.CelModelSelector{Value: &reliantv1.CelModelSelector_Literal{Literal: &reliantv1.ModelSelector{Id: "qwen3:latest@local", Providers: []string{provider}}}},
					}})
					if !owned && provider != "endpoint:direct" {
						var unavailable *local.UnavailableError
						require.ErrorAs(t, err, &unavailable)
						require.Zero(t, relay.calls)
						return true, nil
					}
					require.NoError(t, err)
					require.NotNil(t, req.resolved.Driver)
					if provider != "endpoint:direct" {
						// Exercise the assembled driver's transport, not a separately built spec.
						for range req.resolved.Driver.StreamResponse(ctx, nil, []message.Message{ProbeUserMessage("hi")}, nil) {
						}
						require.Positive(t, relay.calls)
					} else {
						require.Zero(t, relay.calls)
					}
					return true, nil
				}, "", &built)
				require.NoError(t, err)
				require.True(t, built)
			})
		}
	}
}
