package cli

// `forge db query` through the env's forge query component
// (forge.DataAccess.component), when the env has no control plane. The
// component holds the database credentials and enforces the env's policy, so
// forge reads no Secret, opens no port-forward and pre-judges nothing.
//
//	who        a SelfSubjectReview names the caller, who must be one of the
//	           component's declared members
//	token      a TokenRequest for that member's ServiceAccount, for the
//	           component's audience only, ten minutes, held in memory
//	transport  POST to the component through the API server's service proxy,
//	           the token in its own header (the API server keeps
//	           Authorization to itself)
//
// The reply has QueryDatabase's shape and a failure is a Connect error, so the
// result, the JSON document and the exit table are a hosted env's. With a
// control plane, the control plane is the caller of the component and forge
// asks it instead (resolveDBQueryHosted).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	authnv1 "k8s.io/api/authentication/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/pkg/dbquery"
	"github.com/reliant-labs/forge/pkg/queryapi"
	"github.com/reliant-labs/forge/pkg/release"
)

const (
	// dbQueryTransportComponent is the scope's transport name.
	dbQueryTransportComponent = "query-component"
	// queryTokenSeconds is the life of a member's token: the shortest the API
	// server mints.
	queryTokenSeconds = 600
	// maxQueryReplyBytes bounds what is read back: the component caps cells
	// at 4 MiB, and JSON around 10,000 rows adds to it.
	maxQueryReplyBytes = 32 << 20
)

// queryComponentConfig loads the kube config of a context. A seam: a test
// signs in as an identity of its own.
var queryComponentConfig = func(kubeContext string) (*rest.Config, error) {
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		clientcmd.NewDefaultClientConfigLoadingRules(), &clientcmd.ConfigOverrides{CurrentContext: kubeContext}).ClientConfig()
}

// queryComponentOf is where the env's component runs, or nil.
func queryComponentOf(e *KCLEntities) *release.ShapeQueryComponent {
	if e == nil || e.DataAccess == nil {
		return nil
	}
	return e.DataAccess.Component
}

// queryComponentServes reports whether the component is the route of the
// database o asks for, when that is told without picking a workload: the one
// --database names, or any when nothing names a database and the env has no
// hosted one the default workload might mean. A named workload is judged by
// its runtime (resolveDBQueryTransport).
func queryComponentServes(o dbQueryOptions, e *KCLEntities) bool {
	if queryComponentOf(e) == nil {
		return false
	}
	served, hosted := []string{}, false
	for _, d := range e.Databases {
		switch d.Runtime {
		case RuntimeCluster:
			served = append(served, d.Name)
		case RuntimeHosted:
			hosted = true
		}
	}
	for _, x := range e.ExternalDatabases {
		served = append(served, x.Name)
	}
	if o.database != "" {
		return slices.Contains(served, o.database)
	}
	return !o.workloadSet && !hosted && len(served) > 0
}

