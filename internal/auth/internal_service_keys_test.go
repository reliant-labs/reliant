// Copyright (c) 2026 Reliant Labs
package auth

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/reliant-labs/reliant/internal/auth/authmetrics"
)

// serviceFixtures are made-up values, keys and tokens shared with the
// control plane's tests of the same rules (testdata).
type serviceFixtures struct {
	Now    int64             `json:"now"`
	Keys   map[string]string `json:"keys"`
	States map[string]struct {
		Signs     string `json:"signs"`
		Current   string `json:"current"`
		Secondary string `json:"secondary"`
	} `json:"states"`
	Refused [][2]string `json:"refused_signer_verifier"`
	Tokens  []struct {
		Name       string `json:"name"`
		SignedWith string `json:"signed_with"`
		Accepted   bool   `json:"accepted"`
		Token      string `json:"token"`
	} `json:"tokens"`
}

func loadServiceFixtures(t *testing.T) serviceFixtures {
	t.Helper()
	raw, err := os.ReadFile("testdata/internal_service_fixtures.json")
	require.NoError(t, err)
	var f serviceFixtures
	require.NoError(t, json.Unmarshal(raw, &f))
	return f
}

// keys are the keys of a server in that state, on the fixtures' clock.
func (f serviceFixtures) keys(t *testing.T, current, secondary string) *InternalServiceKeys {
	t.Helper()
	k, err := NewInternalServiceKeys(f.Keys[current], f.Keys[secondary])
	require.NoError(t, err)
	k.now = func() time.Time { return time.Unix(f.Now, 0) }
	return k
}

// Every signer state against every verifier state: a server understands
// another unless it does not hold the value the other signs with.
func TestInternalServiceKeysEverySignerAndVerifierState(t *testing.T) {
	f := loadServiceFixtures(t)
	require.Len(t, f.States, 4)
	refused := 0
	for signerName, signer := range f.States {
		// A signer takes its current value alone.
		require.Equal(t, signer.Current, signer.Signs, "state %s", signerName)
		token, err := SignInternalServiceToken(f.Keys[signer.Signs])
		require.NoError(t, err)
		for verifierName, verifier := range f.States {
			k, err := NewInternalServiceKeys(f.Keys[verifier.Current], f.Keys[verifier.Secondary])
			require.NoError(t, err)
			want := !slices.Contains(f.Refused, [2]string{signerName, verifierName})
			if !want {
				refused++
			}
			assert.Equal(t, want, k.ValidBearer(context.Background(), "Bearer "+token),
				"%s signs, %s verifies", signerName, verifierName)
		}
	}
	assert.Equal(t, len(f.Refused), refused)
}

// The shared tokens, under every state: one that is wrong in any way but its
// key stays refused whichever value holds that key.
func TestInternalServiceKeysSharedTokens(t *testing.T) {
	f := loadServiceFixtures(t)
	require.NotEmpty(t, f.Tokens)
	for name, state := range f.States {
		k := f.keys(t, state.Current, state.Secondary)
		for _, tok := range f.Tokens {
			held := tok.SignedWith == state.Current || tok.SignedWith == state.Secondary
			assert.Equal(t, tok.Accepted && held, k.ValidBearer(context.Background(), "Bearer "+tok.Token),
				"%s in state %s", tok.Name, name)
		}
	}
}

func TestNewInternalServiceKeys(t *testing.T) {
	long, other := strings.Repeat("a", InternalServiceSecretMinLen), strings.Repeat("b", InternalServiceSecretMinLen)
	accepts := func(k *InternalServiceKeys, secret string) bool {
		token, err := SignInternalServiceToken(secret)
		require.NoError(t, err)
		return k.ValidBearer(context.Background(), "Bearer "+token)
	}

	t.Run("no second value: the current one is taken whatever its length", func(t *testing.T) {
		k, err := NewInternalServiceKeys("short", "")
		require.NoError(t, err)
		assert.True(t, accepts(k, "short"))
		assert.False(t, accepts(k, other))
	})
	t.Run("nothing configured: nothing is accepted", func(t *testing.T) {
		k, err := NewInternalServiceKeys("", "")
		require.NoError(t, err)
		assert.False(t, k.Configured())
		assert.False(t, accepts(k, long))
		assert.False(t, (*InternalServiceKeys)(nil).ValidBearer(context.Background(), "Bearer x"))
	})
	t.Run("equal values are one, with a line that holds neither", func(t *testing.T) {
		var logs strings.Builder
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		t.Cleanup(func() { slog.SetDefault(prev) })
		k, err := NewInternalServiceKeys("short-value", "short-value")
		require.NoError(t, err)
		assert.Empty(t, k.secondary)
		assert.Contains(t, logs.String(), "INTERNAL_SERVICE_SECRET_SECONDARY equals INTERNAL_SERVICE_SECRET")
		assert.NotContains(t, logs.String(), "short-value")
	})
	t.Run("no second value: white space around the current one is removed, as signers read it", func(t *testing.T) {
		k, err := NewInternalServiceKeys(" "+long+"\n", "")
		require.NoError(t, err)
		assert.True(t, accepts(k, long))
	})
	short := func(variable string) string { return variable + " is shorter than 32 bytes" }
	padded := func(variable string) string { return variable + " begins or ends with white space" }
	for _, tc := range []struct{ name, current, secondary, want string }{
		{"a short second value", long, "made-up-short", short("INTERNAL_SERVICE_SECRET_SECONDARY")},
		{"a short current value beside a second one", "made-up-short", other, short("INTERNAL_SERVICE_SECRET")},
		{"a second value and no current one", "", other, short("INTERNAL_SERVICE_SECRET")},
		{"a padded second value", long, other + "\n", padded("INTERNAL_SERVICE_SECRET_SECONDARY")},
		{"a second value of white space alone", long, "  ", padded("INTERNAL_SERVICE_SECRET_SECONDARY")},
		{"a padded current value beside a second one", " " + long, other, padded("INTERNAL_SERVICE_SECRET")},
		{"the current value again, padded", long, long + "\n", padded("INTERNAL_SERVICE_SECRET_SECONDARY")},
	} {
		t.Run(tc.name+" is refused", func(t *testing.T) {
			_, err := NewInternalServiceKeys(tc.current, tc.secondary)
			require.ErrorContains(t, err, tc.want)
			for _, v := range []string{tc.current, tc.secondary} {
				if v = strings.TrimSpace(v); v != "" {
					assert.NotContains(t, err.Error(), v)
				}
			}
		})
	}
}

