// Package dbdrill is the restore drill inside forge-dbdrill (cmd/forge-dbdrill):
// it restores a CloudNativePG database's newest backup into a throwaway
// cluster, checks what came back, reports, and deletes the cluster and its
// volumes. A backup nobody has restored is a hope; this is the restore.
//
// What it needs in the drill namespace, and nothing outside it:
//
//   - clusters.postgresql.cnpg.io: get, create, delete
//   - objectstores.barmancloud.cnpg.io: get, create, delete
//   - secrets: create, delete (it writes a one-run password for the restored
//     database's owner and never reads a Secret)
//   - persistentvolumeclaims: list (to see the volumes gone)
//
// The restored cluster has no archiver and no scheduled backup, so it can only
// read the store it restores from. Give its identity read access alone: the
// bucket is then safe even from a drill that is wrong.
package dbdrill

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

// ConfigSchema names the shape of the configuration file.
const ConfigSchema = "forge.dbdrill.config/v1"

const defaultTimeout = time.Hour

// Config is one database's drill.
type Config struct {
	Schema string `json:"schema"`
	// Name is the database being drilled: it labels what the drill creates and
	// the metrics it reports.
	Name string `json:"name"`
	// Namespace is where the throwaway cluster runs. Keep it for drills: the
	// restored copy is the real data.
	Namespace string `json:"namespace"`
	// Database is the Postgres database to check, Owner its owning role.
	Database string `json:"database"`
	Owner    string `json:"owner"`

	Source  Source       `json:"source"`
	Cluster ClusterShape `json:"cluster"`

	// TargetAge recovers to that long ago ("10m"). Empty recovers to the end
	// of the archive. Postgres fails a recovery whose target no later commit
	// follows, so leave it empty for a database that can sit idle that long.
	TargetAge string `json:"target_age,omitempty"`
	// Timeout bounds the restore and the checks. Default 1h.
	Timeout string `json:"timeout,omitempty"`

	Checks Checks `json:"checks"`

	targetAge, timeout time.Duration
}

// Source is where the backups are: the Barman Cloud location the source
// database archives to.
type Source struct {
	// DestinationPath is the source's own prefix, gs:// or s3://.
	DestinationPath string `json:"destination_path"`
	// ServerName is the stream below it the source archives under, normally
	// its name.
	ServerName string `json:"server_name"`
	// EndpointURL points at an S3-compatible store that is not AWS.
	EndpointURL string `json:"endpoint_url,omitempty"`
	// CredentialSecret names a Secret in the drill namespace with
	// ACCESS_KEY_ID and ACCESS_SECRET_KEY. Empty uses the pod's own identity
	// (Workload Identity, or an IAM role for s3://).
	CredentialSecret string `json:"credential_secret,omitempty"`
}

// ClusterShape is the throwaway cluster: one instance.
type ClusterShape struct {
	// Name is stable from run to run, so the workload identity bound to the
	// cluster's ServiceAccount (which carries this name) keeps working.
	// Default "<name>-drill".
	Name string `json:"name,omitempty"`
	// Image is the Postgres image. A physical restore runs only on the major
	// version that wrote the backup, so it is never defaulted.
	Image        string `json:"image"`
	StorageGiB   int    `json:"storage_gib"`
	StorageClass string `json:"storage_class,omitempty"`
	// CPU and Memory are requests; Memory is the limit too.
	CPU    string `json:"cpu,omitempty"`
	Memory string `json:"memory,omitempty"`
	// Parameters are postgresql.conf settings.
	Parameters                map[string]string   `json:"parameters,omitempty"`
	NodeSelector              map[string]string   `json:"node_selector,omitempty"`
	Tolerations               []corev1.Toleration `json:"tolerations,omitempty"`
	ServiceAccountAnnotations map[string]string   `json:"service_account_annotations,omitempty"`
}

// Checks are what the restored database must show.
type Checks struct {
	SchemaMigrations *MigrationCheck  `json:"schema_migrations,omitempty"`
	Rows             []RowCheck       `json:"rows,omitempty"`
	Freshness        []FreshnessCheck `json:"freshness,omitempty"`
}

// MigrationCheck reads the version table golang-migrate keeps: the version
// must not be dirty, and at least MinVersion.
type MigrationCheck struct {
	// Default "schema_migrations".
	Table      string `json:"table,omitempty"`
	MinVersion int64  `json:"min_version,omitempty"`
}

// RowCheck is a table that holds at least Min rows.
type RowCheck struct {
	Table string `json:"table"`
	Min   int64  `json:"min"`
}

