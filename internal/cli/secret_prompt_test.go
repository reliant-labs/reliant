package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	deployv1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

func TestReadHiddenInput(t *testing.T) {
	cases := []struct {
		name, in, want string
		err            error
	}{
		{"ctrl-d ends the value", "sk_live\x04ignored", "sk_live", nil},
		{"enter is a newline, pasted CRLF one", "line1\rline2\r\nline3\x04", "line1\nline2\nline3", nil},
		{"backspace deletes a rune", "ab\x7fc\x08d\x04", "ad", nil},
		{"backspace on nothing", "\x7f\x7fx\x04", "x", nil},
		{"multi-byte rune deleted whole", "aé\x7f\x04", "a", nil},
		{"EOF without ctrl-d", "tail", "tail", nil},
		{"ctrl-c abandons", "secret\x03", "", errSecretInputInterrupted},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := readHiddenInput(strings.NewReader(c.in))
			if !errors.Is(err, c.err) {
				t.Fatalf("err = %v, want %v", err, c.err)
			}
			if string(got) != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

// fakeTerminal makes every *os.File a terminal for the prompt, and feeds
// readTerminalHidden from in.
func fakeTerminal(t *testing.T, in string) *int {
	t.Helper()
	reads := 0
	prevTerm, prevRead := secretTerminal, readTerminalHidden
	secretTerminal = func(r io.Reader) (int, bool) { _, ok := r.(*os.File); return 7, ok }
	readTerminalHidden = func(fd int, _ io.Reader) ([]byte, error) {
		reads++
		if fd != 7 {
			t.Errorf("read fd %d", fd)
		}
		return readHiddenInput(strings.NewReader(in))
	}
	t.Cleanup(func() { secretTerminal, readTerminalHidden = prevTerm, prevRead })
	return &reads
}

// At a terminal, `secret set` says what it waits for, on stderr, once, and
// only when it reads (after the render): the owner took the silent wait for a
// hang. A pipe gets no prompt.
func TestSecretSetPromptsOnATerminal(t *testing.T) {
	reads := fakeTerminal(t, canary+"\r\x04")
	var prompt bytes.Buffer
	r := promptOnTerminal(os.Stdin, &prompt, "STRIPE_KEY")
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
	if !strings.HasPrefix(p, "Enter the value for STRIPE_KEY, then press Ctrl-D (input hidden): ") || strings.Count(p, "Enter the value") != 1 {
		t.Errorf("prompt = %q", p)
	}
	if strings.Contains(p, canary) || *reads != 1 {
		t.Errorf("prompt echoes the value, or read the terminal %d times", *reads)
	}

	var none bytes.Buffer
	piped := strings.NewReader("v")
	if got := promptOnTerminal(piped, &none, "K"); got != io.Reader(piped) || none.Len() != 0 {
		t.Error("a pipe was wrapped or prompted")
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
