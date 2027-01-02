// Copyright (c) 2027 Reliant Labs
package llm

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type closableBody struct {
	io.Reader
	closed bool
}

func (b *closableBody) Close() error { b.closed = true; return nil }

// A database that did not answer replaces the 401, whose connection is given back.
func TestUndecidedUnauthorized_DatabaseAway(t *testing.T) {
	body := &closableBody{Reader: strings.NewReader("expired")}
	err := UndecidedUnauthorized(&http.Response{StatusCode: http.StatusUnauthorized, Body: body}, driver.ErrBadConn)

	require.ErrorIs(t, err, driver.ErrBadConn)
	assert.NotContains(t, err.Error(), "401")
	left, readErr := io.ReadAll(body)
	require.NoError(t, readErr)
	assert.Empty(t, left, "drained")
	assert.True(t, body.closed)
}

// Any other outcome leaves the response to the caller, untouched.
func TestUndecidedUnauthorized_TheResponseStands(t *testing.T) {
	for name, lookupErr := range map[string]error{
		"no error": nil, "a secret that does not open": errors.New("opening provider account a1.secret"),
		"cancelled": context.Canceled, "a deadline nobody marked": context.DeadlineExceeded,
	} {
		t.Run(name, func(t *testing.T) {
			body := &closableBody{Reader: strings.NewReader("expired")}
			require.NoError(t, UndecidedUnauthorized(&http.Response{Body: body}, lookupErr))
			left, err := io.ReadAll(body)
			require.NoError(t, err)
			assert.Equal(t, "expired", string(left))
			assert.False(t, body.closed)
		})
	}
}
