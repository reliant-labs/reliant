package grantwriter

import (
	"context"
	"encoding/pem"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPutCluster_RefusesDiscoveryWithoutServerBoundary(t *testing.T) {
	var writes atomic.Int32
	bao := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writes.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer bao.Close()
	cfg := validConfig()
	cfg.Store.Address = bao.URL
	cfg.Store.CAFile = filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(cfg.Store.CAFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: bao.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := New(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer s.store.Close()
	for _, target := range []string{"https://issuer.example.com", "https://[fe80::1%25eth0]", "https://openbao.namespace.svc"} {
		r := httptest.NewRequest(http.MethodPut, "/v1/clusters/edge", strings.NewReader(`{"issuer":"i","oidc_discovery_url":"`+target+`"}`))
		r.SetPathValue("id", "edge")
		_, err := s.putCluster(context.Background(), r, &call{caller: Caller{Clusters: true}})
		var denied *refusal
		if !errors.As(err, &denied) || denied.status != http.StatusBadRequest {
			t.Errorf("discovery %q: expected refusal, got %v", target, err)
		}
	}
	if writes.Load() != 0 {
		t.Fatalf("refused discovery reached the store %d times", writes.Load())
	}
}
