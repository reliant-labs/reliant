//go:build integration

package templates

import (
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/clickstack"
	"github.com/reliant-labs/forge/internal/testdocker"
	"github.com/reliant-labs/forge/internal/testhost"
)

// The provisioner loop's check for a running collector supervisor, run in the
// image it runs in against the real processes: found while the supervisor
// runs and while its entrypoint still seeds the schema, not found when only a
// command line that names it is there (the loop's own restart, this script).
// A check that misses the running one starts another beside it every 35s.
func TestClickstackLoopFindsTheRunningSupervisor(t *testing.T) {
	if testing.Short() || os.Getenv("RUN_CLICKSTACK_CONTRACT") != "1" {
		t.Skip("pulls the ClickStack image; set RUN_CLICKSTACK_CONTRACT=1 outside -short")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		testdocker.Unavailable(t, "docker unavailable: %v", err)
	}
	cf, _ := renderClickstackCompose(t)
	svc := cf.Services[clickstack.Service]
	m := regexp.MustCompile(`if ! (pgrep .*) >/dev/null; then`).FindStringSubmatch(strings.Join(svc.Entrypoint, "\n"))
	if m == nil {
		t.Fatalf("the entrypoint no longer asks pgrep for the supervisor:\n%s", strings.Join(svc.Entrypoint, "\n"))
	}
	testhost.RequireImages(t, svc.Image)

	script := `
set -eu
found() { ` + strings.ReplaceAll(m[1], "$$", "$") + ` >/dev/null && echo "$1=yes" || echo "$1=no"; }
fail() {
  echo "readiness timed out: $*" >&2
  ps -ef >&2
  cat /tmp/log >&2 2>/dev/null || true
  exit 1
}
wait_pid() {
  deadline=$(($(date +%s) + 15))
  until [ -s "$1" ]; do
    [ "$(date +%s)" -lt "$deadline" ] || fail "PID file $1"
    sleep 0.1
  done
}
wait_cmdline() {
  deadline=$(($(date +%s) + 15))
  while :; do
    cmdline=$(tr '\000' ' ' <"/proc/$1/cmdline" 2>/dev/null || true)
    case "$cmdline" in
      *"$2 ") return ;;
    esac
    [ "$(date +%s)" -lt "$deadline" ] || fail "PID $1 expected $2, got $cmdline"
    sleep 0.1
  done
}
cleanup() {
  [ -z "${p:-}" ] || kill -9 "$p" 2>/dev/null || true
  printf 'stop\n' >&3
  printf 'stop\n' >&4
  wait || true
}
mkfifo /tmp/restart-release /tmp/seeding-release
exec 3<>/tmp/restart-release 4<>/tmp/seeding-release
trap cleanup EXIT
found nothing
# Observe each fixture independently of the predicate under test. The FIFO reads
# keep the decoy and seeding shells alive until cleanup, however long the test takes.
printf 'A=1\0' | xargs -0 sh -c 'echo $$ >/tmp/restart.pid; read release </tmp/restart-release; [ "$release" = stop ] && exit 0; exec env "$@" /otel-entrypoint.sh /usr/local/bin/opampsupervisor' sh &
wait_pid /tmp/restart.pid
wait_cmdline "$(cat /tmp/restart.pid)" 'sh A=1'
found restart_line
mkdir /tmp/data; export OPAMP_SERVER_URL=http://127.0.0.1:4320
gomplate -f /etc/otel/supervisor.yaml.tmpl | sed 's#/etc/otel/supervisor-data/#/tmp/data/#; s#^agent:#agent:\n  bootstrap_timeout: 60s#' >/tmp/supervisor.yaml
/usr/local/bin/opampsupervisor --config /tmp/supervisor.yaml >/tmp/log 2>&1 & p=$!
wait_cmdline "$p" '/usr/local/bin/opampsupervisor --config /tmp/supervisor.yaml'
found supervisor
kill -9 "$p"; wait "$p" 2>/dev/null || true
p=
found killed
sed 's#^set -e$#set -e; echo $$ >/tmp/seeding.pid; read release </tmp/seeding-release; [ "$release" = stop ] \&\& exit 0#' /otel-entrypoint.sh >/tmp/e && cat /tmp/e >/otel-entrypoint.sh
/otel-entrypoint.sh /usr/local/bin/opampsupervisor &
wait_pid /tmp/seeding.pid
wait_cmdline "$(cat /tmp/seeding.pid)" '/otel-entrypoint.sh /usr/local/bin/opampsupervisor'
found seeding
`
	args := append([]string{"run", "--rm", "--init", "--user", "0", "--entrypoint", "sh"}, testdocker.Labels("templates-clickstack")...)
	out, err := exec.Command("docker", append(args, svc.Image, "-c", script)...).CombinedOutput()
	if err != nil {
		t.Fatalf("run the check in %s: %v\n%s", svc.Image, err, out)
	}
	for _, want := range []string{"nothing=no", "restart_line=no", "supervisor=yes", "killed=no", "seeding=yes"} {
		if !slices.Contains(strings.Fields(string(out)), want) {
			t.Errorf("%s: want %s, got:\n%s", m[1], want, out)
		}
	}
}
