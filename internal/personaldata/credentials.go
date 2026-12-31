// Copyright (c) 2026 Reliant Labs

package personaldata

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	// credentialWords are the names whose value is a secret. Each must END the
	// key (token_count and tokenizer name numbers, not credentials), but for a
	// plural or a suffix that still names the secret.
	credentialWords = `(?:(?:password|passwd|passphrase|passcode|pwd|otp|secret|token|cookie|credential|authorization|jsessionid|phpsessid|connect\.sid|(?:api|access|private|secret|signing|encryption|auth)[_ -]?key)(?:s|[_-]?(?:value|hash|confirmation|confirm|pem|b64|base64)|[_-]?\d{1,2})?)`
	// credentialName is a whole key that ends in one: STRIPE_SECRET_KEY.
	credentialName   = `[\w.\-]*` + credentialWords
	credentialHeader = `(?:(?:proxy-)?authorization|(?:set-)?cookie|x-[\w\-]*(?:key|token|secret))` //nolint:gosec // G101: header-name pattern, not a credential
	flagName         = `--?(?:` + credentialName + `|(?:\w+-)*(?:store|key)?pass|auth|bearer)`

	// quotedValue is a literal, its quotes escaped or not, or its start when
	// the text ends first.
	quotedValue = `\\+"[^"\\\r\n]*|"(?:\\.|[^"\\\r\n])*"?|'(?:\\.|[^'\\\r\n])*'?`
	flagValue   = `(` + quotedValue + `|[^\s"'` + "`" + `;|&<>]+)`
	cookieValue = `(?:\\*"[^"\r\n;]*"|[^\r\n"';]*)`

	privateKeyEnd = `-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`
	placeholder   = `\[(?:credential|email|ip|phone|redacted|REDACTED)\]`
)

