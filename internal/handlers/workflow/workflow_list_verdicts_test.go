package workflow

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectaccess"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/workflowcatalog"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
)

const (
	listVerdictRoot  = "name: root\nentry: [helper]\nnodes:\n  - {id: helper, type: workflow, ref: helper}\n"
	listVerdictValid = "name: helper\nentry: [ok]\nnodes:\n  - id: ok\n    type: approval\n    args: {title: ok}\n"
	// Parses, but its condition is not CEL.
	listVerdictBroken = "name: helper\nentry: [ok]\nnodes:\n  - id: ok\n    type: approval\n    args: {title: ok}\n    condition: \"nodes.a.output ===\"\n"
)

// listVerdictDrafts is each user's saved workflows.
type listVerdictDrafts map[string][]*db.WorkflowDraft

func savedWorkflow(slug, definition string) *db.WorkflowDraft {
	return &db.WorkflowDraft{ID: slug, Name: slug, Slug: slug, Definition: definition, Status: db.WorkflowDraftStatusComplete, Version: 1}
}

func (d listVerdictDrafts) deps(logger *slog.Logger) Deps {
	return Deps{
		Logger: logger,
		Config: config.Defaults(),
		Repo: &MockRepository{
			ListVisibilityOverridesFunc: func(context.Context, string, int32) (map[string]bool, error) { return nil, nil },
			ListHiddenItemDefaultsFunc:  func(context.Context, int32) ([]string, error) { return nil, nil },
			GetProjectWorkflowsJSONFunc: func(context.Context, string) (*string, error) { return nil, nil },
		},
		Drafts: &MockDrafts{ListWorkflowDraftsByUserFunc: func(_ context.Context, userID string) ([]*db.WorkflowDraft, error) {
			return d[userID], nil
		}},
		Projects: &projectaccess.MockService{GetProjectWithUserCheckFunc: func(_ context.Context, id, userID string) (*core.Project, error) {
			return &core.Project{ID: id, UserID: userID}, nil
		}},
		Triggers:    &MockTriggers{},
		ProjectRows: &MockProjectReader{},
		Pools:       &MockPools{},
	}
}

func (d listVerdictDrafts) service(t *testing.T) *Service {
	return NewTestWorkflow(t, WithWorkflowDeps(d.deps(testkit.Logger(t))))
}

// listRoot lists userID's workflows and returns "root" as the library shows
// it, and whether a chat may pick it.
func listRoot(t *testing.T, svc *Service, userID string) (root *reliantv1.WorkflowListItem, usable bool) {
	t.Helper()
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, userID)
	find := func(hidden bool) *reliantv1.WorkflowListItem {
		resp, err := svc.ListWorkflows(ctx, connect.NewRequest(&reliantv1.ListWorkflowsRequest{ProjectId: "project", IncludeHidden: proto.Bool(hidden)}))
		require.NoError(t, err)
		for _, wf := range resp.Msg.GetWorkflows() {
			if wf.GetFilename() == "root" {
				return wf
			}
		}
		return nil
	}
	root = find(true)
	require.NotNil(t, root, "the library lists every workflow")
	return root, find(false) != nil
}

// listedErrors is the item's findings that are not warnings.
func listedErrors(item *reliantv1.WorkflowListItem) []string {
	var out []string
	for _, e := range item.GetValidationErrors() {
		if !strings.HasPrefix(e.GetType(), "warning:") {
			out = append(out, e.GetMessage())
		}
	}
	return out
}

// A listing reuses a workflow's findings only while the workflow and what it
// refs are unchanged: every change to the ref shows in the next listing.
func TestListWorkflows_FindingsFollowTheRefs(t *testing.T) {
	user := uuid.NewString()
	helper := savedWorkflow("helper", listVerdictValid)
	drafts := listVerdictDrafts{user: {savedWorkflow("root", listVerdictRoot), helper}}
	svc := drafts.service(t)

	expect := func(when string, wantUsable bool) {
		t.Helper()
		for range 2 {
			root, usable := listRoot(t, svc, user)
			require.Equal(t, wantUsable, usable, when)
			require.Equal(t, wantUsable, len(listedErrors(root)) == 0, when)
		}
	}
	expect("a valid ref", true)
	helper.Definition = listVerdictBroken
	expect("the ref was broken", false)
	helper.Definition = listVerdictValid
	expect("the ref was fixed", true)
	helper.Status = db.WorkflowDraftStatusDraft
	expect("the ref is a draft again", false)
	helper.Status = db.WorkflowDraftStatusComplete
	expect("the ref is complete again", true)
}

