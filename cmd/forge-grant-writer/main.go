// Command forge-grant-writer serves a narrow API that writes OpenBao mounts,
// policies and roles from typed requests, so the programs that need access
// granted never hold the right to write policy (internal/grantwriter).
//
//	forge-grant-writer -config /etc/forge-grant-writer/config.json
//	forge-grant-writer -config … -check   # report env-* grants, change nothing
package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/grantwriter"
)

// Version is stamped at release (-X main.Version=vX.Y.Z); unstamped, the
// module's build info answers.
var Version string

func version() string {
	if Version != "" {
		return Version
	}
	return buildinfo.Version()
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "forge-grant-writer:", err)
		os.Exit(1)
	}
}

func run() error {
	configPath := flag.String("config", "/etc/forge-grant-writer/config.json", "the declaration to serve")
	check := flag.Bool("check", false, "report env-* grants that match no known shape, as JSON, and exit")
	printVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *printVersion {
		fmt.Println(version())
		return nil
	}

	cfg, err := grantwriter.LoadConfig(*configPath)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	server, err := grantwriter.New(cfg, log)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *check {
		report, err := server.Check(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(report)
	}

	// Callers send bearer tokens, so there is no plaintext mode.
	files := cfg.TLS
	load := func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		cert, err := tls.LoadX509KeyPair(files.CertFile, files.KeyFile)
		return &cert, err
	}
	if _, err := load(nil); err != nil {
		return fmt.Errorf("tls.cert_file and tls.key_file: %w", err)
	}
	srv := &http.Server{
		Addr:              server.Listen(),
		Handler:           server.Handler(),
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: load},
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	go server.RunChecks(ctx)
	shutdown := make(chan error, 1)
	go func() {
		<-ctx.Done()
		grace, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		shutdown <- srv.Shutdown(grace)
	}()
	log.Info("serving", "version", version(), "address", server.Listen())
	if err := srv.ListenAndServeTLS("", ""); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return <-shutdown
}
