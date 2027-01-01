package deploytarget

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"

	"github.com/reliant-labs/forge/internal/hostinfra"
	"github.com/reliant-labs/forge/internal/statefile"
)

// The record of the host-infra servers this checkout started, per env:
// .forge/state/hostinfra-started/<env>.json.
//
// A host-infra server outlives the run that started it, and its coordinates
// can come from that run alone (`env up -D <option>=<dir>` feeding
// HostInfra.data_dir), so a later render of the env need not name it. The
// record is how `env down` still finds it. Only a server this checkout
// actually launched is recorded, never one it found already running.

type hostInfraStarted struct {
	// Checkout guards a copied project: the copy's record names the
	// original's servers, which the copy did not start.
	Checkout string               `json:"checkout"`
	Servers  []hostinfra.Instance `json:"servers"`
}

func hostInfraStartedPath(projectDir, env string) string {
	return statefile.Path(projectDir, filepath.Join("hostinfra-started", statefile.SafeSegment(env)+".json"))
}

func readHostInfraStarted(projectDir, env string) (*hostInfraStarted, error) {
	rec, err := statefile.Read[hostInfraStarted](hostInfraStartedPath(projectDir, env), "host infrastructure record")
	if err != nil || rec == nil {
		return nil, err
	}
	checkout, err := filepath.Abs(projectDir)
	if err != nil || !sameDirectory(rec.Checkout, checkout) {
		return nil, err
	}
	return rec, nil
}

func writeHostInfraStarted(projectDir, env string, servers []hostinfra.Instance) error {
	path := hostInfraStartedPath(projectDir, env)
	if len(servers) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	checkout, err := filepath.Abs(projectDir)
	if err != nil {
		return err
	}
	return statefile.Write(path, "host infrastructure record", hostInfraStarted{Checkout: checkout, Servers: servers})
}

// recordStarted adds inst to env's record, keeping the other recorded servers
// that are still running: a run with another data_dir and port leaves the
// earlier server up.
func (p HostInfraProvider) recordStarted(env string, inst hostinfra.Instance) error {
	rec, err := readHostInfraStarted(p.projectDir(), env)
	if err != nil {
		return err
	}
	var servers []hostinfra.Instance
	if rec != nil {
		servers = slices.DeleteFunc(rec.Servers, func(old hostinfra.Instance) bool {
			current, alive := runningInstance(old)
			return !alive || !current.SameProcess(old) || (old.Engine == inst.Engine && old.DataDir == inst.DataDir)
		})
	}
	return writeHostInfraStarted(p.projectDir(), env, append(servers, inst))
}

func runningInstance(inst hostinfra.Instance) (hostinfra.Instance, bool) {
	return hostinfra.Running("", hostinfra.Spec{Name: inst.Name, Engine: inst.Engine, DataDir: inst.DataDir})
}

// StopStarted stops the servers env's record says this checkout started and
// that are still running, and reports how many it stopped. A server that
// could not be stopped stays recorded for a retry.
func (p HostInfraProvider) StopStarted(env string) (int, error) {
	rec, err := readHostInfraStarted(p.projectDir(), env)
	if err != nil || rec == nil {
		return 0, err
	}
	// Consumers before the server they store their state in, as Stop does.
	sort.SliceStable(rec.Servers, func(i, j int) bool {
		return engineNameRank(rec.Servers[i].Engine) > engineNameRank(rec.Servers[j].Engine)
	})
	var (
		kept     []hostinfra.Instance
		failures []error
		count    int
	)
	for _, inst := range rec.Servers {
		current, alive := runningInstance(inst)
		if !alive {
			continue
		}
		if !current.SameProcess(inst) {
			fmt.Printf("[down] %s: left the server on :%d running (data %s): it is not the process this checkout recorded starting.\n",
				inst.Name, current.Port, inst.DataDir)
			continue
		}
		stopped, err := hostinfra.StopInstance(inst)
		if err != nil {
			failures = append(failures, err)
			kept = append(kept, inst)
			continue
		}
		if stopped {
			count++
			fmt.Printf("[down] %s: stopped the %s server this checkout started on :%d (data %s).\n",
				inst.Name, inst.Engine, inst.Port, inst.DataDir)
		}
	}
	if err := writeHostInfraStarted(p.projectDir(), env, kept); err != nil {
		failures = append(failures, err)
	}
	return count, errors.Join(failures...)
}
