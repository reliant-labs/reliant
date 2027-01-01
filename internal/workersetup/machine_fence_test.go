// Copyright (c) 2025 Reliant Labs

package workersetup

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os/exec"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/nomachine"
	"github.com/reliant-labs/reliant/internal/orgmove"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/triggers"
	webhookdelivery "github.com/reliant-labs/reliant/internal/webhookout/delivery"
)

// registeredActivities is every activity a worker with all its parts
// registers, by name.
type registeredActivities struct {
	worker.Worker
	all map[string]any
}

func (r *registeredActivities) RegisterActivityWithOptions(a any, o activity.RegisterOptions) {
	r.all[o.Name] = a
	r.Worker.RegisterActivityWithOptions(a, o)
}

type noLauncher struct{ triggers.Launcher }

type noPollers struct{ triggers.Pollers }

// namesItsChat reports whether an activity whose input was sent with a chat id
// gets that chat put on its context.
func namesItsChat(t *testing.T, fn any) bool {
	t.Helper()
	typ := reflect.TypeOf(fn)
	if typ.NumIn() < 2 {
		return false
	}
	in := reflect.New(typ.In(1))
	// An input that is not an object takes none of this.
	_ = json.Unmarshal([]byte(`{"chat_id":"c","ChatID":"c","runtime":{"chat_id":"c"}}`), in.Interface())
	return chatOfActivity([]any{in.Elem().Interface()}) == "c"
}

// activitiesNamingNoChat is every registered activity whose input names no
// chat, and why the fence may let it through: the router judges only work that
// says whose it is.
var activitiesNamingNoChat = map[string]string{
	"ActivationCarrySave":             "stores a trigger activation's carry",
	"ActivationCarrySnapshot":         "reads a trigger activation's carry",
	"ApprovalResolve":                 "writes an approval's answer",
	"QuestionResolve":                 "writes a question's answer",
	"RecordToleratedFailure":          "records a step's failure",
	"ReportNodeExecution":             "reports a node execution for billing",
	"TriggerCapacitySlot":             "holds or releases a trigger's run slot",
	"UnknownStepType":                 "fails a step of a type this worker does not know",
	"ValidateThreadOwnership":         "reads a thread's chat",
	"DraftAutomation":                 "asks a model for the signed-in person's own draft; there is no run",
	"DispatchRunEvent":                "launches automations' runs for a run event; each is a chat of its own that names no end user",
	"FireTrigger":                     "launches a trigger's run, which names no end user; a pool member it wakes is woken before the run has a chat",
	"FireTriggerEvent":                "launches a recorded event's run, which names no end user; as FireTrigger",
	"PollTrigger":                     "asks an integration what is new; reaches no machine",
	"ConfirmPauseNotice":              "records a notice as delivered",
	"RefusePauseNotice":               "records a notice as refused",
	"NotifyOrgAutomationNoOrgAccount": "emails an org's admins",
	"NotifyOrgKeyRejected":            "emails an org's admins",
	"ProjectOrgMove.Prepare":          "a step of moving a project to another org",
	"ProjectOrgMove.Commit":           "a step of moving a project to another org",
	"ProjectOrgMove.Abort":            "a step of moving a project to another org",
	"ProjectOrgMove.Record":           "a step of moving a project to another org",
	"ProjectOrgMove.ResumeTriggers":   "a step of moving a project to another org",
	"WebhookDeliveryAttempt":          "posts a webhook out",
	"WebhookDeliverySettle":           "records a webhook delivery's end",
}

// activitiesTakingAMap take a map or anything, so the type does not show that
// the chat is named: each says where its dispatch puts chat_id.
var activitiesTakingAMap = map[string]string{}

// A new activity that names no chat fails here until it says why it cannot
// reach a machine for a chat with an end user.
func TestEveryActivityNamesItsChatOrSaysWhyNot(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	lazy, err := client.NewLazyClient(client.Options{HostPort: "127.0.0.1:1"})
	require.NoError(t, err)
	t.Cleanup(lazy.Close)

	seen := &registeredActivities{all: map[string]any{}}
	_, _, err = NewWorker(&Config{
		TemporalClient:    lazy,
		Database:          env.ORM,
		TriggerLauncher:   noLauncher{},
		TriggerPollers:    noPollers{},
		OrgMoves:          &orgmove.MockService{},
		WebhookDeliveries: &webhookdelivery.Activities{},
		recordRegistrations: func(w worker.Worker) worker.Worker {
			seen.Worker = w
			return seen
		},
	})
	require.NoError(t, err)

	var unnamed, untyped []string
	for name, fn := range seen.all {
		if typ := reflect.TypeOf(fn); typ.NumIn() > 1 && (typ.In(1).Kind() == reflect.Map || typ.In(1).Kind() == reflect.Interface) {
			untyped = append(untyped, name)
		}
		if !namesItsChat(t, fn) {
			unnamed = append(unnamed, name)
		}
	}
	assert.ElementsMatch(t, slices.Collect(maps.Keys(activitiesNamingNoChat)), unnamed)
	assert.ElementsMatch(t, slices.Collect(maps.Keys(activitiesTakingAMap)), untyped)
}

