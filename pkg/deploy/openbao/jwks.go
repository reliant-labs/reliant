package openbao

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"

	jose "github.com/go-jose/go-jose/v4"
)

// pemFromJWKS turns a cluster's JSON Web Key Set into the PEM public keys a JWT
// auth mount verifies against. Only public RSA and EC keys are accepted: a set
// holding anything else is refused rather than partly used, so a private key
// pasted into a declaration never reaches the store's configuration.
func pemFromJWKS(raw string) ([]string, error) {
	var set jose.JSONWebKeySet
	if err := json.Unmarshal([]byte(raw), &set); err != nil {
		return nil, fmt.Errorf("not a JSON Web Key Set: %w", err)
	}
	var keys []string
	for i, k := range set.Keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		if !k.IsPublic() {
			return nil, fmt.Errorf("key %d is not a public key: declare the output of `kubectl get --raw /openid/v1/jwks`", i)
		}
		der, err := x509.MarshalPKIXPublicKey(k.Key)
		if err != nil {
			return nil, fmt.Errorf("key %d is not an RSA or EC key: %w", i, err)
		}
		keys = append(keys, string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})))
	}
	if len(keys) == 0 {
		return nil, errors.New("the set holds no signing key")
	}
	return keys, nil
}
