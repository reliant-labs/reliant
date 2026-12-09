// Copyright (c) 2025 Reliant Labs
package mcp

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// An MCP server's env and header values are credentials the user typed in.
// They are write-only over the API: ListServers and GetServer return each value
// masked (maskSecretValue), and a write that carries a value's masked form back
// means "keep what is stored" (restoreMaskedValue). The daemon and the stored
// config always hold the real values; masking happens at this boundary only.
const (
	// secretMaskPrefix starts every masked value. No real credential begins with
	// it, so a write carrying it is either the placeholder of a value that is
	// still stored or a mistake, never a new secret.
	secretMaskPrefix = "••••••••" // #nosec G101 -- Display placeholder, not a credential.
	// secretMaskTail is how many trailing characters a long enough value shows.
	secretMaskTail = 4
	// secretMaskMinLen is the shortest value that shows its tail: showing four
	// characters of a shorter one gives away too much of it.
	secretMaskMinLen = 12
)

const refName = `[A-Za-z_][A-Za-z0-9_]*`

// referenceOnlyValue matches a value that holds nothing but variable
// references, optionally behind an auth scheme word: `${TOKEN}`,
// `Bearer ${TOKEN}`, `${USER}:${PASS}`. The reference is what the user stored;
// the secret lives in their environment. A `${VAR:-default}` is excluded,
// because its default is literal text that may be a credential.
var referenceOnlyValue = regexp.MustCompile(
	`^(?i:(?:bearer|basic|token|apikey|digest) )?` +
		`(?:\$\{` + refName + `\}|\$` + refName + `)` +
		`(?:[:,;/._=-]?(?:\$\{` + refName + `\}|\$` + refName + `))*$`)

// authSchemePrefix is the scheme word in front of a header credential. It is
// not secret, so it doesn't count toward secretMaskMinLen.
var authSchemePrefix = regexp.MustCompile(`^(?i:bearer|basic|token|apikey|digest)\s+`)

// maskSecretValue is what an API response shows of a stored env or header value.
func maskSecretValue(value string) string {
	switch {
	case value == "", referenceOnlyValue.MatchString(value):
		return value
	case utf8.RuneCountInString(authSchemePrefix.ReplaceAllString(value, "")) < secretMaskMinLen:
		return secretMaskPrefix
	}
	runes := []rune(value)
	return secretMaskPrefix + string(runes[len(runes)-secretMaskTail:])
}

func looksMasked(value string) bool { return strings.HasPrefix(value, secretMaskPrefix) }

func maskSecretMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = maskSecretValue(v)
	}
	return out
}

// restoreMaskedValue resolves a value arriving in a write. An ordinary value is
// returned as is. A masked one must be the masked form of the value stored
// under the same key, and resolves to that stored value; anything else is
// refused, so a placeholder is never saved as a credential.
func restoreMaskedValue(kind, key, value string, stored map[string]string) (string, error) {
	if !looksMasked(value) {
		return value, nil
	}
	if current, ok := stored[key]; ok && maskSecretValue(current) == value {
		return current, nil
	}
	return "", svcerr.InvalidArgument(fmt.Sprintf(
		"%s %q holds a masked placeholder that does not match a stored value; enter the value again", kind, key))
}

// restoreMaskedConfig returns cfg with every masked env and header value
// replaced by the value stored in prev (the server's current config in the
// scope being written), or an error when one has nothing to stand for. cfg is
// not modified.
func restoreMaskedConfig(cfg *reliantv1.MCPServerConfig, prev MCPServerConfig) (*reliantv1.MCPServerConfig, error) {
	if cfg == nil {
		return nil, nil
	}
	out := proto.Clone(cfg).(*reliantv1.MCPServerConfig)
	for i, entry := range out.Env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		restored, err := restoreMaskedValue("environment variable", key, value, prev.Env)
		if err != nil {
			return nil, err
		}
		out.Env[i] = key + "=" + restored
	}
	for key, value := range out.Headers {
		restored, err := restoreMaskedValue("header", key, value, prev.Headers)
		if err != nil {
			return nil, err
		}
		out.Headers[key] = restored
	}
	return out, nil
}
