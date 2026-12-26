package buildtarget

import (
	"strings"
	"testing"
)

func TestDockerContextPathError(t *testing.T) {
	for _, context := range []string{"", "  ", ".", "api", "./services/api", "api/../web", "..api"} {
		if err := DockerContextPathError("/work/shop", "api", context); err != nil {
			t.Errorf("context %q: %v, want accepted", context, err)
		}
	}
	for context, want := range map[string]string{
		"..":            "escapes the project root",
		"../shared":     "escapes the project root",
		"api/../../web": "escapes the project root",
		"/work/shared":  "is absolute",
		`C:\work`:       "is absolute",
		"C:/work":       "is absolute",
	} {
		err := DockerContextPathError("/work/shop", "api", context)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("context %q: %v, want an error saying it %s", context, err, want)
		}
	}
}
