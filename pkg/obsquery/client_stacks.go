package obsquery

// Symbolicated grouping of a mobile app's issues (forge.ClientApp).
//
// A release build of an app reports stacks of addresses (iOS), renamed
// classes (Android) or minified positions (React Native), so the server
// fingerprint groups its crashes by exception type and message alone: every
// Swift trap of an app is one EXC_BREAKPOINT issue. Once the build's debug
// files are filed (`forge obs client-symbols upload`), pkg/symbolicate reads
// those stacks as source frames and fingerprints them by crash site (csfp1).
//
// The grouping stays in the database. ClientIssueStacks reads the distinct
// stacks of the apps' issue records, keyed by (service, build, stack hash)
// (ClientStackKeySQL); the caller symbolicates each once, and a ClientRekey
// maps the keys whose stacks resolved to their csfp1 fingerprint. Every issue
// statement then groups by IssueFingerprintSQL: the csfp1 of a re-keyed
// record, the server fingerprint of every other. So counts, affected users,
// versions and co-occurrence stay exact, computed by the same statements.
//
// What is never re-keyed: a record that names its own group (error.group,
// author intent, as in sfp), a record with no stack, and a stack no debug file
// resolves. Uploading symbols therefore only SPLITS what the unsymbolicated
// grouping lumped; a stack it cannot read keeps its issue.

import (
	"sort"
	"strconv"
	"strings"
)

// ClientStackBuildSQL selects the build whose stack was captured. Android
// reports a previous process's exit after restarting, possibly after an update.
const ClientStackBuildSQL = `if(LogAttributes['` + AttrKeyAppExitBuild + `'] != '', LogAttributes['` + AttrKeyAppExitBuild + `'], ` + ClientBuildSQL + `)`

// ClientStackKeySQL keys a record's stack for re-keying: service, build and a
// hash of the stack, US-separated; ” for a record that names its own group
// or carries no stack, which is never re-keyed.
const ClientStackKeySQL = `if(LogAttributes['` + LogKeyErrorGroup + `'] = '' AND LogAttributes['` + LogKeyExceptionStacktrace + `'] != '', ` +
	`concat(ServiceName, '\x1f', ` + ClientStackBuildSQL + `, '\x1f', lower(hex(cityHash64(LogAttributes['` + LogKeyExceptionStacktrace + `'])))), '')`

// ClientStackKey is the Go spelling of a ClientStackKeySQL value.
func ClientStackKey(service, build, hash string) string {
	return service + "\x1f" + build + "\x1f" + hash
}

// ClientRekey maps stack keys (ClientStackKeySQL) to the csfp1 fingerprint
// their symbolicated stacks group by. The zero value re-keys nothing.
type ClientRekey map[string]string

// Symbolicated reports whether fp is a fingerprint the rekey assigns.
func (r ClientRekey) Symbolicated(fp string) bool {
	for _, v := range r {
		if v == fp {
			return true
		}
	}
	return false
}

// fingerprint is the grouping key of an issue record under b's rekey.
func (b *builder) fingerprint() string {
	if len(b.rekey) == 0 {
		return ServerFingerprintSQL
	}
	keys := make([]string, 0, len(b.rekey))
	for k := range b.rekey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	vals := make([]string, len(keys))
	for i, k := range keys {
		vals[i] = b.rekey[k]
	}
	return "transform(" + ClientStackKeySQL + ", " + b.strArray(keys) + ", " + b.strArray(vals) + ", " + ServerFingerprintSQL + ")"
}

// IssueFingerprintSQL is the grouping key of an issue record under rekey:
// ServerFingerprintSQL when it re-keys nothing.
func IssueFingerprintSQL(rekey ClientRekey) (string, map[string]string) {
	b := &builder{params: map[string]string{}, rekey: rekey}
	return b.fingerprint(), b.params
}

// Limits of ClientIssueStacks.
const (
	// MaxClientStacks is how many distinct stacks one read symbolicates, most
	// frequent first; the rest keep their server grouping.
	MaxClientStacks = 200
	// MaxClientStackBytes caps one stack as read: a MetricKit call stack
	// tree of a deep crash runs to tens of KiB. A longer one is cut, and a cut
	// MetricKit tree (JSON) does not parse, so its issue keeps its grouping.
	MaxClientStackBytes = 128 << 10
)

// ClientIssueStacks reads the distinct stacks of the issue records of the
// apps in Services, most frequent first.
type ClientIssueStacks struct {
	Scope Scope
	// Services are the apps' service names; none reads nothing.
	Services []string
	Limit    int
}

// ClientIssueStackColumns names the select list, in order.
var ClientIssueStackColumns = []string{"service", "build", "hash", "stack", "exception_type", "fingerprint", "events", "last_seen"}

// Compile builds the statement. Columns: ClientIssueStackColumns. The
// fingerprint is the server one of the stack's newest record: the issue the
// stack groups under while it is not re-keyed.
func (q ClientIssueStacks) Compile() (Stmt, error) {
	if err := q.Scope.validate(MaxRangeIssues); err != nil {
		return Stmt{}, err
	}
	if len(q.Services) == 0 {
		return Stmt{}, invalid("name the apps whose stacks to read")
	}
	if q.Limit <= 0 || q.Limit > MaxClientStacks {
		return Stmt{}, invalid("stacks must be 1-%d", MaxClientStacks)
	}
	b := newBuilder(q.Scope)
	conds, err := b.issueConds(q.Scope, "", "", "")
	if err != nil {
		return Stmt{}, err
	}
	conds = append(conds, "has("+b.strArray(q.Services)+", ServiceName)",
		"LogAttributes['"+LogKeyErrorGroup+"'] = ''", "LogAttributes['"+LogKeyExceptionStacktrace+"'] != ''")
	return b.stmt("SELECT ServiceName AS service, " + ClientStackBuildSQL + " AS build,\n" +
		"       lower(hex(cityHash64(LogAttributes['" + LogKeyExceptionStacktrace + "']))) AS hash,\n" +
		"       any(substring(LogAttributes['" + LogKeyExceptionStacktrace + "'], 1, " + strconv.Itoa(MaxClientStackBytes) + ")) AS stack,\n" +
		"       argMax(LogAttributes['" + LogKeyExceptionType + "'], Timestamp) AS exception_type,\n" +
		"       argMax(" + ServerFingerprintSQL + ", Timestamp) AS fingerprint,\n" +
		"       count() AS events, max(Timestamp) AS last_seen\n" +
		"FROM " + b.issueRecords(q.Scope) + "\n" + where(conds) + "\n" +
		"GROUP BY service, build, hash\n" +
		"ORDER BY events DESC, last_seen DESC, hash\n" +
		"LIMIT " + strconv.Itoa(q.Limit+1)), nil
}

// LocalSymbolicatedIssuePrefix starts the id of a query-time issue grouped by
// symbolicated frames: "csfp1-<fingerprint>".
const LocalSymbolicatedIssuePrefix = "csfp1-"

// LocalSymbolicatedIssueID is the id of a query-time csfp1 issue.
func LocalSymbolicatedIssueID(fingerprint string) string {
	return LocalSymbolicatedIssuePrefix + fingerprint
}

// IsLocalIssueID reports whether id names a query-time issue, of either
// grouping.
func IsLocalIssueID(id string) bool {
	return strings.HasPrefix(id, LocalIssuePrefix) || strings.HasPrefix(id, LocalSymbolicatedIssuePrefix)
}
