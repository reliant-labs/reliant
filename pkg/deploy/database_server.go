package deploy

import (
	"errors"
	"strconv"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// DatabaseServer is how a ManagedDatabase's instances run. Like
// DatabasePlacement it is a fact about the cluster, never a spec field: an
// image, a size and a setting are whoever runs the cluster's to choose. A zero
// field renders nothing, leaving CloudNativePG's default.
type DatabaseServer struct {
	// Image is the Postgres image (spec.imageName). Its tag sets the major
	// version. Empty takes the operator's default, which moves with the
	// operator.
	Image string `json:"image,omitempty"`

	// Resources is each instance's CPU and memory. An unset limit equals its
	// request, as for a workload.
	Resources *v1alpha1.Resources `json:"resources,omitempty"`

	// Locale is the database's collation and character type, read once by
	// initdb. CloudNativePG's default is "C".
	Locale string `json:"locale,omitempty"`

	// FailoverQuorum makes CloudNativePG check, before promoting a standby,
	// that it holds every acknowledged write
	// (spec.postgresql.synchronous.failoverQuorum). It needs
	// spec.synchronous.
	FailoverQuorum bool `json:"failoverQuorum,omitempty"`

	// Parameters are the Postgres settings changed from their defaults.
	Parameters *PostgresParameters `json:"parameters,omitempty"`

	// Certificate, when set, has a cert-manager issuer sign the server
	// certificate. Nil leaves CloudNativePG's own CA per cluster.
	Certificate *DatabaseCertificate `json:"certificate,omitempty"`
}

// DatabaseCertificate names the cert-manager issuer of a database's server
// certificate.
type DatabaseCertificate struct {
	// Issuer is the issuer's name. It must write ca.crt into the Secrets it
	// issues: clients and CloudNativePG verify the server against it.
	Issuer string `json:"issuer"`

	// IssuerKind is ClusterIssuer (the default) or Issuer, the latter in the
	// database's namespace.
	IssuerKind string `json:"issuerKind,omitempty"`
}

// DatabaseServerCertificateSecret is the Secret that holds the server
// certificate and its CA (ca.crt) of a database that declares a
// DatabaseCertificate. The Certificate has the same name.
func DatabaseServerCertificateSecret(name string) string { return name + "-server-tls" }

// cnpgReloadLabel makes CloudNativePG reload a Secret it did not create when it
// changes, so a renewed certificate is served without a restart.
const cnpgReloadLabel = "cnpg.io/reload"

// databaseCertificate points the Cluster at a certificate from c's issuer and
// returns the Certificate that asks for it. The client CA is left to
// CloudNativePG, which needs its key to sign the replication certificate.
func databaseCertificate(name string, clusterSpec map[string]any, c DatabaseCertificate, ctx Context) (*unstructured.Unstructured, error) {
	if c.Issuer == "" {
		return nil, errors.New("certificate needs an issuer")
	}
	kind := c.IssuerKind
	if kind == "" {
		kind = "ClusterIssuer"
	}
	secret := DatabaseServerCertificateSecret(name)
	clusterSpec["certificates"] = map[string]any{"serverTLSSecret": secret, "serverCASecret": secret}

	// The names CloudNativePG puts in the certificates it makes itself.
	var dnsNames []any
	for _, suffix := range []string{"-rw", "-r", "-ro"} {
		service := name + suffix
		dnsNames = append(dnsNames,
			service,
			service+"."+ctx.Namespace,
			service+"."+ctx.Namespace+".svc",
			service+"."+ctx.Namespace+".svc.cluster.local")
	}
	labels := map[string]any{}
	for k, v := range managedLabels(name, ctx.PartOf) {
		labels[k] = v
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "cert-manager.io/v1",
		"kind":       "Certificate",
		"metadata":   map[string]any{"name": secret, "namespace": ctx.Namespace, "labels": labels},
		"spec": map[string]any{
			"secretName":     secret,
			"secretTemplate": map[string]any{"labels": map[string]any{cnpgReloadLabel: ""}},
			"dnsNames":       dnsNames,
			"usages":         []any{"server auth"},
			"privateKey":     map[string]any{"algorithm": "ECDSA", "size": int64(256), "rotationPolicy": "Always"},
			"issuerRef":      map[string]any{"group": "cert-manager.io", "kind": kind, "name": c.Issuer},
		},
	}}, nil
}

