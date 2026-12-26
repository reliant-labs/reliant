package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/pkg/hostslot"
)

// newSlotCmd builds `forge slot`: the host-wide heavy-job semaphore
// (pkg/hostslot) as a command, so a Taskfile line or a shell queues its heavy
// work behind the same slots `forge generate`, `forge lint` and `forge ci
// gate` take.
func newSlotCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "slot",
		Short: "Queue heavy work behind host-wide slots: at most N heavy jobs at once on this machine",
		Long: "A host-wide counting semaphore for heavy work (builds, test lanes, codegen, full lints).\n\n" +
			"On a shared machine, past a handful of concurrent heavy jobs every job slows down — measured,\n" +
			"`go build ./...` went from ~45s to ~130s beside 8 others — so queueing them finishes sooner\n" +
			"than running them all at once. A slot is an OS file lock: a crashed holder releases it.\n\n" +
			"Slots per class default to min(CPUs / 2, memory GiB / 8), read from the cgroup limit when\n" +
			"there is one, at least 1. FORGE_HEAVY_SLOTS=<n> overrides it; FORGE_HEAVY_SLOTS=off turns\n" +
			"the limit off. FORGE_SLOTS_DIR relocates the slot files (default: the user cache dir).\n\n" +
			"Two lanes share the slots. bulk, the default, is for anything heavy however long it runs.\n" +
			"express is for commands bounded to minutes — the tests or lint of named packages: express\n" +
			"waiters go before bulk ones, and the top R slots are reserved for them (bulk holders never\n" +
			"lock those), so a one-minute command never waits behind hour-long jobs. R defaults to\n" +
			"max(1, N/4) (none when N is 1); FORGE_HEAVY_EXPRESS_SLOTS=<r> overrides it, at most N-1.\n" +
			"FORGE_SLOT_LANE=express (or `forge slot run --lane express`) picks the express lane.\n\n" +
			"A holder's commands run on a CPU share, not the whole machine: GOMAXPROCS (which also sets\n" +
			"`go build`/`go test`'s -p) of min(CPUs, max(2, min(3·CPUs/(2·busy), memory GiB/(2.5·busy))))\n" +
			"for the busy holders when the slot is taken, so one alone keeps the machine. A command that sets\n" +
			"its own GOMAXPROCS keeps it. FORGE_HEAVY_SHARE=<n> fixes the share; =off exports none.\n\n" +
			"`forge generate`, `forge lint` and the heavy checks of `forge ci gate` take a slot on\n" +
			"their own. Anything running inside a slot passes it to its children (FORGE_SLOT_HELD),\n" +
			"so a nested heavy command never waits on its own parent.\n\n" +
			"CPU pressure (Linux PSI) can also hold bulk waiters back while the machine's CPUs are\n" +
			"saturated: `forge machine slot pressure 40` makes every bulk waiter on this machine wait (5 minutes at\n" +
			"most) while /proc/pressure/cpu's some avg10 is above 40%, releasing them one at a time.\n" +
			"FORGE_HEAVY_CPU_PRESSURE=<percent>[,<max wait>] or =off overrides it per process. Express\n" +
			"waiters never wait on it, nor does a waiter whose cgroup or an ancestor has a cpu.weight above 100 (work its\n" +
			"machine's daemon declared priority, such as a CI pipeline's). `forge machine slot pressure --load 1.5`\n" +
			"also holds them while the 1-minute load average is above 1.5 × the online CPUs (it counts IO and memory\n" +
			"stalls, which CPU pressure does not); FORGE_HEAVY_LOAD_CEILING=<factor> or =off overrides it per process.",
	}
	cmd.AddCommand(newSlotRunCmd(), newSlotStatusCmd(), newSlotPressureCmd(), newSlotCountCmd())
	return cmdutil.StrictGroup(cmd)
}

