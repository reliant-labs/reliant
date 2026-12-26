// Copyright (c) 2026 Reliant Labs
package machinehealth

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

const (
	// driveInterval is how often the drives are read: wear moves by the week.
	driveInterval = 24 * time.Hour
	// driveSettingWait is how long the first reading waits to be told whether
	// it may use sudo. A gateway that predates the setting never says.
	driveSettingWait = 2 * time.Minute
	driveTimeout     = 30 * time.Second
	// driveSudoFresh is how long the owner's yes holds without being said
	// again. The gateway says it on every heartbeat, so a daemon that lost its
	// gateway stops using sudo.
	driveSudoFresh = 5 * time.Minute
	// nvmeDataUnit is the bytes of one NVMe "data unit".
	nvmeDataUnit = 512 * 1000
)

// driveName is a whole drive that keeps a health log. The kernel names it; the
// check is what keeps anything else out of a command that may run as root.
var driveName = regexp.MustCompile(`^(nvme[0-9]{1,3}n[0-9]{1,3}|sd[a-z]{1,2})$`)

// driveTools are where smartctl and sudo may be. PATH is not searched: what
// runs as root must not be chosen by the daemon's environment.
var driveTools = map[string][]string{
	"smartctl": {"/usr/sbin/smartctl", "/usr/bin/smartctl", "/sbin/smartctl"},
	"sudo":     {"/usr/bin/sudo", "/bin/sudo"},
}

// Drives reads the wear and health each of the machine's drives reports of
// itself (SMART), once a day.
//
// It runs smartctl as the daemon's own user, which some hosts allow through a
// group or a capability. Where that is refused it says so and stops there:
// only once the machine's owner has switched it on (SetSudo) does it run the
// same command through `sudo -n`, which never asks for a password. The command
// is fixed and only reads; nothing from outside the machine is in it.
//
// Safe for concurrent use, and nil-safe.
type Drives struct {
	sysRoot, stateRoot string
	run                func(ctx context.Context, argv ...string) []byte
	find               func(tool string) string
	now                func() time.Time

	mu sync.Mutex
	// sudoAt is when the gateway last said that the owner allows sudo; zero
	// once it says otherwise, or says nothing.
	sudoAt time.Time
	// readWith is the setting the newest reading was made or asked for with;
	// nil before the first.
	readWith *bool
	report   *reliantv1.DriveReport
	wake     chan struct{}
}

// NewDrives reads the drives under sysRoot ("/sys") and the last trim under
// stateRoot ("/var/lib").
func NewDrives(sysRoot, stateRoot string) *Drives {
	return &Drives{sysRoot: sysRoot, stateRoot: stateRoot, run: runDriveTool, find: findDriveTool, now: time.Now, wake: make(chan struct{}, 1)}
}

// Report is the newest reading; nil before the first.
func (d *Drives) Report() *reliantv1.DriveReport {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.report
}

// SetSudo is what the gateway says of the owner's setting: nil when it does
// not know it, or predates it, and that is a no. A setting other than the one
// the drives were last read with reads them again at once; a nil does not, so
// that a reconnect keeps the last reading.
func (d *Drives) SetSudo(allowed *bool) {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.sudoAt = time.Time{}
	if allowed != nil && *allowed {
		d.sudoAt = d.now()
	}
	changed := allowed != nil && (d.readWith == nil || *d.readWith != *allowed)
	if changed {
		d.readWith = ptr(*allowed)
	}
	d.mu.Unlock()
	if changed {
		select {
		case d.wake <- struct{}{}:
		default:
		}
	}
}

// Run reads the drives once the setting is known, then daily and whenever it
// changes, until ctx ends.
func (d *Drives) Run(ctx context.Context) {
	if d == nil {
		return
	}
	timer := time.NewTimer(driveSettingWait)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.wake:
		case <-timer.C:
		}
		d.Read(ctx)
		timer.Reset(driveInterval)
	}
}

// Read reads every drive now.
func (d *Drives) Read(ctx context.Context) {
	d.mu.Lock()
	sudo := !d.sudoAt.IsZero() && d.now().Sub(d.sudoAt) < driveSudoFresh
	d.readWith = &sudo
	d.mu.Unlock()

	rep := &reliantv1.DriveReport{ReadAtMs: d.now().UnixMilli(), SudoAllowed: sudo}
	if st, err := os.Stat(filepath.Join(d.stateRoot, "systemd/timers/stamp-fstrim.timer")); err == nil {
		rep.LastTrimAtMs = st.ModTime().UnixMilli()
	}
	for _, name := range d.names() {
		rep.Drives = append(rep.Drives, d.readDrive(ctx, name, sudo))
	}
	if ctx.Err() != nil {
		return
	}
	d.mu.Lock()
	d.report = rep
	d.mu.Unlock()
}

