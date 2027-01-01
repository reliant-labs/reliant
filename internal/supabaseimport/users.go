package supabaseimport

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/reliant-labs/forge/pkg/identity"
)

// ImportRow is one line of the identity import file `forge cloud identity
// import` reads (version 1; the forge skill auth/import-users).
type ImportRow struct {
	V             int               `json:"v"`
	ID            string            `json:"id"`
	Email         string            `json:"email"`
	EmailVerified bool              `json:"email_verified"`
	GivenName     string            `json:"given_name,omitempty"`
	FamilyName    string            `json:"family_name,omitempty"`
	DisplayName   string            `json:"display_name,omitempty"`
	PasswordHash  string            `json:"password_hash,omitempty"`
	Links         []ImportLink      `json:"links,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
}

// ImportLink is a social account that signs in to the user.
type ImportLink struct {
	Provider         string `json:"provider"`
	ProviderUserID   string `json:"provider_user_id"`
	ProviderUserName string `json:"provider_user_name,omitempty"`
}

// SkippedUser is an auth.users row the import file leaves out, and why.
type SkippedUser struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// UserPlan is the users' translation.
type UserPlan struct {
	Rows    []ImportRow   `json:"-"`
	Skipped []SkippedUser `json:"skipped,omitempty"`
	// WithPassword counts rows carrying a bcrypt hash; SocialOnly rows that
	// sign in through a link alone; NoCredential rows with neither (they set a
	// password through a reset).
	WithPassword, SocialOnly, NoCredential int
	// LinksDropped counts identities of providers forge's identity does not
	// declare (azure, gitlab, …), by provider.
	LinksDropped map[string]int `json:"links_dropped,omitempty"`
	// Unverified counts imported addresses Supabase had not confirmed.
	Unverified int
	// AppRoles counts users whose app_metadata names a role: roles are not
	// carried (map them onto the identity's roles by hand).
	AppRoles int
}

// supabaseMetadataKey carries Supabase's user_metadata on the new account.
const supabaseMetadataKey = "supabase_user_metadata"

// gotrueMetadataKeys are the keys GoTrue writes into user_metadata itself
// (copies of the account's own fields): the new account has them as fields.
var gotrueMetadataKeys = map[string]bool{"sub": true, "email": true, "email_verified": true, "phone_verified": true}

// MapUsers turns auth.users and auth.identities into identity import rows.
//
// Kept: the user's id (the new token's `sub`, so every row keyed by
// auth.uid() stays valid), the address and its confirmed flag, the bcrypt
// hash GoTrue stored, GitHub, Google and Apple links by the provider's stable id,
// and the display name. Left out, each with its reason: phone-only users
// (the identity signs in by address), anonymous users, SSO users,
// soft-deleted users and banned ones.
func MapUsers(users []AuthUser, identities []AuthIdentity) UserPlan {
	plan := UserPlan{LinksDropped: map[string]int{}}
	byUser := map[string][]AuthIdentity{}
	for _, id := range identities {
		byUser[id.UserID] = append(byUser[id.UserID], id)
	}
	for _, u := range users {
		email := strings.TrimSpace(deref(u.Email))
		switch {
		case u.DeletedAt != nil:
			plan.Skipped = append(plan.Skipped, SkippedUser{u.ID, "deleted in Supabase (deleted_at is set)"})
			continue
		case u.IsAnonymous:
			plan.Skipped = append(plan.Skipped, SkippedUser{u.ID, "anonymous sign-in: no address to sign in with; its rows stay keyed by its id"})
			continue
		case u.IsSSOUser:
			plan.Skipped = append(plan.Skipped, SkippedUser{u.ID, "SAML SSO user: declare the SSO provider on the identity, then import"})
			continue
		case email == "":
			plan.Skipped = append(plan.Skipped, SkippedUser{u.ID, "phone-only: forge's identity signs in by address; ask the person for one, then import"})
			continue
		case u.Banned:
			plan.Skipped = append(plan.Skipped, SkippedUser{u.ID, "banned in Supabase (banned_until is in the future): import it and `forge cloud identity lock` it if the ban should carry over"})
			continue
		}
		row := ImportRow{V: identity.ImportFileVersion, ID: u.ID, Email: email, EmailVerified: u.EmailConfirmedAt != nil}
		if h := deref(u.EncryptedPassword); strings.HasPrefix(h, "$2") {
			row.PasswordHash = h
		}
		meta := jsonObject(u.UserMetadata)
		row.DisplayName = firstNonEmpty(stringField(meta, "full_name"), stringField(meta, "name"))
		row.GivenName = stringField(meta, "given_name")
		row.FamilyName = stringField(meta, "family_name")
		appMeta := map[string]any{}
		for k, v := range meta {
			if !gotrueMetadataKeys[k] {
				appMeta[k] = v
			}
		}
		if len(appMeta) > 0 {
			if raw, err := json.Marshal(appMeta); err == nil && len(raw) <= identity.MaxImportMetadataValue && utf8.Valid(raw) {
				row.Metadata = map[string]string{supabaseMetadataKey: string(raw)}
			}
		}
		app := jsonObject(u.AppMetadata)
		if _, ok := app["roles"]; ok {
			plan.AppRoles++
		} else if _, ok := app["role"]; ok {
			plan.AppRoles++
		}
		seen := map[string]bool{}
		for _, id := range byUser[u.ID] {
			switch id.Provider {
			case "email", "phone", "anonymous":
				continue
			case string(identity.IdPGitHub), string(identity.IdPGoogle), string(identity.IdPApple):
				pid := firstNonEmpty(id.ProviderID, stringField(jsonObject(id.IdentityData), "sub"), stringField(jsonObject(id.IdentityData), "provider_id"))
				if pid == "" || seen[id.Provider+pid] {
					continue
				}
				seen[id.Provider+pid] = true
				data := jsonObject(id.IdentityData)
				row.Links = append(row.Links, ImportLink{
					Provider:         id.Provider,
					ProviderUserID:   pid,
					ProviderUserName: firstNonEmpty(stringField(data, "user_name"), stringField(data, "preferred_username")),
				})
			default:
				plan.LinksDropped[id.Provider]++
			}
		}
		sort.Slice(row.Links, func(i, j int) bool { return row.Links[i].Provider < row.Links[j].Provider })
		switch {
		case row.PasswordHash != "":
			plan.WithPassword++
		case len(row.Links) > 0:
			plan.SocialOnly++
		default:
			plan.NoCredential++
		}
		if !row.EmailVerified {
			plan.Unverified++
		}
		plan.Rows = append(plan.Rows, row)
	}
	return plan
}

// WriteImportFile writes rows as JSONL and reads the result back with the
// identity package's own parser, so a file the import would refuse is never
// written: every row must parse.
func WriteImportFile(w io.Writer, rows []ImportRow) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	for _, r := range rows {
		if err := enc.Encode(r); err != nil {
			return fmt.Errorf("encode user %s: %w", r.ID, err)
		}
	}
	parsed := 0
	if err := identity.ParseImportFile(bytes.NewReader(buf.Bytes()), func(line int, u identity.ImportUser, err error) error {
		if err != nil {
			return fmt.Errorf("line %d (user %s) would be refused: %w", line, u.ID, err)
		}
		parsed++
		return nil
	}); err != nil {
		return err
	}
	if parsed != len(rows) {
		return fmt.Errorf("the import file parses as %d users, not %d", parsed, len(rows))
	}
	_, err := w.Write(buf.Bytes())
	return err
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func jsonObject(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	return m
}

func stringField(m map[string]any, k string) string {
	if v, ok := m[k].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}
