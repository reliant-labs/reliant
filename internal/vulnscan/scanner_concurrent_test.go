package vulnscan

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gofrs/flock"
)

// Hold every scan inside the runner until all have arrived: an exclusive
// scanner lock would deadlock here, and reusing an SBOM path would mix inputs.
func TestScanSBOMConcurrent(t *testing.T) {
	t.Parallel()
	built := testNow.Add(-time.Hour)
	db, g, _, _ := newTestDB(t, built, built)
	// No deadline of its own: a 5s one (setup included) ran out on a loaded
	// CI host. A deadlock still fails, at go test's -timeout, with every
	// goroutine's stack.
	ctx := t.Context()
	arrived := make(chan string, scanParallelism)
	release := make(chan struct{})
	db.Run = func(ctx context.Context, c Command) error {
		if len(c.Args) > 3 && strings.HasPrefix(c.Args[3], "sbom:") {
			path := strings.TrimPrefix(c.Args[3], "sbom:")
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			arrived <- string(data)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return g.run(ctx, c)
	}
	s := &Scanner{DB: db}
	errs := make(chan error, scanParallelism)
	for i := range scanParallelism {
		go func() {
			scan, err := s.ScanSBOM(ctx, []byte(fmt.Sprintf(`{"serialNumber":"%d"}`, i)))
			if err == nil && (!scan.DBBuiltAt.Equal(built) || len(scan.Findings) != 7) {
				err = fmt.Errorf("unexpected scan: %+v", scan)
			}
			errs <- err
		}()
	}
	seen := map[string]bool{}
	for range scanParallelism {
		select {
		case data := <-arrived:
			if seen[data] {
				t.Errorf("SBOM input reused: %s", data)
			}
			seen[data] = true
		case <-ctx.Done():
			t.Fatal("scans did not overlap:", ctx.Err())
		}
	}
	// Every reader must hold a shared lock through the scan, preventing a
	// concurrent importer/updater from replacing the database underneath it.
	writer := flock.New(db.lockPath())
	ok, err := writer.TryLock()
	if ok {
		_ = writer.Unlock()
		t.Error("database writable while scans are in flight")
	}
	if err != nil {
		t.Fatal(err)
	}
	close(release)
	for range scanParallelism {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
	ok, err = writer.TryLock()
	if err != nil || !ok {
		t.Fatalf("database lock not released after scans: locked=%v err=%v", ok, err)
	}
	_ = writer.Unlock()
}
