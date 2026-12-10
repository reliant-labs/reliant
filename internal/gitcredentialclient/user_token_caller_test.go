package gitcredentialclient_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/gitcredentialclient"
)

const userTokenCallerSecret = "git-user-token-caller-secret-of-32-bytes!"

type tokenFetch struct{ header http.Header }

func (f *tokenFetch) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.header = r.Header.Clone()
	_, _ = io.WriteString(w, `{"accessToken":"ghu_x"}`)
}

func newTokenClient(t *testing.T, f *tokenFetch, cp *configv1.ControlPlaneConfig, subject string) gitcredentialclient.Service {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	cp.Url = srv.URL
	return gitcredentialclient.New(gitcredentialclient.Deps{
		ControlPlane:  cp,
		Sign:          func() (string, error) { return auth.SignInternalServiceToken(secret) },
		HTTPClient:    srv.Client(),
		CallerSubject: subject,
	})
}

func TestUserAccessToken_SignsTheCallerAssertionWhenTheSecretIsSet(t *testing.T) {
	for _, subject := range []string{gitcredentialclient.UserTokenCallerAPI, gitcredentialclient.UserTokenCallerWorker} {
		f := &tokenFetch{}
		c := newTokenClient(t, f, &configv1.ControlPlaneConfig{GitUserTokenCallerSecret: userTokenCallerSecret}, subject)
		_, err := c.UserAccessToken(context.Background(), "idp|alice", "github")
		require.NoError(t, err)

		raw := f.header.Get("X-Reliant-Git-Token-Caller")
		require.NotEmpty(t, raw)
		var claims jwt.RegisteredClaims
		_, err = jwt.ParseWithClaims(raw, &claims, func(*jwt.Token) (any, error) { return []byte(userTokenCallerSecret), nil },
			jwt.WithValidMethods([]string{"HS256"}), jwt.WithAudience("control-plane/git-user-token"),
			jwt.WithSubject(subject), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
		require.NoError(t, err)
		assert.LessOrEqual(t, claims.ExpiresAt.Sub(claims.IssuedAt.Time), 10*time.Minute)
		assert.NotEqual(t, f.header.Get("Authorization"), raw, "the assertion is a second credential, not the bearer")
	}
}

func TestUserAccessToken_SendsNoAssertionWithoutASecretOrASubject(t *testing.T) {
	cases := map[string]struct {
		cp      *configv1.ControlPlaneConfig
		subject string
	}{
		"secret unset":       {&configv1.ControlPlaneConfig{}, gitcredentialclient.UserTokenCallerAPI},
		"secret too short":   {&configv1.ControlPlaneConfig{GitUserTokenCallerSecret: "short"}, gitcredentialclient.UserTokenCallerAPI},
		"no process subject": {&configv1.ControlPlaneConfig{GitUserTokenCallerSecret: userTokenCallerSecret}, ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := &tokenFetch{}
			c := newTokenClient(t, f, tc.cp, tc.subject)
			tok, err := c.UserAccessToken(context.Background(), "idp|alice", "github")
			require.NoError(t, err, "a call without an assertion is exactly as before")
			require.NoError(t, tok.Use(func(string) error { return nil }))
			_, present := f.header["X-Reliant-Git-Token-Caller"]
			assert.False(t, present, "no assertion header")
			assert.NotEmpty(t, f.header.Get("Authorization"))
		})
	}
}

func TestUserAccessToken_TakesTheSubjectFromTheProcess(t *testing.T) {
	gitcredentialclient.SetProcessCallerSubject(gitcredentialclient.UserTokenCallerWorker)
	t.Cleanup(func() { gitcredentialclient.SetProcessCallerSubject("") })
	f := &tokenFetch{}
	c := newTokenClient(t, f, &configv1.ControlPlaneConfig{GitUserTokenCallerSecret: userTokenCallerSecret}, "")
	_, err := c.UserAccessToken(context.Background(), "idp|alice", "github")
	require.NoError(t, err)
	var claims jwt.RegisteredClaims
	_, _, err = jwt.NewParser().ParseUnverified(f.header.Get("X-Reliant-Git-Token-Caller"), &claims)
	require.NoError(t, err)
	assert.Equal(t, "reliant-worker", claims.Subject)
}

func TestMintInstallationToken_CarriesNoUserTokenAssertion(t *testing.T) {
	f := &tokenFetch{}
	c := newTokenClient(t, f, &configv1.ControlPlaneConfig{GitUserTokenCallerSecret: userTokenCallerSecret}, gitcredentialclient.UserTokenCallerAPI)
	_, _ = c.MintInstallationToken(context.Background(), gitcredentialclient.InstallationRequest{ExternalUserID: "u", Owner: "o", Repo: "r"})
	_, present := f.header["X-Reliant-Git-Token-Caller"]
	assert.False(t, present)
}

func TestSignUserTokenCallerAssertion_RefusesAShortSecret(t *testing.T) {
	_, err := gitcredentialclient.SignUserTokenCallerAssertion("short", "reliant-api", time.Now())
	assert.ErrorIs(t, err, gitcredentialclient.ErrUserTokenCallerSecret)
}

func TestWarnIfCallerSecretUnusable(t *testing.T) {
	const short = "short-but-set-secret-value"
	cases := map[string]struct {
		secret string
		warn   bool
	}{
		"unset":                 {"", false},
		"whitespace only":       {"  \n", false},
		"set but too short":     {short, true},
		"short with a newline":  {short + "\n", true},
		"exactly 32 bytes":      {"0123456789abcdef0123456789abcdef", false},
		"32 bytes plus newline": {"0123456789abcdef0123456789abcdef\n", false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			got := gitcredentialclient.WarnIfCallerSecretUnusable(slog.New(slog.NewTextHandler(&buf, nil)), tc.secret)
			assert.Equal(t, tc.warn, got)
			assert.Equal(t, tc.warn, buf.Len() > 0)
			if tc.warn {
				assert.Contains(t, buf.String(), "GIT_USER_TOKEN_CALLER_SECRET")
				assert.NotContains(t, buf.String(), short, "the value is never logged")
			}
		})
	}
}
