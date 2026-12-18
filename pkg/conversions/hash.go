package conversions

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"unicode"
)

// Each platform hashes personal data as SHA-256 hex of its own
// normalisation. These are the only place plaintext is read; each returns ""
// for an empty or malformed input, which the payload builders then omit.

var e164RE = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func stripSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

func normalEmail(email string) (local, domain string, ok bool) {
	e := strings.ToLower(stripSpace(email))
	local, domain, ok = strings.Cut(e, "@")
	if !ok || local == "" || domain == "" || strings.Contains(domain, "@") {
		return "", "", false
	}
	return local, domain, true
}

// HashEmailGoogle is Google Ads' hashed email: lowercased, whitespace
// removed, and for gmail.com and googlemail.com the dots and any `+suffix`
// removed from the local part.
func HashEmailGoogle(email string) string {
	local, domain, ok := normalEmail(email)
	if !ok {
		return ""
	}
	if domain == "gmail.com" || domain == "googlemail.com" {
		local, _, _ = strings.Cut(local, "+")
		local = strings.ReplaceAll(local, ".", "")
		if local == "" {
			return ""
		}
	}
	return sha256Hex(local + "@" + domain)
}

// HashEmailMeta is Meta's hashed email (`em`): lowercased, whitespace removed.
func HashEmailMeta(email string) string {
	local, domain, ok := normalEmail(email)
	if !ok {
		return ""
	}
	return sha256Hex(local + "@" + domain)
}

// e164 is phone in E.164 (`+` and digits), or "".
func e164(phone string) string {
	var b strings.Builder
	b.WriteByte('+')
	for _, r := range phone {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	p := b.String()
	if !strings.HasPrefix(strings.TrimSpace(phone), "+") || !e164RE.MatchString(p) {
		return ""
	}
	return p
}

// HashPhoneGoogle is Google Ads' hashed phone: E.164 with its `+`. A number
// that is not E.164 (no leading `+` country code) hashes to "".
func HashPhoneGoogle(phone string) string {
	p := e164(phone)
	if p == "" {
		return ""
	}
	return sha256Hex(p)
}

// HashPhoneMeta is Meta's hashed phone (`ph`): the E.164 digits with the
// country code and no `+`.
func HashPhoneMeta(phone string) string {
	p := e164(phone)
	if p == "" {
		return ""
	}
	return sha256Hex(strings.TrimPrefix(p, "+"))
}

// HashExternalID is the hashed form of your own user id (Meta's
// `external_id`): trimmed, then hashed as is.
func HashExternalID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	return sha256Hex(id)
}
