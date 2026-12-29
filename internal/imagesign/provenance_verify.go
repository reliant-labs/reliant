package imagesign

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/reliant-labs/forge/pkg/release"
)

// ErrNoProvenance is the verdict for an image that carries no SLSA
// provenance attestation verifying under the policy's key or identity: none
// was attested, or none was signed by the signer the env trusts. cosign
// reports both as "no matching attestations", and both mean the same thing
// to a promote: nothing trustworthy says how this image was built.
var ErrNoProvenance = errors.New("no SLSA provenance attestation verifies under the policy's key or identity")

// Provenance is what a verified SLSA provenance attestation states about one
// image: the fields a promote checks against the release it is promoting.
type Provenance struct {
	// Subject is the image digest the statement is about ("sha256:<hex>").
	Subject string
	// BuilderID and BuildType say who built it, under which build
	// definition (BuilderID and BuildType for a forge cut).
	BuilderID, BuildType string
	// Project, Env and Release are the cut's externalParameters.
	Project, Env, Release string
	// SourceRepo and SourceCommit are externalParameters.source: the
	// commit the release was cut from. Empty when the cut knew none.
	SourceRepo, SourceCommit string
}

// VerifyProvenance verifies image's SLSA provenance attestation under p
// (`cosign verify-attestation --type slsaprovenance1`) and returns what the
// verified statements say, including candidates for different releases of
// the same digest. ErrNoProvenance is a verdict (cosign looked and
// found none it trusts); any other error is a verification that could not
// run (an unreachable registry or Sigstore, missing credentials).
//
// What the statement SAYS is the caller's to judge (that it names the
// release being promoted, built by forge from its commit): cosign proves
// only that the env's signer attested it, about this digest.
func (c Cosign) VerifyProvenance(ctx context.Context, image string, p Policy) ([]Provenance, error) {
	_, digest, _ := strings.Cut(image, "@")
	if _, _, err := SignatureTags(image); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "forge-imagesign-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	trust, err := p.verifyArgs(dir)
	if err != nil {
		return nil, err
	}
	args := append(append(append([]string{"verify-attestation", "--type", "slsaprovenance1"}, trust...), registryArgs(image)...), image)
	out, err := c.run(ctx, args)
	var exit *ExitError
	if errors.As(err, &exit) {
		// verify-attestation has no exit code of its own for "none": it
		// exits 1 with cosign's ErrNoMatchingAttestations message, or with
		// verify's codes when the image has no signature artifacts at all.
		switch {
		case exit.Code == exitImageWithoutSignature, exit.Code == exitNoMatchingSignature, exit.Code == exitNoCertificateFoundOnSignature,
			strings.Contains(exit.Stderr, "no matching attestations"):
			return nil, fmt.Errorf("%w: %s", ErrNoProvenance, lastLines(exit.Stderr, 1))
		}
	}
	if err != nil {
		return nil, fmt.Errorf("cosign verify-attestation %s: %w", image, err)
	}
	return provenanceFor(out, digest)
}

// provenanceFor reads all SLSA v1 statements about digest out of `cosign
// verify-attestation`'s output: one DSSE envelope per line per verified
// attestation, its payload an in-toto statement. A verified attestation of
// another predicate type, or about another digest, is not provenance of this
// image.
func provenanceFor(out []byte, digest string) ([]Provenance, error) {
	hexDigest := strings.TrimPrefix(digest, "sha256:")
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 16<<20)
	sawEnvelope := false
	var candidates []Provenance
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var env struct {
			Payload string `json:"payload"`
		}
		if err := json.Unmarshal(line, &env); err != nil || env.Payload == "" {
			continue
		}
		sawEnvelope = true
		raw, err := base64.StdEncoding.DecodeString(env.Payload)
		if err != nil {
			continue
		}
		var st statement
		if err := json.Unmarshal(raw, &st); err != nil || st.PredicateType != release.SLSAProvenancePredicateType {
			continue
		}
		if !st.about(hexDigest) {
			continue
		}
		candidates = append(candidates, st.provenance("sha256:"+hexDigest))
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read cosign verify-attestation's output: %w", err)
	}
	if len(candidates) > 0 {
		return candidates, nil
	}
	if !sawEnvelope {
		return nil, fmt.Errorf("read cosign verify-attestation's output: no attestation envelope in %d byte(s)", len(out))
	}
	return nil, fmt.Errorf("%w: the verified attestations hold no %s statement about %s", ErrNoProvenance, release.SLSAProvenancePredicateType, digest)
}

