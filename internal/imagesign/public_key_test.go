package imagesign

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/release"
)

const testPublicKey = "-----BEGIN PUBLIC KEY-----\nMFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAEexample\n-----END PUBLIC KEY-----\n"

// A customer key with a declared public half is verified with that PEM, never
// through the KMS key_ref names: a verifier with no KMS credentials (a
// control plane) verifies exactly what forge does. Both the signature and the
// provenance read it.
func TestVerifyWithDeclaredPublicKey(t *testing.T) {
	t.Parallel()
	p := customer
	p.PublicKey = testPublicKey
	var keyFiles []string
	readKey := func(args []string) {
		i := slices.Index(args, "--key")
		if i < 0 || i+1 >= len(args) {
			t.Errorf("no --key in %v", args)
			return
		}
		b, err := os.ReadFile(args[i+1])
		if err != nil || string(b) != testPublicKey {
			t.Errorf("--key %s holds %q, %v; want the declared PEM", args[i+1], b, err)
		}
		keyFiles = append(keyFiles, args[i+1])
	}
	f := &fakeCosign{answer: map[string]func([]string) ([]byte, error){
		"verify": func(args []string) ([]byte, error) { readKey(args); return verifiedAs("")(args) },
		"verify-attestation": func(args []string) ([]byte, error) {
			readKey(args)
			return envelopeLine(t, release.SLSAProvenancePredicateType, testDigest, []byte(`{"buildDefinition":{"buildType":"x"}}`)), nil
		},
	}}
	c := newCosign(f, nil)
	if _, err := c.Verify(context.Background(), testImage, p); err != nil {
		t.Fatal(err)
	}
	if _, err := c.VerifyProvenance(context.Background(), testImage, p); err != nil {
		t.Fatal(err)
	}
	for _, run := range f.runs {
		if strings.Contains(strings.Join(run, " "), customer.KeyRef) {
			t.Errorf("verified through key_ref: %v", run)
		}
		if !slices.Contains(run, "--insecure-ignore-tlog=true") {
			t.Errorf("a customer key is verified without the public log: %v", run)
		}
	}
	for _, k := range keyFiles {
		if _, err := os.Stat(k); !os.IsNotExist(err) {
			t.Errorf("the key file %s outlived the run", k)
		}
	}
	if (Policy{Key: release.SigningKeyCustomer, PublicKey: testPublicKey}).String() != "customer key (declared public key)" {
		t.Error("a policy with only a public key names no key_ref")
	}
	if _, err := c.Verify(context.Background(), testImage, Policy{Key: release.SigningKeyCustomer}); err == nil {
		t.Error("a customer policy with neither key_ref nor public_key verified")
	}
}

// PolicyOf carries the shape's public key.
func TestPolicyOfCarriesThePublicKey(t *testing.T) {
	t.Parallel()
	p, ok := PolicyOf(release.ShapeSigning{Mode: release.DeliveryEnforce, Key: release.SigningKeyCustomer, KeyRef: customer.KeyRef, PublicKey: testPublicKey})
	if !ok || p.PublicKey != testPublicKey {
		t.Fatalf("PolicyOf = %+v, %v", p, ok)
	}
}

// Mismatch is the one rule every judge of the provenance applies: forge's cut
// as the builder, the release's version, project and commit.
func TestProvenanceMismatch(t *testing.T) {
	t.Parallel()
	rel := &release.Release{Version: "v1.2.0", Project: "acme"}
	rel.SetProvenance(release.Provenance{Commit: strings.Repeat("c", 40)})
	good := Provenance{BuilderID: BuilderID, BuildType: BuildType, Project: "acme", Release: "v1.2.0", SourceCommit: strings.Repeat("c", 40)}
	if why := good.Mismatch(rel); why != "" {
		t.Fatalf("matching provenance: %s", why)
	}
	for field, mutate := range map[string]func(*Provenance){
		"builder":       func(p *Provenance) { p.BuilderID = "https://evil.example" },
		"build type":    func(p *Provenance) { p.BuildType = "" },
		"release":       func(p *Provenance) { p.Release = "v1.1.0" },
		"project":       func(p *Provenance) { p.Project = "other" },
		"source commit": func(p *Provenance) { p.SourceCommit = strings.Repeat("d", 40) },
	} {
		p := good
		mutate(&p)
		if why := p.Mismatch(rel); !strings.Contains(why, field) {
			t.Errorf("%s: Mismatch = %q", field, why)
		}
	}
	// A release that records no commit does not check one.
	noCommit := &release.Release{Version: "v1.2.0", Project: "acme"}
	p := good
	p.SourceCommit = ""
	if why := p.Mismatch(noCommit); why != "" {
		t.Errorf("no commit recorded: %s", why)
	}
}
