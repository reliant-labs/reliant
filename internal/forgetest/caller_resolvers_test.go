package forgetest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The functions that read the authenticated caller off the request context,
// each marked //forge:resolves-caller so the pinned forge's unscoped_auth
// audit counts a handler that calls one as resolving its caller. reliant
// reads the caller through these, not forge's middleware.GetUser, so without
// the markers the audit reports every authenticated rpc as unscoped.
var wantCallerResolvers = []string{
	"github.com/reliant-labs/reliant/internal/auth.GetCredentialOrgFromContext",
	"github.com/reliant-labs/reliant/internal/auth.GetDaemonIDFromContext",
	"github.com/reliant-labs/reliant/internal/auth.GetDaemonOrgIDFromContext",
	"github.com/reliant-labs/reliant/internal/auth.GetUserEmailFromContext",
	"github.com/reliant-labs/reliant/internal/auth.GetUserIDFromContext",
	"github.com/reliant-labs/reliant/internal/auth.MachineTokenFromContext",
	"github.com/reliant-labs/reliant/internal/auth.MustGetUserID",
	"github.com/reliant-labs/reliant/internal/connectionrpc.Caller",
	"github.com/reliant-labs/reliant/internal/daemoncmd.UserID",
}

// The authenticated rpcs whose handlers are stubs: each answers
// CodeUnimplemented and touches no data, so the audit lists it under
// unimplemented_rpcs instead of judging it (forge #2431). They are
// deliberately not marked forge:auth-unscoped-ok, because a marker on a stub
// would stay when someone implements the rpc and hide a real gap.
// Implementing one takes it off the audit's stub list, so this test fails
// until it is taken off this one too, and from then on the audit judges it.
var stubRPCs = []string{
	"ConnectionService/DecideConnectionGrantRequest",
	"ConnectionService/GrantConnection",
	"ConnectionService/ListConnectionGrantRequests",
	"ConnectionService/ListConnectionGrants",
	"ConnectionService/PreviewWorkflowDigest",
	"ConnectionService/RequestConnectionGrant",
	"ConnectionService/RevokeConnectionGrant",
	"ConnectionService/SetAttendedAgentAccess",
	"PlanService/ListPlansByProject",
	"SettingsService/DeleteGlobalSkill",
	"SettingsService/GetInstalledSkillDefinition",
	"SettingsService/InstallSkill",
	"SettingsService/ListInstalledSkills",
	"SettingsService/ListRecommendedSkills",
	"SettingsService/SetSkillEnabled",
	"SettingsService/TrackOnboardingEvent",
	"TaskService/AddTaskDependency",
	"TaskService/ListReadyTasks",
	"TaskService/RemoveTaskDependency",
	"ToolsDaemonService/ConnectGateway",
	"ToolsDaemonService/ReportToolResult",
}

