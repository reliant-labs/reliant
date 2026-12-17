// Package conversions reports a product's conversions (a signup, an
// activation, a first payment) to ad platforms server-side, so their bidding
// optimises on what really happened rather than on a browser pixel.
//
// # Shape
//
// A [Conversion] is platform-neutral: the product event, when it happened,
// an EventID that is the dedup and idempotency key, the ad click ids the
// visit arrived with (Google's gclid, gbraid and wbraid; Meta's fbc), the
// person's email, phone and opaque id in PLAINTEXT, and an optional value.
// A [Mapping] says which platform conversion each product event is reported
// as (the twin of KCL `forge.Goal.ad_conversions`). A [Sender] uploads one
// conversion to one platform action: [GoogleAds] (click conversions, with
// enhanced-conversion user identifiers) and [Meta] (the Conversions API).
// A [Dispatcher] sends a conversion to every action its event maps to,
// rate-limited per platform and retried on transient failures.
//
// # Personal data
//
// Email, phone and external id are hashed (SHA-256 of each platform's own
// normalisation, [HashEmailGoogle], [HashEmailMeta], [HashPhoneGoogle],
// [HashPhoneMeta], [HashExternalID]) inside the Sender, at send time, and
// the plaintext never leaves the process: it is in no request, error or log
// line. Keep it that way upstream too: load the email from your users table
// when the conversion is sent, never store it hashed in an analytics store,
// and never put a click id on a product event (forge/pkg/observe drops values
// that look personal; a click id identifies a click).
//
// # Consent
//
// [Conversion.Consent] is the person's ad-measurement consent. A Dispatcher
// refuses a conversion without it ([ErrNoConsent]) before any request, so a
// caller cannot forget the check; Google uploads carry it as
// `consent.adUserData = GRANTED`.
//
// # Idempotency and retries
//
// EventID is sent as Google's `orderId` and Meta's `event_id`, which both
// platforms deduplicate on, so a retry, or a redelivery from the caller's
// queue, is not counted twice. A [*SendError] says whether a failure is
// retryable (a network error, 429 or 5xx, with the server's Retry-After) or
// permanent (a rejected conversion, bad credentials). [Dispatcher.Send]
// retries the retryable ones in process with forge/pkg/retry; a caller with
// a durable queue can instead give it one attempt and reschedule the row
// with [Retryable] and [retry.RetryAfterOf].
package conversions
