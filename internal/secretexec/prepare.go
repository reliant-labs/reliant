// Copyright (c) 2025 Reliant Labs

package secretexec

import (
	"fmt"
	"regexp"
	"strings"
)

var envVarName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// reservedEnvVars change where programs are found, how they load or where the
// command's sandbox keeps its files. A secret injected as one of them breaks
// the command at best, and the name on the card would not say so.
var reservedEnvVars = map[string]bool{
	"PATH": true, "HOME": true, "TMPDIR": true, "SHELL": true, "IFS": true,
	"BASH_ENV": true, "ENV": true, "PROMPT_COMMAND": true,
}

var reservedEnvVarPrefixes = []string{"LD_", "DYLD_", "RELIANT_"}

// CheckEnvVar refuses a name a secret may not be injected as: anything but a
// shell identifier, and the reserved names above. The daemon enforces it; a
// caller building a card checks it first so the card never offers a name the
// daemon refuses.
func CheckEnvVar(name string) error {
	if !envVarName.MatchString(name) {
		return fmt.Errorf("secretexec: %q is not an environment variable name (letters, digits and _, not starting with a digit)", name)
	}
	upper := strings.ToUpper(name)
	if reservedEnvVars[upper] {
		return fmt.Errorf("secretexec: a secret cannot be injected as %s; choose another variable name", name)
	}
	for _, p := range reservedEnvVarPrefixes {
		if strings.HasPrefix(upper, p) {
			return fmt.Errorf("secretexec: a secret cannot be injected as %s (%s* is reserved); choose another variable name", name, p)
		}
	}
	return nil
}