// FreshnessCheck is a timestamp column whose newest value is no older than
// MaxAge, measured from the recovery target (or the drill's start).
type FreshnessCheck struct {
	Table  string `json:"table"`
	Column string `json:"column"`
	MaxAge string `json:"max_age"`

	maxAge time.Duration
}

var labelRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// LoadConfig reads and validates the configuration file at path.
func LoadConfig(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, fmt.Errorf("forge-dbdrill configuration: %w", err)
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return Config{}, fmt.Errorf("forge-dbdrill configuration %s: %w", path, err)
	}
	c, err := ParseConfig(b)
	if err != nil {
		return Config{}, fmt.Errorf("forge-dbdrill configuration %s: %w", path, err)
	}
	return c, nil
}

// ParseConfig decodes a configuration, fills its defaults and validates it. An
// unknown field is refused: a misspelt check would be a check that never runs.
func ParseConfig(b []byte) (Config, error) {
	var c Config
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return Config{}, err
	}
	if err := c.complete(); err != nil {
		return Config{}, err
	}
	return c, nil
}

func (c *Config) complete() error {
	if c.Schema != ConfigSchema {
		return fmt.Errorf("schema %q: this forge-dbdrill reads %q", c.Schema, ConfigSchema)
	}
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	if c.Cluster.Name == "" {
		c.Cluster.Name = c.Name + "-drill"
	}
	for field, v := range map[string]string{"name": c.Name, "namespace": c.Namespace} {
		if !labelRE.MatchString(v) || len(v) > 63 {
			bad("%s %q must be an RFC 1123 label", field, v)
		}
	}
	// CloudNativePG refuses a longer Cluster name.
	if !labelRE.MatchString(c.Cluster.Name) || len(c.Cluster.Name) > 50 {
		bad("cluster.name %q must be an RFC 1123 label of at most 50 characters", c.Cluster.Name)
	}
	if c.Database == "" || c.Owner == "" {
		bad("database and owner are required")
	}
	if !strings.HasPrefix(c.Source.DestinationPath, "gs://") && !strings.HasPrefix(c.Source.DestinationPath, "s3://") {
		bad("source.destination_path %q must be a gs:// or s3:// path", c.Source.DestinationPath)
	}
	if c.Source.ServerName == "" {
		bad("source.server_name is required: it is the stream the source archives under")
	}
	if c.Cluster.Image == "" {
		bad("cluster.image is required: a physical restore runs only on the major version that wrote the backup")
	}
	if c.Cluster.StorageGiB < 1 {
		bad("cluster.storage_gib must be at least 1")
	}
	for field, v := range map[string]string{"cluster.cpu": c.Cluster.CPU, "cluster.memory": c.Cluster.Memory} {
		if v == "" {
			continue
		}
		if _, err := resource.ParseQuantity(v); err != nil {
			bad("%s %q: %w", field, v, err)
		}
	}

	c.timeout = defaultTimeout
	for field, p := range map[string]struct {
		v  string
		to *time.Duration
	}{"target_age": {c.TargetAge, &c.targetAge}, "timeout": {c.Timeout, &c.timeout}} {
		if p.v == "" {
			continue
		}
		d, err := time.ParseDuration(p.v)
		if err != nil || d <= 0 {
			bad("%s %q must be a positive duration, such as 10m", field, p.v)
			continue
		}
		*p.to = d
	}
	errs = append(errs, c.Checks.complete()...)
	return errors.Join(errs...)
}

func (c *Checks) complete() []error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf("checks: "+format, a...)) }
	table := func(name string) {
		if _, err := identifier(name); err != nil {
			errs = append(errs, fmt.Errorf("checks: %w", err))
		}
	}
	proves := false
	if m := c.SchemaMigrations; m != nil {
		if m.Table == "" {
			m.Table = "schema_migrations"
		}
		table(m.Table)
	}
	for _, r := range c.Rows {
		table(r.Table)
		if r.Min < 0 {
			bad("rows %s: min must not be negative", r.Table)
		}
		proves = proves || r.Min > 0
	}
	for i := range c.Freshness {
		f := &c.Freshness[i]
		table(f.Table)
		if f.Column == "" {
			bad("freshness %s: column is required", f.Table)
		}
		d, err := time.ParseDuration(f.MaxAge)
		if err != nil || d <= 0 {
			bad("freshness %s: max_age %q must be a positive duration, such as 24h", f.Table, f.MaxAge)
		}
		f.maxAge = d
		proves = true
	}
	if !proves {
		bad("declare a rows check with min above 0, or a freshness check: without one an empty database passes")
	}
	return errs
}
