// Copyright (c) 2025 Reliant Labs
package usercmd

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

func TestParseTriggerPresets(t *testing.T) {
	got, err := parseTriggerPresets([]string{"fast", "reviewer=thorough"})
	require.NoError(t, err)
	// A bare name is the TOP-LEVEL preset, whose group key is the empty
	// string — the same shape an interactive start sends.
	assert.Equal(t, map[string]string{"": "fast", "reviewer": "thorough"}, got)

	_, err = parseTriggerPresets([]string{"reviewer="})
	assert.Error(t, err, "a group with no preset name is not a preset assignment")
}

// Params keep their JSON types where they have one, and fall back to the
// literal string — which is what `--param msg=hello` obviously means.
func TestParseTriggerParams(t *testing.T) {
	got, err := parseTriggerParams([]string{
		"depth=2",
		"strict=true",
		"msg=hello world",
		"tags=[\"a\",\"b\"]",
	})
	require.NoError(t, err)

	assert.Equal(t, float64(2), got["depth"].GetNumberValue())
	assert.True(t, got["strict"].GetBoolValue())
	assert.Equal(t, "hello world", got["msg"].GetStringValue())
	require.NotNil(t, got["tags"].GetListValue())
	assert.Len(t, got["tags"].GetListValue().GetValues(), 2)

	_, err = parseTriggerParams([]string{"novalue"})
	assert.Error(t, err, "a param without = is not a key/value pair")
}

