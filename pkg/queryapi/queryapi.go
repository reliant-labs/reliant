// Package queryapi is the wire contract of forge-query, the in-cluster
// component that runs `forge db query` statements with database credentials
// only it can read (cmd/forge-query).
//
// Its callers are `forge db query` (through the Kubernetes API server's
// service proxy) and a control plane (by Service DNS), so the shapes live here
// rather than in either. A [Response] has the field names of the control
// plane's QueryDatabaseResponse, and a failure is a Connect error envelope
// ([Error]) with [ReasonHeader], so a caller handles both transports with one
// code path.
//
// # Who may ask
//
// Every request carries a Kubernetes ServiceAccount token in [TokenHeader],
// minted for [Audience] and no other service. The component checks it with a
// TokenReview and then a SubjectAccessReview for [VerbQuery] on [Resource]
// named after the env, in [APIGroup], in its own namespace. RBAC accepts
// verbs and resources with no CRD behind them, so nothing is installed.
//
// The Authorization header is not used: the API server strips it before it
// proxies a request to a Service.
package queryapi

import "encoding/json"

const (
	// QueryPath runs one statement (POST a [Request]).
	QueryPath = "/v1/query"
	// DatabasesPath lists the databases served (GET; a [Databases]).
	DatabasesPath = "/v1/databases"
	// HealthPath answers 200 once the server is listening. It needs no token.
	HealthPath = "/healthz"

	// TokenHeader carries the caller's ServiceAccount token.
	TokenHeader = "X-Forge-Query-Token"
	// ReasonHeader carries a failure's machine-readable reason.
	ReasonHeader = "x-forge-error-reason"

	// ServiceName is the component's Service (and Deployment) name.
	ServiceName = "forge-query"
	// Port is the HTTPS port it serves.
	Port = 8443

	// APIGroup and Resource are what the RBAC rules name.
	APIGroup = "query.forge.dev"
	// Resource is the RBAC resource; the object name is the env.
	Resource = "environments"
	// VerbQuery lets an identity query the env's databases.
	VerbQuery = "dbquery"
	// VerbOnBehalf lets an identity (a control plane) name the person it asks
	// for in [Request.OnBehalfOf]. It is granted beside VerbQuery, never
	// instead of it.
	VerbOnBehalf = "dbquery-onbehalf"

	// MemberServiceAccountPrefix begins the name of the ServiceAccount each
	// declared member queries as.
	MemberServiceAccountPrefix = "dbquery-"
)

// Audience is the audience a token must be minted for to be accepted by the
// component of project's env. A token for any other audience, the API
// server's included, is refused, and this one is worth nothing elsewhere.
func Audience(project, env string) string {
	return "forge-query:" + project + "/" + env
}

// Request is one query.
type Request struct {
	// Database names one of the served databases; empty is the only one.
	Database string `json:"database,omitempty"`
	SQL      string `json:"sql"`
	// MaxRows and TimeoutMS bound the query; 0 is pkg/dbquery's default.
	MaxRows   int   `json:"max_rows,omitempty"`
	TimeoutMS int64 `json:"timeout_ms,omitempty"`
	// ConfirmEnv and Reason are what an audited env requires.
	ConfirmEnv string `json:"confirm_env,omitempty"`
	Reason     string `json:"reason,omitempty"`
	// OnBehalfOf is the person a control plane asks for. It needs
	// [VerbOnBehalf].
	OnBehalfOf string `json:"on_behalf_of,omitempty"`
}

// Column describes one result column.
type Column struct {
	Name   string `json:"name"`
	PGType string `json:"pgType"`
}

// Row is one result row.
type Row struct {
	Values []json.RawMessage `json:"values"`
	// TruncatedCells are the 0-based columns of this row's cut cells.
	TruncatedCells []int `json:"truncatedCells,omitempty"`
}

// Response is a completed query.
type Response struct {
	Columns    []Column `json:"columns"`
	Rows       []Row    `json:"rows"`
	RowCount   int      `json:"rowCount"`
	Truncated  bool     `json:"truncated"`
	DurationMS int64    `json:"durationMs"`
	// Replica is "ro" or "rw" for a CloudNativePG database, else empty.
	Replica string `json:"replica,omitempty"`
	// AuditID names the component's two audit lines for this query, and is in
	// the connection's application_name.
	AuditID   string `json:"auditId"`
	SQLSHA256 string `json:"sqlSha256"`
	Database  string `json:"database"`
}

// Databases is what the component serves.
type Databases struct {
	Project string `json:"project"`
	Env     string `json:"env"`
	// Policy is the env's db_query: "open", "audited" or "deny".
	Policy    string     `json:"policy"`
	Databases []Database `json:"databases"`
}

// Database is one served database.
type Database struct {
	Name string `json:"name"`
}

// Error is a failure, in the Connect protocol's error shape.
type Error struct {
	// Code is the Connect code's wire name ("permission_denied").
	Code    string `json:"code"`
	Message string `json:"message"`
}
