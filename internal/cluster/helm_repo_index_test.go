package cluster

// A chart from a repository URL renders although this machine's helm
// repository list has an entry with no cached index (runHelmTemplate).

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// listedHelm installs a `helm` that says withList on stderr and fails while
// this machine's repository list is in force, and runs without otherwise. It
// logs one line per run.
func listedHelm(t *testing.T, withList, without string) (runs func() []string) {
	t.Helper()
	requirePOSIXFake(t, "helm")
	dir := t.TempDir()
	list, log := filepath.Join(dir, "repositories.yaml"), filepath.Join(dir, "log")
	script := `#!/bin/sh
if [ "$HELM_REPOSITORY_CONFIG" = "` + list + `" ]; then
  echo list >> "` + log + `"
  echo "` + withList + `" >&2
  exit 1
fi
if [ -e "$HELM_REPOSITORY_CONFIG" ]; then echo "a list exists" >&2; exit 1; fi
echo none >> "` + log + `"
` + without + "\n"
	for name, body := range map[string]string{"helm": script, "repositories.yaml": "repositories: []\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HELM_REPOSITORY_CONFIG", list)
	return func() []string {
		data, _ := os.ReadFile(log)
		return strings.Fields(string(data))
	}
}

func TestHelmTemplate_MissingIndexOfAListedRepository(t *testing.T) {
	const (
		missing = "Error: no cached repo found. (try 'helm repo update'): open /c/other-index.yaml: no such file or directory"
		renders = `printf 'apiVersion: v1\nkind: ConfigMap\n'`
	)
	repoChart := HelmChartSpec{Name: "cm", Chart: "cm", Repo: "https://charts.test", Version: "v1", Namespace: "cm"}
	ociChart := HelmChartSpec{Name: "cm", OCI: "oci://charts.test/cm", Version: "v1", Namespace: "cm"}
	for name, c := range map[string]struct {
		spec              HelmChartSpec
		withList, without string
		runs              string
		wantErr           []string // empty: it renders
	}{
		"renders without the list":     {repoChart, missing, renders, "list none", nil},
		"another error is not retried": {repoChart, "Error: chart \\\"cm\\\" not found", renders, "list", []string{"not found"}},
		"an OCI chart is not retried":  {ociChart, missing, renders, "list", []string{"no cached repo found"}},
		"both runs fail": {repoChart, missing, `echo "Error: second" >&2; exit 1`, "list none",
			[]string{"other-index.yaml", "Error: second", "`helm repo update`", "`helm repo remove <name>`", "only this machine's list"}},
		"the same error again is not retried": {repoChart, missing, `echo "` + missing + `" >&2; exit 1`, "list none", []string{"failed too"}},
	} {
		for pass, render := range map[string]func(context.Context, HelmChartSpec) (string, error){
			"chart": helmTemplate, "crds": helmTemplateIncludeCRDs,
		} {
			t.Run(name+"/"+pass, func(t *testing.T) {
				runs := listedHelm(t, c.withList, c.without)
				stdout := os.Stdout
				said, ferr := os.Create(filepath.Join(t.TempDir(), "stdout"))
				if ferr != nil {
					t.Fatal(ferr)
				}
				os.Stdout = said
				out, err := render(t.Context(), c.spec)
				os.Stdout = stdout
				_ = said.Close()
				printed, _ := os.ReadFile(said.Name())
				if got := strings.Join(runs(), " "); got != c.runs {
					t.Errorf("helm ran %q, want %q", got, c.runs)
				}
				if len(printed) != 0 {
					t.Errorf("the deploy printed %q", printed)
				}
				if len(c.wantErr) == 0 {
					if err != nil || !strings.Contains(out, "ConfigMap") {
						t.Fatalf("render = %q, %v", out, err)
					}
					return
				}
				if err == nil {
					t.Fatal("the render succeeded")
				}
				for _, want := range c.wantErr {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error lacks %q:\n%v", want, err)
					}
				}
			})
		}
	}
}
