package conversions

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/reliant-labs/forge/pkg/money"
	"github.com/reliant-labs/forge/pkg/retry"
	"github.com/reliant-labs/forge/pkg/retry/retrytest"
)

const (
	testEmail   = " Jane.Doe+ads@GMail.com "
	googleEmail = "janedoe@gmail.com"
	metaEmail   = "jane.doe+ads@gmail.com"
	gAction     = "customers/1234567890/conversionActions/42"
)

var at = time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC)

func conv() Conversion {
	return Conversion{
		Event:      "user_signed_up",
		EventID:    "user_signed_up:u_123",
		Time:       at,
		ClickIDs:   ClickIDs{GCLID: "Cj0KCQ-abc_1", FBC: "fb.1.1765794600000.IwAR2x"},
		Email:      testEmail,
		Phone:      "+1 (415) 555-0100",
		ExternalID: "u_123",
		Consent:    true,
	}
}

func TestHashing(t *testing.T) {
	if got, want := HashEmailGoogle(testEmail), sha256Hex(googleEmail); got != want {
		t.Errorf("HashEmailGoogle = %s, want sha256(%q)", got, googleEmail)
	}
	if got, want := HashEmailMeta(testEmail), sha256Hex(metaEmail); got != want {
		t.Errorf("HashEmailMeta = %s, want sha256(%q)", got, metaEmail)
	}
	if got := HashEmailGoogle("Jo.E@Example.com"); got != sha256Hex("jo.e@example.com") {
		t.Errorf("non-gmail dots must be kept: %s", got)
	}
	if got := HashPhoneGoogle("+1 (415) 555-0100"); got != sha256Hex("+14155550100") {
		t.Errorf("HashPhoneGoogle = %s", got)
	}
	if got := HashPhoneMeta("+1 (415) 555-0100"); got != sha256Hex("14155550100") {
		t.Errorf("HashPhoneMeta = %s", got)
	}
	for _, bad := range []string{"", "not-an-email", "a@", "@b.com", "a@b@c"} {
		if HashEmailGoogle(bad) != "" || HashEmailMeta(bad) != "" {
			t.Errorf("email %q must hash to empty", bad)
		}
	}
	for _, bad := range []string{"", "4155550100", "+0123456", "+12"} {
		if HashPhoneGoogle(bad) != "" || HashPhoneMeta(bad) != "" {
			t.Errorf("phone %q must hash to empty", bad)
		}
	}
	if HashExternalID(" u_1 ") != sha256Hex("u_1") || HashExternalID(" ") != "" {
		t.Error("HashExternalID")
	}
}

