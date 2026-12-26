package obstest

import (
	"context"
	"crypto/rand"
	"fmt"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/testdocker"
	"github.com/reliant-labs/forge/internal/testhost"
)

// pinnedClickHouse is clickHouseImage by digest, the server pkg/alerting's and
// pkg/obsquery's integration tests run: a re-pushed tag cannot change what
// these tests judge.
const pinnedClickHouse = clickHouseImage + "@sha256:014258404c41d7fd6a891c72ffce37525a8cc2dace085110bdbcfc88906ac0a5"

// containerSlots bounds how many of one test binary's containers run at once.
var containerSlots = make(chan struct{}, 2)

// Password is the password of every Container server, this run's own.
var Password = rand.Text()

// containerSeq keeps the names of containers started in one nanosecond apart.
var containerSeq atomic.Int64

// Container boots a throwaway ClickHouse for one test and returns its name.
// Its default database holds the exporter's tables, empty; the tests reach it
// through `docker exec … clickhouse-client --password` with Password.
//
// It runs in the integration lane alone (scripts/ci-test-integration.sh), and
// skips in every other build:
//
//	go test -tags integration ./internal/obsdash ./pkg/obsbuiltin
//
// In the lane nothing skips under CI: a missing docker or an image that will
// not pull fails the test (testdocker.Unavailable), and so does a server that
// does not start. These tests used to wait for a variable naming a container,
// which no lane set, so the SQL of the default alerts went unrun.
//
// The test runs in parallel with the package's other ClickHouse tests, each on
// a server of its own. It must be called once, from the test's own goroutine,
// before the test starts anything else.
func Container(t *testing.T) string {
	t.Helper()
	if testing.Short() || !integrationLane {
		t.Skip("starts a ClickHouse container; runs in the integration lane (go test -tags integration)")
	}
	if exec.Command("docker", "version").Run() != nil {
		testdocker.Unavailable(t, "docker is not available")
	}
	// Pulled before t.Parallel, so the tests do not race one pull.
	if err := testhost.PullDockerImage(context.Background(), pinnedClickHouse); err != nil {
		testdocker.Unavailable(t, "cannot pull %s: %v", pinnedClickHouse, err)
	}
	t.Parallel()
	containerSlots <- struct{}{}
	t.Cleanup(func() { <-containerSlots })
	name := fmt.Sprintf("forge-obstest-ch-%d-%d", time.Now().UnixNano(), containerSeq.Add(1))
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-fv", name).Run() })
	args := append([]string{"run", "-d", "--name", name}, testdocker.Labels("obstest")...)
	if out, err := exec.Command("docker", append(args,
		"-e", "CLICKHOUSE_USER=default", "-e", "CLICKHOUSE_PASSWORD="+Password, pinnedClickHouse)...).CombinedOutput(); err != nil {
		t.Fatalf("docker run: %v\n%s", err, out)
	}
	client := func(sql string) ([]byte, error) {
		cmd := exec.Command("docker", "exec", "-i", name, "clickhouse-client", "--password", Password, "--multiquery")
		cmd.Stdin = strings.NewReader(sql)
		return cmd.CombinedOutput()
	}
	for deadline := time.Now().Add(90 * time.Second); ; time.Sleep(500 * time.Millisecond) {
		out, err := client("SELECT 1")
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			logs, _ := exec.Command("docker", "logs", "--tail", "20", name).CombinedOutput()
			t.Fatalf("clickhouse never became ready: %v\n%s\n%s", err, out, logs)
		}
	}
	if out, err := client(exporterSchema); err != nil {
		t.Fatalf("create the exporter's tables: %v\n%s", err, out)
	}
	return name
}
