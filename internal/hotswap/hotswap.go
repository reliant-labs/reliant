// Copyright (c) 2026 Reliant Labs

// Package hotswap replaces the running daemon's binary image without stopping
// the commands it runs: the daemon execs the new binary in its own process
// (same pid), and the new image takes over every running command — its
// process, its output pipes and its exit status — from a handoff the old
// image wrote just before the exec.
//
// Why it is safe. A workflow run's state lives on the server (the worker and
// Temporal), never in the daemon. What lives on the machine is the tool calls
// in flight and the processes they run. The workers already ride out a daemon
// that drops its stream: they wait for it to come back, ask it what became of
// each request (tool.status) and keep waiting while it says "running"
// (toolexec/tool_result_redelivery.go). So a daemon that comes back still
// running those commands, under the same request ids, finishes every call as
// if nothing had happened.
//
// What makes a command survive the exec, on Linux and macOS:
//
//   - Same pid. execve keeps the process, so a command stays this process's
//     child and the new image collects its exit status with wait4. A restart
//     by the supervisor would orphan it to init, and its exit status would be
//     lost.
//   - Its output pipes stay open. Go opens every descriptor close-on-exec, so
//     the read ends would close at the exec and the command would die of
//     SIGPIPE on its next write. [Exec] clears close-on-exec on exactly the
//     descriptors the handoff names, while no other goroutine can fork, and
//     [Restore] re-wraps them. The pipe buffers what the command writes
//     during the exec; a command that fills it blocks until the new image
//     reads, as it does behind any slow reader.
//   - A credential-sandbox init, which dies with the daemon, takes the exec for
//     no death (inits.go). Its program must run under [Main].
//   - Nothing is read and then dropped, and nothing is reaped too early:
//     [Child] owns both, and [Child.Freeze] stops both at once.
//
// Nothing else crosses by itself: the new image starts from durable state
// (the result outbox, the background journal) plus the handoff.
//
// The handoff is versioned. An image swapped in reads the format of the image
// that swapped it in, and a revert hands over in that same format
// ([Handoff.Version]), so a previous binary never meets one it does not know.
//
//forge:exclude-contract: one concrete mechanism over this process's own descriptors and children (execve, fcntl, memfd); there is no second implementation to substitute
package hotswap

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"

	"github.com/reliant-labs/reliant/internal/hotswap/internal/stashwrite"
)

// StateEnv names the descriptor the new image reads its handoff from. Restore
// removes it from the environment, so nothing the new image runs inherits it.
const StateEnv = "RELIANT_HOTSWAP_STATE_FD"

// Version is the handoff format this image writes and reads. Raise it only
// for a change an older reader would get wrong; a field it may ignore is
// additive. An image must keep reading every version a released one writes.
const Version = 1

// ErrUnsupported is returned where a running image cannot hand over its
// commands (Windows).
var ErrUnsupported = errors.New("hotswap: replacing the running image is not supported on this platform")

// ErrUnknownVersion is Restore's refusal of a handoff this image cannot read.
var ErrUnknownVersion = errors.New("hotswap: unknown handoff version")

// Process is one running command handed from the old image to the new.
type Process struct {
	// Kind says which part of the daemon owns it, and ID is that owner's
	// key: a tool request id, a background process id.
	Kind string `json:"kind"`
	ID   string `json:"id"`
	// PID is the command's process. It is a child of this process, before
	// and after the exec. Start is its start time (osutil.ProcessIdentity),
	// which a later holder of the pid cannot have.
	PID   int    `json:"pid"`
	Start uint64 `json:"start"`
	// Meta is whatever the owner needs to go on in the new image.
	Meta json.RawMessage `json:"meta,omitempty"`
	// Files are the descriptors that must stay open across the exec, by
	// name. In the new image they are fresh *os.File values over the same
	// descriptors.
	Files map[string]*os.File `json:"-"`

	// unstored is what Stash could not write to a file, and unstoredErr why.
	unstored    map[string][]byte
	unstoredErr error
}

// Handoff is everything one image hands the next.
type Handoff struct {
	// Version is the format of the image that wrote it, and the one Exec
	// writes; 0 is this image's own. A revert sets it to the version this
	// image was handed, which the previous binary wrote and so reads.
	Version   int
	Processes []Process
	// Kinds are the kinds of process the image that wrote it takes over, so
	// a revert to it hands it no other.
	Kinds []string
	// inits is set when the exec keeps the sandbox inits alive.
	inits *handoffInits
}

