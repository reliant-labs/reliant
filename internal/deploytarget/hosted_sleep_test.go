package deploytarget

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/release"
)

// sleepCP is a control plane that advertises features and answers
// EnsureEnvironment with env, recording UpdateEnvironment.
type sleepCP struct {
	*fakeCP
	features []string
	env      string
}

func (c *sleepCP) Call(ctx context.Context, proc string, req, out any) error {
	short := proc[strings.LastIndex(proc, "/")+1:]
	switch short {
	case "GetCapabilities", "EnsureEnvironment", "UpdateEnvironment":
		raw, _ := json.Marshal(req)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		c.mu.Lock()
		c.calls = append(c.calls, fakeCall{Proc: proc, Body: body})
		c.mu.Unlock()
	default:
		return c.fakeCP.Call(ctx, proc, req, out)
	}
	var reply string
	switch short {
	case "GetCapabilities":
		b, _ := json.Marshal(map[string]any{"bundleDocumentFeatures": c.features})
		reply = string(b)
	case "EnsureEnvironment":
		reply = `{"environment":` + c.env + `,"created":false}`
	case "UpdateEnvironment":
		reply = `{"environment":` + c.env + `}`
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal([]byte(reply), out)
}

func (c *sleepCP) update() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, call := range c.calls {
		if strings.HasSuffix(call.Proc, "/UpdateEnvironment") {
			return call.Body
		}
	}
	return nil
}

func sleepGroup(s *EnvSleep) ServiceGroup {
	g := hostedGroup("v1", map[string]string{"api": digestA}, v1alpha1.Resources{})
	g.Hosted.Sleep = s
	return g
}

func deploySleep(t *testing.T, cp *sleepCP, g ServiceGroup) error {
	t.Helper()
	p := HostedProvider{Client: cp, PollInterval: time.Millisecond,
		RecordBundle: func(context.Context, string) (string, error) { return "", nil }}
	return p.Deploy(context.Background(), g)
}

// THE SAFETY PROPERTY. A control plane that does not sleep environments
// would store the setting and keep the env running. forge refuses before
// ensuring the environment or recording the bundle, naming the capability.
func TestHostedDeployRefusesSleepTheControlPlaneDoesNotApply(t *testing.T) {
	for name, features := range map[string][]string{
		"predates it":                      nil,
		"a pin bump: every decode feature": release.BundleDocFeatures(),
	} {
		t.Run(name, func(t *testing.T) {
			cp := &sleepCP{fakeCP: &fakeCP{status: readyStatus(digestA)}, features: features, env: `{"id":"env-1","name":"prod"}`}
			err := deploySleep(t, cp, sleepGroup(&EnvSleep{Enabled: true, IdleSeconds: 900}))
			if err == nil || !strings.Contains(err.Error(), `does not advertise "sleeps-environments"`) {
				t.Fatalf("Deploy = %v, want a refusal naming sleeps-environments", err)
			}
			if got := cp.procs(); !slices.Equal(got, []string{"GetCapabilities"}) {
				t.Errorf("refused, but the calls were %v; want only GetCapabilities", got)
			}
		})
	}
}

// Declared and different: the setting is converged, and the settings
// UpdateEnvironment replaces but this does not own are sent back as they were.
func TestHostedDeployConvergesDeclaredSleep(t *testing.T) {
	cp := &sleepCP{fakeCP: &fakeCP{status: readyStatus(digestA)}, features: []string{release.CapabilitySleepsEnvironments},
		env: `{"id":"env-1","name":"prod","sourceRef":"pr-12","expiresAt":"2026-12-24T00:00:00Z"}`}
	if err := deploySleep(t, cp, sleepGroup(&EnvSleep{Enabled: true, IdleSeconds: 900})); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if got, want := cp.procs(), []string{"GetCapabilities", "EnsureEnvironment", "UpdateEnvironment", "GetStatus"}; !slices.Equal(got, want) {
		t.Errorf("calls = %v, want %v", got, want)
	}
	body := cp.update()
	spec, _ := body["spec"].(map[string]any)
	if body["environmentId"] != "env-1" || spec["scaleToZeroEnabled"] != true || spec["scaleToZeroIdleSeconds"] != float64(900) ||
		spec["sourceRef"] != "pr-12" || spec["expiresAt"] != "2026-12-24T00:00:00Z" {
		t.Errorf("UpdateEnvironment = %v", body)
	}
}

// Already as declared: no write. Undeclared: never a write, whatever is set,
// and no capability call either.
func TestHostedDeployLeavesSleepAloneWhenConvergedOrUndeclared(t *testing.T) {
	cp := &sleepCP{fakeCP: &fakeCP{status: readyStatus(digestA)}, features: []string{release.CapabilitySleepsEnvironments},
		env: `{"id":"env-1","name":"prod","scaleToZeroEnabled":true,"scaleToZeroIdleSeconds":900}`}
	if err := deploySleep(t, cp, sleepGroup(&EnvSleep{Enabled: true, IdleSeconds: 900})); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if cp.update() != nil {
		t.Errorf("converged, but UpdateEnvironment was called: %v", cp.update())
	}

	cp = &sleepCP{fakeCP: &fakeCP{status: readyStatus(digestA)}, env: `{"id":"env-1","name":"prod","scaleToZeroEnabled":true,"scaleToZeroIdleSeconds":600}`}
	if err := deploySleep(t, cp, sleepGroup(nil)); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if got, want := cp.procs(), []string{"EnsureEnvironment", "GetStatus"}; !slices.Equal(got, want) {
		t.Errorf("undeclared: calls = %v, want %v (no capability call, no write)", got, want)
	}
}

// `enabled = False` is a declaration: it turns a setting made elsewhere off,
// and sends no idle window.
func TestHostedDeployTurnsSleepOffWhenDeclaredOff(t *testing.T) {
	cp := &sleepCP{fakeCP: &fakeCP{status: readyStatus(digestA)}, features: []string{release.CapabilitySleepsEnvironments},
		env: `{"id":"env-1","name":"prod","scaleToZeroEnabled":true,"scaleToZeroIdleSeconds":600}`}
	if err := deploySleep(t, cp, sleepGroup(&EnvSleep{Enabled: false, IdleSeconds: 900})); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	spec, _ := cp.update()["spec"].(map[string]any)
	if spec["scaleToZeroEnabled"] != false || spec["scaleToZeroIdleSeconds"] != float64(0) {
		t.Errorf("UpdateEnvironment spec = %v, want off with no idle window", spec)
	}
}

// The render's `sleep` key (kcl/render.k, Bundle.sleep) decodes into EnvSleep:
// the KCL fixture kcl/tests/positive_sleep.k pins the keys on that side.
func TestEnvSleepDecodesTheRenderedSleep(t *testing.T) {
	var got EnvSleep
	if err := json.Unmarshal([]byte(`{"enabled":true,"idle_seconds":900}`), &got); err != nil {
		t.Fatal(err)
	}
	if got != (EnvSleep{Enabled: true, IdleSeconds: 900}) {
		t.Errorf("decoded %+v", got)
	}
}
