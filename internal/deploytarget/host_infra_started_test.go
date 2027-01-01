package deploytarget

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/internal/hostinfra"
	"github.com/reliant-labs/forge/internal/statefile"
)

// A record must never get a process stopped that this checkout did not
// launch. postmaster.pid here names this test process, which is alive and is
// no postgres; the pg_ctl beside it records whether it was run.
func TestStopStartedLeavesWhatItCannotProveItStarted(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("needs a shell script for the stand-in pg_ctl")
	}
	cases := []struct {
		name     string
		checkout string // the checkout the record names; empty: this project
		started  string // the postmaster start time the record names
	}{
		{name: "a later postmaster wearing the same pid", started: "1600000000"},
		{name: "a record copied from another checkout", checkout: "/elsewhere", started: "1700000000"},
		{name: "a pid that is not the data directory's postgres", started: "1700000000"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			project, dataDir := t.TempDir(), t.TempDir()
			ran := filepath.Join(dataDir, "pg_ctl-ran")
			for path, body := range map[string]string{
				filepath.Join(dataDir, "data", "postmaster.pid"):   fmt.Sprintf("%d\n%s\n1700000000\n5999\n", os.Getpid(), dataDir),
				filepath.Join(dataDir, "runtime", "bin", "pg_ctl"): "#!/bin/sh\ntouch '" + ran + "'\n",
			} {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			inst := hostinfra.Instance{Name: "postgres", Engine: "postgres", DataDir: dataDir, Port: 5999, PID: os.Getpid(), Started: c.started}
			if err := writeHostInfraStarted(project, "dev", []hostinfra.Instance{inst}); err != nil {
				t.Fatal(err)
			}
			if c.checkout != "" {
				path := hostInfraStartedPath(project, "dev")
				rec, err := readHostInfraStarted(project, "dev")
				if err != nil || rec == nil {
					t.Fatalf("read back: %v %v", rec, err)
				}
				rec.Checkout = c.checkout
				if err := statefile.Write(path, "host infrastructure record", rec); err != nil {
					t.Fatal(err)
				}
			}
			stopped, err := HostInfraProvider{ProjectDir: project}.StopStarted("dev")
			if stopped != 0 || err != nil {
				t.Errorf("StopStarted = %d, %v; want nothing stopped", stopped, err)
			}
			if _, err := os.Stat(ran); err == nil {
				t.Error("pg_ctl was run")
			}
		})
	}
}