// Close closes every descriptor of h: nobody took it over.
func (h *Handoff) Close() {
	for _, p := range h.Processes {
		closeAll(p.Files)
	}
}

// wireProcess is a Process as the handoff stores it.
type wireProcess struct {
	Process
	FDs map[string]int `json:"fds,omitempty"`
}

type wireHandoff struct {
	// Version and FDs, every descriptor handed over, keep their meaning in
	// every version: an image that cannot read the rest closes them.
	Version int   `json:"version"`
	FDs     []int `json:"fds,omitempty"`

	Processes []wireProcess `json:"processes,omitempty"`
	Kinds     []string      `json:"kinds,omitempty"`
	Inits     *wireInits    `json:"inits,omitempty"`
}

// wireInits is a handoffInits as the handoff stores it. Only an image whose
// Kinds have kindSandboxInit is given one.
type wireInits struct {
	LivenessRead  int        `json:"liveness_read"`
	LivenessWrite int        `json:"liveness_write"`
	Processes     []initProc `json:"processes,omitempty"`
}

// Exec replaces this process's image with path, keeping the descriptors h
// names open across the exec. It returns only if the exec failed, and then
// nothing has changed: every descriptor is close-on-exec again and h is still
// the caller's.
//
// Nothing may be reading from h's Files (Child.Freeze): what the old image
// has not read stays in the pipe for the new one. argv and env are the new
// image's; Exec appends [StateEnv].
func Exec(path string, argv, env []string, h *Handoff) error {
	w := wireHandoff{Version: cmp.Or(h.Version, Version), Kinds: h.Kinds}
	var keep []int
	for _, p := range h.Processes {
		wp := wireProcess{Process: p, FDs: map[string]int{}}
		for _, name := range sortedNames(p.Files) {
			fd, err := rawFD(p.Files[name])
			if err != nil {
				return fmt.Errorf("hotswap: %s of %s %s: %w", name, p.Kind, p.ID, err)
			}
			wp.FDs[name] = fd
			keep = append(keep, fd)
		}
		w.Processes = append(w.Processes, wp)
	}
	if h.inits != nil {
		r, err := rawFD(h.inits.r)
		if err != nil {
			return fmt.Errorf("hotswap: the liveness pipe: %w", err)
		}
		wr, err := rawFD(h.inits.w)
		if err != nil {
			return fmt.Errorf("hotswap: the liveness pipe: %w", err)
		}
		w.Inits = &wireInits{LivenessRead: r, LivenessWrite: wr, Processes: h.inits.procs}
		keep = append(keep, r, wr)
	}
	w.FDs = keep
	state, err := json.Marshal(w)
	if err != nil {
		return fmt.Errorf("hotswap: encode the handoff: %w", err)
	}
	stateFile, err := Stash(state)
	if err != nil {
		return fmt.Errorf("%w: store the handoff: %w", ErrNotHandedOver, err)
	}
	defer stateFile.Close()
	stateFD, err := rawFD(stateFile)
	if err != nil {
		return err
	}
	env = append(withoutEnv(env, StateEnv), StateEnv+"="+strconv.Itoa(stateFD))
	if err := execKeeping(append(keep, stateFD), path, argv, env); err != nil {
		return fmt.Errorf("hotswap: exec %s: %w", path, err)
	}
	return nil
}

