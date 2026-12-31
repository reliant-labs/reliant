package engine_workflow_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/featuregate"
	engine_workflow "github.com/reliant-labs/reliant/internal/handlers/engine_workflow"
	"github.com/reliant-labs/reliant/internal/workflowcatalog"
)

// actingOrg is the fake org resolver: the caller acts in org-acme.
type actingOrg struct{}

func (actingOrg) ActingOrg(context.Context, string, string) (string, error) { return "org-acme", nil }

// allowEngine grants Reliant Engine to org-acme alone.
func allowEngine() *featuregate.MockGate {
	return &featuregate.MockGate{AllowedFunc: func(_ context.Context, f featuregate.Feature, _, org string) (bool, error) {
		return f == featuregate.Engine && org == "org-acme", nil
	}}
}

func newService(t *testing.T, catalog *workflowcatalog.MockService) *engine_workflow.Service {
	t.Helper()
	return engine_workflow.NewTestEngineWorkflow(t, engine_workflow.WithEngineWorkflowDeps(engine_workflow.Deps{
		Logger: slog.Default(), Config: &config.Config{},
		Catalog: catalog, Gate: allowEngine(), Orgs: actingOrg{},
	}))
}

// Every rpc is refused for an org without Reliant Engine, before the
// catalog is asked anything.
func TestEveryRPCRefusesAnOrgWithoutEngine(t *testing.T) {
	svc := engine_workflow.NewTestEngineWorkflow(t, engine_workflow.WithEngineWorkflowDeps(engine_workflow.Deps{
		Logger: slog.Default(), Config: &config.Config{},
		Catalog: &workflowcatalog.MockService{}, Gate: featuregate.DenyAll(), Orgs: actingOrg{},
	}))
	ctx := engine_workflow.AuthedContext(t)
	bundle := &pb.WorkflowBundle{}
	errs := []error{}
	_, err := svc.PublishWorkflow(ctx, connect.NewRequest(&pb.PublishWorkflowRequest{Bundle: bundle}))
	errs = append(errs, err)
	_, err = svc.ListWorkflows(ctx, connect.NewRequest(&pb.ListWorkflowsRequest{}))
	errs = append(errs, err)
	_, err = svc.GetWorkflow(ctx, connect.NewRequest(&pb.GetWorkflowRequest{Name: "triage"}))
	errs = append(errs, err)
	_, err = svc.ValidateWorkflow(ctx, connect.NewRequest(&pb.ValidateWorkflowRequest{Bundle: bundle}))
	errs = append(errs, err)
	_, err = svc.DeprecateWorkflowVersion(ctx, connect.NewRequest(&pb.DeprecateWorkflowVersionRequest{Name: "triage", Version: 1}))
	errs = append(errs, err)
	_, err = svc.PromoteWorkflowVersion(ctx, connect.NewRequest(&pb.PromoteWorkflowVersionRequest{Name: "triage", Version: 1, Label: "prod"}))
	errs = append(errs, err)
	for i, err := range errs {
		if connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Errorf("rpc %d = %v, want PermissionDenied", i, err)
		}
		if reason, _ := svcerr.ReasonOf(err); reason != errreason.EngineNotEnabled {
			t.Errorf("rpc %d reason %q, want %q", i, reason, errreason.EngineNotEnabled)
		}
	}
	// With no gate or org resolver at all, the same.
	bare := engine_workflow.NewTestEngineWorkflow(t, engine_workflow.WithEngineWorkflowDeps(engine_workflow.Deps{Logger: slog.Default(), Config: &config.Config{}, Catalog: &workflowcatalog.MockService{}}))
	if _, err := bare.ListWorkflows(ctx, connect.NewRequest(&pb.ListWorkflowsRequest{})); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Errorf("no gate: %v, want PermissionDenied", err)
	}
}