// credentialRules run in order: what spans lines or holds other shapes first.
var credentialRules = []rule{
	// A PEM or PGP private key, then the end of one whose start was cut off.
	{[]string{"PRIVATE KEY"}, regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----`), redactPrivateKey},
	{[]string{"PRIVATE KEY"}, regexp.MustCompile(privateKeyEnd), redactPrivateKeyEnd},

	// URL userinfo: postgres://user:password@host, https://token@host.
	{[]string{"://"}, regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.\-]*://)([^\s/@:"'<>]*:[^\s"'<>@]*(?:@[^\s/"'<>@]+)*|[^\s/?#:"'<>@]+)@`), redactUserinfo},

	// A Reliant claim link: whoever holds the fragment takes the deploy over.
	{[]string{"/claim"}, regexp.MustCompile(`(/claim/?#)[^\s"'<>()\[\]]+`), afterPrefix},

	// A list or object under a credential's name: "api_key": ["a", "b"].
	{[]string{"[", "{"}, regexp.MustCompile(`(?i)(` + credentialName + `)(\\*["'])?\s*[:=]\s*([\[{])`), redactStructure},
	// The same in YAML, and a block of text: "password: |".
	{[]string{":"}, regexp.MustCompile(`(?im)^([ \t]*(?:- +)?)["']?(` + credentialName + `)["']?[ \t]*:[ \t]*([|>][+\-\d]{0,2})?[ \t]*\r?\n`), redactYAMLBlock},

	// A Cookie or Set-Cookie header, every pair of it. It must hold a
	// name=value pair, or it is a sentence.
	{[]string{":", "="}, regexp.MustCompile(`(?i)\b((?:set-)?cookie\\*["']?[ \t]*[:=][ \t]*\[?\\*["']?)[^\s"'=;]+=` + cookieValue + `(?:;[^\r\n"'=;]*(?:=` + cookieValue + `)?)*`), afterPrefix},

	// Schemes whose credential is a list of parameters.
	{[]string{"="}, regexp.MustCompile(`(?i)\b(authorization\\*["']?\s*[:=]\s*\\*["']?(?:digest|aws4-hmac-sha256|signature|oauth)\s+)[\w\-]+=(?:\\*"[^"\r\n]*"|[^\s,"']+)(?:,\s*[\w\-]+=(?:\\*"[^"\r\n]*"|[^\s,"']+))*`), afterPrefix},

	// A name and its value side by side: {"name": "X-Api-Key", "value": "x"} in
	// either order, the same in YAML, "Authorization", "x", and
	// <password>x</password>.
	{[]string{"value", "Value", "VALUE"}, regexp.MustCompile(`(?i)(\b(?:name|key|header)\\*["']?\s*[:=]\s*\\*["']?` + credentialName + `\\*["']?\s*,?\s*\\*["']?value\\*["']?\s*[:=]\s*)` + flagValue), redactLiteral},
	{[]string{"value", "Value", "VALUE"}, regexp.MustCompile(`(?i)(\bvalue\\*["']?\s*:\s*)(` + quotedValue + `)(?:\\*")?\s*,\s*\\*["'](?:name|key|header)\\*["']\s*:\s*\\*["']` + credentialName + `\\*["']`), redactLiteral},
	{[]string{","}, regexp.MustCompile(`(?i)(["']` + credentialHeader + `\\*["']\s*,\s*)(` + quotedValue + `)`), redactHeaderArgument},
	{[]string{"</"}, regexp.MustCompile(`(?i)(<(` + credentialName + `)>)\s*([^<\s][^<]*)`), func(s string, m []int) (string, bool) {
		if !strings.HasPrefix(s[m[1]:], "</"+group(s, m, 2)+">") || notASecret(group(s, m, 3)) {
			return "", false
		}
		return afterPrefix(s, m)
	}},

	// A flag and its value: --password x, --token=x, "--api-key", "x".
	{[]string{"-"}, regexp.MustCompile(`(?im)((?:^|[\s"'` + "`" + `(\[=,])(` + flagName + `)(?:=|[ \t]+(?:\\\r?\n[ \t]*)?))` + flagValue), redactFlag},
	{[]string{"-"}, regexp.MustCompile(`(?i)(["'](` + flagName + `)\\*["']\s*,\s*)(` + quotedValue + `)`), redactFlag},
	// Flags that carry a credential only for some commands.
	{[]string{" -", "\t-"}, regexp.MustCompile(`([ \t](-[pabuU]|--(?:proxy-)?user)(=|[ \t]*))` + flagValue), redactCommandFlag},

	// A URL parameter, percent-encoded or not.
	{[]string{"?", "&", "#", "%3F", "%3f", "%26"}, regexp.MustCompile(`(?i)((?:[?&#]|%3F|%26)(?:auth|` + credentialName + `)(?:=|%3D))([^&#\s"'` + "`" + `<>)\]]+)`), redactParameter},

	// A credential-named key and its value: password=x, "api_key": "x",
	// Authorization: Bearer x, STRIPE_SECRET_KEY=x.
	{[]string{"=", ":"}, regexp.MustCompile(`(?i)(` + credentialWords + `)(\\*["']?)(\s*)(:=|=>|[:=])(\s*)(\[\s*)?((?:(?:bearer|basic|digest|token|api-?key|key|ssws|negotiate|ntlm|aws4-hmac-sha256|signature|oauth)\s+)?)(\\*["']\[credential\]|` + quotedValue + `|[^\s"'` + "`" + `&,;<>|]+)`), redactKeyValue},

	// A password with neither: "the password hunter2", a .netrc line, and an
	// AWS secret key in a table.
	{nil, regexp.MustCompile(`(?i)(\b(?:password|passwd|passphrase|passcode)[ \t]+(?:(?:is|was)[ \t]+)?["'` + "`" + `]?)([^\s"'` + "`" + `,;<>|()\[\]]{6,})`), redactSpokenPassword},
	{[]string{"machine"}, regexp.MustCompile(`(\bmachine\s+\S+\s+login\s+\S+\s+password\s+)(\S+)`), redactLiteral},
	{nil, regexp.MustCompile(`(?i)(secret_?(?:access_?)?key[ \t]+)([A-Za-z0-9/+]{40})\b`), func(s string, m []int) (string, bool) {
		if allHex(group(s, m, 2)) {
			return "", false // a commit
		}
		return afterPrefix(s, m)
	}},

	// An authorization scheme with its credential.
	{nil, regexp.MustCompile(`(?i)\b(bearer|basic)(\s+)([A-Za-z0-9._~+/\-]{8,}={0,2})`), func(s string, m []int) (string, bool) {
		v := group(s, m, 3)
		if strings.EqualFold(group(s, m, 1), "bearer") {
			if !hasDigit(v) && !strings.HasSuffix(v, "=") && !randomLooking(v) {
				return "", false // "bearer authentication"
			}
		} else if !strings.HasSuffix(v, "=") && (!randomLooking(v) || !hasUpper(v[1:]) || !hasLower(v)) {
			return "", false // "basic functionality"
		}
		return group(s, m, 1) + group(s, m, 2) + Credential, true
	}},

	// JWTs and other base64url JSON objects, cut ones included.
	{[]string{"eyJ"}, regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{8,}(?:\.[A-Za-z0-9_\-]*){0,2}`), always(Credential)},

	// Provider and platform key prefixes.
	{nil, regexp.MustCompile(`\b(?:sk-ant-[A-Za-z0-9_\-]{8,}|sk-[A-Za-z0-9_\-]{16,}|(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9]{8,}|(?:rlat|dpat|rcl|rlnt_pat|gho|ghp|ghu|ghs|ghr|github_pat|glpat|xox[abeprs]|xapp|whsec|GOCSPX)[_\-][A-Za-z0-9_\-]{10,}|(?:npm|hf)_[A-Za-z0-9]{30,}|SG\.[A-Za-z0-9_\-]{16,}\.[A-Za-z0-9_\-]{16,}|AIza[0-9A-Za-z_\-]{20,}|ya29\.[0-9A-Za-z_\-]+|(?:AKIA|ASIA)[0-9A-Z]{16})`), always(Credential)},

	// The signature or one-time code of a signed URL. The value must be long
	// enough not to be a status (?code=404).
	{[]string{"?", "&"}, regexp.MustCompile(`(?i)([?&](?:x-(?:amz|goog)-(?:signature|credential|security-token)|signature|sig|code|key)=)[^&\s"'<>)\]]{16,}`), afterPrefix},

	// A long run that looks random, whatever it is called.
	{nil, regexp.MustCompile(`[A-Za-z0-9_\-+/]+={0,2}`), redactOpaque},
}

// afterPrefix keeps the first group and replaces the rest of the match.
func afterPrefix(s string, m []int) (string, bool) { return group(s, m, 1) + Credential, true }

var (
	privateKeyEndRE = regexp.MustCompile(privateKeyEnd)
	keyRun          = regexp.MustCompile(`[A-Za-z0-9+/]{40}`)
	keyHeader       = regexp.MustCompile(`^(?:Proc-Type|DEK-Info|Version|Comment|Hash|Charset):`)
	keyLine         = regexp.MustCompile(`(?:^|\s)[A-Za-z0-9+/]{40,}={0,2}$`)
	keyPart         = regexp.MustCompile(`^[>+|\s]*[A-Za-z0-9+/=]+$`)
)

// redactPrivateKey takes a key to its end line, or to the end of the text when
// it has none (cut text). A header with no key after it is a mention.
func redactPrivateKey(s string, m []int) (string, bool) {
	rest := s[m[1]:]
	after := rest[:min(len(rest), 400)]
	next, more, _ := strings.Cut(after, "\n")
	if strings.TrimSpace(next) == "" {
		next, _, _ = strings.Cut(strings.TrimLeft(more, " \t\r\n"), "\n")
	}
	next = strings.Trim(next, " \t\r>|+") // quoted, in a table, in a diff
	if strings.Contains(next, " ") && !keyRun.MatchString(next) && !keyHeader.MatchString(next) && !strings.Contains(next, "-----END ") ||
		next != "" && strings.Trim(next, "`\"'.,;:)") == "" {
		return "", false
	}
	m[1] = len(s)
	if end := privateKeyEndRE.FindStringIndex(rest); end != nil {
		m[1] = len(s) - len(rest) + end[1]
	}
	return Credential, true
}

// redactPrivateKeyEnd takes the lines of a key above an end line: the last,
// which may be short, the full ones, and the one the cut went through.
func redactPrivateKeyEnd(s string, m []int) (string, bool) {
	start := m[0]
	for start > 0 && (isAlnum(s[start-1]) || strings.IndexByte(`+/=\`, s[start-1]) >= 0) {
		start--
	}
	taken := start < m[0]
	for short := 0; start > 0; {
		lineEnd := strings.LastIndexByte(s[:start], '\n')
		if lineEnd < 0 || strings.Trim(s[lineEnd+1:start], " \t>|+") != "" {
			break
		}
		lineStart := strings.LastIndexByte(s[:lineEnd], '\n') + 1
		line := strings.TrimRight(s[lineStart:lineEnd], " \t\r")
		if !keyLine.MatchString(line) {
			// The last line, a PGP checksum, and the one that was cut.
			if short++; short > 3 || !keyPart.MatchString(line) {
				break
			}
		}
		start, taken = lineStart, true
	}
	if !taken {
		return "", false
	}
	m[0] = start
	return Credential, true
}

func redactUserinfo(s string, m []int) (string, bool) {
	user := group(s, m, 2)
	if user == "git" {
		return "", false
	}
	// https://host:8080/path@x: a port and a path, not a password.
	if _, rest, ok := strings.Cut(user, ":"); ok {
		if port, _, hasPath := strings.Cut(rest, "/"); hasPath && allDigits(port) {
			return "", false
		}
	}
	return group(s, m, 1) + Credential + "@", true
}

var (
	// notASecretWord is what a credential-named key holds when it holds no
	// credential.
	notASecretWord = regexp.MustCompile(`(?i)^(?:true|false|null|nil|none|undefined|empty|missing|required|optional|invalid|expired|string|str|bytes?|any|unknown|redacted|include|omit|inherit|same-origin|(?:bearer|basic|token)\s*|\*+|x{3,}|\.{3,}|…)$`)
	// scheme may stand before a template.
	scheme = regexp.MustCompile(`^(?i:bearer|basic|token)\s+`)
	// template is a value filled in elsewhere: ${X}, $X, $(cmd), {{ x }},
	// <token>, %s, or a placeholder.
	template = regexp.MustCompile(`\$\{\{.*?\}\}|\$\{[^}]*\}|\$\([^)]*\)?|\{\{.*?\}\}|\{[\w.]*\}|\$[A-Za-z_]\w*(?:\.[A-Za-z_]+)*|<[^<>]*>|%\w+%|%[A-Za-z]|` + placeholder)
	// templateDefault is the value in ${X:-value}, a literal.
	templateDefault = regexp.MustCompile(`\$\{\w+:?[-=]([^}$][^}]*)`)
	// openTemplate is one the end of the match cut: ${{ secrets.X }}.
	openTemplate  = regexp.MustCompile(`^\$?\{+[A-Za-z_]*:?$|^\$$`)
	placeholderAt = regexp.MustCompile(`^` + placeholder)
	// codeValue is an expression: os.Getenv(, cfg.APIKey, r.Header["x"],
	// []byte(x), Credentials{}. A digit in it makes it a value.
	codeValue = regexp.MustCompile(`^[&!]?[A-Za-z_]+(?:\.[A-Za-z_]+)*[(\[{]|^\]|^[{(]\D*$|^&?[A-Za-z_]+(?:\.[A-Za-z_]+)+$`)
	wordValue = regexp.MustCompile(`^[A-Za-z_\-]+$`)
	pathValue = regexp.MustCompile(`^\.{0,2}/[\w./\-]*$`)
	// countValue is an expression for a number: int64(r.InputTokens).
	countValue = regexp.MustCompile(`^[A-Za-z_][\w.]*\(`)
	// afterLiteral is what follows a quote that closed a literal: "token: ").
	afterLiteral = regexp.MustCompile(`^\s*(?:[+,;)]+(?:\s|$|\w+\()|$)`)
	// lineBreak is one written as an escape: "Token: %s\n".
	lineBreak = regexp.MustCompile(`\\+[nrt]`)
	// measure is a count or a size: 4096, 81,234, 12.5k.
	measure = regexp.MustCompile(`^[~+\-]?\d[\d.,_]*[kKmMbB%]?$`)

	credentialKey    = regexp.MustCompile(`(?i)` + credentialWords + `$`)
	credentialFlag   = regexp.MustCompile(`(?i)^` + flagName + `$`)
	credentialPair   = regexp.MustCompile(`(?i)^` + credentialHeader + `$`)
	headerName       = regexp.MustCompile(`(?i)^(?:[a-z]+(?:-[a-z]+)+|accept|authorization|cookie|host|origin)$`)
	commandFlagStart = regexp.MustCompile(`^(?:-[pabuU]|--(?:proxy-)?user)$`)
)

// notASecret reports whether a credential's value is a word that says there is
// none, or a template. Text beside a template makes it a value: $ecret!9.
func notASecret(v string) bool {
	if notASecretWord.MatchString(v) {
		return true
	}
	if value := templateDefault.FindStringSubmatch(v); value != nil && !notASecretWord.MatchString(value[1]) &&
		!pathValue.MatchString(value[1]) && (!measure.MatchString(value[1]) || digits(value[1]) >= 6) {
		return false
	}
	v = v[len(scheme.FindString(v)):]
	if openTemplate.MatchString(v) {
		return true
	}
	v = lineBreak.ReplaceAllString(v, " ")
	rest := template.ReplaceAllString(v, "")
	return rest != v && !strings.ContainsFunc(rest, isWord)
}

// isCount reports whether v counts what a plural name names: max_tokens:
// 200000, secrets: 12.
func isCount(name, v string) bool {
	name = strings.ToLower(name)
	return strings.HasSuffix(name, "s") && measure.MatchString(v) &&
		(digits(v) < 4 || strings.HasSuffix(name, "tokens") || strings.HasSuffix(name, "cookies"))
}

// replaceLiteral replaces a value but for its quotes, or the punctuation after
// a bare one, unless keep says it is no credential.
func replaceLiteral(raw string, keep func(value string, quoted bool) bool) (string, bool) {
	if q := strings.IndexAny(raw, `"'`); q == 0 || q > 0 && raw[0] == '\\' {
		quote, closing := raw[:q+1], ""
		value, closed := strings.CutSuffix(raw[q+1:], quote)
		if closed {
			closing = quote
		}
		if value == "" || !closed && afterLiteral.MatchString(value) || notASecret(value) || keep(value, true) {
			return "", false
		}
		return quote + Credential + closing, true
	}
	value := strings.TrimRight(raw, ".,)]}*:")
	if value == "" || notASecret(value) || notASecret(raw) || keep(value, false) {
		return "", false
	}
	return Credential + raw[len(value):], true
}

// redactLiteral replaces the value in group 2, and keeps what is around it.
func redactLiteral(s string, m []int) (string, bool) {
	out, ok := replaceLiteral(group(s, m, 2), func(string, bool) bool { return false })
	return s[m[0]:m[2*2]] + out + s[m[2*2+1]:m[1]], ok
}

// redactHeaderArgument takes the value beside a header's name, unless what is
// beside it is another name: a list of headers, or the next key of an object.
func redactHeaderArgument(s string, m []int) (string, bool) {
	v, after := strings.Trim(group(s, m, 2), `\"'`), strings.TrimLeft(s[m[1]:min(len(s), m[1]+40)], `\" `)
	inList := strings.HasPrefix(after, ",") || strings.HasSuffix(strings.TrimRight(s[max(0, m[0]-8):m[0]], " \t\r\n"), `",`)
	if headerName.MatchString(v) || strings.HasPrefix(after, ":") || inList && wordValue.MatchString(v) {
		return "", false
	}
	return redactLiteral(s, m)
}

func redactParameter(s string, m []int) (string, bool) {
	v, _, _ := strings.Cut(group(s, m, 2), "%26")
	v = strings.TrimRight(v, ".,;:")
	if v == "" || notASecret(v) || placeholderAt.MatchString(s[m[2*2]:]) {
		return "", false
	}
	m[1] = m[2*2] + len(v)
	return afterPrefix(s, m)
}

func redactKeyValue(s string, m []int) (string, bool) {
	key, op, raw := group(s, m, 1), group(s, m, 4), group(s, m, 8)
	if m[2*6] >= 0 && placeholderAt.MatchString(s[m[2*6]:]) {
		return "", false // already a placeholder
	}
	// An earlier redaction left this, with no closing quote when the value had
	// none. The next quote is then another's, and the text up to it no value.
	if raw != Credential && strings.HasSuffix(raw, Credential) && placeholderEndsValue(s, m[2*8], m[1]) {
		return "", false
	}
	// Read the whole literal before applying exemptions: its first line may
	// be "none" or a template while later lines contain a credential.
	if from, _, after, closed := literalAt(s, m[2*8], len(s)); from > 0 &&
		(!afterLiteral.MatchString(s[from:m[1]]) || opensLines(s, from-1)) {
		if closed {
			raw = s[m[2*8]:after]
		} else {
			raw = s[m[2*8]:]
		}
	}
	tight := op == "=" && group(s, m, 3) == "" && group(s, m, 5) == ""
	out, ok := replaceLiteral(raw, func(value string, quoted bool) bool {
		switch {
		case isCount(key, value):
			return true
		case quoted:
			return false // a literal, whatever it looks like
		case value[0] == '=', value == `\`, op == ":=", strings.HasSuffix(key, "s") && countValue.MatchString(raw), codeValue.MatchString(raw), codeValue.MatchString(value), pathValue.MatchString(value):
			return true
		case allDigits(value):
			// token: 4096 is a count, password=483920 is not.
			return len(value) < 4 || len(value) < 6 && !tight
		case wordValue.MatchString(value):
			if group(s, m, 7) != "" {
				return !randomLooking(value) // "authorization: bearer token"
			}
			// "token: refused" is a sentence, token=refused may be a value, and
			// so may "X-Api-Key: refused". password=password is an argument
			// passed by name.
			return !tight && !headerStart.MatchString(s[max(0, m[0]-60):m[0]]) || strings.EqualFold(value, identifierEnding(s[:m[0]])+key)
		}
		return utf8.RuneCountInString(value) < 4 && !tight && (!hasDigit(value) || !hasLetter(value))
	})
	if ok && strings.ContainsAny(raw[:1], "\"'\\") {
		// A quoted value may go on over lines, or have been cut off.
		if from, to, after, closed := literalAt(s, m[2*8], len(s)); closed {
			m[1] = after
			return s[m[0]:from] + Credential + s[to:after], true
		} else if from > 0 {
			m[1] = len(s)
			return s[m[0]:from] + Credential, true
		}
	}
	if ok && tight && out == Credential {
		// "password=ab,cd1" holds a comma, "password=ab,user=x" ends at one.
		if more := valueRest.FindStringSubmatch(s[m[1]:min(len(s), m[1]+200)]); more != nil {
			m[1] += len(more[1])
		}
	}
	return s[m[0]:m[2*8]] + out, ok
}

// opensLines reports whether the quote at s[i], the last thing on its line,
// opens a value on the lines after it, and does not close "password: ".
func opensLines(s string, i int) bool {
	before := s[max(0, i-maxStructure):i]
	before = before[strings.LastIndexByte(before, '\n')+1:]
	next, _, _ := strings.Cut(strings.TrimPrefix(s[i+1:min(len(s), i+maxStructure)], "\r"), "\n")
	return next == "" && strings.Count(before, s[i:i+1])%2 == 0 && strings.TrimSpace(s[i+1:min(len(s), i+maxStructure)]) != ""
}

// placeholderEndsValue recognizes only a matching literal or code-span closer.
// A line ending remains a boundary for an earlier, unterminated redaction.
func placeholderEndsValue(s string, start, end int) bool {
	if redactedEnd.MatchString(s[end:]) {
		return true
	}
	if _, to, _, closed := literalAt(s, start, len(s)); closed && to == end {
		return true
	}
	if end == len(s) || s[end] != '`' {
		return false
	}
	// Markdown code spans close with the same number of backticks as opened
	// them. Backticks inside the credential do not open a surrounding span.
	width := 0
	for i := strings.LastIndexByte(s[:start], '\n') + 1; i < start; {
		if s[i] != '`' {
			i++
			continue
		}
		j := i + 1
		for j < start && s[j] == '`' {
			j++
		}
		slashes := 0
		for k := i - 1; k >= 0 && s[k] == '\\'; k-- {
			slashes++
		}
		if width > 0 {
			if j-i == width {
				width = 0
			}
		} else if slashes%2 == 0 {
			width = j - i
		}
		i = j
	}
	closer := len(s[end:]) - len(strings.TrimLeft(s[end:], "`"))
	return width > 0 && closer == width
}

var (
	// redactedEnd is the end of the placeholder's line, with punctuation.
	redactedEnd = regexp.MustCompile(`^[.,;:)}\]]*[ \t]*(?:[\r\n]|$)`)
	headerStart = regexp.MustCompile(`(?i)(?:^|[\s"'])x-(?:[a-z]+-)*$`)
	valueRest   = regexp.MustCompile(`^((?:[,&][^\s"'` + "`" + `,&;<>|=:()\[\]{}]+)+)(?:[\s"']|$)`)
)

var (
	// flagProse are words that follow a flag in a sentence about it.
	flagProse = regexp.MustCompile(`(?i)^(?:a|again|an|and|are|arguments?|as|at|be|because|before|but|by|can|cannot|does|did|explicit|fallback|flags?|gives|for|from|had|has|have|here|if|in|instead|into|is|it|may|means|must|names|never|no|not|of|on|only|options?|or|param|parameter|prints|sets|should|shows|since|so|takes|than|that|the|then|there|to|value|via|was|were|when|where|which|while|will|with|without|would|you)$`)
	fileValue = regexp.MustCompile(`(?i)^~?\.{0,2}/[\w./\-]*$|\.(?:pem|key|json|txt|ya?ml|crt|env)$`)
	fileFlag  = regexp.MustCompile(`(?i)(?:key|credentials?|pwd|cookies?)$`)
	nameValue = regexp.MustCompile(`^[A-Z_]+=$`) // --secret NAME=<reference>
	noFlag    = regexp.MustCompile(`(?i)^--?(?:no|skip|without|disable)-`)
)

// keepsFlagValue reports whether what follows a credential's flag is not its
// value, or names the file that holds it.
func keepsFlagValue(flag, v string) bool {
	return v == "" || v[0] == '-' || v[0] == '\\' || noFlag.MatchString(flag) || nameValue.MatchString(v) || isCount(flag, v) ||
		fileFlag.MatchString(flag) && fileValue.MatchString(v) && !opaque(v) ||
		strings.HasSuffix(strings.ToLower(flag), "secret") && strings.HasPrefix(v, "id=") // docker build --secret
}

func redactFlag(s string, m []int) (string, bool) {
	out, ok := replaceLiteral(group(s, m, 3), func(value string, quoted bool) bool {
		return !quoted && !strings.HasSuffix(group(s, m, 1), "=") && (flagProse.MatchString(strings.Trim(value, "(,;")) || !strings.ContainsFunc(value, isWord)) ||
			keepsFlagValue(group(s, m, 2), value)
	})
	return group(s, m, 1) + out, ok
}

var (
	takesPassword = regexp.MustCompile(`(?i)(?:^|[\s/])(?:sshpass|mysql\w*|mariadb[\w\-]*|mongo\w*|login)(?:\s|$)`)
	takesUser     = regexp.MustCompile(`(?:^|\s)(?:-u|--user(?:name)?)[ =]?\S`)
	portMapping   = regexp.MustCompile(`^[\d.:\-]+(?:/(?:tcp|udp))?$`)
	curlCommand   = regexp.MustCompile(`(?:^|[\s/"'])curl(?:\.exe)?\s`)
	redisCommand  = regexp.MustCompile(`(?:^|[\s/"'])redis-cli\s`)
)

// redactCommandFlag takes -p x where the command is known to read a password
// there (mkdir -p and docker run -p do not), redis-cli's -a, and curl's -u and
// -b.
func redactCommandFlag(s string, m []int) (string, bool) {
	command, flag, apart := commandBefore(s, m[0]+1), group(s, m, 2), group(s, m, 3) != ""
	out, ok := replaceLiteral(group(s, m, 4), func(value string, _ bool) bool {
		if value[0] == '-' || value[0] == '\\' {
			return true
		}
		switch flag {
		case "-p":
			if takesPassword.MatchString(command) {
				return !apart && strings.HasPrefix(value, "assword") // -password
			}
			return !apart || !takesUser.MatchString(command) || portMapping.MatchString(value)
		case "-a":
			return !apart || !redisCommand.MatchString(command)
		case "-b":
			return !strings.Contains(value, "=") || !curlCommand.MatchString(command)
		default:
			return !strings.Contains(value, ":") || !curlCommand.MatchString(command)
		}
	})
	return group(s, m, 1) + out, ok
}

// commandBefore is the shell command s[:at] ends in, as far back as is worth
// looking.
func commandBefore(s string, at int) string {
	c := strings.ReplaceAll(s[max(0, at-400):at], "\\\n", "  ")
	return c[strings.LastIndexAny(c, "\n;|&`")+1:]
}

// knownTerm is a word with a digit in it that no one uses as a password.
var knownTerm = regexp.MustCompile(`(?i)^(?:sha\d|md5|bcrypt|argon2|pbkdf2|base64|oauth2|utf-?8|http2|v\d)|\.\w{1,4}(?::\d+)*$`)

func redactSpokenPassword(s string, m []int) (string, bool) {
	v := strings.TrimRight(group(s, m, 2), ".:")
	if utf8.RuneCountInString(v) < 6 || !hasDigit(v) || !hasLetter(v) || allHex(v) ||
		measure.MatchString(v) || knownTerm.MatchString(v) || strings.ContainsAny(v, "/=:") || notASecret(v) {
		return "", false
	}
	m[1] = m[2*2] + len(v)
	return afterPrefix(s, m)
}

// dictStart begins {'sid': 'x'}, and not a block of code.
var dictStart = regexp.MustCompile(`^\{\s*["']`)

// maxStructure is how far the end of a list or object is looked for.
const maxStructure = 4 << 10

// redactStructure replaces every value in the list or object the match opens,
// and keeps its keys. If no end is found within the scan bound, or a quote in it
// does not close, the uncertain remainder is omitted.
func redactStructure(s string, m []int) (string, bool) {
	name, inQuotes, open := group(s, m, 1), group(s, m, 2) != "", m[2*3]
	if s[open] == '{' && !inQuotes && !dictStart.MatchString(s[open:min(len(s), open+40)]) {
		return "", false // a block of code
	}
	end, depth := open, 0
	for end < len(s) && end-open < maxStructure {
		from, _, after, ok := literalAt(s, end, maxStructure)
		if ok {
			end = after
			continue
		}
		if from > 0 && (s[from-1] == '"' || !isAlnum(s[end-1])) { // not the one in "don't"
			depth = -1 // a bracket after it may be in a value
			break
		}
		switch s[end] {
		case '[', '{':
			depth++
		case ']', '}':
			depth--
		}
		if end++; depth == 0 {
			break
		}
	}
	if depth != 0 {
		if isMention(s, m[0], open) {
			return "", false
		}
		// The container's end is unknown. Resuming at a newline would
		// expose later values whose only credential signal is this key.
		m[1] = len(s)
		return s[m[0]:open] + Credential, true
	} else if end < len(s) && s[end] == '(' {
		return "", false // a markdown link
	}

	var b strings.Builder
	b.WriteString(s[m[0]:open])
	for i := open; i < end; {
		if from, to, after, ok := literalAt(s, i, maxStructure); ok && after <= end {
			isKey := strings.HasPrefix(strings.TrimLeft(s[after:end], " \t\r\n"), ":")
			if v := s[from:to]; isKey || v == "" || notASecret(v) || isCount(name, v) {
				b.WriteString(s[i:after])
			} else {
				b.WriteString(s[i:from] + Credential + s[to:after])
			}
			i = after
			continue
		}
		n := strings.IndexAny(s[i:end], " \t\r\n,:[]{}\"'\\")
		if n == 0 {
			// A placeholder's own brackets are not a list.
			size := max(1, len(placeholderAt.FindString(s[i:end])))
			b.WriteString(s[i : i+size])
			i += size
			continue
		}
		if n < 0 {
			n = end - i
		}
		v := s[i : i+n]
		if hasDigit(v) && !codeValue.MatchString(v) && !isCount(name, v) && (!measure.MatchString(v) || inQuotes) {
			v = Credential
		}
		b.WriteString(v)
		i += n
	}
	m[1] = end
	return b.String(), true
}

var (
	mentionEnd   = regexp.MustCompile("^`[.,;:!?)]*(?:\\s|$)")
	sentenceWord = regexp.MustCompile(`[A-Za-z]{2,}`)
	// valueLine is no line of a sentence: it is quoted, an item or a fence, it
	// is one word or words with commas between them, or it holds a literal.
	valueLine      = regexp.MustCompile("^\\s*(?:[>|+*\\-]|```|~~~)|^\\s*[^\\s,]+(?:\\s*,\\s*[^\\s,]+)*[\\s,]*$|[\"\\[\\]{}]|(?:^|[^A-Za-z])'")
	anyPlaceholder = regexp.MustCompile(placeholder)
)

// isMention reports whether the bracket at s[open] ends a code span in a
// sentence about it: the log ends at `token: [`. The sentence starts before it,
// and nothing up to the end of the next paragraph may be the values.
func isMention(s string, start, open int) bool {
	before := s[max(0, start-maxStructure):open]
	before = before[strings.LastIndexByte(before, '\n')+1:]
	rest := s[open+1 : min(len(s), open+maxStructure)]
	if strings.Count(before, "`")%2 == 0 || strings.Contains(before, "``") || !mentionEnd.MatchString(rest) {
		return false
	}
	if sentence := before[:strings.LastIndexByte(before, '`')]; len(sentenceWord.FindAllString(sentence, 2)) < 2 {
		return false
	}
	rest = strings.TrimLeft(rest, "`.,;:!?)")
	paragraphs, blank := 1, false
	for i, line := range strings.Split(anyPlaceholder.ReplaceAllString(rest, "x"), "\n") {
		if strings.TrimSpace(line) == "" {
			blank = i > 0
			continue
		}
		if blank {
			if paragraphs++; paragraphs > 2 {
				break
			}
			blank = false
		}
		if valueLine.MatchString(line) || slices.ContainsFunc(strings.Fields(line), func(word string) bool { return hasDigit(word) && hasLetter(word) }) {
			return false
		}
	}
	return true
}

// literalAt finds the string literal that starts at s[i], whose quotes may be
// escaped (JSON inside JSON): s[from:to] is what it holds. One that does not
// close within limit bytes has only a from. A limit of the whole text reads over
// lines, a lower one does not.
func literalAt(s string, i, limit int) (from, to, after int, ok bool) {
	slashes := 0
	for i+slashes < len(s) && s[i+slashes] == '\\' && slashes < 8 {
		slashes++
	}
	from = i + slashes + 1
	if from > len(s) || s[from-1] != '"' && s[from-1] != '\'' {
		return 0, 0, 0, false
	}
	run := 0
	for j := from; j < len(s) && j-from < limit && (limit == len(s) || s[j] != '\n'); j++ {
		if s[j] == '\\' {
			run++
			continue
		}
		if s[j] == s[from-1] && run%(2*(slashes+1)) == slashes {
			return from, j - slashes, j + 1, true
		}
		run = 0
	}
	return from, 0, 0, false
}

var (
	yamlItem = regexp.MustCompile(`^([ \t]*(?:- +)?(?:([\w.\-]+)[ \t]*:[ \t]+)?)([^\s#]\S*)[ \t]*\r?$`)
	// yamlReference are fields that say where a credential is.
	yamlReference = regexp.MustCompile(`(?i)(?:name|ref|mode|path|file|version|type|id|at)$`)
	// yamlSecret names what holds a credential, never the name of one, so a
	// plain word under it is taken. "tokens:" and "secrets:" may list names.
	yamlSecret = regexp.MustCompile(`^(?:[a-z][\w.\-]*[_.\-])?(?:pass(?:word|phrase|code)|passwd|pwd|(?:api|access|private|signing|encryption)[_-]?[kK]ey)s?$`)
)

// isYAMLSecret reports whether a plain word in the block under parent is a
// credential: a list under api_keys, or password: x under credentials.
func isYAMLSecret(parent, field, value string) bool {
	if !wordValue.MatchString(value) || strings.ToUpper(value) == value || strings.HasSuffix(strings.TrimSuffix(strings.ToLower(parent), "s"), "secret") {
		return false // or the name of a variable or of a stored secret
	}
	if field == "" || strings.EqualFold(field, "value") {
		return yamlSecret.MatchString(parent)
	}
	return yamlSecret.MatchString(field)
}

// redactYAMLBlock takes the block of text under "password: |", and the values
// under "api_keys:". Those are taken only with a digit in them, or when
// isYAMLSecret, because a markdown list looks the same.
func redactYAMLBlock(s string, m []int) (string, bool) {
	indent := len(group(s, m, 1))
	end := m[1]
	if m[2*3] >= 0 {
		first := ""
		for end < len(s) {
			line, _, more := strings.Cut(s[end:], "\n")
			value := strings.TrimSpace(line)
			margin := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
			if value != "" && len(margin) <= indent {
				break
			}
			if first == "" && value != "" && !notASecret(value) {
				first = margin
			}
			if end += len(line); more {
				end++
			}
		}
		if first == "" {
			return "", false
		}
		end = m[1] + len(strings.TrimRight(s[m[1]:end], " \t\r\n"))
		m[1], end = end, m[1]
		return s[m[0]:end] + first + Credential, true
	}

	changed := false
	var b strings.Builder
	b.WriteString(s[m[0]:m[1]])
	for end < len(s) {
		line, _, more := strings.Cut(s[end:], "\n")
		item := yamlItem.FindStringSubmatch(line)
		text := strings.TrimLeft(line, " \t")
		if item == nil || !strings.HasPrefix(text, "- ") && (item[2] == "" || len(line)-len(text) <= indent) {
			break
		}
		if out, ok := replaceLiteral(item[3], func(value string, quoted bool) bool {
			return yamlReference.MatchString(item[2]) || isCount(group(s, m, 2), value) ||
				!quoted && !isYAMLSecret(group(s, m, 2), item[2], value) && (!hasDigit(value) || measure.MatchString(value) || codeValue.MatchString(value) || strings.ContainsAny(value, ":/`"))
		}); ok {
			b.WriteString(item[1] + out)
			changed = true
		} else {
			b.WriteString(line)
		}
		if end += len(line); more {
			b.WriteByte('\n')
			end++
		}
	}
	m[1] = end
	return b.String(), changed
}

// identifierEnding is the part of an identifier s ends with: db_ of "x, db_".
func identifierEnding(s string) string {
	i := len(s)
	for i > 0 && (s[i-1] == '_' || isAlnum(s[i-1])) {
		i--
	}
	return s[i:]
}

// checksumPrefix introduces a published digest: h1:…= in go.sum, sha512-…==.
var checksumPrefix = regexp.MustCompile(`(?:h1:|sha(?:256|384|512)[-:])$`)

func redactOpaque(s string, m []int) (string, bool) {
	run := s[m[0]:m[1]]
	if len(run) < minOpaque {
		return "", false
	}
	if checksumPrefix.MatchString(s[max(0, m[0]-8):m[0]]) || strings.HasPrefix(run, "sha256-") || strings.HasPrefix(run, "sha384-") || strings.HasPrefix(run, "sha512-") {
		return "", false
	}
	// Base64 with '+' or padding in it, and an AWS secret access key (exactly
	// 40), are judged whole. A path is judged one segment at a time.
	if (strings.ContainsAny(run, "+=") || len(run) == 40) && opaque(run) {
		return Credential, true
	}
	if !strings.Contains(run, "/") {
		return Credential, opaque(run)
	}
	parts := strings.Split(run, "/")
	found := false
	for i, p := range parts {
		if len(p) >= minOpaque && opaque(p) {
			parts[i], found = Credential, true
		}
	}
	return strings.Join(parts, "/"), found
}

// opaque reports whether run looks like a random token. Parts that are ids on
// their own (hex, digits) say nothing, so resp_<hex>, a UUID and a pod name are
// not opaque.
func opaque(run string) bool {
	var rest []string
	longest := 0
	for _, p := range strings.FieldsFunc(run, func(r rune) bool { return strings.ContainsRune("_-+/=", r) }) {
		if allHex(p) {
			continue
		}
		rest = append(rest, p)
		longest = max(longest, len(p))
	}
	joined := strings.Join(rest, "-")
	if !hasDigit(joined) || !randomLooking(joined) {
		return false
	}
	if hasUpper(joined) && hasLower(joined) {
		return len(joined) >= 24
	}
	return longest >= minOpaque
}

// minOpaque is the shortest run judged by its look alone.
const minOpaque = 32

// maxRandomRun is the longest average run of one character class (lower,
// Capitalized, UPPER, digit) a random token has. Base62 averages 1.9 and stays
// under 3 in 99% of 32-character draws; names in code (this repository's were
// measured) start at 3.3.
const maxRandomRun = 3.2

// randomLooking reports whether s changes character class as often as a random
// token does. A capital followed by lower case is one word, as in CamelCase.
func randomLooking(s string) bool {
	const (
		none = iota
		lower
		upper
		digit
	)
	chars, runs, prev, capitals := 0, 0, none, 0
	for i := 0; i < len(s); i++ {
		class := none
		switch c := s[i]; {
		case c >= 'a' && c <= 'z':
			class = lower
		case c >= 'A' && c <= 'Z':
			class = upper
		case c >= '0' && c <= '9':
			class = digit
		}
		if class == none {
			prev = none
			continue
		}
		chars++
		switch {
		case class == lower && prev == upper:
			if capitals > 1 {
				runs++ // HTTPServer: HTTP, Server
			}
		case class != prev:
			runs++
		}
		if class == upper {
			if prev != upper {
				capitals = 0
			}
			capitals++
		}
		prev = class
	}
	return runs > 0 && float64(chars) <= maxRandomRun*float64(runs)
}
