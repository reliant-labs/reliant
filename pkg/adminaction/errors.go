package adminaction

import (
	"fmt"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// Refusals: why a call is refused. Each is the svcerr reason (svcerr.ReasonOf, and
// the x-forge-error-reason header on the wire) of the refusal, so the control
// plane and tests route on it rather than on message text.
const (
	// RefusalMissingToken: no "Authorization: Bearer" operator token.
	RefusalMissingToken = "operator_token_missing"
	// RefusalMalformed: not a well-formed JWS, or claims of the wrong shape.
	RefusalMalformed = "token_malformed"
	// RefusalType: the typ header is not forge-operator+jwt.
	RefusalType = "typ_invalid"
	// RefusalAlgorithm: alg is not ES256 (none, HS256 and RS256 included).
	RefusalAlgorithm = "alg_invalid"
	// RefusalUnknownKey: no delivered key has the token's kid (another env's
	// key, a retired one, or none named).
	RefusalUnknownKey = "kid_unknown"
	// RefusalSignature: the signature does not verify.
	RefusalSignature = "signature_invalid"
	// RefusalKeysUnavailable: no fresh JWKS snapshot (absent, stale,
	// malformed): admin access is off until keys are delivered.
	RefusalKeysUnavailable = "admin_keys_stale"
	// RefusalIssuer: iss is not this env's admin-actions issuer.
	RefusalIssuer = "iss_mismatch"
	// RefusalAudience: aud is not this env.
	RefusalAudience = "aud_mismatch"
	// RefusalExpired: exp has passed (beyond the leeway).
	RefusalExpired = "token_expired"
	// RefusalNotYetValid: nbf or iat lies in the future beyond the leeway.
	RefusalNotYetValid = "token_not_yet_valid"
	// RefusalLifetime: exp − iat is more than MaxTTL, or a required time
	// claim is missing.
	RefusalLifetime = "token_lifetime_invalid"
	// RefusalProcedure: the token is for another procedure than the one called.
	RefusalProcedure = "proc_mismatch"
	// RefusalNotAdmin: the procedure is not an admin action.
	RefusalNotAdmin = "proc_not_admin"
	// RefusalBodyHash: the request body is not the one the token was minted for.
	RefusalBodyHash = "req_hash_mismatch"
	// RefusalReleaseSkew: the token was minted from another release's manifest.
	RefusalReleaseSkew = "release_skew"
	// RefusalInstance: the token targets another pod, or the default replay
	// store cannot enforce its instance binding.
	RefusalInstance = "inst_mismatch"
	// RefusalReplay: the token's jti was already used.
	RefusalReplay = "jti_reused"
	// RefusalReplayCacheFull: the single-use cache is full; refused rather
	// than evicting a live jti.
	RefusalReplayCacheFull = "jti_cache_full"
	// RefusalImpersonation: the token impersonates a user and the procedure
	// or the env does not allow it.
	RefusalImpersonation = "impersonation_not_allowed"
	// RefusalRole: none of the operator's roles may run the procedure.
	RefusalRole = "role_not_allowed"
	// RefusalDryRun: the dry-run header and the token's dry claim disagree,
	// or the procedure does not support dry runs.
	RefusalDryRun = "dry_run_invalid"
	// RefusalRequest: the request is not a POST of uncompressed
	// application/json within the size limit.
	RefusalRequest = "admin_request_invalid"
	// RefusalUserCredential: the call also carries a user's credential.
	RefusalUserCredential = "user_credential_on_admin_call"
)

func unauthenticated(reason, format string, args ...any) error {
	return svcerr.WithReason(svcerr.Unauthenticated(fmt.Sprintf(format, args...)), reason)
}

func permissionDenied(reason, format string, args ...any) error {
	return svcerr.WithReason(svcerr.PermissionDenied(fmt.Sprintf(format, args...)), reason)
}

func failedPrecondition(reason, format string, args ...any) error {
	return svcerr.WithReason(svcerr.FailedPrecondition(fmt.Sprintf(format, args...)), reason)
}

func invalidArgument(reason, format string, args ...any) error {
	return svcerr.WithReason(svcerr.InvalidArgument(fmt.Sprintf(format, args...)), reason)
}

func unavailable(reason, format string, args ...any) error {
	return svcerr.WithReason(svcerr.Unavailable(fmt.Sprintf(format, args...)), reason)
}
