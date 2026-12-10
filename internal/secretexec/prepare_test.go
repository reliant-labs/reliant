// Copyright (c) 2025 Reliant Labs

package secretexec

import "testing"

func TestCheckEnvVar(t *testing.T) {
	for _, ok := range []string{"CLOUDFLARE_API_TOKEN", "GITHUB_TOKEN", "_X", "token2"} {
		if err := CheckEnvVar(ok); err != nil {
			t.Errorf("CheckEnvVar(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"", "2X", "A-B", "A=B", "A B", "PATH", "path", "HOME", "LD_PRELOAD", "DYLD_INSERT_LIBRARIES", "RELIANT_CHAT_ID", "BASH_ENV"} {
		if err := CheckEnvVar(bad); err == nil {
			t.Errorf("CheckEnvVar(%q) = nil, want a refusal", bad)
		}
	}
}
