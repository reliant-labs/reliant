package cli

// `forge env freeze` — ad-hoc deploy freezes (deploy_controls.go; pkg/release
// deploy_freeze.go), beside the windows an env declares in
// delivery_policy.freeze.
//
// A freeze refuses promotions into one env (deploy_frozen, exit 4) until it
// ends or is lifted, under the env's declared freeze rules: a rollback to a
// release the env ran is admitted while allow_rollback holds, and a person's
// recorded --override-freeze passes. Anyone who may promote may set one —
// freezing is the safe direction; lifting one, like overriding it, is a
// person's act with a reason. For an env forge promotes itself the freezes
// live in this machine's ledger; for an env with a control plane they are the
// control plane's, reached through its freeze rpcs once it advertises
// enforces-deploy-freeze (deploy_controls_hosted.go), and before then these
// verbs say what it must offer first.

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/pkg/release"
)

// freezeShowSchema names the `freeze show --json` document.
const freezeShowSchema = "forge.env.freeze/v1"

// freezeShowDocument is `forge env freeze show --json`.
type freezeShowDocument struct {
	Schema string `json:"schema"`
	Env    string `json:"env"`
	Ledger string `json:"ledger,omitempty"`
	// JudgedBy is who judges the env's freezes: "forge" (this machine,
	// before its write) or "control_plane".
	JudgedBy string `json:"judged_by"`
	// Mode, AllowRollback and Override are the env's declared rules, the
	// defaults when it declares no freeze; they apply to the ad-hoc freezes
	// too.
	Mode          string                      `json:"mode"`
	AllowRollback bool                        `json:"allow_rollback"`
	Override      string                      `json:"override"`
	Windows       []release.ShapeFreezeWindow `json:"windows"`
	// AdHoc are the env's ad-hoc freezes (standing ones; every one with
	// --all). Null when the ledger cannot say (a control plane): unknown,
	// which a reader must not take for none.
	AdHoc []release.DeployFreeze `json:"adhoc"`
	// Frozen is whether a freeze holds now; InForce what holds.
	Frozen  bool                   `json:"frozen"`
	InForce []release.FreezePeriod `json:"in_force"`
	// ClearsAt is when nothing holds any more (frozen only).
	ClearsAt *time.Time `json:"clears_at,omitempty"`
	// Next is the next freeze to start.
	Next *release.FreezePeriod `json:"next,omitempty"`
	Note string                `json:"note,omitempty"`
}

func newEnvFreezeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "freeze",
		Short: "Deploy freezes: refuse promotions into an environment for a while",
		Long: `A deploy freeze refuses every promotion into one environment (deploy_frozen,
exit 4) while it holds. Two kinds, judged together under the env's declared rules:

  declared   delivery_policy.freeze windows in the env's KCL (weekly, or dated)
  ad-hoc     set here: "freeze prod until Monday 09:00", with a reason

  show <env> [--all]                                  what holds now, what is next
  set  <env> (--until <time> | --for <dur>) --reason  freeze now (or --from <time>)
  lift <env> (<freeze-id>... | --all) --reason        end ad-hoc freezes early (a person only)

Inside a freeze a redeploy of what the env runs is a no-op, a rollback to a
release the env ran is admitted while allow_rollback holds, and a person may
promote through it with ` + "`forge env deploy <env> <release> --override-freeze \"<why>\"`" + `
(recorded; never CI, --actor or a machine token).

For an env forge promotes itself (no control plane) forge judges freezes on this
machine's clock before it writes, and keeps ad-hoc ones in this machine's
ledger: a guard rail for the people deploying from it, not a boundary. For an
env with a control plane, the control plane holds the ad-hoc freezes and judges
every freeze on its own clock, in the promotion's transaction, once it
advertises ` + "`" + release.CapabilityEnforcesDeployFreeze + "`" + `; these verbs then set, lift and show
its freezes, and setting or lifting one is a person's act there (a machine
credential is refused, exit 9). A control plane without it holds none.`,
	}
	cmd.AddCommand(newEnvFreezeShowCmd(), newEnvFreezeSetCmd(), newEnvFreezeLiftCmd())
	return cmdutil.StrictGroup(cmd)
}

