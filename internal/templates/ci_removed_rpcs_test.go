package templates

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func removedRPCsData() CIWorkflowData {
	return CIWorkflowData{ProjectName: "demo", PermContents: "read", ForgeVersion: "v1.65.0", RPCCallsEnv: "prod"}
}

type removedRPCsJob struct {
	Env   map[string]string   `yaml:"env"`
	Steps []protoBreakingStep `yaml:"steps"`
}

func renderRemovedRPCsJob(t *testing.T, data CIWorkflowData) (removedRPCsJob, bool) {
	t.Helper()
	var wf struct {
		Jobs map[string]removedRPCsJob `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(renderCIText(t, "proto-breaking.yml.tmpl", data)), &wf); err != nil {
		t.Fatal(err)
	}
	if _, ok := wf.Jobs["buf-breaking"]; !ok {
		t.Fatal("proto-breaking.yml lost its buf-breaking job")
	}
	job, ok := wf.Jobs["removed-rpcs"]
	return job, ok
}

// The job needs a hosted env to ask and a forge that has the command. Without
// either the file is byte for byte what it was, which the
// buf-breaking-idempotency codemod relies on: it appends this template's tail
// to files projects own.
func TestRemovedRPCsJob_OnlyWithAnEnvAndAForgeThatHasIt(t *testing.T) {
	plain := renderCIText(t, "proto-breaking.yml.tmpl", CIWorkflowData{PermContents: "read"})
	for name, tc := range map[string]struct {
		version, env string
		want         bool
	}{
		"hosted env, new forge":     {"v1.65.0", "prod", true},
		"hosted env, older forge":   {"v1.64.0", "prod", false},
		"hosted env, unknown forge": {"", "prod", false},
		"no hosted env":             {"v1.65.0", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			data := CIWorkflowData{PermContents: "read", ForgeVersion: tc.version, RPCCallsEnv: tc.env}
			if _, ok := renderRemovedRPCsJob(t, data); ok != tc.want {
				t.Fatalf("removed-rpcs job rendered = %v, want %v", ok, tc.want)
			}
			if out := renderCIText(t, "proto-breaking.yml.tmpl", data); !tc.want && out != plain {
				t.Errorf("proto-breaking.yml changed though it has no removed-rpcs job:\n%s", out)
			}
		})
	}
}

// Without the token (never set, or a PR from a fork) the job says it did not
// check, and ends green. It never holds the deploy token.
func TestRemovedRPCsJob_SaysSoWithoutTheToken(t *testing.T) {
	job, ok := renderRemovedRPCsJob(t, removedRPCsData())
	if !ok || len(job.Steps) < 2 {
		t.Fatalf("no removed-rpcs job with steps: %+v", job)
	}
	if got := job.Env["FORGE_CONTROL_PLANE_TOKEN"]; got != "${{ secrets.FORGE_OBS_TOKEN }}" {
		t.Errorf("token = %q, want the FORGE_OBS_TOKEN secret", got)
	}
	if s := job.Steps[0]; s.If != "env.FORGE_CONTROL_PLANE_TOKEN == ''" || !strings.Contains(s.Run, "::notice::Not checked") {
		t.Errorf("the first step must be the no-token notice, got %+v", s)
	}
	for _, s := range job.Steps[1:] {
		if s.If != "env.FORGE_CONTROL_PLANE_TOKEN != ''" {
			t.Errorf("step %q (%s) runs without the token", s.Name, s.Uses)
		}
	}
}

// The check step run for real against a git history and a stand-in forge: the
// verdict's exit status is the step's, an override comes from a commit
// trailer as one argument whatever it holds, and the summary has the output.
// A forge without the command is a notice; one that does not run is a failure.
func TestRemovedRPCsJob_Script(t *testing.T) {
	if testing.Short() {
		t.Skip("execs git and bash; runs in task test")
	}
	job, _ := renderRemovedRPCsJob(t, removedRPCsData())
	script := job.Steps[len(job.Steps)-1].Run
	const hostile = `ACME moved; "$(touch pwned)" '--backend local'`
	for _, tc := range []struct {
		name, trailer, exit string
		wantArgs            []string // nil: the command must not run
		verbs, helpExit     string   // what forge obs --help lists and exits with
	}{
		{"pass", "", "0", []string{"obs", "removed-rpcs", "prod", "--base", "origin/main", "--head", "HEAD"}, "", ""},
		{"still called", "", "1", []string{"obs", "removed-rpcs", "prod", "--base", "origin/main", "--head", "HEAD"}, "", ""},
		{"cannot tell fails too", "", "2", []string{"obs", "removed-rpcs", "prod", "--base", "origin/main", "--head", "HEAD"}, "", ""},
		{"override", hostile, "0", []string{"obs", "removed-rpcs", "prod", "--base", "origin/main", "--head", "HEAD", "--override-removed-rpcs=" + hostile}, "", ""},
		{"a forge without the command", "", "0", nil, "  profile        Export a profile; see removed-rpcs", "0"},
		{"a forge that does not run", "", "3", nil, "", "3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, bin := t.TempDir(), t.TempDir()
			verbs, helpExit := tc.verbs, tc.helpExit
			if tc.wantArgs != nil {
				verbs, helpExit = "  removed-rpcs   May this change remove its rpcs?", "0"
			}
			fake := "#!/bin/sh\nif [ \"$*\" = 'obs --help' ]; then echo \"$FAKE_VERBS\"; exit \"$FAKE_HELP_EXIT\"; fi\nfor a in \"$@\"; do printf '%s\\n' \"$a\" >>\"$ARGS_FILE\"; done\necho verdict\nexit \"$FAKE_EXIT\"\n"
			if err := os.WriteFile(filepath.Join(bin, "forge"), []byte(fake), 0o755); err != nil {
				t.Fatal(err)
			}
			args, summary := filepath.Join(bin, "args"), filepath.Join(bin, "summary")
			env := append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "BASE_REF=main", "ARGS_FILE="+args,
				"GITHUB_STEP_SUMMARY="+summary, "FAKE_EXIT="+tc.exit, "FAKE_VERBS="+verbs, "FAKE_HELP_EXIT="+helpExit, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull,
				"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
			run := func(name string, argv ...string) ([]byte, error) {
				cmd := exec.Command(name, argv...)
				cmd.Dir, cmd.Env = dir, env
				return cmd.CombinedOutput()
			}
			git := func(argv ...string) {
				t.Helper()
				if out, err := run("git", argv...); err != nil {
					t.Fatalf("git %v: %v\n%s", argv, err, out)
				}
			}
			git("init", "-q")
			// A trailer already on the base branch overrides nothing here.
			git("commit", "-q", "--allow-empty", "-m", "base", "--trailer", "Override-Removed-RPCs: an older removal")
			git("update-ref", "refs/remotes/origin/main", "HEAD")
			git("commit", "-q", "--allow-empty", "-m", "drop an rpc")
			if tc.trailer != "" {
				git("commit", "-q", "--allow-empty", "-m", "say why", "--trailer", "Override-Removed-RPCs: "+tc.trailer)
			}
			out, err := run("bash", "-c", script)
			code := "0"
			if ee, ok := err.(*exec.ExitError); ok {
				code = string(rune('0' + ee.ExitCode()))
			} else if err != nil {
				t.Fatal(err)
			}
			if code != tc.exit {
				t.Errorf("exit %s, want %s\n%s", code, tc.exit, out)
			}
			got, err := os.ReadFile(args)
			if tc.wantArgs == nil {
				if err == nil {
					t.Errorf("forge ran with:\n%s", got)
				}
				if said := strings.Contains(string(out), "::notice::Not checked"); said != (tc.exit == "0") {
					t.Errorf("notice printed = %v with exit %s:\n%s", said, tc.exit, out)
				}
				return
			}
			if err != nil {
				t.Fatalf("forge was not run: %v\n%s", err, out)
			}
			if want := strings.Join(tc.wantArgs, "\n") + "\n"; string(got) != want {
				t.Errorf("forge ran with:\n%s\nwant:\n%s", got, want)
			}
			if sum, _ := os.ReadFile(summary); !strings.Contains(string(sum), "verdict") {
				t.Errorf("job summary = %q, want the command's output", sum)
			}
			if _, err := os.Stat(filepath.Join(dir, "pwned")); err == nil {
				t.Error("the override reason was run as shell")
			}
		})
	}
}
