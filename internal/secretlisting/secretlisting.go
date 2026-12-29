// Copyright (c) 2025 Reliant Labs

// Package secretlisting reads the control plane's
// SecretStoreService.ListUsableSecrets: the secret NAMES (never values) a
// caller may use, across every org it belongs to. Both `reliant secret list`
// (as the CLI login) and the worker's list_secrets tool (as the run's owner,
// Controller) page through it with List.
//
// The response cannot carry a value: control-plane's
// TestSecretStoreResponsesCarryNoSecretValueFields pins every message in it
// to an allow-list of name and metadata fields, and FromProto copies only
// those.
//
//forge:exclude-contract: implements the consumer-declared tools.SecretLister in internal/llm/tools; a second derived Service interface would duplicate it
package secretlisting

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/svcerr"

	secretstorev1 "github.com/reliant-labs/reliant/gen/controlplane/services/secret_store/v1"
	"github.com/reliant-labs/reliant/gen/controlplane/services/secret_store/v1/controlplanev1connect"
	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/llm/tools"
)

// maxPages bounds one listing. A page is up to 200 environments, so this is
// far beyond any real caller; it only stops a server that keeps answering
// with a next page from looping forever.
const maxPages = 100

// Client is the one rpc List calls; the generated
// controlplanev1connect.SecretStoreServiceClient satisfies it.
type Client interface {
	ListUsableSecrets(context.Context, *connect.Request[secretstorev1.ListUsableSecretsRequest]) (*connect.Response[secretstorev1.ListUsableSecretsResponse], error)
}

// List pages through ListUsableSecrets for f. bearer, when set, is sent as
// the Authorization header; "" leaves the client's own (the CLI's transport
// carries its login). A failed environment is in the listing's Errors, not
// an error: the rest still stands.
func List(ctx context.Context, client Client, bearer string, f tools.SecretFilter) (tools.SecretListing, error) {
	listing := tools.SecretListing{Secrets: []tools.UsableSecret{}}
	bearer = strings.TrimSpace(bearer)
	token := ""
	for page := 0; ; page++ {
		if page == maxPages {
			return listing, fmt.Errorf("the control plane returned more than %d pages; narrow the listing (--project, --env, --org)", maxPages)
		}
		req := connect.NewRequest(Request(f, token))
		if bearer != "" {
			req.Header().Set("Authorization", "Bearer "+bearer)
		}
		resp, err := client.ListUsableSecrets(ctx, req)
		if err != nil {
			return listing, err
		}
		for _, s := range resp.Msg.GetSecrets() {
			listing.Secrets = append(listing.Secrets, FromProto(s))
		}
		for _, e := range resp.Msg.GetErrors() {
			listing.Errors = append(listing.Errors, tools.UsableSecretError{
				OrgID: e.GetOrgId(), Project: e.GetProject(), Environment: e.GetEnvironment(),
				EnvironmentID: e.GetEnvironmentId(), Message: e.GetMessage(),
			})
		}
		next := resp.Msg.GetNextPageToken()
		if next == "" || next == token {
			return listing, nil
		}
		token = next
	}
}

// Request is f as the rpc's request for the page token names.
func Request(f tools.SecretFilter, pageToken string) *secretstorev1.ListUsableSecretsRequest {
	req := &secretstorev1.ListUsableSecretsRequest{IncludeMetadata: f.IncludeMetadata, PageToken: pageToken}
	if v := strings.TrimSpace(f.OrgID); v != "" {
		req.OrgId = &v
	}
	if v := strings.TrimSpace(f.Project); v != "" {
		req.Project = &v
	}
	if v := strings.TrimSpace(f.Environment); v != "" {
		req.Environment = &v
	}
	if v := strings.TrimSpace(f.NameContains); v != "" {
		req.NameContains = &v
	}
	return req
}