func newEnvFreezeShowCmd() *cobra.Command {
	var all, jsonOut bool
	cmd := &cobra.Command{
		Use:          "show <env>",
		Short:        "Show an environment's deploy freezes: what holds now, and what is next",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			doc, err := freezeShow(cmd.Context(), args[0], all, time.Now())
			if err != nil {
				return err
			}
			if jsonOut {
				return emitJSONDocument(doc)
			}
			renderFreezeShow(cmd.OutOrStdout(), doc)
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "Include ad-hoc freezes that ended or were lifted")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Print one machine-readable document ("+freezeShowSchema+")")
	return cmd
}

// freezeShow assembles the show document: the declared rules and windows from
// the env's render, the ad-hoc freezes from its ledger.
func freezeShow(ctx context.Context, env string, all bool, now time.Time) (freezeShowDocument, error) {
	projectDir := projectDirForKCL()
	doc := freezeShowDocument{Schema: freezeShowSchema, Env: env, JudgedBy: "forge", Windows: []release.ShapeFreezeWindow{}}
	entities, err := RenderKCL(ctx, projectDir, env)
	if err != nil {
		return doc, undeterminedf("render %s's declaration: %v", env, err)
	}
	rules := release.ShapeFreeze{Mode: release.DeliveryEnforce, AllowRollback: true, Override: release.FreezeOverrideReason}
	var declared *release.ShapeFreeze
	if entities != nil && entities.DeliveryPolicy != nil && entities.DeliveryPolicy.Freeze != nil {
		declared = entities.DeliveryPolicy.Freeze
		rules = *declared
		doc.Windows = append(doc.Windows, declared.Windows...)
	}
	doc.Mode, doc.AllowRollback, doc.Override = string(rules.Mode), rules.AllowRollback, rules.Override
	ledger, err := ledgerForRendered(ctx, projectDir, env, entities)
	if err != nil {
		return doc, undeterminedf("choose the ledger of %s: %v", env, err)
	}
	doc.Ledger = ledger.Bindings.Location()
	if ledger.Hosted {
		return hostedFreezeShow(ctx, doc, ledger, declared, all, now)
	}
	var standing []release.DeployFreeze
	if store, ok := ledger.Bindings.(freezeStore); ok {
		if doc.AdHoc, err = store.DeployFreezes(ctx, env, all); err != nil {
			return doc, undeterminedf("read %s's deploy freezes: %v", env, err)
		}
		if doc.AdHoc == nil {
			doc.AdHoc = []release.DeployFreeze{}
		}
		standing = release.StandingDeployFreezes(doc.AdHoc, now)
	} else {
		doc.Note = fmt.Sprintf("the ledger at %s holds no ad-hoc deploy freezes", doc.Ledger)
	}
	doc.InForce = release.FreezesInForce(declared, standing, now)
	if doc.InForce == nil {
		doc.InForce = []release.FreezePeriod{}
	}
	if doc.Frozen = len(doc.InForce) > 0; doc.Frozen {
		at := release.FreezeClearsAt(declared, standing, now).UTC()
		doc.ClearsAt = &at
	}
	doc.Next = nextFreeze(declared, standing, now)
	if rules.Mode != release.DeliveryEnforce && doc.Note == "" {
		doc.Note = fmt.Sprintf("%s's delivery_policy.freeze is %s: its freezes refuse nothing (audit records what enforce would refuse)", env, rules.Mode)
	}
	return doc, nil
}

