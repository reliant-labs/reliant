package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/internal/atomicfile"
)

// credentialConfigKeys are the docker config.json keys that carry or point at
// credentials; the throwaway config drops them.
var credentialConfigKeys = []string{"auths", "credsStore", "credHelpers"}

// linkedDockerConfigEntries are the only entries of the user's docker config
// directory the throwaway one reaches: what docker needs to reach its daemon
// (contexts, with their TLS material) and to find its plugins and builders
// (cli-plugins, buildx). Everything else is left out, because an entry forge
// does not know may be a credential helper's or Docker Desktop's own state,
// and linking it would let the anonymous login read or rewrite it.
var linkedDockerConfigEntries = []string{"contexts", "cli-plugins", "buildx"}

// linkDockerConfigEntry makes one entry of the user's docker config reachable
// in the throwaway one; a seam so a test can refuse it as Windows does.
var linkDockerConfigEntry = os.Symlink

// isolateDockerConfig points DOCKER_CONFIG at a throwaway directory for an
// anonymous deploy, so the registry login it makes does not write a credential
// into the user's ~/.docker. Contexts, CLI plugins and buildx state stay
// reachable (populateIsolatedDockerConfig), so docker still finds its daemon
// and its plugins.
//
// keepCredentials says whether the user's own registry credentials are copied
// along. A site-only deploy builds no image, so it takes none: the throwaway
// holds only what the login writes. A deploy that builds a Dockerfile may need
// them to pull a private base image, so there they are kept. Even then the
// login to loginHost (the platform registry) is pinned to the throwaway file:
// an empty credHelpers entry for a host makes docker use the config file for it
// rather than the credsStore, so the anonymous credential never reaches the
// user's keychain or credential helper.
//
// It fails closed: when the throwaway config cannot be set up, it returns an
// error and the caller refuses the anonymous deploy before any login, rather
// than let the login reach the user's real config. With no DOCKER_CONFIG and
// no home directory there is no user config to copy, and the throwaway starts
// empty.
func isolateDockerConfig(keepCredentials bool, loginHost string) (restore func(), err error) {
	real := os.Getenv("DOCKER_CONFIG")
	if real == "" {
		if home, herr := os.UserHomeDir(); herr == nil {
			real = filepath.Join(home, ".docker")
		}
	}
	tmp, err := os.MkdirTemp("", "forge-docker-config-")
	if err != nil {
		return nil, fmt.Errorf("isolate the anonymous deploy's docker config: %w", err)
	}
	env, err := populateIsolatedDockerConfig(real, tmp, keepCredentials, loginHost)
	if err != nil {
		_ = os.RemoveAll(tmp)
		return nil, fmt.Errorf("isolate the anonymous deploy's docker config: %w", err)
	}
	env["DOCKER_CONFIG"] = tmp
	var undo []func()
	restore = func() {
		for _, u := range undo {
			u()
		}
		_ = os.RemoveAll(tmp)
	}
	for name, value := range env {
		prev, had := os.LookupEnv(name)
		if err := os.Setenv(name, value); err != nil {
			restore()
			return nil, fmt.Errorf("isolate the anonymous deploy's docker config: %w", err)
		}
		undo = append(undo, func() {
			if had {
				_ = os.Setenv(name, prev)
			} else {
				_ = os.Unsetenv(name)
			}
		})
	}
	return restore, nil
}

