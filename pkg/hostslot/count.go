package hostslot

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/atomicfile"
)

// Slot count file: the class directory's slot-count file sets a class's slot
// count for every process on the machine, holding "<slots>" or
// "<slots>,<bulk>": 20,8 is 20 slots of which bulk holders use at most 8. A
// waiter reads it again on every attempt, so a new count reaches commands that
// already wait, and a long-lived parent (a daemon that starts them) needs no
// restart.
//
// SlotsEnv in Options.Env, like Options.Slots, wins over the file. A file that
// is missing or does not parse leaves DefaultSlots. ExpressSlotsEnv keeps its
// meaning: the bulk maximum can reserve more slots for express than it says,
// never fewer.
//
// A lower count never touches a holder: one whose index is past the new count
// runs to its end, and until then the class has more holders than slots.

// SlotCountFile is the class directory's file that sets the slot count.
const SlotCountFile = "slot-count"

// refused reports whether an error is Windows refusing a file only while
// another handle has it open; always false elsewhere. A seam for the tests.
var refused = atomicfile.Transient

// refusedRetryBudget outlasts the reads and replaces of the other processes,
// each of a few bytes.
const refusedRetryBudget = 2 * time.Second

// retryRefused runs op until it succeeds, fails for another reason than
// refused, or refusedRetryBudget is over. On Windows a virus scanner, or a
// forge that reads a setting file with os.ReadFile, can still refuse it.
func retryRefused(op func() error) error {
	deadline := time.Now().Add(refusedRetryBudget)
	for delay := time.Millisecond; ; delay = min(2*delay, 50*time.Millisecond) {
		err := op()
		if err == nil || !refused(err) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(delay)
	}
}

// Seams for the tests: how the file is read, and whether a replace can hide it
// from a reader for an instant, which only Windows does.
var (
	readFile         = readSettingFile
	replaceHidesFile = runtime.GOOS == "windows"
)

// hiddenLooks is how many more times a reader looks for a file that a replace
// may be hiding, 1, 2 and 4 ms apart. Few, because most machines have no
// setting file and every attempt of a waiter reads them.
const hiddenLooks = 3

// readSetting reads a setting file of the class directory: the slot count, the
// CPU pressure or the load ceiling. A reader that gave up at the first refusal,
// or took a file that is being replaced for a missing one, would go by the
// machine's default for that attempt.
func readSetting(path string) (data []byte, err error) {
	for look := 0; ; look++ {
		err = retryRefused(func() error {
			data, err = readFile(path)
			return err
		})
		if !replaceHidesFile || look == hiddenLooks || !errors.Is(err, fs.ErrNotExist) {
			return data, err
		}
		time.Sleep(time.Millisecond << look)
	}
}

// recount resolves c's slots from the class directory's SlotCountFile, else
// from the machine. A capacity set by SlotsEnv or Options.Slots is returned as
// it is.
func (c Capacity) recount(dir string, env []string) (Capacity, error) {
	if !c.fileCounts {
		return c, nil
	}
	c.Slots, c.Source = DefaultSlots(c.Machine), c.defaultSource()
	bulk := 0
	path := filepath.Join(dir, SlotCountFile)
	if data, err := readSetting(path); err == nil {
		line, _, _ := strings.Cut(string(data), "\n")
		if n, b, ok := parseSlotCount(line); ok {
			c.Slots, c.Source, bulk = n, path, b
		} else {
			c.Source += fmt.Sprintf("; %s: %q is not <slots>[,<bulk>]", path, strings.TrimSpace(line))
		}
	}
	if err := c.resolveExpress(env); err != nil {
		return Capacity{}, err
	}
	if bulk > 0 && c.bulkSlots() > bulk {
		c.Express, c.ExpressSource = c.Slots-bulk, fmt.Sprintf("%s: bulk holds at most %d", path, bulk)
	}
	if err := c.resolveShare(env); err != nil {
		return Capacity{}, err
	}
	return c, nil
}

// parseSlotCount reads "<slots>" or "<slots>,<bulk>"; bulk is 0 when not named.
func parseSlotCount(v string) (slots, bulk int, ok bool) {
	s, b, both := strings.Cut(v, ",")
	slots, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || slots < 1 {
		return 0, 0, false
	}
	if !both {
		return slots, 0, true
	}
	bulk, err = strconv.Atoi(strings.TrimSpace(b))
	if err != nil || bulk < 1 || bulk > slots {
		return 0, 0, false
	}
	return slots, bulk, true
}

// SetSlotCount writes the machine's slot count for class, the file every
// waiter reads, with at most bulk of the slots for bulk holders (0: no maximum
// of its own). slots 0 removes the file: the machine's default.
func SetSlotCount(class string, opt Options, slots, bulk int) error {
	if err := validClass(class); err != nil {
		return err
	}
	if slots < 0 || bulk < 0 || bulk > slots {
		return fmt.Errorf("slot count %d with %d for bulk: want a positive number of slots, and at most that many for bulk", slots, bulk)
	}
	dir, err := opt.classDir(class)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, SlotCountFile)
	if slots == 0 {
		return removeSetting(path)
	}
	v := strconv.Itoa(slots)
	if bulk > 0 {
		v += "," + strconv.Itoa(bulk)
	}
	return writeSetting(path, v)
}

// removeSetting removes a setting file; one that is not there is no error.
func removeSetting(path string) error {
	if err := retryRefused(func() error { return os.Remove(path) }); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// writeSetting puts v into a setting file in one step, so a reader finds the
// old value or the new one.
func writeSetting(path, v string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := tmp.Chmod(0o644); err != nil {
		return err
	}
	if _, err := tmp.WriteString(v + "\n"); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return retryRefused(func() error { return replaceSettingFile(tmp.Name(), path) })
}
