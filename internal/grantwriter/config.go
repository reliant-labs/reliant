package grantwriter

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/grantwriter/baostore"
	"github.com/reliant-labs/forge/pkg/secretaccess"
)

const (
	// DefaultListen is the address the writer serves TLS on.
	DefaultListen = ":8443"
	// DefaultCallerAudience is the audience of a caller's projected token.
	DefaultCallerAudience = "openbao-grants"
	// DefaultStoreRole is the writer's own login role in the store.
	DefaultStoreRole = "forge-grant-writer"
	// CallerRolePrefix names a caller's login role: grant-caller-<name>.
	CallerRolePrefix = "grant-caller-"

	// EnvIDsUUID refuses any env segment that is not a UUID.
	EnvIDsUUID = "uuid"

	defaultCopyExpires    = "1h"
	defaultDestroyExpires = "10m"
	defaultCheckInterval  = time.Hour
)

var (
	nameForm = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	uuidForm = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// Config is the whole declaration the writer serves. Nothing in a request can
// widen it.
type Config struct {
	Listen string      `json:"listen,omitempty"`
	TLS    TLSFiles    `json:"tls,omitzero"`
	Store  StoreConfig `json:"store"`
	// Layout is where grants land in the store.
	Layout secretaccess.Layout `json:"layout"`
	// CallerAudience is what a caller's token must be issued for.
	CallerAudience string `json:"caller_audience,omitempty"`
	// EnvIDs is "" (any plain path segment) or [EnvIDsUUID].
	EnvIDs string `json:"env_ids,omitempty"`
	// ReservedClusters are cluster ids whose mounts no request may touch. The
	// reader mount's and the writer's own login mount's are always among them.
	ReservedClusters []string `json:"reserved_clusters,omitempty"`
	// ReservedDirs are directories under tenants/ no grant may name, such as
	// the store's own env's.
	ReservedDirs []Dir    `json:"reserved_dirs,omitempty"`
	Callers      []Caller `json:"callers"`
	// CheckInterval is how often the report-only check runs. Default 1h.
	CheckInterval string `json:"check_interval,omitempty"`
}

// TLSFiles are the server's certificate and key, re-read on every handshake so
// a rotation needs no restart.
type TLSFiles struct {
	CertFile string `json:"cert_file,omitempty"`
	KeyFile  string `json:"key_file,omitempty"`
}

// StoreConfig is how the writer reaches and logs in to OpenBao.
type StoreConfig = baostore.StoreConfig

// Dir is one env directory: tenants/<org>/<env>.
type Dir struct {
	Org string `json:"org"`
	Env string `json:"env"`
}

// Caller is one program allowed to ask for grants, and what it may ask for.
type Caller struct {
	Name string `json:"name"`
	// Subject is the caller's service account:
	// system:serviceaccount:<namespace>:<name>.
	Subject string `json:"subject"`
	// Clusters lets it trust clusters and grant to their namespaces.
	Clusters bool `json:"clusters,omitempty"`
	// Readers are the purposes it may grant reads for.
	Readers []secretaccess.Reader `json:"readers,omitempty"`
	// Copy and Destroy, when set, let it ask for those grants.
	Copy    *Actor `json:"copy,omitempty"`
	Destroy *Actor `json:"destroy,omitempty"`
}

// Actor is who logs in to a copy or destroy grant, and how long its policy is
// kept. Subject defaults to the caller's own.
type Actor struct {
	Subject string `json:"subject,omitempty"`
	Expires string `json:"expires,omitempty"`
}

// Role is the caller's login role on the reader mount.
func (c Caller) Role() string { return CallerRolePrefix + c.Name }

func (c Caller) reader(purpose string) (secretaccess.Reader, bool) {
	for _, r := range c.Readers {
		if r.Purpose == purpose {
			return r, true
		}
	}
	return secretaccess.Reader{}, false
}

// LoadConfig reads a config file. An unknown field is an error: a misspelt
// restriction must not be silently ignored.
func LoadConfig(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	defer func() { _ = f.Close() }()
	var c Config
	d := json.NewDecoder(io.LimitReader(f, 1<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("reading %s: %w", path, err)
	}
	return c, nil
}

// resolve fills defaults and reports every problem with the declaration.
func (c Config) resolve() (Config, error) {
	if c.Listen == "" {
		c.Listen = DefaultListen
	}
	if c.CallerAudience == "" {
		c.CallerAudience = DefaultCallerAudience
	}
	if c.Layout.KVMount == "" {
		c.Layout.KVMount = secretaccess.DefaultKVMount
	}
	if c.Store.AuthMount == "" {
		c.Store.AuthMount = c.Layout.ReaderMount
	}
	if c.Store.Role == "" {
		c.Store.Role = DefaultStoreRole
	}
	self, isJWT := strings.CutPrefix(c.Layout.ReaderMount, secretaccess.MountPrefix)
	c.ReservedClusters = slices.Clone(c.ReservedClusters)
	for _, mount := range []string{c.Layout.ReaderMount, c.Store.AuthMount} {
		if id, ok := strings.CutPrefix(mount, secretaccess.MountPrefix); ok && !slices.Contains(c.ReservedClusters, id) {
			c.ReservedClusters = append(c.ReservedClusters, id)
		}
	}

	errs := []error{checkStoreAddress(c.Store.Address)}
	if !isJWT || !secretaccess.ValidClusterID(self) {
		errs = append(errs, fmt.Errorf("layout.reader_mount %q is not jwt-<cluster id>", c.Layout.ReaderMount))
	}
	if c.Layout.ReaderAudience == "" || c.Layout.ClusterAudienceBase == "" {
		errs = append(errs, errors.New("layout needs reader_audience and cluster_audience_base"))
	}
	if c.CallerAudience == c.Layout.ReaderAudience {
		errs = append(errs, errors.New("caller_audience must differ from layout.reader_audience: a store token must not authenticate a caller"))
	}
	if c.Store.JWTFile == "" {
		errs = append(errs, errors.New("store.jwt_file is required"))
	}
	if c.EnvIDs != "" && c.EnvIDs != EnvIDsUUID {
		errs = append(errs, fmt.Errorf("env_ids %q: want %q or nothing", c.EnvIDs, EnvIDsUUID))
	}
	for _, id := range c.ReservedClusters {
		if !secretaccess.ValidClusterID(id) {
			errs = append(errs, fmt.Errorf("reserved cluster %q is not a plain identifier", id))
		}
	}
	if _, err := c.checkInterval(); err != nil {
		errs = append(errs, err)
	}
	callers, err := resolveCallers(c.Callers)
	c.Callers = callers
	return c, errors.Join(append(errs, err)...)
}

func (c Config) checkInterval() (time.Duration, error) {
	if c.CheckInterval == "" {
		return defaultCheckInterval, nil
	}
	d, err := time.ParseDuration(c.CheckInterval)
	if err != nil || d < time.Minute {
		return 0, fmt.Errorf("check_interval %q is not a duration of at least 1m", c.CheckInterval)
	}
	return d, nil
}

// resolveCallers also refuses two declarations that would derive one grant
// name, since the second caller could then replace the first's grant.
func resolveCallers(in []Caller) ([]Caller, error) {
	var errs []error
	seen := map[string]string{}
	claim := func(key, caller string) {
		if prev, ok := seen[key]; ok {
			errs = append(errs, fmt.Errorf("%s is declared by both %q and %q", key, prev, caller))
		}
		seen[key] = caller
	}
	out := slices.Clone(in)
	for i := range out {
		c := &out[i]
		if !nameForm.MatchString(c.Name) {
			errs = append(errs, fmt.Errorf("caller name %q is not a DNS label", c.Name))
		}
		if strings.Count(c.Subject, ":") != 3 || !strings.HasPrefix(c.Subject, "system:serviceaccount:") {
			errs = append(errs, fmt.Errorf("caller %q: subject %q is not system:serviceaccount:<namespace>:<name>", c.Name, c.Subject))
		}
		claim("caller name "+c.Name, c.Name)
		claim("caller subject "+c.Subject, c.Name)
		if c.Clusters {
			claim("clusters", c.Name)
		}
		for _, r := range c.Readers {
			errs = append(errs, r.Validate())
			claim("reader purpose "+r.Purpose, c.Name)
		}
		if c.Copy != nil {
			claim("copy", c.Name)
			c.Copy = c.Copy.withDefaults(c.Subject, defaultCopyExpires)
		}
		if c.Destroy != nil {
			claim("destroy", c.Name)
			c.Destroy = c.Destroy.withDefaults(c.Subject, defaultDestroyExpires)
		}
	}
	return out, errors.Join(errs...)
}

func (a Actor) withDefaults(subject, expires string) *Actor {
	if a.Subject == "" {
		a.Subject = subject
	}
	if a.Expires == "" {
		a.Expires = expires
	}
	return &a
}

func checkStoreAddress(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("store.address %q is not a URL", raw)
	}
	if u.Scheme == "https" {
		return nil
	}
	if ip := net.ParseIP(u.Hostname()); u.Scheme == "http" && ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("store.address %q must be https", raw)
}
