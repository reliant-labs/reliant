package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/hostslot"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// slotEnv points the slot commands at a private slot directory with n slots.
// TestMain switches the limit off for every other test; these turn it on.
func slotEnv(t *testing.T, n string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(hostslot.EnvDir, dir)
	t.Setenv(hostslot.SlotsEnv(hostslot.Heavy), n)
	t.Setenv(hostslot.EnvHeld, "")
	// The harness running these tests may itself wait in the express lane.
	t.Setenv(hostslot.EnvLane, "")
	t.Setenv(hostslot.EnvOrder, "")
	t.Setenv(hostslot.ExpressSlotsEnv(hostslot.Heavy), "")
	t.Setenv(hostslot.ShareEnv(hostslot.Heavy), "")
	t.Setenv(hostslot.CPUPressureEnv(hostslot.Heavy), "")
	t.Setenv(hostslot.LoadCeilingEnv(hostslot.Heavy), "")
	return dir
}

func TestSlotRun_PassesTheSlotAndTheExitStatus(t *testing.T) {
	testkit.Slow(t, "execs sh")
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	slotEnv(t, "1")
	var out, errb bytes.Buffer
	err := runInSlot(context.Background(), hostslot.Heavy, 0,
		[]string{"sh", "-c", `printf %s "$FORGE_SLOT_HELD"; exit 3`}, nil, &out, &errb)
	var coded interface{ ExitCode() int }
	if !errors.As(err, &coded) || coded.ExitCode() != 3 {
		t.Fatalf("runInSlot = %v, want the command's exit status 3", err)
	}
	if !strings.HasPrefix(out.String(), "heavy:0:") {
		t.Fatalf("the command saw %s=%q, want its slot so its own children take none", hostslot.EnvHeld, out.String())
	}
}

func TestSlotRun_CommandNotFoundIs127(t *testing.T) {
	slotEnv(t, "1")
	err := runInSlot(context.Background(), hostslot.Heavy, 0, []string{"forge-no-such-command-xyz"}, nil, &bytes.Buffer{}, &bytes.Buffer{})
	var coded interface{ ExitCode() int }
	if !errors.As(err, &coded) || coded.ExitCode() != 127 {
		t.Fatalf("runInSlot = %v, want exit 127 for a missing command", err)
	}
}

