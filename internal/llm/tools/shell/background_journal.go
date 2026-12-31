// Copyright (c) 2026 Reliant Labs
package shell

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/ghshim"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/logging"
)

// The background journal keeps the daemon's background-process records on its
// own disk, so a daemon restart does not erase them.
//
// The registry is in memory. Before the journal, a restart — an upgrade, a
// crash, the machine restarting — forgot every process it had started: an
// agent waiting on a test run got "No process with ID" from shell_wait and an
// empty shell_list, and the verdict and output were gone with no word of why.
// On 2026-10-30 a machine restart did exactly that to several agents' scoped
// test runs mid-recovery.
//
// Each process is two files under the journal directory:
//
//   - <id>.json — the record (command, status, exit code, times, scope),
//     rewritten whole, atomically, on start and on every status change;
//   - <id>.out  — its output, one JSON line per output line, appended as the
//     manager flushes it. Past journalSegmentBytes it rotates to <id>.out.1,
//     so the journal keeps the latest 1–2 segments: the end of a run is where
//     its verdict is.
//
// On start the daemon restores the records into the registry. A record still
// "running" there belongs to a process the daemon lost track of — a graceful
// stop kills its processes and journals them as killed first — so it comes
// back "stale", with a final stderr line saying the restart lost it. Records
// that ended more than journalRetention ago, and all but the newest
// journalMaxRecords, are deleted.
//
// The journal is wired into the manager as its PersistenceCallback; it is the
// only persistence a daemon has (the API server has no BackgroundManager).

const (
	// journalSegmentBytes is when an output file rotates.
	journalSegmentBytes = 256 << 10
	// journalRetention is how long an ended process's record is kept.
	journalRetention = 24 * time.Hour
	// journalMaxRecords bounds how many records are kept, and so restored:
	// a restored record's output is held in memory, like a live one's.
	journalMaxRecords = 100
	// journalPruneEvery throttles the prune a status change triggers.
	journalPruneEvery = 10 * time.Minute

	// StatusStale is a restored record whose process the daemon lost track of.
	StatusStale = "stale"
)

// journalIDPattern is what a journal file name may be built from. Ids are
// uuids the manager generates; anything else never reaches the file system.
var journalIDPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

// journalRecord is the on-disk record of one background process.
type journalRecord struct {
	ID             string     `json:"id"`
	Command        string     `json:"command"`
	Status         string     `json:"status"`
	StartTime      time.Time  `json:"start_time"`
	EndTime        *time.Time `json:"end_time,omitempty"`
	ExitCode       *int       `json:"exit_code,omitempty"`
	PID            int        `json:"pid,omitempty"`
	WorkingDir     string     `json:"working_dir"`
	WorktreeID     string     `json:"worktree_id,omitempty"`
	PackageCommand bool       `json:"package_command,omitempty"`
	SessionID      string     `json:"session_id,omitempty"`
	ChatID         string     `json:"chat_id,omitempty"`
	ThreadID       string     `json:"thread_id,omitempty"`
	Credentials    string     `json:"credentials,omitempty"`
	KeepAlive      bool       `json:"keep_alive,omitempty"`
	GrantID        string     `json:"grant_id,omitempty"`
	PRReceipt      string     `json:"pr_receipt,omitempty"`

	// StartTicks and PGID identify the process across pid reuse
	// (osutil.ProcessIdentity: its start time and process group); Cgroup is
	// its proctree cgroup. FileOutput marks a file-backed process, whose
	// output is in <id>.stdout and <id>.stderr (an older release's: background_legacy.go).
	StartTicks uint64 `json:"start_ticks,omitempty"`
	PGID       int    `json:"pgid,omitempty"`
	Cgroup     string `json:"cgroup,omitempty"`
	FileOutput bool   `json:"file_output,omitempty"`
	// Footprint is what the process holds when it is a credsandbox init
	// (proctree.Tree.Footprint), so the image a self-update execs into can
	// enter it in the process ledger again (adopt): undumpable, an init it
	// cannot account for holds every worktree reclaim on the machine.
	Footprint []string `json:"footprint,omitempty"`
	// HandedOff marks a running process an image handed to the next one
	// across a self-update's exec, to be read on from the offsets
	// (background_legacy.go).
	HandedOff    bool  `json:"handed_off,omitempty"`
	StdoutOffset int64 `json:"stdout_offset,omitempty"`
	StderrOffset int64 `json:"stderr_offset,omitempty"`
}

// BackgroundJournal persists background-process records to a directory.
type BackgroundJournal struct {
	dir string
	now func() time.Time

	// mu serializes every write: a kill's status change and the completion
	// it races must land in the order the manager made them.
	mu        sync.Mutex
	lastPrune time.Time
}

