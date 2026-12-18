package obsout

import (
	"time"

	"github.com/reliant-labs/forge/internal/exitcode"
)

// Head is the common head of every agent document. Embed it first in a verb's
// document so the schema name and the verdict lead the output.
type Head struct {
	// Schema names the document and its version, e.g. "forge.obs.logs/v1".
	// Field names under a schema are stable; a breaking change is a new
	// version.
	Schema string `json:"schema"`
	// OK is true exactly when the process will exit 0.
	OK bool `json:"ok"`
	// ExitCode is exactly the status the process will exit with.
	ExitCode int `json:"exit_code"`
	// Error is the failure message; absent on success.
	Error string `json:"error,omitempty"`
}

// Stamp fills the head from the error the verb is about to return. It takes the
// error rather than a code so the two cannot diverge: an error that carries an
// ExitCode() int (forge's exitCodeError) reports that code, any other error is
// 1 ("we looked, and it is wrong"); internal/exitcode is the one resolution.
func (h *Head) Stamp(schema string, err error) {
	h.Schema = schema
	h.OK = err == nil
	h.ExitCode = exitcode.Of(err)
	h.Error = ""
	if err != nil {
		h.Error = err.Error()
	}
}

// Scope echoes what a query was resolved against, so a document is
// self-describing: the same verb run against another env or backend is
// visibly a different question.
type Scope struct {
	Env     string `json:"env"`
	Backend string `json:"backend"`
	// EnvID is the control plane's id for the env, on the cloud backend.
	EnvID string `json:"env_id,omitempty"`
	// From and To are the half-open range queried, in UTC.
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	Services []string  `json:"services,omitempty"`
	// Source names a declared read source the env was read from, and its
	// host ("prometheus prom.example.com:9090"); absent for the local
	// ClickStack and the control plane. Never a credential or a path.
	Source string `json:"source,omitempty"`
	// Instance is the dev instance the read is narrowed to: a `forge env up`
	// stack whose telemetry went to the hosted store. Absent for a read of
	// the whole env.
	Instance *ScopeInstance `json:"instance,omitempty"`
}

// ScopeInstance names a dev instance: its id (the local session id), its
// label ("alice/fix-login") and its user. A --user read names only the user.
type ScopeInstance struct {
	ID    string `json:"id,omitempty"`
	Label string `json:"label,omitempty"`
	User  string `json:"user,omitempty"`
}

// Failure is the document of a verb that failed before it had a result: the
// head and the commands that fix it. It is what --json prints on a refusal.
type Failure struct {
	Head
	// ReasonCode names a refused read (quota_exhausted, rate_limited,
	// too_much_data), so a caller branches on it rather than on the message.
	// Absent for any other failure.
	ReasonCode string `json:"reason_code,omitempty"`
	// RetryAt is when another read can succeed, when the refusal said.
	RetryAt   *time.Time `json:"retry_at,omitempty"`
	Suggested []string   `json:"suggested,omitempty"`
}

// Failed builds the failure document for err.
func Failed(schema string, err error, suggested ...string) Failure {
	f := Failure{Suggested: Suggest(suggested...)}
	f.Stamp(schema, err)
	return f
}
