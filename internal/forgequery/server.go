package forgequery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"k8s.io/client-go/kubernetes"

	"github.com/reliant-labs/forge/pkg/dbquery"
	"github.com/reliant-labs/forge/pkg/queryapi"
	"github.com/reliant-labs/forge/pkg/release"
)

const (
	// maxReasonLen and maxOnBehalfOfLen bound what a caller writes into the
	// audit log; maxBodyBytes a request, over dbquery.MaxSQLBytes with JSON
	// escaping.
	maxReasonLen     = 500
	maxOnBehalfOfLen = 320
	maxBodyBytes     = 128 << 10
	// maxInFlight bounds the requests being handled at once, unauthenticated
	// ones included, so a flood cannot pile up reviews and connections. It is
	// over ReadOnlyRoleConnectionLimit, so the database refuses first.
	maxInFlight = 32
	// reviewTimeout bounds the two calls to the API server, connectTimeout
	// the dial and sign-in.
	reviewTimeout  = 10 * time.Second
	connectTimeout = 10 * time.Second
)

// Options are what [New] serves from.
type Options struct {
	Config Config
	// Kube creates TokenReviews and SubjectAccessReviews, and nothing else.
	Kube kubernetes.Interface
	// Namespace is the component's own: the one the RBAC rules are in.
	Namespace string
	// Audit receives the audit lines. A line that cannot be written stops the
	// query it records.
	Audit io.Writer
	Log   *slog.Logger
}

type server struct {
	cfg       Config
	kube      kubernetes.Interface
	namespace string
	audit     *auditLog
	log       *slog.Logger
	callers   callers
	inFlight  chan struct{}
}

// New returns the component's HTTP handler.
func New(o Options) (http.Handler, error) {
	if err := o.Config.validate(); err != nil {
		return nil, fmt.Errorf("forge-query configuration: %w", err)
	}
	if o.Kube == nil || o.Namespace == "" || o.Audit == nil {
		return nil, errors.New("forge-query needs a Kubernetes client, its namespace and an audit writer")
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	s := &server{
		cfg: o.Config, kube: o.Kube, namespace: o.Namespace,
		audit: &auditLog{w: o.Audit}, log: o.Log, inFlight: make(chan struct{}, maxInFlight),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+queryapi.HealthPath, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	mux.HandleFunc("GET "+queryapi.DatabasesPath, s.limited(s.databases))
	mux.HandleFunc("POST "+queryapi.QueryPath, s.limited(s.query))
	return mux, nil
}

// failure is a request that returns no rows.
type failure struct {
	status int
	// code is the Connect code's wire name.
	code, reason, message string
	retryAfter            time.Duration
}

func (f *failure) Error() string { return f.message }

func fail(status int, code, reason, message string) *failure {
	return &failure{status: status, code: code, reason: reason, message: message}
}

func invalid(reason, message string) *failure {
	return fail(http.StatusBadRequest, "invalid_argument", reason, message)
}

func denied(reason, message string) *failure {
	return fail(http.StatusForbidden, "permission_denied", reason, message)
}

func precondition(reason, message string) *failure {
	return fail(http.StatusBadRequest, "failed_precondition", reason, message)
}

func unavailable(reason, message string) *failure {
	return fail(http.StatusServiceUnavailable, "unavailable", reason, message)
}

func exhausted(reason, message string, wait time.Duration) *failure {
	f := fail(http.StatusTooManyRequests, "resource_exhausted", reason, message)
	f.retryAfter = wait
	return f
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeFailure(w http.ResponseWriter, f *failure) {
	if f.reason != "" {
		w.Header().Set(queryapi.ReasonHeader, f.reason)
	}
	if f.retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(f.retryAfter.Seconds())))))
	}
	writeJSON(w, f.status, queryapi.Error{Code: f.code, Message: f.message})
}

func (s *server) limited(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		select {
		case s.inFlight <- struct{}{}:
			defer func() { <-s.inFlight }()
			h(w, r)
		default:
			writeFailure(w, exhausted("rate_limited", "forge-query is handling too many requests; retry shortly", time.Second))
		}
	}
}

