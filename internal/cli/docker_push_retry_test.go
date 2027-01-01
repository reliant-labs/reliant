package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDockerPushLostUpload(t *testing.T) {
	const (
		put  = "unexpected status from PUT request to https://reg.example/v2/acme/quota-api/blobs/uploads/u1?digest=sha256%3Aab: "
		post = "unexpected status from POST request to https://reg.example/v2/acme/api/blobs/uploads/: "
	)
	for output, want := range map[string]bool{
		put + "503 Service Unavailable":                       true,
		put + "500 Internal Server Error\nunknown: backend":   true,
		put + "507 Insufficient Storage":                      true,
		put + "404 Not Found\nblob upload unknown":            true,
		put + "401 Unauthorized":                              false,
		put + "403 Forbidden\ndenied: storage quota exceeded": false,
		put + "503 Service Unavailable\ndenied: over quota":   false,
		post + "404 Not Found":                                false,
		post + "507 Insufficient Storage":                     false,
		"unexpected status from PUT request to https://reg.example/v2/acme/api/manifests/v1: 404 Not Found": false,
		"denied: requested access to the resource is denied":                                                false,
		// The daemon's own pusher already started the upload again.
		"received unexpected HTTP status: 503 Service Unavailable": false,
	} {
		if got := dockerPushLostUpload(output); got != want {
			t.Errorf("dockerPushLostUpload(%q) = %v, want %v", output, got, want)
		}
	}
}

func TestDockerPush_RunsAgainAfterALostUpload(t *testing.T) {
	if testing.Short() {
		t.Skip("execs a fake docker and waits out a retry's pause; runs in task test")
	}
	requirePOSIXFake(t, "docker")
	for name, tc := range map[string]struct {
		message string
		pushes  int
		wantErr bool
	}{
		"lost upload": {"unexpected status from PUT request to https://reg.example/v2/acme/api/blobs/uploads/u1: 503 Service Unavailable", 2, false},
		"refused":     {"denied: requested access to the resource is denied", 1, true},
	} {
		t.Run(name, func(t *testing.T) {
			bin := t.TempDir()
			calls := filepath.Join(bin, "calls")
			script := "#!/bin/sh\necho \"$@\" >> " + calls + "\n[ $(wc -l < " + calls + ") -gt 1 ] || { echo '" + tc.message + "' >&2; exit 1; }\n"
			if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			if err := dockerPush(context.Background(), "reg.example/acme/api:v1"); (err != nil) != tc.wantErr {
				t.Errorf("dockerPush = %v, want an error: %v", err, tc.wantErr)
			}
			if got := len(strings.Split(readTrim(t, calls), "\n")); got != tc.pushes {
				t.Errorf("docker push ran %d times, want %d", got, tc.pushes)
			}
		})
	}
}