// PostgresParameters is the closed list of Postgres settings a database may
// change. CloudNativePG owns the ones that run replication, archiving and TLS,
// so there is no free-form map.
type PostgresParameters struct {
	MaxConnections                  *int32   `json:"max_connections,omitempty"`
	SharedBuffers                   string   `json:"shared_buffers,omitempty"`
	EffectiveCacheSize              string   `json:"effective_cache_size,omitempty"`
	WorkMem                         string   `json:"work_mem,omitempty"`
	MaintenanceWorkMem              string   `json:"maintenance_work_mem,omitempty"`
	MinWALSize                      string   `json:"min_wal_size,omitempty"`
	MaxWALSize                      string   `json:"max_wal_size,omitempty"`
	MaxSlotWALKeepSize              string   `json:"max_slot_wal_keep_size,omitempty"`
	StatementTimeout                string   `json:"statement_timeout,omitempty"`
	LockTimeout                     string   `json:"lock_timeout,omitempty"`
	IdleInTransactionSessionTimeout string   `json:"idle_in_transaction_session_timeout,omitempty"`
	LogMinDurationStatement         string   `json:"log_min_duration_statement,omitempty"`
	RandomPageCost                  *float64 `json:"random_page_cost,omitempty"`
	EffectiveIOConcurrency          *int32   `json:"effective_io_concurrency,omitempty"`
}

// values are the declared settings as CloudNativePG takes them: strings, by
// Postgres name.
func (p PostgresParameters) values() map[string]any {
	out := map[string]any{}
	for name, v := range map[string]string{
		"shared_buffers":                      p.SharedBuffers,
		"effective_cache_size":                p.EffectiveCacheSize,
		"work_mem":                            p.WorkMem,
		"maintenance_work_mem":                p.MaintenanceWorkMem,
		"min_wal_size":                        p.MinWALSize,
		"max_wal_size":                        p.MaxWALSize,
		"max_slot_wal_keep_size":              p.MaxSlotWALKeepSize,
		"statement_timeout":                   p.StatementTimeout,
		"lock_timeout":                        p.LockTimeout,
		"idle_in_transaction_session_timeout": p.IdleInTransactionSessionTimeout,
		"log_min_duration_statement":          p.LogMinDurationStatement,
	} {
		if v != "" {
			out[name] = v
		}
	}
	if p.MaxConnections != nil {
		out["max_connections"] = strconv.Itoa(int(*p.MaxConnections))
	}
	if p.RandomPageCost != nil {
		out["random_page_cost"] = strconv.FormatFloat(*p.RandomPageCost, 'f', -1, 64)
	}
	if p.EffectiveIOConcurrency != nil {
		out["effective_io_concurrency"] = strconv.Itoa(int(*p.EffectiveIOConcurrency))
	}
	return out
}

// applyDatabaseServer writes a server declaration into a Cluster spec, each key
// only when its field is set. It adds to spec.postgresql rather than replacing
// it, which synchronous replication also writes.
func applyDatabaseServer(clusterSpec map[string]any, spec v1alpha1.ManagedDatabaseSpec, s DatabaseServer) error {
	if s.Image != "" {
		clusterSpec["imageName"] = s.Image
	}
	if s.Resources != nil {
		resources := resourceRequirements(*s.Resources)
		u, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&resources)
		if err != nil {
			return err
		}
		clusterSpec["resources"] = u
	}
	// Both keys, not initdb's `locale`: CloudNativePG defaults each to "C",
	// which would override it.
	if s.Locale != "" {
		if bootstrap, ok := clusterSpec["bootstrap"].(map[string]any); ok {
			if initdb, ok := bootstrap["initdb"].(map[string]any); ok {
				initdb["localeCollate"] = s.Locale
				initdb["localeCType"] = s.Locale
			}
		}
	}

	postgresql, ok := clusterSpec["postgresql"].(map[string]any)
	if !ok {
		postgresql = map[string]any{}
	}
	if s.FailoverQuorum {
		synchronous, ok := postgresql["synchronous"].(map[string]any)
		if !ok || spec.Synchronous == nil {
			return errors.New("failoverQuorum needs spec.synchronous: it is a check on which standby holds the acknowledged writes")
		}
		synchronous["failoverQuorum"] = true
	}
	if s.Parameters != nil {
		if values := s.Parameters.values(); len(values) > 0 {
			parameters, ok := postgresql["parameters"].(map[string]any)
			if !ok {
				parameters = map[string]any{}
			}
			for k, v := range values {
				parameters[k] = v
			}
			postgresql["parameters"] = parameters
		}
	}
	if len(postgresql) > 0 {
		clusterSpec["postgresql"] = postgresql
	}
	return nil
}

// DatabaseServerSettings is how a database's instances run on a cluster you
// run.
type DatabaseServerSettings struct {
	Placement *DatabasePlacement `json:"placement,omitempty"`
	Server    *DatabaseServer    `json:"server,omitempty"`
}

func (s DatabaseServerSettings) apply(ctx *Context) {
	if s.Placement != nil {
		ctx.DatabasePlacement = s.Placement
	}
	if s.Server != nil {
		ctx.DatabaseServer = s.Server
	}
}