func TestSlotRun_WaitsForTheHolder(t *testing.T) {
	testkit.Slow(t, "execs sh")
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	slotEnv(t, "1")
	held, err := hostslot.Acquire(context.Background(), hostslot.Heavy, hostslot.Options{Label: "the other job", Env: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	var errb bytes.Buffer
	err = runInSlot(ctx, hostslot.Heavy, 0, []string{"sh", "-c", "exit 0"}, nil, &bytes.Buffer{}, &errb)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("runInSlot with the only slot held = %v, want it to wait until the context ended", err)
	}
	if !strings.Contains(errb.String(), "the other job") {
		t.Fatalf("the waiting line does not name the holder:\n%s", errb.String())
	}
	_ = held.Release()
	if err := runInSlot(context.Background(), hostslot.Heavy, 0, []string{"sh", "-c", "exit 0"}, nil, &bytes.Buffer{}, &bytes.Buffer{}); err != nil {
		t.Fatalf("after the holder released: %v", err)
	}
}

func TestSlotStatus_Renders(t *testing.T) {
	slotEnv(t, "2")
	held, err := hostslot.Acquire(context.Background(), hostslot.Heavy, hostslot.Options{Label: "go test ./...", Env: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()
	rep, err := hostslot.Status(hostslot.Heavy, hostslot.Options{Env: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	writeSlotStatus(&out, rep)
	for _, want := range []string{"heavy slots: 2 (FORGE_HEAVY_SLOTS=2)", "held (1 of 2)", "go test ./...", "waiting (0)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status output lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := writeSlotStatusJSON(&out, rep); err != nil || !strings.Contains(out.String(), `"command": "go test ./..."`) {
		t.Fatalf("json status: %v\n%s", err, out.String())
	}
}

func TestSlotRun_LaneFlag(t *testing.T) {
	slotEnv(t, "2") // one bulk slot, one reserved for express
	held, err := hostslot.Acquire(context.Background(), hostslot.Heavy, hostslot.Options{Label: "a long bulk job", Env: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	var errb bytes.Buffer
	if err := runInSlotLane(ctx, hostslot.Heavy, 0, "bulk", []string{"forge-no-such-command-xyz"}, nil, &bytes.Buffer{}, &errb); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("bulk lane with the one bulk slot held = %v, want it to wait: the other slot is reserved", err)
	}
	// Express takes the reserved slot at once; the missing command proves it ran.
	err = runInSlotLane(context.Background(), hostslot.Heavy, 0, "express", []string{"forge-no-such-command-xyz"}, nil, &bytes.Buffer{}, &bytes.Buffer{})
	var coded interface{ ExitCode() int }
	if !errors.As(err, &coded) || coded.ExitCode() != 127 {
		t.Fatalf("express lane = %v, want it to run the command in the reserved slot (exit 127)", err)
	}
	if err := runInSlotLane(context.Background(), hostslot.Heavy, 0, "speedy", []string{"true"}, nil, &bytes.Buffer{}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "speedy") {
		t.Fatalf("--lane speedy = %v, want an error naming the bad lane", err)
	}
}

func TestSlotStatus_ShowsLanes(t *testing.T) {
	slotEnv(t, "4")
	held, err := hostslot.Acquire(context.Background(), hostslot.Heavy, hostslot.Options{Label: "go test -short ./pkg/x/", Lane: hostslot.LaneExpress, Env: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()
	rep, err := hostslot.Status(hostslot.Heavy, hostslot.Options{Env: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	writeSlotStatus(&out, rep)
	for _, want := range []string{"heavy slots: 4 (FORGE_HEAVY_SLOTS=4), 1 reserved for express", "FORGE_HEAVY_EXPRESS_SLOTS", "slot 4  express"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status output lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := writeSlotStatusJSON(&out, rep); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"lane": "express"`, `"express_slots": 1`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("json status lacks %s:\n%s", want, out.String())
		}
	}
}

// The command runs on the slot's CPU share, unless its environment set its
// own GOMAXPROCS.
func TestSlotRun_RunsOnTheShare(t *testing.T) {
	testkit.Slow(t, "execs sh")
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	if hostslot.DetectMachine().CPUs < 2 {
		t.Skip("needs 2 CPUs: a share of 1 on a 1-CPU machine is the whole machine, and exports nothing")
	}
	slotEnv(t, "2")
	t.Setenv(hostslot.ShareEnv(hostslot.Heavy), "1")
	for _, tc := range []struct{ env, want string }{{"", "1"}, {"5", "5"}} {
		t.Setenv("GOMAXPROCS", tc.env)
		var out bytes.Buffer
		if err := runInSlot(context.Background(), hostslot.Heavy, 0, []string{"sh", "-c", `printf %s "$GOMAXPROCS"`}, nil, &out, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		if out.String() != tc.want {
			t.Errorf("GOMAXPROCS=%q before: the command saw %q, want %q", tc.env, out.String(), tc.want)
		}
	}
}

func TestSlotStatus_ShowsShare(t *testing.T) {
	slotEnv(t, "4")
	for _, tc := range []struct{ share, text, json string }{
		{"3", "cpu share: 3 CPUs per holder (FORGE_HEAVY_SHARE=3)", `"share": 3`},
		{"off", "cpu share: none (FORGE_HEAVY_SHARE=off)", `"share": 0`},
		{"", " (default min(", `"share_floor_source": "default min(`},
	} {
		t.Setenv(hostslot.ShareEnv(hostslot.Heavy), tc.share)
		rep, err := hostslot.Status(hostslot.Heavy, hostslot.Options{Env: os.Environ()})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		writeSlotStatus(&out, rep)
		if !strings.Contains(out.String(), tc.text) || !strings.Contains(out.String(), "FORGE_HEAVY_SHARE overrides") {
			t.Errorf("FORGE_HEAVY_SHARE=%q: status lacks %q:\n%s", tc.share, tc.text, out.String())
		}
		out.Reset()
		if err := writeSlotStatusJSON(&out, rep); err != nil || !strings.Contains(out.String(), tc.json) {
			t.Errorf("FORGE_HEAVY_SHARE=%q: json status lacks %s (%v):\n%s", tc.share, tc.json, err, out.String())
		}
	}
}

func TestSlotStatus_ShowsLoadCeiling(t *testing.T) {
	slotEnv(t, "4")
	t.Setenv(hostslot.LoadCeilingEnv(hostslot.Heavy), "1.5")
	rep, err := hostslot.Status(hostslot.Heavy, hostslot.Options{Env: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	writeSlotStatus(&out, rep)
	for _, want := range []string{"load:     bulk waiters hold while the 1-minute load average is above", "(1.5 × ", "FORGE_HEAVY_LOAD_CEILING overrides"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("status output lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := writeSlotStatusJSON(&out, rep); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"load_ceiling_factor": 1.5`, `"load_ceiling_source": "FORGE_HEAVY_LOAD_CEILING=1.5"`, `"online_cpus": `, `"held_for_cpu_pressure": []`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("json status lacks %s:\n%s", want, out.String())
		}
	}
}

// `forge machine slot pressure` keeps its positional argument and gains
// --load, which writes the load-ceiling file and leaves cpu-pressure alone.
func TestSlotPressure_LoadFlag(t *testing.T) {
	dir := slotEnv(t, "4")
	run := func(args ...string) (string, error) {
		cmd := newSlotPressureCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs(args)
		err := cmd.Execute()
		return out.String(), err
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, hostslot.Heavy, name))
		if err != nil {
			return "<none>"
		}
		return string(b)
	}
	for _, tc := range []struct {
		args              []string
		wantErr           bool
		pressure, ceiling string
	}{
		{[]string{"40"}, false, "40,5m0s\n", "<none>"},
		{[]string{"--load", "1.5"}, false, "40,5m0s\n", "1.5\n"},
		{[]string{"30", "--max-wait", "2m", "--load", "2"}, false, "30,2m0s\n", "2\n"},
		{[]string{"--load", "lots"}, true, "30,2m0s\n", "2\n"},
		{[]string{"150", "--load", "1"}, true, "30,2m0s\n", "2\n"}, // nothing written when either is bad
		{[]string{}, true, "30,2m0s\n", "2\n"},
		{[]string{"--load", "off"}, false, "30,2m0s\n", "<none>"},
		{[]string{"off"}, false, "<none>", "<none>"},
	} {
		out, err := run(tc.args...)
		if (err != nil) != tc.wantErr {
			t.Errorf("pressure %q: err %v, want error %v", tc.args, err, tc.wantErr)
		}
		if got := read(hostslot.PressureFile); got != tc.pressure {
			t.Errorf("pressure %q: cpu-pressure = %q, want %q", tc.args, got, tc.pressure)
		}
		if got := read(hostslot.LoadCeilingFile); got != tc.ceiling {
			t.Errorf("pressure %q: load-ceiling = %q, want %q", tc.args, got, tc.ceiling)
		}
		if err == nil && !strings.Contains(out, "heavy load ceiling: ") {
			t.Errorf("pressure %q: output lacks the load ceiling:\n%s", tc.args, out)
		}
	}
}

// TestSlotCountCmd: `count` writes the machine's slot-count file, writes
// nothing on a bad value, and prints the count other processes now see.
func TestSlotCountCmd(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(hostslot.EnvDir, dir)
	t.Setenv(hostslot.SlotsEnv(hostslot.Heavy), "3") // this process's own override does not hide the machine's count
	t.Setenv(hostslot.ExpressSlotsEnv(hostslot.Heavy), "")
	for _, tc := range []struct {
		args       []string
		wantErr    bool
		file, text string
	}{
		{[]string{"20", "--bulk", "8"}, false, "20,8\n", "heavy slots: 20 ("},
		{[]string{"12"}, false, "12\n", "3 reserved for express"},
		{[]string{"0"}, true, "12\n", ""},
		{[]string{"lots"}, true, "12\n", ""},
		{[]string{"8", "--bulk", "9"}, true, "12\n", ""},
		{[]string{"8", "--bulk", "0"}, true, "12\n", ""},
		{[]string{"off", "--bulk", "2"}, true, "12\n", ""},
		{[]string{"off"}, false, "<none>", "heavy slots: "},
	} {
		cmd := newSlotCountCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs(tc.args)
		if err := cmd.Execute(); (err != nil) != tc.wantErr {
			t.Errorf("count %q: err %v, want error %v", tc.args, err, tc.wantErr)
		}
		got := "<none>"
		if b, err := os.ReadFile(filepath.Join(dir, hostslot.Heavy, hostslot.SlotCountFile)); err == nil {
			got = string(b)
		}
		if got != tc.file {
			t.Errorf("count %q: slot-count = %q, want %q", tc.args, got, tc.file)
		}
		if !strings.Contains(out.String(), tc.text) {
			t.Errorf("count %q: output %q lacks %q", tc.args, out.String(), tc.text)
		}
	}
}
