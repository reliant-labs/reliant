// Copyright (c) 2025 Reliant Labs
package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"cloud.google.com/go/auth"
	anthropicsdk "github.com/anthropics/anthropic-sdk-go"
	anthropicopt "github.com/anthropics/anthropic-sdk-go/option"
	openaisdk "github.com/openai/openai-go/v3"
	openaiopt "github.com/openai/openai-go/v3/option"
	"google.golang.org/genai"
)

// Every LLM driver reaches its provider through one of three vendor SDKs. Each
// SDK defaults to an http.Client with no DNS resilience, no header timeout and
// — the expensive one — no idle timeout on the response body, so a stream that
// goes silent after headers hangs until a middlebox resets the connection.
//
// The constructors below install StreamingHTTPClient FIRST, then apply the
// caller's options. Vendor options are last-wins, so a driver that genuinely
// needs its own transport chain (claude_code, which layers token refresh and
// lowercase headers) still overrides it — and must itself call
// WrapWithIdleTimeout, which it does.
//
// Drivers MUST NOT call the vendor NewClient directly. That is enforced
// statically by TestDriversUseSanctionedSDKConstructors in
// internal/llm/drivers, so the protection is opt-out, not opt-in: a new driver
// gets it without anyone remembering, and one that skips it fails the build's
// test run rather than silently costing wall clock in production.

// NewOpenAISDKClient builds an openai-go client that streams safely.
//
// It also undoes the SDK's environment defaults. openai.NewClient always
// applies OPENAI_API_KEY, OPENAI_ADMIN_KEY, OPENAI_ORG_ID, OPENAI_PROJECT_ID,
// OPENAI_BASE_URL and OPENAI_CUSTOM_HEADERS from the process first, and its
// switch to skip them is internal to the SDK. Drivers run on the multi-tenant
// server roles, so a client built with no credential of its own would serve one
// tenant's request with the operator's key, or send it where the operator's
// environment points. withoutOpenAIEnvironment resets every one of them before
// the caller's options apply, so a driver gets exactly the credential and
// endpoint it passes.
func NewOpenAISDKClient(opts ...openaiopt.RequestOption) openaisdk.Client {
	reset := withoutOpenAIEnvironment()
	withDefaults := make([]openaiopt.RequestOption, 0, len(reset)+len(opts)+1)
	withDefaults = append(withDefaults, reset...)
	withDefaults = append(withDefaults, openaiopt.WithHTTPClient(StreamingHTTPClient()))
	withDefaults = append(withDefaults, opts...)
	return openaisdk.NewClient(withDefaults...)
}

// openAIProductionBaseURL is the SDK's own default endpoint
// (option.WithEnvironmentProduction), restored over OPENAI_BASE_URL.
const openAIProductionBaseURL = "https://api.openai.com/v1/"

// withoutOpenAIEnvironment is the options that reset what
// openaisdk.DefaultClientOptions read from the process environment.
func withoutOpenAIEnvironment() []openaiopt.RequestOption {
	reset := []openaiopt.RequestOption{
		openaiopt.WithBaseURL(openAIProductionBaseURL),
		openaiopt.WithAPIKey(""),
		openaiopt.WithAdminAPIKey(""),
		openaiopt.WithHeaderDel("OpenAI-Organization"),
		openaiopt.WithHeaderDel("OpenAI-Project"),
	}
	// Parsed exactly as the SDK parses it, only to delete what it injected.
	custom, _ := os.LookupEnv("OPENAI_CUSTOM_HEADERS") //nolint:forbidigo // read only to remove the headers the openai SDK injects from it; never used as configuration
	for _, line := range strings.Split(custom, "\n") {
		if colon := strings.Index(line, ":"); colon >= 0 {
			reset = append(reset, openaiopt.WithHeaderDel(strings.TrimSpace(line[:colon])))
		}
	}
	return reset
}

