package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

func deviceHandoffEntities(frontends ...FrontendEntity) *KCLEntities {
	ports := []int{8080}
	api := WorkloadEntity{Name: "api", Kind: "service", Runtime: RuntimeEntity{Type: RuntimeHost, Host: &HostRuntime{ListenPorts: &ports}}}
	other := WorkloadEntity{Name: "worker", Kind: "service", Runtime: RuntimeEntity{Type: RuntimeHost, Host: &HostRuntime{ListenPorts: &ports}}}
	return &KCLEntities{
		Workloads: []WorkloadEntity{api, other},
		Frontends: frontends,
		Identity: &release.ShapeIdentity{Name: "identity", Runtime: release.IdentityRuntimeHost,
			Applications: []release.ShapeIdentityApplication{{Name: "dev:api", Workload: "api", Kind: release.IdentityAppNativeBroker}}},
	}
}

func TestApplyDeviceHandoffBase(t *testing.T) {
	native := FrontendEntity{Name: "mobile", Type: "react-native"}
	web := FrontendEntity{Name: "web", Type: "vite-spa"}

	e := deviceHandoffEntities(native)
	set := applyDeviceHandoffBase(e, nil, "192.168.1.20")
	if len(set) != 1 || set[0] != "api" || e.Workloads[0].HostEnv()[handoffBaseURLEnv] != "http://192.168.1.20:8080" {
		t.Fatalf("set %v, env %v: the broker's handoff must follow the device host", set, e.Workloads[0].HostEnv())
	}
	if e.Workloads[1].HostEnv()[handoffBaseURLEnv] != "" {
		t.Error("a workload that runs no broker got the handoff base")
	}
	var out bytes.Buffer
	describeDeviceHandoffBase(&out, e, set)
	if !strings.Contains(out.String(), "http://192.168.1.20:8080") || !strings.Contains(out.String(), "--device-host") {
		t.Errorf("launch line %q", out.String())
	}

	for name, tc := range map[string]struct {
		e    *KCLEntities
		host string
	}{
		"no device host":      {deviceHandoffEntities(native), ""},
		"no native frontend":  {deviceHandoffEntities(web), "192.168.1.20"},
		"no identity at all":  {&KCLEntities{Frontends: []FrontendEntity{native}}, "192.168.1.20"},
		"an IPv6 device host": {deviceHandoffEntities(native), "[fe80::1]"},
	} {
		got := applyDeviceHandoffBase(tc.e, nil, tc.host)
		if name == "an IPv6 device host" {
			if len(got) != 1 || tc.e.Workloads[0].HostEnv()[handoffBaseURLEnv] != "http://[fe80::1]:8080" {
				t.Errorf("%s: %v %v", name, got, tc.e.Workloads[0].HostEnv())
			}
			continue
		}
		if len(got) != 0 {
			t.Errorf("%s: set %v", name, got)
		}
	}

	// A value the author set wins.
	e = deviceHandoffEntities(native)
	e.Workloads[0].Runtime.Host.LaunchEnv = map[string]string{handoffBaseURLEnv: "https://tunnel.example.dev"}
	if got := applyDeviceHandoffBase(e, nil, "192.168.1.20"); len(got) != 0 || e.Workloads[0].HostEnv()[handoffBaseURLEnv] != "https://tunnel.example.dev" {
		t.Errorf("an explicit %s was overridden: %v", handoffBaseURLEnv, e.Workloads[0].HostEnv())
	}
}
