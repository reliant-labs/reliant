package devidp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"
)

// A second request for a new address, moments after the first, while the
// issuer's search does not show the new account yet (create_race.go).

// setSearchLag sets how many email searches miss each account created from now.
func (f *fakeZitadel) setSearchLag(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searchLag = n
}

func (f *fakeZitadel) userCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.users)
}

func shrinkAccountWait(t *testing.T, d time.Duration) {
	t.Helper()
	prev := newAccountSearchableWithin
	newAccountSearchableWithin = d
	t.Cleanup(func() { newAccountSearchableWithin = prev })
}

// answer is all of a response an observer can compare, apart from its
// timing: the status, the body, and each cookie with its value reduced to
// its length.
func (b *browser) answer(path string, body any) string {
	b.h.t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, b.h.srv.URL+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		b.h.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	var cookies []string
	for _, c := range resp.Cookies() {
		n := len(c.Value)
		c.Value = strings.Repeat("x", n)
		c.Raw, c.RawExpires = "", ""
		cookies = append(cookies, c.String())
	}
	sort.Strings(cookies)
	return fmt.Sprintf("%d %s %q", resp.StatusCode, out, cookies)
}

func TestRegister_ASecondRequestBeforeTheAccountIsSearchableAnswersAsForAnyOther(t *testing.T) {
	h := newHarness(t, policyWith(SignupOpen, allMethods))
	h.z.addUser("old@acme.com", false, "")
	h.z.setSearchLag(3)
	form := func(email string) map[string]any {
		return map[string]any{"email": email, "password": "a-long-password"}
	}
	b := h.browser()
	first := b.answer("/auth/register", form("new@acme.com"))
	second := b.answer("/auth/register", form("new@acme.com"))
	existing := h.browser().answer("/auth/register", form("old@acme.com"))
	if !strings.HasPrefix(first, "202 ") || second != first || existing != first {
		t.Fatalf("answers differ:\n first    %s\n second   %s\n existing %s", first, second, existing)
	}
	if n := h.z.userCount(); n != 2 {
		t.Fatalf("%d accounts, want the seeded one and one new", n)
	}
	// The mail the second request sent is the live one, and this browser
	// proves the address with it.
	u := h.z.userByEmail("new@acme.com")
	var mail fakeMail
	h.z.mu.Lock()
	for _, m := range h.z.mails {
		if m.userID == u.id {
			mail = m
		}
	}
	h.z.mu.Unlock()
	status, body := b.post("/auth/verify", map[string]any{"userID": u.id, "code": mail.code})
	if status != 200 || body["verified"] != true {
		t.Fatalf("verify: %d %v", status, body)
	}
	if !passwordSignsIn(h, "new@acme.com", "a-long-password") {
		t.Fatal("the password this browser chose was not set")
	}
}

// Where no mail can prove an address, the second request is told the
// address has an account: it never signs in to it or changes it.
func TestRegister_NoMailASecondRequestBeforeTheAccountIsSearchableIsNotSignedIn(t *testing.T) {
	h := newHarness(t, LoginPolicy{Present: true, Version: 1, Signup: SignupOpen, SignupRole: "member",
		Methods: []string{MethodPassword}, Mail: MailNone})
	h.z.setSearchLag(3)
	if status, body := h.browser().post("/auth/register", map[string]any{"email": "new@else.com", "password": "the-first-password"}); status != 200 {
		t.Fatalf("register: %d %v", status, body)
	}
	u := h.z.userByEmail("new@else.com")
	before := h.z.snapshot(u.id)

	second := h.browser()
	form := map[string]any{"email": "new@else.com", "password": "another-password"}
	inTheLag := second.answer("/auth/register", form)
	later := h.browser().answer("/auth/register", form)
	if !strings.HasPrefix(inTheLag, "409 ") || inTheLag != later {
		t.Fatalf("in the lag %s\nlater      %s", inTheLag, later)
	}
	if second.signedIn() != "" {
		t.Fatal("the second request was signed in to the first one's account")
	}
	if got := h.z.snapshot(u.id); got != before || h.z.userCount() != 1 || len(h.z.grants) != 1 {
		t.Fatalf("the second request changed something:\n before %s\n after  %s\n grants %v", before, got, h.z.grants)
	}
}

