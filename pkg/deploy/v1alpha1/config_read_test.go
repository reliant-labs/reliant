package v1alpha1

import "testing"

func TestConfigReadValidate(t *testing.T) {
	named := func(secrets, configMaps []string) *ConfigRead {
		return &ConfigRead{Scope: ConfigReadNamed, Secrets: secrets, ConfigMaps: configMaps}
	}
	worker := func(c *ConfigRead) WorkloadSpec {
		return WorkloadSpec{Kind: KindWorker, Image: pinnedImage, ConfigRead: c}
	}
	for name, s := range map[string]WorkloadSpec{
		"namespace scope":       worker(&ConfigRead{Scope: ConfigReadNamespace}),
		"named, nothing":        worker(named(nil, nil)),
		"named secrets and cms": worker(named([]string{"app-tls", "db.creds"}, []string{"settings"})),
		"operator":              {Kind: KindOperator, Image: pinnedImage, ConfigRead: named([]string{"webhook-tls"}, nil)},
		"standalone job":        {Kind: KindJob, Image: pinnedImage, Args: []string{"x"}, ConfigRead: named(nil, nil)},
	} {
		t.Run(name, func(t *testing.T) { mustPass(t, s, ProfileFull) })
	}

	for name, c := range map[string]struct {
		spec WorkloadSpec
		want string
	}{
		"unknown scope":           {worker(&ConfigRead{Scope: "All"}), `configRead.scope "All" must be Namespace or Named`},
		"empty scope":             {worker(&ConfigRead{}), `configRead.scope "" must be Namespace or Named`},
		"names with Namespace":    {worker(&ConfigRead{Scope: ConfigReadNamespace, Secrets: []string{"a"}}), "need scope Named"},
		"invalid secret name":     {worker(named([]string{"App_TLS"}, nil)), `configRead.secrets[0] "App_TLS" is not a valid object name`},
		"invalid configmap name":  {worker(named(nil, []string{""})), `configRead.configMaps[0] "" is not a valid object name`},
		"duplicate":               {worker(named([]string{"a", "a"}, nil)), `configRead.secrets lists "a" twice`},
		"tool":                    {WorkloadSpec{Kind: KindTool, Image: pinnedImage, ConfigRead: named(nil, nil)}, `configRead is not supported for kind "tool"`},
		"gating job":              {WorkloadSpec{Kind: KindJob, Image: pinnedImage, Args: []string{"x"}, Before: []string{BeforeAll}, ConfigRead: named(nil, nil)}, "configRead is not allowed on a job with before"},
		"existing serviceAccount": {WorkloadSpec{Kind: KindWorker, Image: pinnedImage, ServiceAccount: "existing", ConfigRead: named(nil, nil)}, "configRead are mutually exclusive"},
	} {
		t.Run(name, func(t *testing.T) { mustFail(t, c.spec.Validate(ProfileFull), c.want) })
	}

	// Hosted workloads have no Kubernetes API access, so nothing to scope.
	mustFail(t, WorkloadSpec{Kind: KindWorker, Image: pinnedImage, ConfigRead: named(nil, nil)}.Validate(ProfileRestricted), "configRead")
}

func TestConfigReadNamesAny(t *testing.T) {
	for _, c := range []struct {
		c    *ConfigRead
		want bool
	}{
		{nil, false},
		{&ConfigRead{Scope: ConfigReadNamespace}, false},
		{&ConfigRead{Scope: ConfigReadNamed}, false},
		{&ConfigRead{Scope: ConfigReadNamed, ConfigMaps: []string{"a"}}, true},
		{&ConfigRead{Scope: ConfigReadNamed, Secrets: []string{"a"}}, true},
	} {
		if got := c.c.NamesAny(); got != c.want {
			t.Errorf("%+v.NamesAny() = %v, want %v", c.c, got, c.want)
		}
	}
}