func TestParseTriggerOverlap(t *testing.T) {
	for in, want := range map[string]reliantv1.TriggerOverlapPolicy{
		"":      reliantv1.TriggerOverlapPolicy_TRIGGER_OVERLAP_POLICY_UNSPECIFIED,
		"skip":  reliantv1.TriggerOverlapPolicy_TRIGGER_OVERLAP_POLICY_SKIP,
		"SKIP":  reliantv1.TriggerOverlapPolicy_TRIGGER_OVERLAP_POLICY_SKIP,
		"allow": reliantv1.TriggerOverlapPolicy_TRIGGER_OVERLAP_POLICY_ALLOW,
	} {
		got, err := parseTriggerOverlap(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	_, err := parseTriggerOverlap("queue")
	assert.Error(t, err)
}

// fakeTriggerClient resolves ids and names for resolveTrigger's tests.
type fakeTriggerClient struct {
	reliantv1connect.TriggerServiceClient
	byID []*reliantv1.Trigger
}

func (c *fakeTriggerClient) GetTrigger(
	_ context.Context,
	req *connect.Request[reliantv1.GetTriggerRequest],
) (*connect.Response[reliantv1.GetTriggerResponse], error) {
	for _, t := range c.byID {
		if t.GetId() == req.Msg.GetId() {
			return connect.NewResponse(&reliantv1.GetTriggerResponse{Trigger: t}), nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, assertNotFound{})
}

func (c *fakeTriggerClient) ListTriggers(
	_ context.Context,
	_ *connect.Request[reliantv1.ListTriggersRequest],
) (*connect.Response[reliantv1.ListTriggersResponse], error) {
	return connect.NewResponse(&reliantv1.ListTriggersResponse{Triggers: c.byID}), nil
}

type assertNotFound struct{}

func (assertNotFound) Error() string { return "not found" }

func TestResolveTriggerByIDAndName(t *testing.T) {
	client := &fakeTriggerClient{byID: []*reliantv1.Trigger{
		{Id: "trigger-1", Name: "nightly", ProjectId: "project-a"},
		{Id: "trigger-2", Name: "weekly", ProjectId: "project-a"},
	}}

	got, err := resolveTrigger(context.Background(), client, "trigger-2")
	require.NoError(t, err)
	assert.Equal(t, "trigger-2", got.GetId())

	got, err = resolveTrigger(context.Background(), client, "nightly")
	require.NoError(t, err)
	assert.Equal(t, "trigger-1", got.GetId(), "a name must resolve through the list")

	_, err = resolveTrigger(context.Background(), client, "nope")
	assert.Error(t, err)
}

// Names are unique per PROJECT, so the same name can exist twice across
// projects. That must be reported, not guessed at.
func TestResolveTriggerReportsAnAmbiguousName(t *testing.T) {
	client := &fakeTriggerClient{byID: []*reliantv1.Trigger{
		{Id: "trigger-1", Name: "nightly", ProjectId: "project-a"},
		{Id: "trigger-2", Name: "nightly", ProjectId: "project-b"},
	}}

	_, err := resolveTrigger(context.Background(), client, "nightly")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "matches 2 triggers")
	assert.Contains(t, err.Error(), "trigger-1")
	assert.Contains(t, err.Error(), "trigger-2")
}

func TestScheduleSummaryShowsCronAndIntervalTogether(t *testing.T) {
	every := "30m"
	// Cron and interval are a UNION — the trigger fires at every time either
	// matches — so showing only one would misstate what it does.
	got := scheduleSummary(&reliantv1.ScheduleSource{
		Cron:     []string{"0 9 * * 1-5"},
		Interval: &every,
	})
	assert.Equal(t, "0 9 * * 1-5, every 30m", got)

	assert.Equal(t, "-", scheduleSummary(nil))
	assert.Equal(t, "-", scheduleSummary(&reliantv1.ScheduleSource{}))
}

// Scripts read these tables line by line. A workflow error of several lines
// once broke one firing over three of them.
func TestTriggerTablesPrintOneLinePerRow(t *testing.T) {
	const detail = "failed to resolve templates: ERROR: <input>:1:1:\n | item.?why\r\n | ^\tundeclared"
	ev := &reliantv1.TriggerEvent{
		OccurredAt:    "2026-12-26T09:57:44Z",
		Outcome:       reliantv1.TriggerEventOutcome_TRIGGER_EVENT_OUTCOME_FAILED,
		OutcomeDetail: detail,
		Definition:    &reliantv1.TriggerEventDefinition{Summary: "a\tworkflow\non main"},
	}

	var events strings.Builder
	printTriggerEventTable(&events, []*reliantv1.TriggerEvent{ev, {OccurredAt: "2026-12-26T09:41:08Z", OutcomeDetail: "\n"}})
	lines := strings.Split(strings.TrimSuffix(events.String(), "\n"), "\n")
	require.Len(t, lines, 3, events.String())
	assert.Regexp(t, `^2026-12-26T09:57:44Z  failed +-  +a workflow on main  failed to resolve templates: ERROR: <input>:1:1: \| item\.\?why \| \^ undeclared$`, lines[1])
	assert.Regexp(t, `^2026-12-26T09:41:08Z .* -$`, lines[2], "a detail of only a line break is no detail")

	var list strings.Builder
	trigger := &reliantv1.Trigger{Name: "nightly\nsweep\tb", Workflow: "a\nb", LastEvent: ev}
	printTriggerTable(&list, []*reliantv1.Trigger{trigger})
	lines = strings.Split(strings.TrimSuffix(list.String(), "\n"), "\n")
	require.Len(t, lines, 2, list.String())
	assert.Regexp(t, `^nightly sweep b  .*  a b  `, lines[1])

	var get strings.Builder
	printTriggerDetail(&get, trigger)
	assert.Contains(t, get.String(), detail, "trigger get keeps the whole text")
}

// The create command must leave enabled UNSET unless the user said something,
// because the server reads nil as "true on create, unchanged on update".
// Whose name a trigger's GitHub writes carry is chosen per activation, so
// `trigger get` must show it: it is how an operator checks an activation
// will act as the app, not as them.
func TestTriggerDetailShowsTheActingIdentity(t *testing.T) {
	for acting, want := range map[reliantv1.ActingIdentity]string{
		reliantv1.ActingIdentity_ACTING_IDENTITY_APP:         "Acting as:  app (the Reliant GitHub App's bot)",
		reliantv1.ActingIdentity_ACTING_IDENTITY_OWNER:       "Acting as:  owner (the activation owner's own GitHub account)",
		reliantv1.ActingIdentity_ACTING_IDENTITY_UNSPECIFIED: "Acting as:  -",
	} {
		var out strings.Builder
		printTriggerDetail(&out, &reliantv1.Trigger{Name: "t", ActingIdentity: acting})
		assert.Contains(t, out.String(), want, acting.String())
	}
}

func TestTriggerCreateLeavesEnabledUnsetByDefault(t *testing.T) {
	cmd := newTriggerCreateCmd()
	flags := &triggerDefinitionFlags{
		name:         "nightly",
		projectID:    "project-a",
		daemon:       "daemon-a",
		daemonLister: fakeDaemonLister{{DaemonId: "daemon-a", Hostname: "laptop"}},
		message:      "Audit.",
		cron:         []string{"0 9 * * *"},
	}
	def, err := flags.definition(context.Background(), cmd, nil, false)
	require.NoError(t, err)
	assert.Nil(t, def.Enabled, "an unmentioned --disabled must leave enabled unset")

	flags.disabled = true
	def, err = flags.definition(context.Background(), cmd, nil, false)
	require.NoError(t, err)
	require.NotNil(t, def.Enabled)
	assert.False(t, *def.Enabled)
}

func TestTriggerDefinitionRequiresAPromptAndASchedule(t *testing.T) {
	cmd := newTriggerCreateCmd()

	noMessage := &triggerDefinitionFlags{name: "n", projectID: "p", daemon: "d", daemonLister: fakeDaemonLister{{DaemonId: "d"}}, cron: []string{"0 9 * * *"}}
	_, err := noMessage.definition(context.Background(), cmd, nil, false)
	assert.ErrorContains(t, err, "--message is required")

	noSchedule := &triggerDefinitionFlags{name: "n", projectID: "p", daemon: "d", daemonLister: fakeDaemonLister{{DaemonId: "d"}}, message: "go"}
	_, err = noSchedule.definition(context.Background(), cmd, nil, false)
	assert.ErrorContains(t, err, "--cron or --interval")
}

// The name falls back to the workflow, so `--workflow x --cron ...` needs no
// --name; with neither there is nothing to call the trigger.
func TestTriggerDefinitionNameFallsBackToTheWorkflow(t *testing.T) {
	cmd := newTriggerCreateCmd()

	flags := &triggerDefinitionFlags{
		projectID: "p", daemon: "d", daemonLister: fakeDaemonLister{{DaemonId: "d"}}, message: "go", cron: []string{"0 9 * * *"}, workflow: "builtin://agent",
	}
	def, err := flags.definition(context.Background(), cmd, nil, false)
	require.NoError(t, err)
	assert.Equal(t, "builtin://agent", def.GetName())

	flags.workflow = ""
	_, err = flags.definition(context.Background(), cmd, nil, false)
	assert.ErrorContains(t, err, "--name is required")
}

// An update without --name keeps the trigger's name: falling back to the
// workflow (create's default) renamed "PR pipeline · pr-review · by hand" to
// "pr-review", and the runbook's next `trigger fire <name>` found nothing.
func TestTriggerUpdateKeepsTheNameAndProjectUnlessGiven(t *testing.T) {
	existing := &reliantv1.Trigger{Name: "PR pipeline · pr-review · by hand", ProjectId: "proj-1"}
	newFlags := func() *triggerDefinitionFlags {
		return &triggerDefinitionFlags{
			daemon: "d", daemonLister: fakeDaemonLister{{DaemonId: "d"}}, message: "go", cron: []string{"0 9 * * *"}, workflow: "pr-review",
		}
	}

	flags := newFlags()
	flags.keepIdentityOf(existing)
	def, err := flags.definition(context.Background(), newTriggerUpdateCmd(), nil, true)
	require.NoError(t, err)
	assert.Equal(t, "PR pipeline · pr-review · by hand", def.GetName())
	assert.Equal(t, "proj-1", def.GetProjectId())

	flags = newFlags()
	flags.name, flags.projectID = "renamed", "proj-2"
	flags.keepIdentityOf(existing)
	def, err = flags.definition(context.Background(), newTriggerUpdateCmd(), nil, true)
	require.NoError(t, err)
	assert.Equal(t, "renamed", def.GetName(), "--name still renames")
	assert.Equal(t, "proj-2", def.GetProjectId(), "--project-id still moves it")
}

func TestTriggerCommandTreeIsRegistered(t *testing.T) {
	cmd := newTriggerCmd()
	var names []string
	for _, sub := range cmd.Commands() {
		names = append(names, sub.Name())
	}
	for _, want := range []string{
		"create", "list", "get", "update", "enable", "disable", "delete", "fire", "events", "activate", "deactivate",
	} {
		assert.Contains(t, names, want)
	}
}

type fakeDaemonLister []*reliantv1.DaemonInfo

func (l fakeDaemonLister) ListDaemons(
	_ context.Context,
	_ *connect.Request[reliantv1.ListDaemonsRequest],
) (*connect.Response[reliantv1.ListDaemonsResponse], error) {
	return connect.NewResponse(&reliantv1.ListDaemonsResponse{Daemons: l}), nil
}

func TestTriggerDefinitionRequiresADaemon(t *testing.T) {
	flags := &triggerDefinitionFlags{name: "n", projectID: "p", message: "go", cron: []string{"0 9 * * *"}}
	_, err := flags.definition(context.Background(), newTriggerCreateCmd(), nil, false)
	assert.ErrorContains(t, err, "--daemon is required")
}

func TestTriggerDefinitionCarriesTheResolvedDaemon(t *testing.T) {
	flags := &triggerDefinitionFlags{
		name: "n", projectID: "p", message: "go", cron: []string{"0 9 * * *"},
		daemon:       "laptop",
		daemonLister: fakeDaemonLister{{DaemonId: "daemon-1", Hostname: "laptop"}, {DaemonId: "daemon-2", Hostname: "cloud"}},
	}
	def, err := flags.definition(context.Background(), newTriggerCreateCmd(), nil, false)
	require.NoError(t, err)
	assert.Equal(t, "daemon-1", def.GetDaemonId(), "a hostname resolves to its daemon id")
}

func TestResolveTriggerDaemon(t *testing.T) {
	lister := fakeDaemonLister{
		{DaemonId: "daemon-1", Hostname: "laptop", DaemonType: "self_hosted"},
		{DaemonId: "daemon-2", Hostname: "shared", DaemonType: "self_hosted"},
		{DaemonId: "daemon-3", Hostname: "shared", DaemonType: "managed"},
	}
	ctx := context.Background()

	got, err := ResolveTriggerDaemon(ctx, lister, "daemon-2")
	require.NoError(t, err)
	assert.Equal(t, "daemon-2", got, "an exact id wins")

	got, err = ResolveTriggerDaemon(ctx, lister, "laptop")
	require.NoError(t, err)
	assert.Equal(t, "daemon-1", got)

	_, err = ResolveTriggerDaemon(ctx, lister, "shared")
	require.Error(t, err)
	assert.ErrorContains(t, err, "matches 2 daemons")
	assert.ErrorContains(t, err, "daemon-2")
	assert.ErrorContains(t, err, "daemon-3")

	_, err = ResolveTriggerDaemon(ctx, lister, "nope")
	assert.ErrorContains(t, err, "no daemon with id or hostname")
	// TL-59: a value that names no machine lists the ones there are.
	assert.ErrorContains(t, err, "your machines:")
	assert.ErrorContains(t, err, "daemon-1  laptop")
}

// An agent's shell runs as the user with the user's CLI login, so the commands
// that start an automation running refuse to run from it: enabling is done in
// the app. Pausing stays open.
func TestTriggerCommandsThatEnableRefuseFromAnAgentShell(t *testing.T) {
	t.Setenv(daemonpolicy.AgentShellEnv, "1")

	for _, cmd := range []*cobra.Command{newTriggerCreateCmd(), newTriggerUpdateCmd(), newTriggerEnableCmd(), newTriggerActivateCmd()} {
		require.NotNil(t, cmd.PreRunE, cmd.Name())
		err := cmd.PreRunE(cmd, nil)
		require.ErrorIs(t, err, errAgentCannotEnable, cmd.Name())
		assert.Contains(t, err.Error(), "turn it on in the app")
		// update is refused too, so the message names its tool, and says who
		// cannot load these tools (a sub-agent) and where it turns instead.
		assert.Contains(t, err.Error(), "update_trigger_activation")
		assert.Contains(t, err.Error(), "orchestrator permission tier")
		assert.Contains(t, err.Error(), "parent agent")
	}
	for _, cmd := range []*cobra.Command{newTriggerDisableCmd(), newTriggerListCmd(), newTriggerGetCmd(), newTriggerDeleteCmd(), newTriggerDeactivateCmd()} {
		assert.Nil(t, cmd.PreRunE, "%s stays available to an agent", cmd.Name())
	}

	t.Setenv(daemonpolicy.AgentShellEnv, "")
	assert.NoError(t, newTriggerCreateCmd().PreRunE(nil, nil), "a person's terminal is unaffected")
}
