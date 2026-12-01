package serverkit_test

import (
	"io"
	"net/http"
	"testing"
	"time"
)

// getWithin GETs url, retrying until it succeeds with a 200 or the deadline
// passes. The pprof listener starts on its own goroutine, so the first
// request can land before Serve is accepting.
func getWithin(t *testing.T, url string, within time.Duration) []byte {
	t.Helper()
	deadline := time.Now().Add(within)
	var lastErr error
	for time.Now().Before(deadline) {
		resp, err := http.Get(url)
		if err != nil {
			lastErr = err
			time.Sleep(10 * time.Millisecond)
			continue
		}
		b, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode == http.StatusOK {
			return b
		}
		lastErr = errStatus(resp.StatusCode)
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("GET %s did not return 200 within %s (last: %v)", url, within, lastErr)
	return nil
}

type errStatus int

func (e errStatus) Error() string { return "status " + http.StatusText(int(e)) }

// head trims a body for an error message.
func head(b []byte) []byte {
	if len(b) > 200 {
		return b[:200]
	}
	return b
}
