package controlplane

import (
	"context"
	"errors"
	"strings"
	"time"

	"connectrpc.com/connect"

	secretstorev1 "github.com/reliant-labs/reliant/gen/controlplane/services/secret_store/v1"
)

// Credential requests (control-plane SecretStoreService.RequestCredential,
// ListCredentialRequests): a workflow asks to use a secret of the hosted
// secret store, and a person decides. reliant files them and reads their
// state; it never decides one. A person decides as themselves, from their own
// browser session, at control-plane (DecideCredentialRequest refuses every
// token).

// CredentialPrincipal is the workflow a credential request asks authority
// for, as control-plane's SecretPrincipal (kind "workflow") names it.
type CredentialPrincipal struct {
	ProjectID    string
	WorkflowName string
	// Source is "account" or "project"; Ref is the saved workflow's id or the
	// project file's path.
	Source string
	Ref    string
	// Digest is the workflow's closure digest ("wfc1:…"); optional.
	Digest string
	// Hosts are the only hosts the secret may be sent to (1 to 20).
	Hosts []string
}

// CredentialRequestInput is one request to file.
type CredentialRequestInput struct {
	// EnvironmentRef is the environment as a workflow declares it:
	// "project/name", or a control-plane environment id. control-plane
	// resolves it within the filer's organization.
	EnvironmentRef string
	SecretName     string
	Principal      CredentialPrincipal
	Reason         string
	RunID          string
}

// CredentialRequest is control-plane's CredentialRequest, as reliant shows it.
type CredentialRequest struct {
	ID            string
	EnvironmentID string
	SecretName    string
	// Kind is "grant".
	Kind      string
	Principal CredentialPrincipal
	Reason    string
	RunID     string
	// RequestedBy is the person who filed it ("" for an org token).
	RequestedBy string
	// Status is "pending", "approved", "denied", "expired" or "cancelled".
	Status    string
	DecidedBy string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// ErrCredentialRequestNotFound is a request control-plane does not show the
// caller: unknown, or not theirs to see.
var ErrCredentialRequestNotFound = errors.New("controlplane: credential request not found")

// RequestCredential is Service.RequestCredential.
func (c *client) RequestCredential(ctx context.Context, token string, in CredentialRequestInput) (CredentialRequest, bool, error) {
	p := in.Principal
	req := connect.NewRequest(&secretstorev1.RequestCredentialRequest{
		EnvironmentRef: in.EnvironmentRef,
		SecretName:     in.SecretName,
		Kind:           secretstorev1.CredentialRequestKind_CREDENTIAL_REQUEST_KIND_GRANT,
		Principal: &secretstorev1.SecretPrincipal{
			Kind: "workflow", ProjectId: p.ProjectID, WorkflowName: p.WorkflowName,
			WorkflowSource: p.Source, WorkflowRef: p.Ref, DefinitionDigest: p.Digest, AllowedHosts: p.Hosts,
		},
		Reason: in.Reason,
		RunId:  in.RunID,
	})
	attachAuthorization(req, "Bearer "+strings.TrimSpace(token))
	resp, err := c.secretStore.RequestCredential(ctx, req)
	if err != nil {
		return CredentialRequest{}, false, err
	}
	if resp.Msg.GetRequest() == nil {
		return CredentialRequest{}, false, errors.New("controlplane: RequestCredential returned no request")
	}
	return credentialRequestFrom(resp.Msg.GetRequest()), resp.Msg.GetCreated(), nil
}

// GetCredentialRequest is Service.GetCredentialRequest.
func (c *client) GetCredentialRequest(ctx context.Context, token, environmentID, id string) (CredentialRequest, error) {
	req := connect.NewRequest(&secretstorev1.ListCredentialRequestsRequest{EnvironmentId: environmentID, RequestId: id})
	attachAuthorization(req, "Bearer "+strings.TrimSpace(token))
	resp, err := c.secretStore.ListCredentialRequests(ctx, req)
	if err != nil {
		return CredentialRequest{}, err
	}
	for _, r := range resp.Msg.GetRequests() {
		if r.GetId() == id {
			return credentialRequestFrom(r), nil
		}
	}
	return CredentialRequest{}, ErrCredentialRequestNotFound
}

func credentialRequestFrom(r *secretstorev1.CredentialRequest) CredentialRequest {
	p := r.GetPrincipal()
	out := CredentialRequest{
		ID: r.GetId(), EnvironmentID: r.GetEnvironmentId(), SecretName: r.GetSecretName(),
		Kind: credentialRequestKind(r.GetKind()), Reason: r.GetReason(), RunID: r.GetRunId(),
		RequestedBy: r.GetRequestedByUserId(), Status: credentialRequestStatus(r.GetStatus()), DecidedBy: r.GetDecidedBy(),
		Principal: CredentialPrincipal{
			ProjectID: p.GetProjectId(), WorkflowName: p.GetWorkflowName(), Source: p.GetWorkflowSource(),
			Ref: p.GetWorkflowRef(), Digest: p.GetDefinitionDigest(), Hosts: p.GetAllowedHosts(),
		},
	}
	if ts := r.GetCreatedAt(); ts != nil {
		out.CreatedAt = ts.AsTime()
	}
	if ts := r.GetExpiresAt(); ts != nil {
		out.ExpiresAt = ts.AsTime()
	}
	return out
}

func credentialRequestKind(k secretstorev1.CredentialRequestKind) string {
	if k == secretstorev1.CredentialRequestKind_CREDENTIAL_REQUEST_KIND_GRANT {
		return "grant"
	}
	return ""
}

// credentialRequestStatus is control-plane's status, lower case; "" for one
// this reliant does not know (a newer control plane), which no caller takes
// for a decision.
func credentialRequestStatus(s secretstorev1.CredentialRequestStatus) string {
	switch s {
	case secretstorev1.CredentialRequestStatus_CREDENTIAL_REQUEST_STATUS_PENDING:
		return "pending"
	case secretstorev1.CredentialRequestStatus_CREDENTIAL_REQUEST_STATUS_APPROVED:
		return "approved"
	case secretstorev1.CredentialRequestStatus_CREDENTIAL_REQUEST_STATUS_DENIED:
		return "denied"
	case secretstorev1.CredentialRequestStatus_CREDENTIAL_REQUEST_STATUS_EXPIRED:
		return "expired"
	case secretstorev1.CredentialRequestStatus_CREDENTIAL_REQUEST_STATUS_CANCELLED:
		return "cancelled"
	}
	return ""
}

// OrgCredentialRequestedNotice is one credential request, for its org's
// owners and admins. control-plane reads what the email says from the request
// itself: reliant names only the request.
type OrgCredentialRequestedNotice struct {
	OrgID     string
	RequestID string
}

// NotifyOrgCredentialRequested is Service.NotifyOrgCredentialRequested.
func (c *client) NotifyOrgCredentialRequested(ctx context.Context, n OrgCredentialRequestedNotice) (bool, error) {
	in := map[string]any{
		"orgId":       n.OrgID,
		"incidentKey": "credential_request:" + n.RequestID,
		"orgCredentialRequested": map[string]any{
			"requestId": n.RequestID,
		},
	}
	var out struct {
		Deduplicated bool `json:"deduplicated"`
	}
	err := c.projectOrgMoveCall(ctx, orgNotifyAdminsPath, in, &out)
	if errors.Is(err, ErrProjectOrgMoveUnsupported) {
		return false, ErrOrgNotifyUnsupported
	}
	if err != nil {
		return false, err
	}
	return out.Deduplicated, nil
}