func newSlotRunCmd() *cobra.Command {
	var (
		class string
		slots int
		lane  string
	)
	cmd := &cobra.Command{
		Use:   "run [--class heavy] [--lane express|bulk] -- <command> [args...]",
		Short: "Run a command holding a host slot, waiting while every slot is held",
		Long: "Runs <command> once a slot of --class is free, holding the slot until the command\n" +
			"exits, and exits with the command's status. While it waits it prints who holds the\n" +
			"slots, and repeats that every 30s. Ctrl-C while waiting gives up (exit 130).\n\n" +
			"Already inside a slot of the class — a parent ran under `forge slot run`, or a gate\n" +
			"check — it runs the command at once: a child never queues behind its own parent.\n\n" +
			"--lane express is for a command bounded to minutes (the tests or lint of named\n" +
			"packages): it waits apart from bulk work, ahead of it, and may use the slots reserved\n" +
			"for express. Nothing enforces the bound; long work in the express lane takes slots\n" +
			"from bulk jobs that queued first. The default lane is FORGE_SLOT_LANE, else bulk.\n\n" +
			"FORGE_SLOT_ORDER=first or early puts an express waiter ahead of the other express\n" +
			"waiters: first, then early, then those that set none.",
		Example: "  forge slot run -- go test -race ./...\n" +
			"  forge slot run --class heavy -- npm run build\n" +
			"  forge slot run --class heavy --lane express -- go test -short ./internal/billing/\n" +
			"  FORGE_HEAVY_SLOTS=2 forge slot run -- task test",
		Args:         cobra.MinimumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runInSlotLane(cmd.Context(), class, slots, lane, args, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	// Everything after the command name belongs to the command.
	cmd.Flags().SetInterspersed(false)
	cmd.Flags().StringVar(&class, "class", hostslot.Heavy, "Slot class")
	cmd.Flags().IntVar(&slots, "slots", 0, "Slots in the class (default: FORGE_<CLASS>_SLOTS, else derived from the machine)")
	cmd.Flags().StringVar(&lane, "lane", "", "Lane to wait in: express (a command bounded to minutes) or bulk (default: FORGE_SLOT_LANE, else bulk)")
	return cmd
}

// runInSlot is `forge slot run`. The command runs as a child, not via exec
// into it: the slot's lock is close-on-exec, so it is held by THIS process,
// and a background process the command leaves behind cannot keep the slot
// after the command itself has finished.
func runInSlot(ctx context.Context, class string, slots int, argv []string, stdin io.Reader, stdout, stderr io.Writer) error {
	return runInSlotLane(ctx, class, slots, "", argv, stdin, stdout, stderr)
}

// runInSlotLane is runInSlot in a named lane; "" is FORGE_SLOT_LANE, else bulk.
func runInSlotLane(ctx context.Context, class string, slots int, lane string, argv []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	waitCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	slot, err := hostslot.Acquire(waitCtx, class, hostslot.Options{
		Slots:   slots,
		Lane:    lane,
		Out:     stderr,
		Label:   strings.Join(argv, " "),
		Subtree: true,
		Env:     os.Environ(),
	})
	interrupted := waitCtx.Err() != nil && ctx.Err() == nil
	stop()
	if err != nil {
		if interrupted {
			return exitCodeError{code: 130, msg: "interrupted while waiting for a " + class + " slot"}
		}
		return err
	}
	defer func() { _ = slot.Release() }()
	if slot.Waited() >= time.Second {
		fmt.Fprintf(stderr, "▶ forge: %s after %s\n", slot, slot.Waited().Round(time.Second))
	}

	c := exec.Command(argv[0], argv[1:]...)
	c.Env = append(os.Environ(), slot.Env()...)
	// The command runs on the slot's CPU share (GOMAXPROCS), unless its
	// environment chose its own.
	c.Env = append(c.Env, slot.CPUEnv(c.Env)...)
	c.Stdin, c.Stdout, c.Stderr = stdin, stdout, stderr
	if err := c.Start(); err != nil {
		code := 126
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			code = 127
		}
		return exitCodeError{code: code, msg: err.Error()}
	}
	// The child shares this process group, so a terminal's Ctrl-C reaches it
	// directly; forwarding covers a signal sent to this pid alone (a task
	// runner stopping its command).
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case s := <-sigs:
				_ = c.Process.Signal(s)
			case <-done:
				return
			}
		}
	}()
	err = c.Wait()
	signal.Stop(sigs)
	close(done)
	if err == nil {
		return nil
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return err
	}
	code := ee.ExitCode()
	if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		code = 128 + int(ws.Signal())
	}
	if code <= 0 {
		code = 1
	}
	return exitCodeError{code: code, msg: fmt.Sprintf("%s exited with status %d", argv[0], code)}
}

