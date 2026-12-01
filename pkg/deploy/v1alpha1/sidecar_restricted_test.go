package v1alpha1

import (
	"strings"
	"testing"
)

// Sidecars run on the Restricted profile (Reliant hosting): the hosted pod
// contract is per pod, so a sidecar is classified field by field like the main
// container, and what is Full-only there is Full-only inside a sidecar too.
func TestSidecarsOnTheRestrictedProfile(t *testing.T) {
	proxy := Container{
		Name: "proxy", Image: pinnedImage, Args: []string{"--port=9000"},
		Env: []EnvVar{
			{Name: "MODE", Value: "edge"},
			{Name: "TOKEN", ManagedSecret: &ManagedSecretRef{Name: "PROXY_TOKEN", Optional: true}},
			{Name: "DATABASE_URL", DatabaseRef: &DatabaseRef{Name: "orders"}},
			{Name: "UPSTREAM", WorkloadURL: &WorkloadURLRef{Name: "web"}},
		},
		Ports:     []Port{{Name: "admin", Port: 9000, Protocol: ProtocolTCP}},
		Resources: Resources{CPURequestMillicores: 125, MemoryRequestBytes: 512 << 20},
		Probes:    &Probes{StartupPath: "/ready", Port: 9000},
	}
	service := WorkloadSpec{Kind: KindService, Image: pinnedImage, Ports: []Port{{Name: "http", Port: 8080, Expose: true}}, Sidecars: []Container{proxy}}
	mustPass(t, service, ProfileRestricted)

	native := proxy
	native.Native = true
	mustPass(t, WorkloadSpec{Kind: KindCron, Image: pinnedImage, Args: []string{"x"}, Schedule: "@daily", Sidecars: []Container{native}}, ProfileRestricted)
	mustPass(t, WorkloadSpec{Kind: KindJob, Image: pinnedImage, Args: []string{"seed"}, DeployPhase: DeployPhasePostRollout, Sidecars: []Container{native}}, ProfileRestricted)

	for name, c := range map[string]struct {
		mutate func(*WorkloadSpec)
		want   string
	}{
		"a raw secretRef": {func(s *WorkloadSpec) {
			s.Sidecars[0].Env = []EnvVar{{Name: "PW", SecretRef: &SecretKeyRef{Name: "platform-db", Key: "pw"}}}
		}, "sidecars[proxy].env[PW].secretRef: not allowed under the restricted profile: a raw Secret name"},
		"a configMapRef": {func(s *WorkloadSpec) {
			s.Sidecars[0].Env = []EnvVar{{Name: "F", ConfigMapRef: &ConfigMapKeyRef{Name: "c", Key: "k"}}}
		}, "sidecars[proxy].env[F].configMapRef: not allowed under the restricted profile"},
		"the Downward API": {func(s *WorkloadSpec) {
			s.Sidecars[0].Env = []EnvVar{{Name: "N", FieldRef: &FieldRef{FieldPath: "spec.nodeName"}}}
		}, "sidecars[proxy].env[N].fieldRef: not allowed under the restricted profile: the Downward API"},
		"an unpinned image": {func(s *WorkloadSpec) { s.Sidecars[0].Image = "ghcr.io/acme/proxy" }, "sidecars[proxy]: "},
		"a bare image":      {func(s *WorkloadSpec) { s.Sidecars[0].Image = "proxy:v1" }, "registry host"},
	} {
		t.Run(name, func(t *testing.T) {
			s := service
			s.Sidecars = []Container{proxy}
			s.Sidecars[0].Env = append([]EnvVar(nil), proxy.Env...)
			c.mutate(&s)
			mustFail(t, s.Validate(ProfileRestricted), c.want)
			// The refusal is the profile's: Full admits the same sidecar.
			if err := s.Validate(ProfileFull); err != nil {
				t.Errorf("Full refused what only Restricted should: %v", err)
			}
		})
	}

	// A sidecar's port is a container port under every profile.
	exposed := service
	exposed.Sidecars = []Container{proxy}
	exposed.Sidecars[0].Ports = []Port{{Name: "admin", Port: 9000, Expose: true}}
	if err := exposed.Validate(ProfileRestricted); err == nil || !strings.Contains(err.Error(), "container ports only") {
		t.Errorf("an exposed sidecar port: err = %v, want it refused", err)
	}
}
