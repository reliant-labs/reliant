package handlers

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

type tokenCred struct {
	httpaction.Credential
	audited bool
}

func (c tokenCred) Apply(r *http.Request) error {
	r.Header.Set("Authorization", "Bearer ghp_x")
	return nil
}
func (c tokenCred) Audited() bool { return c.audited }

// A credential audited fail-closed is used only through its request path: its
// plaintext is never copied out for a git push.
func TestTokenOfRefusesAnAuditedCredential(t *testing.T) {
	tok, err := tokenOf(tokenCred{audited: false})
	require.NoError(t, err)
	require.Equal(t, "ghp_x", tok)

	tok, err = tokenOf(tokenCred{audited: true})
	require.Error(t, err)
	require.Empty(t, tok)
	var ce *httpaction.CredentialError
	require.ErrorAs(t, err, &ce)
	require.Equal(t, httpaction.CodeFailedPrecondition, ce.Code)
}
