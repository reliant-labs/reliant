package promread

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// recorded serves canned API answers by path, recording each request.
type recorded struct {
	t       *testing.T
	answers map[string]string
	status  int
	header  http.Header
	reqs    []*http.Request
}

func (r *recorded) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	_ = req.ParseForm()
	r.reqs = append(r.reqs, req)
	for k, vs := range r.header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	if r.status != 0 {
		w.WriteHeader(r.status)
		_, _ = w.Write([]byte(`{"status":"error","errorType":"server_error","error":"nope"}`))
		return
	}
	body, ok := r.answers[req.URL.Path]
	if !ok {
		http.NotFound(w, req)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if strings.Contains(body, `"status":"error"`) {
		w.WriteHeader(http.StatusBadRequest)
	}
	_, _ = w.Write([]byte(body))
}

func serve(t *testing.T, r *recorded) *Client {
	t.Helper()
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	c, err := New(Config{URL: srv.URL + "/prom", Token: "s3cret-token", Tenant: "team-a", MaxSeries: 2})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const vectorOf2 = `{"status":"success","data":{"resultType":"vector","result":[
 {"metric":{"service_name":"api"},"value":[1700000000,"12"]},
 {"metric":{"service_name":"web"},"value":[1700000000,"3"]}]}}`

func TestVectorSendsTheCredentialTenantAndQuery(t *testing.T) {
	r := &recorded{t: t, answers: map[string]string{"/prom/api/v1/query": vectorOf2}}
	c := serve(t, r)
	at := time.Unix(1700000000, 0)
	v, err := c.Vector(context.Background(), `sum by (service_name) (up)`, at)
	if err != nil {
		t.Fatal(err)
	}
	if len(v) != 2 || v[0].Metric["service_name"] != "api" || float64(v[0].Value) != 12 {
		t.Fatalf("vector = %v", v)
	}
	req := r.reqs[0]
	if got := req.Header.Get("Authorization"); got != "Bearer s3cret-token" {
		t.Errorf("Authorization = %q", got)
	}
	if got := req.Header.Get("X-Scope-OrgID"); got != "team-a" {
		t.Errorf("X-Scope-OrgID = %q", got)
	}
	if got := req.Form.Get("query"); got != `sum by (service_name) (up)` {
		t.Errorf("query = %q", got)
	}
	if got := req.Form.Get("limit"); got != "3" {
		t.Errorf("limit = %q, want the cap plus one", got)
	}
	if req.Form.Get("timeout") == "" {
		t.Error("the query carries no server-side timeout")
	}
}

func TestOverTheSeriesCapIsAnErrorNotATruncation(t *testing.T) {
	three := strings.Replace(vectorOf2, `]}}`, `,{"metric":{"service_name":"db"},"value":[1700000000,"1"]}]}}`, 1)
	c := serve(t, &recorded{t: t, answers: map[string]string{"/prom/api/v1/query": three}})
	if _, err := c.Vector(context.Background(), "up", time.Now()); !errors.Is(err, ErrTooManySeries) {
		t.Fatalf("err = %v, want ErrTooManySeries", err)
	}
}

func TestStatusesTheCallerActsOn(t *testing.T) {
	for _, c := range []struct {
		status    int
		retry     string
		retryable bool
		after     time.Duration
		says      string
	}{
		{http.StatusTooManyRequests, "30", true, 30 * time.Second, "throttling"},
		{http.StatusServiceUnavailable, "", true, 0, "unavailable"},
		{http.StatusUnauthorized, "", false, 0, "refused the read credential"},
		{http.StatusForbidden, "", false, 0, "refused the read credential"},
	} {
		r := &recorded{t: t, status: c.status, header: http.Header{}}
		if c.retry != "" {
			r.header.Set("Retry-After", c.retry)
		}
		cl := serve(t, r)
		_, err := cl.Vector(context.Background(), "up", time.Now())
		var se *StatusError
		if !errors.As(err, &se) || se.Status != c.status || se.Retryable() != c.retryable || se.RetryAfter != c.after {
			t.Fatalf("%d: err = %#v", c.status, err)
		}
		if !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%d: message %q", c.status, err)
		}
	}
}

func TestAQueryTheServerRefusesIsAQueryError(t *testing.T) {
	c := serve(t, &recorded{t: t, answers: map[string]string{
		"/prom/api/v1/query": `{"status":"error","errorType":"bad_data","error":"parse error at char 3"}`,
	}})
	_, err := c.Vector(context.Background(), "up{", time.Now())
	var qe *QueryError
	if !errors.As(err, &qe) || qe.Type != "bad_data" || !strings.Contains(err.Error(), "parse error") {
		t.Fatalf("err = %#v", err)
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Error("the error carries the token")
	}
}

