package testdocker

import (
	"os"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// A /proc/<pid>/stat line whose comm holds spaces and parentheses, as a
// process can name itself anything: fields count from the last ')'. Its
// starttime (field 22) is 8812345.
const statWithAwkwardComm = "4242 (go test (x) ) y) S 1 4242 4242 0 -1 4194560 300 0 0 0 5 2 0 0 20 0 9 0 8812345 1234567 890 18446744073709551615 1 1 0 0 0 0 0 0 0 0 0 0 17 3 0 0 0 0 0\n"

func TestParseStatStart(t *testing.T) {
	plain := strings.Replace(statWithAwkwardComm, "(go test (x) ) y)", "(forge.test)", 1)
	for _, c := range []struct {
		name, stat, want string
		ok               bool
	}{
		{"plain comm", plain, "8812345", true},
		{"comm with spaces and parentheses", statWithAwkwardComm, "8812345", true},
		{"no comm at all", "4242 S 1 2 3", "", false},
		{"cut short", "4242 (x) S 1 4242 4242 0 -1", "", false},
		{"non-numeric starttime", strings.Replace(plain, " 8812345 ", " soon ", 1), "", false},
	} {
		got, err := parseStatStart(c.stat)
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("%s: parseStatStart = %q, %v; want %q, ok=%v", c.name, got, err, c.want, c.ok)
		}
	}
}

func TestHostKey(t *testing.T) {
	for _, c := range []struct {
		boot, ns, want string
		ok             bool
	}{
		{"3b1f2c4d-0000-4000-8000-000000000001\n", "pid:[4026531836]", "3b1f2c4d-0000-4000-8000-000000000001/pid:[4026531836]", true},
		{"  ", "pid:[4026531836]", "", false},
		{"3b1f", "", "", false},
		{"3b1f", "pid:[1]@x", "", false}, // would break k3d's KEY=VALUE@FILTER
		{"3b\tf", "pid:[1]", "", false},
	} {
		got, ok := hostKey(c.boot, c.ns)
		if got != c.want || ok != c.ok {
			t.Errorf("hostKey(%q, %q) = %q, %v; want %q, %v", c.boot, c.ns, got, ok, c.want, c.ok)
		}
	}
}

func TestLabelArgsCarryTheOwnerLabels(t *testing.T) {
	o := origin{host: "box-a", pid: 4242, procHost: "3b1f/pid:[4026531836]", start: "8812345"}
	want := []string{
		"--label", "forge.test=openbao",
		"--label", "forge.test.created=2026-11-14T19:30:00.123456789Z",
		"--label", "forge.test.host=box-a",
		"--label", "forge.test.pid=4242",
		"--label", "forge.test.owner.host=3b1f/pid:[4026531836]",
		"--label", "forge.test.owner.pid=4242",
		"--label", "forge.test.owner.start=8812345",
	}
	if got := labelArgs("openbao", labelNow, o); !reflect.DeepEqual(got, want) {
		t.Errorf("labelArgs = %q; want %q", got, want)
	}
	// All three or none: a partial owner proves nothing to a reaper.
	for _, partial := range []origin{
		{host: "box-a", pid: 4242, procHost: "3b1f/pid:[4026531836]"},
		{host: "box-a", pid: 4242, start: "8812345"},
		{procHost: "3b1f/pid:[4026531836]", start: "8812345"},
	} {
		if got := ownerPairs(partial); got != nil {
			t.Errorf("ownerPairs(%+v) = %q; want none", partial, got)
		}
	}
}

// TestSelfIsThisProcessByTheJanitorsContract checks the owner labels against
// /proc directly, the way control-plane's janitor reads them back.
func TestSelfIsThisProcessByTheJanitorsContract(t *testing.T) {
	if runtime.GOOS != "linux" {
		if o := self(); o.procHost != "" || o.start != "" {
			t.Fatalf("self() on %s = %+v; want no owner labels without /proc", runtime.GOOS, o)
		}
		return
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		t.Skipf("no /proc boot_id: %v", err)
	}
	ns, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		t.Skipf("no /proc pid namespace: %v", err)
	}
	stat, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		t.Fatal(err)
	}
	// /proc/self/stat's field 22, split the naive way: a test binary's comm
	// has no spaces.
	fields := strings.Fields(string(stat))
	want := map[string]string{
		OwnerHostLabel:  strings.TrimSpace(string(boot)) + "/" + ns,
		OwnerPIDLabel:   strconv.Itoa(os.Getpid()),
		OwnerStartLabel: fields[21],
	}
	got := map[string]string{}
	for _, p := range LabelPairs("openbao") {
		k, v, _ := strings.Cut(p, "=")
		if strings.HasPrefix(k, "forge.test.owner.") {
			got[k] = v
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("owner labels = %v; want %v", got, want)
	}
}

func TestK3dRuntimeLabelArgs(t *testing.T) {
	got := k3dRuntimeLabelArgs([]string{"forge.test=fserve", "forge.test.owner.host=3b1f/pid:[4026531836]"})
	want := []string{
		"--runtime-label", "forge.test=fserve@all",
		"--runtime-label", "forge.test.owner.host=3b1f/pid:[4026531836]@all",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("k3dRuntimeLabelArgs = %q; want %q", got, want)
	}
}

func TestComposeOverride(t *testing.T) {
	got := composeOverride([]string{"forge.test=cs", "forge.test.owner.pid=4242"}, []string{"clickstack", "otel-profiles"})
	want := `services:
  "clickstack":
    labels:
      - "forge.test=cs"
      - "forge.test.owner.pid=4242"
  "otel-profiles":
    labels:
      - "forge.test=cs"
      - "forge.test.owner.pid=4242"
`
	if got != want {
		t.Errorf("composeOverride =\n%s\nwant\n%s", got, want)
	}
}