// hostedFreezeShow fills the show document for an env whose ledger is a
// control plane. One that holds freezes answers it whole, from its own clock
// and the declaration it recorded — what it enforces, which this checkout's
// KCL may not match yet. One that does not leaves the ad-hoc freezes unknown
// (null) and the windows as this checkout declares them, and says so.
func hostedFreezeShow(ctx context.Context, doc freezeShowDocument, ledger envLedger, declared *release.ShapeFreeze, all bool, now time.Time) (freezeShowDocument, error) {
	doc.JudgedBy = "control_plane"
	judges, err := controlPlaneJudgesFreezes(ctx, doc.Env, ledger)
	if err != nil {
		return doc, err
	}
	reader, ok := ledger.Bindings.(interface {
		deployFreezeState(ctx context.Context, env string, all bool) (hostedFreezeState, error)
	})
	if !judges || !ok {
		doc.Note = fmt.Sprintf("%s's control plane does not advertise %q, so it neither holds ad-hoc freezes nor enforces the declared windows below",
			doc.Env, release.CapabilityEnforcesDeployFreeze)
		if doc.InForce = release.FreezesInForce(declared, nil, now); doc.InForce == nil {
			doc.InForce = []release.FreezePeriod{}
		}
		if doc.Frozen = len(doc.InForce) > 0; doc.Frozen {
			at := release.FreezeClearsAt(declared, nil, now).UTC()
			doc.ClearsAt = &at
		}
		doc.Next = nextFreeze(declared, nil, now)
		return doc, nil
	}
	state, err := reader.deployFreezeState(ctx, doc.Env, all)
	if err != nil {
		return doc, err
	}
	rules := release.ShapeFreeze{Mode: release.DeliveryEnforce, AllowRollback: true, Override: release.FreezeOverrideReason}
	doc.Windows = []release.ShapeFreezeWindow{}
	if state.Declared != nil {
		rules = *state.Declared
		doc.Windows = append(doc.Windows, state.Declared.Windows...)
	}
	doc.Mode, doc.AllowRollback, doc.Override = string(rules.Mode), rules.AllowRollback, rules.Override
	doc.AdHoc = state.Freezes
	if doc.AdHoc == nil {
		doc.AdHoc = []release.DeployFreeze{}
	}
	doc.InForce = state.Active
	if doc.Frozen = len(doc.InForce) > 0; doc.Frozen && !state.ClearsAt.IsZero() {
		at := state.ClearsAt
		doc.ClearsAt = &at
	}
	doc.Next = state.Next
	if rules.Mode != release.DeliveryEnforce {
		doc.Note = fmt.Sprintf("%s's delivery_policy.freeze is %s: its freezes refuse nothing (audit records what enforce would refuse)", doc.Env, rules.Mode)
	}
	return doc, nil
}

// nextFreeze is the earliest freeze to start after now: a declared window's
// next occurrence or a standing ad-hoc freeze yet to start.
func nextFreeze(declared *release.ShapeFreeze, standing []release.DeployFreeze, now time.Time) *release.FreezePeriod {
	var next *release.FreezePeriod
	if declared != nil {
		if p, ok := declared.NextPeriod(now); ok {
			next = &p
		}
	}
	for _, f := range standing {
		if p := f.Period(); p.Start.After(now) && (next == nil || p.Start.Before(next.Start)) {
			next = &p
		}
	}
	return next
}

func renderFreezeShow(out io.Writer, doc freezeShowDocument) {
	if doc.Frozen {
		fmt.Fprintf(out, "%s is FROZEN until %s by %s\n", doc.Env, formatFreezeTime(*doc.ClearsAt), describeFreezes(doc.InForce))
	} else {
		fmt.Fprintf(out, "%s is not frozen.\n", doc.Env)
	}
	fmt.Fprintf(out, "  rules     mode %s, allow_rollback %t, override %s (judged by %s)\n", doc.Mode, doc.AllowRollback, doc.Override, strings.ReplaceAll(doc.JudgedBy, "_", " "))
	for _, w := range doc.Windows {
		when := w.WeeklyStart + " – " + w.WeeklyEnd + " weekly"
		if w.Start != "" {
			when = w.Start + " – " + w.End
		}
		fmt.Fprintf(out, "  window    %s: %s %s — %q\n", w.Name, when, w.Timezone, w.Reason)
	}
	for _, f := range doc.AdHoc {
		state := ""
		switch {
		case f.Lifted():
			state = " [LIFTED " + formatFloorTime(f.Lift.At) + floorActor(f.Lift.By) + ": " + fmt.Sprintf("%q", f.Lift.Reason) + "]"
		case !f.Standing(time.Now()):
			state = " [ENDED]"
		}
		fmt.Fprintf(out, "  ad-hoc    %s: %s – %s — %q (set %s%s)%s\n", f.ID, formatFreezeTime(f.StartsAt.UTC()), formatFreezeTime(f.EndsAt.UTC()), f.Reason, formatFloorTime(f.SetAt), floorActor(f.SetBy), state)
	}
	if doc.Next != nil {
		fmt.Fprintf(out, "  next      %s, %s – %s\n", describeFreezes([]release.FreezePeriod{*doc.Next}), formatFreezeTime(doc.Next.Start), formatFreezeTime(doc.Next.End))
	}
	if doc.Note != "" {
		fmt.Fprintf(out, "  note      %s\n", doc.Note)
	}
}

