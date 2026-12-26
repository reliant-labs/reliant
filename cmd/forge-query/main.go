// Command forge-query is the in-cluster component behind `forge db query` for
// an env that runs one: it holds the database credentials, so no caller has
// to. It is published as ghcr.io/reliant-labs/forge-query by forge's release.
//
//	forge-query [serve] --config FILE
//	    serves pkg/queryapi over HTTPS. The configuration (internal/forgequery,
//	    "forge.query.config/v1") names the env, its policy and its databases;
//	    passwords and CAs are files beside it. POD_NAMESPACE is required.
//	forge-query ensure-reader --namespace NS [--env ENV] [--part-of P] DATABASE...
//	    creates each CloudNativePG database's read-only role Secret if absent.
//	    It never reads a Secret.
//	forge-query --version
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/forgequery"
	"github.com/reliant-labs/forge/pkg/deploy"
	"github.com/reliant-labs/forge/pkg/queryapi"
)

const defaultConfigPath = "/etc/forge-query/config.json"

// Version is stamped by scripts/build-query-image.sh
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
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "forge-query:", err)
		os.Exit(1)
	}
}

// run dispatches the subcommand. Audit lines go to out, logs to errOut.
func run(ctx context.Context, args []string, out, errOut io.Writer) error {
	sub := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "serve":
		return serve(ctx, args, out, errOut)
	case "ensure-reader":
		return ensureReader(ctx, args, out, errOut)
	default:
		return fmt.Errorf("unknown subcommand %q: use serve or ensure-reader", sub)
	}
}

func inCluster() (kubernetes.Interface, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, err
	}
	cfg.UserAgent = "forge-query/" + version()
	return kubernetes.NewForConfig(cfg)
}

func serve(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(errOut)
	configPath := fs.String("config", defaultConfigPath, "the configuration file")
	listen := fs.String("listen", fmt.Sprintf(":%d", queryapi.Port), "the HTTPS address")
	certFile := fs.String("tls-cert-file", "", "the serving certificate; unset serves a self-signed one")
	keyFile := fs.String("tls-key-file", "", "its private key")
	printVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *printVersion {
		fmt.Fprintln(out, version())
		return nil
	}
	cfg, err := forgequery.LoadConfig(*configPath)
	if err != nil {
		return err
	}
	namespace := os.Getenv("POD_NAMESPACE")
	if namespace == "" {
		return errors.New("POD_NAMESPACE is not set: it is the namespace the access rules are in")
	}
	kube, err := inCluster()
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(errOut, nil))
	handler, err := forgequery.New(forgequery.Options{Config: cfg, Kube: kube, Namespace: namespace, Audit: out, Log: log})
	if err != nil {
		return err
	}
	cert, err := servingCertificate(*certFile, *keyFile, namespace)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              *listen,
		Handler:           handler,
		TLSConfig:         &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12},
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		// Over the longest query with its reviews and connect.
		WriteTimeout: 90 * time.Second,
		IdleTimeout:  2 * time.Minute,
		ErrorLog:     slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServeTLS("", "") }()
	log.Info("forge-query serving", "version", version(), "address", *listen, "env", cfg.Env, "policy", cfg.Policy, "databases", len(cfg.Databases))
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 40*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}

// servingCertificate loads the given pair, or makes a self-signed one for this
// process. On the path through the API server's service proxy the pod's
// certificate is not verified by anyone, so a self-signed one encrypts the hop
// without a certificate authority to run; a caller that must authenticate the
// component delivers its own pair.
func servingCertificate(certFile, keyFile, namespace string) (tls.Certificate, error) {
	if certFile != "" || keyFile != "" {
		return tls.LoadX509KeyPair(certFile, keyFile)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return tls.Certificate{}, err
	}
	host := queryapi.ServiceName + "." + namespace + ".svc"
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: host},
		DNSNames:     []string{queryapi.ServiceName, host, host + ".cluster.local"},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(10, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

func ensureReader(ctx context.Context, args []string, out, errOut io.Writer) error {
	fs := flag.NewFlagSet("ensure-reader", flag.ContinueOnError)
	fs.SetOutput(errOut)
	namespace := fs.String("namespace", os.Getenv("POD_NAMESPACE"), "the databases' namespace")
	env := fs.String("env", "", "the forge env stamped on the Secrets")
	partOf := fs.String("part-of", "", "the project stamped on the Secrets")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 || *namespace == "" {
		return errors.New("ensure-reader needs --namespace and at least one database: forge-query ensure-reader --namespace NS [--env ENV] [--part-of PROJECT] DATABASE")
	}
	kube, err := inCluster()
	if err != nil {
		return err
	}
	return forgequery.EnsureReader(ctx, kube, deploy.Context{Namespace: *namespace, Env: *env, PartOf: *partOf}, fs.Args(), out)
}
