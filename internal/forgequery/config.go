// Package forgequery is the server inside forge-query (cmd/forge-query), the
// opt-in in-cluster component that runs `forge db query` statements.
//
// The database credentials are files mounted into its pod and nowhere else, so
// a caller needs no Secret access and no port-forward, and the rules are
// enforced where the credential is rather than in the caller's CLI: who may
// ask (TokenReview, then SubjectAccessReview), the env's db_query policy, one
// query at a time per caller, a rate limit, pkg/dbquery's read-only
// transaction and caps, a role that cannot write, and two audit lines.
package forgequery

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"

	"github.com/reliant-labs/forge/pkg/release"
)

// ConfigSchema names the shape of the mounted configuration file, which forge
// renders from the env's declaration.
const ConfigSchema = "forge.query.config/v1"

// The TLS modes of a [Database], libpq's words.
const (
	sslRequire    = "require"
	sslDisable    = "disable"
	sslVerifyFull = "verify-full"
)

// Config is what the component serves and to whom.
type Config struct {
	Schema  string `json:"schema"`
	Project string `json:"project"`
	Env     string `json:"env"`
	// Policy is the env's db_query: "open", "audited" or "deny".
	Policy string `json:"policy"`
	// Members are the declared people and bots, by member name. It decides
	// nothing (RBAC does): it lets an audit line name who a member's
	// ServiceAccount stands for.
	Members   map[string]Member `json:"members,omitempty"`
	Databases []Database        `json:"databases"`
}

// Member is the Kubernetes subject a member's ServiceAccount belongs to.
type Member struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
}

// Database is one served database. Secrets appear only as the paths of
// mounted files, which are read on every query so a rotation needs no
// restart.
type Database struct {
	Name string `json:"name"`
	// Host and Port are dialed directly: a Service, or an external address.
	Host string `json:"host"`
	Port int    `json:"port"`
	// Database is the Postgres database, Username the role signed in as.
	Database     string `json:"database"`
	Username     string `json:"username"`
	PasswordFile string `json:"password_file"`
	// SSLMode is "verify-full" (needs CAFile), "require" or "disable".
	SSLMode string `json:"sslmode"`
	CAFile  string `json:"ca_file,omitempty"`
	// TLSServerName defaults to Host.
	TLSServerName string `json:"tls_server_name,omitempty"`
	// Replica is reported to the caller: "ro", "rw" or empty.
	Replica string `json:"replica,omitempty"`
}

// nameRE is the RFC 1123 label every name in the file is.
var nameRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// LoadConfig reads and validates the configuration file at path.
func LoadConfig(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, fmt.Errorf("forge-query configuration: %w", err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return Config{}, fmt.Errorf("forge-query configuration %s: %w", path, err)
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, fmt.Errorf("forge-query configuration %s: %w", path, err)
	}
	if err := c.validate(); err != nil {
		return Config{}, fmt.Errorf("forge-query configuration %s: %w", path, err)
	}
	return c, nil
}

// validate refuses a configuration the server could only misread. An unknown
// policy is refused rather than served: it may be a stricter one.
func (c Config) validate() error {
	if c.Schema != ConfigSchema {
		return fmt.Errorf("schema %q: this forge-query reads %q", c.Schema, ConfigSchema)
	}
	if c.Project == "" || c.Env == "" {
		return errors.New("project and env are required")
	}
	switch release.DBQueryPolicy(c.Policy) {
	case release.DBQueryOpen, release.DBQueryAudited, release.DBQueryDeny:
	default:
		return fmt.Errorf("policy %q: use open, audited or deny", c.Policy)
	}
	seen := map[string]bool{}
	for _, d := range c.Databases {
		if !nameRE.MatchString(d.Name) {
			return fmt.Errorf("database name %q is not an RFC 1123 label", d.Name)
		}
		if seen[d.Name] {
			return fmt.Errorf("two databases are named %q", d.Name)
		}
		seen[d.Name] = true
		if d.Host == "" || d.Port < 1 || d.Port > 65535 || d.Database == "" || d.Username == "" || d.PasswordFile == "" {
			return fmt.Errorf("database %q needs a host, a port, a database, a username and a password_file", d.Name)
		}
		switch d.SSLMode {
		case sslRequire, sslDisable:
		case sslVerifyFull:
			if d.CAFile == "" {
				return fmt.Errorf("database %q: sslmode verify-full needs a ca_file", d.Name)
			}
		default:
			return fmt.Errorf("database %q: sslmode %q: use %s, %s or %s", d.Name, d.SSLMode, sslVerifyFull, sslRequire, sslDisable)
		}
	}
	return nil
}
