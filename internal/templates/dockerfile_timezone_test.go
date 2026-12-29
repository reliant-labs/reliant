package templates

import (
	"strings"
	"testing"
)

// Every runtime stage lacks the Go toolchain's fallback zoneinfo.zip, and starts
// from a base older than its own package repository's security fixes.
func TestDockerfile_RuntimePackages(t *testing.T) {
	src := string(renderProject(t, "Dockerfile.tmpl", projectData()))
	for _, stage := range []string{"debug", "cover", "production"} {
		t.Run(stage, func(t *testing.T) {
			start := strings.Index(src, " AS "+stage+"\n")
			if start < 0 {
				t.Fatalf("missing %s stage", stage)
			}
			body := src[start:]
			if end := strings.Index(body, "\nFROM "); end >= 0 {
				body = body[:end]
			}
			upgrade := strings.Index(body, "RUN apk --no-cache upgrade && ")
			if upgrade < 0 {
				t.Fatalf("%s runtime must take the base's published package fixes:\n%s", stage, body)
			}
			// Without a key that moves per build, docker's layer cache keeps the
			// packages of the first build.
			if arg := strings.Index(body, "\nARG FORGE_DATE="); arg < 0 || arg > upgrade {
				t.Errorf("%s runtime must declare FORGE_DATE before the upgrade:\n%s", stage, body)
			}
			if !strings.Contains(body, "apk --no-cache add ca-certificates tzdata\n") {
				t.Errorf("%s runtime must install timezone data for time.LoadLocation:\n%s", stage, body)
			}
		})
	}
}
