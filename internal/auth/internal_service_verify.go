// Copyright (c) 2026 Reliant Labs
package auth

import (
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// ValidInternalServiceBearer reports whether header is "Bearer <token>" for
// a live internal-service token over secret: SignInternalServiceToken's
// claims (HS256, sub internal-service, role admin, iss control-plane, aud
// authenticated), issued at most InternalServiceTokenTTL ago and living no
// longer than that. It is what reliant's internal-service routes accept
// (control-plane's /internal/* calls and the worker's GTM asset relay),
// never a user's credential. An empty secret accepts nothing.
func ValidInternalServiceBearer(header, secret string) bool {
	if secret == "" || !strings.HasPrefix(header, "Bearer ") {
		return false
	}
	claims := jwt.MapClaims{}
	token, err := jwt.ParseWithClaims(strings.TrimPrefix(header, "Bearer "), claims, func(*jwt.Token) (any, error) { return []byte(secret), nil }, jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer("control-plane"), jwt.WithAudience("authenticated"), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
	if err != nil || !token.Valid || claims["sub"] != InternalServiceSubject || claims["role"] != InternalServiceRole {
		return false
	}
	iat, err := claims.GetIssuedAt()
	if err != nil || iat == nil {
		return false
	}
	exp, err := claims.GetExpirationTime()
	if err != nil || exp == nil {
		return false
	}
	return exp.After(iat.Time) && exp.Sub(iat.Time) <= InternalServiceTokenTTL && time.Since(iat.Time) <= InternalServiceTokenTTL
}
