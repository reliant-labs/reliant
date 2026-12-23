package imagesign

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

// envelopeLine is one line of `cosign verify-attestation`'s output: a DSSE
// envelope whose payload is an in-toto statement of predicateType about
// digest, with predicate as its predicate.
func envelopeLine(t *testing.T, predicateType, digest string, predicate []byte) []byte {
	t.Helper()
	st, err := json.Marshal(map[string]any{
		"_type": "https://in-toto.io/Statement/v1", "predicateType": predicateType,
		"subject":   []map[string]any{{"name": "ghcr.io/acme/api", "digest": map[string]string{"sha256": strings.TrimPrefix(digest, "sha256:")}}},
		"predicate": json.RawMessage(predicate),
	})
	if err != nil {
		t.Fatal(err)
	}
	line, err := json.Marshal(map[string]any{"payloadType": "application/vnd.in-toto+json", "payload": base64.StdEncoding.EncodeToString(st), "signatures": []map[string]string{{"sig": "MEUC"}}})
	if err != nil {
		t.Fatal(err)
	}
	return append(line, '\n')
}

// The verify-attestation argv carries the same trust root as verify, and the
// statement a forge cut attests reads back as the build it describes.
func TestVerifyProvenanceReadsTheCutsStatement(t *testing.T) {
	t.Parallel()
	pred, err := ProvenancePredicate(BuildInput{Project: "acme", Env: "staging", Release: "v1.2.0", Repo: "github.com/acme/api", Commit: strings.Repeat("c", 40), CutAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeCosign{answer: map[string]func([]string) ([]byte, error){"verify-attestation": func([]string) ([]byte, error) {
		// A verified attestation of another type comes first: it is skipped.
		return append(envelopeLine(t, "https://cyclonedx.org/bom", testDigest, []byte(`{}`)), envelopeLine(t, release.SLSAProvenancePredicateType, testDigest, pred)...), nil
	}}}
	for _, p := range []Policy{customer, keyless} {
		got, err := newCosign(f, nil).VerifyProvenance(context.Background(), testImage, p)
		if err != nil {
			t.Fatalf("%s: %v", p.Key, err)
		}
		want := Provenance{Subject: testDigest, BuilderID: BuilderID, BuildType: BuildType, Project: "acme", Env: "staging", Release: "v1.2.0", SourceRepo: "https://github.com/acme/api", SourceCommit: strings.Repeat("c", 40)}
		if len(got) != 1 || got[0] != want {
			t.Errorf("%s: provenance = %+v, want %+v", p.Key, got, want)
		}
	}
	argv := strings.Join(f.runs[0], " ")
	if !strings.HasPrefix(argv, "verify-attestation --type slsaprovenance1 --key "+customer.KeyRef+" --insecure-ignore-tlog=true") || !strings.HasSuffix(argv, testImage) {
		t.Errorf("customer argv: %s", argv)
	}
	if argv := strings.Join(f.runs[1], " "); !strings.Contains(argv, "--certificate-identity-regexp ^(?:"+keyless.OIDCSubject+")$ --certificate-oidc-issuer "+keyless.OIDCIssuer) {
		t.Errorf("keyless argv: %s", argv)
	}
}

func TestVerifyProvenanceReturnsEveryRelease(t *testing.T) {
	t.Parallel()
	for _, versions := range [][]string{{"v1.1.0", "v1.2.0"}, {"v1.2.0", "v1.1.0"}} {
		t.Run(strings.Join(versions, " then "), func(t *testing.T) {
			var out []byte
			for _, version := range versions {
				pred, err := ProvenancePredicate(BuildInput{Project: "acme", Env: "staging", Release: version, CutAt: time.Unix(0, 0)})
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, envelopeLine(t, release.SLSAProvenancePredicateType, testDigest, pred)...)
			}
			f := &fakeCosign{answer: map[string]func([]string) ([]byte, error){"verify-attestation": func([]string) ([]byte, error) { return out, nil }}}
			got, err := newCosign(f, nil).VerifyProvenance(context.Background(), testImage, customer)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 2 || got[0].Release != versions[0] || got[1].Release != versions[1] {
				t.Fatalf("provenance = %+v, want releases %v", got, versions)
			}
		})
	}
}

// "None the signer attested" is a verdict, ErrNoProvenance; a statement about
// another digest is not this image's provenance; anything else could not run.
func TestVerifyProvenanceVerdicts(t *testing.T) {
	t.Parallel()
	otherDigest := "sha256:" + strings.Repeat("9", 64)
	for _, c := range []struct {
		name   string
		answer func([]string) ([]byte, error)
		want   error
	}{
		{"no matching attestations", exits(1, "Error: no matching attestations: none of the attestations verified"), ErrNoProvenance},
		{"no signature artifacts", exits(exitImageWithoutSignature, "image without signatures"), ErrNoProvenance},
		{"about another digest", func([]string) ([]byte, error) {
			return envelopeLine(t, release.SLSAProvenancePredicateType, otherDigest, []byte(`{}`)), nil
		}, ErrNoProvenance},
		{"registry unreachable", exits(1, "Error: GET https://ghcr.io/v2/: dial tcp: no such host"), nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeCosign{answer: map[string]func([]string) ([]byte, error){"verify-attestation": c.answer}}
			_, err := newCosign(f, nil).VerifyProvenance(context.Background(), testImage, customer)
			if err == nil {
				t.Fatal("verified")
			}
			if c.want != nil && !errors.Is(err, c.want) {
				t.Errorf("err = %v, want %v", err, c.want)
			}
			if c.want == nil && errors.Is(err, ErrNoProvenance) {
				t.Errorf("an unreachable registry is no verdict: %v", err)
			}
		})
	}
}
