package codegen

import (
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
)

// The login broker is born when a config declares brokerConfigFields (by Go
// name); features.sign_in derives on when a config proto declares
// config.SignInConfigFields (by proto name). The two must name the same
// fields, or a project could derive sign_in off and still be owed a broker —
// or derive it on with nothing to birth.
func TestBrokerConfigFieldsMatchSignInConfigFields(t *testing.T) {
	var goNames []string
	for _, n := range config.SignInConfigFields {
		var b strings.Builder
		for _, part := range strings.Split(n, "_") {
			b.WriteString(strings.ToUpper(part[:1]) + part[1:])
		}
		goNames = append(goNames, b.String())
	}
	want := slices.Clone(brokerConfigFields)
	slices.Sort(goNames)
	slices.Sort(want)
	if !slices.Equal(goNames, want) {
		t.Fatalf("config.SignInConfigFields (as Go names) = %v, brokerConfigFields = %v: keep them the same set", goNames, want)
	}
}