// identify authenticates the request's token.
func (s *server) identify(ctx context.Context, r *http.Request) (identity, *failure) {
	token := strings.TrimSpace(r.Header.Get(queryapi.TokenHeader))
	if token == "" {
		return identity{}, fail(http.StatusUnauthorized, "unauthenticated", "token_missing",
			"send a ServiceAccount token in "+queryapi.TokenHeader)
	}
	ctx, cancel := context.WithTimeout(ctx, reviewTimeout)
	defer cancel()
	who, err := authenticate(ctx, s.kube, token, queryapi.Audience(s.cfg.Project, s.cfg.Env))
	switch {
	case errors.Is(err, errUnauthenticated):
		return identity{}, fail(http.StatusUnauthorized, "unauthenticated", "token_refused",
			"the token was not accepted: it must be a ServiceAccount token for audience "+queryapi.Audience(s.cfg.Project, s.cfg.Env))
	case err != nil:
		s.log.Error("token review failed", "error", err)
		return identity{}, unavailable("review_failed", "forge-query could not check the token with the API server")
	}
	return who, nil
}

// require refuses a caller RBAC does not let verb the env.
func (s *server) require(ctx context.Context, who identity, verb string) *failure {
	ctx, cancel := context.WithTimeout(ctx, reviewTimeout)
	defer cancel()
	ok, err := authorize(ctx, s.kube, who, verb, s.namespace, s.cfg.Env)
	if err != nil {
		s.log.Error("access review failed", "error", err)
		return unavailable("review_failed", "forge-query could not check access with the API server")
	}
	if !ok {
		return denied("not_allowed", fmt.Sprintf("%s may not %s %s.%s %q in namespace %s",
			who.user.Username, verb, queryapi.Resource, queryapi.APIGroup, s.cfg.Env, s.namespace))
	}
	return nil
}