// The pinned forge's audit, run over this repository, recognizes exactly the
// declared caller resolvers and clears every implemented authenticated rpc
// that calls one. Removing a marker drops its resolver from the set and
// unscopes every handler that reads the caller only through it, so this
// fails.
func TestUnscopedAuthAuditRecognisesTheCallerResolvers(t *testing.T) {
	forge := Pinned(t) // forge's audit is a subprocess over the whole module: slow.
	t.Setenv("FORGE_LEDGER", "machine")
	t.Setenv("FORGE_LEDGER_HOME", t.TempDir())
	root, err := filepath.Abs("../..")
	require.NoError(t, err)

	cmd := forge.Command(t.Context(), "project", "audit", "--json")
	cmd.Dir = root
	// The audit exits non-zero only for a category at ERROR; unscoped_auth
	// warns here (no forge:owner table), and other categories are not this
	// test's business, so read the document either way.
	out, _ := cmd.Output()
	var audit struct {
		Categories struct {
			UnscopedAuth struct {
				Details struct {
					CallerResolverMarker string     `json:"caller_resolver_marker"`
					CallerResolvers      []string   `json:"caller_resolvers"`
					AuthenticatedRPCs    int        `json:"authenticated_rpcs"`
					ScopedRPCs           int        `json:"scoped_rpcs"`
					UnscopedRPCs         []auditRPC `json:"unscoped_rpcs"`
					UnimplementedRPCs    []auditRPC `json:"unimplemented_rpcs"`
				} `json:"details"`
			} `json:"unscoped_auth"`
		} `json:"categories"`
	}
	require.NoError(t, json.Unmarshal(out, &audit), "forge project audit --json: %s", out)
	got := audit.Categories.UnscopedAuth.Details

	require.Equal(t, "forge:resolves-caller", got.CallerResolverMarker)
	assert.ElementsMatch(t, wantCallerResolvers, got.CallerResolvers,
		"the audit's caller resolvers are the //forge:resolves-caller declarations")

	require.Positive(t, got.AuthenticatedRPCs)
	scaffold := scaffoldStubRPCs(t, root)
	for _, rpc := range got.UnscopedRPCs {
		if scaffold[rpc.String()] {
			continue
		}
		assert.Fail(t, "an implemented authenticated rpc resolves no caller",
			"%s: scope it with one of the caller resolvers, or say why it is global with // forge:auth-unscoped-ok: <reason>", rpc)
	}
	var stubs []string
	for _, rpc := range got.UnimplementedRPCs {
		if scaffold[rpc.String()] {
			continue
		}
		stubs = append(stubs, rpc.String())
	}
	assert.ElementsMatch(t, stubRPCs, stubs,
		"the stubs the audit does not judge are exactly the known ones")
	// The audit still judges everything else: without the resolvers it
	// would count none of these as scoped.
	assert.GreaterOrEqual(t, got.ScopedRPCs, got.AuthenticatedRPCs-len(stubRPCs)-len(scaffold)-4, // the four acknowledged CatalogService rpcs
		"every authenticated rpc but the stubs and the acknowledged global ones resolves its caller")
}

// unwiredStubRE is the marker forge stamps on every scaffolded handler stub.
var unwiredStubRE = regexp.MustCompile(`(?m)^// forge:gen unwired-stub symbol=(\w+)\.(\w+)$`)

// scaffoldStubRPCs is every rpc whose handler is still forge's scaffold stub:
// the unwired-stub marker over a body answering svcerr.ScaffoldStub, which is
// CodeUnimplemented on the wire and touches no data. The pinned forge's audit
// does not recognize that body as unimplemented and reports it unscoped (fixed
// in forge #3140); a newer one lists it under unimplemented_rpcs. Either way it
// is a stub, so it is held to neither list. Implementing it removes the marker,
// and from then on the audit judges it.
func scaffoldStubRPCs(t *testing.T, root string) map[string]bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(root, "internal", "handlers", "*", "rpc_*.go"))
	require.NoError(t, err)
	out := map[string]bool{}
	for _, f := range files {
		src, err := os.ReadFile(f)
		require.NoError(t, err)
		if !strings.Contains(string(src), "svcerr.ScaffoldStub(") {
			continue
		}
		for _, m := range unwiredStubRE.FindAllStringSubmatch(string(src), -1) {
			// gtm.CheckClaims is GtmService/CheckClaims, and
			// engine_run.StartRun is EngineRunService/StartRun.
			var svc strings.Builder
			for _, part := range strings.Split(m[1], "_") {
				if part != "" {
					svc.WriteString(strings.ToUpper(part[:1]) + part[1:])
				}
			}
			out[svc.String()+"Service/"+m[2]] = true
		}
	}
	return out
}

// auditRPC is one rpc in the audit's unscoped_auth details.
type auditRPC struct {
	Service string `json:"service"`
	Method  string `json:"method"`
}

func (r auditRPC) String() string { return fmt.Sprintf("%s/%s", r.Service, r.Method) }