func newSlotStatusCmd() *cobra.Command {
	var (
		class   string
		jsonOut bool
	)
	cmd := &cobra.Command{
		Use:          "status",
		Short:        "Show a slot class's capacity, why, who holds its slots and who waits",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			rep, err := hostslot.Status(class, hostslot.Options{Env: os.Environ()})
			if err != nil {
				return err
			}
			if jsonOut {
				return writeSlotStatusJSON(cmd.OutOrStdout(), rep)
			}
			writeSlotStatus(cmd.OutOrStdout(), rep)
			return nil
		},
	}
	cmd.Flags().StringVar(&class, "class", hostslot.Heavy, "Slot class")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Print the status as JSON")
	return cmd
}

func writeSlotStatus(w io.Writer, rep hostslot.Report) {
	c := rep.Capacity
	if c.Unlimited {
		fmt.Fprintf(w, "%s slots: %s — %s overrides\n", c.Class, c, hostslot.SlotsEnv(c.Class))
	} else {
		fmt.Fprintf(w, "%s slots: %s, %d reserved for express (%s) — `forge machine slot count` sets it, %s and %s override\n",
			c.Class, c, c.Express, c.ExpressSource, hostslot.SlotsEnv(c.Class), hostslot.ExpressSlotsEnv(c.Class))
		writeSlotShare(w, rep)
	}
	fmt.Fprintf(w, "machine:  %s\n", c.Machine)
	fmt.Fprintf(w, "pressure: %s — `forge machine slot pressure` sets it, %s overrides\n", rep.Pressure, hostslot.CPUPressureEnv(c.Class))
	fmt.Fprintf(w, "load:     %s — `forge machine slot pressure --load` sets it, %s overrides\n", rep.Load, hostslot.LoadCeilingEnv(c.Class))
	if rep.CPUKnown {
		fmt.Fprintf(w, "cpu now:  some avg10 %.1f%% (/proc/pressure/cpu)\n", rep.CPU)
	}
	if rep.LoadKnown {
		fmt.Fprintf(w, "load now: %.1f over %d online CPUs (/proc/loadavg, 1 minute)\n", rep.LoadAvg, rep.OnlineCPUs)
	}
	fmt.Fprintf(w, "dir:      %s\n", rep.Dir)
	if c.Unlimited {
		fmt.Fprintln(w, "the limit is off: nothing waits")
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "\nheld (%d", len(rep.Holders))
	if !c.Unlimited {
		fmt.Fprintf(tw, " of %d", c.Slots)
	}
	fmt.Fprintln(tw, "):")
	for _, h := range rep.Holders {
		fmt.Fprintf(tw, "  slot %d\t%s\tpid %d\t%s\t%s\n", h.Slot+1, h.Lane, h.PID, age(h.Since), h.Command)
	}
	fmt.Fprintf(tw, "waiting (%d):\n", len(rep.Waiting)) // in the order they are served: express first
	for _, h := range rep.Waiting {
		fmt.Fprintf(tw, "  \t%s\tpid %d\t%s\t%s\n", strings.TrimSpace(h.Lane+" "+h.Order), h.PID, age(h.Since), h.Command)
	}
	if len(rep.Held) > 0 {
		fmt.Fprintf(tw, "held for CPU pressure or load (%d):\n", len(rep.Held))
		for _, h := range rep.Held {
			fmt.Fprintf(tw, "  \t%s\tpid %d\t%s\t%s\n", h.Lane, h.PID, age(h.Since), h.Command)
		}
	}
	_ = tw.Flush()
	for _, h := range rep.Holders {
		if h.Overdue() {
			fmt.Fprintf(w, "⚠ slot %d (pid %d) has held an express slot for %s: the express lane is for commands bounded to minutes; run long work in the bulk lane\n",
				h.Slot+1, h.PID, age(h.Since))
		}
	}
}

