package cli

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

// capturingDocument is a monitoring-only env document that opts in to
// capturing GenAI messages.
const capturingDocument = minimalMonitoringDocument + `  genai_content: {messages: "on", sample: 0.5, redact: ['sk-[A-Za-z0-9]+']}
`

// withCapabilities makes cp answer GetCapabilities naming features.
func withCapabilities(cp *fakeCloudCaller, features ...string) *fakeCloudCaller {
	b, _ := json.Marshal(map[string]any{"bundleDocumentFeatures": features})
	cp.replies["controlplane.v1.DeployService/GetCapabilities"] = string(b)
	return cp
}

// ensureBodies is every EnsureEnvironment request cp saw.
func ensureBodies(cp *fakeCloudCaller) []map[string]any {
	var out []map[string]any
	for _, c := range cp.calls {
		if c.procedure == "controlplane.v1.DeployService/EnsureEnvironment" {
			var m map[string]any
			_ = json.Unmarshal([]byte(c.body), &m)
			out = append(out, m)
		}
	}
	return out
}

func initDoc(t *testing.T, out string) obsInitDoc {
	t.Helper()
	var doc obsInitDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("not a document: %v\n%s", err, out)
	}
	return doc
}

// A control plane that stores a document's declaration is sent the env
// document's genai_content BESIDE the spec's (absent) shape — never as a
// shape, which would overwrite a deploy's declaration — with its path and
// provenance; the result says what was declared.
func TestObsInit_DeclaresTheDocumentsGenAIContent(t *testing.T) {
	dir := t.TempDir()
	writeEnvDocument(t, dir, "prod.yaml", capturingDocument)
	cp := withCapabilities(fakeInitControlPlane(), release.CapabilityEnvDocumentObservability)
	out, err := runInit(t, dir, cp, noTTY, nil, "prod", "--json")
	if err != nil {
		t.Fatalf("obs init: %v\n%s", err, out)
	}
	bodies := ensureBodies(cp)
	if len(bodies) != 1 {
		t.Fatalf("EnsureEnvironment calls = %d", len(bodies))
	}
	spec := bodies[0]["spec"].(map[string]any)
	if _, ok := spec["shape"]; ok {
		t.Error("obs init sent a shape: it would replace a deploy's declared shape")
	}
	d, ok := spec["documentObservability"].(map[string]any)
	if !ok {
		t.Fatalf("spec = %v, want documentObservability", spec)
	}
	content := d["observabilityPolicy"].(map[string]any)["genai_content"].(map[string]any)
	if content["messages"] != true || content["tool_io"] != false || content["sample"] != 0.5 ||
		content["retention_days"] != float64(14) || content["max_attribute_bytes"] != float64(65536) {
		t.Errorf("genai_content = %v", content)
	}
	if r, _ := content["redact"].([]any); len(r) != 1 || r[0] != "sk-[A-Za-z0-9]+" {
		t.Errorf("redact = %v", content["redact"])
	}
	if d["documentPath"] != "deploy/envs/prod.yaml" {
		t.Errorf("documentPath = %v", d["documentPath"])
	}
	e := initDoc(t, out).Envs[0]
	if c := e.GenAIContent; c == nil || c.Status != genAIContentDeclared || !c.Messages || c.ToolIO {
		t.Errorf("genai_content result = %+v", e.GenAIContent)
	}
}

// Removing genai_content from the document and re-running init clears the
// declaration: an empty policy is sent, and the result says capture is off.
func TestObsInit_ADocumentWithoutGenAIContentClearsIt(t *testing.T) {
	dir := t.TempDir()
	writeEnvDocument(t, dir, "prod.yaml", minimalMonitoringDocument)
	cp := withCapabilities(fakeInitControlPlane(), release.CapabilityEnvDocumentObservability)
	out, err := runInit(t, dir, cp, noTTY, nil, "prod", "--json")
	if err != nil {
		t.Fatalf("obs init: %v\n%s", err, out)
	}
	spec := ensureBodies(cp)[0]["spec"].(map[string]any)
	d, ok := spec["documentObservability"].(map[string]any)
	if !ok || len(d["observabilityPolicy"].(map[string]any)) != 0 {
		t.Errorf("documentObservability = %v, want an empty policy (a clear)", spec["documentObservability"])
	}
	if c := initDoc(t, out).Envs[0].GenAIContent; c == nil || c.Status != genAIContentOff {
		t.Errorf("genai_content result = %+v, want off", c)
	}
}

