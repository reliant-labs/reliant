package supabaseimport

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/identity"
)

func strp(s string) *string { return &s }

// A bcrypt hash of a throwaway string, as GoTrue stores it.
const testBcrypt = "$2a$10$abcdefghijklmnopqrstuuJ1yJ0m2C0qA9cY7m0b8m3n8j5R4k6Wy"

func TestMapUsers(t *testing.T) {
	users := []AuthUser{
		{ID: "u-pass", Email: strp("ada@example.test"), EncryptedPassword: strp(testBcrypt), EmailConfirmedAt: strp("2025-01-01"),
			UserMetadata: json.RawMessage(`{"sub":"u-pass","email":"ada@example.test","full_name":"Ada L","plan":"pro"}`)},
		{ID: "u-unconfirmed", Email: strp("bob@example.test"), EncryptedPassword: strp(testBcrypt)},
		{ID: "u-social", Email: strp("carol@example.test"), EncryptedPassword: strp(""), EmailConfirmedAt: strp("x"),
			AppMetadata: json.RawMessage(`{"provider":"github","roles":["admin"]}`)},
		{ID: "u-phone", Phone: strp("15555550100"), EncryptedPassword: strp(testBcrypt)},
		{ID: "u-anon", IsAnonymous: true},
		{ID: "u-deleted", Email: strp("gone@example.test"), DeletedAt: strp("2025-02-02")},
		{ID: "u-banned", Email: strp("dave@example.test"), Banned: true},
		{ID: "u-sso", Email: strp("erin@corp.test"), IsSSOUser: true},
	}
	identities := []AuthIdentity{
		{UserID: "u-pass", Provider: "email", ProviderID: "u-pass"},
		{UserID: "u-social", Provider: "github", ProviderID: "583231", IdentityData: json.RawMessage(`{"user_name":"carol"}`)},
		{UserID: "u-social", Provider: "google", IdentityData: json.RawMessage(`{"sub":"109876543210"}`)}, // pre-provider_id GoTrue
		{UserID: "u-social", Provider: "apple", ProviderID: "000123.abc.0456"},
		{UserID: "u-social", Provider: "azure", ProviderID: "az-1"},
	}
	plan := MapUsers(users, identities)

	if len(plan.Rows) != 3 || len(plan.Skipped) != 5 {
		t.Fatalf("%d rows, %d skipped; want 3 and 5: %+v", len(plan.Rows), len(plan.Skipped), plan.Skipped)
	}
	if plan.WithPassword != 2 || plan.SocialOnly != 1 || plan.Unverified != 1 || plan.AppRoles != 1 || len(plan.LinksDropped) != 1 || plan.LinksDropped["azure"] != 1 {
		t.Errorf("counts: %+v", plan)
	}
	ada := plan.Rows[0]
	if ada.PasswordHash != testBcrypt || !ada.EmailVerified || ada.DisplayName != "Ada L" {
		t.Errorf("ada: %+v", ada)
	}
	if got := ada.Metadata[supabaseMetadataKey]; got != `{"full_name":"Ada L","plan":"pro"}` {
		t.Errorf("ada metadata %q: GoTrue's own keys must be dropped", got)
	}
	carol := plan.Rows[2]
	if carol.PasswordHash != "" || len(carol.Links) != 3 || carol.Links[0].ProviderUserID != "000123.abc.0456" || carol.Links[1].ProviderUserID != "583231" || carol.Links[2].ProviderUserID != "109876543210" {
		t.Errorf("carol: %+v", carol)
	}

	var buf bytes.Buffer
	if err := WriteImportFile(&buf, plan.Rows); err != nil {
		t.Fatalf("WriteImportFile: %v", err)
	}
	// The file is exactly what the identity import reads.
	n := 0
	if err := identity.ParseImportFile(&buf, func(line int, u identity.ImportUser, err error) error {
		if err != nil {
			t.Errorf("line %d: %v", line, err)
		}
		if u.ID == "u-pass" && u.PasswordHash != testBcrypt {
			t.Errorf("hash lost in the round trip")
		}
		n++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Errorf("parsed %d users, want 3", n)
	}
}

func TestWriteImportFileRefusesARowTheImportWouldNotRead(t *testing.T) {
	err := WriteImportFile(&bytes.Buffer{}, []ImportRow{{V: 2, ID: "x", Email: "x@example.test"}})
	if err == nil || !strings.Contains(err.Error(), "would be refused") {
		t.Fatalf("a version-2 row was written: %v", err)
	}
}