// statement is the part of an in-toto v1 statement with a SLSA v1
// provenance predicate this package reads.
type statement struct {
	PredicateType string `json:"predicateType"`
	Subject       []struct {
		Digest map[string]string `json:"digest"`
	} `json:"subject"`
	Predicate predicate `json:"predicate"`
}

// predicate is the part of a SLSA v1 provenance predicate
// (ProvenancePredicate's output) this package reads.
type predicate struct {
	BuildDefinition struct {
		BuildType          string `json:"buildType"`
		ExternalParameters struct {
			Project string `json:"project"`
			Env     string `json:"env"`
			Release string `json:"release"`
			Source  struct {
				URI    string            `json:"uri"`
				Digest map[string]string `json:"digest"`
			} `json:"source"`
		} `json:"externalParameters"`
	} `json:"buildDefinition"`
	RunDetails struct {
		Builder struct {
			ID string `json:"id"`
		} `json:"builder"`
	} `json:"runDetails"`
}

func (s statement) about(hexDigest string) bool {
	for _, sub := range s.Subject {
		if sub.Digest["sha256"] == hexDigest {
			return true
		}
	}
	return false
}

func (s statement) provenance(subject string) Provenance {
	return s.Predicate.provenance(subject)
}

// ProvenanceOf is what a SLSA v1 provenance predicate (ProvenancePredicate's
// output) states, about subject: the reading VerifyProvenance applies to a
// verified statement's predicate.
func ProvenanceOf(subject string, predicateJSON []byte) (Provenance, error) {
	var p predicate
	if err := json.Unmarshal(predicateJSON, &p); err != nil {
		return Provenance{}, fmt.Errorf("read the provenance predicate: %w", err)
	}
	return p.provenance(subject), nil
}

func (p predicate) provenance(subject string) Provenance {
	def := p.BuildDefinition
	src := def.ExternalParameters.Source
	return Provenance{
		Subject: subject, BuilderID: p.RunDetails.Builder.ID, BuildType: def.BuildType,
		Project: def.ExternalParameters.Project, Env: def.ExternalParameters.Env, Release: def.ExternalParameters.Release,
		SourceRepo: strings.TrimPrefix(src.URI, "git+"), SourceCommit: src.Digest["gitCommit"],
	}
}

// Mismatch says how p fails to describe rel, "" when it describes it: forge's
// cut as the builder, under its build type, for rel's version and project,
// from the source commit rel records. A field rel does not record (no commit)
// is not checked; one the statement leaves out while rel records it is a
// mismatch, since the cut writes every field it knows.
func (p Provenance) Mismatch(rel *release.Release) string {
	var commit string
	if rel.Provenance != nil {
		commit = rel.Provenance.Commit
	}
	for _, c := range []struct{ field, got, want string }{
		{"builder", p.BuilderID, BuilderID},
		{"build type", p.BuildType, BuildType},
		{"release", p.Release, rel.Version},
		{"project", p.Project, rel.Project},
		{"source commit", p.SourceCommit, commit},
	} {
		if c.want != "" && c.got != c.want {
			got := c.got
			if got == "" {
				got = "(none)"
			}
			return fmt.Sprintf("its provenance names %s %q, but this release's is %q", c.field, got, c.want)
		}
	}
	return ""
}
