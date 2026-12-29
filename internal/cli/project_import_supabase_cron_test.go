package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/supabaseimport"
)

func TestSupabaseCronSQLIsPrivate(t *testing.T) {
	root := t.TempDir()
	jobs := []supabaseimport.CronJob{{Name: "nightly", Schedule: "0 3 * * *", Command: `SELECT net.http_post(headers := '{"Authorization":"Bearer sentinel-secret"}')`}}
	rep := &supabaseimport.Report{CronJobs: supabaseimport.SummarizeCronJobs(jobs)}
	run := importRun{root: root, cat: &supabaseimport.Catalog{CronJobs: jobs}, rep: rep}
	if err := run.write(context.Background(), io.Discard, map[string][]byte{}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, supabaseimport.CronCommandsPath)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "sentinel-secret") {
		t.Fatal("private artifact lost SQL")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// POSIX mode bits only: Windows reports 0666 for any writable file.
	// internal/atomicfile's own tests read its access rights.
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("private artifact mode = %o", info.Mode().Perm())
	}
	var summary strings.Builder
	rep.Files = []supabaseimport.OutputFile{{Path: supabaseimport.CronCommandsPath, Private: true}}
	printImportSummary(&summary, rep)
	if want := "(private: " + supabaseimport.PrivateNote() + ")"; !strings.Contains(summary.String(), want) {
		t.Fatalf("summary lacks %q:\n%s", want, summary.String())
	}
	if help := newProjectImportSupabaseCmd().Long; !strings.Contains(help, "("+supabaseimport.PrivateNote()+")") {
		t.Fatalf("help does not say how the private files are protected:\n%s", help)
	}
	rep.CompileLeft()
	if strings.Contains(rep.Markdown(), "sentinel-secret") {
		t.Fatal("public report leaked cron SQL")
	}
}
