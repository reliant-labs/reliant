// Copyright (c) 2025 Reliant Labs

// Package secretexec is the wire contract for running one approved command
// with stored secrets injected into its environment (run_with_secrets and
// `reliant secret exec`). Design: dev-docs/proposals/agent-secret-use.md.
//
// The value of a secret never crosses the worker, NATS or the gateway in the
// clear. The daemon generates an ephemeral X25519 key per exec (CommandPrepare
// with Keygen), the one-use ticket binds that public key, and the control plane
// seals each value to it with box.SealAnonymous. Only the daemon, holding the
// private key in memory, can open it, and only for the one exec it was made for.
package secretexec

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/nacl/box"
)

const (
	// CommandPrepare asks the daemon for the digests a secret_use card binds
	// (and, with Keygen, an ephemeral key for one exec). No secret is involved.
	CommandPrepare = "exec.prepare"

	// Capability is what a daemon that honours RunCommandRequest.SecretEnv
	// lists in DaemonRegister.capabilities. An older daemon would ignore the
	// field and run the command without its secrets, so the server never
	// dispatches a secret exec to a machine whose registration lacks it, and
	// refuses before any value is read.
	Capability = "exec.secret_env"

	// TicketTTL is how long a secret-exec ticket lives after it is minted.
	TicketTTL = 60 * time.Second

	// KeyTTL is how long the daemon keeps an ephemeral private key waiting
	// for its exec before discarding it.
	KeyTTL = 90 * time.Second

	// MinValueLen is the shortest value the exec path accepts: shorter values
	// cannot be masked without shredding ordinary output.
	MinValueLen = 8
)

// PrepareRequest is CommandPrepare's input.
type PrepareRequest struct {
	Argv       []string `json:"argv"`
	WorkingDir string   `json:"working_dir"`
	// Keygen asks the daemon to generate an ephemeral X25519 key pair and keep
	// the private half, keyed by the returned ExecID, for KeyTTL. The
	// card's preview prepares without a key; the exec, after approval, prepares
	// with one, so a private key lives only for the seconds of one run.
	Keygen bool `json:"keygen,omitempty"`
}

// PrepareResponse is CommandPrepare's output.
type PrepareResponse struct {
	// ArgvSHA256 is ArgvDigest(argv), computed by the daemon.
	ArgvSHA256 string `json:"argv_sha256"`
	// Argv0Resolved is argv[0] resolved against WorkingDir when it names a file.
	Argv0Resolved string `json:"argv0_resolved,omitempty"`
	// Files are the argv elements that resolve (against WorkingDir) to regular
	// files, each with its sha256, so `bash scripts/x.sh` binds the script and
	// not only the interpreter, and a script outside any checkout is bound too.
	Files []PreparedFile `json:"files,omitempty"`
	// ScriptSHA256 is FilesDigest(Files): empty when no argv element resolves
	// to a regular file (a bare binary on PATH with no file arguments).
	ScriptSHA256 string `json:"script_sha256,omitempty"`
	// InCheckout, Head, Dirty and Diff describe the first of Files that is
	// inside a git checkout: its HEAD commit, whether the file differs from
	// HEAD (or is untracked), and that diff, truncated to a bounded size.
	InCheckout    bool   `json:"in_checkout,omitempty"`
	Head          string `json:"head,omitempty"`
	Dirty         bool   `json:"dirty,omitempty"`
	Diff          string `json:"diff,omitempty"`
	DiffTruncated bool   `json:"diff_truncated,omitempty"`
	// Machine is the daemon's display name, for the card.
	Machine string `json:"machine,omitempty"`
	// ExecID and RecipientPublicKey are set only for Keygen.
	ExecID             string `json:"exec_id,omitempty"`
	RecipientPublicKey string `json:"recipient_public_key,omitempty"` // base64 std, 32 bytes
}

// PreparedFile is one argv element that names a regular file.
type PreparedFile struct {
	ArgvIndex int    `json:"argv_index"`
	Path      string `json:"path"` // resolved, absolute
	SHA256    string `json:"sha256"`
}

