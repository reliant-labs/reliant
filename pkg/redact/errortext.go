package redact

import "strings"

// A hint is something a pattern's match cannot be without. Most text holds
// none of them, so one pass over it saves running every regular expression:
// error text and log messages are redacted as they are written.
type hint uint16

const (
	hintURL       hint = 1 << iota // "://"
	hintDriverDSN                  // "@tcp" or "@unix"
	hintPEM                        // "-----BEGIN"
	hintClaim                      // "/claim"
	hintPair                       // a credential-named key, then ':' or '='
	hintFlag                       // "--"
	hintAWSName                    // "secret_access_key", however spelled
	hintScheme                     // "bearer" or "basic"
	hintJWT                        // "eyJ"
	hintPrefix                     // a provider's key prefix
	hintRun                        // 40 characters without a break
	hintSignature                  // "signature=" or "sig="

	allHints = hintSignature<<1 - 1
)

// hintWords are the words behind the hints, by lower-case first letter, matched
// in any casing: a hint too many only costs time. A pattern that gains a
// keyword or a prefix gains it here too; FuzzHintsNeverHideAMatch says when one
// was forgotten.
var hintWords = func() (byFirst [256][]hintWord) {
	for h, words := range map[hint][]string{
		hintURL:       {"://"},
		hintDriverDSN: {"@tcp", "@unix"},
		hintPEM:       {"-----begin"},
		hintClaim:     {"/claim"},
		hintPair: {"password", "passwd", "passphrase", "secret", "token", "cookie", "authorization",
			"apikey", "api_key", "api-key", "privatekey", "private_key", "private-key",
			"accesskey", "access_key", "access-key", "accountkey", "account_key", "account-key"},
		hintFlag:    {"--"},
		hintAWSName: {"secretkey", "secret_key", "secretaccesskey", "secretaccess_key", "secret_accesskey", "secret_access_key"},
		hintScheme:  {"bearer", "basic"},
		hintJWT:     {"eyj"},
		hintPrefix: {"sk-", "sk_", "rk_", "whsec_", "npm_", "hf_", "sg.", "rlat", "dpat", "rcl", "gho", "ghp", "ghu", "ghs", "ghr",
			"github_pat", "glpat", "xox", "xapp", "aiza", "ya29", "akia", "asia"},
		hintSignature: {"signature=", "sig="},
	} {
		for _, w := range words {
			byFirst[w[0]] = append(byFirst[w[0]], hintWord{w, h})
		}
	}
	return byFirst
}()

type hintWord struct {
	word string
	hint hint
}

// hintsOf reports every hint s holds.
//
// A key's name is common on its own (VerifyToken, token.go), so hintPair waits
// for what makes it a key: after the name and the rest of its identifier, a
// quote or none, white space or none, then ':' or '='.
func hintsOf(s string) hint {
	var found hint
	run := 0
	pair, nameEnd := noPair, 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 0x80 {
			// U+017F and U+212A match s and k in a case-insensitive pattern.
			if strings.HasPrefix(s[i:], "\u017f") || strings.HasPrefix(s[i:], "\u212a") {
				return allHints
			}
			run, pair = 0, noPair
			continue
		}
		if pair != noPair && i >= nameEnd {
			if c == ':' || c == '=' {
				found |= hintPair
			}
			pair = pair.next(c)
		}
		if isAlnum(c) || c == '+' || c == '/' || c == '=' || c == '_' {
			if run++; run >= 40 {
				found |= hintRun
			}
		} else {
			run = 0
		}
		for _, w := range hintWords[lower(c)] {
			switch {
			case found&w.hint != 0 || !hasPrefixFold(s[i:], w.word):
			case w.hint == hintPair:
				pair, nameEnd = inName, i+len(w.word)
			default:
				found |= w.hint
			}
		}
	}
	return found
}

// pairState is how far past a key's name hintsOf is.
type pairState int

const (
	noPair pairState = iota
	inName
	afterQuote
	afterSpace
)

func (p pairState) next(c byte) pairState {
	switch {
	case p == inName && (isAlnum(c) || c == '_'):
		return inName
	case p == inName && (c == '"' || c == '\''):
		return afterQuote
	case c == ' ' || c >= '\t' && c <= '\r':
		return afterSpace
	}
	return noPair
}

func hasPrefixFold(s, lowerPrefix string) bool {
	if len(s) < len(lowerPrefix) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		if lower(s[i]) != lowerPrefix[i] {
			return false
		}
	}
	return true
}

func lower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

func isLetter(c byte) bool { return lower(c) >= 'a' && lower(c) <= 'z' }

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isAlnum(c byte) bool { return isLetter(c) || isDigit(c) }

// proseAfterKey reports whether a credential-named key and what follows it are
// a sentence, not a pair: "refresh token: dial tcp …". Groups are the key, the
// separator, an authorization scheme and the value.
func proseAfterKey(g []string, after string) bool {
	key, sep, value := strings.ToLower(g[1]), g[2], g[4]
	if strings.HasSuffix(key, "tokens") && isNumber(value) {
		return true
	}
	// A pair is written key=value, "key": "value" or key:value.
	if sep[0] != ':' || len(sep) < 2 || strings.ContainsAny(sep, `"'[`) {
		return false
	}
	switch strings.TrimSuffix(key, "s") {
	case "token", "secret", "cookie", "securecookie":
		return ordinaryWord(value)
	case "password", "passwd":
		// People choose words as passwords, so a lone one is taken for one.
		return ordinaryWord(value) && (strings.HasSuffix(value, ":") || moreWords(after))
	}
	return false
}

// moreWords reports whether text goes on, on the same line, with a word.
func moreWords(after string) bool {
	rest := strings.TrimLeft(after, " ")
	return len(rest) < len(after) && rest != "" && isLetter(rest[0])
}

// errorWords are the words with a digit that Go errors begin with.
var errorWords = map[string]bool{
	"oauth2": true, "x509": true, "http2": true, "k8s": true, "s3": true, "ec2": true, "base64": true, "sha256": true, "utf8": true,
}

// maxOrdinaryWord is the longest run of letters taken for a word.
const maxOrdinaryWord = 20

// ordinaryWord reports whether v, less its punctuation, is a word of a
// sentence: letters in an ordinary casing, a status code, or one of errorWords.
func ordinaryWord(v string) bool {
	v = strings.Trim(v, "():.!?")
	if len(v) > maxOrdinaryWord {
		return false
	}
	if errorWords[v] || len(v) <= 3 && isNumber(v) {
		return true
	}
	humps := 0
	for i := 0; i < len(v); i++ {
		if !isLetter(v[i]) {
			return false
		}
		if i > 0 && v[i] <= 'Z' && v[i-1] >= 'a' {
			humps++
		}
	}
	return humps <= 2
}

func isNumber(v string) bool {
	for i := 0; i < len(v); i++ {
		if !isDigit(v[i]) {
			return false
		}
	}
	return v != ""
}

// isIdentifier reports whether a long run is a name someone wrote, such as a
// constraint, an index or a function: letters alone, which a random run of this
// length all but never is, or snake_case whose parts are words, numbers or
// short.
func isIdentifier(run string) bool {
	for part := range strings.SplitSeq(run, "_") {
		letters, digits := 0, 0
		for i := 0; i < len(part); i++ {
			switch {
			case isLetter(part[i]):
				letters++
			case isDigit(part[i]):
				digits++
			default:
				return false
			}
		}
		if letters > 0 && digits > 0 && len(part) > 4 || letters == 0 && digits > 14 {
			return false
		}
	}
	return true
}
