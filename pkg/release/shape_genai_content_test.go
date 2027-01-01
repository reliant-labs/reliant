package release

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func genAIContentShape(c *ShapeGenAIContent) Shape {
	return Shape{Kind: EnvSelfManaged, ObservabilityPolicy: &ShapeObservabilityPolicy{Enabled: true, GenAIContent: c}}
}

func validGenAIContent() *ShapeGenAIContent {
	return &ShapeGenAIContent{Messages: true, Sample: 0.25, MaxAttributeBytes: DefaultGenAIContentMaxAttributeBytes,
		RetentionDays: DefaultGenAIContentRetentionDays, Redact: []string{`(?i)ssn:\s*\d{3}-\d{2}-\d{4}`}}
}

// The wire JSON is the contract the control plane decodes itself.
func TestShapeGenAIContentWire(t *testing.T) {
	raw, err := json.Marshal(genAIContentShape(validGenAIContent()).ObservabilityPolicy)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"enabled":true,"genai_content":{"messages":true,"tool_io":false,"sample":0.25,"max_attribute_bytes":65536,"retention_days":14,"redact":["(?i)ssn:\\s*\\d{3}-\\d{2}-\\d{4}"]}}`
	if string(raw) != want {
		t.Errorf("got  %s\nwant %s", raw, want)
	}
}

func TestShapeGenAIContentValidate(t *testing.T) {
	for name, mut := range map[string]func(c *ShapeGenAIContent){
		"sample 0":         func(c *ShapeGenAIContent) { c.Sample = 0 },
		"sample over 1":    func(c *ShapeGenAIContent) { c.Sample = 1.5 },
		"bytes too small":  func(c *ShapeGenAIContent) { c.MaxAttributeBytes = 1023 },
		"bytes too big":    func(c *ShapeGenAIContent) { c.MaxAttributeBytes = 1048577 },
		"retention 0":      func(c *ShapeGenAIContent) { c.RetentionDays = 0 },
		"retention 401":    func(c *ShapeGenAIContent) { c.RetentionDays = 401 },
		"empty redact":     func(c *ShapeGenAIContent) { c.Redact = []string{""} },
		"redact not RE2":   func(c *ShapeGenAIContent) { c.Redact = []string{`secret-(\d+`} },
		"redact lookahead": func(c *ShapeGenAIContent) { c.Redact = []string{`(?=secret)`} },
	} {
		c := validGenAIContent()
		mut(c)
		err := genAIContentShape(c).Validate()
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: Validate = %v, want ErrInvalid", name, err)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: the error echoes the pattern: %v", name, err)
		}
	}
	if err := genAIContentShape(validGenAIContent()).Validate(); err != nil {
		t.Errorf("valid declaration: %v", err)
	}
}

// Capturing nothing hashes as declaring nothing.
func TestShapeGenAIContentOffIsAbsent(t *testing.T) {
	off := genAIContentShape(&ShapeGenAIContent{Sample: 1, MaxAttributeBytes: 65536, RetentionDays: 14})
	if got := off.Canonical().ObservabilityPolicy.GenAIContent; got != nil {
		t.Errorf("an off declaration survives canonicalisation: %+v", got)
	}
	on := genAIContentShape(validGenAIContent())
	if got := on.Canonical().ObservabilityPolicy.GenAIContent; got == nil || !got.Messages {
		t.Errorf("an on declaration is lost by canonicalisation: %+v", got)
	}
}

// A control plane that predates the feature is sent no genai_content (it
// would refuse the key), which is capture off; the rest of the policy stays.
func TestAnOldReaderGetsNoGenAIContent(t *testing.T) {
	s := genAIContentShape(validGenAIContent())
	s.ObservabilityPolicy.Disabled = []string{ObsCategoryProfiles}
	old := (&BundleReader{Features: []string{BundleFeatureFrontendTelemetry}}).LimitShape(s)
	if old.ObservabilityPolicy == nil || old.ObservabilityPolicy.GenAIContent != nil || len(old.ObservabilityPolicy.Disabled) != 1 {
		t.Fatalf("old reader got %+v", old.ObservabilityPolicy)
	}
	raw, _ := json.Marshal(old)
	if strings.Contains(string(raw), "genai_content") {
		t.Errorf("the downgraded shape still carries genai_content: %s", raw)
	}
	if s.ObservabilityPolicy.GenAIContent == nil {
		t.Fatal("LimitShape modified the shape it was given")
	}
	cur := (&BundleReader{Features: []string{BundleFeatureGenAIContent}}).LimitShape(s)
	if cur.ObservabilityPolicy.GenAIContent == nil {
		t.Error("a reader that names the feature lost genai_content")
	}
}
