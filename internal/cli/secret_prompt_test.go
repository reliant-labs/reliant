package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	deployv1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

func TestReadHiddenInput(t *testing.T) {
	cases := []struct {
		name, in string
		// typed varies chunking; paste boundaries are conveyed only by markers.
		typed bool
		want  string
		err   error
	}{
		{"enter ends the value", "sk_live\rignored", true, "sk_live", nil},
		{"line feed ends the value", "sk_live\nignored", true, "sk_live", nil},
		{"enter on nothing", "\r", true, "", nil},
		{"ctrl-d ends the value", "sk_live\x04ignored", true, "sk_live", nil},
		{"marked paste keeps its newlines", "\x1b[200~line1\rline2\r\nline3\n\x1b[201~\rignored", true, "line1\nline2\nline3\n", nil},
		{"marked paste, then typing", "a\x1b[200~b\x1b[201~c\r", true, "abc", nil},
		{"marked paste in one read", "\x1b[200~line1\rline2\x1b[201~", false, "line1\nline2", nil},
		{"ctrl-c in an unfinished paste", "\x1b[200~secret\x03", true, "", errSecretInputInterrupted},
		{"single-line mode does not infer paste from a read", "line1\rline2\r", false, "line1", nil},
		{"backspace deletes a rune", "ab\x7fc\x08d\r", true, "ad", nil},
		{"backspace on nothing", "\x7f\x7fx\r", true, "x", nil},
		{"multi-byte rune deleted whole", "aé\x7f\r", true, "a", nil},
		{"EOF without enter", "tail", true, "tail", nil},
		{"ctrl-c abandons", "secret\x03", true, "", errSecretInputInterrupted},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var in io.Reader = strings.NewReader(c.in)
			if c.typed {
				in = iotest.OneByteReader(in)
			}
			got, err := readHiddenInput(in, false)
			if !errors.Is(err, c.err) {
				t.Fatalf("err = %v, want %v", err, c.err)
			}
			if string(got) != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestReadHiddenInputMultilineChunked(t *testing.T) {
	for _, ending := range []string{"\x04", "\x1a"} {
		t.Run(ending, func(t *testing.T) {
			// Each reader ends immediately after an internal newline. CRLF
			// also spans reads, as it may on a real terminal.
			in := io.MultiReader(
				strings.NewReader("line1\r"),
				strings.NewReader("line2\r"),
				strings.NewReader("\nline3\n"),
				strings.NewReader(ending+"ignored"),
			)
			got, err := readHiddenInput(in, true)
			if err != nil || string(got) != "line1\nline2\nline3\n" {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
	got, err := readHiddenInput(strings.NewReader("line1\rline2\x03"), true)
	if !errors.Is(err, errSecretInputInterrupted) || len(got) != 0 {
		t.Fatalf("interrupted multiline input returned %q, %v", got, err)
	}
}

// fakeTerminal makes every *os.File a terminal for the prompt, and feeds
// readTerminalHidden from in.
func fakeTerminal(t *testing.T, in string) *int {
	t.Helper()
	reads := 0
	prevTerm, prevRead := secretTerminal, readTerminalHidden
	secretTerminal = func(r io.Reader) (int, bool) { _, ok := r.(*os.File); return 7, ok }
	readTerminalHidden = func(fd int, _ io.Reader, multiline bool) ([]byte, error) {
		reads++
		if fd != 7 {
			t.Errorf("read fd %d", fd)
		}
		return readHiddenInput(strings.NewReader(in), multiline)
	}
	t.Cleanup(func() { secretTerminal, readTerminalHidden = prevTerm, prevRead })
	return &reads
}

// At a terminal, `secret set` says what it waits for, on stderr, once, and
// only when it reads (after the render): the owner took the silent wait for a
// hang. A pipe gets no prompt.
func TestSecretSetPromptsOnATerminal(t *testing.T) {
	reads := fakeTerminal(t, canary+"\x04")
	var prompt bytes.Buffer
	r := promptOnTerminal(os.Stdin, &prompt, "STRIPE_KEY", false)
	if prompt.Len() != 0 {
		t.Fatal("prompted before the value was wanted")
	}
	value, err := readSecretValue("", r)
	if err != nil {
		t.Fatal(err)
	}
	if value != canary {
		t.Fatal("the typed value was not read")
	}
	p := prompt.String()
	if !strings.HasPrefix(p, "Enter the value for STRIPE_KEY (input hidden; Ctrl-D or Ctrl-Z submits; Enter adds a newline): ") || strings.Count(p, "Enter the value") != 1 {
		t.Errorf("prompt = %q", p)
	}
	if strings.Contains(p, canary) || *reads != 1 {
		t.Errorf("prompt echoes the value, or read the terminal %d times", *reads)
	}

	var none bytes.Buffer
	piped := strings.NewReader("v")
	if got := promptOnTerminal(piped, &none, "K", true); got != io.Reader(piped) || none.Len() != 0 {
		t.Error("a pipe was wrapped or prompted")
	}
}

func TestSecretSetMultilinePrompt(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(fmt.Sprint(explicit), func(t *testing.T) {
			fakeTerminal(t, "line1\rline2\r\x04")
			var prompt bytes.Buffer
			r := promptOnTerminal(os.Stdin, &prompt, "K", explicit)
			value, err := readSecretValue("", r)
			if err != nil || value != "line1\nline2" {
				t.Fatalf("multiline value = %q, %v", value, err)
			}
			if !strings.Contains(prompt.String(), "Ctrl-D or Ctrl-Z submits; Enter adds a newline") {
				t.Fatalf("missing multiline instructions: %q", prompt.String())
			}
		})
	}
}

// One `secret set` renders the env once: the second render used to print
// every [render] line twice before the value was read.
func TestSecretSetAndUnsetRenderOnce(t *testing.T) {
	dir := t.TempDir()
	store := filepath.Join(dir, "dev.yaml")
	e := &KCLEntities{
		SecretProvider: &SecretProviderEntity{Type: "file", Path: store},
		Workloads: []WorkloadEntity{{Name: "api", Spec: deployv1alpha1.WorkloadSpec{Env: []deployv1alpha1.EnvVar{
			{Name: "STRIPE_KEY", SecretRef: &deployv1alpha1.SecretKeyRef{Name: "app", Key: "STRIPE_KEY"}},
		}}}},
	}
	renders := 0
	prev := renderEntitiesForSecrets
	renderEntitiesForSecrets = func(context.Context, string) (*KCLEntities, error) { renders++; return e, nil }
	t.Cleanup(func() { renderEntitiesForSecrets = prev })

	var out bytes.Buffer
	if err := runSecretSet(context.Background(), "dev", "STRIPE_KEY", "", strings.NewReader("sk\n"), &out); err != nil {
		t.Fatal(err)
	}
	if renders != 1 {
		t.Errorf("set rendered %d times, want 1", renders)
	}
	renders = 0
	if err := runSecretUnset(context.Background(), "dev", "STRIPE_KEY", &out); err != nil {
		t.Fatal(err)
	}
	if renders != 1 {
		t.Errorf("unset rendered %d times, want 1", renders)
	}
}