// NewBackgroundJournal returns a journal kept in dir, created on first write.
func NewBackgroundJournal(dir string) *BackgroundJournal {
	return &BackgroundJournal{dir: dir, now: time.Now}
}

// Callback is the journal as the manager's persistence hooks.
//
// A journal that cannot write (a full disk) never fails the command: the
// process runs, untracked across a restart, and the failure is a warning.
func (j *BackgroundJournal) Callback() *PersistenceCallback {
	return &PersistenceCallback{
		OnCreate: func(process *BackgroundProcess) error {
			if err := j.recordStart(process); err != nil {
				logging.Warn("Background journal: could not record process", "id", process.ID, "error", err)
				return fmt.Errorf("%w: %v", ErrPersistenceSkipped, err)
			}
			return nil
		},
		OnStatusChange: func(processID, status string, exitCode *int, endTime *time.Time) error {
			if err := j.recordStatus(processID, status, exitCode, endTime); err != nil {
				logging.Warn("Background journal: could not record status", "id", processID, "status", status, "error", err)
			}
			return nil
		},
		OnOutput: func(processID string, lines []OutputLineWithSeq) error {
			if err := j.appendOutput(processID, lines); err != nil {
				logging.Warn("Background journal: could not record output", "id", processID, "error", err)
			}
			return nil
		},
		OnHandOff: j.recordHandOff,
	}
}

