package hostinfra

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Instance is one running server, as the pid file in its data directory
// identifies it. It holds what finding and stopping that server again takes,
// without the declaration it was started from (which a `-D` render option may
// have shaped) and without its credentials.
type Instance struct {
	Name   string `json:"name"`
	Engine string `json:"engine"`
	// DataDir is absolute.
	DataDir string `json:"data_dir"`
	Port    int    `json:"port"`
	PID     int    `json:"pid"`
	// Started is the start time postgres writes into postmaster.pid, so a
	// later postmaster that got the same pid is not taken for this one.
	Started string `json:"started,omitempty"`
}

// SameProcess reports whether other is the same server process.
func (i Instance) SameProcess(other Instance) bool {
	return i.PID == other.PID && i.Started == other.Started
}

// Running reports the live server spec's data directory records, if any.
func Running(projectDir string, spec Spec) (Instance, bool) {
	dataDir, err := filepath.Abs(spec.dataDir(projectDir))
	if err != nil {
		return Instance{}, false
	}
	inst := Instance{Name: spec.Name, Engine: spec.Engine, DataDir: dataDir}
	var ok bool
	switch spec.Engine {
	case EnginePostgres:
		pidFile := filepath.Join(dataDir, "data", "postmaster.pid")
		if inst.PID, ok = postmaster(pidFile); !ok {
			return Instance{}, false
		}
		b, err := os.ReadFile(pidFile) // #nosec G304 -- path derived from the project's own data dir
		if err != nil {
			return Instance{}, false
		}
		// Line 3 is the start time, line 4 the port.
		lines := strings.Split(string(b), "\n")
		if len(lines) > 3 {
			inst.Started = strings.TrimSpace(lines[2])
			inst.Port, _ = strconv.Atoi(strings.TrimSpace(lines[3]))
		}
		return inst, true
	case EngineZitadel:
		inst.PID, inst.Port, ok = readZitadelPID(dataDir)
	case EngineNATS:
		inst.PID, inst.Port, ok = readPIDFile(natsEngine.pidFile(dataDir))
	case EngineTemporal:
		inst.PID, inst.Port, ok = readPIDFile(temporalEngine.pidFile(dataDir))
	case EngineMailpit:
		inst.PID, inst.Port, ok = readPIDFile(mailpitEngine.pidFile(dataDir))
	case EngineMinIO:
		inst.PID, inst.Port, ok = readPIDFile(minioEngine.pidFile(dataDir))
	}
	if !ok || !processIsAlive(inst.PID) {
		return Instance{}, false
	}
	return inst, true
}

// StopInstance stops the server inst names and reports whether it did. A
// server whose data directory no longer names that process is left alone.
func StopInstance(inst Instance) (bool, error) {
	spec := Spec{Name: inst.Name, Engine: inst.Engine, Port: inst.Port, DataDir: inst.DataDir}
	current, alive := Running("", spec)
	if !alive || !current.SameProcess(inst) {
		return false, nil
	}
	// The other engines' stop paths check the process's identity themselves.
	// pg_ctl signals whatever wears the pid in postmaster.pid, so a file left
	// behind by a crash or a reboot is checked here.
	if inst.Engine == EnginePostgres {
		bin := filepath.Join(inst.DataDir, "runtime", "bin", "postgres")
		if runtime.GOOS == "windows" {
			bin += ".exe"
		}
		switch verifyRecordedPid(inst.PID, filepath.Join(inst.DataDir, "data", "postmaster.pid"), bin) {
		case verdictForeign:
			return false, nil
		case verdictUnknown:
			return false, fmt.Errorf("host-infra %s: postmaster.pid names pid %d but its identity could not be verified; not stopping it", inst.Name, inst.PID)
		case verdictOurs:
		}
		// StopReport reads a missing pg_ctl as "never started here".
		pgCtl := filepath.Join(inst.DataDir, "runtime", "bin", "pg_ctl")
		if runtime.GOOS == "windows" {
			pgCtl += ".exe"
		}
		if _, err := os.Stat(pgCtl); err != nil {
			return false, fmt.Errorf("host-infra %s: postgres is still running (pid %d) but %s is gone; not stopping it: %w", inst.Name, inst.PID, pgCtl, err)
		}
	}
	return StopReport("", spec)
}
