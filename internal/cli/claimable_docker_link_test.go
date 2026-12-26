package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// refuseLinks makes every link fail as Windows does for a user without
// Developer Mode or the symlink privilege.
func refuseLinks(t *testing.T) {
	t.Helper()
	old := linkDockerConfigEntry
	linkDockerConfigEntry = func(string, string) error {
		return errors.New("symlink: a required privilege is not held by the client")
	}
	t.Cleanup(func() { linkDockerConfigEntry = old })
}

// userDockerConfig is a docker config directory with a named context and its
// TLS key, an installed plugin, a buildx builder, and stored credentials.
func userDockerConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"config.json":                     `{"auths":{"ghcr.io":{"auth":"c2VjcmV0"}},"credsStore":"desktop","currentContext":"remote","cliPluginsExtraDirs":["/opt/plugins"]}`,
		"contexts/meta/abc/meta.json":     `{"Name":"remote"}`,
		"contexts/tls/abc/docker/key.pem": "PRIVATE",
		"cli-plugins/docker-buildx":       "binary",
		"buildx/current":                  `{"Name":"mybuilder"}`,
		"scout/token.json":                "secret-state",
	} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// When the entries cannot be linked, docker still reaches its context, its
// plugins and its builders: the deploy failed on Windows without them.
func TestIsolatedDockerConfigWorksWhereLinksAreRefused(t *testing.T) {
	refuseLinks(t)
	user := userDockerConfig(t)
	t.Setenv("DOCKER_CONFIG", user)
	t.Setenv("BUILDX_CONFIG", "")
	os.Unsetenv("BUILDX_CONFIG")

	restore, err := isolateDockerConfig(false, "registry.example.com")
	if err != nil {
		t.Fatal(err)
	}
	dir := os.Getenv("DOCKER_CONFIG")

	for name, want := range map[string]string{
		"contexts/meta/abc/meta.json":     `{"Name":"remote"}`,
		"contexts/tls/abc/docker/key.pem": "PRIVATE",
	} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want the user's", name, got, err)
			continue
		}
		if info, _ := os.Stat(path); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Errorf("%s is mode %o, want 600: it is private key material", name, info.Mode().Perm())
		}
	}

	// Plugins and builder state are used where they are, not copied.
	raw, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		CLIPluginsExtraDirs []string `json:"cliPluginsExtraDirs"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if want := []string{"/opt/plugins", filepath.Join(user, "cli-plugins")}; !slices.Equal(cfg.CLIPluginsExtraDirs, want) {
		t.Errorf("cliPluginsExtraDirs = %q, want %q", cfg.CLIPluginsExtraDirs, want)
	}
	if got, want := os.Getenv("BUILDX_CONFIG"), filepath.Join(user, "buildx"); got != want {
		t.Errorf("BUILDX_CONFIG = %q, want %q", got, want)
	}
	for _, leaked := range []string{"auths", "credsStore", "c2VjcmV0"} {
		if strings.Contains(string(raw), leaked) {
			t.Errorf("the throwaway config carries %q: %s", leaked, raw)
		}
	}
	for _, absent := range []string{"cli-plugins", "buildx", "scout"} {
		if _, err := os.Lstat(filepath.Join(dir, absent)); !os.IsNotExist(err) {
			t.Errorf("the throwaway config holds %s (err=%v)", absent, err)
		}
	}

	restore()
	if v, ok := os.LookupEnv("BUILDX_CONFIG"); ok {
		t.Errorf("BUILDX_CONFIG = %q after restore, want it unset", v)
	}
	if _, err := os.Stat(filepath.Join(user, "contexts", "meta", "abc", "meta.json")); err != nil {
		t.Errorf("removing the throwaway touched the user's contexts: %v", err)
	}
}

// A BUILDX_CONFIG the user set is theirs.
func TestIsolatedDockerConfigKeepsTheUsersBuildxConfig(t *testing.T) {
	refuseLinks(t)
	t.Setenv("DOCKER_CONFIG", userDockerConfig(t))
	t.Setenv("BUILDX_CONFIG", "/elsewhere")

	restore, err := isolateDockerConfig(false, "registry.example.com")
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	if got := os.Getenv("BUILDX_CONFIG"); got != "/elsewhere" {
		t.Errorf("BUILDX_CONFIG = %q, want the user's", got)
	}
}

// Neither linked nor copied is an error that says so, not a later docker
// failure about a missing context.
func TestIsolatedDockerConfigReportsAContextItCannotCopy(t *testing.T) {
	refuseLinks(t)
	user := userDockerConfig(t)
	// A dangling link cannot be read, whoever runs the test.
	broken := filepath.Join(user, "contexts", "meta", "abc", "broken.json")
	if err := os.Symlink(filepath.Join(user, "gone"), broken); err != nil {
		t.Skipf("this host cannot create symlinks: %v", err)
	}
	t.Setenv("DOCKER_CONFIG", user)

	restore, err := isolateDockerConfig(false, "registry.example.com")
	if err == nil {
		restore()
		t.Fatal("a context that could not be copied was accepted")
	}
	for _, want := range []string{"contexts", "privilege is not held", "broken.json"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if got := os.Getenv("DOCKER_CONFIG"); got != user {
		t.Errorf("DOCKER_CONFIG = %q after a failed isolation, want %q", got, user)
	}
}