// FromProto is one listed secret. Metadata is set only when the server sent
// some (the request asked for it).
func FromProto(s *secretstorev1.UsableSecret) tools.UsableSecret {
	out := tools.UsableSecret{
		OrgID:           s.GetOrgId(),
		OrgName:         s.GetOrgName(),
		Project:         s.GetProject(),
		Environment:     s.GetEnvironment(),
		EnvironmentID:   s.GetEnvironmentId(),
		EnvironmentKind: s.GetEnvironmentKind(),
		Protected:       s.GetProtected(),
		Name:            s.GetName(),
		Store:           StoreKindName(s.GetStoreKind()),
		Orphaned:        s.GetOrphaned(),
		Exec:            ExecUseName(s.GetExec()),
	}
	if s.GetIsSet() || s.GetCurrentVersion() != 0 || s.GetUpdatedAt() != nil {
		m := &tools.UsableSecretMetadata{IsSet: s.GetIsSet(), CurrentVersion: s.GetCurrentVersion()}
		if ts := s.GetUpdatedAt(); ts != nil {
			t := ts.AsTime()
			m.UpdatedAt = &t
		}
		out.Metadata = m
	}
	return out
}

// StoreKindName is the store kind as the CLI and the tool print it.
func StoreKindName(k secretstorev1.SecretStoreKind) string {
	switch k {
	case secretstorev1.SecretStoreKind_SECRET_STORE_KIND_HOSTED:
		return "hosted"
	case secretstorev1.SecretStoreKind_SECRET_STORE_KIND_SELF_RUN:
		return "self-run"
	}
	return "unknown"
}

// ExecUseName is whether a request to run a command with the secret could
// succeed, as the CLI and the tool print it. A Phase 1 server evaluates
// nothing and says unspecified: "unknown".
func ExecUseName(e secretstorev1.ExecUse) string {
	switch e {
	case secretstorev1.ExecUse_EXEC_USE_ALLOWED:
		return "allowed"
	case secretstorev1.ExecUse_EXEC_USE_NEEDS_GRANT:
		return "needs_grant"
	case secretstorev1.ExecUse_EXEC_USE_UNSUPPORTED_KIND:
		return "unsupported_kind"
	}
	return "unknown"
}

// Deps are what the worker's Controller reaches the control plane through.
type Deps struct {
	// ControlPlane names the control plane; it must be hosted (the caller
	// builds no Controller when self-hosted). Unused when Client is set.
	// forge:optional-dep
	ControlPlane *configv1.ControlPlaneConfig
	// Session is the user's live session token; nil means auth.SessionFor.
	// forge:optional-dep
	Session func(ctx context.Context, userID string) (string, bool)
	// Client overrides the rpc client (tests); nil builds one for
	// ControlPlane.
	// forge:optional-dep
	Client Client
}

// Controller is tools.SecretLister for the worker: ListUsableSecrets as the
// run's owner, with the session the run carries (auth.SessionFor, as the
// machine and change tools present it), so the control plane applies to the
// agent exactly the authorization the person gets.
type Controller struct {
	client  Client
	session func(ctx context.Context, userID string) (string, bool)
}

var _ tools.SecretLister = (*Controller)(nil)

// New is the controller over the control plane d.ControlPlane names.
func New(d Deps) *Controller {
	client := d.Client
	if client == nil {
		base := strings.TrimRight(controlplane.EndpointFrom(d.ControlPlane).URL, "/")
		client = controlplanev1connect.NewSecretStoreServiceClient(observe.NewHTTPClient(observe.HTTPClientOptions{Timeout: 60 * time.Second}), base)
	}
	session := d.Session
	if session == nil {
		session = auth.SessionFor
	}
	return &Controller{client: client, session: session}
}

// ListUsableSecrets implements tools.SecretLister.
func (c *Controller) ListUsableSecrets(ctx context.Context, userID string, f tools.SecretFilter) (tools.SecretListing, error) {
	jwt, ok := c.session(ctx, userID)
	if !ok || strings.TrimSpace(jwt) == "" {
		// The user's state to fix, not a fault of ours: logged at INFO.
		return tools.SecretListing{}, svcerr.FailedPrecondition("no live sign-in to act as the user: they can run `reliant secret list` or open the Secrets page, or, signed in to Reliant, send a message in this chat or answer its question, which hands this run their current sign-in")
	}
	listing, err := List(ctx, c.client, jwt, f)
	if err != nil {
		return tools.SecretListing{}, Explain(err)
	}
	return listing, nil
}

// Explain turns a control plane that predates ListUsableSecrets into words.
func Explain(err error) error {
	var ce *connect.Error
	if errors.As(err, &ce) && ce.Code() == connect.CodeUnimplemented {
		return errors.New("this control plane does not list usable secrets yet (it predates ListUsableSecrets)")
	}
	return err
}
