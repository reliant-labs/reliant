package secretmask

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tricky needs every escaping: a space, URL and JSON specials, HTML characters
// encoding/json escapes, and a non-ASCII letter.
const tricky = `s3cr/t+v&l<ue> "é"?`

func mustNew(t testing.TB, secrets ...Secret) *Masker {
	t.Helper()
	m, err := New(secrets)
	require.NoError(t, err)
	return m
}

func secret(name, value string) Secret { return Secret{Name: name, Value: []byte(value)} }

// streamed masks text through a Writer, cutting it at each of cuts.
func streamed(t testing.TB, m *Masker, text string, cuts ...int) string {
	t.Helper()
	var dst bytes.Buffer
	w := m.Writer(&dst)
	prev := 0
	for _, c := range append(cuts, len(text)) {
		n, err := w.Write([]byte(text[prev:c]))
		require.NoError(t, err)
		require.Equal(t, c-prev, n)
		prev = c
	}
	require.NoError(t, w.Close())
	return dst.String()
}

// byteAtATime masks text through a Writer one byte per Write.
func byteAtATime(t testing.TB, m *Masker, text string) string {
	t.Helper()
	cuts := make([]int, 0, len(text))
	for i := 1; i < len(text); i++ {
		cuts = append(cuts, i)
	}
	return streamed(t, m, text, cuts...)
}

func TestNewRefusesAShortValue(t *testing.T) {
	_, err := New([]Secret{secret("OK", "12345678"), secret("PIN", "1234567")})
	require.ErrorIs(t, err, ErrTooShort)
	assert.Equal(t, "secretmask: secret PIN: value is shorter than 8 bytes", err.Error(), "names the secret, never the value")

	_, err = New([]Secret{secret("EMPTY", "")})
	require.ErrorIs(t, err, ErrTooShort)
	_, err = New([]Secret{secret("", "long enough value")})
	require.Error(t, err)

	m, err := New(nil)
	require.NoError(t, err)
	assert.Equal(t, "nothing to mask", m.String("nothing to mask"))
}

func TestAllowShortMasksTheRawValueOnly(t *testing.T) {
	m, err := New([]Secret{secret("PIN", "4242")}, AllowShort(), WithReplacement(func(string) string { return "[secret]" }))
	require.NoError(t, err)
	assert.Equal(t, "pin [secret], hex "+hex.EncodeToString([]byte("4242")), m.String("pin 4242, hex "+hex.EncodeToString([]byte("4242"))))

	_, err = New([]Secret{secret("EMPTY", "")}, AllowShort())
	require.ErrorIs(t, err, ErrTooShort, "an empty value is never maskable")
}

// Every exact form, alone and inside surrounding text, one-shot and streamed a
// byte at a time.
func TestEveryFormIsMasked(t *testing.T) {
	jsonForm := func(v string, escapeHTML bool) string {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(escapeHTML)
		require.NoError(t, enc.Encode(v))
		s := strings.TrimSpace(b.String())
		return s[1 : len(s)-1]
	}
	for _, value := range []string{tricky, "plainAlnumValue42", "\x00\x01\xfe\xff binary\n\tvalue"} {
		m := mustNew(t, secret("K", value))
		b := []byte(value)
		forms := map[string]string{
			"raw":            value,
			"hex":            hex.EncodeToString(b),
			"HEX":            strings.ToUpper(hex.EncodeToString(b)),
			"base64 std":     base64.StdEncoding.EncodeToString(b),
			"base64 url":     base64.URLEncoding.EncodeToString(b),
			"base64 raw std": base64.RawStdEncoding.EncodeToString(b),
			"base64 raw url": base64.RawURLEncoding.EncodeToString(b),
			"query escape":   url.QueryEscape(value),
			"path escape":    url.PathEscape(value),
			"json":           jsonForm(value, true),
			"json no html":   jsonForm(value, false),
		}
		for name, f := range forms {
			for _, text := range []string{f, "before " + f + " after", f + f} {
				want := strings.ReplaceAll(text, f, "[secret:K]")
				assert.Equal(t, want, m.String(text), "%q %s in %q", value, name, text)
				assert.Equal(t, want, byteAtATime(t, m, text), "%q %s streamed", value, name)
			}
		}
	}
}

