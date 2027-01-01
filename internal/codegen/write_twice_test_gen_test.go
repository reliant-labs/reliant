package codegen

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWantsWriteTwiceTest(t *testing.T) {
	for _, tc := range []struct {
		m    Method
		want bool
	}{
		{Method{Name: "CloseOrder", Idempotent: true}, true},
		{Method{Name: "CloseOrder"}, false},
		{Method{Name: "GetOrder", Idempotent: true}, false},
		{Method{Name: "Preview", Idempotent: true, NoSideEffects: true}, false},
		{Method{Name: "Upload", Idempotent: true, ClientStreaming: true}, false},
		{Method{Name: "Tail", Idempotent: true, ServerStreaming: true}, false},
	} {
		if got := wantsWriteTwiceTest(tc.m); got != tc.want {
			t.Errorf("wantsWriteTwiceTest(%+v) = %v, want %v", tc.m, got, tc.want)
		}
	}
}

// Only an rpc still on forge's stub gets the test: beside a finished handler
// it would turn an existing project's suite red on upgrade.
func TestWriteWriteTwiceTests(t *testing.T) {
	svc := scaffoldSplitService()
	for i := range svc.Methods {
		svc.Methods[i].Idempotent = svc.Methods[i].Name != "SubmitPrescription"
	}
	withDB := BootstrapTestServiceData{Package: "admin", FieldName: "Admin", HasDB: true}
	submit, ship := WriteTwiceTestFileName("SubmitOrder"), WriteTwiceTestFileName("ShipOrder")

	for _, tc := range []struct {
		name       string
		harness    BootstrapTestServiceData
		migrations bool
		want       map[string]bool
	}{
		{"stub only", withDB, true, map[string]bool{submit: true}},
		{"no test database", BootstrapTestServiceData{Package: "admin", FieldName: "Admin"}, true, nil},
		{"no migrations", withDB, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			projectDir := t.TempDir()
			dir := filepath.Join(projectDir, "internal", "handlers", "admin")
			if err := GenerateServiceStub(svc, dir); err != nil {
				t.Fatal(err)
			}
			implemented := "package admin\n\nfunc (s *Service) ShipOrder() error { return nil }\n"
			if err := os.WriteFile(filepath.Join(dir, RPCHandlerFileName("ShipOrder")), []byte(implemented), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := writeWriteTwiceTests(svc, projectDir, dir, tc.harness, tc.migrations); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{submit, ship, WriteTwiceTestFileName("SubmitPrescription")} {
				_, err := os.Stat(filepath.Join(dir, name))
				if got := err == nil; got != tc.want[name] {
					t.Errorf("%s written = %v, want %v", name, got, tc.want[name])
				}
			}
		})
	}
}
