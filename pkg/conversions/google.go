package conversions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// DefaultGoogleAdsAPIVersion is the Google Ads API version GoogleAds calls
// unless GoogleAdsConfig.APIVersion names another. Google sunsets a version
// about a year after its release; move this forward with it.
const DefaultGoogleAdsAPIVersion = "v24"

// DefaultGoogleAdsEndpoint is the Google Ads API's REST base URL.
const DefaultGoogleAdsEndpoint = "https://googleads.googleapis.com"

var customerIDRE = regexp.MustCompile(`^[0-9]{10}$`)

// GoogleAdsConfig is what a Google Ads click-conversion upload needs.
type GoogleAdsConfig struct {
	// DeveloperToken is the Google Ads API developer token (Basic access
	// or better) of the manager account the calls are made under.
	DeveloperToken string
	// CustomerID is the advertiser account the conversions belong to,
	// 10 digits (dashes are removed).
	CustomerID string
	// LoginCustomerID is the manager account the call is made through,
	// when access to CustomerID comes from one. Optional.
	LoginCustomerID string
	// TokenSource mints OAuth access tokens with the
	// https://www.googleapis.com/auth/adwords scope, e.g. GoogleRefreshTokenSource.
	TokenSource oauth2.TokenSource
	// APIVersion overrides DefaultGoogleAdsAPIVersion (`v24`).
	APIVersion string
	// Endpoint overrides DefaultGoogleAdsEndpoint (tests).
	Endpoint string
	// HTTPClient is the client calls go through; nil is http.DefaultClient.
	HTTPClient *http.Client
	// ValidateOnly asks Google to validate each upload without recording
	// it: a dry run.
	ValidateOnly bool
}

// GoogleAdsScope is the OAuth scope the Google Ads API needs.
const GoogleAdsScope = "https://www.googleapis.com/auth/adwords"

// GoogleRefreshTokenSource mints access tokens from an OAuth client's id and
// secret and a refresh token granted the GoogleAdsScope.
func GoogleRefreshTokenSource(ctx context.Context, clientID, clientSecret, refreshToken string) oauth2.TokenSource {
	cfg := &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		Endpoint: oauth2.Endpoint{
			AuthURL:  "https://accounts.google.com/o/oauth2/auth",
			TokenURL: "https://oauth2.googleapis.com/token",
		},
		Scopes: []string{GoogleAdsScope},
	}
	return cfg.TokenSource(ctx, &oauth2.Token{RefreshToken: refreshToken})
}

// GoogleAds uploads click conversions through the Google Ads API
// (`customers/{id}:uploadClickConversions`). A conversion with a gclid,
// gbraid or wbraid is attributed to that click; one with none but a hashed
// email or phone is an enhanced conversion for leads, which Google matches to
// the person's ad interactions. One with neither is refused before a request.
type GoogleAds struct {
	cfg        GoogleAdsConfig
	customerID string
	login      string
}

// NewGoogleAds checks cfg and returns the Sender.
func NewGoogleAds(cfg GoogleAdsConfig) (*GoogleAds, error) {
	g := &GoogleAds{cfg: cfg}
	var errs []error
	if strings.TrimSpace(cfg.DeveloperToken) == "" {
		errs = append(errs, errors.New("DeveloperToken is unset"))
	}
	g.customerID = strings.ReplaceAll(strings.TrimSpace(cfg.CustomerID), "-", "")
	if !customerIDRE.MatchString(g.customerID) {
		errs = append(errs, fmt.Errorf("CustomerID %q: want 10 digits", cfg.CustomerID))
	}
	if cfg.LoginCustomerID != "" {
		g.login = strings.ReplaceAll(strings.TrimSpace(cfg.LoginCustomerID), "-", "")
		if !customerIDRE.MatchString(g.login) {
			errs = append(errs, fmt.Errorf("LoginCustomerID %q: want 10 digits", cfg.LoginCustomerID))
		}
	}
	if cfg.TokenSource == nil {
		errs = append(errs, errors.New("TokenSource is unset"))
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("conversions: google ads: %w", err)
	}
	if g.cfg.APIVersion == "" {
		g.cfg.APIVersion = DefaultGoogleAdsAPIVersion
	}
	if g.cfg.Endpoint == "" {
		g.cfg.Endpoint = DefaultGoogleAdsEndpoint
	}
	if g.cfg.HTTPClient == nil {
		g.cfg.HTTPClient = http.DefaultClient
	}
	return g, nil
}

// Platform is PlatformGoogleAds.
func (g *GoogleAds) Platform() Platform { return PlatformGoogleAds }

// GoogleClickConversion is one ClickConversion of an upload, in the REST
// API's JSON. Exported so a caller can inspect what is sent (tests, a dry
// run); build it with GoogleClickConversionFor.
type GoogleClickConversion struct {
	ConversionAction   string                 `json:"conversionAction"`
	ConversionDateTime string                 `json:"conversionDateTime"`
	GCLID              string                 `json:"gclid,omitempty"`
	GBRAID             string                 `json:"gbraid,omitempty"`
	WBRAID             string                 `json:"wbraid,omitempty"`
	OrderID            string                 `json:"orderId"`
	ConversionValue    *float64               `json:"conversionValue,omitempty"`
	CurrencyCode       string                 `json:"currencyCode,omitempty"`
	UserIdentifiers    []GoogleUserIdentifier `json:"userIdentifiers,omitempty"`
	Consent            *GoogleConsent         `json:"consent,omitempty"`
}