func TestMagicLink_ASecondRequestBeforeTheAccountIsSearchableMailsAWorkingLink(t *testing.T) {
	h := newHarness(t, LoginPolicy{Present: true, Version: 1, Signup: SignupOpen, SignupRole: "member",
		Methods: []string{MethodMagicLink}, Mail: MailDev, RequireVerifiedEmail: true})
	h.z.setSearchLag(3)
	b := h.browser()
	req := map[string]any{"email": "new@else.com"}
	first := b.answer("/auth/magic/request", req)
	second := b.answer("/auth/magic/request", req)
	if second != first {
		t.Fatalf("first  %s\nsecond %s", first, second)
	}
	if h.z.mailCount() != 2 {
		t.Fatalf("%d mails, want one for each request", h.z.mailCount())
	}
	u := h.z.userByEmail("new@else.com")
	status, body := b.post("/auth/magic/consume", map[string]any{"code": h.z.lastMail(t).code})
	if status != 200 || body["subject"] != u.id {
		t.Fatalf("consume: %d %v", status, body)
	}
	if len(h.z.grants) != 1 || h.z.grants[0] != u.id+":member" {
		t.Fatalf("grants %v, want %s:member", h.z.grants, u.id)
	}
}

// An account that never shows leaves the browser's earlier link working,
// and the answer is the one any request gets.
func TestMagicLink_AnAccountStillNotSearchableKeepsTheEarlierLink(t *testing.T) {
	shrinkAccountWait(t, 100*time.Millisecond)
	h := newHarness(t, policyWith(SignupOpen, allMethods))
	h.z.setSearchLag(-1)
	b := h.browser()
	req := map[string]any{"email": "new@else.com"}
	first := b.answer("/auth/magic/request", req)
	code := h.z.lastMail(t).code
	again := b.answer("/auth/magic/request", req)
	elsewhere := h.browser().answer("/auth/magic/request", req)
	if again != first || elsewhere != first {
		t.Fatalf("answers differ:\n first     %s\n again     %s\n elsewhere %s", first, again, elsewhere)
	}
	if status, body := b.post("/auth/magic/consume", map[string]any{"code": code}); status != 200 {
		t.Fatalf("the link that was mailed is refused: %d %v", status, body)
	}
}

// The binding kept is the one for the address asked about, never another's.
func TestMagicLink_AnEarlierLinkForAnotherAddressIsNotKept(t *testing.T) {
	shrinkAccountWait(t, 100*time.Millisecond)
	h := newHarness(t, policyWith(SignupOpen, allMethods))
	h.z.setSearchLag(-1)
	h.browser().post("/auth/magic/request", map[string]any{"email": "second@else.com"})
	b := h.browser()
	b.post("/auth/magic/request", map[string]any{"email": "first@else.com"})
	code := h.z.lastMail(t).code
	b.post("/auth/magic/request", map[string]any{"email": "second@else.com"})
	status, body := b.post("/auth/magic/consume", map[string]any{"code": code})
	want(t, status, body, 401, CodeInvalidCode)
}

// The username is taken by an account with another address: still a failure
// that says nothing, and with no wait, which would time the address as one
// an account is named after.
func TestCreateRace_AUsernameAnotherAccountHoldsIsRefusedWithoutWaiting(t *testing.T) {
	seed := func(h *harness) {
		u := h.z.addUser("other@else.com", true, "")
		h.z.mu.Lock()
		defer h.z.mu.Unlock()
		u.username, u.loginName = "taken@else.com", "taken@else.com"
	}
	// The email search and the username search, and no more.
	const searches = 2
	for name, p := range map[string]LoginPolicy{
		"with mail": policyWith(SignupOpen, allMethods),
		"no mail": {Present: true, Version: 1, Signup: SignupOpen,
			Methods: []string{MethodPassword}, Mail: MailNone},
	} {
		t.Run("register "+name, func(t *testing.T) {
			h := newHarness(t, p)
			seed(h)
			got := h.browser().answer("/auth/register", map[string]any{"email": "taken@else.com", "password": "a-long-password"})
			if want := fmt.Sprintf("502 {\"error\":%q}\n []", msgUnavailable); got != want {
				t.Fatalf("got %s, want %s", got, want)
			}
			if n := exactCalls(h.z, "POST /v2/users"); n > searches {
				t.Fatalf("searched %d times: it waited for an account that never shows", n)
			}
		})
	}
	t.Run("magic link", func(t *testing.T) {
		h := newHarness(t, policyWith(SignupOpen, allMethods))
		seed(h)
		taken := h.browser().answer("/auth/magic/request", map[string]any{"email": "taken@else.com"})
		if n := exactCalls(h.z, "POST /v2/users"); n > searches {
			t.Fatalf("searched %d times: it waited for an account that never shows", n)
		}
		if h.z.mailCount() != 0 {
			t.Fatal("a link was mailed for another account's username")
		}
		if unknown := h.browser().answer("/auth/magic/request", map[string]any{"email": "nobody@else.com"}); taken != unknown {
			t.Fatalf("taken   %s\nunknown %s", taken, unknown)
		}
	})
}
