package openbao

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// SC7 prod adoption (session SC7P). The converge Job treated one dropped
// connection as fatal, and its failure message quoted whatever the PREVIOUS
// call had left in the response buffer (in practice the login response, which
// carries a client token). These tests run the real embedded converge.sh
// (widen phase, JWT login) against a TLS store that misbehaves on one path.

const retryTestToken = "s.client-token-that-must-never-be-quoted"

// flakyStore serves a store that is healthy except for one behavior: requests
// whose "METHOD path" is in drop are closed without a reply for the first
// dropFor[key] times, requests in upgradeFor answer the 400 of a kv mount that
// is still upgrading that many times, requests in unready answer the statuses
// listed for them, one each, and requests in forbid answer 403. The first
// uninitialised health checks say so; what comes after them is unready's.
type flakyStore struct {
	mu      sync.Mutex
	seen    []string
	dropFor map[string]int
	forbid  map[string]bool
	mounts  string

	upgradeFor map[string]int
	unready    map[string][]int

	uninitialised int
}

func (f *flakyStore) count(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, s := range f.seen {
		if s == key {
			n++
		}
	}
	return n
}

func (f *flakyStore) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	key := req.Method + " " + req.URL.Path
	f.mu.Lock()
	f.seen = append(f.seen, key)
	drop := f.dropFor[key] > 0
	if drop {
		f.dropFor[key]--
	}
	forbid := f.forbid[key]
	upgrading := f.upgradeFor[key] > 0
	if upgrading {
		f.upgradeFor[key]--
	}
	mounts := f.mounts
	status := 0
	fresh := key == "GET /v1/sys/health" && f.uninitialised > 0
	if fresh {
		f.uninitialised--
	} else if s := f.unready[key]; len(s) > 0 {
		status, f.unready[key] = s[0], s[1:]
	}
	f.mu.Unlock()

	if drop {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
		return
	}
	if fresh {
		_, _ = w.Write([]byte(`{"initialized":false,"sealed":true,"standby":true}`))
		return
	}
	if status != 0 {
		http.Error(w, `{"errors":["local node not active but active cluster node not found"]}`, status)
		return
	}
	if upgrading {
		http.Error(w, `{"errors":["Upgrading from non-versioned to versioned data. This backend will be unavailable for a brief period and will resume service shortly."]}`, http.StatusBadRequest)
		return
	}
	if forbid {
		http.Error(w, `{"errors":["permission denied"]}`, http.StatusForbidden)
		return
	}
	switch key {
	case "GET /v1/sys/health":
		_, _ = w.Write([]byte(`{"initialized":true,"sealed":false,"standby":false}`))
	case "POST /v1/auth/jwt-self/login":
		_, _ = w.Write([]byte(`{"auth":{"client_token":"` + retryTestToken + `"}}`))
	case "GET /v1/auth/token/lookup-self":
		_, _ = w.Write([]byte(`{"data":{}}`))
	case "GET /v1/sys/mounts":
		_, _ = w.Write([]byte(mounts))
	case "GET /v1/sys/auth":
		_, _ = w.Write([]byte(`{}`))
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func runAgainst(t *testing.T, store *flakyStore, extraEnv ...string) widenRun {
	t.Helper()
	srv := httptest.NewTLSServer(store)
	t.Cleanup(srv.Close)
	ca := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o644); err != nil {
		t.Fatal(err)
	}
	return runWiden(t, srv.URL, ca, append([]string{"OPENBAO_RETRY_BASE_SECONDS=0"}, extraEnv...)...)
}

// A dropped connection on a call is retried, and the run still succeeds.
//
// Mutation that fails it: remove the retry loop from api() in converge.sh.
func TestConverge_RetriesADroppedConnection(t *testing.T) {
	testkit.Slow(t, "execs curl and bash")
	store := &flakyStore{
		mounts:  `{"secret/":{}}`,
		dropFor: map[string]int{"POST /v1/auth/jwt-self/login": 2, "POST /v1/secret/config": 2},
	}
	got := runAgainst(t, store)
	if got.code != 0 {
		t.Fatalf("a transient connection drop must not fail the Job, exit %d:\n%s", got.code, got.out)
	}
	if n := store.count("POST /v1/auth/jwt-self/login"); n != 3 {
		t.Errorf("login should have been attempted 3 times (2 dropped, 1 served), got %d", n)
	}
	if n := store.count("POST /v1/secret/config"); n != 3 {
		t.Errorf("the kv config write should have been attempted 3 times, got %d", n)
	}
	if !strings.Contains(got.out, "retry 1/6") {
		t.Errorf("a retry must be logged:\n%s", got.out)
	}
}

