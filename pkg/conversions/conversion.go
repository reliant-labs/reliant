package conversions

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/money"
)

// Platform names an ad platform. The values are KCL `forge.AdConversion.platform`'s.
type Platform string

const (
	// PlatformGoogleAds is Google Ads: click conversions uploaded through the
	// Google Ads API.
	PlatformGoogleAds Platform = "google_ads"
	// PlatformMeta is Meta (Facebook, Instagram): the Conversions API.
	PlatformMeta Platform = "meta"
)

// Platforms lists every platform this package sends to, in a stable order.
func Platforms() []Platform { return []Platform{PlatformGoogleAds, PlatformMeta} }

// Valid reports whether p is a platform this package sends to.
func (p Platform) Valid() bool { return p == PlatformGoogleAds || p == PlatformMeta }

// ClickIDs are the ad click ids a visit arrived with. Each is opaque.
type ClickIDs struct {
	// GCLID is Google's click id.
	GCLID string `json:"gclid,omitempty"`
	// GBRAID is Google's app-to-web click id (iOS).
	GBRAID string `json:"gbraid,omitempty"`
	// WBRAID is Google's web-to-app click id (iOS).
	WBRAID string `json:"wbraid,omitempty"`
	// FBC is Meta's click id in its `fbc` form, `fb.1.<ms>.<fbclid>`.
	FBC string `json:"fbc,omitempty"`
}

// Empty reports whether c names no click.
func (c ClickIDs) Empty() bool { return c == ClickIDs{} }

var (
	googleClickRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)
	fbcRE         = regexp.MustCompile(`^fb\.[0-9]\.[0-9]{10,13}\.[A-Za-z0-9_-]{1,256}$`)
	eventRE       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
	eventIDRE     = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)
	googleActRE   = regexp.MustCompile(`^customers/[0-9]+/conversionActions/[0-9]+$`)
)

// Clean returns c with every malformed id dropped.
func (c ClickIDs) Clean() ClickIDs {
	keep := func(re *regexp.Regexp, v string) string {
		v = strings.TrimSpace(v)
		if re.MatchString(v) {
			return v
		}
		return ""
	}
	return ClickIDs{
		GCLID:  keep(googleClickRE, c.GCLID),
		GBRAID: keep(googleClickRE, c.GBRAID),
		WBRAID: keep(googleClickRE, c.WBRAID),
		FBC:    keep(fbcRE, c.FBC),
	}
}

// FBCFromFBCLID is Meta's `fbc` for a raw fbclid first seen at t; "" for
// anything that is not a click id.
func FBCFromFBCLID(fbclid string, t time.Time) string {
	fbclid = strings.TrimSpace(fbclid)
	if !googleClickRE.MatchString(fbclid) || t.IsZero() {
		return ""
	}
	return fmt.Sprintf("fb.1.%d.%s", t.UnixMilli(), fbclid)
}

// Conversion is one conversion, platform-neutral.
type Conversion struct {
	// Event is the product event the conversion is (`user_signed_up`).
	Event string
	// EventID is the dedup and idempotency key: the same conversion always
	// has the same EventID (derive it from the event and the user, or the
	// order), and a platform counts it once. 1–64 of [A-Za-z0-9_.:-].
	EventID string
	// Time is when the conversion happened.
	Time time.Time
	// ClickIDs are the ad clicks the person's visit arrived with.
	ClickIDs ClickIDs
	// Email, Phone and ExternalID identify the person, in PLAINTEXT. They
	// are hashed by the Sender at send time and never leave the process
	// unhashed. Phone is E.164 (`+14155550100`); anything else is dropped.
	// ExternalID is your own opaque user id.
	Email      string
	Phone      string
	ExternalID string
	// Value is what the conversion is worth; the zero Money sends none.
	Value money.Money
	// Consent is the person's consent to ad measurement. A Dispatcher sends
	// nothing without it.
	Consent bool
	// SourceURL, UserAgent and ClientIP describe the browser the conversion
	// came from, when known (Meta matches better with them, and requires the
	// user agent for a website event).
	SourceURL string
	UserAgent string
	ClientIP  string
}

// ErrNoConsent is a conversion without the person's ad-measurement consent.
var ErrNoConsent = errors.New("conversions: no ad-measurement consent")

// Validate reports what makes c unsendable. It does not check consent.
func (c Conversion) Validate() error {
	var errs []error
	if !eventRE.MatchString(c.Event) {
		errs = append(errs, fmt.Errorf("event %q is not a product event name", c.Event))
	}
	if !eventIDRE.MatchString(c.EventID) {
		errs = append(errs, fmt.Errorf("event_id %q: want 1–64 of [A-Za-z0-9_.:-]", c.EventID))
	}
	if c.Time.IsZero() {
		errs = append(errs, errors.New("time is unset"))
	}
	if c.Value.IsNegative() {
		errs = append(errs, errors.New("value is negative"))
	}
	if !c.Value.IsZero() && c.Value.Currency() == "" {
		errs = append(errs, errors.New("value has no currency"))
	}
	return errors.Join(errs...)
}

// Action is one platform conversion a product event is reported as: KCL
// `forge.AdConversion`.
type Action struct {
	Platform Platform `json:"platform"`
	// Action is the platform's name for the conversion: a Google Ads
	// conversion action resource name (`customers/1/conversionActions/2`),
	// or a Meta event name (`CompleteRegistration`).
	Action string `json:"action"`
}

// Validate reports what makes a unusable.
func (a Action) Validate() error {
	if !a.Platform.Valid() {
		return fmt.Errorf("platform %q: want one of %v", a.Platform, Platforms())
	}
	act := strings.TrimSpace(a.Action)
	if act == "" || act != a.Action || len(act) > 256 {
		return fmt.Errorf("%s action %q: want a non-empty name of at most 256 characters, no surrounding whitespace", a.Platform, a.Action)
	}
	if a.Platform == PlatformGoogleAds && !googleActRE.MatchString(act) {
		return fmt.Errorf("google_ads action %q is not a conversion action resource name (customers/<id>/conversionActions/<id>)", a.Action)
	}
	return nil
}

// Mapping maps a product event to the platform conversions it is reported
// as, at most one per platform: the event goals' `ad_conversions`.
type Mapping map[string][]Action

// Validate reports every problem in m.
func (m Mapping) Validate() error {
	var errs []error
	events := make([]string, 0, len(m))
	for ev := range m {
		events = append(events, ev)
	}
	sort.Strings(events)
	for _, ev := range events {
		if !eventRE.MatchString(ev) {
			errs = append(errs, fmt.Errorf("event %q is not a product event name", ev))
		}
		seen := map[Platform]bool{}
		for _, a := range m[ev] {
			if err := a.Validate(); err != nil {
				errs = append(errs, fmt.Errorf("event %q: %w", ev, err))
				continue
			}
			if seen[a.Platform] {
				errs = append(errs, fmt.Errorf("event %q names platform %s twice", ev, a.Platform))
			}
			seen[a.Platform] = true
		}
	}
	return errors.Join(errs...)
}

// Actions are the platform conversions event is reported as, in platform order.
func (m Mapping) Actions(event string) []Action {
	out := append([]Action(nil), m[event]...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Platform < out[j].Platform })
	return out
}