// A value at byte offset 0, 1 or 2 of a longer base64 stream, in every
// alphabet, padded or not: the characters that depend on the value alone are
// replaced, and only the partial characters at the edges remain.
func TestBase64AtEveryAlignment(t *testing.T) {
	value := []byte(tricky)
	m := mustNew(t, Secret{Name: "K", Value: value})
	encodings := map[string]*base64.Encoding{
		"std": base64.StdEncoding, "url": base64.URLEncoding,
		"raw std": base64.RawStdEncoding, "raw url": base64.RawURLEncoding,
	}
	for name, enc := range encodings {
		for align := 0; align < 3; align++ {
			for suffix := 0; suffix < 3; suffix++ {
				// 0xff neighbours never coincide with the zero bits the
				// trimmed edge characters are computed with.
				stream := append(bytes.Repeat([]byte{0xff}, align), value...)
				stream = append(stream, bytes.Repeat([]byte{0xff}, suffix)...)
				text := enc.EncodeToString(stream)
				first, end := (8*align+5)/6, 8*(align+len(value))/6
				want := text[:first] + "[secret:K]" + text[end:]
				if align == 0 && suffix == 0 {
					want = "[secret:K]" // the value alone: its whole encoding
				}
				assert.Equal(t, want, m.String(text), "%s align %d suffix %d", name, align, suffix)
				assert.Equal(t, want, byteAtATime(t, m, text), "%s align %d suffix %d streamed", name, align, suffix)
			}
		}
	}
}

// A value split across two writes, at every cut, is caught: the Writer holds
// the undecided tail back until the next write.
//
// Mutation check: if Writer.emit passed eof=true on every Write (no hold-back:
// each chunk masked as if the stream ended there), every cut inside a form
// would emit its first half unmasked and this test would fail.
func TestSplitAtEveryChunkBoundary(t *testing.T) {
	m := mustNew(t, secret("A", tricky), secret("B", "second-secret-value"))
	text := "start " + tricky + " mid " + base64.StdEncoding.EncodeToString([]byte("second-secret-value")) +
		" " + url.QueryEscape(tricky) + tricky + " end"
	want := m.String(text)
	require.Equal(t, "start [secret:A] mid [secret:B] [secret:A][secret:A] end", want)
	for cut := 0; cut <= len(text); cut++ {
		require.Equal(t, want, streamed(t, m, text, cut), "cut at %d", cut)
	}
	for a := 0; a <= len(text); a += 3 {
		for b := a; b <= len(text); b += 5 {
			require.Equal(t, want, streamed(t, m, text, a, b), "cuts at %d, %d", a, b)
		}
	}
	require.Equal(t, want, byteAtATime(t, m, text))
}

func TestOverlappingAndAdjacentOccurrences(t *testing.T) {
	t.Run("adjacent", func(t *testing.T) {
		m := mustNew(t, secret("K", "abcdefgh"))
		assert.Equal(t, "[secret:K][secret:K][secret:K]", m.String("abcdefghabcdefghabcdefgh"))
	})
	t.Run("self-overlapping value is replaced leftmost", func(t *testing.T) {
		m := mustNew(t, secret("K", "abababab"))
		assert.Equal(t, "[secret:K]abab", m.String("abababababab"))
		assert.Equal(t, "[secret:K]abab", byteAtATime(t, m, "abababababab"))
	})
	t.Run("longest match wins", func(t *testing.T) {
		m := mustNew(t, secret("SHORT", "abcdefgh12"), secret("LONG", "abcdefgh1234"))
		assert.Equal(t, "x [secret:LONG] y [secret:SHORT]3", m.String("x abcdefgh1234 y abcdefgh123"))
		assert.Equal(t, "x [secret:LONG] y [secret:SHORT]3", byteAtATime(t, m, "x abcdefgh1234 y abcdefgh123"))
		// Listed the other way round, the same answer.
		m = mustNew(t, secret("LONG", "abcdefgh1234"), secret("SHORT", "abcdefgh12"))
		assert.Equal(t, "x [secret:LONG] y [secret:SHORT]3", m.String("x abcdefgh1234 y abcdefgh123"))
	})
	t.Run("secrets sharing a value", func(t *testing.T) {
		m := mustNew(t, secret("FIRST", "same-value-here"), secret("SECOND", "same-value-here"))
		assert.Equal(t, "[secret:FIRST]", m.String("same-value-here"), "the first secret names a shared form")
	})
}

