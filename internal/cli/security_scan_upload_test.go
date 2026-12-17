package cli

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/securityreport"
	"github.com/reliant-labs/forge/pkg/credentials"
)

const scanCommit = "0123456789abcdef0123456789abcdef01234567"

// fakeSourceSBOMs is control-plane's VulnerabilityService/RecordSourceSBOM,
// speaking Connect's JSON binding with the proto's field names spelled
// literally (a typo in the client's request fails the test rather than
// moving with it). It derives the digest from the decoded bytes, as the
// control plane does.
type fakeSourceSBOMs struct {
	mu sync.Mutex
	// answer is "ok", "unimplemented" (the rpc not served: an older control
	// plane) or "forbidden" (a credential without sbom:write).
	answer  string
	records []map[string]any
	docs    [][]byte
	bearers []string
	// projectIDs is each upload's Forge-Project-ID: the binding it was
	// recorded under.
	projectIDs []string
	// hosted is the hosted projects ResolveHostedProject knows, name to id
	// (all in org "org-hosted"); lookups is every request it was sent.
	hosted  map[string]string
	lookups []map[string]any
}

func (f *fakeSourceSBOMs) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	connectErr := func(status int, code, msg string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"code":"`+code+`","message":"`+msg+`"}`)
	}
	if r.URL.Path == "/controlplane.v1.DeployService/ResolveHostedProject" {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.lookups = append(f.lookups, body)
		name, _ := body["name"].(string)
		id, ok := f.hosted[name]
		if !ok {
			connectErr(http.StatusNotFound, cloud.CodeNotFound, "hosted project not found")
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"projectId": id, "orgId": "org-hosted", "name": name})
		return
	}
	if r.URL.Path != "/controlplane.v1.VulnerabilityService/RecordSourceSBOM" || f.answer == "unimplemented" {
		connectErr(http.StatusNotFound, cloud.CodeUnimplemented, "no "+r.URL.Path)
		return
	}
	f.bearers = append(f.bearers, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	f.projectIDs = append(f.projectIDs, r.Header.Get("Forge-Project-ID"))
	if f.answer == "forbidden" {
		connectErr(http.StatusForbidden, cloud.CodePermissionDenied, "this credential lacks deploy:write or sbom:write")
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		connectErr(http.StatusBadRequest, cloud.CodeInvalidArgument, err.Error())
		return
	}
	f.records = append(f.records, body)
	raw, _ := body["sbom"].(string)
	gz, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		connectErr(http.StatusBadRequest, cloud.CodeInvalidArgument, "sbom is not base64")
		return
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil || body["encoding"] != "SBOM_ENCODING_GZIP" {
		connectErr(http.StatusBadRequest, cloud.CodeInvalidArgument, "sbom is not gzip")
		return
	}
	doc, _ := io.ReadAll(zr)
	f.docs = append(f.docs, doc)
	sum := sha256.Sum256(doc)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"digest": "sha256:" + hex.EncodeToString(sum[:]), "created": true,
		"scanState": "VULNERABILITY_SCAN_STATE_PENDING", "componentCount": 2,
	})
}

// uploadHarness is the security harness with a git checkout (clean, on
// main, origin/HEAD main) and a fake control plane signed in to with a
// token.
type uploadHarness struct {
	*securityHarness
	cp    *fakeSourceSBOMs
	url   string
	dirty bool
	env   map[string]string
	gitOn bool
}

func newUploadHarness(t *testing.T) *uploadHarness {
	t.Helper()
	h := &uploadHarness{securityHarness: newSecurityHarness(t), cp: &fakeSourceSBOMs{answer: "ok"}, env: map[string]string{}, gitOn: true}
	h.deps.isGitWorkTree = func(string) bool { return h.gitOn }
	h.deps.git = func(_ context.Context, _ string, args ...string) (string, error) {
		switch strings.Join(args, " ") {
		case "status --porcelain --untracked-files=no":
			if h.dirty {
				return "M Package.swift", nil
			}
			return "", nil
		case "rev-parse --verify HEAD":
			return scanCommit, nil
		case "rev-parse --abbrev-ref HEAD":
			return "main", nil
		case "symbolic-ref --short refs/remotes/origin/HEAD":
			return "origin/main", nil
		}
		return "", errors.New("unexpected git " + strings.Join(args, " "))
	}
	srv := httptest.NewServer(h.cp)
	t.Cleanup(srv.Close)
	h.url = srv.URL
	isolatedCredentials(t)
	t.Setenv(cloud.DefaultTokenEnv, "rlat_test")
	prevCP, prevEnv := securityUploadControlPlane, securityUploadEnv
	t.Cleanup(func() { securityUploadControlPlane, securityUploadEnv = prevCP, prevEnv })
	securityUploadControlPlane = func(context.Context, string) (*cloud.Declaration, error) {
		return &cloud.Declaration{Endpoint: srv.URL}, nil
	}
	securityUploadEnv = func(k string) string { return h.env[k] }
	return h
}

// upload scans with --upload (secrets and vulnerabilities skipped, so the
// scan itself passes) and returns the report and exit code.
func (h *uploadHarness) upload(t *testing.T, dir string, up securityUploadOptions) (securityreport.Report, int) {
	t.Helper()
	up.enabled = true
	return h.scan(t, dir, securityScanOptions{skip: []string{"vulnerabilities", "secrets"}, upload: up})
}

// The tree's SBOM is recorded as the project's source scan: the very bytes
// syft wrote (gzipped), the checkout's branch and commit, the default branch
// read from origin/HEAD, and the control plane's digest checked against the
// document's.
func TestSecurityScanUploadRecordsTheSourceSBOM(t *testing.T) {
	h := newUploadHarness(t)
	rep, code := h.upload(t, t.TempDir(), securityUploadOptions{project: "ios-app"})
	if code != 0 || rep.Verdict != securityreport.VerdictPass {
		t.Fatalf("exit %d, verdict %s, upload %+v", code, rep.Verdict, rep.Upload)
	}
	if len(h.cp.records) != 1 {
		t.Fatalf("%d RecordSourceSBOM calls, want 1", len(h.cp.records))
	}
	req := h.cp.records[0]
	for k, want := range map[string]any{
		"project": "ios-app", "ref": "main", "defaultBranch": true, "commitSha": scanCommit,
		"format": "cyclonedx-json@1.6", "encoding": "SBOM_ENCODING_GZIP",
	} {
		if req[k] != want {
			t.Errorf("request %s = %v, want %v", k, req[k], want)
		}
	}
	if g, _ := req["generator"].(string); !strings.HasPrefix(g, "syft@") {
		t.Errorf("generator %q", g)
	}
	if _, ok := req["runUrl"]; ok {
		t.Errorf("a run URL outside CI: %v", req["runUrl"])
	}
	if !bytes.Contains(h.cp.docs[0], []byte(`"bomFormat":"CycloneDX"`)) {
		t.Errorf("sent %s, want syft's CycloneDX document", h.cp.docs[0])
	}
	sum := sha256.Sum256(h.cp.docs[0])
	up := rep.Upload
	if up == nil || up.Status != securityreport.UploadOK || up.Digest != "sha256:"+hex.EncodeToString(sum[:]) || !up.Created ||
		up.Project != "ios-app" || up.Ref != "main" || !up.DefaultBranch || up.Commit != scanCommit || up.Endpoint != h.url ||
		up.ScanState != "VULNERABILITY_SCAN_STATE_PENDING" {
		t.Fatalf("upload %+v", up)
	}
	if h.cp.bearers[0] != "rlat_test" {
		t.Errorf("bearer %q, want FORGE_CONTROL_PLANE_TOKEN's", h.cp.bearers[0])
	}
}

// In GitHub Actions a pull request's run records its head branch, not the
// default branch, and the run's URL; a push of the default branch, named by
// the event, is the default branch.
func TestSecurityScanUploadReadsGitHubActions(t *testing.T) {
	h := newUploadHarness(t)
	event := filepath.Join(t.TempDir(), "event.json")
	if err := os.WriteFile(event, []byte(`{"repository":{"default_branch":"trunk"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.env = map[string]string{
		"GITHUB_ACTIONS": "true", "GITHUB_HEAD_REF": "feature/x", "GITHUB_REF_NAME": "12/merge", "GITHUB_REF_TYPE": "branch",
		"GITHUB_EVENT_PATH": event, "GITHUB_SERVER_URL": "https://github.com", "GITHUB_REPOSITORY": "acme/ios-app", "GITHUB_RUN_ID": "77",
	}
	rep, code := h.upload(t, t.TempDir(), securityUploadOptions{project: "ios-app"})
	req := h.cp.records[0]
	if code != 0 || req["ref"] != "feature/x" || req["defaultBranch"] != false || req["runUrl"] != "https://github.com/acme/ios-app/actions/runs/77" {
		t.Fatalf("exit %d, pull request run recorded %v", code, req)
	}
	if rep.Upload.DefaultBranch {
		t.Fatalf("upload %+v", rep.Upload)
	}

	h.env["GITHUB_HEAD_REF"], h.env["GITHUB_REF_NAME"] = "", "trunk"
	h.upload(t, t.TempDir(), securityUploadOptions{project: "ios-app"})
	if req := h.cp.records[1]; req["ref"] != "trunk" || req["defaultBranch"] != true {
		t.Fatalf("push of the default branch recorded %v", req)
	}
}

// A tree that is not a git checkout is recorded with no commit when --ref
// names the branch; --default-branch says it is the default.
func TestSecurityScanUploadOutsideGit(t *testing.T) {
	h := newUploadHarness(t)
	h.gitOn = false
	rep, code := h.upload(t, t.TempDir(), securityUploadOptions{project: "ios-app"})
	if code != exitUndetermined || rep.Upload.Status != securityreport.UploadFailed || !strings.Contains(rep.Upload.Error, "--ref") || len(h.cp.records) != 0 {
		t.Fatalf("no ref: exit %d, upload %+v", code, rep.Upload)
	}
	rep, code = h.upload(t, t.TempDir(), securityUploadOptions{project: "ios-app", ref: "main", defaultBranch: true, defaultBranchSet: true})
	if code != 0 || rep.Upload.Status != securityreport.UploadOK || !rep.Upload.DefaultBranch || rep.Upload.Commit != "" {
		t.Fatalf("exit %d, upload %+v", code, rep.Upload)
	}
	if _, ok := h.cp.records[0]["commitSha"]; ok {
		t.Fatalf("a commit was sent for a tree outside git: %v", h.cp.records[0])
	}
}

// What cannot be recorded says why, and a passing scan exits on it: 4 when
// refused (a control plane without RecordSourceSBOM, a credential without
// the scope), 2 when it failed (uncommitted changes, no project). A scan
// that blocks keeps its exit 1.
func TestSecurityScanUploadOutcomesAndExitCodes(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  func(*uploadHarness)
		opts   securityUploadOptions
		status string
		code   int
		reason string
	}{
		{"an older control plane", func(h *uploadHarness) { h.cp.answer = "unimplemented" }, securityUploadOptions{project: "ios-app"},
			securityreport.UploadRefused, exitRefused, "does not take source SBOMs yet"},
		{"a credential without sbom:write", func(h *uploadHarness) { h.cp.answer = "forbidden" }, securityUploadOptions{project: "ios-app"},
			securityreport.UploadRefused, exitRefused, "sbom:write"},
		{"uncommitted changes", func(h *uploadHarness) { h.dirty = true }, securityUploadOptions{project: "ios-app"},
			securityreport.UploadFailed, exitUndetermined, "uncommitted changes"},
		{"no project", func(*uploadHarness) {}, securityUploadOptions{},
			securityreport.UploadFailed, exitUndetermined, "--project"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newUploadHarness(t)
			tc.setup(h)
			rep, code := h.upload(t, t.TempDir(), tc.opts)
			if code != tc.code || rep.ExitCode != tc.code || rep.Verdict != securityreport.VerdictPass ||
				rep.Upload.Status != tc.status || !strings.Contains(rep.Upload.Error, tc.reason) {
				t.Fatalf("exit %d (document %d), verdict %s, upload %+v", code, rep.ExitCode, rep.Verdict, rep.Upload)
			}
		})
	}

	h := newUploadHarness(t)
	h.cp.answer = "unimplemented"
	h.leaks = `[{"RuleID":"github-pat","File":"config.env","StartLine":3,"Fingerprint":"config.env:github-pat:3"}]`
	rep, code := h.scan(t, t.TempDir(), securityScanOptions{skip: []string{"vulnerabilities"}, upload: securityUploadOptions{enabled: true, project: "ios-app"}})
	if code != exitWrong || rep.Verdict != securityreport.VerdictFail || rep.Upload.Status != securityreport.UploadRefused {
		t.Fatalf("a blocking scan: exit %d, verdict %s, upload %+v", code, rep.Verdict, rep.Upload)
	}
}