// The production worker options put the chat on an activity's context, local
// activities included: a workflow's local activities run through the same
// interceptors. Asked of a real server, as the worker runs them.
func TestTheWorkerNamesTheChatInActivitiesLocalOnesIncluded(t *testing.T) {
	testkit.Slow(t, "boots a Temporal dev server")
	opts := testsuite.DevServerOptions{LogLevel: "never"}
	if path, err := exec.LookPath("temporal"); err == nil {
		opts.ExistingPath = path
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	srv, err := testsuite.StartDevServer(ctx, opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Stop() })

	const queue = "machine-fence"
	w := worker.New(srv.Client(), queue, workerOptions(&Config{}, func(error) {}, 2))
	type flat struct {
		ChatID string `json:"chat_id"`
	}
	type node struct {
		Runtime flat `json:"runtime"`
	}
	seenFlat := func(ctx context.Context, _ flat) (string, error) { return nomachine.ChatID(ctx), nil }
	seenNode := func(ctx context.Context, _ node) (string, error) { return nomachine.ChatID(ctx), nil }
	w.RegisterActivityWithOptions(seenFlat, activity.RegisterOptions{Name: "seenFlat"})
	w.RegisterActivityWithOptions(seenNode, activity.RegisterOptions{Name: "seenNode"})
	w.RegisterWorkflowWithOptions(func(ctx workflow.Context) ([]string, error) {
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		ctx = workflow.WithLocalActivityOptions(ctx, workflow.LocalActivityOptions{StartToCloseTimeout: time.Minute})
		out := make([]string, 4)
		for i, f := range []workflow.Future{
			workflow.ExecuteActivity(ctx, "seenFlat", flat{ChatID: "remote-flat"}),
			workflow.ExecuteActivity(ctx, "seenNode", node{Runtime: flat{ChatID: "remote-node"}}),
			workflow.ExecuteLocalActivity(ctx, "seenFlat", flat{ChatID: "local-flat"}),
			workflow.ExecuteLocalActivity(ctx, "seenNode", node{Runtime: flat{ChatID: "local-node"}}),
		} {
			if err := f.Get(ctx, &out[i]); err != nil {
				return nil, err
			}
		}
		return out, nil
	}, workflow.RegisterOptions{Name: "machineFenceProbe"})
	require.NoError(t, w.Start())
	t.Cleanup(w.Stop)

	run, err := srv.Client().ExecuteWorkflow(ctx, client.StartWorkflowOptions{TaskQueue: queue}, "machineFenceProbe")
	require.NoError(t, err)
	var got []string
	require.NoError(t, run.Get(ctx, &got))
	assert.Equal(t, []string{"remote-flat", "remote-node", "local-flat", "local-node"}, got)
}

// unreadableChats is the registry with the end-user read failing.
type unreadableChats struct{ rowreads.Reads }

func (unreadableChats) ChatHasEndUser(context.Context, string) (bool, error) {
	return false, errors.New("database is away")
}

// When whether a chat has an end user cannot be read, the call that wanted a
// machine is refused, and an activity that wants none runs as ever: nothing is
// read for it.
func TestAFailedEndUserReadRefusesOnlyTheMachineCall(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	router := toolexec.NewNATSDaemonRouter(nil, toolexec.WithDatabase(unreadableChats{rowreads.Of(env.Repo)}))
	type input struct {
		ChatID string `json:"chat_id"`
	}
	wantsAMachine := func(ctx context.Context, _ input) error {
		_, err := router.SendDaemonCommandToDaemon(ctx, "u", "d1", "x.y", nil, 100)
		return err
	}
	wantsNone := func(context.Context, input) error { return nil }

	suite := &temporaltest.WorkflowTestSuite{}
	activities := suite.NewTestActivityEnvironment()
	activities.SetWorkerOptions(temporaltest.WorkerOptions(worker.Options{Interceptors: []interceptor.WorkerInterceptor{&machineFence{}}}))
	activities.RegisterActivityWithOptions(wantsAMachine, activity.RegisterOptions{Name: "wantsAMachine"})
	activities.RegisterActivityWithOptions(wantsNone, activity.RegisterOptions{Name: "wantsNone"})

	_, err := activities.ExecuteActivity("wantsAMachine", input{ChatID: "c"})
	require.ErrorContains(t, err, toolexec.ErrMachineCheckFailed.Error())
	_, err = activities.ExecuteActivity("wantsNone", input{ChatID: "c"})
	require.NoError(t, err)
}
