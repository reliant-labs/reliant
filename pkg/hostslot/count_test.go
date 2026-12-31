package hostslot

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func countOpts(t *testing.T, env ...string) Options {
	t.Helper()
	return Options{Dir: t.TempDir(), Poll: 5 * time.Millisecond, Env: env}
}

func writeCount(t *testing.T, opt Options, v string) {
	t.Helper()
	dir, err := opt.classDir(Heavy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, SlotCountFile), []byte(v), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCapacity_SlotCountFile(t *testing.T) {
	def := DefaultSlots(poolMachine())
	defExpress := DefaultExpressSlots(def)
	for _, tc := range []struct {
		name, file     string
		env            []string
		slots, express int
		unlimited      bool
	}{
		{name: "no file", slots: def, express: defExpress},
		{name: "a count", file: "20\n", slots: 20, express: 5},
		{name: "only the first line", file: "20\nnote\n", slots: 20, express: 5},
		{name: "a bulk maximum", file: "20,8", slots: 20, express: 12},
		{name: "a bulk maximum over the daemon's reservation", file: "20,8", env: []string{"FORGE_HEAVY_EXPRESS_SLOTS=8"}, slots: 20, express: 12},
		{name: "a reservation larger than the bulk maximum leaves", file: "20,8", env: []string{"FORGE_HEAVY_EXPRESS_SLOTS=15"}, slots: 20, express: 15},
		{name: "the variable wins", file: "20,8", env: []string{"FORGE_HEAVY_SLOTS=6"}, slots: 6, express: 1},
		{name: "the variable switches the limit off", file: "20", env: []string{"FORGE_HEAVY_SLOTS=off"}, unlimited: true},
		{name: "empty", file: "\n", slots: def, express: defExpress},
		{name: "zero", file: "0", slots: def, express: defExpress},
		{name: "negative", file: "-4", slots: def, express: defExpress},
		{name: "garbage", file: "lots", slots: def, express: defExpress},
		{name: "off is not a count", file: "off", slots: def, express: defExpress},
		{name: "no bulk slot", file: "20,0", slots: def, express: defExpress},
		{name: "more bulk than slots", file: "8,20", slots: def, express: defExpress},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opt := countOpts(t, tc.env...)
			if tc.file != "" {
				writeCount(t, opt, tc.file)
			}
			c, err := opt.capacity(Heavy)
			if err != nil {
				t.Fatal(err)
			}
			if c.Slots != tc.slots || c.Express != tc.express || c.Unlimited != tc.unlimited {
				t.Errorf("%d slots, %d express, unlimited %v (%s; %s), want %d, %d, %v",
					c.Slots, c.Express, c.Unlimited, c.Source, c.ExpressSource, tc.slots, tc.express, tc.unlimited)
			}
			// CapacityFor finds the same file through the variable that names the directory.
			viaEnv, err := CapacityFor(Heavy, append([]string{EnvDir + "=" + opt.Dir}, tc.env...))
			if err != nil || viaEnv != c {
				t.Errorf("CapacityFor = %+v, %v; want %+v", viaEnv, err, c)
			}
		})
	}
}

func TestSetSlotCount(t *testing.T) {
	opt := countOpts(t)
	read := func() string {
		b, err := os.ReadFile(filepath.Join(opt.Dir, Heavy, SlotCountFile))
		if err != nil {
			return "<none>"
		}
		return string(b)
	}
	for _, tc := range []struct {
		slots, bulk int
		wantErr     bool
		want        string
	}{
		{20, 8, false, "20,8\n"},
		{12, 0, false, "12\n"},
		{-1, 0, true, "12\n"},
		{8, 9, true, "12\n"},
		{0, 0, false, "<none>"},
		{0, 0, false, "<none>"},
	} {
		if err := SetSlotCount(Heavy, opt, tc.slots, tc.bulk); (err != nil) != tc.wantErr {
			t.Errorf("SetSlotCount(%d, %d) = %v, want error %v", tc.slots, tc.bulk, err, tc.wantErr)
		}
		if got := read(); got != tc.want {
			t.Errorf("after SetSlotCount(%d, %d): %q, want %q", tc.slots, tc.bulk, got, tc.want)
		}
	}
}

