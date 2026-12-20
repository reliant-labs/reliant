package serverkit

import "testing"

func TestReleaseConfigFromEnv(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		env  map[string]string
		want ReleaseConfig
	}{
		{name: "nothing injected", want: ReleaseConfig{}},
		{
			name: "everything the render injects",
			env: map[string]string{
				EnvRelease: "20261216.211217-ee274516d5d8", EnvReleaseSeq: "1797455537",
				EnvMinClientRelease: "v1.4.0", EnvMinClientReleaseSeq: "1797000000",
			},
			want: ReleaseConfig{Release: "20261216.211217-ee274516d5d8", Seq: 1797455537, MinClientRelease: "v1.4.0", MinClientSeq: 1797000000},
		},
		{
			name: "an earlier render's service.version stands in for FORGE_RELEASE",
			env:  map[string]string{"OTEL_RESOURCE_ATTRIBUTES": "deployment.environment.name=prod,service.namespace=shop,service.version=v1.4.0%2Bbuild"},
			want: ReleaseConfig{Release: "v1.4.0+build"},
		},
		{
			name: "FORGE_RELEASE outranks service.version",
			env:  map[string]string{EnvRelease: "v2", "OTEL_RESOURCE_ATTRIBUTES": "service.version=v1"},
			want: ReleaseConfig{Release: "v2"},
		},
		{
			name: "malformed and negative sequences read as unknown",
			env:  map[string]string{EnvRelease: "v2", EnvReleaseSeq: "two", EnvMinClientRelease: "v1", EnvMinClientReleaseSeq: "-4"},
			want: ReleaseConfig{Release: "v2", MinClientRelease: "v1"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := releaseConfigFrom(func(k string) string { return tc.env[k] })
			if got != tc.want {
				t.Errorf("releaseConfigFrom = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestValidRelease(t *testing.T) {
	t.Parallel()
	long := make([]byte, maxReleaseLen+1)
	for i := range long {
		long[i] = 'a'
	}
	for in, want := range map[string]bool{
		"4f1c2a9b7d3e": true, "v1.4.0+build.7": true, "20261216.211217-ee274516d5d8": true, "a_b": true,
		"": false, "v1 4": false, "v1;x": false, "rel\n": false, string(long): false, string(long[:maxReleaseLen]): true,
	} {
		if got := validRelease(in); got != want {
			t.Errorf("validRelease(%q) = %v, want %v", in, got, want)
		}
	}
}