func TestRequestsAreValidated(t *testing.T) {
	svc := newService(t, &workflowcatalog.MockService{})
	_, err := svc.GetWorkflow(engine_workflow.AuthedContext(t), connect.NewRequest(&pb.GetWorkflowRequest{}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("GetWorkflow with no name = %v, want InvalidArgument", err)
	}
}

var version = &core.PublishedWorkflowVersion{
	ID: "ver-1", OrgID: "org", Name: "triage", Version: 3, BundleHash: "h",
	MachineRequirements: []string{"node `x` runs a shell command"}, CreatedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
}

// Every rpc acts as the caller: the catalog is handed the authenticated
// user and the org it acts in (an app key's own), never one from the request.
func TestPublishWorkflowPassesTheCallerAndTheBundle(t *testing.T) {
	var got workflowcatalog.PublishRequest
	var gotUser string
	catalog := &workflowcatalog.MockService{
		PublishFunc: func(_ context.Context, userID string, req workflowcatalog.PublishRequest) (*workflowcatalog.PublishResult, error) {
			gotUser, got = userID, req
			return &workflowcatalog.PublishResult{Version: version, Created: true, Labels: []string{"prod"}}, nil
		},
	}
	key := "k1"
	v := int32(3)
	resp, err := newService(t, catalog).PublishWorkflow(engine_workflow.AuthedContext(t), connect.NewRequest(&pb.PublishWorkflowRequest{
		Name: "triage", IdempotencyKey: &key, Version: &v, Promote: []string{"prod"},
		Bundle: &pb.WorkflowBundle{
			Workflows: []*pb.WorkflowFile{{Path: "triage.yaml", Content: "name: triage"}},
			Presets:   []*pb.WorkflowFile{{Path: "p.yaml", Content: "name: p"}},
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if gotUser != "test-user" || got.OrgID != "org-acme" || got.IdempotencyKey != "k1" || got.Version != 3 ||
		len(got.Bundle.Workflows) != 1 || string(got.Bundle.Presets[0].Content) != "name: p" {
		t.Fatalf("catalog got user %q, %+v", gotUser, got)
	}
	out := resp.Msg.GetVersion()
	if !resp.Msg.GetCreated() || out.GetVersion() != 3 || out.GetVersionId() != "ver-1" || out.GetLabels()[0] != "prod" ||
		len(out.GetRequiresMachine()) != 1 || out.GetCreateTime() == nil {
		t.Fatalf("response %+v", resp.Msg)
	}
}

func TestPublishWorkflowKeepsTheCatalogsRefusal(t *testing.T) {
	catalog := &workflowcatalog.MockService{
		PublishFunc: func(context.Context, string, workflowcatalog.PublishRequest) (*workflowcatalog.PublishResult, error) {
			return nil, svcerr.WithReason(svcerr.AlreadyExists("v3 exists"), workflowcatalog.ReasonVersionExists)
		},
	}
	_, err := newService(t, catalog).PublishWorkflow(engine_workflow.AuthedContext(t), connect.NewRequest(&pb.PublishWorkflowRequest{Bundle: &pb.WorkflowBundle{}}))
	if connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatalf("err = %v, want AlreadyExists", err)
	}
}

func TestGetWorkflowSelectors(t *testing.T) {
	var refs []string
	catalog := &workflowcatalog.MockService{
		GetFunc: func(_ context.Context, _, org, ref string) (*workflowcatalog.VersionDetail, error) {
			refs = append(refs, ref)
			return &workflowcatalog.VersionDetail{Version: version, LatestVersion: 4, Bundle: workflowcatalog.Bundle{
				Workflows: []workflowcatalog.File{{Path: "triage.yaml", Content: []byte("name: triage")}},
			}}, nil
		},
	}
	svc := newService(t, catalog)
	ctx := engine_workflow.AuthedContext(t)
	for _, req := range []*pb.GetWorkflowRequest{
		{Name: "triage"},
		{Name: "triage", Selector: &pb.GetWorkflowRequest_Version{Version: 3}},
		{Name: "triage", Selector: &pb.GetWorkflowRequest_Label{Label: "prod"}},
	} {
		resp, err := svc.GetWorkflow(ctx, connect.NewRequest(req))
		if err != nil {
			t.Fatal(err)
		}
		if resp.Msg.GetLatestVersion() != 4 || resp.Msg.GetBundle().GetWorkflows()[0].GetContent() != "name: triage" {
			t.Fatalf("response %+v", resp.Msg)
		}
	}
	want := []string{"triage", "triage@v3", "triage@prod"}
	for i := range want {
		if refs[i] != want[i] {
			t.Fatalf("refs %v, want %v", refs, want)
		}
	}
}

func TestListWorkflows(t *testing.T) {
	catalog := &workflowcatalog.MockService{
		ListFunc: func(_ context.Context, _, _, token string, size int) ([]*workflowcatalog.WorkflowSummary, string, error) {
			if token != "a" || size != 10 {
				t.Errorf("token %q size %d", token, size)
			}
			return []*workflowcatalog.WorkflowSummary{{
				Workflow: &core.PublishedWorkflow{Name: "triage", LatestVersion: 4},
				Newest:   version,
				Labels:   []*core.PublishedWorkflowLabel{{Label: "prod", Version: 3}, {Label: "canary", Version: 4}},
			}}, "triage", nil
		},
	}
	resp, err := newService(t, catalog).ListWorkflows(engine_workflow.AuthedContext(t), connect.NewRequest(&pb.ListWorkflowsRequest{PageToken: "a", PageSize: 10}))
	if err != nil {
		t.Fatal(err)
	}
	w := resp.Msg.GetWorkflows()[0]
	if resp.Msg.GetNextPageToken() != "triage" || w.GetLabels()["canary"] != 4 || w.GetCurrent().GetVersion() != 3 ||
		len(w.GetCurrent().GetLabels()) != 1 || w.GetCurrent().GetLabels()[0] != "prod" {
		t.Fatalf("response %+v", resp.Msg)
	}
}

func TestValidateWorkflowReportsProblemsAsAnswer(t *testing.T) {
	catalog := &workflowcatalog.MockService{
		ValidateFunc: func(context.Context, string, string, string, workflowcatalog.Bundle) (*workflowcatalog.Validation, error) {
			return &workflowcatalog.Validation{Problems: []string{"bad"}}, nil
		},
	}
	resp, err := newService(t, catalog).ValidateWorkflow(engine_workflow.AuthedContext(t), connect.NewRequest(&pb.ValidateWorkflowRequest{Bundle: &pb.WorkflowBundle{}}))
	if err != nil || resp.Msg.GetValid() || resp.Msg.GetProblems()[0] != "bad" {
		t.Fatalf("ValidateWorkflow = %+v, %v", resp, err)
	}
}

func TestDeprecateAndPromote(t *testing.T) {
	deprecated := *version
	now := time.Now()
	deprecated.DeprecatedAt, deprecated.DeprecationReason = &now, "bad"
	catalog := &workflowcatalog.MockService{
		DeprecateFunc: func(_ context.Context, _, _, name string, v int, reason string) (*core.PublishedWorkflowVersion, error) {
			if name != "triage" || v != 3 || reason != "bad" {
				t.Errorf("Deprecate(%s, %d, %s)", name, v, reason)
			}
			return &deprecated, nil
		},
		PromoteFunc: func(_ context.Context, _, _, name string, v int, label string) (int, error) {
			if name != "triage" || v != 3 || label != "prod" {
				t.Errorf("Promote(%s, %d, %s)", name, v, label)
			}
			return 2, nil
		},
		GetFunc: func(_ context.Context, _, _, ref string) (*workflowcatalog.VersionDetail, error) {
			if ref != "triage@v3" {
				t.Errorf("Get(%s)", ref)
			}
			return &workflowcatalog.VersionDetail{Version: version, Labels: []string{"prod"}}, nil
		},
	}
	svc := newService(t, catalog)
	ctx := engine_workflow.AuthedContext(t)
	d, err := svc.DeprecateWorkflowVersion(ctx, connect.NewRequest(&pb.DeprecateWorkflowVersionRequest{Name: "triage", Version: 3, Reason: "bad"}))
	if err != nil || !d.Msg.GetVersion().GetDeprecated() || d.Msg.GetVersion().GetDeprecateTime() == nil {
		t.Fatalf("Deprecate = %+v, %v", d, err)
	}
	p, err := svc.PromoteWorkflowVersion(ctx, connect.NewRequest(&pb.PromoteWorkflowVersionRequest{Name: "triage", Version: 3, Label: "prod"}))
	if err != nil || p.Msg.GetPreviousVersion() != 2 || p.Msg.GetVersion().GetLabels()[0] != "prod" {
		t.Fatalf("Promote = %+v, %v", p, err)
	}
}
