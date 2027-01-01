package cli

import (
	"testing"
)

const signInPlaybookID = "v1.15.0/sign-in-opt-out"

// The sign-in opt-out playbook is listed, its detection runs the in-process
// detector, and generate's warning names the playbook by the path the skill
// loader serves.
func TestV1150SignInPlaybook_IsListed(t *testing.T) {
	metas, err := loadMigrationMetas()
	if err != nil {
		t.Fatalf("loadMigrationMetas: %v", err)
	}
	for _, m := range metas {
		if m.ID != signInPlaybookID {
			continue
		}
		if m.Version != "v1.15.0" || m.SkillPath != signInOptOutPlaybook {
			t.Errorf("meta = %+v; generate's warning names %q", m, signInOptOutPlaybook)
		}
		return
	}
	t.Fatalf("no shipped playbook %s", signInPlaybookID)
}

// projectHasUnusedSignIn offers the playbook to a project that still carries
// the broker and signs nobody in through a browser — and to nobody else.
func TestProjectHasUnusedSignIn(t *testing.T) {
	t.Parallel()
	const (
		forgeYAML  = "name: demo\nmodule_path: example.com/demo\n"
		devMainK   = "import forge\n_workloads = []\n"
		broker     = "package app\n"
		noSignInDK = "import forge\n\n# forge:auth-mode none\n"
	)
	for name, tc := range map[string]struct {
		files map[string]string
		want  bool
	}{
		"backend-only with the broker (Ranger)": {
			files: map[string]string{"forge.yaml": forgeYAML, "deploy/kcl/dev/main.k": devMainK, "internal/app/login_broker.go": broker},
			want:  true,
		},
		"backend-only with only idp-steps.yaml": {
			files: map[string]string{"forge.yaml": forgeYAML, "deploy/kcl/dev/main.k": devMainK, "idp-steps.yaml": "steps: []\n"},
			want:  true,
		},
		"backend-only, already removed": {
			files: map[string]string{"forge.yaml": forgeYAML + "features:\n  sign_in: false\n", "deploy/kcl/dev/main.k": devMainK},
			want:  false,
		},
		"pinned off but the broker is still here": {
			files: map[string]string{"forge.yaml": forgeYAML + "features:\n  sign_in: false\n", "deploy/kcl/dev/main.k": devMainK, "internal/app/login_broker.go": broker},
			want:  true,
		},
		"pinned on: an app outside the repo signs in": {
			files: map[string]string{"forge.yaml": forgeYAML + "features:\n  sign_in: true\n", "deploy/kcl/dev/main.k": devMainK, "internal/app/login_broker.go": broker},
			want:  false,
		},
		"identity declared": {
			files: map[string]string{"forge.yaml": forgeYAML, "deploy/kcl/dev/main.k": devMainK, "deploy/kcl/identity.k": "import forge\n", "internal/app/login_broker.go": broker},
			want:  false,
		},
		"legacy dev IdP": {
			files: map[string]string{"forge.yaml": forgeYAML, "deploy/kcl/dev/main.k": "infra = [forge.HostInfra {name = \"idp\", engine = \"zitadel\"}]\n", "internal/app/login_broker.go": broker},
			want:  false,
		},
		"a frontend with no identity.k may use its own issuer": {
			files: map[string]string{"forge.yaml": forgeYAML, "deploy/kcl/dev/main.k": devMainK, "internal/app/login_broker.go": broker, "frontends/web/next.config.ts": "export default {}\n"},
			want:  false,
		},
		"a frontend created --auth-mode none": {
			files: map[string]string{"forge.yaml": forgeYAML, "deploy/kcl/dev/main.k": noSignInDK, "internal/app/login_broker.go": broker, "frontends/web/next.config.ts": "export default {}\n"},
			want:  true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeTree(t, dir, tc.files)
			if got := projectHasUnusedSignIn(dir); got != tc.want {
				t.Errorf("projectHasUnusedSignIn = %v, want %v", got, tc.want)
			}
		})
	}
}