// recordHandOff marks a running record handed off to the next image, with
// the output offsets it reads on from. The error is the handoff's: a record
// that cannot say so is not adopted, so the process is stopped instead.
func (j *BackgroundJournal) recordHandOff(id string, offsets [2]int64) error {
	if !journalIDPattern.MatchString(id) {
		return fmt.Errorf("unjournalable process id %q", id)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	rec, err := j.readRecordLocked(id)
	if err != nil {
		return err
	}
	if rec.Status != "running" {
		return fmt.Errorf("process %s already %s", id, rec.Status)
	}
	if !rec.FileOutput {
		return fmt.Errorf("process %s has no output files", id)
	}
	rec.HandedOff, rec.StdoutOffset, rec.StderrOffset = true, offsets[0], offsets[1]
	return j.writeRecordLocked(rec)
}

// Install restores the journal into m (Restore), with the processes the
// previous image handed over, makes the journal m's persistence, and then
// starts waiting for them: only once their status changes reach the journal. m
// is their owner from then on (hotswap.TakeAs).
func (j *BackgroundJournal) Install(m *BackgroundManager, restartedAt time.Time) (restored int, err error) {
	hotswap.TakeAs(hotswap.KindBackground, m, func(handed []hotswap.Process) {
		restored, err = j.install(m, restartedAt, handed)
	})
	return restored, err
}

func (j *BackgroundJournal) install(m *BackgroundManager, restartedAt time.Time, handed []hotswap.Process) (int, error) {
	restored, err := j.restore(m, restartedAt, handed)
	if err == nil {
		m.SetPersistenceCallback(j.Callback())
	}
	// Whatever became of the journal, the processes taken over run on.
	m.resumeAdopted()
	return restored, err
}

func (j *BackgroundJournal) recordPath(id string) string { return filepath.Join(j.dir, id+".json") }
func (j *BackgroundJournal) outputPath(id string) string { return filepath.Join(j.dir, id+".out") }

// recordOf is process as the journal records it.
func recordOf(process *BackgroundProcess) journalRecord {
	pid := process.GetPID()
	process.outputMu.RLock()
	defer process.outputMu.RUnlock()
	return journalRecord{
		ID:             process.ID,
		Command:        process.Command,
		Status:         process.Status,
		StartTime:      process.StartTime,
		EndTime:        process.EndTime,
		ExitCode:       process.ExitCode,
		PID:            pid,
		WorkingDir:     process.WorkingDir,
		WorktreeID:     process.WorktreeID,
		PackageCommand: process.PackageCommand,
		SessionID:      process.SessionID,
		ChatID:         process.ChatID,
		ThreadID:       process.ThreadID,
		Credentials:    process.Credentials,
		KeepAlive:      process.KeepAlive,
		GrantID:        process.GrantID,
		PRReceipt:      process.prReceipt,
		StartTicks:     process.identity.Start,
		PGID:           process.identity.PGID,
		Cgroup:         process.tree.Cgroup(),
		FileOutput:     process.fileOut != nil,
		Footprint:      process.tree.Footprint(),
	}
}

func (j *BackgroundJournal) recordStart(process *BackgroundProcess) error {
	if !journalIDPattern.MatchString(process.ID) {
		return fmt.Errorf("unjournalable process id %q", process.ID)
	}
	rec := recordOf(process)
	j.mu.Lock()
	defer j.mu.Unlock()
	// The directory is made by Restore, never here: a journal whose directory
	// is gone (a removed data dir) records nothing rather than recreate it.
	return j.writeRecordLocked(rec)
}

func (j *BackgroundJournal) recordStatus(id, status string, exitCode *int, endTime *time.Time) error {
	if !journalIDPattern.MatchString(id) {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	rec, err := j.readRecordLocked(id)
	if errors.Is(err, fs.ErrNotExist) {
		// Never journaled (its start could not be written): nothing to update.
		return nil
	}
	if err != nil {
		return err
	}
	rec.Status = status
	rec.ExitCode = exitCode
	rec.EndTime = endTime
	if err := j.writeRecordLocked(rec); err != nil {
		return err
	}
	if j.now().Sub(j.lastPrune) >= journalPruneEvery {
		j.lastPrune = j.now()
		if err := j.pruneLocked(); err != nil {
			logging.Warn("Background journal: prune failed", "dir", j.dir, "error", err)
		}
	}
	return nil
}

func (j *BackgroundJournal) appendOutput(id string, lines []OutputLineWithSeq) error {
	if len(lines) == 0 || !journalIDPattern.MatchString(id) {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, err := os.Stat(j.recordPath(id)); err != nil {
		// No record (never journaled, or pruned): output alone restores nothing.
		return nil
	}
	return j.appendOutputLocked(id, lines)
}

func (j *BackgroundJournal) readRecordLocked(id string) (journalRecord, error) {
	var rec journalRecord
	data, err := os.ReadFile(j.recordPath(id))
	if err != nil {
		return rec, err
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		return rec, fmt.Errorf("unreadable record %s: %w", id, err)
	}
	return rec, nil
}

// writeRecordLocked replaces the record atomically: a crash mid-write leaves
// the previous record, never a torn one.
func (j *BackgroundJournal) writeRecordLocked(rec journalRecord) error {
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(j.dir, rec.ID+".json.tmp-*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), j.recordPath(rec.ID)); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return nil
}

func (j *BackgroundJournal) removeLocked(id string) {
	files := outputFilePaths(j.dir, id)
	for _, p := range []string{j.recordPath(id), j.outputPath(id), j.outputPath(id) + ".1", files[0], files[1]} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			logging.Warn("Background journal: could not remove", "path", p, "error", err)
		}
	}
}

// loadRecordsLocked reads every record in the journal, deleting what is past
// retention, over the record bound, unreadable, or a leftover temp file. The
// survivors come back newest first. A record live says is a running process's
// is outside the bound.
func (j *BackgroundJournal) loadRecordsLocked(live func(journalRecord) bool) ([]journalRecord, error) {
	entries, err := os.ReadDir(j.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	now := j.now()
	var records []journalRecord
	for _, e := range entries {
		name := e.Name()
		if strings.Contains(name, ".json.tmp-") {
			_ = os.Remove(filepath.Join(j.dir, name))
			continue
		}
		id, ok := strings.CutSuffix(name, ".json")
		if !ok || !journalIDPattern.MatchString(id) {
			continue
		}
		rec, err := j.readRecordLocked(id)
		if err != nil || rec.ID != id {
			logging.Warn("Background journal: dropping unreadable record", "id", id, "error", err)
			j.removeLocked(id)
			continue
		}
		if rec.EndTime != nil && now.Sub(*rec.EndTime) > journalRetention {
			j.removeLocked(id)
			continue
		}
		records = append(records, rec)
	}
	// Output files whose record is gone.
	for _, e := range entries {
		name := e.Name()
		base := strings.TrimSuffix(strings.TrimSuffix(name, ".1"), ".out")
		for _, suffix := range []string{stdoutFileSuffix, stderrFileSuffix} {
			if b, ok := strings.CutSuffix(name, suffix); ok {
				base = b
			}
		}
		if base == name || !journalIDPattern.MatchString(base) {
			continue
		}
		if _, err := os.Stat(j.recordPath(base)); errors.Is(err, fs.ErrNotExist) {
			_ = os.Remove(filepath.Join(j.dir, name))
		}
	}
	// The bound: a live process's record is never dropped for count alone, and
	// the newest others fill what is left of journalMaxRecords.
	sort.SliceStable(records, func(a, b int) bool {
		if !records[a].StartTime.Equal(records[b].StartTime) {
			return records[a].StartTime.After(records[b].StartTime)
		}
		return records[a].ID < records[b].ID
	})
	room := journalMaxRecords
	for _, rec := range records {
		if live(rec) {
			room--
		}
	}
	kept := records[:0]
	for _, rec := range records {
		switch {
		case live(rec):
		case room > 0:
			room--
		default:
			j.removeLocked(rec.ID)
			continue
		}
		kept = append(kept, rec)
	}
	return kept, nil
}

// pruneLocked applies retention and the bound while the daemon runs: a
// "running" record there may be a live process, so it is kept.
func (j *BackgroundJournal) pruneLocked() error {
	_, err := j.loadRecordsLocked(func(rec journalRecord) bool { return rec.Status == "running" })
	return err
}

// readOutputLocked reads a record's journaled output, oldest first, and
// whether an earlier segment was dropped.
func (j *BackgroundJournal) readOutputLocked(id string) ([]OutputLineWithSeq, bool) {
	var lines []OutputLineWithSeq
	read := func(path string) bool {
		f, err := os.Open(path)
		if err != nil {
			return false
		}
		defer f.Close()
		lines = append(lines, decodeLines(f)...)
		return true
	}
	rotated := read(j.outputPath(id) + ".1")
	read(j.outputPath(id))
	return lines, rotated
}

// Restore loads the journal's records into m, as of restartedAt (when this
// daemon started). It returns how many it restored. Records m already holds
// are left alone.
func (j *BackgroundJournal) Restore(m *BackgroundManager, restartedAt time.Time) (int, error) {
	return j.restore(m, restartedAt, nil)
}

func (j *BackgroundJournal) restore(m *BackgroundManager, restartedAt time.Time, handed []hotswap.Process) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	// The processes handed over first, from the handoff alone: nothing the
	// journal lacks, or fails to do, may lose a running command.
	restored := 0
	var taken []journalRecord
	for _, p := range handed {
		lines, _ := j.readOutputLocked(p.ID)
		process, err := m.takeOver(p, lines)
		if err != nil {
			logging.Warn("Background journal: a process handed over cannot be taken over", "id", p.ID, "pid", p.PID, "error", err)
			continue
		}
		restored++
		taken = append(taken, recordOf(process))
	}
	if err := os.MkdirAll(j.dir, 0o700); err != nil {
		return restored, err
	}
	for _, rec := range taken {
		if err := j.writeRecordLocked(rec); err != nil {
			logging.Warn("Background journal: could not record a process taken over", "id", rec.ID, "error", err)
		}
	}
	// Restore runs before this daemon journals anything else
	// (installBackgroundJournal sets the callback after it), so a "running"
	// record is one the restart lost — about to become stale, and the bound
	// applies to it — unless m runs its process, or it was handed off to this
	// very image to adopt (background_legacy.go).
	records, err := j.loadRecordsLocked(func(rec journalRecord) bool {
		return rec.Status == "running" && (rec.HandedOff || m.holds(rec.ID))
	})
	if err != nil {
		return restored, err
	}
	j.lastPrune = j.now()

	for _, rec := range records {
		if m.holds(rec.ID) {
			// Live in m, not lost: just taken over, or this process's
			// runtime started again (a self-update whose exec failed).
			continue
		}
		lines, rotated := j.readOutputLocked(rec.ID)
		// A record the previous image handed off across its exec, whose
		// process is still here and still this process's own, is adopted
		// as it is: running, same id, output read on where it was.
		var adopted *adoption
		if rec.Status == "running" && rec.HandedOff {
			a, err := adoptable(rec, j.dir)
			if err != nil {
				logging.Warn("Background journal: a handed-off process cannot be adopted", "id", rec.ID, "pid", rec.PID, "error", err)
			}
			adopted = a
			// Adopted or not, the handoff is spent.
			rec.HandedOff = false
			if err := j.writeRecordLocked(rec); err != nil {
				logging.Warn("Background journal: could not record an adoption", "id", rec.ID, "error", err)
			}
		}
		var notes []string
		if rec.Status == "running" && adopted == nil {
			stopOrphan(rec)
			notes = append(notes, fmt.Sprintf(
				"[reliant] The daemon restarted at %s while this command was running, so it lost track of it: "+
					"its exit status and any later output are unknown. Re-run it if you still need its result.",
				restartedAt.UTC().Format(time.RFC3339)))
			end := restartedAt
			rec.Status = StatusStale
			rec.EndTime = &end
			if err := j.writeRecordLocked(rec); err != nil {
				logging.Warn("Background journal: could not mark record stale", "id", rec.ID, "error", err)
			}
		}

		var seq int64
		if n := len(lines); n > 0 {
			seq = lines[n-1].Sequence
		}
		var noteLines []OutputLineWithSeq
		for _, note := range notes {
			seq++
			noteLines = append(noteLines, OutputLineWithSeq{Type: "stderr", Text: note, Sequence: seq})
		}
		if len(noteLines) > 0 {
			// Journaled too, so a second restart still says why.
			if err := j.appendOutputLocked(rec.ID, noteLines); err != nil {
				logging.Warn("Background journal: could not record restart note", "id", rec.ID, "error", err)
			}
			lines = append(lines, noteLines...)
		}
		if rotated {
			first := int64(0)
			if len(lines) > 0 {
				first = lines[0].Sequence - 1
			}
			lines = append([]OutputLineWithSeq{{
				Type:     "stderr",
				Text:     "[reliant] Earlier output of this command was not kept across the daemon restart.",
				Sequence: first,
			}}, lines...)
		}

		if adopted != nil {
			if m.adopt(rec, adopted, lines, seq) {
				restored++
			}
			continue
		}
		if m.restoreRecord(rec, lines, seq) {
			restored++
		}
	}
	return restored, nil
}

// holds reports whether m has a process with id.
func (m *BackgroundManager) holds(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.processes[id]
	return ok
}

func encodeLines(w io.Writer, lines []OutputLineWithSeq) error {
	enc := json.NewEncoder(w)
	for _, line := range lines {
		if err := enc.Encode(line); err != nil {
			return err
		}
	}
	return nil
}

// decodeLines reads what encodeLines wrote, skipping a torn line.
func decodeLines(r io.Reader) (lines []OutputLineWithSeq) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 2*maxOutputLineBytes+1024)
	for sc.Scan() {
		var line OutputLineWithSeq
		if json.Unmarshal(sc.Bytes(), &line) == nil {
			lines = append(lines, line)
		}
	}
	return lines
}