// A kv mount that was just enabled upgrades to v2 before it takes its config,
// and answers 400 meanwhile. The Job waits for it, but not for ever.
//
// Mutation that fails it: write the config with must() in ensure_kv.
func TestConverge_WaitsForANewKVMountToUpgrade(t *testing.T) {
	testkit.Slow(t, "execs curl and bash")
	const config = "POST /v1/secret/config"
	store := &flakyStore{mounts: `{}`, upgradeFor: map[string]int{config: 2}}
	got := runAgainst(t, store)
	if got.code != 0 {
		t.Fatalf("a kv mount that is still upgrading must not fail the Job, exit %d:\n%s", got.code, got.out)
	}
	if n := store.count(config); n != 3 {
		t.Errorf("the kv config write should have been attempted 3 times (2 while upgrading), got %d", n)
	}
	if n := store.count("POST /v1/sys/mounts/secret"); n != 1 {
		t.Errorf("the mount must be enabled once, got %d", n)
	}

	stuck := &flakyStore{mounts: `{}`, upgradeFor: map[string]int{config: 100}}
	got = runAgainst(t, stuck)
	if got.code != 1 || !strings.Contains(got.out, "answered 400") {
		t.Fatalf("a mount that never finishes upgrading must fail the Job with its answer, exit %d:\n%s", got.code, got.out)
	}
	if n := stuck.count(config); n != 7 {
		t.Errorf("the wait is bounded by the retries (6), the store saw %d attempts", n)
	}
}

// A real API error is the store's answer: one attempt, then fail, quoting that
// answer.
//
// Mutation that fails it: retry on any non-2xx.
func TestConverge_FailsFastOnAnAPIError(t *testing.T) {
	testkit.Slow(t, "execs curl and bash")
	store := &flakyStore{forbid: map[string]bool{"GET /v1/sys/mounts": true}}
	got := runAgainst(t, store)
	if got.code != 1 {
		t.Fatalf("a 403 must fail the Job (exit 1), got %d:\n%s", got.code, got.out)
	}
	if n := store.count("GET /v1/sys/mounts"); n != 1 {
		t.Errorf("an API error must not be retried, the store saw %d attempts", n)
	}
	if !strings.Contains(got.out, "answered 403") || !strings.Contains(got.out, "permission denied") {
		t.Errorf("the failure must quote the store's actual answer:\n%s", got.out)
	}
	if strings.Contains(got.out, "retry ") {
		t.Errorf("nothing should have been retried:\n%s", got.out)
	}
}

// When the retries run out, the message says there was no answer. It must not
// quote the previous call's response (here the login's, which holds a token).
//
// Mutation that fails it: delete the `: >"$TMP/resp"` truncation in api().
func TestConverge_ExhaustedRetriesDoNotQuoteTheLastResponse(t *testing.T) {
	testkit.Slow(t, "execs curl and bash")
	store := &flakyStore{
		mounts:  `{"secret/":{}}`,
		dropFor: map[string]int{"GET /v1/sys/mounts": 100},
	}
	got := runAgainst(t, store, "OPENBAO_API_RETRIES=2")
	if got.code != 1 {
		t.Fatalf("an unreachable store must fail the Job (exit 1), got %d:\n%s", got.code, got.out)
	}
	if n := store.count("GET /v1/sys/mounts"); n != 3 {
		t.Errorf("expected 1 attempt + 2 retries, got %d", n)
	}
	if !strings.Contains(got.out, "no answer from the store") || !strings.Contains(got.out, "curl exit") {
		t.Errorf("the failure must say the store gave no answer, and why:\n%s", got.out)
	}
	if strings.Contains(got.out, retryTestToken) || strings.Contains(got.out, "client_token") {
		t.Errorf("the failure quoted the previous response (a login token):\n%s", got.out)
	}
}

