// Copyright (c) 2026 Reliant Labs
package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/reliant-labs/reliant/internal/auth/authmetrics"
)

// InternalServiceSecretMinLen is the least a second value may be, in bytes,
// and the least the current one may be while a second one is set.
const InternalServiceSecretMinLen = 32

// InternalServiceKeys is what a server verifies internal-service calls with:
// the current value and, optionally, a second one, so that the value can be
// changed without an interruption. It never signs: SignInternalServiceToken
// takes the current value alone.
type InternalServiceKeys struct {
	current, secondary string
	verifications      authmetrics.InternalServiceVerifications
	// now is the clock a token's times are judged by.
	now func() time.Time
}

// NewInternalServiceKeys checks the two configured values, given as
// configured. An empty secondary, or one equal to current, is no second value:
// current is then taken with the white space around it removed, as signers
// read it, and whatever its length. With a second value, both must be at least
// InternalServiceSecretMinLen bytes and neither may begin or end with white
// space. An error names the variable at fault and never holds a value.
func NewInternalServiceKeys(current, secondary string) (*InternalServiceKeys, error) {
	if secondary != "" && secondary == current {
		slog.Info("INTERNAL_SERVICE_SECRET_SECONDARY equals INTERNAL_SERVICE_SECRET: one value is accepted")
		secondary = ""
	}
	if secondary == "" {
		current = strings.TrimSpace(current)
	} else {
		for _, v := range []struct{ name, value string }{
			{"INTERNAL_SERVICE_SECRET", current},
			{"INTERNAL_SERVICE_SECRET_SECONDARY", secondary},
		} {
			switch {
			case strings.TrimSpace(v.value) != v.value:
				return nil, fmt.Errorf("internal-service auth: %s begins or ends with white space, and a second value is set", v.name)
			case len(v.value) < InternalServiceSecretMinLen:
				return nil, fmt.Errorf("internal-service auth: %s is shorter than %d bytes, and a second value is set", v.name, InternalServiceSecretMinLen)
			}
		}
	}
	return &InternalServiceKeys{
		current:       current,
		secondary:     secondary,
		verifications: authmetrics.NewInternalServiceVerifications(),
		now:           time.Now,
	}, nil
}

// Configured reports whether there is a value to verify with. A nil k has
// none.
func (k *InternalServiceKeys) Configured() bool { return k != nil && k.current != "" }

// ValidBearer reports whether header is "Bearer <token>" for a live
// internal-service token signed with an accepted value:
// SignInternalServiceToken's claims (HS256, sub internal-service, role admin,
// iss control-plane, aud authenticated), issued at most
// InternalServiceTokenTTL ago and living no longer than that. It is what
// reliant's internal-service routes accept (control-plane's /internal/* calls
// and the worker's GTM asset relay), never a user's credential. With no value
// configured it accepts nothing.
//
// The second value is tried only when the signature does not match the current
// one, so every other check is the same for both.
func (k *InternalServiceKeys) ValidBearer(ctx context.Context, header string) bool {
	token, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || !k.Configured() {
		return false
	}
	secondary := false
	err := k.verify(token, k.current)
	if errors.Is(err, jwt.ErrTokenSignatureInvalid) && k.secondary != "" {
		secondary = true
		err = k.verify(token, k.secondary)
	}
	if err != nil {
		return false
	}
	k.verifications.Count(ctx, secondary)
	return true
}

var errNotInternalService = errors.New("internal-service auth: not a live internal-service token")

func (k *InternalServiceKeys) verify(raw, secret string) error {
	claims := jwt.MapClaims{}
	token, err := jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) { return []byte(secret), nil }, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer("control-plane"), jwt.WithAudience("authenticated"), jwt.WithExpirationRequired(), jwt.WithIssuedAt(), jwt.WithTimeFunc(k.now))
	if err != nil {
		return err
	}
	if !token.Valid || claims["sub"] != InternalServiceSubject || claims["role"] != InternalServiceRole {
		return errNotInternalService
	}
	iat, err := claims.GetIssuedAt()
	if err != nil || iat == nil {
		return errNotInternalService
	}
	exp, err := claims.GetExpirationTime()
	if err != nil || exp == nil {
		return errNotInternalService
	}
	if !exp.After(iat.Time) || exp.Sub(iat.Time) > InternalServiceTokenTTL || k.now().Sub(iat.Time) > InternalServiceTokenTTL {
		return errNotInternalService
	}
	return nil
}
