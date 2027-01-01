// Command forge-dbdrill restores a CloudNativePG database's newest backup into
// a throwaway cluster, checks it, reports, and deletes the cluster and its
// volumes (internal/dbdrill). It runs in the cluster, once per invocation, and
// is published as ghcr.io/reliant-labs/forge-dbdrill by forge's release.
//
//	forge-dbdrill [--config FILE]
//	    one drill, described by a "forge.dbdrill.config/v1" file. The report is
//	    printed as JSON on stdout, and exported as metrics when the standard
//	    OTEL_EXPORTER_OTLP_* variables name a collector.
//	forge-dbdrill --version
//
// Exit 0: the drill passed. 1: the restore, a check or the cleanup failed.
// 2: it could not start.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/dbdrill"
	"github.com/reliant-labs/forge/pkg/observe"
)

const defaultConfigPath = "/etc/forge-dbdrill/config.json"

// Version is stamped by scripts/build-dbdrill-image.sh
// (-X main.Version=vX.Y.Z); unstamped, the module's build info answers.
var Version string

func version() string {
	if Version != "" {
		return Version
	}
	return buildinfo.Version()
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, out, errOut io.Writer) int {
	fs := flag.NewFlagSet("forge-dbdrill", flag.ContinueOnError)
	fs.SetOutput(errOut)
	configPath := fs.String("config", defaultConfigPath, "the configuration file")
	printVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *printVersion {
		fmt.Fprintln(out, version())
		return 0
	}
	fail := func(err error) int {
		fmt.Fprintln(errOut, "forge-dbdrill:", err)
		return 2
	}
	cfg, err := dbdrill.LoadConfig(*configPath)
	if err != nil {
		return fail(err)
	}
	restConfig, err := rest.InClusterConfig()
	if err != nil {
		return fail(err)
	}
	restConfig.UserAgent = "forge-dbdrill/" + version()
	kube, err := kubernetes.NewForConfig(restConfig)
	if err != nil {
		return fail(err)
	}
	dyn, err := dynamic.NewForConfig(restConfig)
	if err != nil {
		return fail(err)
	}
	log := slog.New(slog.NewJSONHandler(errOut, nil))
	// A collector that cannot be set up does not stop the drill: the missing
	// success metric is what alerts.
	shutdown, _, err := observe.Setup(ctx, observe.Config{
		ServiceName: "forge-dbdrill", ServiceVersion: version(),
		ProfilesDisabled: true, ResourceMetrics: observe.ResourceMetricsOff,
	})
	if err != nil {
		log.Warn("telemetry is off", "error", err)
	}

	report := dbdrill.New(dbdrill.Deps{Config: cfg, Dynamic: dyn, Kube: kube, Log: log}).Run(ctx)

	flush, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if err := dbdrill.Record(flush, report); err != nil {
		log.Warn("metrics not recorded", "error", err)
	}
	if shutdown != nil {
		if err := shutdown(flush); err != nil {
			log.Warn("telemetry not flushed", "error", err)
		}
	}
	if err := json.NewEncoder(out).Encode(report); err != nil {
		log.Error("report not written", "error", err)
	}
	if !report.Success {
		return 1
	}
	return 0
}
