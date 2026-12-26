package devidp

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// isUUIDv4 reports whether id is a lower-case, hyphenated UUIDv4: the shape a
// store that keys users by uuid (Supabase's auth.users.id) accepts.
func isUUIDv4(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u.Version() == 4 && u.String() == id
}

// The default is unchanged: no userId is sent, and the issuer's own id
// comes back.
func TestCreateUser_DefaultLetsTheIssuerChooseTheID(t *testing.T) {
	z := newFakeZitadel(t)
	id, err := z.client().CreateUser(context.Background(), NewUser{Email: "a@acme.com", EmailVerified: true})
	if err != nil {
		t.Fatal(err)
	}
	if isUUIDv4(id) || z.user(id) == nil {
		t.Fatalf("id %q: want the issuer's own", id)
	}
	if _, sent := z.createBodies[0]["userId"]; sent {
		t.Fatalf("a userId was sent by default: %v", z.createBodies[0])
	}
}

// UserIDFormatUUID creates every account with a fresh UUIDv4 it supplies,
// through both create paths.
func TestUserIDFormatUUID_CreatesWithAUUIDv4(t *testing.T) {
	z := newFakeZitadel(t)
	c := z.client()
	c.UserIDFormat = UserIDFormatUUID
	ctx := context.Background()
	a, err := c.CreateUser(ctx, NewUser{Email: "a@acme.com", EmailVerified: true})
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.Register(ctx, Registration{Email: "b@acme.com", Password: "a-long-password", EmailVerified: true})
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{a, b} {
		if !isUUIDv4(id) || z.user(id) == nil {
			t.Fatalf("account %d: id %q is not a created UUIDv4", i, id)
		}
		if got := str(z.createBodies[i], "userId"); got != id {
			t.Fatalf("account %d: sent userId %q, got back %q", i, got, id)
		}
	}
	if a == b {
		t.Fatal("two accounts got the same id")
	}
}

// A caller's own id wins over the format.
func TestCreateUser_ACallerChosenIDIsUsed(t *testing.T) {
	z := newFakeZitadel(t)
	const want = "7f1d1a52-0c4e-4b8e-9d55-6f0f2b1c9a10"
	id, err := z.client().CreateUser(context.Background(), NewUser{ID: want, Email: "a@acme.com", EmailVerified: true})
	if err != nil || id != want {
		t.Fatalf("id %q, err %v", id, err)
	}
}

// A create whose answer is lost is sent again with the SAME id, and the
// account the first attempt made is the answer: one account, not two.
func TestUserIDFormatUUID_ALostAnswerIsRetriedIdempotently(t *testing.T) {
	z := newFakeZitadel(t)
	z.createAnswersLost = 1
	c := z.client()
	c.UserIDFormat = UserIDFormatUUID
	id, err := c.CreateUser(context.Background(), NewUser{Email: "a@acme.com", EmailVerified: true})
	if err != nil {
		t.Fatal(err)
	}
	if !isUUIDv4(id) || z.user(id) == nil {
		t.Fatalf("id %q", id)
	}
	if n := z.callCount("POST /v2/users/human"); n != 2 {
		t.Fatalf("%d creates, want the first and one retry", n)
	}
	if len(z.users) != 1 {
		t.Fatalf("%d accounts exist, want 1", len(z.users))
	}
}

// Without a chosen id a lost answer is NOT resent: a second POST would make
// a second account.
func TestCreateUser_ALostAnswerIsNotResentWithoutAChosenID(t *testing.T) {
	z := newFakeZitadel(t)
	z.createAnswersLost = 1
	if _, err := z.client().CreateUser(context.Background(), NewUser{Email: "a@acme.com", EmailVerified: true}); err == nil {
		t.Fatal("a lost answer was reported as a success")
	}
	if n := z.callCount("POST /v2/users/human"); n != 1 {
		t.Fatalf("%d creates, want 1", n)
	}
}

