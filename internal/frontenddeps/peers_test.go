package frontenddeps

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPnpmStrictPeersScope(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		want  bool
	}{
		"independent workspace": {files: map[string]string{
			"pnpm-workspace.yaml":               "strictPeerDependencies: true\n",
			"frontends/web/pnpm-workspace.yaml": "strictPeerDependencies: false\n",
		}},
		"workspace without policy does not inherit": {files: map[string]string{
			".npmrc":                            "strict-peer-dependencies=true\n",
			"frontends/web/pnpm-workspace.yaml": "packages: []\n",
		}},
		"workspace member uses root": {files: map[string]string{
			"pnpm-workspace.yaml": "packages: [frontends/*]\nstrictPeerDependencies: true\n",
		}, want: true},
		"workspace npmrc": {files: map[string]string{
			"pnpm-workspace.yaml": "packages: [frontends/*]\n",
			".npmrc":              "strict-peer-dependencies=true\n",
		}, want: true},
		"yaml false overrides npmrc": {files: map[string]string{
			"frontends/web/pnpm-workspace.yaml": "strictPeerDependencies: false\n",
			"frontends/web/.npmrc":              "strict-peer-dependencies=true\n",
		}},
		"local npmrc without workspace": {files: map[string]string{
			"frontends/web/.npmrc": "strict-peer-dependencies=true\n",
		}, want: true},
		"ancestor npmrc without workspace is unrelated": {files: map[string]string{
			".npmrc": "strict-peer-dependencies=true\n",
		}},
		"last npmrc value wins": {files: map[string]string{
			"frontends/web/.npmrc": "strict-peer-dependencies=true\nstrict-peer-dependencies=false\n",
		}},
		"dev bridge install": {files: map[string]string{
			"pnpm-workspace.yaml":               PnpmBridgeMarker + "\npackages: [frontends/*]\nstrictPeerDependencies: true\n",
			"frontends/web/pnpm-workspace.yaml": "strictPeerDependencies: false\n",
		}, want: true},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			frontend := filepath.Join(root, "frontends", "web")
			if err := os.MkdirAll(frontend, 0o755); err != nil {
				t.Fatal(err)
			}
			for rel, body := range tc.files {
				if err := os.WriteFile(filepath.Join(root, rel), []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if got := pnpmStrictPeers(frontend, root); got != tc.want {
				t.Errorf("pnpmStrictPeers = %v, want %v", got, tc.want)
			}
		})
	}
}