// The same definition, with a ref that names each person's own workflow: one
// person's findings are never listed for the other.
func TestListWorkflows_FindingsAreEachUsersOwn(t *testing.T) {
	valid, broken := uuid.NewString(), uuid.NewString()
	svc := listVerdictDrafts{
		valid:  {savedWorkflow("root", listVerdictRoot), savedWorkflow("helper", listVerdictValid)},
		broken: {savedWorkflow("root", listVerdictRoot), savedWorkflow("helper", listVerdictBroken)},
	}.service(t)
	for range 2 {
		_, usable := listRoot(t, svc, valid)
		require.True(t, usable)
		root, usable := listRoot(t, svc, broken)
		require.False(t, usable)
		require.NotEmpty(t, listedErrors(root))
	}
}

// A listing shows the findings a save would: first computed and reused.
func TestValidateSavedWorkflow_MatchesValidateWorkflowDefinition(t *testing.T) {
	user := uuid.NewString()
	for name, definition := range map[string]string{
		"valid ref":    listVerdictRoot,
		"broken":       listVerdictBroken,
		"unknown node": "name: bad\nentry: [x]\nnodes:\n  - {id: x, type: not_a_real_node}\n",
		"refs itself":  "name: loop\nentry: [me]\nnodes:\n  - {id: me, type: workflow, ref: loop}\n",
		"not YAML":     "name: [",
	} {
		t.Run(name, func(t *testing.T) {
			drafts := &MockDrafts{ListWorkflowDraftsByUserFunc: func(context.Context, string) ([]*db.WorkflowDraft, error) {
				return []*db.WorkflowDraft{savedWorkflow("helper", listVerdictValid)}, nil
			}}
			ctx := context.Background()
			catalog := workflowcatalog.Load(ctx, workflowcatalog.NewReads(drafts, &MockRepository{}), user, "")
			loader := func(self *reliantv1.Workflow) v2.WorkflowLoader {
				return resolvingToSelf(self, workflowsource.DraftLoader(ctx, catalog, user, nil))
			}
			want := validateWorkflowDefinitionWith([]byte(definition), loader)
			for range 2 {
				got, err := validateSavedWorkflow(ctx, user, []byte(definition), loader)
				require.NoError(t, err)
				require.Equal(t, want.valid(), got.valid())
				wantFindings, gotFindings := want.protoErrors(true), got.protoErrors(true)
				require.Len(t, gotFindings, len(wantFindings))
				for i := range wantFindings {
					require.True(t, proto.Equal(wantFindings[i], gotFindings[i]), "got %v\nwant %v", gotFindings[i], wantFindings[i])
				}
			}
		})
	}
}

// BenchmarkListWorkflows is the library's listing for an account the size of
// the largest one in prod (31 saved workflows, 453 kB; 2026-12-23), stood in
// for by the smallest builtins that add up to that. "first" is a listing with
// nothing kept: after a restart. "unchanged" is every later one.
func BenchmarkListWorkflows(b *testing.B) {
	const accountBytes = 453_000
	entries, err := builtin.BuiltinWorkflowsFS.ReadDir(".")
	require.NoError(b, err)
	var definitions []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".yaml") {
			data, err := builtin.BuiltinWorkflowsFS.ReadFile(entry.Name())
			require.NoError(b, err)
			definitions = append(definitions, string(data))
		}
	}
	slices.SortFunc(definitions, func(a, b string) int { return len(a) - len(b) })
	var saved []*db.WorkflowDraft
	total := 0
	for i, definition := range definitions {
		if total+len(definition) > accountBytes {
			break
		}
		total += len(definition)
		saved = append(saved, savedWorkflow(fmt.Sprintf("saved-%d", i), definition))
	}
	b.Logf("%d workflows, %d bytes", len(saved), total)

	drafts := listVerdictDrafts{}
	svc, err := New(drafts.deps(slog.New(slog.DiscardHandler)))
	require.NoError(b, err)
	list := func(userID string) {
		drafts[userID] = saved
		ctx := context.WithValue(context.Background(), auth.UserIDContextKey, userID)
		_, err := svc.ListWorkflows(ctx, connect.NewRequest(&reliantv1.ListWorkflowsRequest{ProjectId: "project", IncludeHidden: proto.Bool(true)}))
		require.NoError(b, err)
	}
	list(uuid.NewString()) // parses the builtins, once per process
	b.Run("first", func(b *testing.B) {
		for b.Loop() {
			list(uuid.NewString()) // a new user has nothing kept
		}
	})
	b.Run("unchanged", func(b *testing.B) {
		user := uuid.NewString()
		list(user)
		for b.Loop() {
			list(user)
		}
	})
}