// An unreachable store says nothing about the credential: it is a retryable
// failure (exit 1), never the "no usable credential" verdict (exit 64) that
// fails the Job for good.
//
// Mutation that fails it: return on a 000 in ask_credential().
func TestConverge_AnUnreachableLoginIsNotACredentialVerdict(t *testing.T) {
	testkit.Slow(t, "execs curl and bash")
	store := &flakyStore{dropFor: map[string]int{"POST /v1/auth/jwt-self/login": 100}}
	got := runAgainst(t, store, "OPENBAO_API_RETRIES=1")
	if got.code != 1 {
		t.Fatalf("want exit 1 (retryable), got %d:\n%s", got.code, got.out)
	}
	if strings.Contains(got.out, "no usable credential") {
		t.Errorf("a dropped connection was reported as a credential refusal:\n%s", got.out)
	}
}

// Enabling a mount is not replayed after an ambiguous failure: a repeat would
// answer 400 and hide whether the first one took. The Job fails and its own
// retry starts from a listing.
func TestConverge_DoesNotReplayAnAmbiguousMountEnable(t *testing.T) {
	testkit.Slow(t, "execs curl and bash")
	store := &flakyStore{
		mounts:  `{}`,
		dropFor: map[string]int{"POST /v1/sys/mounts/secret": 100},
	}
	got := runAgainst(t, store)
	if got.code != 1 {
		t.Fatalf("want exit 1, got %d:\n%s", got.code, got.out)
	}
	if n := store.count("POST /v1/sys/mounts/secret"); n != 1 {
		t.Errorf("a mount enable must be sent once after an ambiguous failure, got %d", n)
	}
}

// repeat is status, n times.
func repeat(status, n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = status
	}
	return out
}

// convergeWithRootToken is the first run after `operator init`: the self mount
// does not exist yet, so the login is denied and the Job converges as the root
// token in the recovery Secret, which the kubectl shim answers with.
func convergeWithRootToken(t *testing.T, store *flakyStore, extraEnv ...string) widenRun {
	t.Helper()
	if store.forbid == nil {
		store.forbid = map[string]bool{}
	}
	store.forbid["POST /v1/auth/jwt-self/login"] = true
	return runAgainst(t, store, append([]string{"FAKE_ROOT_TOKEN=s.the-root-token"}, extraEnv...)...)
}

// A 429 or a 5xx (a node that is not active yet, right after `operator init`)
// is no answer about the credential: the call is asked again, and the run
// succeeds once the store answers.
//
// Mutation that fails it: call api instead of ask_credential in jwt_login() or
// token_valid().
func TestConverge_AsksAgainWhileTheStoreCannotJudgeACredential(t *testing.T) {
	testkit.Slow(t, "execs curl and bash")
	const login, lookup = "POST /v1/auth/jwt-self/login", "GET /v1/auth/token/lookup-self"
	statuses := []int{http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusServiceUnavailable}

	atLogin := &flakyStore{mounts: `{"secret/":{}}`, unready: map[string][]int{login: statuses}}
	if got := runAgainst(t, atLogin); got.code != 0 {
		t.Fatalf("a login the store could not judge yet must be asked again, exit %d:\n%s", got.code, got.out)
	}
	if n := atLogin.count(login); n != 4 {
		t.Errorf("the login should have been asked 4 times (429, 500, 503, 200), got %d", n)
	}

	atLookup := &flakyStore{mounts: `{"secret/":{}}`, unready: map[string][]int{lookup: statuses}}
	got := convergeWithRootToken(t, atLookup)
	if got.code != 0 {
		t.Fatalf("a token check the store could not judge yet must be asked again, exit %d:\n%s", got.code, got.out)
	}
	if n := atLookup.count(lookup); n != 4 {
		t.Errorf("the token should have been checked 4 times (429, 500, 503, 200), got %d", n)
	}
}

