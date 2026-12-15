// Copyright (c) 2026 Reliant Labs

package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
)

// The fake control plane of the Engine end-to-end test (engine_e2e_test.go):
// one httptest server speaking control-plane's JSON wire for
// AccessTokenInternalService and EngineMeteringInternalService, so the real
// accesstokenclient and controlplane adapters run against it exactly as they
// do against the real service. The paths are the vendored contract's
// (internal/controlplane/testdata); they are repeated here on purpose, so a
// rename on either side fails this test rather than passing silently.

const (
	engineE2EOrg        = "org-e2e"
	engineE2EAppUser    = "svc-user-1" // the app's service account
	engineE2ENodeCharge = 1_000_000    // USD nanos one node execution costs

	engineMeteringPath = "/controlplane.v1.EngineMeteringInternalService/"
)

// The e2e reads no wall clock: webhook deliveries are signed at
// engineE2EClock and verified against it, the usage read covers a fixed
// window around it, and every token the fake control plane mints expires at
// engineE2ETokenExpiry, far enough ahead that no real clock passes it.
var (
	engineE2EClock       = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	engineE2ETokenExpiry = time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
)

// engineNodeReport is one ReportNodeExecution request as control-plane
// received it.
type engineNodeReport struct {
	OrgID       string `json:"orgId"`
	RunID       string `json:"runId"`
	NodeID      string `json:"nodeId"`
	Attempt     string `json:"attempt"`
	NodeType    string `json:"nodeType"`
	WorkflowRef string `json:"workflowRef"`
	EndUserID   string `json:"endUserId"`
	EngineAppID string `json:"engineAppId"`
	ExecutedAt  string `json:"executedAt"`
}

type engineFakeCP struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	tokens   map[string]map[string]any // plaintext -> introspection JSON
	appKeyID string
	reports  []engineNodeReport
	reported map[string]bool // (run, node, attempt): control-plane's idempotency key
	unknown  []string
}

func newEngineFakeCP(t *testing.T) *engineFakeCP {
	t.Helper()
	cp := &engineFakeCP{t: t, tokens: map[string]map[string]any{}, reported: map[string]bool{}}
	cp.srv = httptest.NewServer(http.HandlerFunc(cp.serve))
	t.Cleanup(cp.srv.Close)
	return cp
}

func (cp *engineFakeCP) URL() string { return cp.srv.URL }

// mintAppKey is an app key: a service account's `rlat_` key with the closed
// key-scope list (engine design §4.1).
func (cp *engineFakeCP) mintAppKey() string {
	cp.t.Helper()
	scopes := []fat.Scope{
		fat.ScopeRunsStart, fat.ScopeRunsRead, fat.ScopeRunsControl,
		fat.ScopeTriggersFire, fat.ScopeTriggersManage,
		fat.ScopeInboxRead, fat.ScopeInboxManage, fat.ScopeBillingRead,
	}
	token, id := cp.mint(scopes, "")
	cp.mu.Lock()
	cp.appKeyID = id
	cp.mu.Unlock()
	return token
}

// mint registers a live token acting as the app's service account, bound to
// endUserID when it is not "".
func (cp *engineFakeCP) mint(scopes []fat.Scope, endUserID string) (plaintext, tokenID string) {
	cp.t.Helper()
	m, err := fat.Mint()
	require.NoError(cp.t, err)
	names := make([]string, len(scopes))
	for i, s := range scopes {
		names[i] = string(s)
	}
	tokenID = "tok-" + m.DisplayPrefix
	out := map[string]any{
		"active": true, "tokenId": tokenID, "orgId": engineE2EOrg, "actingUserId": engineE2EAppUser,
		"scopes": names, "serviceAccount": true,
	}
	if endUserID != "" {
		out["endUserId"] = endUserID
		out["expiresAt"] = engineE2ETokenExpiry.Format(time.RFC3339)
	}
	cp.mu.Lock()
	cp.tokens[m.Plaintext] = out
	cp.mu.Unlock()
	return m.Plaintext, tokenID
}

// Reports are the ReportNodeExecution requests received, in arrival order,
// each (run, node, attempt) once.
func (cp *engineFakeCP) Reports() []engineNodeReport {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	return append([]engineNodeReport(nil), cp.reports...)
}

// Unknown is every path control-plane was asked that this fake does not
// speak.
func (cp *engineFakeCP) Unknown() []string {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	return append([]string(nil), cp.unknown...)
}

func (cp *engineFakeCP) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	reply := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	fail := func(status int, code, msg string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": msg})
	}
	if strings.TrimSpace(r.Header.Get("Authorization")) == "" {
		fail(http.StatusUnauthorized, "unauthenticated", "internal-service bearer required")
		return
	}
	path := r.URL.Path
	switch {
	case strings.HasPrefix(path, accesstokenclient.ServicePath):
		cp.accessToken(strings.TrimPrefix(path, accesstokenclient.ServicePath), body, reply, fail)
	case strings.HasPrefix(path, engineMeteringPath):
		cp.metering(strings.TrimPrefix(path, engineMeteringPath), body, reply, fail)
	default:
		cp.unexpected(path)
		fail(http.StatusNotFound, "unimplemented", "no such service in the fake control plane")
	}
}

func (cp *engineFakeCP) unexpected(path string) {
	cp.mu.Lock()
	cp.unknown = append(cp.unknown, path)
	cp.mu.Unlock()
}

