package controlplaneroutes

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/secretexec"
)

// NewSecretExecRedeemHandler is the controller-only route that redeems a
// run_with_secrets ticket (secretexec.RedeemPath). Like the hosted HTTP
// redeem route it accepts only the short-lived internal-service JWT, never a
// user JWT or API key; an absent shared secret or store leaves it closed.
// Every denial is the same 403, and nothing of the request is logged.
func NewSecretExecRedeemHandler(store secretexec.Store, keys *auth.InternalServiceKeys) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if store == nil || !keys.ValidBearer(r.Context(), r.Header.Get("Authorization")) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		var request secretexec.RedeemRequest
		if err := decoder.Decode(&request); err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		metadata, err := secretexec.Redeem(r.Context(), store, request)
		if err != nil {
			http.Error(w, "ticket denied", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(metadata)
	})
}