func TestMappingValidate(t *testing.T) {
	ok := Mapping{"user_signed_up": {{PlatformGoogleAds, gAction}, {PlatformMeta, "CompleteRegistration"}}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, m := range map[string]Mapping{
		"unknown platform": {"e": {{Platform: "tiktok", Action: "x"}}},
		"google label":     {"e": {{PlatformGoogleAds, "Sign-up"}}},
		"twice":            {"e": {{PlatformMeta, "Lead"}, {PlatformMeta, "CompleteRegistration"}}},
		"bad event":        {"bad event": {{PlatformMeta, "Lead"}}},
		"blank action":     {"e": {{PlatformMeta, " "}}},
	} {
		if m.Validate() == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	got := ok.Actions("user_signed_up")
	if len(got) != 2 || got[0].Platform != PlatformGoogleAds || got[1].Platform != PlatformMeta {
		t.Errorf("Actions order = %v", got)
	}
}

func TestFBCFromFBCLID(t *testing.T) {
	if got := FBCFromFBCLID("IwAR2x", at); got != "fb.1.1797330600000.IwAR2x" {
		t.Errorf("got %q", got)
	}
	if FBCFromFBCLID("a b", at) != "" || FBCFromFBCLID("x", time.Time{}) != "" {
		t.Error("malformed fbclid must give empty")
	}
}

func TestGoogleClickConversionFor(t *testing.T) {
	c := conv()
	c.ClickIDs.GBRAID = "gb1"
	c.Value = money.FromCents(2500, "USD")
	cc, err := GoogleClickConversionFor(gAction, c)
	if err != nil {
		t.Fatal(err)
	}
	if cc.GCLID != "Cj0KCQ-abc_1" || cc.GBRAID != "" {
		t.Errorf("exactly one click id, gclid first: %+v", cc)
	}
	if cc.OrderID != c.EventID {
		t.Errorf("orderId = %q, want the event id", cc.OrderID)
	}
	if got, err := googleTime(cc.ConversionDateTime); err != nil || !got.Equal(at) {
		t.Errorf("conversionDateTime %q: %v", cc.ConversionDateTime, err)
	}
	if cc.ConversionValue == nil || *cc.ConversionValue != 25 || cc.CurrencyCode != "USD" {
		t.Errorf("value = %v %s", cc.ConversionValue, cc.CurrencyCode)
	}
	if len(cc.UserIdentifiers) != 2 || cc.UserIdentifiers[0].HashedEmail != sha256Hex(googleEmail) {
		t.Errorf("user identifiers = %+v", cc.UserIdentifiers)
	}
	if cc.Consent == nil || cc.Consent.AdUserData != "GRANTED" {
		t.Error("consent must be GRANTED")
	}

	lead := conv()
	lead.ClickIDs = ClickIDs{}
	cc, err = GoogleClickConversionFor(gAction, lead)
	if err != nil || cc.GCLID != "" || len(cc.UserIdentifiers) == 0 {
		t.Errorf("enhanced conversion for leads: %+v %v", cc, err)
	}

	none := conv()
	none.ClickIDs, none.Email, none.Phone = ClickIDs{}, "", ""
	if _, err := GoogleClickConversionFor(gAction, none); !errors.Is(err, ErrNoMatchKey) {
		t.Errorf("no match key: %v", err)
	}
}

func TestMetaEventFor(t *testing.T) {
	ev, err := MetaEventFor("CompleteRegistration", conv())
	if err != nil {
		t.Fatal(err)
	}
	if ev.EventID != "user_signed_up:u_123" || ev.EventTime != at.Unix() || ev.ActionSource != "system_generated" {
		t.Errorf("event = %+v", ev)
	}
	if ev.UserData.FBC != "fb.1.1765794600000.IwAR2x" || ev.UserData.Email[0] != sha256Hex(metaEmail) ||
		ev.UserData.Phone[0] != sha256Hex("14155550100") || ev.UserData.ExternalID[0] != sha256Hex("u_123") {
		t.Errorf("user data = %+v", ev.UserData)
	}
	web := conv()
	web.UserAgent, web.ClientIP, web.SourceURL = "Mozilla/5.0", "203.0.113.9", "https://app.example.com/signup"
	ev, _ = MetaEventFor("CompleteRegistration", web)
	if ev.ActionSource != "website" || ev.UserData.ClientUserAgent == "" || ev.EventSourceURL == "" {
		t.Errorf("website event = %+v", ev)
	}
}

// plaintext lists what must never appear in a request: the email, the
// phone and the external id as given (the event id is the caller's opaque key).
var plaintext = []string{"jane", "Jane", "415", "GMail", `"u_123"`}

func TestGoogleAdsSend(t *testing.T) {
	var got struct {
		path, auth, dev, login string
		body                   []byte
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.path, got.auth = r.URL.Path, r.Header.Get("Authorization")
		got.dev, got.login = r.Header.Get("developer-token"), r.Header.Get("login-customer-id")
		got.body, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"results":[{"gclid":"x"}]}`))
	}))
	defer srv.Close()
	g, err := NewGoogleAds(GoogleAdsConfig{
		DeveloperToken: "dev-tok", CustomerID: "123-456-7890", LoginCustomerID: "111-222-3333",
		TokenSource: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "acc"}),
		Endpoint:    srv.URL, HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Send(context.Background(), gAction, conv()); err != nil {
		t.Fatal(err)
	}
	if got.path != "/v24/customers/1234567890:uploadClickConversions" || got.auth != "Bearer acc" || got.dev != "dev-tok" || got.login != "1112223333" {
		t.Errorf("request = %+v", got)
	}
	var req googleUploadRequest
	if err := json.Unmarshal(got.body, &req); err != nil || !req.PartialFailure || len(req.Conversions) != 1 {
		t.Fatalf("body %s: %v", got.body, err)
	}
	for _, p := range plaintext {
		if strings.Contains(string(got.body), p) {
			t.Errorf("request carries plaintext %q: %s", p, got.body)
		}
	}
}

func TestGoogleAdsPartialFailureIsPermanent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"partialFailureError":{"code":3,"message":"The click is too old."}}`))
	}))
	defer srv.Close()
	g, _ := NewGoogleAds(GoogleAdsConfig{DeveloperToken: "d", CustomerID: "1234567890",
		TokenSource: oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "a"}), Endpoint: srv.URL})
	err := g.Send(context.Background(), gAction, conv())
	if err == nil || Retryable(err) || !strings.Contains(err.Error(), "too old") {
		t.Errorf("err = %v", err)
	}
}

func TestNewGoogleAdsRefusesIncompleteConfig(t *testing.T) {
	if _, err := NewGoogleAds(GoogleAdsConfig{CustomerID: "12"}); err == nil {
		t.Error("want an error")
	}
	if _, err := NewMeta(MetaConfig{DatasetID: "abc"}); err == nil {
		t.Error("want an error")
	}
}