// NewAnthropicSDKClient builds an anthropic-sdk-go client that streams safely.
//
// It also turns off the SDK's environment defaults. Left on, a client built
// with no credential of its own picks up ANTHROPIC_API_KEY,
// ANTHROPIC_AUTH_TOKEN, an ANTHROPIC_PROFILE or the fallback profile file,
// workload-identity federation, ANTHROPIC_BASE_URL and ANTHROPIC_CUSTOM_HEADERS
// from the process. Drivers run on the multi-tenant server roles, so any of
// those would serve one tenant's request with the operator's credential, or
// send its traffic where the operator's environment points. A driver passes
// every credential and endpoint it means to use as an option.
//
// And it turns off the span the SDK writes for each call. The call already has
// one (GenAISpan), and a reader of gen_ai spans would count it and its tokens
// twice. The request still carries the trace headers: the HTTP transport sets
// them.
func NewAnthropicSDKClient(opts ...anthropicopt.RequestOption) anthropicsdk.Client {
	withDefaults := make([]anthropicopt.RequestOption, 0, len(opts)+3)
	withDefaults = append(withDefaults,
		anthropicopt.WithoutEnvironmentDefaults(),
		anthropicopt.WithoutOpenTelemetry(),
		anthropicopt.WithHTTPClient(StreamingHTTPClient()))
	withDefaults = append(withDefaults, opts...)
	return anthropicsdk.NewClient(withDefaults...)
}

// NewGenAISDKClient builds a google genai client that streams safely.
//
// genai takes a config struct rather than options, so the default is applied by
// filling HTTPClient when the caller left it nil. Never set genai's own request
// timeout here: it covers the whole request including body reads and would kill
// long, healthy streams.
//
// It also closes every gap genai fills from the process environment. Any field
// the caller leaves empty, genai takes from GOOGLE_API_KEY / GEMINI_API_KEY,
// GOOGLE_GENAI_USE_VERTEXAI / GOOGLE_GENAI_USE_ENTERPRISE, GOOGLE_CLOUD_PROJECT
// / GOOGLE_CLOUD_LOCATION / GOOGLE_CLOUD_REGION, GOOGLE_GEMINI_BASE_URL /
// GOOGLE_VERTEX_BASE_URL or GOOGLE_GENAI_API_VERSION, and it has no option to
// stop. Drivers run on the multi-tenant server roles, where any of those would
// serve one tenant's request with the operator's credential or send it where
// the operator's environment points. So the caller must name its backend, a
// Gemini API client must carry the account's key, a Vertex AI client its
// project and location, and the endpoint and API version are filled here when
// the caller has none.
//
// A Vertex AI client must carry the connected account's Credentials. With
// none, genai would use the server's Application Default Credentials (the
// metadata server, GOOGLE_APPLICATION_CREDENTIALS, a gcloud login); this
// constructor refuses instead, and signs every request with the account's
// token itself.
func NewGenAISDKClient(ctx context.Context, in *genai.ClientConfig) (*genai.Client, error) {
	if in == nil {
		return nil, errGenAIBackendRequired
	}
	// Defaults go on a copy: a caller may reuse its config, even concurrently.
	cfg := *in
	cfg.HTTPOptions.Headers = in.HTTPOptions.Headers.Clone()
	switch cfg.Backend {
	case genai.BackendGeminiAPI:
		if strings.TrimSpace(cfg.APIKey) == "" {
			return nil, ErrGeminiAPIKeyRequired
		}
		if cfg.HTTPOptions.BaseURL == "" {
			cfg.HTTPOptions.BaseURL = genAIGeminiBaseURL
		}
		if cfg.HTTPOptions.APIVersion == "" {
			cfg.HTTPOptions.APIVersion = genAIGeminiAPIVersion
		}
	case genai.BackendVertexAI:
		// Only the account's own credentials: with none, genai would fall
		// back to the server's Application Default Credentials.
		if cfg.Credentials == nil || cfg.APIKey != "" {
			return nil, errVertexCredentialsRequired
		}
		if strings.TrimSpace(cfg.Project) == "" {
			return nil, errVertexPlacementRequired
		}
		if strings.TrimSpace(cfg.Location) == "" {
			cfg.Location = DefaultVertexLocation
		}
		if cfg.HTTPOptions.BaseURL == "" {
			cfg.HTTPOptions.BaseURL = genAIVertexBaseURL(cfg.Location)
		}
		if cfg.HTTPOptions.APIVersion == "" {
			cfg.HTTPOptions.APIVersion = genAIVertexAPIVersion
		}
		// genai signs requests only through a client it builds itself (and
		// then from ADC when Credentials is nil); a client of ours carries the
		// account's token through bearerTransport.
		httpClient := StreamingHTTPClient()
		if cfg.HTTPClient != nil {
			copied := *cfg.HTTPClient
			httpClient = &copied
		}
		base := httpClient.Transport
		if base == nil {
			base = http.DefaultTransport
		}
		httpClient.Transport = &bearerTransport{base: base, creds: cfg.Credentials}
		cfg.HTTPClient = httpClient
	case genai.BackendEnterprise:
		// No caller uses it, and its endpoint and credential contract is not
		// Vertex AI's: refuse it rather than guess.
		return nil, errGenAIEnterpriseUnsupported
	default:
		return nil, errGenAIBackendRequired
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = StreamingHTTPClient()
	}
	return genai.NewClient(ctx, &cfg)
}