// resolveDBQueryComponent is the target of a database the env's component
// serves.
func resolveDBQueryComponent(ctx context.Context, o dbQueryOptions, e *KCLEntities, workload string) (dbQueryTarget, error) {
	c := queryComponentOf(e)
	switch {
	case o.addr != "":
		return dbQueryTarget{}, exitCodeError{code: exitWrong, msg: fmt.Sprintf("--addr cannot be used in %s: data_access.component runs its queries and holds the credentials; drop --addr", o.env)}
	case o.allowWritableRole:
		return dbQueryTarget{}, exitCodeError{code: exitWrong, msg: fmt.Sprintf("--allow-writable-role cannot be used in %s: the query component signs in only as a role that cannot write", o.env)}
	}
	if e.ControlPlane != nil {
		return resolveDBQueryHosted(ctx, o, dbQueryScope{Env: o.env, Workload: workload})
	}

	cfg, err := queryComponentConfig(c.Cluster)
	if err != nil {
		return dbQueryTarget{}, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s: kube context %q: %v", o.env, c.Cluster, err)}
	}
	cfg = rest.CopyConfig(cfg)
	cfg.UserAgent = "forge-db-query"
	cfg.Timeout = o.timeout + hostedQueryGrace + hostedTransportMargin
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return dbQueryTarget{}, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s: kube context %q: %v", o.env, c.Cluster, err)}
	}
	var members map[string]QuerySubjectEntity
	if e.QueryComponent != nil {
		members = e.QueryComponent.Members
	}
	member, err := queryMember(ctx, cs, o, members)
	if err != nil {
		return dbQueryTarget{}, err
	}
	// The env the component knows itself by: what a confirmation names and
	// what a token is minted for.
	env := e.Env
	if env == "" {
		env = o.env
	}
	account := queryapi.MemberServiceAccountPrefix + member
	seconds := int64(queryTokenSeconds)
	token, err := cs.CoreV1().ServiceAccounts(c.Namespace).CreateToken(ctx, account, &authnv1.TokenRequest{
		Spec: authnv1.TokenRequestSpec{Audiences: []string{queryapi.Audience(e.Project, env)}, ExpirationSeconds: &seconds},
	}, metav1.CreateOptions{})
	switch {
	case apierrors.IsForbidden(err):
		return dbQueryTarget{}, exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s: you may not sign in as query member %q (a token for ServiceAccount %s/%s): your identity must be the one data_access.component declares for that member, and the env deployed since", o.env, member, c.Namespace, account)}
	case apierrors.IsNotFound(err):
		return dbQueryTarget{}, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s: ServiceAccount %s/%s does not exist: deploy the env (%s env deploy %s)", o.env, c.Namespace, account, Name(), o.env)}
	case err != nil:
		return dbQueryTarget{}, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s: mint a token for %s/%s: %v", o.env, c.Namespace, account, err)}
	}

	call, err := newQueryComponentCall(cfg, c, token.Status.Token)
	if err != nil {
		return dbQueryTarget{}, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s: %v", o.env, err)}
	}
	scope := dbQueryScope{Env: o.env, Transport: dbQueryTransportComponent, Workload: workload, Database: o.database, Policy: dbQueryPolicy(e)}
	return dbQueryTarget{scope: scope, kubeContext: c.Cluster, remote: func(ctx context.Context, sql string) (*dbquery.Result, *dbQueryAudit, string, error) {
		return call.query(ctx, o, sql)
	}}, nil
}

// queryMember is the member the caller queries as: --member, else the one
// whose declared identity the API server says the caller is.
func queryMember(ctx context.Context, cs kubernetes.Interface, o dbQueryOptions, members map[string]QuerySubjectEntity) (string, error) {
	declared := make([]string, 0, len(members))
	for name := range members {
		declared = append(declared, name)
	}
	slices.Sort(declared)
	if len(declared) == 0 {
		return "", exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s: data_access.component declares no members, so nobody may run `%s db query` against it", o.env, Name())}
	}
	if o.member != "" {
		if _, ok := members[o.member]; !ok {
			return "", exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s: %q is not a member of data_access.component (members: %s)", o.env, o.member, strings.Join(declared, ", "))}
		}
		return o.member, nil
	}
	review, err := cs.AuthenticationV1().SelfSubjectReviews().Create(ctx, &authnv1.SelfSubjectReview{}, metav1.CreateOptions{})
	if err != nil {
		return "", exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s: the cluster could not say who you are (%v): pass --member <name> (members: %s)", o.env, err, strings.Join(declared, ", "))}
	}
	user := review.Status.UserInfo
	// A member declared as you by name wins over one declared as a group you
	// are in.
	var byName, byGroup []string
	for _, name := range declared {
		s := members[name]
		switch s.Kind {
		case "User":
			if s.Name == user.Username {
				byName = append(byName, name)
			}
		case "ServiceAccount":
			if user.Username == "system:serviceaccount:"+s.Namespace+":"+s.Name {
				byName = append(byName, name)
			}
		case "Group":
			if slices.Contains(user.Groups, s.Name) {
				byGroup = append(byGroup, name)
			}
		}
	}
	mine := byName
	if len(mine) == 0 {
		mine = byGroup
	}
	switch len(mine) {
	case 1:
		return mine[0], nil
	case 0:
		return "", exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s: you are %q, which is no member of data_access.component (members: %s): declare yourself in the env's KCL and deploy it", o.env, user.Username, strings.Join(declared, ", "))}
	default:
		return "", exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s: you are more than one member (%s): pick one with --member", o.env, strings.Join(mine, ", "))}
	}
}

