package baostore

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func newTestStore(t *testing.T, cfg StoreConfig) (*store, error) {
	t.Helper()
	s, err := New(Deps{Config: cfg})
	if err != nil {
		return nil, err
	}
	return s.(*store), nil
}

func storeTestCA(t *testing.T, server *httptest.Server) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestStore_TLSVerification(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("X-Vault-Token") != "writer-token" {
			t.Error("store did not receive writer credential")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	ca := storeTestCA(t, server)
	for _, tc := range []struct {
		name, address, ca string
		allowed           bool
	}{
		{"configured CA", server.URL, ca, true},
		{"untrusted CA", server.URL, "", false},
		// The test certificate covers loopback IPs, but not localhost.
		{"wrong host", strings.Replace(server.URL, "127.0.0.1", "localhost", 1), ca, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := newTestStore(t, StoreConfig{Address: tc.address, CAFile: tc.ca})
			if err != nil {
				t.Fatal(err)
			}
			defer s.client.CloseIdleConnections()
			before := requests.Load()
			err = s.send(context.Background(), "writer-token", http.MethodPut, "sys/policies/acl/test", map[string]any{"policy": "test"}, nil)
			if tc.allowed {
				if err != nil || requests.Load() != before+1 {
					t.Fatalf("trusted store request: %v", err)
				}
			} else if !errors.Is(err, ErrUnreachable) || requests.Load() != before {
				t.Fatalf("TLS denial = %v; requests before/after = %d/%d", err, before, requests.Load())
			}
		})
	}
}

func TestStore_RefusesRedirectsWithoutForwardingCredentials(t *testing.T) {
	var destinationRequests atomic.Int32
	destination := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		destinationRequests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer destination.Close()
	for _, status := range []int{301, 302, 303, 307, 308} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var sourceRequests atomic.Int32
			source := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sourceRequests.Add(1)
				if strings.HasSuffix(r.URL.Path, "/login") {
					var body map[string]string
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["jwt"] != "caller-jwt" {
						t.Error("login did not present the caller JWT")
					}
				} else if r.Header.Get("X-Vault-Token") != "writer-token" {
					t.Error("write did not present the store token")
				}
				w.Header().Set("Location", destination.URL+"/capture")
				w.WriteHeader(status)
			}))
			defer source.Close()
			s, err := newTestStore(t, StoreConfig{Address: source.URL, CAFile: storeTestCA(t, source)})
			if err != nil {
				t.Fatal(err)
			}
			defer s.client.CloseIdleConnections()
			// Both TLS servers use the same trusted test certificate. A
			// redirect must fail on redirect policy, not on destination TLS.
			if err := s.send(context.Background(), "writer-token", http.MethodPut, "sys/policies/acl/test", map[string]any{"policy": "test"}, nil); Status(err) != status {
				t.Fatalf("write redirect = %v, want status %d", err, status)
			}
			if _, err := s.Login(context.Background(), "jwt-local", "caller", "caller-jwt"); Status(err) != status {
				t.Fatalf("login redirect = %v, want status %d", err, status)
			}
			if sourceRequests.Load() != 2 || destinationRequests.Load() != 0 {
				t.Fatalf("requests: source=%d destination=%d", sourceRequests.Load(), destinationRequests.Load())
			}
		})
	}
}