// Every check but the signature's is the same for either value.
func TestInternalServiceKeysRefuseABadTokenUnderEitherValue(t *testing.T) {
	current, secondary := strings.Repeat("a", InternalServiceSecretMinLen), strings.Repeat("b", InternalServiceSecretMinLen)
	k, err := NewInternalServiceKeys(current, secondary)
	require.NoError(t, err)
	now := time.Now()
	for _, value := range []string{current, secondary} {
		for name, change := range map[string]func(jwt.MapClaims){
			"wrong subject":  func(c jwt.MapClaims) { c["sub"] = "someone" },
			"wrong role":     func(c jwt.MapClaims) { c["role"] = "user" },
			"wrong issuer":   func(c jwt.MapClaims) { c["iss"] = "other" },
			"wrong audience": func(c jwt.MapClaims) { c["aud"] = "other" },
			"no expiry":      func(c jwt.MapClaims) { delete(c, "exp") },
			"no issue time":  func(c jwt.MapClaims) { delete(c, "iat") },
			"expired":        func(c jwt.MapClaims) { c["exp"] = now.Add(-time.Minute).Unix() },
			"issued later":   func(c jwt.MapClaims) { c["iat"] = now.Add(time.Minute).Unix() },
			"long lived":     func(c jwt.MapClaims) { c["exp"] = now.Add(time.Hour).Unix() },
		} {
			claims := jwt.MapClaims{
				"sub": InternalServiceSubject, "role": InternalServiceRole, "iss": "control-plane",
				"aud": "authenticated", "iat": now.Unix(), "exp": now.Add(time.Minute).Unix(),
			}
			change(claims)
			token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(value))
			require.NoError(t, err)
			assert.False(t, k.ValidBearer(context.Background(), "Bearer "+token), name)
		}
	}
}

// The counter starts both series at 0 and counts a verified call under the
// value that matched. It swaps the global meter provider.
func TestInternalServiceVerificationsAreCounted(t *testing.T) {
	// The name every server that verifies these calls reports.
	require.Equal(t, "reliant.internal_service.verifications", authmetrics.InternalServiceVerificationsName)
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	prev := otel.GetMeterProvider()
	otel.SetMeterProvider(provider)
	t.Cleanup(func() { otel.SetMeterProvider(prev) })

	read := func() map[string]int64 {
		var data metricdata.ResourceMetrics
		require.NoError(t, reader.Collect(context.Background(), &data))
		out := map[string]int64{}
		for _, scope := range data.ScopeMetrics {
			for _, m := range scope.Metrics {
				if m.Name != authmetrics.InternalServiceVerificationsName {
					continue
				}
				sum, ok := m.Data.(metricdata.Sum[int64])
				require.True(t, ok)
				for _, p := range sum.DataPoints {
					require.Equal(t, 2, p.Attributes.Len())
					key, _ := p.Attributes.Value("key")
					use, _ := p.Attributes.Value("use")
					out[key.AsString()+"/"+use.AsString()] = p.Value
				}
			}
		}
		return out
	}

	current, secondary := strings.Repeat("a", InternalServiceSecretMinLen), strings.Repeat("b", InternalServiceSecretMinLen)
	k, err := NewInternalServiceKeys(current, secondary)
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{"current/internal_http": 0, "secondary/internal_http": 0}, read())

	call := func(secret string) bool {
		token, err := SignInternalServiceToken(secret)
		require.NoError(t, err)
		return k.ValidBearer(context.Background(), "Bearer "+token)
	}
	assert.True(t, call(current))
	assert.True(t, call(secondary))
	assert.True(t, call(secondary))
	assert.False(t, call(strings.Repeat("c", InternalServiceSecretMinLen)))
	assert.Equal(t, map[string]int64{"current/internal_http": 1, "secondary/internal_http": 2}, read())
}
