package scaffold

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cli/factory"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/scratchmod"
)

// The command writes the test once, prints one document under --json, and
// neither overwrites the user's file nor quotes telemetry when it fails.
func TestRegressionTestCommand(t *testing.T) {
	if testing.Short() {
		t.Skip("type-checks a module; runs in task test")
	}
	forge, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(filepath.Join(forge, "internal", "regressiontest", "testdata", "shop"))); err != nil {
		t.Fatal(err)
	}
	if err := scratchmod.Write(forge, dir, "example.com/shop"); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	run := func(procedure string, args ...string) (string, error) {
		f := &factory.Factory{ReadIssue: func(*cobra.Command, string, string) (obsbackend.GetIssueResult, obsbackend.TraceResult, error) {
			return obsbackend.GetIssueResult{
				Issue:       obsbackend.Issue{ID: "7f3a91c2-0000-4000-8000-000000000001", Title: "jane@example.com"},
				LatestEvent: &obsbackend.IssueEvent{Message: "jane@example.com", Attributes: map[string]string{"procedure": procedure}},
			}, obsbackend.TraceResult{}, nil
		}}
		cmd := newRegressionTestCmd(f)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(append([]string{"7f3a91c2", "prod"}, args...))
		err := cmd.Execute()
		if strings.Contains(out.String(), "jane") {
			t.Errorf("the output quotes telemetry:\n%s", out.String())
		}
		return out.String(), err
	}

	if _, err := run("/jane.v1.Doe/Get"); err == nil || strings.Contains(err.Error(), "jane") {
		t.Errorf("an rpc of another project: err = %v", err)
	}
	const place, file = "/services.orders.v1.OrdersService/PlaceOrder", "internal/handlers/orders/regression_7f3a91c2_test.go"
	out, err := run(place, "--json")
	if err != nil {
		t.Fatal(err, out)
	}
	var doc regressionTestDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("--json printed no document: %v\n%s", err, out)
	}
	if !doc.OK || doc.File != file || doc.Target.Procedure != place || doc.Failure.Match != "none" || len(doc.Inputs) == 0 || doc.Inputs[0].Recorded != "nothing" {
		t.Errorf("document = %+v", doc)
	}
	if err := os.WriteFile(file, []byte("package orders_test // mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := run(place); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("an existing test: err = %v", err)
	}
	if got, _ := os.ReadFile(file); string(got) != "package orders_test // mine\n" {
		t.Errorf("the user's test was overwritten:\n%s", got)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if out, err = run(place); err != nil || !strings.Contains(out, "go test ./internal/handlers/orders -run TestRegression_7f3a91c2") ||
		!strings.Contains(out, "no match possible") || !strings.Contains(out, `means "not reproduced", not "fixed"`) {
		t.Errorf("text output (err %v):\n%s", err, out)
	}
}