func TestSetSlotCount_RenameFailureCleansUp(t *testing.T) {
	opt := countOpts(t)
	dir, err := opt.classDir(Heavy)
	if err != nil {
		t.Fatal(err)
	}
	// A directory at the destination prevents publishing the temporary file.
	if err := os.Mkdir(filepath.Join(dir, SlotCountFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := SetSlotCount(Heavy, opt, 20, 8); err == nil {
		t.Fatal("SetSlotCount succeeded with a directory at the destination")
	}
	temps, err := filepath.Glob(filepath.Join(dir, SlotCountFile+".tmp*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(temps) != 0 {
		t.Errorf("temporary files left after failed rename: %v", temps)
	}
}

func TestSetSlotCount_ConcurrentWriters(t *testing.T) {
	opt := countOpts(t)
	counts := []struct {
		slots, bulk int
		want        string
	}{
		{12, 0, "12\n"},
		{234, 56, "234,56\n"},
		{7890, 1234, "7890,1234\n"},
	}
	if err := SetSlotCount(Heavy, opt, counts[0].slots, counts[0].bulk); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(opt.Dir, Heavy)
	path := filepath.Join(dir, SlotCountFile)
	start := make(chan struct{})
	var writers sync.WaitGroup
	for i := 0; i < 8; i++ {
		writers.Add(1)
		go func(offset int) {
			defer writers.Done()
			<-start
			for j := 0; j < 50; j++ {
				c := counts[(offset+j)%len(counts)]
				if err := SetSlotCount(Heavy, opt, c.slots, c.bulk); err != nil {
					t.Errorf("SetSlotCount: %v", err)
					return
				}
			}
		}(i)
	}
	done := make(chan struct{})
	go func() {
		writers.Wait()
		close(done)
	}()
	close(start)
read:
	for {
		data, err := readSetting(path)
		if err != nil {
			t.Errorf("read slot count: %v", err)
			break
		}
		valid := false
		for _, c := range counts {
			if string(data) == c.want {
				valid = true
				break
			}
		}
		if !valid {
			t.Errorf("read incomplete or unsubmitted count %q", data)
			break
		}
		select {
		case <-done:
			break read
		default:
		}
	}
	<-done
	temps, err := filepath.Glob(filepath.Join(dir, SlotCountFile+".tmp*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(temps) != 0 {
		t.Errorf("temporary files left after concurrent writes: %v", temps)
	}
}

// On Windows os.Rename is refused here, for as long as the reader has the file.
func TestReplaceCountFile_WhileAReaderHasItOpen(t *testing.T) {
	dir := t.TempDir()
	path, tmp := filepath.Join(dir, SlotCountFile), filepath.Join(dir, "new")
	for p, v := range map[string]string{path: "12\n", tmp: "20,8\n"} {
		if err := os.WriteFile(p, []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	reader, err := root.Open(SlotCountFile) // as readSettingFile opens it
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := replaceSettingFile(tmp, path); err != nil {
		t.Fatalf("replace while a reader has the file open: %v", err)
	}
	if got, err := readSettingFile(path); err != nil || string(got) != "20,8\n" {
		t.Errorf("read %q, %v after the replace, want the new count", got, err)
	}
	if old, err := io.ReadAll(reader); err != nil || string(old) != "12\n" {
		t.Errorf("the open reader got %q, %v, want the count it opened", old, err)
	}
}

func TestRetryRefused(t *testing.T) {
	errRefused, errOther := errors.New("another handle has it open"), errors.New("no such file")
	was := refused
	refused = func(err error) bool { return errors.Is(err, errRefused) }
	t.Cleanup(func() { refused = was })
	for _, tc := range []struct {
		name  string
		errs  []error // what each attempt returns
		calls int
		want  error
	}{
		{"at once", []error{nil}, 1, nil},
		{"after two refusals", []error{errRefused, errRefused, nil}, 3, nil},
		{"another error is final", []error{errOther, nil}, 1, errOther},
		{"another error after a refusal", []error{errRefused, errOther, nil}, 2, errOther},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			err := retryRefused(func() error { calls++; return tc.errs[calls-1] })
			if !errors.Is(err, tc.want) || calls != tc.calls {
				t.Errorf("%v after %d attempt(s), want %v after %d", err, calls, tc.want, tc.calls)
			}
		})
	}
}

func TestReadSlotCount_FileHiddenByAReplace(t *testing.T) {
	missing := &os.PathError{Op: "open", Path: SlotCountFile, Err: os.ErrNotExist}
	wasRead, wasHides := readFile, replaceHidesFile
	t.Cleanup(func() { readFile, replaceHidesFile = wasRead, wasHides })
	for _, tc := range []struct {
		name   string
		hides  bool
		misses int // reads that find no file before one does
		reads  int
		want   string
	}{
		{"there", true, 0, 1, "12\n"},
		{"hidden for one read", true, 1, 2, "12\n"},
		{"hidden until the last look", true, hiddenLooks, hiddenLooks + 1, "12\n"},
		{"missing", true, hiddenLooks + 1, hiddenLooks + 1, ""},
		{"missing where a replace hides nothing", false, 1, 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			replaceHidesFile = tc.hides
			readFile = func(string) ([]byte, error) {
				if reads++; reads <= tc.misses {
					return nil, missing
				}
				return []byte("12\n"), nil
			}
			data, err := readSetting(SlotCountFile)
			if string(data) != tc.want || reads != tc.reads {
				t.Errorf("read %q after %d read(s), want %q after %d", data, reads, tc.want, tc.reads)
			}
			if found := tc.want != ""; found != (err == nil) || (!found && !errors.Is(err, os.ErrNotExist)) {
				t.Errorf("error %v, want found = %v", err, found)
			}
		})
	}
}

// queued starts an Acquire that must wait, and returns once it is queued.
func queued(t *testing.T, opt Options, lane string) <-chan *Slot {
	t.Helper()
	opt.Lane = lane
	got := make(chan *Slot, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	go func() {
		s, err := Acquire(ctx, Heavy, opt)
		if err != nil {
			t.Errorf("Acquire: %v", err)
			close(got)
			return
		}
		got <- s
	}()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		rep, err := Status(Heavy, opt)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range rep.Waiting {
			if w.Lane == lane {
				return got
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the waiter never queued")
		}
	}
}

func takes(t *testing.T, ch <-chan *Slot, what string) *Slot {
	t.Helper()
	select {
	case s := <-ch:
		if s == nil {
			t.Fatal(what)
		}
		return s
	case <-time.After(5 * time.Second):
		t.Fatal(what)
	}
	return nil
}

func letGo(t *testing.T, s *Slot) {
	t.Helper()
	if err := s.Release(); err != nil {
		t.Errorf("Release: %v", err)
	}
}

func TestAcquire_WaiterReadsANewSlotCount(t *testing.T) {
	opt := countOpts(t, "FORGE_HEAVY_CPU_PRESSURE=off", "FORGE_HEAVY_LOAD_CEILING=off")
	writeCount(t, opt, "2,1")
	bulk := acquire(t, opt)
	ex := opt
	ex.Lane = LaneExpress
	express := acquire(t, ex)

	bulkWaits, expressWaits := queued(t, opt, LaneBulk), queued(t, opt, LaneExpress)
	if err := SetSlotCount(Heavy, opt, 4, 1); err != nil {
		t.Fatal(err)
	}
	second := takes(t, expressWaits, "an express waiter did not take a slot the new count added")
	if n := second.Capacity().Slots; n != 4 {
		t.Errorf("the waiter's capacity is %d slots, want the new count 4", n)
	}
	letGo(t, express) // index 1 is free now, and still past the bulk maximum
	select {
	case <-bulkWaits:
		t.Fatal("a bulk waiter took a slot past the bulk maximum of 1")
	case <-time.After(100 * time.Millisecond):
	}
	if err := SetSlotCount(Heavy, opt, 4, 2); err != nil {
		t.Fatal(err)
	}
	other := takes(t, bulkWaits, "a bulk waiter did not take a slot after the bulk maximum rose")
	for _, s := range []*Slot{bulk, second, other} {
		letGo(t, s)
	}
}

func TestAcquire_LowerSlotCountLeavesHoldersRunning(t *testing.T) {
	opt := countOpts(t, "FORGE_HEAVY_EXPRESS_SLOTS=0", "FORGE_HEAVY_CPU_PRESSURE=off", "FORGE_HEAVY_LOAD_CEILING=off")
	writeCount(t, opt, "3")
	held := []*Slot{acquire(t, opt), acquire(t, opt), acquire(t, opt)}
	if err := SetSlotCount(Heavy, opt, 1, 0); err != nil {
		t.Fatal(err)
	}
	rep, err := Status(Heavy, opt)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Holders) != 3 || rep.Capacity.Slots != 1 {
		t.Fatalf("%d holders of %d slots, want all 3 still holding under a count of 1", len(rep.Holders), rep.Capacity.Slots)
	}
	waits := queued(t, opt, LaneBulk)
	var last *Slot
	for _, s := range held {
		if s.index == 0 {
			last = s
			continue
		}
		letGo(t, s)
	}
	select {
	case <-waits:
		t.Fatal("a waiter took an index past the lowered count")
	case <-time.After(100 * time.Millisecond):
	}
	letGo(t, last)
	letGo(t, takes(t, waits, "the waiter did not take the one slot left"))
}
