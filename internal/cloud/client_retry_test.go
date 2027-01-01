package cloud

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func noConnectBackoff(t *testing.T) {
	t.Helper()
	old := connectBackoff
	connectBackoff = func(int) time.Duration { return 0 }
	t.Cleanup(func() { connectBackoff = old })
}

// fakeTransport fails every round trip with err, after reporting the
// headers written when wrote is set.
type fakeTransport struct {
	wrote bool
	err   error
	calls atomic.Int32
}

func (f *fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f.calls.Add(1)
	if tr := httptrace.ContextClientTrace(r.Context()); f.wrote && tr != nil && tr.WroteHeaders != nil {
		tr.WroteHeaders()
	}
	return nil, f.err
}

// A failure after the request was written may have reached a handler, so it
// is never repeated; one before is tried connectAttempts times, then
// reported.
func TestCall_RetriesOnlyWhatNeverLeft(t *testing.T) {
	noConnectBackoff(t)
	for _, tc := range []struct {
		name  string
		wrote bool
		want  int32
	}{
		{"connection never set up", false, int32(connectAttempts)},
		{"request written", true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ft := &fakeTransport{wrote: tc.wrote, err: errors.New("net/http: TLS handshake timeout")}
			client := NewClient(Endpoint{URL: "https://cp.invalid"}, Credential{Token: "tok"})
			client.HTTP = &http.Client{Transport: ft}
			err := client.Call(context.Background(), "controlplane.v1.DeployService/Promote", map[string]any{}, nil)
			if err == nil || !strings.Contains(err.Error(), "TLS handshake timeout") {
				t.Errorf("err = %v, want the transport error", err)
			}
			if got := ft.calls.Load(); got != tc.want {
				t.Errorf("round trips = %d, want %d", got, tc.want)
			}
		})
	}
}