// names is the machine's own drives; not a partition, an array or a virtual
// disk, none of which has a health log.
func (d *Drives) names() []string {
	entries, err := os.ReadDir(filepath.Join(d.sysRoot, "block"))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if driveName.MatchString(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out
}

func (d *Drives) readDrive(ctx context.Context, name string, sudo bool) *reliantv1.DriveHealth {
	failed := func(s reliantv1.DriveReadStatus) *reliantv1.DriveHealth {
		return &reliantv1.DriveHealth{Name: name, Status: s}
	}
	smartctl := d.find("smartctl")
	if smartctl == "" {
		return failed(reliantv1.DriveReadStatus_DRIVE_READ_STATUS_NO_SMARTCTL)
	}
	ctx, cancel := context.WithTimeout(ctx, driveTimeout)
	defer cancel()
	// Identity, overall health and the health log. None of them starts a test
	// or changes a setting.
	read := []string{smartctl, "--json", "--info", "--health", "--attributes", "/dev/" + name}
	out := d.run(ctx, read...)
	h, status := parseSmartctl(name, out)
	if status != reliantv1.DriveReadStatus_DRIVE_READ_STATUS_NEEDS_ROOT || !sudo {
		if h != nil {
			return h
		}
		return failed(status)
	}
	bin := d.find("sudo")
	if bin == "" {
		return failed(reliantv1.DriveReadStatus_DRIVE_READ_STATUS_SUDO_REFUSED)
	}
	out = d.run(ctx, append([]string{bin, "-n"}, read...)...)
	if h, status = parseSmartctl(name, out); h != nil {
		return h
	}
	// sudo that refuses never starts smartctl, so there is no JSON.
	if len(bytes.TrimSpace(out)) == 0 && ctx.Err() == nil {
		status = reliantv1.DriveReadStatus_DRIVE_READ_STATUS_SUDO_REFUSED
	}
	return failed(status)
}

// smartctlOutput is what is read of `smartctl --json`.
type smartctlOutput struct {
	ModelName string `json:"model_name"`
	Smartctl  struct {
		Messages []struct {
			String string `json:"string"`
		} `json:"messages"`
	} `json:"smartctl"`
	SmartStatus *struct {
		Passed *bool `json:"passed"`
	} `json:"smart_status"`
	NVMe *struct {
		CriticalWarning *uint32 `json:"critical_warning"`
		AvailableSpare  *uint32 `json:"available_spare"`
		SpareThreshold  *uint32 `json:"available_spare_threshold"`
		PercentageUsed  *uint32 `json:"percentage_used"`
		UnitsWritten    *uint64 `json:"data_units_written"`
		MediaErrors     *uint64 `json:"media_errors"`
	} `json:"nvme_smart_health_information_log"`
	// smartctl 7.4 and later, for a SATA drive that reports its wear.
	Endurance *struct {
		CurrentPercent *uint32 `json:"current_percent"`
	} `json:"endurance_used"`
}

// parseSmartctl is the drive's health in out, else why there is none.
// smartctl's exit status is not used: it is also non-zero for a drive that was
// read and is failing.
func parseSmartctl(name string, out []byte) (*reliantv1.DriveHealth, reliantv1.DriveReadStatus) {
	var o smartctlOutput
	if err := json.Unmarshal(out, &o); err != nil {
		return nil, reliantv1.DriveReadStatus_DRIVE_READ_STATUS_FAILED
	}
	for _, m := range o.Smartctl.Messages {
		if strings.Contains(m.String, "Permission denied") || strings.Contains(m.String, "Operation not permitted") {
			return nil, reliantv1.DriveReadStatus_DRIVE_READ_STATUS_NEEDS_ROOT
		}
	}
	h := &reliantv1.DriveHealth{Name: name, Model: o.ModelName, Status: reliantv1.DriveReadStatus_DRIVE_READ_STATUS_OK}
	if o.SmartStatus != nil && o.SmartStatus.Passed != nil {
		h.Failing = ptr(!*o.SmartStatus.Passed)
	}
	if e := o.Endurance; e != nil {
		h.PercentageUsed = e.CurrentPercent
	}
	if n := o.NVMe; n != nil {
		h.CriticalWarning, h.AvailableSpare, h.AvailableSpareThreshold = n.CriticalWarning, n.AvailableSpare, n.SpareThreshold
		h.PercentageUsed, h.MediaErrors = n.PercentageUsed, n.MediaErrors
		if n.UnitsWritten != nil {
			h.BytesWritten = ptr(*n.UnitsWritten * nvmeDataUnit)
		}
	}
	if h.Failing == nil && h.PercentageUsed == nil && h.CriticalWarning == nil {
		return nil, reliantv1.DriveReadStatus_DRIVE_READ_STATUS_FAILED
	}
	return h, h.Status
}

func findDriveTool(tool string) string {
	for _, path := range driveTools[tool] {
		if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() {
			return path
		}
	}
	return ""
}

// runDriveTool is what argv printed. How it exited is not an answer
// (parseSmartctl).
func runDriveTool(ctx context.Context, argv ...string) []byte {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // fixed paths and flags, and a drive name checked by driveName
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	cmd.WaitDelay = time.Second
	out, _ := cmd.Output()
	return out
}
