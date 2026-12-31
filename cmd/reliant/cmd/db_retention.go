// Copyright (c) 2026 Reliant Labs
package cmd

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/pkg/observe/dbtrace"
	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/app"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/store"
)

// newDBRetentionCmd is `reliant db retention`: the switch that stops ledger
// retention without a deploy. Run it where the servers run (`kubectl exec`
// into an api-server pod), so it reads the DATABASE_URL they serve with.
func newDBRetentionCmd() *cobra.Command {
	retentionCmd := &cobra.Command{
		Use:   "retention",
		Short: "Stop, start or show the clean-up of old chat updates and run steps",
		Long: `Ledger retention is the worker's clean-up of old chat updates, run steps and
node observations. The worker's settings turn it on; these commands stop it
without a deploy and let it go on.`,
	}

	var reason string
	stopCmd := &cobra.Command{
		Use:   "stop",
		Short: "Stop the clean-up on every worker before its next batch",
		Long: `Stop ledger retention on every worker. A batch already running finishes (at
most 1000 rows); no other starts until ` + "`reliant db retention start`" + `, also after a
restart or a deploy. What is deleted stays deleted.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return withRetentionDB(cmd, func(ctx context.Context, db orm.Context) error {
				return store.StopLedgerRetention(ctx, db, reason)
			})
		},
	}
	stopCmd.Flags().StringVar(&reason, "reason", "", "Why, for whoever finds it stopped")
	_ = stopCmd.MarkFlagRequired("reason")
	retentionCmd.AddCommand(stopCmd)

	retentionCmd.AddCommand(&cobra.Command{
		Use:   "start",
		Short: "Let a stopped clean-up go on",
		Long: `Undo ` + "`reliant db retention stop`" + `. The clean-up goes on where it left off:
within five minutes if a worker was refused meanwhile, else at the next hourly
pass. It turns nothing on: with every retention period at 0 the clean-up stays
off.`,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return withRetentionDB(cmd, store.StartLedgerRetention)
		},
	})

	retentionCmd.AddCommand(&cobra.Command{
		Use:          "status",
		Short:        "Show whether the clean-up is stopped and which worker has the turn",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return withRetentionDB(cmd, func(context.Context, orm.Context) error { return nil })
		},
	})

	config.RegisterDatabaseConfigFlags(retentionCmd)
	return retentionCmd
}

// withRetentionDB runs f on the servers' database, then prints the state it
// left.
func withRetentionDB(cmd *cobra.Command, f func(ctx context.Context, db orm.Context) error) error {
	cfg, err := config.LoadDatabaseConfig(cmd)
	if err != nil {
		return err
	}
	_, url, _ := app.DatabaseURLs(cfg)
	sqlDB, err := dbtrace.Open("pgx", url)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() { _ = sqlDB.Close() }()
	client, err := orm.NewClientWithDB(sqlDB, "postgres")
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	if err := f(cmd.Context(), client); err != nil {
		return err
	}
	turn, err := store.ReadLedgerRetentionTurn(cmd.Context(), client)
	if err != nil {
		return err
	}
	printRetentionTurn(cmd.OutOrStdout(), turn, time.Now())
	return nil
}

// printRetentionTurn writes the switch and the turn, as of now.
func printRetentionTurn(out io.Writer, turn *store.LedgerRetentionTurn, now time.Time) {
	if turn.StoppedAt != nil {
		fmt.Fprintf(out, "stopped since %s: %s\n", turn.StoppedAt.UTC().Format(time.RFC3339), turn.StoppedReason)
	} else {
		fmt.Fprintln(out, "not stopped (the worker's retention settings decide whether it is on)")
	}
	if turn.Holder != "" && turn.HeldUntil.After(now) {
		fmt.Fprintf(out, "turn: %s, until %s\n", turn.Holder, turn.HeldUntil.UTC().Format(time.RFC3339))
	} else {
		fmt.Fprintln(out, "turn: no worker has it")
	}
}