// FilesDigest is the lowercase hex sha256 over files, one line each of
// "<argv_index>\t<path>\t<sha256>\n" in argv order. Empty for no files.
func FilesDigest(files []PreparedFile) string {
	if len(files) == 0 {
		return ""
	}
	h := sha256.New()
	for _, f := range files {
		fmt.Fprintf(h, "%d\t%s\t%s\n", f.ArgvIndex, f.Path, f.SHA256)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// SecretRef names one stored secret: an environment (`<project>/<env>` or an
// environment id) and a secret name.
type SecretRef struct {
	Environment string `json:"environment"`
	Name        string `json:"name"`
}

// String is the `<project>/<env>/<NAME>` label.
func (r SecretRef) String() string { return r.Environment + "/" + r.Name }

// SealedVar is one secret for the child's environment, sealed to the exec's key.
type SealedVar struct {
	// EnvVar is the child environment variable the value is injected as.
	EnvVar string    `json:"env_var"`
	Ref    SecretRef `json:"ref"`
	// Version is the store version the control plane resolved.
	Version int64 `json:"version"`
	// Sealed is base64 std of box.SealAnonymous(SealedPayload JSON).
	Sealed string `json:"sealed"`
}

// SealedSecretEnv is RunCommandRequest.SecretEnv: everything the daemon needs
// to inject the secrets of one approved exec, with every value sealed.
type SealedSecretEnv struct {
	ExecID string `json:"exec_id"`
	// ArgvSHA256 and ScriptSHA256 are the digests the person approved; the
	// daemon recomputes both and refuses before opening anything on mismatch.
	ArgvSHA256   string      `json:"argv_sha256"`
	ScriptSHA256 string      `json:"script_sha256,omitempty"`
	Vars         []SealedVar `json:"vars"`
}

// SealedPayload is the plaintext inside each Sealed box. Binding the
// environment and name inside the box means a sealed value moved to another
// slot fails to open as that slot.
type SealedPayload struct {
	Environment string `json:"e"`
	Name        string `json:"n"`
	Value       string `json:"v"`
}

// ArgvDigest is the lowercase hex sha256 of argv as a compact JSON array of
// strings with no HTML escaping. The control plane computes the same digest;
// its golden vector is pinned by TestArgvDigestGolden.
func ArgvDigest(argv []string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if argv == nil {
		argv = []string{}
	}
	_ = enc.Encode(argv) // a []string always encodes
	sum := sha256.Sum256([]byte(strings.TrimSuffix(b.String(), "\n")))
	return hex.EncodeToString(sum[:])
}

// GenerateKey makes an ephemeral X25519 key pair for one exec.
func GenerateKey() (pub, priv *[32]byte, err error) {
	return box.GenerateKey(rand.Reader)
}

// EncodeKey is the wire form of a public key: base64 std of its 32 bytes.
func EncodeKey(pub *[32]byte) string { return base64.StdEncoding.EncodeToString(pub[:]) }

// DecodeKey parses EncodeKey's form.
func DecodeKey(s string) (*[32]byte, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != 32 {
		return nil, errors.New("secretexec: recipient public key must be 32 bytes, base64")
	}
	var k [32]byte
	copy(k[:], b)
	return &k, nil
}

// Seal seals one value to the exec's public key. The control plane is the
// production sealer; this one serves tests and the CLI path.
func Seal(pub *[32]byte, ref SecretRef, value []byte) (string, error) {
	plain, err := json.Marshal(SealedPayload{Environment: ref.Environment, Name: ref.Name, Value: string(value)})
	if err != nil {
		return "", err
	}
	out, err := box.SealAnonymous(nil, plain, pub, rand.Reader)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(out), nil
}

// Open opens one sealed value for ref with the exec's key pair. It refuses a
// box sealed for another slot and a value shorter than MinValueLen. The caller
// owns the returned bytes and zeroes them after use.
func Open(pub, priv *[32]byte, ref SecretRef, sealed string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		return nil, errors.New("secretexec: sealed value is not base64")
	}
	plain, ok := box.OpenAnonymous(nil, raw, pub, priv)
	if !ok {
		return nil, errors.New("secretexec: sealed value did not open with this exec's key")
	}
	defer zero(plain)
	var p SealedPayload
	if err := json.Unmarshal(plain, &p); err != nil {
		return nil, errors.New("secretexec: sealed value is malformed")
	}
	if p.Environment != ref.Environment || p.Name != ref.Name {
		return nil, fmt.Errorf("secretexec: sealed value is for another secret than %s", ref)
	}
	if len(p.Value) < MinValueLen {
		return nil, fmt.Errorf("secretexec: %s is shorter than %d bytes and cannot be masked; refusing to inject it", ref, MinValueLen)
	}
	return []byte(p.Value), nil
}

func zero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
