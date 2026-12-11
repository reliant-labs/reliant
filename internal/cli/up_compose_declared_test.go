package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const composeWithoutMinIO = `services:
  postgres:
    image: postgres
  clickstack:
    image: clickstack
`

func writeCompose(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRefuseUndeclaredComposeServices_RequiredFailsNamingTheFix(t *testing.T) {
	dir := t.TempDir()
	writeCompose(t, dir, "docker-compose.yml", composeWithoutMinIO)
	e := &KCLEntities{Workloads: []WorkloadEntity{
		optHostWL("api"),
		optComposeWL("postgres", false),
		optComposeWL("minio", false),
		optComposeWL("clickstack", true),
	}}
	err := refuseUndeclaredComposeServices(e, dir, "dev", nil, &bytes.Buffer{})
	if err == nil {
		t.Fatal("a required compose service the file does not define must fail before anything starts")
	}
	for _, want := range []string{"minio (in docker-compose.yml)", "deploy/kcl/dev/main.k", "project upgrade", "--check"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
	for _, defined := range []string{"postgres,", "clickstack"} {
		if strings.Contains(err.Error(), defined) {
			t.Errorf("the error names %q, which the file defines: %v", defined, err)
		}
	}
	if got := workloadNames(e); got != "api,postgres,minio,clickstack" {
		t.Errorf("a failed run must not mutate the env: %s", got)
	}
}

func TestRefuseUndeclaredComposeServices_OptionalIsSkippedWithDependents(t *testing.T) {
	dir := t.TempDir()
	writeCompose(t, dir, "docker-compose.yml", "services:\n  postgres:\n    image: postgres\n")
	e := &KCLEntities{Workloads: []WorkloadEntity{
		optHostWL("api"),
		optComposeWL("postgres", false),
		optComposeWL("clickstack", true),
		optComposeWL("alertmanager", true),
		optHostWL("alerts", "clickstack", "alertmanager"),
	}}
	var out bytes.Buffer
	if err := refuseUndeclaredComposeServices(e, dir, "dev", nil, &out); err != nil {
		t.Fatalf("optional services the file lacks must not fail the run: %v", err)
	}
	if got := workloadNames(e); got != "api,postgres" {
		t.Errorf("kept %q, want api,postgres", got)
	}
	if got := strings.Join(e.OptionalSkipped, ","); got != "alertmanager,alerts,clickstack" {
		t.Errorf("OptionalSkipped = %q", got)
	}
	for _, want := range []string{"alertmanager, clickstack", "alerts, which need them", "project upgrade", "_observability = False"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("warning lacks %q:\n%s", want, out.String())
		}
	}
}

func TestRefuseUndeclaredComposeServices_StaysOutOfTheWay(t *testing.T) {
	for name, tc := range map[string]struct {
		file, body string
		wl         WorkloadEntity
		targets    []string
	}{
		"every service defined": {"docker-compose.yml", composeWithoutMinIO, optComposeWL("clickstack", true), nil},
		"no compose file":       {"", "", optComposeWL("minio", false), nil},
		"unparseable file":      {"docker-compose.yml", "services: [", optComposeWL("minio", false), nil},
		"file includes others":  {"docker-compose.yml", "include:\n  - infra.yml\nservices:\n  app: {}\n", optComposeWL("minio", false), nil},
		"out of --target scope": {"docker-compose.yml", composeWithoutMinIO, optComposeWL("minio", false), []string{"api"}},
		"another file defines it": {"infra.yml", "services:\n  minio:\n    image: minio\n",
			WorkloadEntity{Name: "minio", Runtime: RuntimeEntity{Type: RuntimeCompose, Compose: &ComposeRuntime{Service: "minio", File: "infra.yml"}}}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.file != "" {
				writeCompose(t, dir, tc.file, tc.body)
			}
			e := &KCLEntities{Workloads: []WorkloadEntity{optHostWL("api"), tc.wl}}
			var out bytes.Buffer
			if err := refuseUndeclaredComposeServices(e, dir, "dev", tc.targets, &out); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(e.Workloads) != 2 || out.Len() != 0 {
				t.Errorf("the check acted: workloads %s, output %q", workloadNames(e), out.String())
			}
		})
	}
}