// DefaultVertexLocation is the Vertex AI region used when none is configured.
const DefaultVertexLocation = "us-central1"

// ErrGeminiAPIKeyRequired is returned for a Gemini API client with no key of
// the account's.
var ErrGeminiAPIKeyRequired = errors.New("gemini api key is required: connect Gemini from Settings")

var (
	errGenAIBackendRequired       = errors.New("genai client needs an explicit backend (Gemini API or Vertex AI)")
	errVertexPlacementRequired    = errors.New("vertex ai client needs an explicit project")
	errVertexCredentialsRequired  = errors.New("vertex ai client needs the account's credentials; the server's own are never used")
	errGenAIEnterpriseUnsupported = errors.New("the genai Enterprise backend is not supported")
)

// The API versions every genai client of ours speaks, filled when the caller
// names none.
//
// They are pinned rather than left to genai, whose default is not stable:
// google.golang.org/genai v1.78.0 moved the Gemini API default from v1beta to
// v1, where the Interactions API (Omni video), context caching, the -latest
// aliases and some -preview models are not served. A pin also keeps
// GOOGLE_GENAI_API_VERSION, which genai reads when no version is set, from
// choosing the endpoint from the server process's environment.
const (
	genAIGeminiAPIVersion = "v1beta"
	genAIVertexAPIVersion = "v1beta1"
)

// genAIGeminiBaseURL is genai's own Gemini API endpoint, used in place of
// GOOGLE_GEMINI_BASE_URL.
const genAIGeminiBaseURL = "https://generativelanguage.googleapis.com/"

// genAIVertexBaseURL is genai's own Vertex AI endpoint for location, used in
// place of GOOGLE_VERTEX_BASE_URL. It mirrors genai.NewClient's default.
func genAIVertexBaseURL(location string) string {
	switch location {
	case "global":
		return "https://aiplatform.googleapis.com/"
	case "us", "eu":
		return fmt.Sprintf("https://aiplatform.%s.rep.googleapis.com/", location)
	default:
		return fmt.Sprintf("https://%s-aiplatform.googleapis.com/", location)
	}
}

// bearerTransport signs each request with an access token from creds. It is
// how a Vertex AI client of ours carries the connected account's credentials.
type bearerTransport struct {
	base  http.RoundTripper
	creds *auth.Credentials
}

func (t *bearerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tok, err := t.creds.Token(req.Context())
	if err != nil {
		return nil, fmt.Errorf("vertex ai access token: %w", err)
	}
	signed := req.Clone(req.Context())
	signed.Header.Set("Authorization", "Bearer "+tok.Value)
	return t.base.RoundTrip(signed)
}
