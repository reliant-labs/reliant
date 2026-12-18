// Copyright (c) 2025 Reliant Labs
package llm

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

func TestIsDNSError(t *testing.T) {
	t.Run("nil error is not DNS error", func(t *testing.T) {
		assert.False(t, isDNSError(nil))
	})

	t.Run("net.DNSError is detected", func(t *testing.T) {
		err := &net.DNSError{
			Err:  "no such host",
			Name: "api.anthropic.com",
		}
		assert.True(t, isDNSError(err))
	})

	t.Run("wrapped DNS error is detected", func(t *testing.T) {
		inner := &net.DNSError{
			Err:  "no such host",
			Name: "api.openai.com",
		}
		wrapped := &net.OpError{
			Op:  "dial",
			Net: "tcp",
			Err: inner,
		}
		assert.True(t, isDNSError(wrapped))
	})

	t.Run("non-DNS error is not detected", func(t *testing.T) {
		err := &net.OpError{
			Op:  "dial",
			Net: "tcp",
			Err: &net.AddrError{Err: "missing port", Addr: "example.com"},
		}
		assert.False(t, isDNSError(err))
	})
}

func TestDNSCache(t *testing.T) {
	// Clean up cache between tests
	t.Cleanup(func() {
		dnsCacheMu.Lock()
		dnsCache = make(map[string]dnsCacheEntry)
		dnsCacheMu.Unlock()
	})

	t.Run("cache miss returns empty", func(t *testing.T) {
		assert.Equal(t, "", getCachedDNS("nonexistent.example.com"))
	})

	t.Run("cache hit returns IP", func(t *testing.T) {
		dnsCacheMu.Lock()
		dnsCache["test.example.com"] = dnsCacheEntry{
			addr:    "1.2.3.4",
			expires: time.Now().Add(time.Minute),
		}
		dnsCacheMu.Unlock()

		assert.Equal(t, "1.2.3.4", getCachedDNS("test.example.com"))
	})

	t.Run("expired entry returns empty", func(t *testing.T) {
		dnsCacheMu.Lock()
		dnsCache["expired.example.com"] = dnsCacheEntry{
			addr:    "5.6.7.8",
			expires: time.Now().Add(-time.Second), // already expired
		}
		dnsCacheMu.Unlock()

		assert.Equal(t, "", getCachedDNS("expired.example.com"))

		// Should also evict the entry
		dnsCacheMu.RLock()
		_, exists := dnsCache["expired.example.com"]
		dnsCacheMu.RUnlock()
		assert.False(t, exists, "expired entry should be evicted")
	})

	t.Run("evict removes entry", func(t *testing.T) {
		dnsCacheMu.Lock()
		dnsCache["evict.example.com"] = dnsCacheEntry{
			addr:    "9.10.11.12",
			expires: time.Now().Add(time.Minute),
		}
		dnsCacheMu.Unlock()

		evictDNS("evict.example.com")
		assert.Equal(t, "", getCachedDNS("evict.example.com"))
	})
}

func TestResilientTransport(t *testing.T) {
	t.Cleanup(func() {
		dnsCacheMu.Lock()
		dnsCache = make(map[string]dnsCacheEntry)
		dnsCacheMu.Unlock()
	})

	t.Run("returns a non-nil transport", func(t *testing.T) {
		tr := ResilientTransport()
		require.NotNil(t, tr)
		assert.Equal(t, 10, tr.MaxIdleConnsPerHost)
	})

	t.Run("can dial a real host", func(t *testing.T) {
		tr := ResilientTransport()
		require.NotNil(t, tr.DialContext)

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		conn, err := tr.DialContext(ctx, "tcp", "dns.google:443")
		if err != nil {
			t.Skipf("network not available: %v", err)
		}
		defer conn.Close()
		assert.NotNil(t, conn)

		// Should have cached the DNS entry
		cached := getCachedDNS("dns.google")
		assert.NotEmpty(t, cached, "successful dial should cache DNS")
	})

	t.Run("IP addresses bypass DNS resilience", func(t *testing.T) {
		tr := ResilientTransport()
		require.NotNil(t, tr.DialContext)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		conn, err := tr.DialContext(ctx, "tcp", "8.8.8.8:443")
		if err != nil {
			t.Skipf("network not available: %v", err)
		}
		defer conn.Close()
		assert.NotNil(t, conn)

		// Should NOT cache IP addresses
		assert.Empty(t, getCachedDNS("8.8.8.8"))
	})
}

func TestResilientHTTPClient(t *testing.T) {
	client := ResilientHTTPClient()
	require.NotNil(t, client)
	require.NotNil(t, client.Transport)

	// otelhttp v0.73 unexported its transport type; compare against the type
	// NewTransport returns.
	assert.IsType(t, otelhttp.NewTransport(nil), client.Transport,
		"transport should be otelhttp's transport wrapping the resilient transport")
}

// TestResilientTransportHealthChecksHTTP2Connections pins the ping settings:
// without them a connection that dies silently (network change, NAT drop)
// is never noticed, and because every stream to a provider shares it, every
// chat stalls until the process restarts.
func TestResilientTransportHealthChecksHTTP2Connections(t *testing.T) {
	tr := newResilientTransport()
	if tr.HTTP2 == nil || tr.HTTP2.SendPingTimeout <= 0 || tr.HTTP2.PingTimeout <= 0 {
		t.Fatalf("HTTP2 health checks not configured: %+v", tr.HTTP2)
	}
	if !tr.ForceAttemptHTTP2 {
		t.Fatal("ForceAttemptHTTP2 is off: a custom DialContext disables HTTP/2 unless forced, and the pings would never run")
	}
}