func (s *server) databases(w http.ResponseWriter, r *http.Request) {
	who, f := s.identify(r.Context(), r)
	if f == nil {
		f = s.require(r.Context(), who, queryapi.VerbQuery)
	}
	if f != nil {
		writeFailure(w, f)
		return
	}
	out := queryapi.Databases{Project: s.cfg.Project, Env: s.cfg.Env, Policy: s.cfg.Policy, Databases: []queryapi.Database{}}
	for _, d := range s.cfg.Databases {
		out.Databases = append(out.Databases, queryapi.Database{Name: d.Name})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) query(w http.ResponseWriter, r *http.Request) {
	who, f := s.identify(r.Context(), r)
	if f != nil {
		// Nothing an unauthenticated request says is worth recording.
		writeFailure(w, f)
		return
	}
	var req queryapi.Request
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&req); err != nil {
		writeFailure(w, invalid("bad_request", "the request body is not a query: "+err.Error()))
		return
	}
	req.Reason = strings.TrimSpace(req.Reason)
	rec := s.record(who, req)

	database, release, f := s.admit(r.Context(), who, req)
	if f != nil {
		rec.Phase, rec.At, rec.Outcome, rec.Error = phaseRefused, time.Now().UTC(), f.reason, f.message
		if err := s.audit.write(rec); err != nil {
			s.log.Error("audit line not written", "error", err)
		}
		writeFailure(w, f)
		return
	}
	defer release()
	rec.Database = database.Name

	res, f := s.run(r.Context(), database, req, rec)
	if f != nil {
		writeFailure(w, f)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// record is the audit record of req, before its phase.
func (s *server) record(who identity, req queryapi.Request) auditRecord {
	sum := sha256.Sum256([]byte(req.SQL))
	rec := auditRecord{
		ID: newAuditID(), Project: s.cfg.Project, Env: s.cfg.Env,
		Caller: who.user.Username, CredentialID: who.credentialID(),
		OnBehalfOf: clip(req.OnBehalfOf, maxOnBehalfOfLen), Database: clip(req.Database, maxOnBehalfOfLen),
		Reason: clip(req.Reason, maxReasonLen), SQL: clip(req.SQL, dbquery.MaxSQLBytes), SQLSHA256: hex.EncodeToString(sum[:]),
	}
	if name, m, ok := memberOf(s.cfg, s.namespace, who.user.Username); ok {
		rec.Member, rec.MemberSubject = name, &m
	}
	return rec
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// admit applies, in order, who may ask, the env's policy, which database and
// the caller's budget, each refusing before the next costs anything.
func (s *server) admit(ctx context.Context, who identity, req queryapi.Request) (Database, func(), *failure) {
	if f := s.require(ctx, who, queryapi.VerbQuery); f != nil {
		return Database{}, nil, f
	}
	key := who.user.Username
	if req.OnBehalfOf != "" {
		if f := s.require(ctx, who, queryapi.VerbOnBehalf); f != nil {
			return Database{}, nil, f
		}
		if len(req.OnBehalfOf) > maxOnBehalfOfLen {
			return Database{}, nil, invalid("bad_request", "on_behalf_of is too long")
		}
		// The person's budget, not the control plane's: one of them running
		// a query must not stop the next.
		key += "\x00" + req.OnBehalfOf
	}
	if utf8.RuneCountInString(req.Reason) > maxReasonLen {
		return Database{}, nil, invalid("bad_request", fmt.Sprintf("the reason is longer than %d characters", maxReasonLen))
	}
	switch release.DBQueryPolicy(s.cfg.Policy) {
	case release.DBQueryOpen:
	case release.DBQueryAudited:
		if req.ConfirmEnv != s.cfg.Env || req.Reason == "" {
			return Database{}, nil, precondition("confirmation_required", fmt.Sprintf(
				"%s is audited: a query must confirm the env and say why, with --confirm-env %s and --reason \"<why>\"", s.cfg.Env, s.cfg.Env))
		}
	default:
		return Database{}, nil, denied("policy_deny", s.cfg.Env+" refuses database queries (data_access db_query = deny)")
	}
	database, f := s.database(req.Database)
	if f != nil {
		return Database{}, nil, f
	}
	release, wait, reason := s.callers.admit(key, time.Now())
	switch reason {
	case "query_in_flight":
		return Database{}, nil, exhausted(reason, "a query from you is already running; wait for it to finish", wait)
	case "rate_limited":
		return Database{}, nil, exhausted(reason, fmt.Sprintf("too many queries from you; retry in %s", wait.Round(time.Second)), wait)
	}
	return database, release, nil
}

// database picks the one named, or the only one.
func (s *server) database(name string) (Database, *failure) {
	var names []string
	for _, d := range s.cfg.Databases {
		if d.Name == name || (name == "" && len(s.cfg.Databases) == 1) {
			return d, nil
		}
		names = append(names, d.Name)
	}
	slices.Sort(names)
	switch {
	case len(names) == 0:
		return Database{}, precondition("no_database", "forge-query serves no database in "+s.cfg.Env)
	case name == "":
		return Database{}, invalid("database_required", "this env has several databases ("+strings.Join(names, ", ")+"); name one")
	default:
		return Database{}, invalid("unknown_database", fmt.Sprintf("no database %q; forge-query serves %s", name, strings.Join(names, ", ")))
	}
}

// run records the start, runs the query as a role that cannot write, and
// records the end. Rows are returned only when both lines were written.
func (s *server) run(ctx context.Context, d Database, req queryapi.Request, rec auditRecord) (*queryapi.Response, *failure) {
	started := time.Now()
	rec.Phase, rec.At = phaseStart, started.UTC()
	if err := s.audit.write(rec); err != nil {
		s.log.Error("audit line not written; the query was not run", "audit_id", rec.ID, "error", err)
		return nil, unavailable(string(dbquery.KindAudit), "the query could not be recorded, so it was not run")
	}
	res, outcome, detail, f := s.execute(ctx, d, req, rec.ID)

	// The end line repeats who and what, so either line stands on its own,
	// except the statement, which the start line holds.
	rec.Phase, rec.At, rec.SQL = phaseEnd, time.Now().UTC(), ""
	rec.Outcome, rec.Error = outcome, detail
	rec.DurationMS = time.Since(started).Milliseconds()
	if res != nil {
		rec.RowCount = res.RowCount
	}
	if err := s.audit.write(rec); err != nil {
		s.log.Error("audit line not written; the result is withheld", "audit_id", rec.ID, "error", err)
		if f == nil {
			return nil, unavailable(string(dbquery.KindAudit), "the query could not be recorded, so its result was withheld")
		}
	}
	if f != nil {
		return nil, f
	}
	out, err := responseOf(res)
	if err != nil {
		s.log.Error("result not encodable", "audit_id", rec.ID, "error", err)
		return nil, fail(http.StatusInternalServerError, "internal", "", "the result could not be encoded")
	}
	sum := sha256.Sum256([]byte(req.SQL))
	out.AuditID, out.SQLSHA256, out.Database, out.Replica = rec.ID, hex.EncodeToString(sum[:]), d.Name, d.Replica
	return out, nil
}

// execute runs the statement. outcome and detail are the end line's.
func (s *server) execute(ctx context.Context, d Database, req queryapi.Request, id string) (res *dbquery.Result, outcome, detail string, f *failure) {
	cctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	conn, err := connect(cctx, d, queryapi.ServiceName+" "+id)
	if errors.Is(err, errCredentialMissing) {
		return nil, "credential_missing", err.Error(), precondition("credential_missing",
			"the credential of database "+d.Name+" is not mounted yet: its Secret does not exist, or holds no password")
	}
	if err != nil {
		s.log.Error("connect failed", "audit_id", id, "database", d.Name, "error", err)
		return nil, string(dbquery.KindUnavailable), err.Error(), unavailable(string(dbquery.KindUnavailable),
			fmt.Sprintf("the database is unreachable: forge-query could not connect to %s:%d as %s", d.Host, d.Port, d.Username))
	}
	defer func() {
		closeCtx, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer done()
		_ = conn.Close(closeCtx)
	}()

	// No override: a role that can do more than read is never used, however
	// it was declared.
	role, err := dbquery.InspectRole(ctx, conn)
	if err != nil {
		return nil, string(dbquery.KindUnavailable), err.Error(), unavailable(string(dbquery.KindUnavailable),
			"forge-query could not tell whether role "+d.Username+" can write, so it did not query as it")
	}
	if role.Writable() {
		msg := fmt.Sprintf("database %s is declared with role %s, which can do more than read (%s): forge-query signs in only as a read-only role",
			d.Name, role.Name, strings.Join(role.Writes, "; "))
		return nil, "writable_role", msg, precondition("writable_role", msg)
	}

	res, err = dbquery.Run(ctx, conn, req.SQL, dbquery.Options{
		MaxRows: req.MaxRows, Timeout: time.Duration(req.TimeoutMS) * time.Millisecond,
	})
	if err != nil {
		de := dbquery.Classify(err)
		return nil, string(de.Kind), de.Message, queryFailure(de)
	}
	return res, "ok", "", nil
}

// queryFailure maps a dbquery failure as the control plane does, so the CLI
// reads both the same way.
func queryFailure(e *dbquery.Error) *failure {
	reason := e.Reason
	if reason == "" {
		reason = string(e.Kind)
	}
	switch e.Kind {
	case dbquery.KindRefused, dbquery.KindReadOnly, dbquery.KindSQL:
		return invalid(reason, e.Message)
	case dbquery.KindPermission:
		return denied(reason, e.Message)
	case dbquery.KindTimeout:
		return fail(http.StatusGatewayTimeout, "deadline_exceeded", reason, e.Message)
	case dbquery.KindCanceled:
		return fail(499, "canceled", reason, e.Message)
	default:
		return unavailable(reason, e.Message)
	}
}

func responseOf(res *dbquery.Result) (*queryapi.Response, error) {
	out := &queryapi.Response{
		Columns: make([]queryapi.Column, len(res.Columns)), Rows: make([]queryapi.Row, len(res.Rows)),
		RowCount: res.RowCount, Truncated: res.Truncated, DurationMS: res.DurationMS,
	}
	for i, c := range res.Columns {
		out.Columns[i] = queryapi.Column{Name: c.Name, PGType: c.PGType}
	}
	for i, row := range res.Rows {
		out.Rows[i].Values = make([]json.RawMessage, len(row))
		for j, cell := range row {
			b, err := json.Marshal(cell)
			if err != nil {
				return nil, err
			}
			out.Rows[i].Values[j] = b
		}
		if i < len(res.TruncatedCells) && len(res.TruncatedCells[i]) > 0 {
			out.Rows[i].TruncatedCells = res.TruncatedCells[i]
		}
	}
	return out, nil
}