// GoogleUserIdentifier is one hashed identifier; exactly one field is set.
type GoogleUserIdentifier struct {
	HashedEmail       string `json:"hashedEmail,omitempty"`
	HashedPhoneNumber string `json:"hashedPhoneNumber,omitempty"`
}

// GoogleConsent is a click conversion's consent.
type GoogleConsent struct {
	AdUserData string `json:"adUserData"`
}

// ErrNoMatchKey is a conversion a platform could not attribute: no click id
// and no email or phone.
var ErrNoMatchKey = errors.New("conversions: no click id, email or phone to match the conversion on")

// googleTimeLayout is Google's conversion time: `yyyy-mm-dd hh:mm:ss+hh:mm`.
const googleTimeLayout = "2006-01-02 15:04:05-07:00"

// GoogleClickConversionFor builds the ClickConversion action is uploaded as.
// Personal data is hashed here. One click id is sent: gclid, else gbraid,
// else wbraid, as Google requires.
func GoogleClickConversionFor(action string, c Conversion) (GoogleClickConversion, error) {
	ids := c.ClickIDs.Clean()
	cc := GoogleClickConversion{
		ConversionAction:   action,
		ConversionDateTime: c.Time.Format(googleTimeLayout),
		OrderID:            c.EventID,
	}
	switch {
	case ids.GCLID != "":
		cc.GCLID = ids.GCLID
	case ids.GBRAID != "":
		cc.GBRAID = ids.GBRAID
	case ids.WBRAID != "":
		cc.WBRAID = ids.WBRAID
	}
	if h := HashEmailGoogle(c.Email); h != "" {
		cc.UserIdentifiers = append(cc.UserIdentifiers, GoogleUserIdentifier{HashedEmail: h})
	}
	if h := HashPhoneGoogle(c.Phone); h != "" {
		cc.UserIdentifiers = append(cc.UserIdentifiers, GoogleUserIdentifier{HashedPhoneNumber: h})
	}
	if cc.GCLID == "" && cc.GBRAID == "" && cc.WBRAID == "" && len(cc.UserIdentifiers) == 0 {
		return GoogleClickConversion{}, ErrNoMatchKey
	}
	if !c.Value.IsZero() {
		v := c.Value.Float64()
		cc.ConversionValue = &v
		cc.CurrencyCode = string(c.Value.Currency())
	}
	if c.Consent {
		cc.Consent = &GoogleConsent{AdUserData: "GRANTED"}
	}
	return cc, nil
}

type googleUploadRequest struct {
	Conversions    []GoogleClickConversion `json:"conversions"`
	PartialFailure bool                    `json:"partialFailure"`
	ValidateOnly   bool                    `json:"validateOnly,omitempty"`
}

type googleStatus struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Status  string `json:"status"`
}

type googleUploadResponse struct {
	PartialFailureError *googleStatus `json:"partialFailureError"`
}

type googleErrorResponse struct {
	Error googleStatus `json:"error"`
}

// Send uploads c as the conversion action named by its resource name.
func (g *GoogleAds) Send(ctx context.Context, action string, c Conversion) error {
	if err := (Action{Platform: PlatformGoogleAds, Action: action}).Validate(); err != nil {
		return fmt.Errorf("conversions: %w", err)
	}
	cc, err := GoogleClickConversionFor(action, c)
	if err != nil {
		return err
	}
	body, err := json.Marshal(googleUploadRequest{
		Conversions:    []GoogleClickConversion{cc},
		PartialFailure: true,
		ValidateOnly:   g.cfg.ValidateOnly,
	})
	if err != nil {
		return fmt.Errorf("conversions: google ads: encode: %w", err)
	}
	tok, err := g.cfg.TokenSource.Token()
	if err != nil {
		// A refused refresh token is not fixed by retrying; a network
		// failure to reach the token endpoint is.
		var re *oauth2.RetrieveError
		if errors.As(err, &re) && re.Response != nil && re.Response.StatusCode < 500 {
			return &SendError{Platform: PlatformGoogleAds, Status: re.Response.StatusCode, Message: "access token refused", err: errors.New(re.ErrorCode)}
		}
		return transportError(PlatformGoogleAds, fmt.Errorf("access token: %w", err))
	}
	url := fmt.Sprintf("%s/%s/customers/%s:uploadClickConversions", strings.TrimRight(g.cfg.Endpoint, "/"), g.cfg.APIVersion, g.customerID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("conversions: google ads: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	req.Header.Set("developer-token", g.cfg.DeveloperToken)
	if g.login != "" {
		req.Header.Set("login-customer-id", g.login)
	}
	resp, err := g.cfg.HTTPClient.Do(req)
	if err != nil {
		return transportError(PlatformGoogleAds, err)
	}
	defer resp.Body.Close()
	raw := readBody(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var er googleErrorResponse
		_ = json.Unmarshal(raw, &er)
		return statusError(PlatformGoogleAds, resp, er.Error.Message)
	}
	var ur googleUploadResponse
	if err := json.Unmarshal(raw, &ur); err != nil {
		return &SendError{Platform: PlatformGoogleAds, Status: resp.StatusCode, Message: "unreadable response", err: err}
	}
	if pf := ur.PartialFailureError; pf != nil && (pf.Code != 0 || pf.Message != "") {
		// The one conversion was rejected (an unknown click, a conversion
		// action it cannot belong to): the same upload fails again.
		return &SendError{Platform: PlatformGoogleAds, Status: resp.StatusCode, Message: pf.Message}
	}
	return nil
}

// googleTime is used by tests to read back a conversion time.
func googleTime(s string) (time.Time, error) { return time.Parse(googleTimeLayout, s) }
