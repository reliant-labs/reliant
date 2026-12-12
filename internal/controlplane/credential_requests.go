package controlplane

import (
	"context"
	"errors"
<<<<<<< HEAD
	"strconv"
=======
>>>>>>> refs/remotes/origin/main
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
<<<<<<< HEAD
	// Kind is "grant" ("" is grant), "provide" or "mint".
	Kind string
	// Scopes and TTLDays are a mint's; empty and 0 otherwise.
	Scopes  []string
	TTLDays uint32
	// OnlyIfMissing files nothing when the workflow already has what it
	// asks for: RequestCredential then answers with Satisfied set.
	OnlyIfMissing bool
=======
>>>>>>> refs/remotes/origin/main
}

// CredentialRequest is control-plane's CredentialRequest, as reliant shows it.
type CredentialRequest struct {
	ID            string
	EnvironmentID string
	SecretName    string
<<<<<<< HEAD
	// Kind is "grant", "mint" or "provide".
	Kind string
	// Scopes and TTLDays are a mint's.
	Scopes    []string
	TTLDays   uint32
=======
	// Kind is "grant".
	Kind      string
>>>>>>> refs/remotes/origin/main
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

<<<<<<< HEAD
// ErrCredentialSatisfied is RequestCredential's answer to an OnlyIfMissing
// ask the workflow already has: nothing was filed.
var ErrCredentialSatisfied = errors.New("controlplane: the workflow already has this credential")

// RequestCredential is Service.RequestCredential. An OnlyIfMissing ask
// control-plane found satisfied is ErrCredentialSatisfied.
func (c *client) RequestCredential(ctx context.Context, token string, in CredentialRequestInput) (CredentialRequest, bool, error) {
	p := in.Principal
	kind, ok := credentialRequestKindOf(in.Kind)
	if !ok {
		return CredentialRequest{}, false, errors.New("controlplane: unknown credential request kind " + strconv.Quote(in.Kind))
	}
	req := connect.NewRequest(&secretstorev1.RequestCredentialRequest{
		EnvironmentRef: in.EnvironmentRef,
		SecretName:     in.SecretName,
		Kind:           kind,
		Scopes:         in.Scopes,
		TtlDays:        in.TTLDays,
		OnlyIfMissing:  in.OnlyIfMissing,
=======
// RequestCredential is Service.RequestCredential.
func (c *client) RequestCredential(ctx context.Context, token string, in CredentialRequestInput) (CredentialRequest, bool, error) {
	p := in.Principal
	req := connect.NewRequest(&secretstorev1.RequestCredentialRequest{
		EnvironmentRef: in.EnvironmentRef,
		SecretName:     in.SecretName,
		Kind:           secretstorev1.CredentialRequestKind_CREDENTIAL_REQUEST_KIND_GRANT,
>>>>>>> refs/remotes/origin/main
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
<<<<<<< HEAD
	if resp.Msg.GetSatisfied() {
		return CredentialRequest{}, false, ErrCredentialSatisfied
	}
=======
>>>>>>> refs/remotes/origin/main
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
<<<<<<< HEAD
		Kind: credentialRequestKind(r.GetKind()), Scopes: r.GetScopes(), TTLDays: r.GetTtlDays(),
		Reason: r.GetReason(), RunID: r.GetRunId(),
=======
		Kind: credentialRequestKind(r.GetKind()), Reason: r.GetReason(), RunID: r.GetRunId(),
>>>>>>> refs/remotes/origin/main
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
<<<<<<< HEAD
	switch k {
	case secretstorev1.CredentialRequestKind_CREDENTIAL_REQUEST_KIND_GRANT:
		return "grant"
	case secretstorev1.CredentialRequestKind_CREDENTIAL_REQUEST_KIND_MINT:
		return "mint"
	case secretstorev1.CredentialRequestKind_CREDENTIAL_REQUEST_KIND_PROVIDE:
		return "provide"
=======
	if k == secretstorev1.CredentialRequestKind_CREDENTIAL_REQUEST_KIND_GRANT {
		return "grant"
>>>>>>> refs/remotes/origin/main
	}
	return ""
}

<<<<<<< HEAD
func credentialRequestKindOf(kind string) (secretstorev1.CredentialRequestKind, bool) {
	switch kind {
	case "", "grant":
		return secretstorev1.CredentialRequestKind_CREDENTIAL_REQUEST_KIND_GRANT, true
	case "mint":
		return secretstorev1.CredentialRequestKind_CREDENTIAL_REQUEST_KIND_MINT, true
	case "provide":
		return secretstorev1.CredentialRequestKind_CREDENTIAL_REQUEST_KIND_PROVIDE, true
	}
	return 0, false
}

=======
>>>>>>> refs/remotes/origin/main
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
