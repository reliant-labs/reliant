package supabaseimport

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDownloadObjectRefusesRedirects(t *testing.T) {
	requests := make(chan http.Header, 1)
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer destination.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("apikey") != "service-secret" || r.Header.Get("Authorization") != "Bearer service-secret" {
			t.Error("source did not receive credentials")
		}
		http.Redirect(w, r, destination.URL, http.StatusFound)
	}))
	defer source.Close()
	client := source.Client()
	var body bytes.Buffer
	if _, err := DownloadObject(context.Background(), client, source.URL, "service-secret", "private", "object", &body); err == nil {
		t.Fatal("redirect must fail the download")
	}
	select {
	case headers := <-requests:
		t.Fatalf("redirect destination was contacted: %v", headers)
	default:
	}
	if client.CheckRedirect != nil {
		t.Fatal("caller's client was mutated")
	}
}

func TestPlanBuckets(t *testing.T) {
	plans := PlanBuckets([]Bucket{
		{ID: "avatars", Public: true},
		{ID: "Private Docs"},
		{ID: "private_docs"}, // maps onto the same name: made unique
		{ID: "x"},
		{ID: strings.Repeat("long-name-", 6)},
	}, []Object{
		{Bucket: "avatars", Name: "a/b.png", Size: 10},
		{Bucket: "avatars", Name: "c.png", Size: 5},
		{Bucket: "Private Docs", Name: "../escape", Size: 1},
	})
	want := []string{"avatars", "private-docs", "private-docs-2", "bucket-x", "long-name-long-name-long-name-long-name"}
	for i, w := range want {
		if plans[i].Name != w {
			t.Errorf("bucket %q -> %q, want %q", plans[i].Source, plans[i].Name, w)
		}
		if len(plans[i].Name) > hostedBucketNameMax || len(plans[i].Name) < 3 {
			t.Errorf("%q is not a valid hosted bucket name", plans[i].Name)
		}
	}
	if plans[0].Objects != 2 || plans[0].Bytes != 15 || !plans[0].PublicRead {
		t.Errorf("avatars: %+v", plans[0])
	}
	if len(plans[1].BadKeys) != 1 {
		t.Errorf("a path-escaping object name was not flagged: %+v", plans[1])
	}
}

func TestDownloadObject(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer svc" || r.Header.Get("apikey") != "svc" {
			http.Error(w, "no key", http.StatusUnauthorized)
			return
		}
		if r.URL.EscapedPath() != "/storage/v1/object/Private%20Docs/notes/read%20me.txt" {
			http.Error(w, "path "+r.URL.EscapedPath(), http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte("hello"))
	}))
	defer srv.Close()
	var buf bytes.Buffer
	n, err := DownloadObject(context.Background(), srv.Client(), srv.URL, "svc", "Private Docs", "notes/read me.txt", &buf)
	if err != nil || n != 5 || buf.String() != "hello" {
		t.Fatalf("download: %d %q %v", n, buf.String(), err)
	}
	if _, err := DownloadObject(context.Background(), srv.Client(), srv.URL, "wrong", "Private Docs", "notes/read me.txt", &buf); err == nil {
		t.Fatal("a 401 was not an error")
	}
}

func TestScanFunctions(t *testing.T) {
	src := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(src, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("supabase/config.toml", "[functions.hello]\nverify_jwt = false\n[functions.elsewhere]\nentrypoint = \"./edge/elsewhere/main.ts\"\n")
	write("supabase/functions/hello/index.ts", `Deno.serve(() => new Response(Deno.env.get("GREETING")))`)
	write("supabase/functions/mailer/index.ts", "import { createClient } from \"jsr:@supabase/supabase-js@2\"\nimport { z } from 'npm:zod@3'\nconst url = Deno.env.get('SUPABASE_URL')\n")
	write("supabase/functions/_shared/cors.ts", "export const cors = {}")
	write("supabase/edge/elsewhere/main.ts", "Deno.serve(() => new Response('x'))")

	fns, err := ScanFunctions(src, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(fns) != 3 {
		t.Fatalf("%d functions, want 3 (_shared is not one): %+v", len(fns), fns)
	}
	byName := map[string]Function{}
	for _, f := range fns {
		byName[f.Name] = f
	}
	if h := byName["hello"]; h.UsesSupabase || h.VerifyJWT == nil || *h.VerifyJWT || strings.Join(h.Env, ",") != "GREETING" {
		t.Errorf("hello: %+v", h)
	}
	if m := byName["mailer"]; !m.UsesSupabase || strings.Join(m.Imports, ",") != "jsr:@supabase/supabase-js@2,npm:zod@3" {
		t.Errorf("mailer: %+v", m)
	}
	if e := byName["elsewhere"]; e.Entry != "supabase/edge/elsewhere/main.ts" {
		t.Errorf("elsewhere: %+v", e)
	}
	stubs := PortStubs("app", fns, "docs/import/supabase/functions")
	for _, want := range []string{"package app", `mux.Handle("/functions/v1/hello", stack(http.HandlerFunc(s.handleEdgeHello)))`, "func (s *Service) handleEdgeMailer(", "verify_jwt = false"} {
		if !strings.Contains(stubs, want) {
			t.Errorf("stubs lack %q:\n%s", want, stubs)
		}
	}
}
