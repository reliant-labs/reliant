package forgequery

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/reliant-labs/forge/pkg/dbquery/kubedial"
)

// errCredentialMissing means a mounted credential file is not there or is
// empty: the Secret does not exist yet, or holds no such key.
var errCredentialMissing = errors.New("the database's credential is not mounted")

// connConfig builds the connection config of d from its mounted files, named
// application on the server.
func connConfig(d Database, application string) (*pgx.ConnConfig, error) {
	password, err := mounted(d.PasswordFile)
	if err != nil {
		return nil, err
	}
	// Mounted Secret values are opaque credentials, including trailing CR/LF.
	pass := string(password)
	if pass == "" {
		return nil, fmt.Errorf("%w: %s is empty", errCredentialMissing, d.PasswordFile)
	}
	dsn := (&url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(d.Username, pass),
		Host:     net.JoinHostPort(d.Host, strconv.Itoa(d.Port)),
		Path:     "/" + d.Database,
		RawQuery: "sslmode=disable",
	}).String()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		// The error can quote the DSN, and the DSN carries the password.
		return nil, errors.New("build connection config: invalid connection parameters")
	}
	switch d.SSLMode {
	case sslRequire:
		//nolint:gosec // sslmode=require is encryption without verification, the declaration's explicit choice.
		cfg.TLSConfig = &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}
	case sslVerifyFull:
		ca, err := mounted(d.CAFile)
		if err != nil {
			return nil, err
		}
		pool, err := kubedial.ParseCABundle(ca)
		if err != nil {
			return nil, fmt.Errorf("database %s: %w", d.Name, err)
		}
		name := d.TLSServerName
		if name == "" {
			name = d.Host
		}
		cfg.TLSConfig = &tls.Config{RootCAs: pool, ServerName: name, MinVersion: tls.VersionTLS12}
	default:
		cfg.TLSConfig = nil
	}
	// No libpq fallbacks: the one address, with the one TLS posture.
	cfg.Fallbacks = nil
	cfg.RuntimeParams["application_name"] = application
	return cfg, nil
}

func mounted(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: no file %s", errCredentialMissing, path)
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return b, nil
}

// connect opens a connection for one query.
func connect(ctx context.Context, d Database, application string) (*pgx.Conn, error) {
	cfg, err := connConfig(d, application)
	if err != nil {
		return nil, err
	}
	return pgx.ConnectConfig(ctx, cfg)
}