// A control plane that does not advertise the capability (an older one, or
// one that does not answer GetCapabilities) is never sent the declaration:
// the ensure is exactly the one it always got, and the result says capture
// was not declared there.
func TestObsInit_AnOlderControlPlaneIsNotSentTheDeclaration(t *testing.T) {
	for name, cp := range map[string]*fakeCloudCaller{
		"no capability":      withCapabilities(fakeInitControlPlane(), "object-summaries"),
		"no GetCapabilities": fakeInitControlPlane(),
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeEnvDocument(t, dir, "prod.yaml", capturingDocument)
			out, err := runInit(t, dir, cp, noTTY, nil, "prod", "--json")
			if err != nil {
				t.Fatalf("obs init: %v\n%s", err, out)
			}
			b, _ := json.Marshal(ensureBodies(cp)[0])
			if string(b) != `{"spec":{"kind":"DEPLOY_ENVIRONMENT_KIND_SELF_MANAGED","name":"prod","project":"shop"}}` {
				t.Errorf("EnsureEnvironment body = %s", b)
			}
			c := initDoc(t, out).Envs[0].GenAIContent
			if c == nil || c.Status != genAIContentNotSent || !strings.Contains(c.Reason, release.CapabilityEnvDocumentObservability) {
				t.Errorf("genai_content result = %+v, want not_sent naming the capability", c)
			}
		})
	}
}

// A failed lookup after capture was enabled must not silently claim that
// removing genai_content disabled it. Both JSON and human output warn that
// the previously stored policy can still be active.
func TestObsInit_FailedNegotiationReportsAnUnconfirmedClear(t *testing.T) {
	for _, jsonOut := range []bool{false, true} {
		t.Run(map[bool]string{false: "human", true: "json"}[jsonOut], func(t *testing.T) {
			dir := t.TempDir()
			writeEnvDocument(t, dir, "prod.yaml", capturingDocument)
			cp := withCapabilities(fakeInitControlPlane(), release.CapabilityEnvDocumentObservability)
			out, err := runInit(t, dir, cp, noTTY, nil, "prod", "--json")
			if err != nil {
				t.Fatalf("initial obs init: %v\n%s", err, out)
			}
			if c := initDoc(t, out).Envs[0].GenAIContent; c == nil || c.Status != genAIContentDeclared {
				t.Fatalf("initial capture declaration = %+v", c)
			}
			writeEnvDocument(t, dir, "prod.yaml", minimalMonitoringDocument)
			cp.errs = map[string]error{
				"controlplane.v1.DeployService/GetCapabilities": errors.New("temporarily unavailable"),
			}
			args := []string{"prod"}
			if jsonOut {
				args = append(args, "--json")
			}
			out, err = runInit(t, dir, cp, noTTY, nil, args...)
			if err != nil {
				t.Fatalf("obs init: %v\n%s", err, out)
			}
			bodies := ensureBodies(cp)
			if len(bodies) != 2 {
				t.Fatalf("EnsureEnvironment calls = %d, want 2", len(bodies))
			}
			if _, sent := bodies[1]["spec"].(map[string]any)["documentObservability"]; sent {
				t.Fatal("sent a declaration without confirmed support")
			}
			if jsonOut {
				c := initDoc(t, out).Envs[0].GenAIContent
				if c == nil || c.Status != genAIContentNotSent || c.Messages || c.ToolIO {
					t.Fatalf("clear result = %+v, want not_sent", c)
				}
			}
			for _, want := range []string{"previous policy may remain active", "capture is not confirmed off", "temporarily unavailable", "retry obs init"} {
				if !strings.Contains(out, want) {
					t.Errorf("missing warning %q:\n%s", want, out)
				}
			}
		})
	}
}

// The human output says what was declared.
func TestObsInit_PrintsTheDeclaredContentCapture(t *testing.T) {
	dir := t.TempDir()
	writeEnvDocument(t, dir, "prod.yaml", capturingDocument)
	cp := withCapabilities(fakeInitControlPlane(), release.CapabilityEnvDocumentObservability)
	out, err := runInit(t, dir, cp, noTTY, nil, "prod")
	if err != nil {
		t.Fatalf("obs init: %v\n%s", err, out)
	}
	if !strings.Contains(out, "GenAI content capture declared from deploy/envs/prod.yaml: messages on, tool I/O off") {
		t.Errorf("output does not say what was declared:\n%s", out)
	}
}