func newEnvFreezeSetCmd() *cobra.Command {
	var (
		until, from, tz, reason, actor string
		forDur                         time.Duration
		jsonOut                        bool
	)
	cmd := &cobra.Command{
		Use:   "set <env> (--until <time> | --for <duration>) --reason \"<why>\"",
		Short: "Freeze an environment: refuse promotions into it until a time",
		Long: `Record an ad-hoc deploy freeze: promotions into <env> are refused from now (or
--from) until --until (or for --for), at most 31 days — a freeze with no end in
sight is the PINNED reconcile policy. Times are RFC 3339 (2026-12-21T09:00:00-05:00)
or YYYY-MM-DD[THH:MM] in --timezone (default this machine's zone).

The env's declared delivery_policy.freeze rules apply to it (mode,
allow_rollback, override). End it early with ` + "`forge env freeze lift`" + `.`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			env := args[0]
			if strings.TrimSpace(reason) == "" {
				return exitCodeError{code: exitWrong, msg: "forge env freeze set needs --reason \"<why>\": it is shown to everyone the freeze refuses"}
			}
			if err := freezeReasonRefusal("forge env freeze set", "--reason", reason, true); err != nil {
				return err
			}
			now := time.Now()
			start, end, err := freezeSpan(now, from, until, forDur, tz)
			if err != nil {
				return err
			}
			f := release.DeployFreeze{Env: env, StartsAt: start.UTC(), EndsAt: end.UTC(), Reason: strings.TrimSpace(reason), SetBy: promoteActor(actor)}
			if err := f.Validate(); err != nil {
				return exitCodeError{code: exitWrong, msg: "forge env freeze set: " + strings.TrimPrefix(err.Error(), release.ErrInvalid.Error()+": ")}
			}
			store, _, err := freezeStoreFor(cmd.Context(), env, "forge env freeze set")
			if err != nil {
				return err
			}
			recorded, err := store.SetDeployFreeze(cmd.Context(), f)
			if err != nil {
				return err
			}
			if jsonOut {
				return emitJSONDocument(recorded)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Froze %s from %s until %s (%s): %q\n", env, formatFreezeTime(recorded.StartsAt), formatFreezeTime(recorded.EndsAt), recorded.ID, recorded.Reason)
			fmt.Fprintf(cmd.OutOrStdout(), "  under %s's delivery_policy.freeze rules; %s env freeze show %s\n", env, Name(), env)
			return nil
		},
	}
	cmd.Flags().StringVar(&until, "until", "", "When the freeze ends: RFC 3339, or YYYY-MM-DD[THH:MM] in --timezone")
	cmd.Flags().DurationVar(&forDur, "for", 0, "How long the freeze lasts from its start (2h, 72h)")
	cmd.MarkFlagsMutuallyExclusive("until", "for")
	cmd.Flags().StringVar(&from, "from", "", "When the freeze starts (default now): RFC 3339, or YYYY-MM-DD[THH:MM] in --timezone")
	cmd.Flags().StringVar(&tz, "timezone", "", "IANA zone --until and --from are read in when they carry no offset (default this machine's zone)")
	cmd.Flags().StringVar(&reason, "reason", "", "Why (required): shown to everyone the freeze refuses, and recorded")
	cmd.Flags().StringVar(&actor, "actor", "", "Automation identity to record (e.g. ci); default the current user")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Print the recorded freeze as JSON")
	return cmd
}