func TestResultTypesAreChecked(t *testing.T) {
	matrix := `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"a":"x"},"values":[[1700000000,"1"],[1700000015,"0"]]}]}}`
	scalar := `{"status":"success","data":{"resultType":"scalar","result":[1700000000,"4"]}}`
	c := serve(t, &recorded{t: t, answers: map[string]string{"/prom/api/v1/query": matrix}})
	m, err := c.Matrix(context.Background(), "x[1m]", time.Now())
	if err != nil || len(m) != 1 || len(m[0].Values) != 2 {
		t.Fatalf("matrix = %v, %v", m, err)
	}
	if _, err := c.Vector(context.Background(), "x[1m]", time.Now()); err == nil {
		t.Error("a matrix answered as a vector")
	}
	c = serve(t, &recorded{t: t, answers: map[string]string{"/prom/api/v1/query": scalar}})
	v, err := c.Vector(context.Background(), "scalar(1)", time.Now())
	if err != nil || len(v) != 1 || float64(v[0].Value) != 4 {
		t.Fatalf("scalar = %v, %v", v, err)
	}
}

func TestMetricNamesAndVersion(t *testing.T) {
	r := &recorded{t: t, answers: map[string]string{
		"/prom/api/v1/label/__name__/values": `{"status":"success","data":["vllm:e2e_request_latency_seconds_count","vllm:kv_cache_usage_perc"]}`,
		"/prom/api/v1/status/buildinfo":      `{"status":"success","data":{"version":"3.5.0","revision":"x","branch":"","buildUser":"","buildDate":"","goVersion":"go1.24"}}`,
	}}
	c := serve(t, r)
	names, err := c.MetricNames(context.Background(), []string{`{__name__=~"vllm:.*"}`}, time.Now().Add(-time.Hour), time.Now())
	if err != nil || len(names) != 2 || names[1] != "vllm:kv_cache_usage_perc" {
		t.Fatalf("names = %v, %v", names, err)
	}
	if got := r.reqs[0].Form["match[]"]; len(got) != 1 || got[0] != `{__name__=~"vllm:.*"}` {
		t.Errorf("match[] = %v", got)
	}
	if v := c.Version(context.Background()); v != "3.5.0" {
		t.Errorf("Version = %q", v)
	}
	if _, err := c.LabelValues(context.Background(), "a b", nil, time.Now(), time.Now()); err == nil {
		t.Error("a label that is not a label name was asked for")
	}
}

func TestNewRefusesAURLThatCarriesACredential(t *testing.T) {
	for _, u := range []string{"https://user:pw@prom.example.com", "https://prom.example.com/?token=x", "prom.example.com", "ftp://prom.example.com"} {
		if _, err := New(Config{URL: u}); err == nil {
			t.Errorf("New(%q) accepted", u)
		} else if strings.Contains(err.Error(), "pw") || strings.Contains(err.Error(), "token=x") {
			t.Errorf("New(%q) error echoes the credential: %v", u, err)
		}
	}
	c, err := New(Config{URL: "https://prom.example.com:9090/api/prom"})
	if err != nil || c.Host() != "prom.example.com:9090" {
		t.Fatalf("New = %v, %v", c, err)
	}
}

func TestUnreachableNamesTheHostOnly(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	c, err := New(Config{URL: url, Token: "s3cret-token", Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Vector(context.Background(), `up{a="x"}`, time.Now())
	if err == nil || !strings.Contains(err.Error(), c.Host()) || strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "query=") {
		t.Fatalf("err = %v", err)
	}
}

// A redirect is refused before it is sent, so the credential and tenant the
// transport stamps on every request never reach another host, nor a plain
// http URL an https server points at.
func TestRedirectsAreRefusedWithTheCredential(t *testing.T) {
	for _, tc := range []struct {
		name string
		tls  bool
	}{{"cross-host", false}, {"https to http", true}} {
		t.Run(tc.name, func(t *testing.T) {
			other := &recorded{t: t, answers: map[string]string{"/api/v1/query": vectorOf2}}
			target := httptest.NewServer(other)
			t.Cleanup(target.Close)
			redirect := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				http.Redirect(w, req, target.URL+req.URL.RequestURI(), http.StatusTemporaryRedirect)
			})
			var src *httptest.Server
			if tc.tls {
				src = httptest.NewTLSServer(redirect)
			} else {
				src = httptest.NewServer(redirect)
			}
			t.Cleanup(src.Close)
			c, err := New(Config{URL: src.URL, Token: "s3cret-token", Tenant: "team-a", Transport: src.Client().Transport})
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.Vector(context.Background(), "up", time.Unix(1700000000, 0))
			if !errors.Is(err, ErrRedirect) {
				t.Fatalf("err = %v, want ErrRedirect", err)
			}
			if len(other.reqs) != 0 {
				t.Fatalf("the redirect target got %d request(s), Authorization %q", len(other.reqs), other.reqs[0].Header.Get("Authorization"))
			}
			if strings.Contains(err.Error(), "s3cret-token") {
				t.Fatalf("the error carries the token: %v", err)
			}
		})
	}
}