// writeSlotShare prints the CPU share a holder's commands run on: the one a
// holder taking a slot now would get, and the least one gets, with every
// slot held.
func writeSlotShare(w io.Writer, rep hostslot.Report) {
	c := rep.Capacity
	name := hostslot.ShareEnv(c.Class)
	switch {
	case c.Share == 0:
		fmt.Fprintf(w, "cpu share: none (%s) — holders' commands run as wide as the machine; %s overrides\n", c.ShareSource, name)
	case rep.Share == c.Share:
		fmt.Fprintf(w, "cpu share: %d CPUs per holder (%s) — GOMAXPROCS for each holder's commands that set none; %s overrides\n",
			c.Share, c.ShareSource, name)
	default:
		fmt.Fprintf(w, "cpu share: %d CPUs for a holder starting now (%s), %d with every slot held — GOMAXPROCS for each holder's commands that set none; %s overrides\n",
			rep.Share, rep.ShareSource, c.Share, name)
	}
}

func age(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return time.Since(t).Round(time.Second).String()
}

func writeSlotStatusJSON(w io.Writer, rep hostslot.Report) error {
	type holder struct {
		Slot    int       `json:"slot,omitempty"`
		Lane    string    `json:"lane"`
		Order   string    `json:"order,omitempty"`
		PID     int       `json:"pid"`
		Command string    `json:"command"`
		Since   time.Time `json:"since"`
		Overdue bool      `json:"overdue,omitempty"`
	}
	out := struct {
		Class     string `json:"class"`
		Slots     int    `json:"slots"`
		Unlimited bool   `json:"unlimited"`
		Source    string `json:"source"`
		Express   int    `json:"express_slots"`
		ExpSource string `json:"express_source,omitempty"`
		// Share is the CPU share a holder taking a slot now would get;
		// ShareFloor the one each gets with every slot held. 0: none.
		Share       int      `json:"share"`
		ShareSource string   `json:"share_source,omitempty"`
		ShareFloor  int      `json:"share_floor"`
		FloorSource string   `json:"share_floor_source,omitempty"`
		Machine     string   `json:"machine"`
		Dir         string   `json:"dir"`
		Holders     []holder `json:"holders"`
		Waiting     []holder `json:"waiting"`
		// Pressure: CPU pressure admission (0 threshold: off), the
		// machine's CPU pressure now (null without PSI), and the bulk
		// waiters it holds back.
		PressureThreshold float64  `json:"cpu_pressure_threshold"`
		PressureMaxWait   string   `json:"cpu_pressure_max_wait,omitempty"`
		PressureSource    string   `json:"cpu_pressure_source"`
		CPUPressure       *float64 `json:"cpu_pressure"`
		Held              []holder `json:"held_for_cpu_pressure"`
		// Load ceiling: its factor of the online CPUs (0: off), the load
		// average it holds above, the machine's 1-minute load average now
		// (null without /proc/loadavg) and its online CPUs. Held lists the
		// waiters it holds back too.
		LoadCeilingFactor float64  `json:"load_ceiling_factor"`
		LoadCeiling       float64  `json:"load_ceiling,omitempty"`
		LoadCeilingSource string   `json:"load_ceiling_source"`
		LoadAverage       *float64 `json:"load_average"`
		OnlineCPUs        int      `json:"online_cpus"`
	}{
		Class: rep.Capacity.Class, Slots: rep.Capacity.Slots, Unlimited: rep.Capacity.Unlimited,
		Source: rep.Capacity.Source, Express: rep.Capacity.Express, ExpSource: rep.Capacity.ExpressSource,
		Share: rep.Share, ShareSource: rep.ShareSource, ShareFloor: rep.Capacity.Share, FloorSource: rep.Capacity.ShareSource,
		Machine: rep.Capacity.Machine.String(), Dir: rep.Dir,
		Holders: []holder{}, Waiting: []holder{},
		PressureThreshold: rep.Pressure.Threshold, PressureSource: rep.Pressure.Source, Held: []holder{},
		LoadCeilingFactor: rep.Load.Factor, LoadCeiling: rep.Load.Limit(), LoadCeilingSource: rep.Load.Source,
		OnlineCPUs: rep.OnlineCPUs,
	}
	if rep.Pressure.On() {
		out.PressureMaxWait = rep.Pressure.MaxWait.String()
	}
	if rep.CPUKnown {
		cpu := rep.CPU
		out.CPUPressure = &cpu
	}
	if rep.LoadKnown {
		load := rep.LoadAvg
		out.LoadAverage = &load
	}
	for _, h := range rep.Held {
		out.Held = append(out.Held, holder{Lane: h.Lane, PID: h.PID, Command: h.Command, Since: h.Since})
	}
	for _, h := range rep.Holders {
		out.Holders = append(out.Holders, holder{Slot: h.Slot + 1, Lane: h.Lane, PID: h.PID, Command: h.Command, Since: h.Since, Overdue: h.Overdue()})
	}
	for _, h := range rep.Waiting {
		out.Waiting = append(out.Waiting, holder{Lane: h.Lane, Order: h.Order, PID: h.PID, Command: h.Command, Since: h.Since})
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// newSlotPressureCmd builds `forge slot pressure`: the machine's CPU pressure
// admission for a class, written once to the class's slot directory and read
// by every waiter on the machine (hostslot.PressureFile), and with --load its
// load ceiling (hostslot.LoadCeilingFile).
func newSlotPressureCmd() *cobra.Command {
	var (
		class   string
		maxWait time.Duration
		load    string
	)
	cmd := &cobra.Command{
		Use:   "pressure [<percent|off>] [--load <factor|off>]",
		Short: "Hold this machine's bulk heavy waiters while its CPU pressure (PSI some avg10) is above a percent",
		Long: "Writes the class's cpu-pressure file in the slot directory, which every waiter on this machine\n" +
			"reads (no restart): while /proc/pressure/cpu's some avg10 is above <percent>, a bulk waiter waits\n" +
			"before queueing for a slot, --max-wait at most, and waiters are released one at a time while\n" +
			"the machine is busy. Express waiters and priority ones (cpu.weight above 100 on their cgroup or an ancestor) never\n" +
			"wait on it. `off` removes the file. FORGE_HEAVY_CPU_PRESSURE overrides it per process.\n\n" +
			"--load <factor> writes the class's load-ceiling file: bulk waiters also wait while the 1-minute\n" +
			"load average (/proc/loadavg) is above factor × the host's online CPUs. The load average counts\n" +
			"tasks stalled on IO and memory, which CPU pressure does not, and tells a saturated many-CPU host\n" +
			"apart where PSI barely moves. The same lanes are exempt and the same bound applies (--max-wait\n" +
			"of the cpu-pressure setting, else 5m). `--load off` removes the file. FORGE_HEAVY_LOAD_CEILING\n" +
			"overrides it per process. Either setting alone turns the admission on.",
		Example: "  forge machine slot pressure 40\n" +
			"  forge machine slot pressure --load 1.5\n" +
			"  forge machine slot pressure 40 --load 1.5 --max-wait 10m\n" +
			"  forge machine slot pressure off --load off",
		Args:         cobra.MaximumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			setLoad := cmd.Flags().Changed("load")
			if len(args) == 0 && !setLoad {
				return errors.New("want a percent or off, and/or --load <factor|off>")
			}
			threshold := 0.0
			if len(args) == 1 {
				if v := strings.TrimSpace(args[0]); !strings.EqualFold(v, "off") {
					p := hostslot.PressureFor(class, hostslot.Options{Env: []string{hostslot.CPUPressureEnv(class) + "=" + v}})
					if !p.On() {
						return fmt.Errorf("pressure %q: want a percent in (0, 100), or off", v)
					}
					threshold = p.Threshold
				}
			}
			factor := 0.0
			if v := strings.TrimSpace(load); setLoad && !strings.EqualFold(v, "off") {
				l := hostslot.LoadCeilingFor(class, hostslot.Options{Env: []string{hostslot.LoadCeilingEnv(class) + "=" + v}})
				if !l.On() {
					return fmt.Errorf("--load %q: want a positive factor of the CPU count (1.5), or off", v)
				}
				factor = l.Factor
			}
			opt := hostslot.Options{Env: os.Environ()}
			if len(args) == 1 {
				if err := hostslot.SetPressure(class, opt, threshold, maxWait); err != nil {
					return err
				}
			}
			if setLoad {
				if err := hostslot.SetLoadCeiling(class, opt, factor); err != nil {
					return err
				}
			}
			env := withoutEnv(withoutEnv(os.Environ(), hostslot.CPUPressureEnv(class)), hostslot.LoadCeilingEnv(class))
			fmt.Fprintf(cmd.OutOrStdout(), "%s cpu pressure: %s\n", class, hostslot.PressureFor(class, hostslot.Options{Env: env}))
			fmt.Fprintf(cmd.OutOrStdout(), "%s load ceiling: %s\n", class, hostslot.LoadCeilingFor(class, hostslot.Options{Env: env}))
			return nil
		},
	}
	cmd.Flags().StringVar(&class, "class", hostslot.Heavy, "Slot class")
	cmd.Flags().DurationVar(&maxWait, "max-wait", hostslot.DefaultPressureMaxWait, "The longest one waiter waits on pressure")
	cmd.Flags().StringVar(&load, "load", "", "Also hold bulk waiters while the 1-minute load average is above <factor> × online CPUs (1.5), or off")
	return cmd
}

// newSlotCountCmd builds `forge machine slot count`: the machine's slot count
// for a class, written once to the class's slot directory and read by every
// waiter on the machine (hostslot.SlotCountFile).
func newSlotCountCmd() *cobra.Command {
	var (
		class string
		bulk  int
	)
	cmd := &cobra.Command{
		Use:   "count <slots|off> [--bulk <slots>]",
		Short: "Set how many heavy slots this machine has, for every waiter, with no restart",
		Long: "Writes the class's slot-count file in the slot directory. Every waiter on this machine reads it on\n" +
			"each attempt, so commands that already wait take up a new count too. --bulk is the most slots\n" +
			"bulk holders may use; the rest are for the express lane. `off` removes the file: the machine's\n" +
			"default. A lower count never stops a running holder: it finishes, and no one takes its slot after it.\n\n" +
			"FORGE_HEAVY_SLOTS overrides the file per process. A process whose forge predates the file keeps the\n" +
			"machine's default.",
		Example: "  forge machine slot count 20 --bulk 8\n" +
			"  forge machine slot count off",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			slots, setBulk := 0, cmd.Flags().Changed("bulk")
			if v := strings.TrimSpace(args[0]); !strings.EqualFold(v, "off") {
				n, err := strconv.Atoi(v)
				if err != nil || n < 1 {
					return fmt.Errorf("slot count %q: want a positive number of slots, or off", v)
				}
				slots = n
			}
			if setBulk && (bulk < 1 || bulk > slots) {
				return fmt.Errorf("--bulk %d: want 1 to %d, the slots bulk holders may use", bulk, slots)
			}
			if err := hostslot.SetSlotCount(class, hostslot.Options{Env: os.Environ()}, slots, bulk); err != nil {
				return err
			}
			c, err := hostslot.CapacityFor(class, withoutEnv(os.Environ(), hostslot.SlotsEnv(class)))
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s slots: %s, %d reserved for express (%s)\n", class, c, c.Express, c.ExpressSource)
			return nil
		},
	}
	cmd.Flags().StringVar(&class, "class", hostslot.Heavy, "Slot class")
	cmd.Flags().IntVar(&bulk, "bulk", 0, "The most slots bulk holders may use (default: all but the express reservation)")
	return cmd
}

// withoutEnv is env with every assignment of key removed.
func withoutEnv(env []string, key string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); k != key {
			out = append(out, kv)
		}
	}
	return out
}
