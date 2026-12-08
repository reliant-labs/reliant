package obsbackend

import (
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
)

// The reason codes a refused control-plane read carries in an obs verb's
// failure document (reason_code), so an agent branches on the refusal instead
// of parsing the message. quota_exhausted and rate_limited are the codes obs
// check already reports for the same refusals.
const (
	// ReasonQuotaExhausted: the org's observability query quota is spent;
	// another read succeeds once it refills (retry_at).
	ReasonQuotaExhausted = "quota_exhausted"
	// ReasonRateLimited: this caller is throttled (its own request budget, or
	// too many of its reads in flight); another read succeeds shortly.
	ReasonRateLimited = "rate_limited"
	// ReasonTooMuchData: the read touches more data than one query may.
	// Asking again never helps; a narrower read does.
	ReasonTooMuchData = "too_much_data"
)

// Refusal reads err as a ResourceExhausted refusal. code is its reason code;
// retryAt is when another read can succeed, zero when the control plane did
// not say or when waiting never helps (too much data). ok is false for every
// other failure.
func Refusal(err error, now time.Time) (code string, retryAt time.Time, ok bool) {
	f := FailureOf(err)
	if f.Code != cloud.CodeResourceExhausted {
		return "", time.Time{}, false
	}
	switch f.Class {
	case ClassTooMuchData:
		return ReasonTooMuchData, time.Time{}, true
	case ClassRateLimited, ClassInFlight:
		code = ReasonRateLimited
	default:
		code = ReasonQuotaExhausted
	}
	switch {
	case !f.ResetsAt.IsZero():
		retryAt = f.ResetsAt
	case f.RetryAfter > 0:
		retryAt = now.Add(f.RetryAfter).UTC()
	}
	return code, retryAt, true
}

// exhaustedMessage says which limit refused a read and what to do about it.
// Every ResourceExhausted used to read "the query quota is exhausted; retry
// later", which sent a caller refused for too much data to retry a read that
// can never pass, and one throttled for seconds to wait out an hour.
func exhaustedMessage(f Failure) string {
	when := func(fallback string) string {
		switch {
		case !f.ResetsAt.IsZero():
			return "; it refills at " + f.ResetsAt.UTC().Format(time.RFC3339)
		case f.RetryAfter > 0:
			return "; retry in " + f.RetryAfter.String()
		}
		return "; " + fallback
	}
	switch f.Class {
	case ClassTooMuchData:
		return "the read touches more data than one query may; narrow it (a shorter --since, a --service, a filter) rather than retrying"
	case ClassRateLimited:
		return "the control plane is throttling this caller" + when("retry shortly")
	case ClassInFlight:
		return "too many of this caller's reads are in flight at once" + when("retry when one finishes")
	}
	return "the control plane's query quota is exhausted" + when("retry later")
}