func (cp *engineFakeCP) accessToken(method string, body []byte, reply func(any), fail func(int, string, string)) {
	switch method {
	case "Introspect":
		var in struct {
			Token string `json:"token"`
		}
		_ = json.Unmarshal(body, &in)
		cp.mu.Lock()
		out, ok := cp.tokens[in.Token]
		cp.mu.Unlock()
		if !ok {
			reply(map[string]any{"active": false})
			return
		}
		reply(out)
	case "ResolveOrgMembership":
		var in struct {
			UserID string `json:"userId"`
			OrgID  string `json:"orgId"`
		}
		_ = json.Unmarshal(body, &in)
		if in.UserID == engineE2EAppUser && (in.OrgID == "" || in.OrgID == engineE2EOrg) {
			reply(map[string]any{"orgId": engineE2EOrg, "member": true, "role": "owner"})
			return
		}
		reply(map[string]any{"orgId": "", "member": false})
	case "ResolveEntitledOrgs":
		var in struct {
			Feature string `json:"feature"`
		}
		_ = json.Unmarshal(body, &in)
		orgs := []string{}
		if in.Feature == "engine" {
			orgs = append(orgs, engineE2EOrg)
		}
		reply(map[string]any{"orgIds": orgs})
	case "ResolveOrgPolicy":
		reply(map[string]any{"version": "0", "policy": map[string]any{}})
	case "ExchangeEndUserSessionToken":
		var in struct {
			SubjectTokenID string   `json:"subjectTokenId"`
			OrgID          string   `json:"orgId"`
			EndUserID      string   `json:"endUserId"`
			Scopes         []string `json:"scopes"`
		}
		_ = json.Unmarshal(body, &in)
		cp.mu.Lock()
		key := cp.appKeyID
		cp.mu.Unlock()
		if in.SubjectTokenID != key || in.OrgID != engineE2EOrg || in.EndUserID == "" {
			fail(http.StatusForbidden, "permission_denied", "not the app key's org")
			return
		}
		scopes := make([]fat.Scope, len(in.Scopes))
		for i, s := range in.Scopes {
			scopes[i] = fat.Scope(s)
		}
		token, id := cp.mint(scopes, in.EndUserID)
		reply(map[string]any{
			"tokenId": id, "secret": token, "displayPrefix": token[:13],
			"expiresAt": engineE2ETokenExpiry.Format(time.RFC3339),
			"scopes":    in.Scopes, "endUserId": in.EndUserID,
		})
	default:
		cp.unexpected(accesstokenclient.ServicePath + method)
		fail(http.StatusNotFound, "unimplemented", method)
	}
}

func (cp *engineFakeCP) metering(method string, body []byte, reply func(any), fail func(int, string, string)) {
	switch method {
	case "AdmitEngineRun":
		reply(map[string]any{"admitted": true, "balanceUsdNanos": "1000000000", "nodeExecutionRateUsdNanos": strconv.Itoa(engineE2ENodeCharge)})
	case "ReportNodeExecution":
		var in engineNodeReport
		_ = json.Unmarshal(body, &in)
		key := in.RunID + "|" + in.NodeID + "|" + in.Attempt
		cp.mu.Lock()
		outcome, charged := "NODE_EXECUTION_OUTCOME_ALREADY_REPORTED", "0"
		if !cp.reported[key] {
			cp.reported[key] = true
			cp.reports = append(cp.reports, in)
			outcome, charged = "NODE_EXECUTION_OUTCOME_CHARGED", strconv.Itoa(engineE2ENodeCharge)
		}
		cp.mu.Unlock()
		reply(map[string]any{"outcome": outcome, "chargedUsdNanos": charged})
	case "GetEngineUsage":
		reply(cp.usage(body))
	default:
		cp.unexpected(engineMeteringPath + method)
		fail(http.StatusNotFound, "unimplemented", method)
	}
}

// usage answers GetEngineUsage from the reports received: one row per
// distinct value of the requested dimensions (END_USER, RUN, ENGINE_APP),
// every node execution charged engineE2ENodeCharge.
func (cp *engineFakeCP) usage(body []byte) map[string]any {
	var in struct {
		OrgID   string   `json:"orgId"`
		GroupBy []string `json:"groupBy"`
	}
	_ = json.Unmarshal(body, &in)
	by := map[string]bool{}
	for _, g := range in.GroupBy {
		by[g] = true
	}
	type row struct{ end, run, app string }
	counts := map[row]int{}
	cp.mu.Lock()
	for _, r := range cp.reports {
		if r.OrgID != in.OrgID {
			continue
		}
		var k row
		if by["ENGINE_USAGE_GROUP_BY_END_USER"] {
			k.end = r.EndUserID
		}
		if by["ENGINE_USAGE_GROUP_BY_RUN"] {
			k.run = r.RunID
		}
		if by["ENGINE_USAGE_GROUP_BY_ENGINE_APP"] {
			k.app = r.EngineAppID
		}
		counts[k]++
	}
	cp.mu.Unlock()
	keys := make([]row, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].end+keys[i].run+keys[i].app < keys[j].end+keys[j].run+keys[j].app })
	rows := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		cost := strconv.Itoa(counts[k] * engineE2ENodeCharge)
		rows = append(rows, map[string]any{
			"endUserId": k.end, "runId": k.run, "engineAppId": k.app,
			"nodeExecutions": strconv.Itoa(counts[k]), "nodeExecutionCostUsdNanos": cost, "totalCostUsdNanos": cost,
		})
	}
	return map[string]any{"rows": rows}
}