// populateIsolatedDockerConfig fills dst from the docker config directory src
// (none when src is empty): config.json (without its credential keys unless
// keepCredentials), and each of linkedDockerConfigEntries that exists, linked.
// No other entry is reached. It returns the environment docker needs besides
// DOCKER_CONFIG=dst.
//
// Where a link cannot be made (Windows refuses symlinks to a user without
// Developer Mode or the privilege), the entry is still reached, by what it is:
//
//   - contexts is a few small files that docker reads only from its config
//     directory, so it is copied. Without it a named context is "not found".
//   - cli-plugins holds binaries, often hundreds of megabytes, so docker is
//     told where they are (config.json's cliPluginsExtraDirs).
//   - buildx is live builder state, so buildx is told where it is
//     (BUILDX_CONFIG, unless the user set their own); a copy would go stale
//     and lose whatever the build recorded.
//
// A directory junction would need no privilege either, but it cannot reach a
// profile on a network share and needs Windows-only code; these are the docker
// CLI's own settings and one small copy.
//
// When credentials are kept, loginHost (if set) gets an empty credHelpers
// entry, so its login is stored in dst's config.json and nowhere else.
func populateIsolatedDockerConfig(src, dst string, keepCredentials bool, loginHost string) (map[string]string, error) {
	cfg, err := readDockerConfig(src)
	if err != nil {
		return nil, err
	}
	if !keepCredentials {
		for _, k := range credentialConfigKeys {
			delete(cfg, k)
		}
	} else if host, _, _ := strings.Cut(loginHost, "/"); host != "" {
		helpers, _ := cfg["credHelpers"].(map[string]any)
		if helpers == nil {
			helpers = map[string]any{}
		}
		helpers[host] = ""
		cfg["credHelpers"] = helpers
	}
	env := map[string]string{}
	if src != "" {
		// A link's target and the paths handed to docker must not depend on
		// where they are read from.
		if src, err = filepath.Abs(src); err != nil {
			return nil, err
		}
		for _, name := range linkedDockerConfigEntries {
			if err := reachDockerConfigEntry(src, dst, name, cfg, env); err != nil {
				return nil, err
			}
		}
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	if err := atomicfile.WriteFile(filepath.Join(dst, "config.json"), raw, 0o600); err != nil {
		return nil, err
	}
	return env, nil
}

// reachDockerConfigEntry makes src's directory name reachable from the
// throwaway config dst: linked, or else as populateIsolatedDockerConfig says,
// recorded in cfg or env.
func reachDockerConfigEntry(src, dst, name string, cfg map[string]any, env map[string]string) error {
	from, to := filepath.Join(src, name), filepath.Join(dst, name)
	info, err := os.Stat(from)
	switch {
	case os.IsNotExist(err):
		return nil
	case err != nil:
		return fmt.Errorf("read the docker %s directory: %w", name, err)
	case !info.IsDir():
		return nil // docker could not use it where it is either
	}
	linkErr := linkDockerConfigEntry(from, to)
	if linkErr == nil {
		return nil
	}
	switch name {
	case "cli-plugins":
		dirs, _ := cfg["cliPluginsExtraDirs"].([]any)
		cfg["cliPluginsExtraDirs"] = append(dirs, from)
	case "buildx":
		if os.Getenv("BUILDX_CONFIG") == "" {
			env["BUILDX_CONFIG"] = from
		}
	default:
		if err := copyDockerConfigDir(from, to, 0); err != nil {
			return fmt.Errorf("docker's %s could not be linked (%v) or copied from %s: %w", name, linkErr, from, err)
		}
	}
	return nil
}

// copyDockerConfigDir copies the directory src to dst, private to this user:
// a context's TLS key is in it. Links inside are followed, to a depth no
// context store reaches.
func copyDockerConfigDir(src, dst string, depth int) error {
	if depth > 8 {
		return fmt.Errorf("%s: nested too deeply (a link loop?)", src)
	}
	if err := os.Mkdir(dst, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		from, to := filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name())
		info, err := os.Stat(from)
		if err != nil {
			return err
		}
		switch {
		case info.IsDir():
			if err := copyDockerConfigDir(from, to, depth+1); err != nil {
				return err
			}
		case info.Mode().IsRegular():
			raw, err := os.ReadFile(from)
			if err != nil {
				return err
			}
			if err := atomicfile.WriteFile(to, raw, 0o600); err != nil {
				return err
			}
		}
	}
	return nil
}

// readDockerConfig is src's config.json as a map: empty when src is empty (no
// user config) or holds no config.json.
func readDockerConfig(src string) (map[string]any, error) {
	cfg := map[string]any{}
	if src == "" {
		return cfg, nil
	}
	raw, err := os.ReadFile(filepath.Join(src, "config.json"))
	if os.IsNotExist(err) {
		return cfg, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}
