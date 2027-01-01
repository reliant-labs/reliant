package ciguard

import (
	"fmt"
	"os"
	"strings"
	"testing"

	yaml "gopkg.in/yaml.v3"
)

type nodeTestStep struct {
	Uses            string            `yaml:"uses"`
	Run             string            `yaml:"run"`
	If              string            `yaml:"if"`
	ContinueOnError bool              `yaml:"continue-on-error"`
	With            map[string]string `yaml:"with"`
}

func goTestNodeProvisioning(raw []byte) error {
	var wf struct {
		Jobs map[string]struct {
			Steps []nodeTestStep `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		return err
	}
	for _, name := range []string{"test-short", "test", "test-cli", "test-short-warm"} {
		j, ok := wf.Jobs[name]
		if !ok {
			return fmt.Errorf("missing Go test job %s", name)
		}
		ready, tested := false, false
		for _, step := range j.Steps {
			if strings.HasPrefix(step.Uses, "actions/setup-node@") {
				ready = step.With["node-version"] == "22" && step.If == "" && !step.ContinueOnError
			}
			if strings.Contains(step.Run, "scripts/ci-test-shard.sh") || strings.Contains(step.Run, "scripts/ci-test-full-shard.sh") {
				tested = true
				if !ready {
					return fmt.Errorf("%s must unconditionally provision Node 22 before Go test execution", name)
				}
			}
		}
		if !tested {
			return fmt.Errorf("%s has no recognized Go test execution", name)
		}
	}
	return nil
}

func TestGoTestJobsProvisionNode22(t *testing.T) {
	raw, err := os.ReadFile(ciWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	if err := goTestNodeProvisioning(raw); err != nil {
		t.Fatal(err)
	}
}

func TestGoTestNodeProvisioningRejectsRegressions(t *testing.T) {
	for _, name := range []string{"test-short", "test", "test-cli", "test-short-warm"} {
		for _, regression := range []string{"missing", "old", "late", "conditional", "optional"} {
			t.Run(name+"/"+regression, func(t *testing.T) {
				var raw strings.Builder
				raw.WriteString("jobs:\n")
				for _, job := range []string{"test-short", "test", "test-cli", "test-short-warm"} {
					raw.WriteString("  " + job + ":\n    steps:\n")
					setup := "      - uses: actions/setup-node@v7\n        with:\n          node-version: 22\n"
					test := "      - run: scripts/ci-test-shard.sh 0 1\n"
					if job == name {
						switch regression {
						case "missing":
							setup = ""
						case "old":
							setup = strings.ReplaceAll(setup, "22", "20")
						case "late":
							raw.WriteString(test)
						case "conditional":
							setup += "        if: runner.os == 'Linux'\n"
						case "optional":
							setup += "        continue-on-error: true\n"
						}
					}
					raw.WriteString(setup + test)
				}
				if err := goTestNodeProvisioning([]byte(raw.String())); err == nil {
					t.Fatal("accepted broken Node provisioning")
				}
			})
		}
	}
}