// --skip leaving out every scanner that reads the SBOM still produces it
// for --upload.
func TestSecurityScanUploadProducesTheSBOMWhenOnlySecretsRun(t *testing.T) {
	h := newUploadHarness(t)
	rep, code := h.scan(t, t.TempDir(), securityScanOptions{
		skip: []string{"vulnerabilities", "licenses", "actions"}, upload: securityUploadOptions{enabled: true, project: "ios-app"},
	})
	if code != 0 || rep.Upload.Status != securityreport.UploadOK || rep.Coverage.SBOM.Status != securityreport.StatusSkipped {
		t.Fatalf("exit %d, sbom coverage %+v, upload %+v", code, rep.Coverage.SBOM, rep.Upload)
	}
}

// --project, --ref, --default-branch and --token belong to --upload.
func TestSecurityScanUploadFlagsNeedUpload(t *testing.T) {
	h := newSecurityHarness(t)
	for _, args := range [][]string{{"--ref", "main"}, {"--project", "x"}, {"--default-branch"}, {"--token", "t"}, {"--org", "o"}} {
		cmd := newSecurityScanCmd(h.deps)
		cmd.SetArgs(append(args, t.TempDir()))
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "add --upload") {
			t.Errorf("%v without --upload: %v", args, err)
		}
	}
}

