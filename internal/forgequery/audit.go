package forgequery

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"sync"
	"time"
)

// AuditSchema names the shape of an audit line.
const AuditSchema = "forge.query.audit/v1"

// The phases of an audit line.
const (
	phaseStart   = "start"
	phaseEnd     = "end"
	phaseRefused = "refused"
)

// auditRecord is one audit line. A query writes a start line before anything
// is run and an end line with its outcome; a request refused before that
// writes one "refused" line.
type auditRecord struct {
	Schema  string    `json:"schema"`
	Phase   string    `json:"phase"`
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Project string    `json:"project"`
	Env     string    `json:"env"`
	// Caller is the authenticated identity. Member and MemberSubject say who
	// that ServiceAccount stands for, and CredentialID is the token's id in
	// the cluster's audit log, which names who minted it.
	Caller        string  `json:"caller"`
	Member        string  `json:"member,omitempty"`
	MemberSubject *Member `json:"member_subject,omitempty"`
	CredentialID  string  `json:"credential_id,omitempty"`
	OnBehalfOf    string  `json:"on_behalf_of,omitempty"`
	Database      string  `json:"database,omitempty"`
	Reason        string  `json:"reason,omitempty"`
	SQL           string  `json:"sql,omitempty"`
	SQLSHA256     string  `json:"sql_sha256,omitempty"`
	// Outcome is "ok" or why not: a dbquery kind, or a refusal's reason.
	Outcome    string `json:"outcome,omitempty"`
	Error      string `json:"error,omitempty"`
	RowCount   int    `json:"row_count,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
}

// auditLog writes audit lines, one Write each so concurrent queries cannot
// interleave.
type auditLog struct {
	mu sync.Mutex
	w  io.Writer
}

func (a *auditLog) write(r auditRecord) error {
	r.Schema = AuditSchema
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	_, err = a.w.Write(append(line, '\n'))
	return err
}

// newAuditID is random, so no two components' ids collide.
func newAuditID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "dbq_" + hex.EncodeToString(b[:])
}