func TestMetaSend(t *testing.T) {
	var body []byte
	var path, query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, query = r.URL.Path, r.URL.RawQuery
		body, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"events_received":1}`))
	}))
	defer srv.Close()
	m, err := NewMeta(MetaConfig{DatasetID: "998877", AccessToken: "meta-secret", Endpoint: srv.URL, HTTPClient: srv.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Send(context.Background(), "CompleteRegistration", conv()); err != nil {
		t.Fatal(err)
	}
	if path != "/v24.0/998877/events" || strings.Contains(query, "meta-secret") {
		t.Errorf("path %q query %q: the token belongs in the body", path, query)
	}
	for _, p := range plaintext {
		if strings.Contains(string(body), p) {
			t.Errorf("request carries plaintext %q", p)
		}
	}
}

func TestMetaErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		status    int
		body      string
		retryable bool
	}{
		"throttled code": {400, `{"error":{"message":"rate limited","code":17}}`, true},
		"bad request":    {400, `{"error":{"message":"Invalid parameter meta-secret","code":100}}`, false},
		"server":         {503, `{}`, true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))
		m, _ := NewMeta(MetaConfig{DatasetID: "1", AccessToken: "meta-secret", Endpoint: srv.URL})
		err := m.Send(context.Background(), "Lead", conv())
		srv.Close()
		if err == nil || Retryable(err) != tc.retryable {
			t.Errorf("%s: err = %v, retryable = %v", name, err, Retryable(err))
		}
		if err != nil && strings.Contains(err.Error(), "meta-secret") {
			t.Errorf("%s: the token leaked into the error: %v", name, err)
		}
	}
}

type fakeSender struct {
	p     Platform
	calls atomic.Int32
	errs  []error
}

func (f *fakeSender) Platform() Platform { return f.p }
func (f *fakeSender) Send(context.Context, string, Conversion) error {
	n := int(f.calls.Add(1)) - 1
	if n < len(f.errs) {
		return f.errs[n]
	}
	return nil
}

func testRetry() retry.Policy {
	return retry.Policy{Backoff: retry.Backoff{Initial: time.Second, Max: time.Second}, MaxAttempts: 3, Clock: retrytest.NewClock(at)}
}

func TestDispatcher(t *testing.T) {
	g := &fakeSender{p: PlatformGoogleAds, errs: []error{&SendError{Platform: PlatformGoogleAds, Status: 503, Retryable: true}}}
	m := &fakeSender{p: PlatformMeta, errs: []error{&SendError{Platform: PlatformMeta, Status: 400}}}
	d, err := NewDispatcher(Mapping{
		"user_signed_up":     {{PlatformGoogleAds, gAction}, {PlatformMeta, "CompleteRegistration"}},
		"first_message_sent": {{PlatformMeta, "Lead"}},
	}, []Sender{g, m}, WithRetry(testRetry()))
	if err != nil {
		t.Fatal(err)
	}
	res, err := d.Send(context.Background(), conv())
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || res[0].Err != nil || res[1].Err == nil {
		t.Fatalf("results = %+v", res)
	}
	if g.calls.Load() != 2 || m.calls.Load() != 1 {
		t.Errorf("google calls %d (retried once), meta calls %d (permanent, not retried)", g.calls.Load(), m.calls.Load())
	}

	noConsent := conv()
	noConsent.Consent = false
	if _, err := d.Send(context.Background(), noConsent); !errors.Is(err, ErrNoConsent) {
		t.Errorf("no consent: %v", err)
	}
	unmapped := conv()
	unmapped.Event = "page_viewed"
	if res, err := d.Send(context.Background(), unmapped); err != nil || len(res) != 0 {
		t.Errorf("unmapped event: %v %v", res, err)
	}
	bad := conv()
	bad.EventID = "has spaces"
	if _, err := d.Send(context.Background(), bad); err == nil {
		t.Error("invalid conversion must be refused")
	}
}

func TestDispatcherRefusesMissingSender(t *testing.T) {
	d, err := NewDispatcher(Mapping{"user_signed_up": {{PlatformMeta, "Lead"}}}, nil, WithRetry(testRetry()))
	if err != nil {
		t.Fatal(err)
	}
	res, _ := d.Send(context.Background(), conv())
	if len(res) != 1 || res[0].Err == nil || !strings.Contains(res[0].Err.Error(), "no sender for meta") {
		t.Errorf("results = %+v", res)
	}
	if _, err := NewDispatcher(Mapping{}, []Sender{&fakeSender{p: PlatformMeta}, &fakeSender{p: PlatformMeta}}); err == nil {
		t.Error("two senders for one platform must be refused")
	}
}