func TestValueAtStreamStartAndEnd(t *testing.T) {
	m := mustNew(t, secret("K", tricky))
	for text, want := range map[string]string{
		tricky:                 "[secret:K]",
		tricky + " tail":       "[secret:K] tail",
		"head " + tricky:       "head [secret:K]",
		tricky + "\n" + tricky: "[secret:K]\n[secret:K]",
	} {
		assert.Equal(t, want, m.String(text))
		assert.Equal(t, want, byteAtATime(t, m, text))
		assert.Equal(t, want, string(m.Bytes([]byte(text))))
	}
}

// What a stream has written that cannot begin a secret form is shown at once,
// so an idle command's output never waits on a timer; only a tail that could
// still be a secret is held, until more output or Close settles it.
func TestWriterHoldsOnlyWhatCouldBeASecret(t *testing.T) {
	const value = "hunter2-correct-horse"
	m := mustNew(t, secret("K", value))
	var dst bytes.Buffer
	w := m.Writer(&dst)

	_, err := w.Write([]byte("Password: "))
	require.NoError(t, err)
	assert.Equal(t, "Password: ", dst.String(), "a prompt is shown while the command waits")
	assert.Zero(t, w.Held())

	_, err = w.Write([]byte("> " + value[:6]))
	require.NoError(t, err)
	assert.Equal(t, "Password: > ", dst.String(), "a possible start of the value is held")
	assert.Equal(t, 6, w.Held())

	_, err = w.Write([]byte("!"))
	require.NoError(t, err)
	assert.Equal(t, "Password: > hunter!", dst.String(), "released once it cannot be the value")
	assert.Zero(t, w.Held())

	_, err = w.Write([]byte(value[:10]))
	require.NoError(t, err)
	assert.Equal(t, 10, w.Held())
	require.NoError(t, w.Close())
	assert.Equal(t, "Password: > hunter!"+value[:10], dst.String(), "end of stream: a partial value is not the value")
	assert.Zero(t, w.Held())
}

func TestUnrelatedOutputIsUntouched(t *testing.T) {
	m := mustNew(t, secret("A", tricky), secret("B", "plainAlnumValue42"))
	other := []byte("an unrelated token: 0123456789abcdef")
	corpus := strings.Join([]string{
		"Lorem ipsum dolor sit amet, consectetur adipiscing elit.",
		`{"status":"ok","items":[1,2,3],"next":null,"url":"https://example.com/a?b=c&d=e"}`,
		base64.StdEncoding.EncodeToString(other), hex.EncodeToString(other), url.QueryEscape(string(other)),
		"plainAlnumValue4", "s3cr/t+v&l<ue>", // proper prefixes of the values
		"\x00\x01\x02 binary \xff\xfe",
	}, "\n")
	assert.Equal(t, corpus, m.String(corpus))
	assert.Equal(t, corpus, byteAtATime(t, m, corpus))
}

type failingWriter struct{ err error }

func (f failingWriter) Write([]byte) (int, error) { return 0, f.err }

func TestWriterErrors(t *testing.T) {
	m := mustNew(t, secret("K", tricky))
	boom := errors.New("boom")
	w := m.Writer(failingWriter{boom})
	_, err := w.Write([]byte("hello"))
	require.ErrorIs(t, err, boom)
	_, err = w.Write([]byte("again"))
	require.ErrorIs(t, err, boom, "a failed destination stays failed")
	require.ErrorIs(t, w.Close(), boom)

	var dst bytes.Buffer
	w = m.Writer(&dst)
	require.NoError(t, w.Close())
	require.NoError(t, w.Close(), "Close is idempotent")
	_, err = w.Write([]byte("late"))
	require.Error(t, err)
}