// queryComponentCall posts to one env's component through the API server.
type queryComponentCall struct {
	client   *http.Client
	url      string
	endpoint string
	token    string
	where    string
}

func newQueryComponentCall(cfg *rest.Config, c *release.ShapeQueryComponent, token string) (*queryComponentCall, error) {
	client, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, fmt.Errorf("kube context %q: %w", c.Cluster, err)
	}
	base, _, err := rest.DefaultServerUrlFor(cfg)
	if err != nil {
		return nil, fmt.Errorf("kube context %q: %w", c.Cluster, err)
	}
	service := fmt.Sprintf("https:%s:%d", c.Service, queryapi.Port)
	return &queryComponentCall{
		client:   client,
		url:      base.JoinPath("api/v1/namespaces", c.Namespace, "services", service, "proxy", queryapi.QueryPath).String(),
		endpoint: base.String(),
		token:    token,
		where:    c.Namespace + "/" + c.Service,
	}, nil
}

// query runs sql and converts the answer as a hosted query's is.
func (q *queryComponentCall) query(ctx context.Context, o dbQueryOptions, sql string) (*dbquery.Result, *dbQueryAudit, string, error) {
	body, err := json.Marshal(queryapi.Request{
		Database: o.database, SQL: sql, MaxRows: o.maxRows, TimeoutMS: o.timeout.Milliseconds(),
		ConfirmEnv: o.confirmEnv, Reason: strings.TrimSpace(o.reason),
	})
	if err != nil {
		return nil, nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, q.url, bytes.NewReader(body))
	if err != nil {
		return nil, nil, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(queryapi.TokenHeader, q.token)
	resp, err := q.client.Do(req)
	if err != nil {
		return nil, nil, "", exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("the query component %s could not be reached: %v", q.where, err)}
	}
	defer func() { _ = resp.Body.Close() }()
	reply, err := io.ReadAll(io.LimitReader(resp.Body, maxQueryReplyBytes))
	if err != nil {
		return nil, nil, "", exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("the query component %s: reading its answer: %v", q.where, err)}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, "", q.failure(o, resp, reply)
	}
	var w wireQueryDatabase
	if err := json.Unmarshal(reply, &w); err != nil {
		return nil, nil, "", exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("the query component's answer is unreadable: %v", err)}
	}
	res, err := resultOfWire(w, o.maxRows)
	if err != nil {
		return nil, nil, "", exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("the query component's answer is unreadable: %v", err)}
	}
	return res, &dbQueryAudit{ID: w.AuditID, SQLSHA256: w.SQLSHA256, Replica: w.Replica}, w.Database, nil
}

// failure reads who refused: the API server (a Status object) or the
// component (a Connect error).
func (q *queryComponentCall) failure(o dbQueryOptions, resp *http.Response, reply []byte) error {
	var status metav1.Status
	if json.Unmarshal(reply, &status) == nil && status.Kind == "Status" {
		if resp.StatusCode == http.StatusForbidden {
			return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s: the cluster does not let you reach the query component %s: %s", o.env, q.where, status.Message)}
		}
		return exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s: the query component %s did not answer (%s): is it deployed and ready? (%s env deploy %s)", o.env, q.where, status.Message, Name(), o.env)}
	}
	var e queryapi.Error
	if json.Unmarshal(reply, &e) != nil || e.Code == "" {
		return exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s: the query component %s answered HTTP %d", o.env, q.where, resp.StatusCode)}
	}
	return dbQueryCloudError(&cloud.Error{
		HTTPStatus: resp.StatusCode, Code: e.Code, Reason: resp.Header.Get(queryapi.ReasonHeader),
		Message: e.Message, Procedure: "forge-query " + queryapi.QueryPath, Endpoint: q.endpoint, Header: resp.Header,
	})
}