// freezeSpan resolves set's start and end.
func freezeSpan(now time.Time, from, until string, forDur time.Duration, tz string) (time.Time, time.Time, error) {
	loc := time.Local
	if tz != "" {
		l, err := time.LoadLocation(tz)
		if err != nil || tz == "Local" {
			return time.Time{}, time.Time{}, exitCodeError{code: exitWrong, msg: fmt.Sprintf("--timezone %q is not an IANA time zone, like America/New_York or UTC", tz)}
		}
		loc = l
	}
	start := now
	if from != "" {
		t, err := parseFreezeFlagTime(from, loc)
		if err != nil {
			return time.Time{}, time.Time{}, exitCodeError{code: exitWrong, msg: "--from " + err.Error()}
		}
		start = t
	}
	switch {
	case until == "" && forDur == 0:
		return time.Time{}, time.Time{}, exitCodeError{code: exitWrong, msg: "forge env freeze set needs --until <time> or --for <duration>: a freeze has an end (one with none in sight is the PINNED reconcile policy)"}
	case forDur < 0:
		return time.Time{}, time.Time{}, exitCodeError{code: exitWrong, msg: "--for must be positive"}
	case forDur > 0:
		return start, start.Add(forDur), nil
	}
	end, err := parseFreezeFlagTime(until, loc)
	if err != nil {
		return time.Time{}, time.Time{}, exitCodeError{code: exitWrong, msg: "--until " + err.Error()}
	}
	if !end.After(now) {
		return time.Time{}, time.Time{}, exitCodeError{code: exitWrong, msg: fmt.Sprintf("--until %s is in the past", until)}
	}
	return start, end, nil
}

// parseFreezeFlagTime reads RFC 3339, or YYYY-MM-DD[THH:MM] in loc.
func parseFreezeFlagTime(v string, loc *time.Location) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, v, loc); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not RFC 3339 or YYYY-MM-DD[THH:MM]", v)
}

func newEnvFreezeLiftCmd() *cobra.Command {
	var (
		all     bool
		reason  string
		jsonOut bool
	)
	cmd := &cobra.Command{
		Use:   "lift <env> (<freeze-id>... | --all) --reason \"<why>\"",
		Short: "End ad-hoc freezes early (a person only)",
		Long: `Lift ad-hoc deploy freezes by id (` + "`forge env freeze show <env>`" + ` lists them), or every
standing one with --all. Lifting a freeze lets every promotion through, so it is
a person's act with a reason, refused under CI, --actor or a machine token, like
--override-freeze. A declared window is lifted by changing the env's KCL.`,
		Args:         cobra.MinimumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			env, ids := args[0], args[1:]
			if (len(ids) > 0) == all {
				return exitCodeError{code: exitWrong, msg: "name the freezes to lift, or --all (not both)"}
			}
			if strings.TrimSpace(reason) == "" {
				return exitCodeError{code: exitWrong, msg: "forge env freeze lift needs --reason \"<why>\": it is recorded with the lift"}
			}
			if err := freezeReasonRefusal("forge env freeze lift", "--reason", reason, true); err != nil {
				return err
			}
			if err := personOnlyRefusal("forge env freeze lift", "", nil); err != nil {
				return err
			}
			store, _, err := freezeStoreFor(cmd.Context(), env, "forge env freeze lift")
			if err != nil {
				return err
			}
			lifted, err := store.LiftDeployFreezes(cmd.Context(), env, freezeLiftRequest{IDs: ids, All: all, Reason: reason, By: promoteActor("")})
			if err != nil {
				return err
			}
			if jsonOut {
				return emitJSONDocument(struct {
					Lifted []release.DeployFreeze `json:"lifted"`
				}{lifted})
			}
			for _, f := range lifted {
				fmt.Fprintf(cmd.OutOrStdout(), "Lifted %s's freeze %s (%q, was until %s)\n", env, f.ID, f.Reason, formatFreezeTime(f.EndsAt))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "Lift every standing ad-hoc freeze of the env")
	cmd.Flags().StringVar(&reason, "reason", "", "Why (required): recorded with the lift")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Print the lifted freezes as JSON")
	return cmd
}