// stdout and stderr each get their own Writer from one Masker.
func TestWritersShareAMasker(t *testing.T) {
	m := mustNew(t, secret("K", tricky))
	text := strings.Repeat("line "+tricky+"\n", 50)
	var wg sync.WaitGroup
	outs := make([]string, 2)
	for i := range outs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var dst bytes.Buffer
			w := m.Writer(&dst)
			for j := 0; j < len(text); j += 7 {
				_, _ = w.Write([]byte(text[j:min(j+7, len(text))]))
			}
			_ = w.Close()
			outs[i] = dst.String()
		}()
	}
	wg.Wait()
	want := strings.Repeat("line [secret:K]\n", 50)
	assert.Equal(t, []string{want, want}, outs)
}

// FuzzMaskerStreaming builds a stream of unrelated bytes and forms of two
// secrets, writes it in fuzzed chunks, and asserts the streamed output is the
// one-shot output and that no form of either secret survives in it.
func FuzzMaskerStreaming(f *testing.F) {
	f.Add([]byte(tricky), []byte("plainAlnumValue42"), []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12})
	f.Add([]byte("abababab"), []byte("babababa"), []byte{1, 1, 1, 0, 1, 9, 17, 25})
	f.Add([]byte("abcdefgh1234"), []byte("abcdefgh12"), []byte{1, 2, 3, 4, 33, 1, 2})
	f.Fuzz(func(t *testing.T, a, b, script []byte) {
		if len(a) < MinValueLen || len(b) < MinValueLen || len(a) > 64 || len(b) > 64 {
			t.Skip()
		}
		m := mustNew(t, Secret{Name: "A", Value: a}, Secret{Name: "B", Value: b})

		var stream []byte
		for i, op := range script {
			v := a
			if op&0x80 != 0 {
				v = b
			}
			switch op % 9 {
			case 0:
				stream = append(stream, script[i:min(i+int(op%13), len(script))]...)
			case 1:
				stream = append(stream, v...)
			case 2:
				stream = append(stream, hex.EncodeToString(v)...)
			case 3:
				stream = append(stream, strings.ToUpper(hex.EncodeToString(v))...)
			case 4, 5:
				enc := base64.StdEncoding
				if op&0x40 != 0 {
					enc = base64.RawURLEncoding
				}
				framed := append(bytes.Repeat([]byte{op}, int(op>>4)%3), v...)
				framed = append(framed, bytes.Repeat([]byte{op}, int(op>>2)%3)...)
				stream = append(stream, enc.EncodeToString(framed)...)
			case 6:
				stream = append(stream, url.QueryEscape(string(v))...)
			case 7:
				stream = append(stream, url.PathEscape(string(v))...)
			case 8:
				raw, _ := json.Marshal(string(v))
				stream = append(stream, raw...)
			}
		}

		want := m.Bytes(stream)
		var dst bytes.Buffer
		w := m.Writer(&dst)
		for i, j := 0, 0; i < len(stream); j++ {
			n := 1
			if len(script) > 0 {
				n += int(script[j%len(script)]) % 17
			}
			n = min(n, len(stream)-i)
			_, err := w.Write(stream[i : i+n])
			require.NoError(t, err)
			i += n
		}
		require.NoError(t, w.Close())
		require.Equal(t, string(want), dst.String(), "streamed output is the one-shot output")

		for _, f := range m.forms {
			// A form can only appear by spanning or sitting inside a
			// replacement, which takes a bracket or a substring of one.
			if bytes.ContainsAny(f.text, "[]") || strings.Contains("[secret:A][secret:B]", string(f.text)) {
				continue
			}
			require.False(t, bytes.Contains(want, f.text), "form %q survived in %q", f.text, want)
		}
	})
}