// A chosen id the issuer already holds for ANOTHER address is a refusal, never
// someone else's account.
func TestCreateUser_AnIDHeldByAnotherAddressIsRefused(t *testing.T) {
	z := newFakeZitadel(t)
	other := z.addUser("other@acme.com", true, "")
	if id, err := z.client().CreateUser(context.Background(), NewUser{ID: other.id, Email: "a@acme.com", EmailVerified: true}); err == nil {
		t.Fatalf("got %q: another address's account was answered", id)
	}
}

// A taken username stays the "already exists" refusal callers branch on,
// under the uuid format too.
func TestUserIDFormatUUID_ATakenUsernameIsStillAlreadyExists(t *testing.T) {
	z := newFakeZitadel(t)
	z.addUser("a@acme.com", true, "")
	c := z.client()
	c.UserIDFormat = UserIDFormatUUID
	_, err := c.CreateUser(context.Background(), NewUser{Email: "a@acme.com", EmailVerified: true})
	if !isAlreadyExists(err) {
		t.Fatalf("err %v: want an already-exists refusal", err)
	}
}

func TestUserIDFormat_UnknownIsRefused(t *testing.T) {
	z := newFakeZitadel(t)
	c := z.client()
	c.UserIDFormat = "snowflake"
	if _, err := c.CreateUser(context.Background(), NewUser{Email: "a@acme.com", EmailVerified: true}); err == nil || !strings.Contains(err.Error(), "snowflake") {
		t.Fatalf("err %v", err)
	}
	if len(z.createBodies) != 0 {
		t.Fatal("an account was created under an unknown format")
	}
}

// The document's user_id_format reaches every route that creates an account:
// the sign-up form, a magic link, a social first sign-in.
func TestSignInRoutes_PolicyUserIDFormatUUID(t *testing.T) {
	p := policyWith(SignupOpen, allMethods, google)
	p.UserIDFormat = UserIDFormatUUID
	h := newHarness(t, p)
	b := h.browser()
	if s, body := b.post("/auth/register", map[string]any{"email": "form@acme.com", "password": "a-long-password"}); s != 202 {
		t.Fatalf("register: %d %v", s, body)
	}
	if s, body := b.post(MagicRequestPath[len("POST "):], map[string]any{"email": "magic@acme.com"}); s >= 300 {
		t.Fatalf("magic link: %d %v", s, body)
	}
	id := startSocial(t, b)
	h.z.addIntent(id, "tok", intentResult("social@acme.com", true))
	if s, body := b.post("/auth/social/callback", map[string]any{"id": id, "token": "tok"}); s != 200 {
		t.Fatalf("social: %d %v", s, body)
	}
	for _, email := range []string{"form@acme.com", "magic@acme.com", "social@acme.com"} {
		u := h.z.userByEmail(email)
		if u == nil || !isUUIDv4(u.id) {
			t.Fatalf("%s: %+v, want an account with a UUIDv4 id", email, u)
		}
	}
}

// A document without the key keeps the issuer's ids.
func TestSignInRoutes_NoUserIDFormatKeepsIssuerIDs(t *testing.T) {
	h := newHarness(t, policyWith(SignupOpen, allMethods))
	if s, body := h.browser().post("/auth/register", map[string]any{"email": "form@acme.com", "password": "a-long-password"}); s != 202 {
		t.Fatalf("register: %d %v", s, body)
	}
	if u := h.z.userByEmail("form@acme.com"); u == nil || isUUIDv4(u.id) {
		t.Fatalf("%+v, want the issuer's id", u)
	}
}

func TestParseLoginPolicy_UserIDFormat(t *testing.T) {
	p, err := ParseLoginPolicy(`{"version":1,"signup":"open","methods":["password"],"user_id_format":"uuid"}`)
	if err != nil || p.UserIDFormat != UserIDFormatUUID {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := ParseLoginPolicy(`{"version":1,"signup":"open","methods":["password"],"user_id_format":"snowflake"}`); err == nil {
		t.Fatal("an unknown user_id_format was accepted")
	}
}
