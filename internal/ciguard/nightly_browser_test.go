package ciguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	yaml "gopkg.in/yaml.v3"
)

// Keep the scheduled browser lane mandatory: the runtime tests cannot detect
// nightly dropping the job, skipping installation, or ignoring its failures.
func TestNightlyBrowserSmoke(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "nightly.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			If              any `yaml:"if"`
			ContinueOnError any `yaml:"continue-on-error"`
			Defaults        struct {
				Run struct {
					Directory string `yaml:"working-directory"`
				} `yaml:"run"`
			} `yaml:"defaults"`
			Steps []struct {
				Run             string `yaml:"run"`
				Directory       string `yaml:"working-directory"`
				If              any    `yaml:"if"`
				ContinueOnError any    `yaml:"continue-on-error"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	job, ok := wf.Jobs["browser-smoke"]
	if !ok {
		t.Fatal("nightly must run browser-smoke")
	}
	if job.If != nil || job.ContinueOnError != nil {
		t.Fatal("browser-smoke must not be conditional or continue on error")
	}
	dependencies, chromium, browser := -1, -1, -1
	install := ""
	for i, step := range job.Steps {
		if step.If != nil || step.ContinueOnError != nil {
			t.Errorf("browser-smoke step %d must not be conditional or continue on error", i)
		}
		if step.Run == "" {
			continue
		}
		directory := step.Directory
		if directory == "" {
			directory = job.Defaults.Run.Directory
		}
		if directory != "web-runtime" {
			t.Errorf("browser-smoke step %d runs in %q, want web-runtime", i, directory)
		}
		switch {
		case strings.TrimSpace(step.Run) == "npm ci --no-audit --no-fund":
			dependencies = i
		case strings.Contains(step.Run, "npx playwright install --with-deps chromium"):
			chromium, install = i, step.Run
		case strings.TrimSpace(step.Run) == "npm run test:browser":
			browser = i
		}
	}
	if dependencies < 0 || chromium <= dependencies || browser <= chromium {
		t.Fatalf("require npm ci, Chromium installation, then test:browser; step indexes: %d, %d, %d", dependencies, chromium, browser)
	}

	t.Run("ChromiumInstallFailsClosed", func(t *testing.T) {
		// Execute the actual workflow step, without npm, network, or browsers.
		// PATH contains only this fake, so an altered command cannot install tools.
		bash, err := exec.LookPath("bash")
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		fake := "#!/bin/sh\nprintf '%s\\n' \"$*\" > \"$CALL_LOG\"\nexit 23\n"
		if err := os.WriteFile(filepath.Join(dir, "npx"), []byte(fake), 0o755); err != nil {
			t.Fatal(err)
		}
		log := filepath.Join(dir, "npx-args")
		cmd := exec.Command(bash, "--noprofile", "--norc", "-e", "-o", "pipefail", "-c", install)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + dir, "CALL_LOG=" + log}
		output, err := cmd.CombinedOutput()
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() == 0 {
			t.Fatalf("failed npx must fail the install step: err=%v output=%s", err, output)
		}
		args, err := os.ReadFile(log)
		if err != nil {
			t.Fatalf("install did not invoke npx: %v; output=%s", err, output)
		}
		if strings.TrimSpace(string(args)) != "playwright install --with-deps chromium" {
			t.Errorf("npx arguments = %q", args)
		}
		if !strings.Contains(string(output), "::error title=Chromium did not install::The browser smoke test did not run, so nothing is known about web-runtime in a browser.") {
			t.Errorf("failed install must explicitly report missing browser coverage: %s", output)
		}
	})
}