// Restore reads the handoff the previous image left, or returns nil when this
// image was not started by one that writes them. Every descriptor is
// close-on-exec again. Call it first in main, before anything can start a
// process, which would inherit them until then.
//
// On an error nothing can be taken over: the descriptors are closed, and the
// commands behind them are the caller's to stop (this process's children).
func Restore() (*Handoff, error) {
	raw, set := os.LookupEnv(StateEnv) //nolint:forbidigo // not configuration: the descriptor number one image of this process hands the next across execve
	if !set {
		return nil, nil
	}
	_ = os.Unsetenv(StateEnv)
	fd, err := strconv.Atoi(raw)
	if err != nil || fd < 3 {
		return nil, fmt.Errorf("hotswap: %s=%q is not a descriptor", StateEnv, raw)
	}
	stateFile := adopt(fd, "hotswap-state")
	state, err := ReadStash(stateFile)
	if err != nil {
		return nil, fmt.Errorf("hotswap: read the handoff: %w", err)
	}
	// The part every version has, first: whatever else fails, no descriptor
	// may leak into the commands this image starts.
	var stable struct {
		Version int   `json:"version"`
		FDs     []int `json:"fds"`
	}
	if err := json.Unmarshal(state, &stable); err != nil {
		return nil, fmt.Errorf("hotswap: decode the handoff: %w", err)
	}
	files := make(map[int]*os.File, len(stable.FDs))
	for _, fd := range stable.FDs {
		files[fd] = adopt(fd, "hotswap-"+strconv.Itoa(fd))
	}
	abandon := func(err error) (*Handoff, error) {
		for _, f := range files {
			_ = f.Close()
		}
		return nil, err
	}
	if stable.Version != Version {
		return abandon(fmt.Errorf("%w %d; this image reads %d", ErrUnknownVersion, stable.Version, Version))
	}
	var w wireHandoff
	if err := json.Unmarshal(state, &w); err != nil {
		return abandon(fmt.Errorf("hotswap: decode the handoff: %w", err))
	}
	h := &Handoff{Version: w.Version, Kinds: w.Kinds}
	for _, wp := range w.Processes {
		p := wp.Process
		p.Files = map[string]*os.File{}
		for name, fd := range wp.FDs {
			if files[fd] == nil {
				return abandon(fmt.Errorf("hotswap: %s of %s %s is descriptor %d, which was not handed over", name, p.Kind, p.ID, fd))
			}
			p.Files[name] = files[fd]
		}
		h.Processes = append(h.Processes, p)
	}
	if in := w.Inits; in != nil {
		h.inits = &handoffInits{r: files[in.LivenessRead], w: files[in.LivenessWrite], procs: in.Processes}
		if h.inits.r == nil || h.inits.w == nil {
			return abandon(errors.New("hotswap: the liveness pipe was not handed over"))
		}
	}
	return h, nil
}

// Stash holds data in a file a handoff can carry: a reserved one
// (ReserveStashes) while there is one, else a new one.
func Stash(data []byte) (*os.File, error) {
	f := takeReserved()
	if f == nil {
		var err error
		if f, err = newStash(); err != nil {
			return nil, err
		}
	}
	return fill(f, data)
}

// Stash holds data for the next image as p's file name. When it cannot be
// written, p keeps it in memory, where only this image can read it: SwapExec
// then does not exec (ErrNotHandedOver), and p is taken back with it.
func (p *Process) Stash(name string, data []byte) {
	f, err := Stash(data)
	if err != nil {
		if p.unstored == nil {
			p.unstored = map[string][]byte{}
		}
		p.unstored[name], p.unstoredErr = data, err
		return
	}
	p.Files[name] = f
}

// ReadStash returns what Stash kept as name, once, and an error when there is
// nothing.
func (p *Process) ReadStash(name string) ([]byte, error) {
	if data, ok := p.unstored[name]; ok {
		delete(p.unstored, name)
		return data, nil
	}
	f := p.Files[name]
	if f == nil {
		return nil, fmt.Errorf("hotswap: %s was not handed over", name)
	}
	delete(p.Files, name)
	return ReadStash(f)
}

// ReadStash reads all of a Stash and closes it.
func ReadStash(f *os.File) ([]byte, error) {
	defer f.Close()
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return io.ReadAll(f)
}

// fill writes data to f, which it closes on failure.
func fill(f *os.File, data []byte) (*os.File, error) {
	if _, err := stashwrite.Write(f, data); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// rawFD is f's descriptor. Not f.Fd(), which makes the descriptor blocking
// for good, and a blocking pipe cannot be frozen (stream.pause).
func rawFD(f *os.File) (int, error) {
	conn, err := f.SyscallConn()
	if err != nil {
		return -1, err
	}
	fd := -1
	if err := conn.Control(func(raw uintptr) { fd = int(raw) }); err != nil {
		return -1, err
	}
	return fd, nil
}

func sortedNames(m map[string]*os.File) []string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func closeAll(m map[string]*os.File) {
	for _, f := range m {
		_ = f.Close()
	}
}

func withoutEnv(env []string, key string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if len(kv) > len(key) && kv[:len(key)] == key && kv[len(key)] == '=' {
			continue
		}
		out = append(out, kv)
	}
	return out
}