// productionUploadControlPlane is the resolution newUploadHarness stubs.
var productionUploadControlPlane = securityUploadControlPlane

// sourceScanCP is a fake control plane a project declares, and this
// machine's sign-in to it (a person's session, bound to the project): only
// the control planes a test signs in to are reachable, so an upload meant
// for any other one is refused before it leaves.
type sourceScanCP struct {
	fake *fakeSourceSBOMs
	url  string
}

func newSourceScanCP(t *testing.T) sourceScanCP {
	t.Helper()
	cp := sourceScanCP{fake: &fakeSourceSBOMs{answer: "ok"}}
	srv := httptest.NewServer(cp.fake)
	t.Cleanup(srv.Close)
	cp.url = srv.URL
	path, err := cloud.CredentialsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := credentials.Store(path, cp.url, cloud.HumanClientID, credentials.Credential{Kind: "human", Token: "session@" + cp.url}); err != nil {
		t.Fatal(err)
	}
	return cp
}

// sourceScanProject is a forge project named name whose env declares cp,
// bound to it as project id "id-<name>".
func sourceScanProject(t *testing.T, name string, cp sourceScanCP) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "forge.yaml"), []byte("name: "+name+"\nmodule_path: example.com/"+name+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeMonitoringDocument(filepath.Join(dir, "deploy", "envs", "prod.yaml"), name, "prod", config.MonitoringConfig{Enabled: true, ControlPlane: cp.url}); err != nil {
		t.Fatal(err)
	}
	key, err := credentials.Normalize(cp.url)
	if err != nil {
		t.Fatal(err)
	}
	binding, _ := json.Marshal(map[string]string{key: "id-" + name})
	if err := os.MkdirAll(filepath.Join(dir, ".forge"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, hostedProjectBindingFile), binding, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// newScannedProjectHarness is the upload harness resolving the control
// plane for real, with no FORGE_CONTROL_PLANE_TOKEN: each control plane's
// credential is the sign-in newSourceScanCP stores for it alone.
func newScannedProjectHarness(t *testing.T) *uploadHarness {
	t.Helper()
	h := newUploadHarness(t)
	securityUploadControlPlane = productionUploadControlPlane
	t.Setenv(cloud.DefaultTokenEnv, "")
	return h
}

// A tree is recorded on the control plane ITS project declares, under its
// binding and with its credential, wherever forge runs from: inside another
// project (whose own control plane hears nothing), or outside any project.
func TestSecurityScanUploadGoesToTheScannedProjectsControlPlane(t *testing.T) {
	for _, tc := range []struct {
		name   string
		caller func(t *testing.T, callerCP sourceScanCP) string
	}{
		{"from inside another project", func(t *testing.T, callerCP sourceScanCP) string {
			return sourceScanProject(t, "caller", callerCP)
		}},
		{"from outside any project", func(t *testing.T, _ sourceScanCP) string { return t.TempDir() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newScannedProjectHarness(t)
			callerCP, scannedCP := newSourceScanCP(t), newSourceScanCP(t)
			t.Chdir(tc.caller(t, callerCP))
			scanned := sourceScanProject(t, "scanned", scannedCP)

			rep, code := h.upload(t, scanned, securityUploadOptions{})
			if code != 0 || rep.Upload.Status != securityreport.UploadOK || rep.Upload.Endpoint != scannedCP.url || rep.Upload.Project != "scanned" {
				t.Fatalf("exit %d, upload %+v; want it recorded as scanned's on %s", code, rep.Upload, scannedCP.url)
			}
			if n := len(callerCP.fake.records) + len(callerCP.fake.bearers); n != 0 {
				t.Fatalf("the caller's control plane got %d requests for another project's SBOM", n)
			}
			if len(scannedCP.fake.records) != 1 || scannedCP.fake.records[0]["project"] != "scanned" ||
				scannedCP.fake.bearers[0] != "session@"+scannedCP.url || scannedCP.fake.projectIDs[0] != "id-scanned" {
				t.Fatalf("scanned's control plane recorded %v with bearer %v, project ids %v", scannedCP.fake.records, scannedCP.fake.bearers, scannedCP.fake.projectIDs)
			}
		})
	}
}

// A tree in no forge project (any stack, named by --project) is recorded on
// Reliant cloud, never on the control plane of the project forge runs from.
func TestSecurityScanUploadOfATreeInNoProjectIgnoresTheCallersProject(t *testing.T) {
	h := newScannedProjectHarness(t)
	callerCP := newSourceScanCP(t)
	t.Chdir(sourceScanProject(t, "caller", callerCP))

	// Not signed in to Reliant cloud, so the upload is refused before it
	// leaves this machine: what is asserted is where it was headed.
	rep, code := h.upload(t, t.TempDir(), securityUploadOptions{project: "ios-app"})
	if code != exitRefused || rep.Upload.Status != securityreport.UploadRefused || rep.Upload.Endpoint != cloud.DefaultEndpoint {
		t.Fatalf("exit %d, upload %+v; want it headed for %s", code, rep.Upload, cloud.DefaultEndpoint)
	}
	if n := len(callerCP.fake.records) + len(callerCP.fake.bearers); n != 0 {
		t.Fatalf("the caller's control plane got %d requests for a tree outside its project", n)
	}
}

// signInAsPerson replaces the harness's token with a person's `forge login`
// session for its control plane: an identity with no org of its own.
func (h *uploadHarness) signInAsPerson(t *testing.T) {
	t.Helper()
	t.Setenv(cloud.DefaultTokenEnv, "")
	path, err := cloud.CredentialsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := credentials.Store(path, h.url, cloud.HumanClientID, credentials.Credential{Kind: "human", Token: "session"}); err != nil {
		t.Fatal(err)
	}
}

// A project with no hosted project, uploaded by a person: with --org it is
// recorded by name in that org, with no hosted-project lookup (which could
// only fail); without one it is refused naming --org, since the control
// plane never picks a default org for a person.
func TestSecurityScanUploadSourceOnlyProjectByAPerson(t *testing.T) {
	t.Run("with --org", func(t *testing.T) {
		h := newUploadHarness(t)
		h.signInAsPerson(t)
		rep, code := h.upload(t, t.TempDir(), securityUploadOptions{project: "ios-app", org: "org-acme"})
		if code != 0 || rep.Upload.Status != securityreport.UploadOK {
			t.Fatalf("exit %d, upload %+v", code, rep.Upload)
		}
		if len(h.cp.lookups) != 0 {
			t.Fatalf("looked the project up as a hosted project: %v", h.cp.lookups)
		}
		if req := h.cp.records[0]; req["orgId"] != "org-acme" || req["project"] != "ios-app" || h.cp.projectIDs[0] != "" || h.cp.bearers[0] != "session" {
			t.Fatalf("recorded %v with Forge-Project-ID %q, bearer %q", req, h.cp.projectIDs[0], h.cp.bearers[0])
		}
	})
	t.Run("without --org", func(t *testing.T) {
		h := newUploadHarness(t)
		h.signInAsPerson(t)
		rep, code := h.upload(t, t.TempDir(), securityUploadOptions{project: "ios-app"})
		if code != exitUndetermined || rep.Upload.Status != securityreport.UploadFailed || !strings.Contains(rep.Upload.Error, "add --org <organization id>") {
			t.Fatalf("exit %d, upload %+v", code, rep.Upload)
		}
		if len(h.cp.records) != 0 {
			t.Fatalf("recorded with no org: %v", h.cp.records)
		}
	})
}

// A person's upload of a hosted project is as it always was: the project
// looked up by name, recorded under its id, naming no org.
func TestSecurityScanUploadHostedProjectByAPerson(t *testing.T) {
	h := newUploadHarness(t)
	h.signInAsPerson(t)
	h.cp.hosted = map[string]string{"ios-app": "proj-1"}
	rep, code := h.upload(t, t.TempDir(), securityUploadOptions{project: "ios-app"})
	if code != 0 || rep.Upload.Status != securityreport.UploadOK {
		t.Fatalf("exit %d, upload %+v", code, rep.Upload)
	}
	if len(h.cp.lookups) != 1 || h.cp.lookups[0]["name"] != "ios-app" {
		t.Fatalf("lookups %v, want one of ios-app", h.cp.lookups)
	}
	if _, named := h.cp.records[0]["orgId"]; named || h.cp.projectIDs[0] != "proj-1" {
		t.Fatalf("recorded %v with Forge-Project-ID %q", h.cp.records[0], h.cp.projectIDs[0])
	}
}