// The asking is bounded, and when it runs out the Job fails with the store's
// answer and exit 1, which it retries: never with the credential verdict.
//
// Mutation that fails it: refuse, or return, when ask_credential's retries run
// out.
func TestConverge_AStoreThatNeverJudgesTheCredentialIsRetriedByTheJob(t *testing.T) {
	testkit.Slow(t, "execs curl and bash")
	const login, lookup = "POST /v1/auth/jwt-self/login", "GET /v1/auth/token/lookup-self"
	for name, run := range map[string]func(*testing.T) (widenRun, int){
		"login": func(t *testing.T) (widenRun, int) {
			store := &flakyStore{unready: map[string][]int{login: repeat(503, 100)}}
			got := runAgainst(t, store, "OPENBAO_API_RETRIES=2")
			return got, store.count(login)
		},
		"token check": func(t *testing.T) (widenRun, int) {
			store := &flakyStore{unready: map[string][]int{lookup: repeat(503, 100)}}
			got := convergeWithRootToken(t, store, "OPENBAO_API_RETRIES=2")
			return got, store.count(lookup)
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, asked := run(t)
			if got.code != 1 {
				t.Fatalf("want exit 1 (retryable), got %d:\n%s", got.code, got.out)
			}
			if asked != 3 {
				t.Errorf("expected 1 attempt + 2 retries, got %d", asked)
			}
			if !strings.Contains(got.out, "answered 503") {
				t.Errorf("the failure must quote the store's answer:\n%s", got.out)
			}
			if strings.Contains(got.out, "no usable credential") {
				t.Errorf("a store that was not ready was reported as a credential refusal:\n%s", got.out)
			}
		})
	}
}

// A real denial of both credentials is the verdict: each is asked once, and the
// Job fails for good (exit 64).
//
// Mutation that fails it: ask again on a 403 in ask_credential().
func TestConverge_ADeniedCredentialIsAVerdict(t *testing.T) {
	testkit.Slow(t, "execs curl and bash")
	const login, lookup = "POST /v1/auth/jwt-self/login", "GET /v1/auth/token/lookup-self"
	store := &flakyStore{forbid: map[string]bool{lookup: true}}
	got := convergeWithRootToken(t, store)
	if got.code != 64 || !strings.Contains(got.out, "no usable credential") {
		t.Fatalf("a denied credential must be refused with exit 64, got %d:\n%s", got.code, got.out)
	}
	if l, c := store.count(login), store.count(lookup); l != 1 || c != 1 {
		t.Errorf("a denial must not be asked again: %d login(s), %d token check(s)", l, c)
	}
}

// A recovery Secret that exists but cannot be read is a failure of the
// Kubernetes API, not a missing root token.
//
// Mutation that fails it: put `2>/dev/null || true` back on the read.
func TestConverge_AnUnreadableRecoverySecretIsNotACredentialVerdict(t *testing.T) {
	testkit.Slow(t, "execs curl and bash")
	got := convergeWithRootToken(t, &flakyStore{}, "FAKE_ROOT_TOKEN_UNREADABLE=1")
	if got.code != 1 || !strings.Contains(got.out, "cannot read the root token") {
		t.Fatalf("want exit 1 (retryable) naming the read, got %d:\n%s", got.code, got.out)
	}
	if strings.Contains(got.out, "no usable credential") {
		t.Errorf("an unreadable Secret was reported as a credential refusal:\n%s", got.out)
	}
}

// A store that was set up before and says it is not initialised is refused, and
// never initialised again. One that stops answering while it is given time to
// rejoin has not said that: the Job retries it.
//
// Mutation that fails it: delete the still_uninitialised calls.
func TestConverge_OnlyAnAnswerProvesTheStoreWasWiped(t *testing.T) {
	testkit.Slow(t, "execs curl and bash")
	env := []string{"OPENBAO_PHASE=converge", "OPENBAO_REJOIN_SECONDS=0"}
	for name, extra := range map[string]string{
		"recovery Secret":            "FAKE_ROOT_TOKEN=s.the-root-token",
		"applied-document ConfigMap": "FAKE_ROOT_TOKEN=",
	} {
		t.Run(name, func(t *testing.T) {
			wiped := &flakyStore{uninitialised: 100}
			got := runAgainst(t, wiped, append(env, extra)...)
			if got.code != 64 || !strings.Contains(got.out, "NOT initialised") {
				t.Fatalf("a store that answers that it is not initialised must be refused with exit 64, got %d:\n%s", got.code, got.out)
			}

			// It answers the Service's check and the wait for an answer, then no more.
			silent := &flakyStore{uninitialised: 2, unready: map[string][]int{"GET /v1/sys/health": repeat(503, 100)}}
			got = runAgainst(t, silent, append(env, extra)...)
			if got.code != 1 || !strings.Contains(got.out, "stopped answering") {
				t.Fatalf("a store that stopped answering must be retried (exit 1), got %d:\n%s", got.code, got.out)
			}
			for _, store := range []*flakyStore{wiped, silent} {
				if n := store.count("POST /v1/sys/init"); n != 0 {
					t.Errorf("a store that was set up before must never be initialised, got %d", n)
				}
			}
		})
	}
}