// appendOutputLocked appends lines to id's output file, rotating it first
// when they would take it past journalSegmentBytes. The caller holds j.mu.
func (j *BackgroundJournal) appendOutputLocked(id string, lines []OutputLineWithSeq) error {
	var buf bytes.Buffer
	if err := encodeLines(&buf, lines); err != nil {
		return err
	}
	path := j.outputPath(id)
	if info, err := os.Stat(path); err == nil && info.Size()+int64(buf.Len()) > journalSegmentBytes {
		if err := os.Rename(path, path+".1"); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(buf.Bytes())
	cerr := f.Close()
	return errors.Join(werr, cerr)
}

// restoreRecord adds an ended process, as the journal kept it, to the
// registry. It has no command or process tree: it can be listed, read and
// waited on (it has ended), never killed. False if m already has the id.
func (m *BackgroundManager) restoreRecord(rec journalRecord, lines []OutputLineWithSeq, seq int64) bool {
	process := restoredProcess(rec, lines, seq)
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.processes[rec.ID]; exists {
		return false
	}
	m.processes[rec.ID] = process
	return true
}

// restoredProcess is rec as an ended process, its output lines up to seq.
func restoredProcess(rec journalRecord, lines []OutputLineWithSeq, seq int64) *BackgroundProcess {
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	for _, line := range lines {
		buf := stdout
		if line.Type == "stderr" {
			buf = stderr
		}
		buf.WriteString(line.Text)
		buf.WriteByte('\n')
	}
	done := make(chan struct{})
	close(done)
	process := &BackgroundProcess{
		ID:             rec.ID,
		Command:        rec.Command,
		Status:         rec.Status,
		StartTime:      rec.StartTime,
		EndTime:        rec.EndTime,
		ExitCode:       rec.ExitCode,
		WorkingDir:     rec.WorkingDir,
		WorktreeID:     rec.WorktreeID,
		PackageCommand: rec.PackageCommand,
		SessionID:      rec.SessionID,
		ChatID:         rec.ChatID,
		ThreadID:       rec.ThreadID,
		Credentials:    rec.Credentials,
		KeepAlive:      rec.KeepAlive,
		GrantID:        rec.GrantID,
		prReceipt:      rec.PRReceipt,
		prURLs:         ghshim.ReadReceipt(rec.PRReceipt),
		stdout:         stdout,
		stderr:         stderr,
		combinedOutput: lines,
		outputSeq:      seq,
		done:           done,
		subscribers:    make(map[string]chan OutputLineWithSeq),
	}
	if process.combinedOutput == nil {
		process.combinedOutput = make([]OutputLineWithSeq, 0)
	}
	return process
}
